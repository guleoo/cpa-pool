package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A row has exactly six grouping dimensions. Status and historical display
// labels are measures inside the row; renaming a key never creates a new group.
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

type snapshotKey struct{ Day, User, Key, Provider, Model, Endpoint string }

func snapshotMidnight(now time.Time) time.Time {
	now = now.In(appTimeLocation)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, appTimeLocation)
}

func snapshotCutoff(now time.Time, days int) time.Time {
	return snapshotMidnight(now).AddDate(0, 0, -days)
}

// Archiving and ingestion share the lock through billing completion. Querying
// combined statistics uses it too so the move cannot double-count or lose rows.
func (a *App) archiveUsage(ctx context.Context, now time.Time) error {
	if err := lockUsageForCollector(ctx, &a.snapshotMu); err != nil {
		return err
	}
	defer a.snapshotMu.Unlock()
	cfg, err := a.loadConfig(ctx)
	if err != nil {
		return err
	}
	cutoff := snapshotCutoff(now, cfg.UsageRetentionDays)
	prices, err := a.priceMap(ctx)
	if err != nil {
		return err
	}
	lastID := 0
	for {
		if err := lockUsageForCollector(ctx, &a.usageMu); err != nil {
			return err
		}
		rows, err := a.db.QueryContext(ctx, usageRecordSelectSQL("raw_json")+` WHERE timestamp<? AND id>? ORDER BY id LIMIT 1000`, dbTime(cutoff), lastID)
		if err != nil {
			a.usageMu.Unlock()
			return err
		}
		records, err := scanUsageRecords(rows)
		rows.Close()
		if err != nil {
			a.usageMu.Unlock()
			return err
		}
		if len(records) == 0 {
			a.usageMu.Unlock()
			return nil
		}
		lastID = records[len(records)-1].ID
		err = a.archiveUsageBatch(ctx, records, prices, now)
		a.usageMu.Unlock()
		if err != nil {
			return err
		}
	}
}

func (a *App) archiveUsageBatch(ctx context.Context, records []UsageRecord, prices map[[2]string]ModelPrice, now time.Time) (err error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	coveredByID, err := snapshotCoverageByIDTx(ctx, tx, records)
	if err != nil {
		return err
	}
	groups := map[snapshotKey][]snapshotBucket{}
	for _, r := range records {
		covered, exists := coveredByID[r.ID]
		if !exists {
			continue
		}
		// Billing can fail independently of ingestion. Never remove a pending charge.
		var charge snapshotCharge
		var unpriced bool
		chargeErr := tx.QueryRowContext(ctx, `SELECT user_id, quota_month, amount_usd, monthly_deducted_usd, lifetime_deducted_usd, unpriced FROM user_quota_charges WHERE usage_record_id=?`, r.ID).Scan(&charge.UserID, &charge.Month, &charge.Amount, &charge.MonthlyDeducted, &charge.LifetimeDeducted, &unpriced)
		if chargeErr != nil && chargeErr != sql.ErrNoRows {
			return chargeErr
		}
		if chargeErr == sql.ErrNoRows && r.UsageUsername != nil {
			var limited bool
			e := tx.QueryRowContext(ctx, `SELECT (u.quota_lifetime_usd IS NOT NULL OR u.quota_monthly_usd IS NOT NULL)
 AND (u.quota_started_at IS NULL OR r.created_at >= u.quota_started_at)
 FROM users u JOIN usage_records r ON r.id=? WHERE u.username=?`, r.ID, *r.UsageUsername).Scan(&limited)
			if e != nil && e != sql.ErrNoRows {
				return e
			}
			if limited {
				continue
			}
		}
		key, err := snapshotRecordKey(r)
		if err != nil {
			return err
		}
		keyHash := key.Key
		var pendingKeyCharge bool
		if e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM api_key_quota_hashes h JOIN api_key_quotas q ON q.id=h.quota_id JOIN usage_records r ON r.id=? WHERE h.api_key_hash=? AND q.started_at IS NOT NULL AND r.created_at>=q.started_at AND NOT EXISTS(SELECT 1 FROM api_key_quota_charges c WHERE c.dedupe_key=r.dedupe_key))`, r.ID, keyHash).Scan(&pendingKeyCharge); e != nil {
			return e
		}
		if pendingKeyCharge {
			continue
		}
		buckets, index, err := snapshotRecordBucket(ctx, tx, groups, key, r, true, covered)
		if err != nil {
			return err
		}
		b := &buckets[index]
		if !covered {
			accumulateSnapshotRecord(b, r, prices)
		}
		if chargeErr == nil {
			if b.Charges == nil {
				b.Charges = map[string]snapshotCharge{}
			}
			ck := strconv.Itoa(charge.UserID) + ":" + charge.Month
			old := b.Charges[ck]
			old.UserID = charge.UserID
			old.Month = charge.Month
			old.Records++
			old.Amount = mathRound(old.Amount+charge.Amount, 8)
			old.MonthlyDeducted = mathRound(old.MonthlyDeducted+charge.MonthlyDeducted, 8)
			old.LifetimeDeducted = mathRound(old.LifetimeDeducted+charge.LifetimeDeducted, 8)
			if unpriced {
				old.Unpriced++
			}
			b.Charges[ck] = old
		}
		groups[key] = buckets
		if _, err = tx.ExecContext(ctx, `INSERT INTO usage_archive_dedup(dedupe_key) VALUES (?)`, r.DedupeKey); err != nil {
			return err
		}
		if err = archiveCredentialUsage(ctx, tx, []UsageRecord{r}, prices); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM user_quota_charges WHERE usage_record_id=?`, r.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_snapshot_days(day,details_complete,updated_at) VALUES(?,0,?) ON CONFLICT(day) DO UPDATE SET details_complete=0,updated_at=excluded.updated_at`, key.Day, dbTime(now)); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM usage_records WHERE id=?`, r.ID); err != nil {
			return err
		}
	}
	if err := writeSnapshotGroups(ctx, tx, groups, now); err != nil {
		return err
	}
	return tx.Commit()
}

