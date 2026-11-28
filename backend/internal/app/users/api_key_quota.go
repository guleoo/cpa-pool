package users

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/usage"
	"context"
	"database/sql"
	"errors"
	"log"
	"sync"
	"time"
)

// Identity survives key rotation. Charges are frozen independently of request
// retention, and only usage ingested after the first limit participates.
type APIKeyQuotaStatus struct {
	LimitUSD        *float64   `json:"limit_usd"`
	UsedUSD         float64    `json:"used_usd"`
	RemainingUSD    *float64   `json:"remaining_usd"`
	StartedAt       *time.Time `json:"started_at"`
	UnpricedRecords int        `json:"unpriced_records"`
	Exhausted       bool       `json:"exhausted"`
	SyncError       *string    `json:"sync_error"`
}

func (s *Service) apiKeyQuotaStatus(ctx context.Context, hash string) (APIKeyQuotaStatus, error) {
	var status APIKeyQuotaStatus
	var limit sql.NullFloat64
	var started, syncError sql.NullString
	err := s.rt.DB.QueryRowContext(ctx, `SELECT q.limit_usd,q.used_usd,CAST(q.started_at AS TEXT),q.unpriced_records,q.sync_error FROM api_key_quotas q JOIN api_key_quota_hashes h ON h.quota_id=q.id WHERE h.api_key_hash=?`, hash).Scan(&limit, &status.UsedUSD, &started, &status.UnpricedRecords, &syncError)
	if errors.Is(err, sql.ErrNoRows) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	if limit.Valid {
		v := limit.Float64
		status.LimitUSD = &v
		remaining := core.MathRound(max(0, v-status.UsedUSD), 8)
		status.RemainingUSD = &remaining
		status.Exhausted = status.UsedUSD >= v
	}
	status.StartedAt = core.TimePtr(started)
	status.SyncError = core.NullableString(syncError)
	return status, nil
}

func (s *Service) apiKeyQuotaAvailable(ctx context.Context, hash string) (bool, error) {
	status, err := s.apiKeyQuotaStatus(ctx, hash)
	return !status.Exhausted, err
}

func (s *Service) ensureAPIKeyQuotaTx(ctx context.Context, tx *sql.Tx, hash string) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT quota_id FROM api_key_quota_hashes WHERE api_key_hash=?`, hash).Scan(&id)
	if err == nil {
		var other bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM api_key_quota_hashes h JOIN user_api_keys k ON k.api_key_hash=h.api_key_hash WHERE h.quota_id=? AND h.api_key_hash<>?)`, id, hash).Scan(&other); err != nil {
			return "", err
		}
		if other {
			return "", core.ConflictError("此 API KEY 已被轮换，请使用其他值")
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO api_key_quotas(id) VALUES(?)`, hash); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,?)`, hash, hash)
	return hash, err
}

func (s *Service) setAPIKeyLimitTx(ctx context.Context, tx *sql.Tx, id string, limit *float64) error {
	limit, err := core.NormalizedQuotaAmount(limit)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE api_key_quotas SET limit_usd=?, started_at=CASE WHEN started_at IS NULL AND ? IS NOT NULL THEN ? ELSE started_at END WHERE id=?`, core.QuotaAmountArg(limit), core.QuotaAmountArg(limit), core.DBTime(time.Now()), id)
	return err
}

func (s *Service) rotateAPIKeyQuotaTx(ctx context.Context, tx *sql.Tx, oldHash, newHash string) error {
	id, err := s.ensureAPIKeyQuotaTx(ctx, tx, oldHash)
	if err != nil {
		return err
	}
	var other string
	err = tx.QueryRowContext(ctx, `SELECT quota_id FROM api_key_quota_hashes WHERE api_key_hash=?`, newHash).Scan(&other)
	if err == nil {
		if other != id {
			return core.ConflictError("此 API KEY 已关联其他密钥额度，请使用其他值")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) VALUES(?,?)`, newHash, id)
	return err
}

