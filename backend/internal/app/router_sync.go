package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/pool"
)

type RouterRuleTarget = pool.RouteTarget

type RouterKeyRule struct {
	UserID   int                `json:"user_id"`
	Username string             `json:"username"`
	Targets  []RouterRuleTarget `json:"targets"`
}

type RouterRulesSnapshot struct {
	Version             int64                    `json:"version"`
	GeneratedAt         string                   `json:"generated_at"`
	DefaultAllowUnbound bool                     `json:"default_allow_unbound"`
	Keys                map[string]RouterKeyRule `json:"keys"`
}

type RouterSyncStatusView struct {
	SyncToken           string  `json:"sync_token"`
	PluginPushURL       string  `json:"plugin_push_url"`
	DefaultAllowUnbound bool    `json:"default_allow_unbound"`
	RulesVersion        int64   `json:"rules_version"`
	ActiveKeyCount      int     `json:"active_key_count"`
	EligibleKeyCount    int     `json:"eligible_key_count"`
	LastPushAt          *string `json:"last_push_at"`
	LastPushError       *string `json:"last_push_error"`
	ConfigYAMLSnippet   string  `json:"config_yaml_snippet"`
}

type routerSyncUpdatePayload struct {
	PluginPushURL       *string `json:"plugin_push_url"`
	DefaultAllowUnbound *bool   `json:"default_allow_unbound"`
	RotateToken         bool    `json:"rotate_token"`
}

type cachedRouterSnapshot struct {
	syncToken    string
	rulesVersion int64
	etag         string
	snap         RouterRulesSnapshot
	rawJSON      []byte
	activeKeyCnt int
	eligibleCnt  int
	nextBoundary time.Time
}

// cpaCallerScope computes the exact deterministic caller_scope handle that
// CLIProxyAPI v8 attaches to request metadata["caller_scope"] for a client API key.
func cpaCallerScope(apiKey string) string {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("cli-proxy-api:caller-scope:v1\x00" + apiKey))
	return hex.EncodeToString(sum[:])
}

type routerSyncSettingsRecord struct {
	SyncToken           string
	PluginPushURL       string
	DefaultAllowUnbound bool
	RulesVersion        int64
	LastPushAt          *time.Time
	LastPushError       *string
}

func (a *App) invalidateRouterSnapshotCache() {
	a.routerCacheMu.Lock()
	a.routerCacheGen++
	a.routerCache = nil
	a.routerCacheMu.Unlock()
}

func (a *App) ensureRouterSyncSettings(ctx context.Context) (routerSyncSettingsRecord, error) {
	var rec routerSyncSettingsRecord
	var lastPush, lastErr sql.NullString
	err := a.readConn().QueryRowContext(ctx, `
		SELECT sync_token, plugin_push_url, default_allow_unbound, rules_version,
		       CAST(last_push_at AS TEXT), last_push_error
		FROM router_sync_settings WHERE id = 1
	`).Scan(&rec.SyncToken, &rec.PluginPushURL, &rec.DefaultAllowUnbound, &rec.RulesVersion, &lastPush, &lastErr)
	if errors.Is(err, sql.ErrNoRows) {
		token, genErr := createSecret()
		if genErr != nil {
			return routerSyncSettingsRecord{}, genErr
		}
		nowStr := dbTime(time.Now())
		_, err = a.db.ExecContext(ctx, `
			INSERT OR IGNORE INTO router_sync_settings (id, sync_token, plugin_push_url, default_allow_unbound, rules_version, updated_at)
			VALUES (1, ?, '', 0, 1, ?)
		`, token, nowStr)
		if err != nil {
			return routerSyncSettingsRecord{}, err
		}
		return routerSyncSettingsRecord{SyncToken: token, RulesVersion: 1}, nil
	}
	if err != nil {
		return routerSyncSettingsRecord{}, err
	}
	rec.LastPushAt = timePtr(lastPush)
	rec.LastPushError = nullableString(lastErr)
	if strings.TrimSpace(rec.SyncToken) == "" {
		token, genErr := createSecret()
		if genErr != nil {
			return routerSyncSettingsRecord{}, genErr
		}
		rec.SyncToken = token
		_, _ = a.db.ExecContext(ctx, `UPDATE router_sync_settings SET sync_token = ?, updated_at = ? WHERE id = 1`, token, dbTime(time.Now()))
	}
	if rec.RulesVersion <= 0 {
		rec.RulesVersion = 1
	}
	return rec, nil
}