// A daily bucket cannot answer a partial historical day. Normalize only the
// archived portion; the retained portion keeps its original time precision.
func (a *App) normalizeSnapshotFilters(ctx context.Context, filters UsageFilters) (UsageFilters, error) {
	if filters.SourceKey != nil || filters.RequestID != nil {
		return filters, nil
	}
	var last sql.NullString
	if err := a.db.QueryRowContext(ctx, `SELECT max(day) FROM usage_snapshots`).Scan(&last); err != nil {
		return filters, err
	}
	if !last.Valid {
		return filters, nil
	}
	lastDay, err := time.ParseInLocation("2006-01-02", last.String, appTimeLocation)
	if err != nil {
		return filters, err
	}
	endOfSnapshots := lastDay.AddDate(0, 0, 1)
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
	return filters, nil
}

func (a *App) snapshotUsageRecords(ctx context.Context, f UsageFilters) ([]UsageRecord, error) {
	if f.SourceKey != nil || f.RequestID != nil {
		return nil, nil
	}
	query := `SELECT day,usage_username,api_key_hash,provider,model,endpoint,aggregates_json FROM usage_snapshots WHERE 1=1`
	args := []any{}
	if f.Start != nil {
		query += ` AND day>=?`
		args = append(args, snapshotMidnight(*f.Start).Format("2006-01-02"))
	}
	if f.End != nil {
		query += ` AND day<?`
		args = append(args, f.End.In(appTimeLocation).Format("2006-01-02"))
	}
	if f.UsageUsername != nil {
		query += ` AND usage_username=?`
		args = append(args, *f.UsageUsername)
	}
	if f.UnknownUser {
		query += ` AND TRIM(COALESCE(usage_username, '')) IN ('', '未绑定')`
	}
	if f.APIKeyHash != nil {
		query += ` AND api_key_hash=?`
		args = append(args, *f.APIKeyHash)
	}
	if f.Provider != nil {
		query += ` AND provider=?`
		args = append(args, *f.Provider)
	}
	if f.Model != nil {
		query += ` AND model=?`
		args = append(args, *f.Model)
	}
	if f.Endpoint != nil {
		query += ` AND endpoint=?`
		args = append(args, *f.Endpoint)
	}
	query += ` ORDER BY day,usage_username,api_key_hash,provider,model,endpoint`
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []UsageRecord{}
	for rows.Next() {
		var key snapshotKey
		var raw string
		if err := rows.Scan(&key.Day, &key.User, &key.Key, &key.Provider, &key.Model, &key.Endpoint, &raw); err != nil {
			return nil, err
		}
		var buckets []snapshotBucket
		if err := json.Unmarshal([]byte(raw), &buckets); err != nil {
			return nil, err
		}
		day, err := time.ParseInLocation("2006-01-02", key.Day, appTimeLocation)
		if err != nil {
			return nil, err
		}
		for _, b := range buckets {
			if b.Requests == 0 || (f.Failed != nil && *f.Failed != b.Failed) {
				continue
			}
			if f.APIKeyDescription != nil && b.Description != *f.APIKeyDescription {
				continue
			}
			if f.UnknownKey && strings.TrimSpace(b.Description) != "" && strings.TrimSpace(b.Description) != "未绑定" {
				continue
			}
			cost := b.Cost
			ttft := b.TTFTSum
			r := UsageRecord{Timestamp: day, UsageUsername: stringPtrNonEmpty(key.User), APIKeyDescription: stringPtrNonEmpty(b.Description), KeyHash: key.Key,
				Provider: stringPtrNonEmpty(key.Provider), Model: stringPtrNonEmpty(key.Model), Endpoint: stringPtrNonEmpty(key.Endpoint), Failed: b.Failed, Snapshot: true, RecordCount: b.Requests,
				InputTokens: b.Input, OutputTokens: b.Output, CachedTokens: b.Cached, CacheReadTokens: b.CacheRead, CacheCreationTokens: b.CacheCreation,
				ReasoningTokens: b.Reasoning, TotalTokens: b.Total, FrozenCostUSD: &cost, UnpricedCount: b.Unpriced, TTFTMS: &ttft, TTFTSamples: b.TTFTCount, SnapshotFirstAt: &b.First, SnapshotLastAt: &b.Last}
			result = append(result, r)
		}
	}
	return result, rows.Err()
}

func stringPtrNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type UsageSnapshotRunner struct {
	app    *App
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
		// Covered flags and snapshot rows commit together, so catch-up can run
		// without blocking HTTP startup or exposing overlapping statistics.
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
	cfg, err := r.app.loadConfig(ctx)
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
	if err = r.app.db.QueryRowContext(ctx, `SELECT last_run_day FROM usage_snapshot_state WHERE id=1`).Scan(&last); err != nil {
		r.logError(err)
		return
	}
	if strings.Compare(last, due) >= 0 {
		return
	}
	cutoff := snapshotMidnight(now)
	if err = r.app.buildDailyUsageSnapshots(ctx, cutoff, now); err != nil {
		r.logError(err)
		return
	}
	if err = r.app.archiveUsage(ctx, now); err != nil {
		r.logError(err)
		return
	}
	_, err = r.app.db.ExecContext(ctx, `UPDATE usage_snapshot_state SET last_run_day=? WHERE id=1`, due)
	if err != nil {
		r.logError(err)
	}
}
func (r *UsageSnapshotRunner) logError(err error) {
	if err != context.Canceled {
		log.Printf("usage snapshot: %v", err)
	}
}
