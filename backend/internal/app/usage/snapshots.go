package usage

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/credentials"
	"context"
	"database/sql"
	"log"
	"strings"
	"sync"
	"time"
)

// Each columnar row in usage_snapshots holds one (day, user, key_hash, provider, model, endpoint, failed, description, plan_id) bucket.
type snapshotBucket struct {
	Failed                                                                      bool
	Requests, Input, Output, Cached, CacheRead, CacheCreation, Reasoning, Total int
	Cost                                                                        float64
	Unpriced                                                                    int
	TTFTSum                                                                     float64
	TTFTCount                                                                   int
	First, Last                                                                 time.Time
	Description                                                                 string
	Charges                                                                     map[string]snapshotCharge
}

type snapshotCharge struct {
	UserID                                    int
	Month                                     string
	Records, Unpriced                         int
	Amount, MonthlyDeducted, LifetimeDeducted float64
}

type snapshotKey struct{ Day, User, Key, Provider, Model, Endpoint, PlanID string }

func snapshotMidnight(now time.Time) time.Time {
	now = now.In(core.TimeLocation)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, core.TimeLocation)
}

func snapshotCutoff(now time.Time, days int) time.Time {
	return snapshotMidnight(now).AddDate(0, 0, -days)
}

// Archiving and ingestion share the lock through billing completion. Querying
// combined statistics uses RLock so the move cannot double-count or lose rows.
func (s *Service) archiveUsage(ctx context.Context, now time.Time) error {
	if err := core.LockUsage(ctx, &s.rt.SnapshotMu); err != nil {
		return err
	}
	defer s.rt.SnapshotMu.Unlock()
	cfg, err := s.rt.LoadConfig(ctx)
	if err != nil {
		return err
	}
	cutoff := snapshotCutoff(now, cfg.UsageRetentionDays)
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return err
	}
	lastID := 0
	for {
		if err := core.LockUsage(ctx, &s.rt.UsageMu); err != nil {
			return err
		}
		rows, err := s.rt.DB.QueryContext(ctx, usageRecordSelectSQL()+` WHERE timestamp<? AND id>? ORDER BY id LIMIT 1000`, core.DBTime(cutoff), lastID)
		if err != nil {
			s.rt.UsageMu.Unlock()
			return err
		}
		records, err := scanUsageRecords(rows)
		rows.Close()
		if err != nil {
			s.rt.UsageMu.Unlock()
			return err
		}
		if len(records) == 0 {
			s.rt.UsageMu.Unlock()
			return nil
		}
		lastID = records[len(records)-1].ID
		err = s.archiveUsageBatch(ctx, records, prices, now)
		s.rt.UsageMu.Unlock()
		if err != nil {
			return err
		}
	}
}

