package app

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
)

type unboundAPIKeySummary struct {
	Hash     string  `json:"api_key_hash"`
	Preview  string  `json:"api_key_preview"`
	Requests int64   `json:"request_count"`
	First    *string `json:"first_seen_at"`
	Last     *string `json:"last_seen_at"`
}

func (a *App) handleUnboundAPIKeys(w http.ResponseWriter, r *http.Request) error {
	if err := requireMethod(r, http.MethodGet); err != nil {
		return err
	}
	items, err := a.unboundAPIKeys(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
func (a *App) handleDeleteUnboundAPIKey(w http.ResponseWriter, r *http.Request, hash string) error {
	if err := requireMethod(r, http.MethodDelete); err != nil {
		return err
	}
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != 32 || hash != strings.ToLower(hash) {
		return validationError("API KEY Hash 无效")
	}
	if r.URL.Query().Get("confirm_hash") != hash {
		return validationError("请确认删除指定的 CPA API KEY")
	}
	if err := a.deleteUnboundAPIKey(r.Context(), hash); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Also protect rotated hashes that still belong to a currently bound quota
// identity. Removing an old remote key here must never bypass its owner.
func (a *App) protectedUnboundKeyHashes(ctx context.Context) (map[string]bool, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT api_key_hash FROM user_api_keys UNION SELECT old.api_key_hash FROM api_key_quota_hashes old JOIN api_key_quota_hashes current ON current.quota_id=old.quota_id JOIN user_api_keys binding ON binding.api_key_hash=current.api_key_hash`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hashes := map[string]bool{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		hashes[hash] = true
	}
	return hashes, rows.Err()
}

func (a *App) unboundAPIKeys(ctx context.Context) ([]unboundAPIKeySummary, error) {
	cfg, err := a.apiKeySyncConfig(ctx)
	if err != nil {
		return nil, err
	}
	bound, err := a.protectedUnboundKeyHashes(ctx)
	if err != nil {
		return nil, err
	}
	history, err := a.unboundAPIKeyHistory(ctx)
	if err != nil {
		return nil, err
	}
	// No DB access or usageMu while waiting for remoteKeysMu or the network.
	a.runtime().RemoteKeysMu.Lock()
	keys, err := a.strictUnboundRemoteAPIKeys(ctx, cfg)
	a.runtime().RemoteKeysMu.Unlock()
	if err != nil {
		return nil, err
	}
	items := []unboundAPIKeySummary{}
	seen := map[string]bool{}
	for _, key := range keys {
		hash := hashAPIKey(key)
		if bound[hash] || seen[hash] {
			continue
		}
		seen[hash] = true
		item := history[hash]
		item.Hash = hash
		if len(key) <= 12 {
			item.Preview = "****"
		} else {
			item.Preview = maskSecret(&key)
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		left, right := "", ""
		if items[i].Last != nil {
			left = *items[i].Last
		}
		if items[j].Last != nil {
			right = *items[j].Last
		}
		if left == right {
			return items[i].Hash < items[j].Hash
		}
		return left > right
	})
	return items, nil
}

// One read transaction keeps detail/snapshot moves consistent. Current remote
// keys are left-joined to these counters; historical-only keys stay historical.
func (a *App) unboundAPIKeyHistory(ctx context.Context) (map[string]unboundAPIKeySummary, error) {
	tx, err := a.readConn().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `
 WITH detail_totals AS (
 SELECT api_key_hash,COUNT(*) AS requests,
 MIN((julianday(timestamp)-2440587.5)*86400.0) AS first_seen,
 MAX((julianday(timestamp)-2440587.5)*86400.0) AS last_seen
 FROM usage_records WHERE snapshot_covered=0 AND api_key_hash<>'' GROUP BY api_key_hash
 ), snapshot_totals AS (
 SELECT api_key_hash,SUM(requests) AS requests,
 MIN(CASE WHEN first_at<>'' THEN (julianday(first_at)-2440587.5)*86400.0 END) AS first_seen,
 MAX(CASE WHEN last_at<>'' THEN (julianday(last_at)-2440587.5)*86400.0 END) AS last_seen
 FROM usage_snapshots
 WHERE api_key_hash<>'' AND requests>0 GROUP BY api_key_hash
 ), observed AS (SELECT * FROM detail_totals UNION ALL SELECT * FROM snapshot_totals)
 SELECT api_key_hash,SUM(requests),MIN(first_seen),MAX(last_seen) FROM observed GROUP BY api_key_hash`)
	if err != nil {
		return nil, err
	}
	items := map[string]unboundAPIKeySummary{}
	for rows.Next() {
		var item unboundAPIKeySummary
		var first, last sql.NullFloat64
		if err := rows.Scan(&item.Hash, &item.Requests, &first, &last); err != nil {
			rows.Close()
			return nil, err
		}
		item.First = unboundKeyTime(first)
		item.Last = unboundKeyTime(last)
		items[item.Hash] = item
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return items, nil
}

func (a *App) deleteUnboundAPIKey(ctx context.Context, hash string) error {
	// Existing key lifecycle order is usageMu -> all DB reads -> remoteKeysMu.
	// Holding usageMu stops a concurrent Helper bind/rotate between the check and
	// remote removal. No database connection is held while the remote lock waits.
	a.runtime().UsageMu.Lock()
	defer a.runtime().UsageMu.Unlock()
	cfg, err := a.apiKeySyncConfig(ctx)
	if err != nil {
		return err
	}
	protected, err := a.protectedUnboundKeyHashes(ctx)
	if err != nil {
		return err
	}
	if protected[hash] {
		return conflictError("API KEY 已绑定用户或属于已绑定密钥的轮换记录，不能在此删除")
	}
	a.runtime().RemoteKeysMu.Lock()
	defer a.runtime().RemoteKeysMu.Unlock()
	syncCtx, cancel := context.WithTimeout(ctx, apiKeySyncTimeout)
	defer cancel()
	keys, err := a.strictUnboundRemoteAPIKeys(syncCtx, cfg)
	if err != nil {
		return err
	}
	next := make([]string, 0, len(keys))
	matches := 0
	for _, key := range keys {
		if hashAPIKey(key) == hash {
			matches++
		} else {
			next = append(next, key)
		}
	}
	if matches == 0 {
		return nil
	} // Idempotence requires a successfully read valid list.
	if matches != 1 {
		return conflictError("CPA 中存在重复的目标 API KEY，请先检查密钥配置")
	}
	if err := a.putRemoteAPIKeys(syncCtx, cfg, next); err != nil {
		return err
	}
	actual, err := a.strictUnboundRemoteAPIKeys(syncCtx, cfg)
	if err != nil {
		return err
	}
	if !sameUnboundRemoteKeys(actual, next) {
		return conflictError("CPA API KEY 删除结果与预期不一致，请刷新后检查")
	}
	return nil
}
func sameUnboundRemoteKeys(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := map[string]int{}
	for _, key := range left {
		counts[key]++
	}
	for _, key := range right {
		counts[key]--
		if counts[key] < 0 {
			return false
		}
	}
	return true
}

// The general sync parser tolerates unknown payloads. A destructive operation
// must distinguish a verified empty array from malformed/missing list data,
// and retain every original complete key without trimming or dropping entries.
func (a *App) strictUnboundRemoteAPIKeys(ctx context.Context, cfg AppConfig) ([]string, error) {
	response, payload, err := doJSON(ctx, httpClient(apiKeySyncTimeout), http.MethodGet, makeURL(cfg.Collector.CLIProxyURL, "/v0/management/api-keys", nil), managementHeaders(cfg.Collector.ManagementKey), nil)
	if err != nil {
		return nil, remoteAPIKeyError("读取 CPA API KEY", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, validationError("读取 CPA API KEY 失败，请检查 CPA 管理接口")
	}
	var value any
	if json.Unmarshal(payload, &value) != nil {
		return nil, validationError("CPA API KEY 列表格式无效")
	}
	for depth := 0; depth < 5; depth++ {
		if values, ok := value.([]any); ok {
			keys := make([]string, 0, len(values))
			for _, entry := range values {
				key, ok := entry.(string)
				if !ok || strings.TrimSpace(key) == "" {
					return nil, validationError("CPA API KEY 列表格式无效")
				}
				keys = append(keys, key)
			}
			return keys, nil
		}
		object, ok := value.(map[string]any)
		if !ok {
			break
		}
		found := false
		for _, field := range []string{"api-keys", "api_keys", "items", "value", "data"} {
			if child, ok := object[field]; ok {
				value = child
				found = true
				break
			}
		}
		if !found {
			break
		}
	}
	return nil, validationError("CPA API KEY 列表格式无效")
}
func unboundKeyTime(value sql.NullFloat64) *string {
	if !value.Valid {
		return nil
	}
	seconds := int64(value.Float64)
	nanos := int64((value.Float64 - float64(seconds)) * 1e9)
	formatted := apiDateTime(time.Unix(seconds, nanos))
	return &formatted
}

type unboundAPIKeyBindPayload struct {
	UserID      int    `json:"user_id"`
	Description string `json:"description"`
}

func (a *App) handleBindUnboundAPIKey(w http.ResponseWriter, r *http.Request, hash string) error {
	if err := requireMethod(r, http.MethodPost); err != nil {
		return err
	}
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != 32 || hash != strings.ToLower(hash) {
		return validationError("API KEY Hash 无效")
	}
	var payload unboundAPIKeyBindPayload
	if err := decodeJSON(r, &payload); err != nil {
		return err
	}
	if err := a.bindUnboundAPIKey(r.Context(), hash, payload); err != nil {
		return err
	}
	// The native key is resolved only on the server. Never serialize the existing
	// UserApiKeySummary here: that DTO includes the complete credential.
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *App) bindUnboundAPIKey(ctx context.Context, hash string, payload unboundAPIKeyBindPayload) error {
	description := strings.TrimSpace(payload.Description)
	if payload.UserID <= 0 || description == "" {
		return validationError("请选择用户并填写 API KEY 描述")
	}
	a.runtime().UsageMu.Lock()
	defer a.runtime().UsageMu.Unlock()
	user, err := a.getActiveUser(ctx, payload.UserID)
	if err != nil {
		return err
	}
	if err := a.ensureUserQuotaReadyForKeys(ctx, user.ID); err != nil {
		return err
	}
	cfg, err := a.apiKeySyncConfig(ctx)
	if err != nil {
		return err
	}
	protected, err := a.protectedUnboundKeyHashes(ctx)
	if err != nil {
		return err
	}
	if protected[hash] {
		return conflictError("API KEY 已绑定用户或属于已绑定密钥的轮换记录，不能在此绑定")
	}
	// Read current native keys under the sync lock, but release it before the
	// upsert's DB transaction. usageMu still excludes concurrent Helper binds,
	// rotations, ingestion and unbound-key deletions throughout the operation.
	a.runtime().RemoteKeysMu.Lock()
	syncCtx, cancel := context.WithTimeout(ctx, apiKeySyncTimeout)
	keys, err := a.strictUnboundRemoteAPIKeys(syncCtx, cfg)
	cancel()
	a.runtime().RemoteKeysMu.Unlock()
	if err != nil {
		return err
	}
	nativeKey, matches := "", 0
	for _, key := range keys {
		if hashAPIKey(key) == hash {
			nativeKey = key
			matches++
		}
	}
	if matches == 0 {
		return notFoundError("CPA 中已不存在该未绑定 API KEY，请刷新列表")
	}
	if matches != 1 {
		return conflictError("CPA 中存在重复的目标 API KEY，请先检查密钥配置")
	}
	// Reuse binding persistence and quota identity preservation. Historical owner
	// snapshots and all posted balance/key charges deliberately remain untouched.
	err = a.upsertUserAPIKey(ctx, user.ID, hash, nativeKey, description)
	if err == nil {
		a.bumpUsageRev()
		a.bumpRouterRulesAndPushAsync(ctx)
	}
	return err
}