func (s *Service) updateAPIKeyQuota(ctx context.Context, userID int, hash string, limit *float64) (UserApiKeySummary, error) {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	limit, err := core.NormalizedQuotaAmount(limit)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	key, err := s.getAPIKey(ctx, hash)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	if key.UserID != userID {
		return UserApiKeySummary{}, core.NotFoundError("API KEY 不存在")
	}
	tx, err := s.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	defer tx.Rollback()
	id, err := s.ensureAPIKeyQuotaTx(ctx, tx, hash)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	if err = s.setAPIKeyLimitTx(ctx, tx, id, limit); err != nil {
		return UserApiKeySummary{}, err
	}
	if err = tx.Commit(); err != nil {
		return UserApiKeySummary{}, err
	}
	// Accounting is already committed. A failed CPA call is visible in status
	// and retried by the runner, without discarding the saved limit.
	_ = s.syncAPIKeyQuotas(ctx, id)
	s.rt.NotifyRouterDirty(ctx)
	return s.keySummaryByHash(ctx, hash, key.APIKey)
}

func (s *Service) applyAPIKeyQuotaCharge(ctx context.Context, r core.UsageRecord) error {
	return s.applyAPIKeyQuotaChargeWithPrices(ctx, r, nil)
}

func (s *Service) applyAPIKeyQuotaChargeWithPrices(ctx context.Context, r core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	hash := r.KeyHash
	if hash == "" {
		n, err := usage.NormalizeUsage([]byte(r.RawJSON))
		if err != nil {
			return err
		}
		hash = n.APIKeyHash
	}
	var id string
	err := s.rt.DB.QueryRowContext(ctx, `SELECT q.id FROM api_key_quotas q JOIN api_key_quota_hashes h ON h.quota_id=q.id JOIN usage_records r ON r.id=? WHERE h.api_key_hash=? AND q.started_at IS NOT NULL AND r.created_at>=q.started_at AND NOT EXISTS(SELECT 1 FROM api_key_quota_charges c WHERE c.dedupe_key=r.dedupe_key)`, r.ID, hash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	prices, err := s.deps.Usage.LoadPriceMapOnce(ctx, cachedPrices)
	if err != nil {
		return err
	}
	amount, unpriced := pricing.RecordCost(r, prices)
	amount = core.MathRound(amount, 8)
	if unpriced {
		amount = 0
	}
	tx, err := s.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO api_key_quota_charges(dedupe_key,quota_id,amount_usd,unpriced,created_at) VALUES(?,?,?,?,?) ON CONFLICT(dedupe_key) DO NOTHING`, r.DedupeKey, id, amount, unpriced, core.DBTime(time.Now()))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	unpricedCount := 0
	if unpriced {
		unpricedCount = 1
	}
	_, err = tx.ExecContext(ctx, `UPDATE api_key_quotas SET used_usd=ROUND(used_usd+?,8),unpriced_records=unpriced_records+? WHERE id=?`, amount, unpricedCount, id)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	var needsPause bool
	if err = s.rt.DB.QueryRowContext(ctx, `SELECT limit_usd IS NOT NULL AND used_usd>=limit_usd FROM api_key_quotas WHERE id=?`, id).Scan(&needsPause); err != nil {
		return err
	}
	if needsPause {
		_ = s.syncAPIKeyQuotas(ctx, id)
		s.rt.NotifyRouterDirty(ctx)
	}
	return nil
}

type keyQuotaSync struct {
	id, hash string
	raw      *string
	paused   bool
}

// Caller holds usageMu. Finish every DB read before remoteKeysMu: lifecycle
// transactions may hold SQLite's sole connection while waiting for that lock.
func (s *Service) syncAPIKeyQuotas(ctx context.Context, onlyID string) error {
	rows, err := s.rt.DB.QueryContext(ctx, `SELECT q.id,k.api_key_hash,k.api_key,k.user_id,q.limit_usd IS NOT NULL AND q.used_usd>=q.limit_usd FROM api_key_quotas q JOIN api_key_quota_hashes h ON h.quota_id=q.id JOIN user_api_keys k ON k.api_key_hash=h.api_key_hash WHERE (q.started_at IS NOT NULL OR q.remote_paused OR q.sync_error IS NOT NULL) AND (?='' OR q.id=?)`, onlyID, onlyID)
	if err != nil {
		return err
	}
	type binding struct {
		keyQuotaSync
		userID  int
		problem error
	}
	var bindings []binding
	for rows.Next() {
		var b binding
		var raw sql.NullString
		if err = rows.Scan(&b.id, &b.hash, &raw, &b.userID, &b.paused); err != nil {
			rows.Close()
			return err
		}
		b.raw = core.NullableString(raw)
		bindings = append(bindings, b)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(bindings) == 0 {
		return nil
	}
	for i := range bindings {
		user, e := s.getUser(ctx, bindings[i].userID)
		if e != nil {
			return e
		}
		bindings[i].paused = bindings[i].paused || user.DisabledAt != nil
	}
	cfg, err := s.rt.APIKeySyncConfig(ctx)
	if err == nil {
		s.rt.RemoteKeysMu.Lock()
		var keys []string
		keys, err = s.rt.RemoteAPIKeys(ctx, cfg)
		if err == nil {
			desired := make([]string, 0, len(keys))
			seen := map[string]bool{}
			changed := false
			for _, raw := range keys {
				hash := core.HashAPIKey(raw)
				remove := false
				for _, b := range bindings {
					if b.hash == hash && b.paused {
						remove = true
						break
					}
				}
				if remove {
					changed = true
					continue
				}
				desired = append(desired, raw)
				seen[hash] = true
			}
			for i := range bindings {
				b := &bindings[i]
				if !b.paused && !seen[b.hash] {
					if b.raw == nil {
						b.problem = errors.New("密钥值缺失，无法恢复，请重新绑定")
						continue
					}
					desired = append(desired, *b.raw)
					seen[b.hash] = true
					changed = true
				}
			}
			if err == nil && changed {
				err = s.rt.PutRemoteAPIKeys(ctx, cfg, desired)
			}
		}
		s.rt.RemoteKeysMu.Unlock()
	}
	var problems []error
	if err != nil {
		problems = append(problems, err)
	}
	for _, b := range bindings {
		issue := err
		if issue == nil {
			issue = b.problem
		}
		if b.problem != nil {
			problems = append(problems, b.problem)
		}
		if issue != nil {
			message := issue.Error()
			if len(message) > 1000 {
				message = message[:1000]
			}
			if _, e := s.rt.DB.ExecContext(ctx, `UPDATE api_key_quotas SET sync_error=? WHERE id=?`, message, b.id); e != nil {
				return e
			}
		} else {
			if _, e := s.rt.DB.ExecContext(ctx, `UPDATE api_key_quotas SET remote_paused=?,sync_error=NULL WHERE id=?`, b.paused, b.id); e != nil {
				return e
			}
		}
	}
	return errors.Join(problems...)
}

// Recover ingestion that committed its detail before a transient billing error.
// Uses the partial index on quota_settled = 0 so steady-state background ticks
// touch 0 rows instead of scanning usage_records.
func (s *Service) recoverQuotaCharges(ctx context.Context) error {
	rows, err := s.rt.DB.QueryContext(ctx, `SELECT id FROM usage_records WHERE quota_settled = 0 ORDER BY id LIMIT 500`)
	if err != nil {
		return err
	}
	var ids []int
	for rows.Next() {
		var id int
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, e := s.deps.Usage.GetUsageRecord(ctx, id)
		if e != nil {
			return e
		}
		if e = s.applyAPIKeyQuotaCharge(ctx, r); e != nil {
			return e
		}
		if e = s.applyQuotaCharge(ctx, r); e != nil {
			return e
		}
		if _, e = s.rt.DB.ExecContext(ctx, `UPDATE usage_records SET quota_settled = 1 WHERE id = ?`, id); e != nil {
			return e
		}
	}
	return nil
}

type APIKeyQuotaRunner struct {
	svc *Service
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func (r *APIKeyQuotaRunner) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			if ctx.Err() != nil {
				return
			}
			func() {
				runCtx, stop := context.WithTimeout(ctx, 25*time.Second)
				defer stop()

				// Fast lock-free pre-check on readConn so idle 30s ticks never
				// acquire usageMu.Lock() or block frontend reads / ingestion.
				var hasUnsettled, hasSyncTargets bool
				_ = r.svc.rt.ReadConn().QueryRowContext(runCtx, `SELECT EXISTS(SELECT 1 FROM usage_records WHERE quota_settled = 0)`).Scan(&hasUnsettled)
				_ = r.svc.rt.ReadConn().QueryRowContext(runCtx, `SELECT EXISTS(SELECT 1 FROM api_key_quotas WHERE started_at IS NOT NULL OR remote_paused OR sync_error IS NOT NULL)`).Scan(&hasSyncTargets)
				if !hasUnsettled && !hasSyncTargets {
					return
				}

				if hasUnsettled {
					r.svc.rt.UsageMu.Lock()
					if err := r.svc.recoverQuotaCharges(runCtx); err != nil && ctx.Err() == nil {
						log.Printf("recover API key billing: %v", err)
					}
					r.svc.rt.UsageMu.Unlock()
				}
				if hasSyncTargets {
					if err := r.svc.syncAPIKeyQuotasBackground(runCtx); err != nil && ctx.Err() == nil {
						log.Printf("sync API key quotas: %v", err)
					}
				}
			}()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
func (s *Service) syncAPIKeyQuotasBackground(ctx context.Context) error {
	// Read bindings under a brief read lock, perform remote CPA HTTP sync
	// WITHOUT holding usageMu so frontend pages and usage ingestion never stall,
	// then persist sync results directly.
	s.rt.UsageMu.Lock()
	rows, err := s.rt.DB.QueryContext(ctx, `SELECT q.id,k.api_key_hash,k.api_key,k.user_id,q.limit_usd IS NOT NULL AND q.used_usd>=q.limit_usd FROM api_key_quotas q JOIN api_key_quota_hashes h ON h.quota_id=q.id JOIN user_api_keys k ON k.api_key_hash=h.api_key_hash WHERE (q.started_at IS NOT NULL OR q.remote_paused OR q.sync_error IS NOT NULL)`)
	if err != nil {
		s.rt.UsageMu.Unlock()
		return err
	}
	type binding struct {
		keyQuotaSync
		userID  int
		problem error
	}
	var bindings []binding
	for rows.Next() {
		var b binding
		var raw sql.NullString
		if err = rows.Scan(&b.id, &b.hash, &raw, &b.userID, &b.paused); err != nil {
			rows.Close()
			s.rt.UsageMu.Unlock()
			return err
		}
		b.raw = core.NullableString(raw)
		bindings = append(bindings, b)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		s.rt.UsageMu.Unlock()
		return err
	}
	if len(bindings) == 0 {
		s.rt.UsageMu.Unlock()
		return nil
	}
	for i := range bindings {
		user, e := s.getUser(ctx, bindings[i].userID)
		if e != nil {
			s.rt.UsageMu.Unlock()
			return e
		}
		bindings[i].paused = bindings[i].paused || user.DisabledAt != nil
	}
	s.rt.UsageMu.Unlock()

	cfg, err := s.rt.APIKeySyncConfig(ctx)
	if err == nil {
		s.rt.RemoteKeysMu.Lock()
		var keys []string
		keys, err = s.rt.RemoteAPIKeys(ctx, cfg)
		if err == nil {
			desired := make([]string, 0, len(keys))
			seen := map[string]bool{}
			changed := false
			for _, raw := range keys {
				hash := core.HashAPIKey(raw)
				remove := false
				for _, b := range bindings {
					if b.hash == hash && b.paused {
						remove = true
						break
					}
				}
				if remove {
					changed = true
					continue
				}
				desired = append(desired, raw)
				seen[hash] = true
			}
			for i := range bindings {
				b := &bindings[i]
				if !b.paused && !seen[b.hash] {
					if b.raw == nil {
						b.problem = errors.New("密钥值缺失，无法恢复，请重新绑定")
						continue
					}
					desired = append(desired, *b.raw)
					seen[b.hash] = true
					changed = true
				}
			}
			if err == nil && changed {
				err = s.rt.PutRemoteAPIKeys(ctx, cfg, desired)
			}
		}
		s.rt.RemoteKeysMu.Unlock()
	}

	var problems []error
	if err != nil {
		problems = append(problems, err)
	}
	for _, b := range bindings {
		issue := err
		if issue == nil {
			issue = b.problem
		}
		if b.problem != nil {
			problems = append(problems, b.problem)
		}
		if issue != nil {
			message := issue.Error()
			if len(message) > 1000 {
				message = message[:1000]
			}
			if _, e := s.rt.DB.ExecContext(ctx, `UPDATE api_key_quotas SET sync_error=? WHERE id=?`, message, b.id); e != nil {
				return e
			}
		} else {
			if _, e := s.rt.DB.ExecContext(ctx, `UPDATE api_key_quotas SET remote_paused=?,sync_error=NULL WHERE id=?`, b.paused, b.id); e != nil {
				return e
			}
		}
	}
	return errors.Join(problems...)
}

func (r *APIKeyQuotaRunner) Stop() {
	if r.cancel != nil {
		r.cancel()
		r.wg.Wait()
	}
}
