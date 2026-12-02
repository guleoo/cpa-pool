package usage

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/pricing"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type usageSnapshotRefreshResult struct {
	RebuiltDays   int `json:"rebuilt_days"`
	PreservedDays int `json:"preserved_days"`
	Records       int `json:"records"`
}

// Manual refresh only reprices complete, retained historical days. Days that
// lost source details keep durable aggregates and only append uncovered calls.
func (s *Service) refreshUsageSnapshots(ctx context.Context, now time.Time) (usageSnapshotRefreshResult, error) {
	var result usageSnapshotRefreshResult
	if err := core.LockUsage(ctx, &s.rt.SnapshotMu); err != nil {
		return result, err
	}
	defer s.rt.SnapshotMu.Unlock()
	if err := s.backfillCredentialSnapshotsLocked(ctx, now); err != nil {
		return result, err
	}
	days, err := s.snapshotSourceDays(ctx, snapshotMidnight(now), true)
	if err != nil {
		return result, err
	}
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return result, err
	}
	for _, day := range days {
		if err := core.LockUsage(ctx, &s.rt.UsageMu); err != nil {
			return result, err
		}
		count, preserved, err := s.materializeSnapshotDay(ctx, day, true, 0, prices, now)
		s.rt.UsageMu.Unlock()
		if err != nil {
			return result, err
		}
		if preserved {
			result.PreservedDays++
		} else {
			result.RebuiltDays++
		}
		result.Records += count
	}
	return result, nil
}

func (s *Service) buildDailyUsageSnapshots(ctx context.Context, cutoff, now time.Time) error {
	if err := core.LockUsage(ctx, &s.rt.SnapshotMu); err != nil {
		return err
	}
	defer s.rt.SnapshotMu.Unlock()
	if err := s.backfillCredentialSnapshotsLocked(ctx, now); err != nil {
		return err
	}
	days, err := s.snapshotSourceDays(ctx, cutoff, false)
	if err != nil {
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return err
	}
	for _, day := range days {
		for {
			if err := core.LockUsage(ctx, &s.rt.UsageMu); err != nil {
				return err
			}
			count, _, err := s.materializeSnapshotDay(ctx, day, false, 1000, prices, now)
			s.rt.UsageMu.Unlock()
			if err != nil {
				return err
			}
			if count < 1000 {
				break
			}
		}
	}
	return nil
}

// The caller owns usageMu and has finished/recovered billing for the record.
// A late arrival extends a previously built day, including legacy opaque days.
// New historical days wait for the scheduled build; current-day data stays live.
func (s *Service) snapshotLateUsage(ctx context.Context, record core.UsageRecord, now time.Time) error {
	if record.ID == 0 || !record.Timestamp.Before(snapshotMidnight(now)) {
		return nil
	}
	day := snapshotMidnight(record.Timestamp).Format("2006-01-02")
	var built, credentialCovered bool
	if err := s.rt.DB.QueryRowContext(ctx, `SELECT 1, credential_covered FROM usage_snapshot_days WHERE day=?`, day).Scan(&built, &credentialCovered); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if !built {
		return nil
	}
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return err
	}
	tx, err := s.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var covered bool
	var dbPlanID string
	if err := tx.QueryRowContext(ctx, `SELECT snapshot_covered, plan_id FROM usage_records WHERE id=?`, record.ID).Scan(&covered, &dbPlanID); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if covered {
		return nil
	}
	record.PlanID = strings.TrimSpace(dbPlanID)
	key, err := snapshotRecordKey(record)
	if err != nil {
		return err
	}
	groups := map[snapshotKey][]snapshotBucket{}
	buckets, index, err := snapshotRecordBucket(ctx, tx, groups, key, record, true, false)
	if err != nil {
		return err
	}
	accumulateSnapshotRecord(&buckets[index], record, prices)
	groups[key] = buckets
	if err := writeSnapshotGroups(ctx, tx, groups, now); err != nil {
		return err
	}
	if credentialCovered {
		if err := credentials.UpsertSnapshotRecordsTx(ctx, tx, day, []core.UsageRecord{record}, prices, now, true); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE usage_records SET snapshot_covered=1 WHERE id=?`, record.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE usage_snapshot_days SET updated_at=? WHERE day=?`, core.DBTime(now), day); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.rt.BumpUsageRev()
	return nil
}

func (s *Service) snapshotSourceDays(ctx context.Context, cutoff time.Time, force bool) ([]string, error) {
	query := `SELECT DISTINCT substr(timestamp,1,10) FROM usage_records WHERE timestamp<?`
	if !force {
		query += ` AND snapshot_covered=0`
	}
	query += ` ORDER BY 1`
	rows, err := s.rt.DB.QueryContext(ctx, query, core.DBTime(cutoff))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := []string{}
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			return nil, err
		}
		days = append(days, day)
	}
	return days, rows.Err()
}