func earliestPlanTransitionBoundary(plans []planRecord, windowsByRes map[string]map[string]PoolResourceWindow, now time.Time) time.Time {
	var earliest time.Time
	consider := func(t time.Time) {
		if t.IsZero() || !t.After(now) {
			return
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	for _, p := range plans {
		if !p.Enabled {
			continue
		}
		if p.StartsAt != nil {
			consider(*p.StartsAt)
		}
		if p.EndsAt != nil {
			consider(*p.EndsAt)
		}
		_, _, endAt, _ := resolvePlanCycle(p, windowsByRes, now)
		consider(endAt)
	}
	return earliest
}

func (a *App) buildRouterRulesSnapshotFromData(
	ctx context.Context,
	settings routerSyncSettingsRecord,
	plans []planRecord,
	membersByPlan map[int][]planMemberRecord,
	resByKey map[string]pool.PoolResource,
	windowsByRes map[string]map[string]PoolResourceWindow,
	now time.Time,
) (RouterRulesSnapshot, int, time.Time, error) {
	reg := a.adapters()
	targetsByUser := map[int][]RouterRuleTarget{}
	for _, p := range plans {
		if !p.Enabled {
			continue
		}
		row := buildPlanRow(p, membersByPlan[p.ID], resByKey, windowsByRes, now)
		if !row.ActiveNow {
			continue
		}
		res, ok := resByKey[p.ResourceKey]
		if !ok {
			res = fallbackPoolResourceForPlan(p)
		}
		for _, m := range row.Members {
			if m.Disabled || m.Exhausted || m.RemainingUSD <= 0 {
				continue
			}
			target := reg.BuildRouteTarget(res, row.ID, row.Name, m.RemainingUSD)
			targetsByUser[m.UserID] = append(targetsByUser[m.UserID], target)
		}
	}
	for uid := range targetsByUser {
		sort.Slice(targetsByUser[uid], func(i, j int) bool {
			if targetsByUser[uid][i].PlanID != targetsByUser[uid][j].PlanID {
				return targetsByUser[uid][i].PlanID < targetsByUser[uid][j].PlanID
			}
			return targetsByUser[uid][i].ResourceKey < targetsByUser[uid][j].ResourceKey
		})
	}

	keyRows, err := a.readConn().QueryContext(ctx, `
		SELECT k.user_id, u.username, k.api_key, k.api_key_hash,
		       COALESCE(q.limit_usd IS NOT NULL AND q.used_usd >= q.limit_usd, 0) AS key_exhausted
		FROM user_api_keys k
		JOIN users u ON u.id = k.user_id
		LEFT JOIN api_key_quota_hashes qh ON qh.api_key_hash = k.api_key_hash
		LEFT JOIN api_key_quotas q ON q.id = qh.quota_id
		WHERE u.disabled_at IS NULL
	`)
	if err != nil {
		return RouterRulesSnapshot{}, 0, time.Time{}, err
	}
	defer keyRows.Close()

	keys := map[string]RouterKeyRule{}
	eligibleCount := 0
	for keyRows.Next() {
		var userID int
		var username, apiKeyHash string
		var apiKey sql.NullString
		var keyExhausted bool
		if err := keyRows.Scan(&userID, &username, &apiKey, &apiKeyHash, &keyExhausted); err != nil {
			return RouterRulesSnapshot{}, 0, time.Time{}, err
		}
		if !apiKey.Valid || strings.TrimSpace(apiKey.String) == "" {
			continue
		}
		scope := cpaCallerScope(apiKey.String)
		if scope == "" {
			continue
		}
		targets := targetsByUser[userID]
		if keyExhausted || targets == nil {
			targets = []RouterRuleTarget{}
		} else if len(targets) > 0 {
			eligibleCount++
		}
		keys[scope] = RouterKeyRule{
			UserID:   userID,
			Username: username,
			Targets:  targets,
		}
	}
	if err := keyRows.Err(); err != nil {
		return RouterRulesSnapshot{}, 0, time.Time{}, err
	}

	boundary := earliestPlanTransitionBoundary(plans, windowsByRes, now)
	return RouterRulesSnapshot{
		Version:             settings.RulesVersion,
		GeneratedAt:         apiDateTime(now),
		DefaultAllowUnbound: settings.DefaultAllowUnbound,
		Keys:                keys,
	}, eligibleCount, boundary, nil
}

func (a *App) buildRouterRulesSnapshot(ctx context.Context) (RouterRulesSnapshot, error) {
	cached, err := a.getCachedRouterSnapshot(ctx)
	if err != nil {
		return RouterRulesSnapshot{}, err
	}
	return cached.snap, nil
}

func (a *App) getCachedRouterSnapshot(ctx context.Context) (*cachedRouterSnapshot, error) {
	now := time.Now()
	a.routerCacheMu.RLock()
	cached := a.routerCache
	gen := a.routerCacheGen
	a.routerCacheMu.RUnlock()
	if cached != nil && (cached.nextBoundary.IsZero() || now.Before(cached.nextBoundary)) {
		return cached, nil
	}

	settings, err := a.ensureRouterSyncSettings(ctx)
	if err != nil {
		return nil, err
	}
	plans, membersByPlan, err := a.loadAllPlanRecords(ctx)
	if err != nil {
		return nil, err
	}
	resByKey, _, err := a.loadPoolResourcesMap(ctx)
	if err != nil {
		return nil, err
	}
	windowsByRes, _, err := a.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return nil, err
	}
	return a.storeCachedRouterSnapshotFromData(ctx, settings, plans, membersByPlan, resByKey, windowsByRes, now, gen)
}

func (a *App) storeCachedRouterSnapshotFromData(
	ctx context.Context,
	settings routerSyncSettingsRecord,
	plans []planRecord,
	membersByPlan map[int][]planMemberRecord,
	resByKey map[string]pool.PoolResource,
	windowsByRes map[string]map[string]PoolResourceWindow,
	now time.Time,
	gen uint64,
) (*cachedRouterSnapshot, error) {
	snap, eligibleCount, boundary, err := a.buildRouterRulesSnapshotFromData(ctx, settings, plans, membersByPlan, resByKey, windowsByRes, now)
	if err != nil {
		return nil, err
	}
	rawJSON, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	entry := &cachedRouterSnapshot{
		syncToken:    settings.SyncToken,
		rulesVersion: settings.RulesVersion,
		etag:         routerSnapshotETag(snap),
		snap:         snap,
		rawJSON:      rawJSON,
		activeKeyCnt: len(snap.Keys),
		eligibleCnt:  eligibleCount,
		nextBoundary: boundary,
	}
	a.routerCacheMu.Lock()
	if a.routerCacheGen == gen {
		a.routerCache = entry
	}
	a.routerCacheMu.Unlock()
	return entry, nil
}

func routerSnapshotETag(snap RouterRulesSnapshot) string {
	payload := struct {
		DefaultAllowUnbound bool                     `json:"default_allow_unbound"`
		Keys                map[string]RouterKeyRule `json:"keys"`
	}{
		DefaultAllowUnbound: snap.DefaultAllowUnbound,
		Keys:                snap.Keys,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf(`"v%d-%s"`, snap.Version, hex.EncodeToString(sum[:8]))
}

func buildRouterSyncStatusView(settings routerSyncSettingsRecord, activeKeyCount, eligibleCount int) RouterSyncStatusView {
	snippet := fmt.Sprintf(`plugins:
  enabled: true
  dir: ./plugins
  configs:
    cpa-pool-router:
      enabled: true
      rules_url: http://127.0.0.1:18317/api/internal/router-rules
      sync_token: %q
      poll_interval_seconds: 15
      default_allow_unbound: %v
      delegate_builtin: "round-robin"`, settings.SyncToken, settings.DefaultAllowUnbound)
	return RouterSyncStatusView{
		SyncToken:           settings.SyncToken,
		PluginPushURL:       settings.PluginPushURL,
		DefaultAllowUnbound: settings.DefaultAllowUnbound,
		RulesVersion:        settings.RulesVersion,
		ActiveKeyCount:      activeKeyCount,
		EligibleKeyCount:    eligibleCount,
		LastPushAt:          apiDateTimePtr(settings.LastPushAt),
		LastPushError:       settings.LastPushError,
		ConfigYAMLSnippet:   snippet,
	}
}

func (a *App) loadRouterSyncStatusView(ctx context.Context) (RouterSyncStatusView, error) {
	settings, err := a.ensureRouterSyncSettings(ctx)
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	cached, err := a.getCachedRouterSnapshot(ctx)
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	return buildRouterSyncStatusView(settings, cached.activeKeyCnt, cached.eligibleCnt), nil
}

func (a *App) loadRouterSyncStatusViewFromData(
	ctx context.Context,
	plans []planRecord,
	membersByPlan map[int][]planMemberRecord,
	resByKey map[string]pool.PoolResource,
	windowsByRes map[string]map[string]PoolResourceWindow,
	now time.Time,
) (RouterSyncStatusView, error) {
	settings, err := a.ensureRouterSyncSettings(ctx)
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	a.routerCacheMu.RLock()
	cached := a.routerCache
	gen := a.routerCacheGen
	a.routerCacheMu.RUnlock()
	if cached != nil && cached.rulesVersion == settings.RulesVersion && cached.syncToken == settings.SyncToken && (cached.nextBoundary.IsZero() || now.Before(cached.nextBoundary)) {
		return buildRouterSyncStatusView(settings, cached.activeKeyCnt, cached.eligibleCnt), nil
	}
	entry, err := a.storeCachedRouterSnapshotFromData(ctx, settings, plans, membersByPlan, resByKey, windowsByRes, now, gen)
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	return buildRouterSyncStatusView(settings, entry.activeKeyCnt, entry.eligibleCnt), nil
}

func (a *App) updateRouterSyncSettings(ctx context.Context, payload routerSyncUpdatePayload) (RouterSyncStatusView, error) {
	settings, err := a.ensureRouterSyncSettings(ctx)
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	if payload.PluginPushURL != nil {
		settings.PluginPushURL = strings.TrimRight(strings.TrimSpace(*payload.PluginPushURL), "/")
	}
	if payload.DefaultAllowUnbound != nil {
		settings.DefaultAllowUnbound = *payload.DefaultAllowUnbound
	}
	if payload.RotateToken {
		token, err := createSecret()
		if err != nil {
			return RouterSyncStatusView{}, err
		}
		settings.SyncToken = token
	}
	settings.RulesVersion++
	_, err = a.db.ExecContext(ctx, `
		UPDATE router_sync_settings
		SET sync_token = ?, plugin_push_url = ?, default_allow_unbound = ?, rules_version = ?, updated_at = ?
		WHERE id = 1
	`, settings.SyncToken, settings.PluginPushURL, settings.DefaultAllowUnbound, settings.RulesVersion, dbTime(time.Now()))
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	a.invalidateRouterSnapshotCache()
	a.pushRouterRulesAsync()
	return a.loadRouterSyncStatusView(ctx)
}

func (a *App) bumpRouterRulesAndPushAsync(ctx context.Context) {
	_, _ = a.db.ExecContext(ctx, `
		UPDATE router_sync_settings
		SET rules_version = rules_version + 1, updated_at = ?
		WHERE id = 1
	`, dbTime(time.Now()))
	a.invalidateRouterSnapshotCache()
	a.pushRouterRulesAsync()
}

func (a *App) ensureRouterPushWorker() chan struct{} {
	a.routerPushMu.Lock()
	defer a.routerPushMu.Unlock()
	if a.routerPushCh != nil {
		return a.routerPushCh
	}
	ch := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	a.routerPushCh = ch
	a.routerPushCancel = cancel
	a.routerPushWG.Add(1)
	go func() {
		defer a.routerPushWG.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				runCtx, runCancel := context.WithTimeout(ctx, 5*time.Second)
				_, _ = a.pushRouterRulesNow(runCtx)
				runCancel()
			}
		}
	}()
	return ch
}