func (s *Service) archiveUsageBatch(ctx context.Context, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, now time.Time) (err error) {
	tx, err := s.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	coveredByID, err := snapshotCoverageByIDTx(ctx, tx, records)
	if err != nil {
		return err
	}

	ids := make([]any, 0, len(records))
	for _, r := range records {
		ids = append(ids, r.ID)
	}

	// Batch-detect any records in this batch with pending user/key billing.
	pendingBillingIDs := map[int]bool{}
	pendingRows, err := tx.QueryContext(ctx, `
		SELECT r.id FROM usage_records r WHERE r.id IN (`+snapshotIDMarks(len(ids))+`) AND (
			EXISTS(
				SELECT 1 FROM api_key_quota_hashes h JOIN api_key_quotas q ON q.id=h.quota_id
				WHERE h.api_key_hash=r.api_key_hash AND q.started_at IS NOT NULL AND r.created_at>=q.started_at
				  AND NOT EXISTS(SELECT 1 FROM api_key_quota_charges c WHERE c.dedupe_key=r.dedupe_key)
			) OR EXISTS(
				SELECT 1 FROM plan_members pm
				JOIN plans p ON p.id=pm.plan_id
				JOIN users u ON u.id=pm.user_id
				WHERE u.username=r.usage_username AND p.enabled=1 AND r.quota_settled=0
				  AND NOT EXISTS(SELECT 1 FROM plan_charges pc WHERE pc.dedupe_key=r.dedupe_key)
			)
		)
	`, ids...)
	if err != nil {
		return err
	}
	for pendingRows.Next() {
		var recID int
		if err := pendingRows.Scan(&recID); err != nil {
			pendingRows.Close()
			return err
		}
		pendingBillingIDs[recID] = true
	}
	if err := pendingRows.Err(); err != nil {
		pendingRows.Close()
		return err
	}
	pendingRows.Close()

	groups := map[snapshotKey][]snapshotBucket{}
	archivedRecords := make([]core.UsageRecord, 0, len(records))
	archivedIDs := make([]any, 0, len(records))
	archivedDays := map[string]bool{}

	for _, r := range records {
		covered, exists := coveredByID[r.ID]
		if !exists {
			continue
		}
		if pendingBillingIDs[r.ID] {
			continue
		}
		if r.KeyHash == "" {
			var raw sql.NullString
			if err := tx.QueryRowContext(ctx, `SELECT raw_json FROM usage_record_payloads WHERE usage_record_id=?`, r.ID).Scan(&raw); err == nil && raw.Valid {
				r.RawJSON = raw.String
			}
		}
		key, err := snapshotRecordKey(r)
		if err != nil {
			return err
		}
		buckets, index, err := snapshotRecordBucket(ctx, tx, groups, key, r, true, covered)
		if err != nil {
			return err
		}
		b := &buckets[index]
		if !covered {
			accumulateSnapshotRecord(b, r, prices)
		}
		groups[key] = buckets
		if _, err = tx.ExecContext(ctx, `INSERT INTO usage_archive_dedup(dedupe_key) VALUES (?)`, r.DedupeKey); err != nil {
			return err
		}
		archivedRecords = append(archivedRecords, r)
		archivedIDs = append(archivedIDs, r.ID)
		archivedDays[key.Day] = true
	}

	if len(archivedRecords) > 0 {
		dayCredCovered := make(map[string]bool, len(archivedDays))
		for day := range archivedDays {
			var credCovered bool
			if err := tx.QueryRowContext(ctx, `SELECT credential_covered FROM usage_snapshot_days WHERE day=?`, day).Scan(&credCovered); err == nil {
				dayCredCovered[day] = credCovered
			}
		}
		alreadySnapshotted := make(map[int]bool, len(archivedRecords))
		for _, r := range archivedRecords {
			day := snapshotMidnight(r.Timestamp).Format("2006-01-02")
			if coveredByID[r.ID] && dayCredCovered[day] {
				alreadySnapshotted[r.ID] = true
			}
		}
		if err = credentials.ArchiveUsageWithCoverage(ctx, tx, archivedRecords, alreadySnapshotted, prices, now); err != nil {
			return err
		}
		marks := snapshotIDMarks(len(archivedIDs))
		if _, err = tx.ExecContext(ctx, `DELETE FROM usage_record_payloads WHERE usage_record_id IN (`+marks+`)`, archivedIDs...); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM usage_records WHERE id IN (`+marks+`)`, archivedIDs...); err != nil {
			return err
		}
		nowStr := core.DBTime(now)
		for day := range archivedDays {
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_snapshot_days(day,details_complete,credential_covered,updated_at) VALUES(?,0,1,?) ON CONFLICT(day) DO UPDATE SET details_complete=0,updated_at=excluded.updated_at`, day, nowStr); err != nil {
				return err
			}
			if start, parseErr := time.ParseInLocation("2006-01-02", day, core.TimeLocation); parseErr == nil {
				end := start.AddDate(0, 0, 1)
				if err := credentials.ClearArchivedRecentTx(ctx, tx, day, start, end); err != nil {
					return err
				}
				if !dayCredCovered[day] {
					if _, err := tx.ExecContext(ctx, `UPDATE usage_snapshot_days SET credential_covered=1 WHERE day=? AND NOT EXISTS (SELECT 1 FROM usage_records WHERE snapshot_covered=1 AND timestamp>=? AND timestamp<?)`, day, core.DBTime(start), core.DBTime(end)); err != nil {
						return err
					}
				}
			}
		}
	}

	if err := writeSnapshotGroups(ctx, tx, groups, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(archivedRecords) > 0 {
		s.rt.BumpUsageRev()
	}
	return nil
}

