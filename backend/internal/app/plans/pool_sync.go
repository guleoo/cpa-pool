package plans

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/providers"
	"cpa-pool/backend/internal/pool"
)

type PoolResourceWindow struct {
	ResourceKey          string  `json:"resource_key"`
	WindowKey            string  `json:"window_key"`
	WindowLabel          string  `json:"window_label"`
	RemainingPercent     float64 `json:"remaining_percent"`
	UsedPercent          float64 `json:"used_percent"`
	PeriodSeconds        int64   `json:"period_seconds"`
	CycleStartMS         int64   `json:"cycle_start_ms"`
	CycleEndMS           int64   `json:"cycle_end_ms"`
	ResetAtMS            int64   `json:"reset_at_ms"`
	CurrentCostUSD       float64 `json:"current_cost_usd"`
	PreviousCostUSD      float64 `json:"previous_cost_usd"`
	ForecastTotalUSD     float64 `json:"forecast_total_usd"`
	ForecastRemainingUSD float64 `json:"forecast_remaining_usd"`
	ForecastBasis        string  `json:"forecast_basis"`
	ObservedAt           string  `json:"observed_at"`
	UpdatedAt            string  `json:"updated_at"`
}

type PoolResourceView struct {
	ResourceKey           string                    `json:"resource_key"`
	Kind                  string                    `json:"kind"`
	Provider              string                    `json:"provider"`
	DisplayName           string                    `json:"display_name"`
	Account               string                    `json:"account"`
	Status                string                    `json:"status"`
	Priority              int                       `json:"priority"`
	Note                  string                    `json:"note"`
	RuntimeOnly           bool                      `json:"runtime_only"`
	RouteProvider         string                    `json:"route_provider"`
	RouteAuthIndex        string                    `json:"route_auth_index"`
	RouteCredentialID     string                    `json:"route_credential_id"`
	RouteCredentialName   string                    `json:"route_credential_name"`
	RouteCompatName       string                    `json:"route_compat_name"`
	Capabilities          pool.ProviderCapabilities `json:"capabilities"`
	Metadata              map[string]any            `json:"metadata,omitempty"`
	AllocatedSharePercent float64                   `json:"allocated_share_percent"`
	AvailableSharePercent float64                   `json:"available_share_percent"`
	Windows               []PoolResourceWindow      `json:"windows"`
	LastSyncedAt          string                    `json:"last_synced_at"`
	UpdatedAt             string                    `json:"updated_at"`
}

type PoolSyncResult struct {
	SyncedAt        string             `json:"synced_at"`
	TotalCount      int                `json:"total_count"`
	CredentialCount int                `json:"credential_count"`
	ProviderCount   int                `json:"provider_count"`
	Resources       []PoolResourceView `json:"resources"`
}

func (svc *Service) syncPoolResources(ctx context.Context) ([]pool.PoolResource, error) {
	gw := svc.rt.Gateway()
	reg := svc.rt.Adapters()
	now := time.Now()

	var collected []pool.PoolResource
	markMissingKinds := map[string]bool{}
	var credErr, provErr error

	if rawFiles, err := gw.ListAuthFiles(ctx); err == nil {
		markMissingKinds[pool.KindCredential] = true
		for _, rf := range rawFiles {
			res := reg.NormalizeCredential(rf)
			if strings.TrimSpace(res.ResourceKey) == "" {
				continue
			}
			res.LastSyncedAt = now
			res.UpdatedAt = now
			collected = append(collected, res)
		}
	} else {
		credErr = err
	}

	if cfgMap, err := gw.GetManagementConfig(ctx); err == nil {
		markMissingKinds[pool.KindProvider] = true
		for _, kind := range providers.Kinds {
			section := providers.Sections[kind]
			for _, rec := range providers.List(cfgMap, section) {
				res := reg.NormalizeProvider(section, rec)
				if strings.TrimSpace(res.ResourceKey) == "" {
					continue
				}
				res.LastSyncedAt = now
				res.UpdatedAt = now
				collected = append(collected, res)
			}
		}
	} else {
		provErr = err
	}

	if len(markMissingKinds) == 0 {
		if credErr != nil {
			return nil, credErr
		}
		return nil, provErr
	}

	if err := svc.upsertPoolResources(ctx, collected, markMissingKinds); err != nil {
		return nil, err
	}
	svc.invalidateRouterSnapshotCache()
	return collected, nil
}