func (a *App) stopRouterPushWorker() {
	a.routerPushMu.Lock()
	cancel := a.routerPushCancel
	a.routerPushCancel = nil
	a.routerPushCh = nil
	a.routerPushMu.Unlock()
	if cancel != nil {
		cancel()
		a.routerPushWG.Wait()
	}
}

func (a *App) pushRouterRulesAsync() {
	ch := a.ensureRouterPushWorker()
	select {
	case ch <- struct{}{}:
	default:
	}
}

func shouldAttachCPAManagementHeaders(pushURL, cliProxyURL string) bool {
	pu, err := url.Parse(strings.TrimSpace(pushURL))
	if err != nil {
		return false
	}
	if strings.Contains(strings.ToLower(pu.Path), "/v0/management/") {
		return true
	}
	if strings.TrimSpace(cliProxyURL) != "" {
		if cu, err := url.Parse(strings.TrimSpace(cliProxyURL)); err == nil && cu.Host != "" && strings.EqualFold(pu.Host, cu.Host) {
			return true
		}
	}
	return false
}

func (a *App) pushRouterRulesNow(ctx context.Context) (RouterSyncStatusView, error) {
	settings, err := a.ensureRouterSyncSettings(ctx)
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	pushURL := strings.TrimSpace(settings.PluginPushURL)
	var headers http.Header
	cfg, cfgErr := a.loadConfig(ctx)
	if pushURL == "" {
		if cfgErr == nil && strings.TrimSpace(cfg.Collector.CLIProxyURL) != "" && strings.TrimSpace(cfg.Collector.ManagementKey) != "" {
			pushURL = makeURL(cfg.Collector.CLIProxyURL, "/v0/management/plugins/cpa-pool-router/sync", nil)
			headers = managementHeaders(cfg.Collector.ManagementKey)
		}
	} else if cfgErr == nil && strings.TrimSpace(cfg.Collector.ManagementKey) != "" && shouldAttachCPAManagementHeaders(pushURL, cfg.Collector.CLIProxyURL) {
		headers = managementHeaders(cfg.Collector.ManagementKey)
	}
	if pushURL == "" {
		return a.loadRouterSyncStatusView(ctx)
	}
	cached, err := a.getCachedRouterSnapshot(ctx)
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pushURL, bytes.NewReader(cached.rawJSON))
	if err != nil {
		return RouterSyncStatusView{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Router-Token", settings.SyncToken)
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	nowStr := dbTime(time.Now())
	resp, doErr := httpClient(4 * time.Second).Do(req)
	if doErr != nil {
		msg := doErr.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
		_, _ = a.db.ExecContext(ctx, `UPDATE router_sync_settings SET last_push_at = ?, last_push_error = ?, updated_at = ? WHERE id = 1`, nowStr, msg, nowStr)
		return a.loadRouterSyncStatusView(ctx)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = a.db.ExecContext(ctx, `UPDATE router_sync_settings SET last_push_at = ?, last_push_error = NULL, updated_at = ? WHERE id = 1`, nowStr, nowStr)
	} else {
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		_, _ = a.db.ExecContext(ctx, `UPDATE router_sync_settings SET last_push_at = ?, last_push_error = ?, updated_at = ? WHERE id = 1`, nowStr, msg, nowStr)
	}
	return a.loadRouterSyncStatusView(ctx)
}

func (a *App) handleInternalRouterRules(w http.ResponseWriter, r *http.Request) error {
	if err := requireMethod(r, http.MethodGet); err != nil {
		return err
	}
	provided := strings.TrimSpace(r.Header.Get("X-Router-Token"))
	if provided == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			provided = strings.TrimSpace(auth[7:])
		}
	}
	if provided == "" {
		return authenticationError("无效的路由同步令牌")
	}

	cached, err := a.getCachedRouterSnapshot(r.Context())
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(provided), []byte(cached.syncToken)) != 1 {
		return authenticationError("无效的路由同步令牌")
	}
	w.Header().Set("ETag", cached.etag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), cached.etag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(cached.rawJSON)
	return nil
}