func (s *Service) snapshotEndBoundary(ctx context.Context) (time.Time, bool, error) {
	var last sql.NullString
	if err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT max(day) FROM usage_snapshots`).Scan(&last); err != nil {
		return time.Time{}, false, err
	}
	if !last.Valid || strings.TrimSpace(last.String) == "" {
		return time.Time{}, false, nil
	}
	lastDay, err := time.ParseInLocation("2006-01-02", last.String, core.TimeLocation)
	if err != nil {
		return time.Time{}, false, err
	}
	return lastDay.AddDate(0, 0, 1), true, nil
}

func normalizeSnapshotFiltersWithBoundary(filters UsageFilters, endOfSnapshots time.Time, hasSnapshots bool) UsageFilters {
	if !hasSnapshots || filters.SourceKey != nil || filters.RequestID != nil {
		return filters
	}
	if filters.Start != nil && filters.Start.Before(endOfSnapshots) {
		day := snapshotMidnight(*filters.Start)
		filters.Start = &day
	}
	if filters.End != nil && filters.End.Before(endOfSnapshots) {
		day := snapshotMidnight(*filters.End)
		if !day.Equal(*filters.End) {
			day = day.AddDate(0, 0, 1)
		}
		filters.End = &day
	}
	return filters
}

// A daily bucket cannot answer a partial historical day. Normalize only the
// archived portion; the retained portion keeps its original time precision.
func (s *Service) normalizeSnapshotFilters(ctx context.Context, filters UsageFilters) (UsageFilters, error) {
	if filters.SourceKey != nil || filters.RequestID != nil {
		return filters, nil
	}
	endOfSnapshots, hasSnapshots, err := s.snapshotEndBoundary(ctx)
	if err != nil {
		return filters, err
	}
	return normalizeSnapshotFiltersWithBoundary(filters, endOfSnapshots, hasSnapshots), nil
}

func snapshotWhere(f UsageFilters) (string, []any) {
	clauses := []string{"1=1"}
	args := []any{}
	if f.Start != nil {
		clauses = append(clauses, "day>=?")
		args = append(args, snapshotMidnight(*f.Start).Format("2006-01-02"))
	}
	if f.End != nil {
		clauses = append(clauses, "day<?")
		args = append(args, f.End.In(core.TimeLocation).Format("2006-01-02"))
	}
	if f.UsageUsername != nil {
		clauses = append(clauses, "usage_username=?")
		args = append(args, *f.UsageUsername)
	}
	if f.UnknownUser {
		clauses = append(clauses, "TRIM(COALESCE(usage_username, '')) IN ('', '未绑定')")
	}
	if f.APIKeyHash != nil {
		clauses = append(clauses, "api_key_hash=?")
		args = append(args, *f.APIKeyHash)
	}
	if f.APIKeyDescription != nil {
		clauses = append(clauses, "api_key_description=?")
		args = append(args, *f.APIKeyDescription)
	}
	if f.UnknownKey {
		clauses = append(clauses, "TRIM(COALESCE(api_key_description, '')) IN ('', '未绑定')")
	}
	if f.Provider != nil {
		clauses = append(clauses, "provider=?")
		args = append(args, *f.Provider)
	}
	if f.Model != nil {
		clauses = append(clauses, "model=?")
		args = append(args, *f.Model)
	}
	if f.Endpoint != nil {
		clauses = append(clauses, "endpoint=?")
		args = append(args, *f.Endpoint)
	}
	if f.PlanID != nil {
		clauses = append(clauses, "plan_id=?")
		args = append(args, *f.PlanID)
	}
	if f.Failed != nil {
		clauses = append(clauses, "failed=?")
		args = append(args, *f.Failed)
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func (s *Service) streamSnapshotUsageRecords(ctx context.Context, f UsageFilters, visit func(core.UsageRecord)) error {
	if f.SourceKey != nil || f.RequestID != nil {
		return nil
	}
	where, args := snapshotWhere(f)
	query := `SELECT day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description, plan_id,
		requests, input_tokens, output_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens,
		reasoning_tokens, total_tokens, cost_usd, unpriced_count, ttft_sum, ttft_count, first_at, last_at
		FROM usage_snapshots ` + where + ` AND requests > 0`
	rows, err := s.rt.ReadConn().QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key snapshotKey
		var failed bool
		var desc, firstAtStr, lastAtStr string
		var requests, input, output, cached, cacheRead, cacheCreation, reasoning, total, unpriced, ttftCount int
		var cost, ttftSum float64
		if err := rows.Scan(&key.Day, &key.User, &key.Key, &key.Provider, &key.Model, &key.Endpoint, &failed, &desc, &key.PlanID,
			&requests, &input, &output, &cached, &cacheRead, &cacheCreation, &reasoning, &total,
			&cost, &unpriced, &ttftSum, &ttftCount, &firstAtStr, &lastAtStr); err != nil {
			return err
		}
		day, err := time.ParseInLocation("2006-01-02", key.Day, core.TimeLocation)
		if err != nil {
			return err
		}
		var firstPtr, lastPtr *time.Time
		if t, ok := core.ParseDBTime(firstAtStr); ok {
			firstPtr = &t
		}
		if t, ok := core.ParseDBTime(lastAtStr); ok {
			lastPtr = &t
		}
		c := cost
		ttft := ttftSum
		r := core.UsageRecord{
			Timestamp:           day,
			UsageUsername:       stringPtrNonEmpty(key.User),
			APIKeyDescription:   stringPtrNonEmpty(desc),
			KeyHash:             key.Key,
			PlanID:              key.PlanID,
			Provider:            stringPtrNonEmpty(key.Provider),
			Model:               stringPtrNonEmpty(key.Model),
			Endpoint:            stringPtrNonEmpty(key.Endpoint),
			Failed:              failed,
			Snapshot:            true,
			RecordCount:         requests,
			InputTokens:         input,
			OutputTokens:        output,
			CachedTokens:        cached,
			CacheReadTokens:     cacheRead,
			CacheCreationTokens: cacheCreation,
			ReasoningTokens:     reasoning,
			TotalTokens:         total,
			FrozenCostUSD:       &c,
			UnpricedCount:       unpriced,
			TTFTMS:              &ttft,
			TTFTSamples:         ttftCount,
			SnapshotFirstAt:     firstPtr,
			SnapshotLastAt:      lastPtr,
		}
		visit(r)
	}
	return rows.Err()
}

func (s *Service) snapshotUsageRecords(ctx context.Context, f UsageFilters) ([]core.UsageRecord, error) {
	result := []core.UsageRecord{}
	err := s.streamSnapshotUsageRecords(ctx, f, func(r core.UsageRecord) {
		result = append(result, r)
	})
	return result, err
}

func stringPtrNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type UsageSnapshotRunner struct {
	svc *Service
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
}

func (r *UsageSnapshotRunner) Start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done != nil {
		return
	}
	ctx, r.cancel = context.WithCancel(ctx)
	r.done = make(chan struct{})
	go func() {
		defer close(r.done)
		r.tick(ctx, time.Now())
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-timer.C:
				r.tick(ctx, now)
			}
		}
	}()
}
func (r *UsageSnapshotRunner) Stop() {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}
func snapshotDueDay(now time.Time, at string) (string, error) {
	clock, err := time.Parse("15:04", at)
	if err != nil {
		return "", err
	}
	day := snapshotMidnight(now)
	scheduled := day.Add(time.Duration(clock.Hour())*time.Hour + time.Duration(clock.Minute())*time.Minute)
	if now.Before(scheduled) {
		day = day.AddDate(0, 0, -1)
	}
	return day.Format("2006-01-02"), nil
}
func (r *UsageSnapshotRunner) tick(ctx context.Context, now time.Time) {
	if err := r.svc.backfillCredentialSnapshots(ctx, now); err != nil {
		r.logError(err)
		return
	}
	cfg, err := r.svc.rt.LoadConfig(ctx)
	if err != nil {
		r.logError(err)
		return
	}
	due, err := snapshotDueDay(now, cfg.UsageSnapshotTime)
	if err != nil {
		r.logError(err)
		return
	}
	var last string
	if err = r.svc.rt.ReadConn().QueryRowContext(ctx, `SELECT last_run_day FROM usage_snapshot_state WHERE id=1`).Scan(&last); err != nil {
		r.logError(err)
		return
	}
	if strings.Compare(last, due) >= 0 {
		return
	}
	cutoff := snapshotMidnight(now)
	if err = r.svc.buildDailyUsageSnapshots(ctx, cutoff, now); err != nil {
		r.logError(err)
		return
	}
	if err = r.svc.archiveUsage(ctx, now); err != nil {
		r.logError(err)
		return
	}
	_, err = r.svc.rt.DB.ExecContext(ctx, `UPDATE usage_snapshot_state SET last_run_day=? WHERE id=1`, due)
	if err != nil {
		r.logError(err)
	}
}
func (r *UsageSnapshotRunner) logError(err error) {
	if err != context.Canceled {
		log.Printf("usage snapshot: %v", err)
	}
}