func (svc *Service) upsertPoolResources(ctx context.Context, resources []pool.PoolResource, markMissingKinds map[string]bool) error {
	nowStr := core.DBTime(time.Now())
	seenByKind := map[string]map[string]struct{}{}
	for _, r := range resources {
		if seenByKind[r.Kind] == nil {
			seenByKind[r.Kind] = map[string]struct{}{}
		}
		seenByKind[r.Kind][r.ResourceKey] = struct{}{}
	}

	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	for _, r := range resources {
		syncStr := nowStr
		if !r.LastSyncedAt.IsZero() {
			syncStr = core.DBTime(r.LastSyncedAt)
		}
		updStr := nowStr
		if !r.UpdatedAt.IsZero() {
			updStr = core.DBTime(r.UpdatedAt)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pool_resources (
				resource_key, kind, provider, display_name, account, status, priority, note, runtime_only,
				route_provider, route_auth_index, route_credential_id, route_credential_name, route_compat_name,
				capabilities_json, metadata_json, last_synced_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(resource_key) DO UPDATE SET
				kind = excluded.kind,
				provider = excluded.provider,
				display_name = excluded.display_name,
				account = excluded.account,
				status = excluded.status,
				priority = excluded.priority,
				note = excluded.note,
				runtime_only = excluded.runtime_only,
				route_provider = excluded.route_provider,
				route_auth_index = excluded.route_auth_index,
				route_credential_id = excluded.route_credential_id,
				route_credential_name = excluded.route_credential_name,
				route_compat_name = excluded.route_compat_name,
				capabilities_json = excluded.capabilities_json,
				metadata_json = excluded.metadata_json,
				last_synced_at = excluded.last_synced_at,
				updated_at = excluded.updated_at
		`,
			r.ResourceKey, r.Kind, r.Provider, r.DisplayName, r.Account, r.Status, r.Priority, r.Note, r.RuntimeOnly,
			r.RouteProvider, r.RouteAuthIndex, r.RouteCredentialID, r.RouteCredentialName, r.RouteCompatName,
			pool.MarshalCapabilities(r.Capabilities), pool.MarshalMetadata(r.Metadata), syncStr, updStr,
		); err != nil {
			return err
		}
	}

	for kind, shouldMark := range markMissingKinds {
		if !shouldMark {
			continue
		}
		rows, err := tx.QueryContext(ctx, `SELECT resource_key FROM pool_resources WHERE kind = ? AND status <> 'missing'`, kind)
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err == nil {
				if _, ok := seenByKind[kind][key]; !ok {
					stale = append(stale, key)
				}
			}
		}
		rows.Close()
		for _, key := range stale {
			if _, err := tx.ExecContext(ctx, `UPDATE pool_resources SET status = 'missing', updated_at = ? WHERE resource_key = ?`, nowStr, key); err != nil {
				return err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func (svc *Service) ensurePoolResourceExists(ctx context.Context, res pool.PoolResource) error {
	if strings.TrimSpace(res.ResourceKey) == "" {
		return nil
	}
	return svc.upsertPoolResources(ctx, []pool.PoolResource{res}, nil)
}

func scanPoolResource(scanner interface{ Scan(...any) error }) (pool.PoolResource, error) {
	var r pool.PoolResource
	var capsRaw, metaRaw, lastSynced, updatedAt string
	if err := scanner.Scan(
		&r.ResourceKey, &r.Kind, &r.Provider, &r.DisplayName, &r.Account, &r.Status,
		&r.Priority, &r.Note, &r.RuntimeOnly,
		&r.RouteProvider, &r.RouteAuthIndex, &r.RouteCredentialID, &r.RouteCredentialName, &r.RouteCompatName,
		&capsRaw, &metaRaw, &lastSynced, &updatedAt,
	); err != nil {
		return pool.PoolResource{}, err
	}
	r.Capabilities = pool.UnmarshalCapabilities(capsRaw)
	r.Metadata = pool.UnmarshalMetadata(metaRaw)
	r.LastSyncedAt = mustParseDBTime(lastSynced)
	r.UpdatedAt = mustParseDBTime(updatedAt)
	return r, nil
}

func (svc *Service) loadPoolResourcesMap(ctx context.Context) (map[string]pool.PoolResource, []pool.PoolResource, error) {
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT resource_key, kind, provider, display_name, account, status, priority, note, runtime_only,
		       route_provider, route_auth_index, route_credential_id, route_credential_name, route_compat_name,
		       capabilities_json, metadata_json, CAST(last_synced_at AS TEXT), CAST(updated_at AS TEXT)
		FROM pool_resources
		ORDER BY kind ASC, provider ASC, display_name ASC, resource_key ASC
	`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	byKey := map[string]pool.PoolResource{}
	list := []pool.PoolResource{}
	for rows.Next() {
		r, err := scanPoolResource(rows)
		if err != nil {
			return nil, nil, err
		}
		byKey[r.ResourceKey] = r
		list = append(list, r)
	}
	return byKey, list, rows.Err()
}

func (svc *Service) loadPoolResourceByKey(ctx context.Context, resourceKey string) (pool.PoolResource, bool, error) {
	row := svc.rt.ReadConn().QueryRowContext(ctx, `
		SELECT resource_key, kind, provider, display_name, account, status, priority, note, runtime_only,
		       route_provider, route_auth_index, route_credential_id, route_credential_name, route_compat_name,
		       capabilities_json, metadata_json, CAST(last_synced_at AS TEXT), CAST(updated_at AS TEXT)
		FROM pool_resources
		WHERE resource_key = ?
	`, strings.TrimSpace(resourceKey))
	r, err := scanPoolResource(row)
	if err == sql.ErrNoRows {
		return pool.PoolResource{}, false, nil
	}
	if err != nil {
		return pool.PoolResource{}, false, err
	}
	return r, true, nil
}

func (svc *Service) loadPoolResourceWindowsMap(ctx context.Context) (map[string]map[string]PoolResourceWindow, []PoolResourceWindow, error) {
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT resource_key, window_key, window_label, remaining_percent, used_percent,
		       period_seconds, cycle_start_ms, cycle_end_ms, reset_at_ms,
		       current_cost_usd, previous_cost_usd, forecast_total_usd, forecast_remaining_usd, forecast_basis,
		       CAST(observed_at AS TEXT), CAST(updated_at AS TEXT)
		FROM pool_resource_windows
		ORDER BY resource_key ASC, window_key ASC
	`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	byResource := map[string]map[string]PoolResourceWindow{}
	list := []PoolResourceWindow{}
	for rows.Next() {
		var w PoolResourceWindow
		var obsText, updText string
		if err := rows.Scan(
			&w.ResourceKey, &w.WindowKey, &w.WindowLabel, &w.RemainingPercent, &w.UsedPercent,
			&w.PeriodSeconds, &w.CycleStartMS, &w.CycleEndMS, &w.ResetAtMS,
			&w.CurrentCostUSD, &w.PreviousCostUSD, &w.ForecastTotalUSD, &w.ForecastRemainingUSD, &w.ForecastBasis,
			&obsText, &updText,
		); err != nil {
			return nil, nil, err
		}
		if t, ok := core.ParseDBTime(obsText); ok {
			w.ObservedAt = core.APIDateTime(t)
		}
		if t, ok := core.ParseDBTime(updText); ok {
			w.UpdatedAt = core.APIDateTime(t)
		}
		if byResource[w.ResourceKey] == nil {
			byResource[w.ResourceKey] = map[string]PoolResourceWindow{}
		}
		byResource[w.ResourceKey][w.WindowKey] = w
		list = append(list, w)
	}
	return byResource, list, rows.Err()
}

func (svc *Service) loadPoolResourceWindowsForKeys(ctx context.Context, keys []string) (map[string]map[string]PoolResourceWindow, error) {
	byResource := map[string]map[string]PoolResourceWindow{}
	seen := map[string]struct{}{}
	for _, raw := range keys {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		rows, err := svc.rt.ReadConn().QueryContext(ctx, `
			SELECT resource_key, window_key, window_label, remaining_percent, used_percent,
			       period_seconds, cycle_start_ms, cycle_end_ms, reset_at_ms,
			       current_cost_usd, previous_cost_usd, forecast_total_usd, forecast_remaining_usd, forecast_basis,
			       CAST(observed_at AS TEXT), CAST(updated_at AS TEXT)
			FROM pool_resource_windows
			WHERE resource_key = ?
		`, key)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var w PoolResourceWindow
			var obsText, updText string
			if err := rows.Scan(
				&w.ResourceKey, &w.WindowKey, &w.WindowLabel, &w.RemainingPercent, &w.UsedPercent,
				&w.PeriodSeconds, &w.CycleStartMS, &w.CycleEndMS, &w.ResetAtMS,
				&w.CurrentCostUSD, &w.PreviousCostUSD, &w.ForecastTotalUSD, &w.ForecastRemainingUSD, &w.ForecastBasis,
				&obsText, &updText,
			); err != nil {
				rows.Close()
				return nil, err
			}
			if t, ok := core.ParseDBTime(obsText); ok {
				w.ObservedAt = core.APIDateTime(t)
			}
			if t, ok := core.ParseDBTime(updText); ok {
				w.UpdatedAt = core.APIDateTime(t)
			}
			if byResource[w.ResourceKey] == nil {
				byResource[w.ResourceKey] = map[string]PoolResourceWindow{}
			}
			byResource[w.ResourceKey][w.WindowKey] = w
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return byResource, nil
}

// observePoolResourceWindows persists 1:N normalized quota windows for any PoolResource.
func (svc *Service) observePoolResourceWindows(
	ctx context.Context,
	res pool.PoolResource,
	windows []pool.ObservedWindow,
	curCosts map[string]float64,
	prevCosts map[string]float64,
	observed time.Time,
) error {
	if strings.TrimSpace(res.ResourceKey) == "" || len(windows) == 0 {
		return nil
	}
	if observed.IsZero() {
		observed = time.Now()
	}
	if err := svc.ensurePoolResourceExists(ctx, res); err != nil {
		return err
	}
	obsStr := core.DBTime(observed)
	nowStr := core.DBTime(time.Now())

	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	for _, w := range windows {
		wKey := strings.TrimSpace(w.WindowKey)
		if wKey == "" {
			continue
		}
		rem := w.RemainingPercent
		if rem < 0 {
			rem = 0
		}
		if rem > 100 {
			rem = 100
		}
		used := core.MathRound(100-rem, 4)
		curCost := curCosts[wKey]
		prevCost := prevCosts[wKey]
		totalUSD, basis := pool.EstimateWindowForecastUSD(used, curCost, prevCost)
		remUSD := pool.ForecastRemainingUSD(totalUSD, rem)
		label := core.NonBlank(strings.TrimSpace(w.WindowLabel), wKey)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pool_resource_windows (
				resource_key, window_key, window_label, remaining_percent, used_percent,
				period_seconds, cycle_start_ms, cycle_end_ms, reset_at_ms,
				current_cost_usd, previous_cost_usd, forecast_total_usd, forecast_remaining_usd, forecast_basis,
				observed_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(resource_key, window_key) DO UPDATE SET
				window_label = excluded.window_label,
				remaining_percent = excluded.remaining_percent,
				used_percent = excluded.used_percent,
				period_seconds = excluded.period_seconds,
				cycle_start_ms = excluded.cycle_start_ms,
				cycle_end_ms = excluded.cycle_end_ms,
				reset_at_ms = excluded.reset_at_ms,
				current_cost_usd = excluded.current_cost_usd,
				previous_cost_usd = excluded.previous_cost_usd,
				forecast_total_usd = excluded.forecast_total_usd,
				forecast_remaining_usd = excluded.forecast_remaining_usd,
				forecast_basis = excluded.forecast_basis,
				observed_at = excluded.observed_at,
				updated_at = excluded.updated_at
		`,
			res.ResourceKey, wKey, label, rem, used,
			w.PeriodSeconds, w.CycleStartMS, w.CycleEndMS, w.ResetAtMS,
			core.MathRound(curCost, 6), core.MathRound(prevCost, 6), totalUSD, remUSD, basis,
			obsStr, nowStr,
		); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	svc.invalidateRouterSnapshotCache()
	svc.wakeRunner()
	return nil
}

// observeCredentialWindowForecast converts raw quota windows from any provider into
// standardized PoolResource + pool_resource_windows rows (1 resource : N windows).
func (svc *Service) observeCredentialWindowForecast(ctx context.Context, item credentials.Item, windows []map[string]any, observed time.Time) {
	if strings.TrimSpace(item.AuthIndex) == "" || len(windows) == 0 {
		return
	}
	res := svc.deps.Credentials.NormalizeItemToPool(item)
	if strings.TrimSpace(res.ResourceKey) == "" {
		return
	}
	byKey := map[string]pool.ObservedWindow{}
	curCosts := map[string]float64{}
	prevCosts := map[string]float64{}
	order := []string{}

	for _, win := range windows {
		rem, ok := planMapFloat64(win["remaining_percent"])
		if !ok {
			continue
		}
		period := planMapInt64(win["period_seconds"])
		wName := credentials.Text(win["name"])
		pwID := credentials.Text(win["provider_window_id"])
		wKey := pool.ClassifyWindowKey(period, wName, pwID)
		if wKey == "" {
			continue
		}
		if _, dup := byKey[wKey]; dup {
			continue
		}
		if rem < 0 {
			rem = 0
		}
		if rem > 100 {
			rem = 100
		}
		if period <= 0 {
			switch wKey {
			case pool.Window5h:
				period = pool.FiveHourPeriodSeconds
			case pool.WindowDaily:
				period = pool.DailyPeriodSeconds
			case pool.WindowWeekly:
				period = pool.WeeklyPeriodSeconds
			}
		}
		resetAtMS := int64(0)
		if resetText := strings.TrimSpace(credentials.Text(win["reset_at"])); resetText != "" {
			if parsed, ok := core.ParseDBTime(resetText); ok {
				resetAtMS = parsed.UnixMilli()
			} else if rawNum, err := parseUnixFlexibleMS(resetText); err == nil {
				resetAtMS = rawNum
			}
		} else if rawMS := planMapInt64(win["reset_at"]); rawMS > 0 {
			if rawMS < 10_000_000_000 {
				resetAtMS = rawMS * 1000
			} else {
				resetAtMS = rawMS
			}
		}
		var cycleStart, cycleEnd int64
		var curCost, prevCost float64
		if wu, ok := win["window_usage"].(map[string]any); ok {
			if curMap, ok := wu["current"].(map[string]any); ok {
				if v, ok := planMapFloat64(curMap["estimated_cost_usd"]); ok {
					curCost = v
				}
				if s := strings.TrimSpace(credentials.Text(curMap["from"])); s != "" {
					if t, ok := core.ParseDBTime(s); ok {
						cycleStart = t.UnixMilli()
					}
				}
				if s := strings.TrimSpace(credentials.Text(curMap["to"])); s != "" {
					if t, ok := core.ParseDBTime(s); ok {
						cycleEnd = t.UnixMilli()
					}
				}
			}
			if prevMap, ok := wu["previous"].(map[string]any); ok {
				if v, ok := planMapFloat64(prevMap["estimated_cost_usd"]); ok {
					prevCost = v
				}
			}
		}
		if resetAtMS > 0 && period > 0 {
			if cycleEnd <= 0 {
				cycleEnd = resetAtMS
			}
			if cycleStart <= 0 {
				cycleStart = resetAtMS - period*1000
			}
		}
		order = append(order, wKey)
		byKey[wKey] = pool.ObservedWindow{
			WindowKey:        wKey,
			WindowLabel:      core.NonBlank(strings.TrimSpace(wName), wKey),
			RemainingPercent: rem,
			UsedPercent:      core.MathRound(100-rem, 4),
			PeriodSeconds:    period,
			CycleStartMS:     cycleStart,
			CycleEndMS:       cycleEnd,
			ResetAtMS:        resetAtMS,
		}
		curCosts[wKey] = curCost
		prevCosts[wKey] = prevCost
	}
	if len(order) == 0 {
		return
	}
	obsList := make([]pool.ObservedWindow, 0, len(order))
	for _, k := range order {
		obsList = append(obsList, byKey[k])
	}
	_ = svc.observePoolResourceWindows(ctx, res, obsList, curCosts, prevCosts, observed)
}

func parseUnixFlexibleMS(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, sql.ErrNoRows
	}
	var n int64
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, sql.ErrNoRows
		}
		n = n*10 + int64(raw[i]-'0')
	}
	if n <= 0 {
		return 0, sql.ErrNoRows
	}
	if n < 10_000_000_000 {
		return n * 1000, nil
	}
	return n, nil
}