// A day's replacement and covered marks commit together. A failed generation
// exposes the previous snapshot plus still-uncovered details, never half a day.
func (s *Service) materializeSnapshotDay(ctx context.Context, day string, force bool, limit int, prices map[[2]string]pricing.ModelPrice, now time.Time) (count int, preserved bool, err error) {
	start, err := time.ParseInLocation("2006-01-02", day, core.TimeLocation)
	if err != nil {
		return 0, false, err
	}
	end := start.AddDate(0, 0, 1)
	tx, err := s.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_snapshot_days(day,details_complete,credential_covered,updated_at) SELECT ?,NOT EXISTS(SELECT 1 FROM usage_snapshots WHERE day=?),1,? ON CONFLICT(day) DO NOTHING`, day, day, core.DBTime(now)); err != nil {
		return 0, false, err
	}
	var complete, credCovered bool
	if err := tx.QueryRowContext(ctx, `SELECT details_complete, credential_covered FROM usage_snapshot_days WHERE day=?`, day).Scan(&complete, &credCovered); err != nil {
		return 0, false, err
	}
	preserved = force && !complete
	rebuild := force && complete
	query := usageRecordSelectSQL() + ` WHERE timestamp>=? AND timestamp<?`
	if !rebuild {
		query += ` AND snapshot_covered=0`
	}
	query += ` ORDER BY id`
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := tx.QueryContext(ctx, query, core.DBTime(start), core.DBTime(end))
	if err != nil {
		return 0, false, err
	}
	records, err := scanUsageRecords(rows)
	rows.Close()
	if err != nil {
		return 0, false, err
	}
	groups := map[snapshotKey][]snapshotBucket{}
	if rebuild {
		if _, err := tx.ExecContext(ctx, `DELETE FROM usage_snapshots WHERE day=?`, day); err != nil {
			return 0, false, err
		}
		if err := credentials.DeleteSnapshotDayTx(ctx, tx, day); err != nil {
			return 0, false, err
		}
	}
	for _, record := range records {
		if record.KeyHash == "" {
			var raw sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT raw_json FROM usage_record_payloads WHERE usage_record_id=?`, record.ID).Scan(&raw); err == nil && raw.Valid {
				record.RawJSON = raw.String
			}
		}
		key, err := snapshotRecordKey(record)
		if err != nil {
			return 0, false, err
		}
		buckets, index, err := snapshotRecordBucket(ctx, tx, groups, key, record, !rebuild, false)
		if err != nil {
			return 0, false, err
		}
		accumulateSnapshotRecord(&buckets[index], record, prices)
		groups[key] = buckets
	}
	if err := writeSnapshotGroups(ctx, tx, groups, now); err != nil {
		return 0, false, err
	}
	if rebuild || credCovered {
		if err := credentials.UpsertSnapshotRecordsTx(ctx, tx, day, records, prices, now, true); err != nil {
			return 0, false, err
		}
	}
	for s := 0; s < len(records); s += 1000 {
		e := min(s+1000, len(records))
		ids := make([]any, 0, e-s)
		for _, record := range records[s:e] {
			ids = append(ids, record.ID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE usage_records SET snapshot_covered=1 WHERE id IN (`+snapshotIDMarks(len(ids))+`)`, ids...); err != nil {
			return 0, false, err
		}
	}
	if rebuild {
		if _, err := tx.ExecContext(ctx, `UPDATE usage_snapshot_days SET credential_covered=1, updated_at=? WHERE day=?`, core.DBTime(now), day); err != nil {
			return 0, false, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE usage_snapshot_days SET updated_at=? WHERE day=?`, core.DBTime(now), day); err != nil {
			return 0, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	if len(records) > 0 || rebuild {
		s.rt.BumpUsageRev()
	}
	return len(records), preserved, nil
}

func snapshotRecordKey(r core.UsageRecord) (snapshotKey, error) {
	keyHash := r.KeyHash
	if keyHash == "" {
		normalized, err := normalizeUsage([]byte(r.RawJSON))
		if err != nil {
			return snapshotKey{}, err
		}
		keyHash = normalized.APIKeyHash
	}
	return snapshotKey{snapshotMidnight(r.Timestamp).Format("2006-01-02"), core.ValueOr(r.UsageUsername, ""), keyHash, core.ValueOr(r.Provider, ""), core.ValueOr(r.Model, ""), core.ValueOr(r.Endpoint, ""), strings.TrimSpace(r.PlanID)}, nil
}

func snapshotRecordBucket(ctx context.Context, tx *sql.Tx, groups map[snapshotKey][]snapshotBucket, key snapshotKey, r core.UsageRecord, load, required bool) ([]snapshotBucket, int, error) {
	buckets, loaded := groups[key]
	if !loaded && load {
		rows, err := tx.QueryContext(ctx, `
			SELECT failed, api_key_description, requests, input_tokens, output_tokens, cached_tokens,
			       cache_read_tokens, cache_creation_tokens, reasoning_tokens, total_tokens,
			       cost_usd, unpriced_count, ttft_sum, ttft_count, first_at, last_at, charges_json
			FROM usage_snapshots
			WHERE day=? AND usage_username=? AND api_key_hash=? AND provider=? AND model=? AND endpoint=? AND plan_id=?
		`, key.Day, key.User, key.Key, key.Provider, key.Model, key.Endpoint, key.PlanID)
		if err != nil {
			return nil, 0, err
		}
		for rows.Next() {
			var b snapshotBucket
			var firstStr, lastStr, chargesRaw string
			if err := rows.Scan(&b.Failed, &b.Description, &b.Requests, &b.Input, &b.Output, &b.Cached,
				&b.CacheRead, &b.CacheCreation, &b.Reasoning, &b.Total,
				&b.Cost, &b.Unpriced, &b.TTFTSum, &b.TTFTCount, &firstStr, &lastStr, &chargesRaw); err != nil {
				rows.Close()
				return nil, 0, err
			}
			if t, ok := core.ParseDBTime(firstStr); ok {
				b.First = t
			}
			if t, ok := core.ParseDBTime(lastStr); ok {
				b.Last = t
			}
			if strings.TrimSpace(chargesRaw) != "" {
				var charges map[string]snapshotCharge
				if err := json.Unmarshal([]byte(chargesRaw), &charges); err == nil {
					b.Charges = charges
				}
			}
			buckets = append(buckets, b)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, 0, err
		}
		rows.Close()
	}
	description := core.ValueOr(r.APIKeyDescription, "")
	for i := range buckets {
		if buckets[i].Failed == r.Failed && buckets[i].Description == description {
			return buckets, i, nil
		}
	}
	if required {
		return nil, 0, fmt.Errorf("covered request %d has no matching snapshot bucket", r.ID)
	}
	buckets = append(buckets, snapshotBucket{Failed: r.Failed, Description: description})
	return buckets, len(buckets) - 1, nil
}

func accumulateSnapshotRecord(b *snapshotBucket, r core.UsageRecord, prices map[[2]string]pricing.ModelPrice) {
	amount, missing := pricing.RecordCost(r, prices)
	b.Requests++
	b.Input += pricing.UsageAggregateInputTokens(r)
	b.Output += r.OutputTokens
	b.Cached += r.CachedTokens
	b.CacheRead += r.CacheReadTokens
	b.CacheCreation += r.CacheCreationTokens
	b.Reasoning += r.ReasoningTokens
	b.Total += pricing.UsageAggregateTotalTokens(r)
	b.Cost = core.MathRound(b.Cost+amount, 8)
	if missing {
		b.Unpriced++
	}
	if r.TTFTMS != nil && *r.TTFTMS > 0 {
		b.TTFTSum += *r.TTFTMS
		b.TTFTCount++
	}
	if b.First.IsZero() || r.Timestamp.Before(b.First) {
		b.First = r.Timestamp
	}
	if b.Last.IsZero() || !r.Timestamp.Before(b.Last) {
		b.Last = r.Timestamp
	}
}

func writeSnapshotGroups(ctx context.Context, tx *sql.Tx, groups map[snapshotKey][]snapshotBucket, now time.Time) error {
	if len(groups) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO usage_snapshots (
			day, usage_username, api_key_hash, provider, model, endpoint,
			failed, api_key_description, plan_id,
			requests, input_tokens, output_tokens, cached_tokens,
			cache_read_tokens, cache_creation_tokens, reasoning_tokens, total_tokens,
			cost_usd, unpriced_count, ttft_sum, ttft_count,
			first_at, last_at, charges_json, updated_at
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description, plan_id) DO UPDATE SET
			requests = excluded.requests,
			input_tokens = excluded.input_tokens,
			output_tokens = excluded.output_tokens,
			cached_tokens = excluded.cached_tokens,
			cache_read_tokens = excluded.cache_read_tokens,
			cache_creation_tokens = excluded.cache_creation_tokens,
			reasoning_tokens = excluded.reasoning_tokens,
			total_tokens = excluded.total_tokens,
			cost_usd = excluded.cost_usd,
			unpriced_count = excluded.unpriced_count,
			ttft_sum = excluded.ttft_sum,
			ttft_count = excluded.ttft_count,
			first_at = excluded.first_at,
			last_at = excluded.last_at,
			charges_json = excluded.charges_json,
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	nowStr := core.DBTime(now)
	formatOptionalTime := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return core.DBTime(t)
	}
	for key, buckets := range groups {
		for _, b := range buckets {
			chargesJSON := ""
			if len(b.Charges) > 0 {
				encoded, err := json.Marshal(b.Charges)
				if err != nil {
					return err
				}
				chargesJSON = string(encoded)
			}
			if _, err := stmt.ExecContext(ctx,
				key.Day, key.User, key.Key, key.Provider, key.Model, key.Endpoint,
				b.Failed, b.Description, key.PlanID,
				b.Requests, b.Input, b.Output, b.Cached,
				b.CacheRead, b.CacheCreation, b.Reasoning, b.Total,
				core.MathRound(b.Cost, 8), b.Unpriced, b.TTFTSum, b.TTFTCount,
				formatOptionalTime(b.First), formatOptionalTime(b.Last), chargesJSON, nowStr,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func snapshotIDMarks(count int) string { return strings.TrimSuffix(strings.Repeat("?,", count), ",") }
func snapshotCoverageByIDTx(ctx context.Context, tx *sql.Tx, records []core.UsageRecord) (map[int]bool, error) {
	result := map[int]bool{}
	if len(records) == 0 {
		return result, nil
	}
	ids := make([]any, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.ID)
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,snapshot_covered FROM usage_records WHERE id IN (`+snapshotIDMarks(len(ids))+`)`, ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var covered bool
		if err := rows.Scan(&id, &covered); err != nil {
			return nil, err
		}
		result[id] = covered
	}
	return result, rows.Err()
}

// One-time backfill for databases upgraded from credential_usage_totals where
// retained historical days already have snapshot_covered=1 in usage_records
// but no corresponding rows in credential_usage_snapshots yet.
func (s *Service) backfillCredentialSnapshots(ctx context.Context, now time.Time) error {
	var hasPending bool
	if err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_snapshot_days WHERE credential_covered=0)`).Scan(&hasPending); err != nil {
		return err
	}
	if !hasPending {
		return nil
	}
	if err := core.LockUsage(ctx, &s.rt.SnapshotMu); err != nil {
		return err
	}
	defer s.rt.SnapshotMu.Unlock()
	return s.backfillCredentialSnapshotsLocked(ctx, now)
}

func (s *Service) backfillCredentialSnapshotsLocked(ctx context.Context, now time.Time) error {
	rows, err := s.rt.DB.QueryContext(ctx, `SELECT day FROM usage_snapshot_days WHERE credential_covered=0 ORDER BY day`)
	if err != nil {
		return err
	}
	days := []string{}
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			rows.Close()
			return err
		}
		days = append(days, day)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(days) == 0 {
		return nil
	}
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return err
	}
	for _, day := range days {
		if err := s.backfillCredentialSnapshotDay(ctx, day, prices, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) backfillCredentialSnapshotDay(ctx context.Context, day string, prices map[[2]string]pricing.ModelPrice, now time.Time) error {
	start, err := time.ParseInLocation("2006-01-02", day, core.TimeLocation)
	if err != nil {
		return err
	}
	end := start.AddDate(0, 0, 1)
	if err := core.LockUsage(ctx, &s.rt.UsageMu); err != nil {
		return err
	}
	defer s.rt.UsageMu.Unlock()

	tx, err := s.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var credCovered bool
	if err := tx.QueryRowContext(ctx, `SELECT credential_covered FROM usage_snapshot_days WHERE day=?`, day).Scan(&credCovered); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if credCovered {
		return nil
	}
	if err := credentials.DeleteSnapshotDayTx(ctx, tx, day); err != nil {
		return err
	}
	lastID := 0
	const batchLimit = 1000
	for {
		rows, err := tx.QueryContext(ctx, usageRecordSelectSQL()+` WHERE timestamp>=? AND timestamp<? AND snapshot_covered=1 AND id>? ORDER BY id LIMIT ?`, core.DBTime(start), core.DBTime(end), lastID, batchLimit)
		if err != nil {
			return err
		}
		batch, err := scanUsageRecords(rows)
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		lastID = batch[len(batch)-1].ID
		if err := credentials.UpsertSnapshotRecordsTx(ctx, tx, day, batch, prices, now, true); err != nil {
			return err
		}
		if len(batch) < batchLimit {
			break
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE usage_snapshot_days SET credential_covered=1, updated_at=? WHERE day=?`, core.DBTime(now), day); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.rt.BumpUsageRev()
	return nil
}