type poolWindowDelta struct {
	resourceKey string
	windowKey   string
	nextCur     float64
	totalUSD    float64
	remUSD      float64
	basis       string
}

func (svc *Service) computePoolWindowDeltas(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) []poolWindowDelta {
	authIndex := ""
	if record.AuthIndex != nil {
		authIndex = strings.TrimSpace(*record.AuthIndex)
	}
	if authIndex == "" {
		return nil
	}
	provider := ""
	if record.Provider != nil {
		provider = strings.ToLower(strings.TrimSpace(*record.Provider))
	}
	normProv := pool.NormalizeProviderName(provider)
	candidateKey := pool.ResourceKeyForCredential(normProv, authIndex, "", "")

	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT w.resource_key, w.window_key, w.remaining_percent, w.used_percent,
		       w.cycle_start_ms, w.cycle_end_ms, w.current_cost_usd, w.previous_cost_usd
		FROM pool_resource_windows w
		JOIN pool_resources r ON r.resource_key = w.resource_key
		WHERE w.resource_key = ? OR (r.kind = 'credential' AND r.route_auth_index = ?)
	`, candidateKey, authIndex)
	if err != nil {
		return nil
	}
	type winSnap struct {
		resourceKey string
		windowKey   string
		rem, used   float64
		startMS     int64
		endMS       int64
		cur, prev   float64
	}
	var snaps []winSnap
	seen := map[[2]string]struct{}{}
	for rows.Next() {
		var s winSnap
		if err := rows.Scan(&s.resourceKey, &s.windowKey, &s.rem, &s.used, &s.startMS, &s.endMS, &s.cur, &s.prev); err == nil {
			pair := [2]string{s.resourceKey, s.windowKey}
			if _, dup := seen[pair]; !dup {
				seen[pair] = struct{}{}
				snaps = append(snaps, s)
			}
		}
	}
	rows.Close()
	if len(snaps) == 0 {
		return nil
	}
	prices, err := svc.deps.Usage.LoadPriceMapOnce(ctx, cachedPrices)
	if err != nil {
		return nil
	}
	cost, unpriced := pricing.RecordCost(record, prices)
	if unpriced || cost <= 0 {
		return nil
	}
	tsMS := record.Timestamp.UnixMilli()
	deltas := make([]poolWindowDelta, 0, len(snaps))
	for _, s := range snaps {
		if s.startMS > 0 && tsMS < s.startMS {
			continue
		}
		if s.endMS > 0 && tsMS >= s.endMS {
			continue
		}
		nextCur := core.MathRound(s.cur+cost, 6)
		totalUSD, basis := pool.EstimateWindowForecastUSD(s.used, nextCur, s.prev)
		remUSD := pool.ForecastRemainingUSD(totalUSD, s.rem)
		if totalUSD > 0 {
			estRem := core.MathRound(math.Max(0, totalUSD-nextCur), 4)
			if estRem < remUSD {
				remUSD = estRem
			}
		}
		deltas = append(deltas, poolWindowDelta{
			resourceKey: s.resourceKey,
			windowKey:   s.windowKey,
			nextCur:     nextCur,
			totalUSD:    totalUSD,
			remUSD:      remUSD,
			basis:       basis,
		})
	}
	return deltas
}

func (svc *Service) applyPoolWindowDeltasTx(ctx context.Context, tx *sql.Tx, deltas []poolWindowDelta, nowStr string) {
	for _, d := range deltas {
		if tx != nil {
			_, _ = tx.ExecContext(ctx, `
				UPDATE pool_resource_windows
				SET current_cost_usd = ?, forecast_total_usd = ?, forecast_remaining_usd = ?, forecast_basis = ?, updated_at = ?
				WHERE resource_key = ? AND window_key = ?
			`, d.nextCur, d.totalUSD, d.remUSD, d.basis, nowStr, d.resourceKey, d.windowKey)
		} else {
			_, _ = svc.rt.DB.ExecContext(ctx, `
				UPDATE pool_resource_windows
				SET current_cost_usd = ?, forecast_total_usd = ?, forecast_remaining_usd = ?, forecast_basis = ?, updated_at = ?
				WHERE resource_key = ? AND window_key = ?
			`, d.nextCur, d.totalUSD, d.remUSD, d.basis, nowStr, d.resourceKey, d.windowKey)
		}
	}
}

func (svc *Service) buildPoolResourceViews(ctx context.Context) ([]PoolResourceView, error) {
	_, resources, err := svc.loadPoolResourcesMap(ctx)
	if err != nil {
		return nil, err
	}
	windowsByRes, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return nil, err
	}
	allocatedByKey := map[string]float64{}
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT resource_key, COALESCE(SUM(resource_share_percent), 0)
		FROM plans
		WHERE enabled = 1
		GROUP BY resource_key
	`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var key string
		var sum float64
		if err := rows.Scan(&key, &sum); err == nil {
			allocatedByKey[key] = core.MathRound(sum, 2)
		}
	}
	rows.Close()

	views := make([]PoolResourceView, 0, len(resources))
	for _, r := range resources {
		alloc := allocatedByKey[r.ResourceKey]
		wins := []PoolResourceWindow{}
		if wm := windowsByRes[r.ResourceKey]; len(wm) > 0 {
			for _, w := range wm {
				wins = append(wins, w)
			}
			sort.Slice(wins, func(i, j int) bool {
				return windowSortOrder(wins[i].WindowKey) < windowSortOrder(wins[j].WindowKey)
			})
		}
		views = append(views, PoolResourceView{
			ResourceKey:           r.ResourceKey,
			Kind:                  r.Kind,
			Provider:              r.Provider,
			DisplayName:           r.DisplayName,
			Account:               r.Account,
			Status:                r.Status,
			Priority:              r.Priority,
			Note:                  r.Note,
			RuntimeOnly:           r.RuntimeOnly,
			RouteProvider:         r.RouteProvider,
			RouteAuthIndex:        r.RouteAuthIndex,
			RouteCredentialID:     r.RouteCredentialID,
			RouteCredentialName:   r.RouteCredentialName,
			RouteCompatName:       r.RouteCompatName,
			Capabilities:          r.Capabilities,
			Metadata:              r.Metadata,
			AllocatedSharePercent: alloc,
			AvailableSharePercent: core.MathRound(math.Max(0, 100-alloc), 2),
			Windows:               wins,
			LastSyncedAt:          core.APIDateTime(r.LastSyncedAt),
			UpdatedAt:             core.APIDateTime(r.UpdatedAt),
		})
	}
	return views, nil
}

func windowSortOrder(key string) int {
	switch key {
	case pool.Window5h:
		return 1
	case pool.WindowDaily:
		return 2
	case pool.WindowWeekly:
		return 3
	case pool.WindowMonthly:
		return 4
	default:
		return 10
	}
}

func (svc *Service) handlePool(w http.ResponseWriter, r *http.Request) error {
	if _, err := svc.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/pool"), "/")
	switch path {
	case "resources":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		if r.URL.Query().Get("sync") == "1" || r.URL.Query().Get("sync") == "true" {
			_, _ = svc.syncPoolResources(r.Context())
		}
		views, err := svc.buildPoolResourceViews(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{"resources": views})
		return nil
	case "sync":
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		if _, err := svc.syncPoolResources(r.Context()); err != nil {
			return err
		}
		views, err := svc.buildPoolResourceViews(r.Context())
		if err != nil {
			return err
		}
		credCount, provCount := 0, 0
		for _, v := range views {
			if v.Status == pool.StatusMissing {
				continue
			}
			if v.Kind == pool.KindCredential {
				credCount++
			} else {
				provCount++
			}
		}
		core.WriteJSON(w, http.StatusOK, PoolSyncResult{
			SyncedAt:        core.APIDateTime(time.Now()),
			TotalCount:      credCount + provCount,
			CredentialCount: credCount,
			ProviderCount:   provCount,
			Resources:       views,
		})
		return nil
	default:
		return core.NotFoundError("Not Found")
	}
}
