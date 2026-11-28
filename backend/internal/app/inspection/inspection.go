package inspection

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/pool"
)

type InspectionIdentity struct {
	ID        string `json:"id"`
	AuthIndex string `json:"auth_index"`
	Name      string `json:"name"`
	Email     string `json:"email"`
}

type InspectionOverride struct {
	Identity InspectionIdentity `json:"identity"`
	Managed  *bool              `json:"managed,omitempty"`
	FiveHour *float64           `json:"five_hour,omitempty"`
	Weekly   *float64           `json:"weekly,omitempty"`
}

type InspectionConfig struct {
	Enabled               bool                          `json:"enabled"`
	IgnoreExternalChanges bool                          `json:"ignore_external_changes"`
	IntervalMinutes       int                           `json:"interval_minutes"`
	MinIntervalSeconds    int                           `json:"min_interval_seconds"`
	FiveHour              float64                       `json:"five_hour"`
	Weekly                float64                       `json:"weekly"`
	Overrides             map[string]InspectionOverride `json:"overrides"`
}

type InspectionOwner struct {
	Identity  InspectionIdentity `json:"identity"`
	Phase     string             `json:"phase"` // "pending" | "owned"
	Since     int64              `json:"since"`
	UpdatedAt string             `json:"updated_at,omitempty"`
}

type InspectionEvent struct {
	Time   int64  `json:"time"`
	Name   string `json:"name"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

type InspectionRow struct {
	Identity            InspectionIdentity `json:"identity"`
	Provider            string             `json:"provider,omitempty"`
	Account             string             `json:"account"`
	Alias               string             `json:"alias"`
	Plan                string             `json:"plan,omitempty"`
	Disabled            bool               `json:"disabled"`
	Managed             bool               `json:"managed"`
	Owned               bool               `json:"owned"`
	FiveHour            *float64           `json:"five_hour"`
	Weekly              *float64           `json:"weekly"`
	FiveReset           int64              `json:"five_reset,omitempty"`
	WeeklyReset         int64              `json:"weekly_reset,omitempty"`
	FiveHourThreshold   float64            `json:"five_hour_threshold"`
	WeeklyThreshold     float64            `json:"weekly_threshold"`
	CheckedAt           int64              `json:"checked_at"`
	Status              string             `json:"status"`
	Reason              string             `json:"reason"`
	ActivityCount       *uint64            `json:"activity_count,omitempty"`
	ActivityTotal       uint64             `json:"activity_total,omitempty"`
	LastActivityAt      int64              `json:"last_activity_at,omitempty"`
	NextCheck           int64              `json:"next_check,omitempty"`
	IntervalSeconds     float64            `json:"interval_seconds,omitempty"`
	FivePeakPerMinute   float64            `json:"five_peak_per_minute,omitempty"`
	WeeklyPeakPerMinute float64            `json:"weekly_peak_per_minute,omitempty"`
}

type InspectionStateResponse struct {
	Config          InspectionConfig  `json:"config"`
	CPAConfigured   bool              `json:"cpa_configured"`
	Rows            []InspectionRow   `json:"rows"`
	Events          []InspectionEvent `json:"events"`
	History         []InspectionRow   `json:"history"`
	Running         bool              `json:"running"`
	LastChecked     int64             `json:"last_checked"`
	CheckGeneration int64             `json:"check_generation"`
	NextCheck       int64             `json:"next_check"`
	Error           string            `json:"error"`
}

type inspectionSlot struct {
	identity           InspectionIdentity
	schedule           *InspectionSchedule
	reportedGeneration uint64
	lastActivityAt     int64
}

type codexOfficialWindows struct {
	five       float64
	week       float64
	fiveReset  int64
	weekReset  int64
	rawPayload any
}

func defaultInspectionConfig() InspectionConfig {
	return InspectionConfig{
		Enabled:               false,
		IgnoreExternalChanges: false,
		IntervalMinutes:       10,
		MinIntervalSeconds:    30,
		FiveHour:              5.0,
		Weekly:                5.0,
		Overrides:             map[string]InspectionOverride{},
	}
}

func validateInspectionThreshold(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return core.ValidationError("阈值必须在 0 到 100 之间")
	}
	return nil
}

func validateInspectionConfig(c *InspectionConfig) error {
	if c.IntervalMinutes < 1 || c.IntervalMinutes > 1440 {
		return core.ValidationError("最大检测间隔须为 1–1440 分钟的整数")
	}
	if c.MinIntervalSeconds < 1 || c.MinIntervalSeconds > c.IntervalMinutes*60 {
		return core.ValidationError("最小检测间隔须为正整数秒且不超过最大间隔")
	}
	if err := validateInspectionThreshold(c.FiveHour); err != nil {
		return err
	}
	if err := validateInspectionThreshold(c.Weekly); err != nil {
		return err
	}
	if c.Overrides == nil {
		c.Overrides = map[string]InspectionOverride{}
	}
	if len(c.Overrides) > 10000 {
		return core.ValidationError("单凭证配置过多")
	}
	for key, ov := range c.Overrides {
		if strings.TrimSpace(ov.Identity.AuthIndex) != key || key == "" {
			return core.ValidationError("单凭证配置身份无效")
		}
		if ov.FiveHour != nil {
			if err := validateInspectionThreshold(*ov.FiveHour); err != nil {
				return err
			}
		}
		if ov.Weekly != nil {
			if err := validateInspectionThreshold(*ov.Weekly); err != nil {
				return err
			}
		}
	}
	return nil
}

func cloneInspectionConfig(c InspectionConfig) InspectionConfig {
	out := c
	out.Overrides = make(map[string]InspectionOverride, len(c.Overrides))
	for k, v := range c.Overrides {
		cp := v
		if v.Managed != nil {
			b := *v.Managed
			cp.Managed = &b
		}
		if v.FiveHour != nil {
			f := *v.FiveHour
			cp.FiveHour = &f
		}
		if v.Weekly != nil {
			f := *v.Weekly
			cp.Weekly = &f
		}
		out.Overrides[k] = cp
	}
	return out
}

func inspectionIdentityFromMap(m map[string]any) InspectionIdentity {
	return InspectionIdentity{
		ID:        credentials.First(m, "id", "runtime_id"),
		AuthIndex: credentials.First(m, "auth_index", "authIndex"),
		Name:      credentials.First(m, "name", "file_name"),
		Email:     credentials.First(m, "email"),
	}
}

func inspectionSameFile(a, b map[string]any) bool {
	na, nb := credentials.First(a, "name", "file_name"), credentials.First(b, "name", "file_name")
	if na != "" && na == nb {
		return true
	}
	pa, pb := credentials.First(a, "path"), credentials.First(b, "path")
	if pa == "" || pb == "" {
		return false
	}
	return filepath.Clean(pa) == filepath.Clean(pb)
}

func inspectionAccountID(m map[string]any) (string, error) {
	values := map[string]struct{}{}
	collect := func(obj map[string]any) {
		for _, k := range []string{"chatgpt_account_id", "account_id"} {
			if s := strings.TrimSpace(credentials.Text(obj[k])); s != "" {
				values[s] = struct{}{}
			}
		}
	}
	collect(m)
	if rawToken, ok := m["id_token"].(string); ok && strings.TrimSpace(rawToken) != "" {
		parts := strings.Split(strings.TrimSpace(rawToken), ".")
		if len(parts) >= 2 {
			decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
			if err != nil {
				decoded, err = base64.URLEncoding.DecodeString(parts[1])
			}
			if err != nil {
				return "", errors.New("凭证工作区信息无效，保持状态")
			}
			var claims map[string]any
			if json.Unmarshal(decoded, &claims) != nil || claims == nil {
				return "", errors.New("凭证工作区信息无效，保持状态")
			}
			collect(claims)
			if authObj, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
				collect(authObj)
			}
		}
	} else if claims, ok := m["id_token"].(map[string]any); ok {
		collect(claims)
		if authObj, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
			collect(authObj)
		}
	}
	if len(values) > 1 {
		return "", errors.New("凭证工作区身份不明确，保持状态")
	}
	for v := range values {
		return v, nil
	}
	return "", nil
}

func parseCodexOfficialWindows(raw []byte) (codexOfficialWindows, error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return codexOfficialWindows{}, errors.New("额度响应格式无效")
	}
	rl, ok := payload["rate_limit"].(map[string]any)
	if !ok {
		return codexOfficialWindows{}, errors.New("额度信息缺失，保持状态")
	}
	var out codexOfficialWindows
	out.rawPayload = payload
	var hasFive, hasWeek bool
	for _, key := range []string{"primary_window", "secondary_window"} {
		v, ok := rl[key].(map[string]any)
		if !ok {
			continue
		}
		durFloat, okDur := v["limit_window_seconds"].(float64)
		used, okUsed := v["used_percent"].(float64)
		if !okDur || !okUsed {
			continue
		}
		if math.IsNaN(used) || math.IsInf(used, 0) || used < 0 || used > 100 {
			return codexOfficialWindows{}, errors.New("额度比例无效，保持状态")
		}
		duration := int(durFloat)
		var reset int64
		if r, ok := v["reset_at"].(float64); ok && !math.IsNaN(r) && !math.IsInf(r, 0) {
			reset = int64(r)
		}
		switch duration {
		case 18000:
			if hasFive {
				return codexOfficialWindows{}, errors.New("5 小时窗口重复")
			}
			out.five = 100 - used
			out.fiveReset = reset
			hasFive = true
		case 604800:
			if hasWeek {
				return codexOfficialWindows{}, errors.New("周窗口重复")
			}
			out.week = 100 - used
			out.weekReset = reset
			hasWeek = true
		}
	}
	if !hasFive || !hasWeek {
		return codexOfficialWindows{}, errors.New("未同时获得 5 小时和周额度，保持状态")
	}
	return out, nil
}

// AccountInspectionRunner implements the background Codex quota guard ported
// from cpa-plugin (scheduler.hpp + plugin.cpp).
type AccountInspectionRunner struct {
	svc *Service

	mu         sync.Mutex
	runMu      sync.Mutex
	mutationMu sync.Mutex

	startTime time.Time
	wakeCh    chan struct{}
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	stopping  bool
	forceWake bool
	running   bool

	config          InspectionConfig
	owners          map[string]InspectionOwner
	rows            []InspectionRow
	pendingRows     []InspectionRow
	events          []InspectionEvent
	history         []InspectionRow
	lastError       string
	lastChecked     int64
	checkGeneration int64
	nextCheck       int64

	schedules                  map[string]*inspectionSlot
	inventoryDue               float64
	incompleteInventoryRetries uint
	recentRequests             map[string]struct{}
	recentRequestOrder         []string
	lastPersistHash            [32]byte
	hasPersistHash             bool
}

func NewAccountInspectionRunner(svc *Service) *AccountInspectionRunner {
	return &AccountInspectionRunner{
		svc:            svc,
		startTime:      time.Now(),
		wakeCh:         make(chan struct{}, 1),
		config:         defaultInspectionConfig(),
		owners:         map[string]InspectionOwner{},
		rows:           []InspectionRow{},
		events:         []InspectionEvent{},
		history:        []InspectionRow{},
		schedules:      map[string]*inspectionSlot{},
		recentRequests: map[string]struct{}{},
	}
}

func (r *AccountInspectionRunner) tickSec() float64 {
	return time.Since(r.startTime).Seconds()
}

func (r *AccountInspectionRunner) resetToMonotonic(epoch int64) int64 {
	if epoch <= 0 {
		return 0
	}
	nowUnix := time.Now().Unix()
	nowMono := int64(r.tickSec())
	return nowMono + (epoch - nowUnix)
}

func (r *AccountInspectionRunner) limitsLocked() InspectionLimits {
	return InspectionLimits{
		Minimum: float64(r.config.MinIntervalSeconds),
		Maximum: float64(r.config.IntervalMinutes * 60),
	}
}

func (r *AccountInspectionRunner) deadlineLocked() float64 {
	due := r.inventoryDue
	for _, slot := range r.schedules {
		if slot.schedule.Due < due {
			due = slot.schedule.Due
		}
	}
	return due
}

func (r *AccountInspectionRunner) signalWake() {
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

func (r *AccountInspectionRunner) loadPersisted(ctx context.Context) {
	var cfgRaw, ownersRaw, rowsRaw, eventsRaw, historyRaw string
	err := r.svc.rt.ReadConn().QueryRowContext(ctx, `
		SELECT config_json, owners_json, rows_json, events_json, history_json
		FROM account_inspection_state WHERE id = 1
	`).Scan(&cfgRaw, &ownersRaw, &rowsRaw, &eventsRaw, &historyRaw)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cfg := defaultInspectionConfig()
	if strings.TrimSpace(cfgRaw) != "" && strings.TrimSpace(cfgRaw) != "{}" {
		if json.Unmarshal([]byte(cfgRaw), &cfg) == nil {
			if cfg.IntervalMinutes == 0 {
				cfg.IntervalMinutes = 10
			}
			if cfg.MinIntervalSeconds == 0 {
				cfg.MinIntervalSeconds = 30
			}
			if validateInspectionConfig(&cfg) == nil {
				r.config = cfg
			}
		}
	}
	if strings.TrimSpace(ownersRaw) != "" {
		owners := map[string]InspectionOwner{}
		if json.Unmarshal([]byte(ownersRaw), &owners) == nil {
			r.owners = owners
		}
	}
	if strings.TrimSpace(rowsRaw) != "" {
		var rows []InspectionRow
		if json.Unmarshal([]byte(rowsRaw), &rows) == nil && rows != nil {
			r.rows = rows
		}
	}
	if strings.TrimSpace(eventsRaw) != "" {
		var events []InspectionEvent
		if json.Unmarshal([]byte(eventsRaw), &events) == nil && events != nil {
			if len(events) > 100 {
				events = events[len(events)-100:]
			}
			r.events = events
		}
	}
	if strings.TrimSpace(historyRaw) != "" {
		var history []InspectionRow
		if json.Unmarshal([]byte(historyRaw), &history) == nil && history != nil {
			if len(history) > 100 {
				history = history[len(history)-100:]
			}
			r.history = history
		}
	}
}

// persistLocked writes state to SQLite. Caller holds r.mu.
func (r *AccountInspectionRunner) persistLocked(ctx context.Context) error {
	cfgBytes, err := json.Marshal(r.config)
	if err != nil {
		return err
	}
	ownersBytes, err := json.Marshal(r.owners)
	if err != nil {
		return err
	}
	rowsBytes, err := json.Marshal(r.rows)
	if err != nil {
		return err
	}
	eventsBytes, err := json.Marshal(r.events)
	if err != nil {
		return err
	}
	historyBytes, err := json.Marshal(r.history)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, _ = h.Write(cfgBytes)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(ownersBytes)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(rowsBytes)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(eventsBytes)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(historyBytes)
	var sum [32]byte
	h.Sum(sum[:0])
	if r.hasPersistHash && sum == r.lastPersistHash {
		return nil
	}
	nowStr := core.DBTime(time.Now())
	_, err = r.svc.rt.DB.ExecContext(ctx, `
		INSERT INTO account_inspection_state (id, config_json, owners_json, rows_json, events_json, history_json, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			config_json = excluded.config_json,
			owners_json = excluded.owners_json,
			rows_json = excluded.rows_json,
			events_json = excluded.events_json,
			history_json = excluded.history_json,
			updated_at = excluded.updated_at
	`, string(cfgBytes), string(ownersBytes), string(rowsBytes), string(eventsBytes), string(historyBytes), nowStr)
	if err == nil {
		r.lastPersistHash = sum
		r.hasPersistHash = true
	}
	return err
}

func (r *AccountInspectionRunner) pushEventLocked(name, action, reason string) {
	r.events = append(r.events, InspectionEvent{
		Time:   time.Now().Unix(),
		Name:   name,
		Action: action,
		Reason: reason,
	})
	if len(r.events) > 100 {
		r.events = r.events[len(r.events)-100:]
	}
}

func (r *AccountInspectionRunner) Start(parent context.Context) {
	r.loadPersisted(parent)
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	r.cancel = cancel
	r.stopping = false
	r.inventoryDue = r.tickSec()
	r.mu.Unlock()

	r.wg.Add(1)
	go r.loop(ctx)
}

func (r *AccountInspectionRunner) Stop() {
	r.mu.Lock()
	r.stopping = true
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.signalWake()
	r.wg.Wait()
}

func (r *AccountInspectionRunner) loop(ctx context.Context) {
	defer r.wg.Done()
	for {
		r.mu.Lock()
		if r.stopping || ctx.Err() != nil {
			r.mu.Unlock()
			return
		}
		due := r.deadlineLocked()
		nowMono := r.tickSec()
		waitSec := math.Max(0, due-nowMono)
		r.nextCheck = time.Now().Unix() + int64(math.Ceil(waitSec))
		force := r.forceWake
		if !force && nowMono < due {
			r.mu.Unlock()
			timer := time.NewTimer(time.Duration(waitSec * float64(time.Second)))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-r.wakeCh:
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		r.forceWake = false
		r.mu.Unlock()

		cfg, err := r.svc.rt.LoadConfig(ctx)
		if err != nil || strings.TrimSpace(cfg.Collector.CLIProxyURL) == "" || strings.TrimSpace(cfg.Collector.ManagementKey) == "" {
			r.mu.Lock()
			r.inventoryDue = r.tickSec() + r.limitsLocked().Maximum
			r.mu.Unlock()
			continue
		}

		r.Scan(ctx, force)
	}
}

func (r *AccountInspectionRunner) RecordActivity(authIndex, requestID string) {
	authIndex = strings.TrimSpace(authIndex)
	if authIndex == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	slot, ok := r.schedules[authIndex]
	if !ok {
		return
	}
	requestID = strings.TrimSpace(requestID)
	if requestID != "" {
		if _, dup := r.recentRequests[requestID]; dup {
			return
		}
		r.recentRequests[requestID] = struct{}{}
		r.recentRequestOrder = append(r.recentRequestOrder, requestID)
		if len(r.recentRequestOrder) > 4096 {
			oldest := r.recentRequestOrder[0]
			r.recentRequestOrder = r.recentRequestOrder[1:]
			delete(r.recentRequests, oldest)
		}
	}
	slot.lastActivityAt = time.Now().Unix()
	_ = slot.schedule.Activity(r.tickSec(), r.limitsLocked())
	r.signalWake()
}

func (r *AccountInspectionRunner) TriggerCheck() {
	r.mu.Lock()
	r.forceWake = true
	r.mu.Unlock()
	r.signalWake()
}

func (r *AccountInspectionRunner) listAuthFiles(ctx context.Context) ([]map[string]any, error) {
	files, err := r.svc.rt.Gateway().ListAuthFiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(files))
	for _, f := range files {
		if f.Raw != nil {
			out = append(out, f.Raw)
		}
	}
	return out, nil
}

func (r *AccountInspectionRunner) fetchCodexQuota(ctx context.Context, raw map[string]any) (codexOfficialWindows, error) {
	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Accept":        "application/json",
		"User-Agent":    "codex_cli_rs/0.0.0",
	}
	account, err := inspectionAccountID(raw)
	if err != nil {
		return codexOfficialWindows{}, err
	}
	if account == "" {
		name := credentials.First(raw, "name", "file_name")
		if name != "" {
			if fileBody, dlErr := r.svc.rt.Gateway().DownloadAuthFile(ctx, name); dlErr == nil {
				var detail map[string]any
				if json.Unmarshal(fileBody, &detail) == nil && detail != nil {
					if a2, aErr := inspectionAccountID(detail); aErr == nil && a2 != "" {
						account = a2
					}
				}
			}
		}
	}
	if account != "" {
		headers["Chatgpt-Account-Id"] = account
	}
	authIndex := credentials.First(raw, "auth_index", "authIndex")
	resp, err := r.svc.rt.Gateway().ProxyAPICall(ctx, pool.ProxyAPICallRequest{
		AuthIndex: authIndex,
		Method:    http.MethodGet,
		URL:       "https://chatgpt.com/backend-api/wham/usage",
		Headers:   headers,
	})
	if err != nil {
		return codexOfficialWindows{}, errors.New("官方额度查询失败，保持状态")
	}
	if resp.StatusCode != 200 {
		return codexOfficialWindows{}, fmt.Errorf("官方额度查询失败（HTTP %d），保持状态", resp.StatusCode)
	}
	return parseCodexOfficialWindows(resp.Body)
}

func (r *AccountInspectionRunner) setStatus(ctx context.Context, raw map[string]any, disabled bool, expectedCfg InspectionConfig) (map[string]any, error) {
	r.mutationMu.Lock()
	defer r.mutationMu.Unlock()

	r.mu.Lock()
	if !reflect.DeepEqual(r.config, expectedCfg) {
		r.mu.Unlock()
		return nil, errors.New("配置已变化，取消本次启停")
	}
	r.mu.Unlock()

	fresh, err := r.listAuthFiles(ctx)
	if err != nil {
		return nil, err
	}
	wantID := inspectionIdentityFromMap(raw)
	var target map[string]any
	matches := 0
	for _, candidate := range fresh {
		if inspectionIdentityFromMap(candidate) == wantID {
			target = candidate
			matches++
		}
	}
	if matches != 1 || credentials.Bool(target["disabled"]) == disabled {
		return nil, errors.New("凭证身份或状态已变化，保持状态")
	}
	if !disabled {
		r.mu.Lock()
		owner, exists := r.owners[wantID.AuthIndex]
		ignoreExt := r.config.IgnoreExternalChanges
		r.mu.Unlock()
		if !exists || owner.Identity != inspectionIdentityFromMap(target) || owner.Phase != "owned" {
			return nil, errors.New("启停归属不确定，需要人工处理")
		}
		if !ignoreExt && (strings.TrimSpace(owner.UpdatedAt) == "" || owner.UpdatedAt != credentials.First(target, "updated_at")) {
			return nil, errors.New("托管凭证已被外部修改，暂停自动恢复")
		}
	}
	fileCount := 0
	for _, candidate := range fresh {
		if inspectionSameFile(candidate, target) {
			fileCount++
		}
	}
	if fileCount != 1 || credentials.Bool(target["runtime_only"]) {
		return nil, errors.New("共享文件或临时凭证不自动修改")
	}

	if disabled {
		r.mu.Lock()
		prev, existed := r.owners[wantID.AuthIndex]
		r.owners[wantID.AuthIndex] = InspectionOwner{
			Identity: wantID,
			Phase:    "pending",
			Since:    time.Now().Unix(),
		}
		persistErr := r.persistLocked(ctx)
		if persistErr != nil {
			if existed {
				r.owners[wantID.AuthIndex] = prev
			} else {
				delete(r.owners, wantID.AuthIndex)
			}
			r.mu.Unlock()
			return nil, persistErr
		}
		r.mu.Unlock()
	}

	if err := r.svc.rt.Gateway().SetAuthStatus(ctx, pool.AuthStatusUpdate{
		Name:      credentials.First(target, "id", "runtime_id", "name"),
		AuthIndex: wantID.AuthIndex,
		Disabled:  disabled,
	}); err != nil {
		return nil, err
	}

	after, err := r.listAuthFiles(ctx)
	if err != nil {
		return nil, err
	}
	var updated map[string]any
	confirmed := 0
	for _, candidate := range after {
		if inspectionIdentityFromMap(candidate) == wantID && credentials.Bool(candidate["disabled"]) == disabled {
			updated = candidate
			confirmed++
		}
	}
	if confirmed != 1 {
		return nil, errors.New("CPA 未确认启停结果，请人工检查")
	}
	return updated, nil
}

// recordRowLocked updates per-credential scheduler and appends to pendingRows & history. Caller holds r.mu.
func (r *AccountInspectionRunner) recordRowLocked(row InspectionRow, capturedGen uint64) {
	if slot, ok := r.schedules[row.Identity.AuthIndex]; ok {
		t := r.tickSec()
		prev := slot.reportedGeneration
		if prev > capturedGen {
			prev = capturedGen
		}
		diff := capturedGen - prev
		row.ActivityCount = &diff
		row.LastActivityAt = slot.lastActivityAt
		slot.reportedGeneration = capturedGen
		if row.FiveHour != nil && row.Weekly != nil && row.Status != "未确认" {
			_ = slot.schedule.Sample(
				t,
				*row.FiveHour,
				*row.Weekly,
				r.resetToMonotonic(row.FiveReset),
				r.resetToMonotonic(row.WeeklyReset),
				row.Disabled,
				row.FiveHourThreshold,
				row.WeeklyThreshold,
				r.limitsLocked(),
				capturedGen,
			)
		} else {
			_ = slot.schedule.Fail(t, r.limitsLocked())
		}
		wait := math.Max(0, slot.schedule.Due-t)
		row.NextCheck = time.Now().Unix() + int64(math.Ceil(wait))
		row.IntervalSeconds = math.Ceil(slot.schedule.Due - t)
		row.FivePeakPerMinute = slot.schedule.FivePeak * 60
		row.WeeklyPeakPerMinute = slot.schedule.WeeklyPeak * 60
	}
	r.pendingRows = append(r.pendingRows, row)
	r.history = append(r.history, row)
	if len(r.history) > 100 {
		r.history = r.history[len(r.history)-100:]
	}
}

func (r *AccountInspectionRunner) inspectOne(ctx context.Context, raw map[string]any, fileCount int) {
	ident := inspectionIdentityFromMap(raw)
	id := ident.AuthIndex

	r.mu.Lock()
	cfg := cloneInspectionConfig(r.config)
	owner, hasOwner := r.owners[id]
	var capturedGen uint64
	if slot, ok := r.schedules[id]; ok {
		capturedGen = slot.schedule.Generation()
	}
	r.mu.Unlock()

	provider := pool.NormalizeProviderName(credentials.First(raw, "provider", "type"))
	if provider == "" {
		provider = "codex"
	}
	row := InspectionRow{
		Identity:          ident,
		Provider:          provider,
		Account:           credentials.First(raw, "email", "account", "account_id", "name"),
		Alias:             credentials.First(raw, "note"),
		Plan:              credentials.SubscriptionPlan(raw, provider),
		Disabled:          credentials.Bool(raw["disabled"]),
		Managed:           true,
		Owned:             hasOwner,
		FiveHourThreshold: cfg.FiveHour,
		WeeklyThreshold:   cfg.Weekly,
		CheckedAt:         time.Now().Unix(),
		Status:            "观察",
	}

	finish := func() {
		r.mu.Lock()
		r.recordRowLocked(row, capturedGen)
		r.mu.Unlock()
	}

	if ov, exists := cfg.Overrides[id]; exists {
		if ov.Identity != ident {
			row.Status = "未确认"
			row.Reason = "单凭证配置身份已变化，请重新保存"
			finish()
			return
		}
		if ov.FiveHour != nil {
			row.FiveHourThreshold = *ov.FiveHour
		}
		if ov.Weekly != nil {
			row.WeeklyThreshold = *ov.Weekly
		}
		if ov.Managed != nil {
			row.Managed = *ov.Managed
		}
	}

	if id == "" || ident.ID == "" || ident.Name == "" || credentials.Bool(raw["runtime_only"]) || fileCount != 1 {
		row.Status = "未确认"
		row.Reason = "凭证身份不完整、共享文件或临时凭证，跳过"
		finish()
		return
	}
	if hasOwner && (owner.Identity != ident || owner.Phase != "owned") {
		row.Status = "未确认"
		row.Reason = "启停归属不确定，需要人工处理"
		finish()
		return
	}
	if hasOwner && !credentials.Bool(raw["disabled"]) {
		r.mu.Lock()
		delete(r.owners, id)
		if cfg.IgnoreExternalChanges {
			hasOwner = false
			row.Owned = false
			r.pushEventLocked(ident.Name, "继续托管", "忽略外部启用，继续按额度阈值管理")
			_ = r.persistLocked(ctx)
			r.mu.Unlock()
		} else {
			managedFalse := false
			r.config.Overrides[id] = InspectionOverride{Identity: ident, Managed: &managedFalse}
			r.pushEventLocked(ident.Name, "接管已取消", "检测到外部启用，暂停此凭证自动管理")
			_ = r.persistLocked(ctx)
			row.Managed = false
			row.Owned = false
			row.Status = "手动接管"
			row.Reason = "检测到外部启用，已暂停自动管理"
			r.recordRowLocked(row, capturedGen)
			r.mu.Unlock()
			return
		}
	}
	if !cfg.IgnoreExternalChanges && hasOwner && credentials.Bool(raw["disabled"]) {
		if strings.TrimSpace(owner.UpdatedAt) == "" || owner.UpdatedAt != credentials.First(raw, "updated_at") {
			row.Status = "未确认"
			row.Reason = "托管凭证已被外部修改，暂停自动恢复，请人工处理"
			finish()
			return
		}
	}

	var fiveVal, weekVal float64
	var fiveReset, weekReset int64
	if provider == "codex" {
		w, err := r.fetchCodexQuota(ctx, raw)
		if err != nil {
			row.Status = "未确认"
			row.Reason = err.Error()
			finish()
			return
		}
		// Share observed Codex windows with unified pool_resource_windows.
		if w.rawPayload != nil {
			item := credentials.Item{
				ID:        credentials.Identity(raw).ID,
				Name:      ident.Name,
				AuthIndex: ident.AuthIndex,
				Provider:  "codex",
				Account:   row.Account,
				Disabled:  row.Disabled,
				Raw: raw,
			}
			windows := []map[string]any{}
			credentials.QuotaWindows(w.rawPayload, "", &windows)
			observed := time.Now()
			if r.svc.deps.Credentials.WindowUsage(ctx, item, windows, observed) == nil {
				r.svc.deps.Plans.ObserveCredentialWindowForecast(ctx, item, windows, observed)
			}
		}
		fiveVal, weekVal = w.five, w.week
		fiveReset, weekReset = w.fiveReset, w.weekReset
	} else {
		item := credentials.Item{
			ID:        credentials.Identity(raw).ID,
			Name:      ident.Name,
			AuthIndex: ident.AuthIndex,
			Provider:  provider,
			Account:   row.Account,
			Disabled:  row.Disabled,
			Raw: raw,
		}
		res := r.svc.deps.Credentials.NormalizeItemToPool(item)
		obsWindows, obsErr := r.svc.rt.Adapters().ObserveWindows(ctx, r.svc.rt.Gateway(), res)
		if obsErr != nil || len(obsWindows) == 0 {
			row.Status = "未确认"
			if obsErr != nil {
				row.Reason = obsErr.Error()
			} else {
				row.Reason = "额度信息缺失，保持状态"
			}
			finish()
			return
		}
		_ = r.svc.deps.Plans.ObservePoolResourceWindows(ctx, res, obsWindows, nil, nil, time.Now())
		fiveVal, weekVal = 100, 100
		var hasPrimary, hasSecondary bool
		for _, ow := range obsWindows {
			switch ow.WindowKey {
			case pool.Window5h, pool.WindowDaily:
				fiveVal = ow.RemainingPercent
				fiveReset = ow.ResetAtMS / 1000
				hasPrimary = true
			case pool.WindowWeekly:
				weekVal = ow.RemainingPercent
				weekReset = ow.ResetAtMS / 1000
				hasSecondary = true
			}
		}
		if !hasPrimary && !hasSecondary {
			fiveVal = obsWindows[0].RemainingPercent
			fiveReset = obsWindows[0].ResetAtMS / 1000
		}
	}

	row.FiveHour = &fiveVal
	row.Weekly = &weekVal
	row.FiveReset = fiveReset
	row.WeeklyReset = weekReset

	low := fiveVal <= row.FiveHourThreshold || weekVal <= row.WeeklyThreshold
	switch {
	case row.Disabled:
		row.Status = "已禁用"
	case low:
		row.Status = "低于阈值"
	default:
		row.Status = "可用"
	}

	if !cfg.Enabled || !row.Managed {
		row.Reason = "自动管理已关闭"
		finish()
		return
	}
	if row.Disabled && !hasOwner {
		row.Reason = "手动或其他程序禁用，不自动恢复"
		finish()
		return
	}

	if !row.Disabled && low {
		why := "周剩余额度达到阈值"
		if fiveVal <= row.FiveHourThreshold {
			why = "5 小时剩余额度达到阈值"
		}
		updated, err := r.setStatus(ctx, raw, true, cfg)
		if err != nil {
			row.Status = "未确认"
			row.Reason = err.Error()
			finish()
			return
		}
		r.mu.Lock()
		o := r.owners[id]
		o.Phase = "owned"
		o.UpdatedAt = credentials.First(updated, "updated_at")
		r.owners[id] = o
		r.pushEventLocked(ident.Name, "自动禁用", why)
		_ = r.persistLocked(ctx)
		r.mu.Unlock()
		row.Disabled = true
		row.Owned = true
		row.Status = "自动禁用"
		row.Reason = why
	} else if row.Disabled && !low && hasOwner {
		r.mu.Lock()
		if !reflect.DeepEqual(r.config, cfg) {
			row.Reason = "配置变化，下次检查处理"
			r.recordRowLocked(row, capturedGen)
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		if _, err := r.setStatus(ctx, raw, false, cfg); err != nil {
			row.Status = "未确认"
			row.Reason = err.Error()
			finish()
			return
		}
		r.mu.Lock()
		delete(r.owners, id)
		r.pushEventLocked(ident.Name, "自动启用", "两个窗口均已高于阈值")
		_ = r.persistLocked(ctx)
		r.mu.Unlock()
		row.Disabled = false
		row.Owned = false
		row.Status = "可用"
		row.Reason = "额度恢复，已自动启用"
	} else if hasOwner {
		switch {
		case fiveVal <= row.FiveHourThreshold && weekVal <= row.WeeklyThreshold:
			row.Reason = "5 小时与周额度均未恢复，等待窗口刷新"
		case fiveVal <= row.FiveHourThreshold:
			row.Reason = "5 小时额度仍低于阈值，等待该窗口恢复"
		default:
			row.Reason = "周额度仍低于阈值，等待该窗口恢复"
		}
	}
	finish()
}

func (r *AccountInspectionRunner) Scan(ctx context.Context, force bool) {
	if !r.runMu.TryLock() {
		return
	}
	defer r.runMu.Unlock()

	r.mu.Lock()
	r.running = true
	r.pendingRows = []InspectionRow{}
	r.lastError = ""
	r.mu.Unlock()

	incompleteInventory := false
	files, listErr := r.listAuthFiles(ctx)
	if listErr != nil {
		r.mu.Lock()
		r.lastError = "无法读取 CPA 凭证列表，请检查系统设置中的 CPA 地址与管理密钥"
		r.mu.Unlock()
	} else {
		seen := map[string]bool{}
		for _, item := range files {
			typ := strings.ToLower(credentials.First(item, "type", "provider"))
			if !r.svc.rt.Adapters().For(typ).Capabilities().Inspection {
				continue
			}
			r.mu.Lock()
			stopping := r.stopping
			r.mu.Unlock()
			if stopping || ctx.Err() != nil {
				break
			}
			ident := inspectionIdentityFromMap(item)
			if ident.AuthIndex == "" || ident.ID == "" || ident.Name == "" {
				incompleteInventory = true
				continue
			}
			seen[ident.AuthIndex] = true

			r.mu.Lock()
			slot, exists := r.schedules[ident.AuthIndex]
			if !exists || slot.identity != ident {
				slot = &inspectionSlot{identity: ident, schedule: newInspectionSchedule()}
				r.schedules[ident.AuthIndex] = slot
			}
			if !force && !slot.schedule.Ready(r.tickSec()) {
				for _, prev := range r.rows {
					if prev.Identity.AuthIndex == ident.AuthIndex {
						r.pendingRows = append(r.pendingRows, prev)
						break
					}
				}
				r.mu.Unlock()
				continue
			}
			r.mu.Unlock()

			fileCount := 0
			for _, candidate := range files {
				if inspectionSameFile(candidate, item) {
					fileCount++
				}
			}
			r.inspectOne(ctx, item, fileCount)
		}

		r.mu.Lock()
		for k := range r.schedules {
			if !seen[k] {
				delete(r.schedules, k)
			}
		}
		r.mu.Unlock()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastChecked = time.Now().Unix()
	if r.lastError == "" {
		r.rows = r.pendingRows
	}
	r.checkGeneration++
	r.running = false
	limits := r.limitsLocked()
	invInterval := limits.Maximum
	if r.lastError == "" && incompleteInventory {
		if r.incompleteInventoryRetries < 2 {
			r.incompleteInventoryRetries++
			invInterval = limits.Minimum
		}
	} else if r.lastError == "" {
		r.incompleteInventoryRetries = 0
	}
	nowMono := r.tickSec()
	r.inventoryDue = nowMono + invInterval
	if r.lastError != "" {
		for _, slot := range r.schedules {
			_ = slot.schedule.Fail(nowMono, limits)
		}
	}
	r.nextCheck = time.Now().Unix() + int64(math.Ceil(math.Max(0, r.deadlineLocked()-nowMono)))
	if err := r.persistLocked(ctx); err != nil {
		r.lastError = "检查历史保存失败，已暂停自动管理"
		r.config.Enabled = false
	}
}

func (r *AccountInspectionRunner) State(ctx context.Context) InspectionStateResponse {
	appCfg, err := r.svc.rt.LoadConfig(ctx)
	cpaConfigured := err == nil && strings.TrimSpace(appCfg.Collector.CLIProxyURL) != "" && strings.TrimSpace(appCfg.Collector.ManagementKey) != ""

	r.mu.Lock()
	defer r.mu.Unlock()
	nowUnix := time.Now().Unix()
	nowMono := r.tickSec()
	next := nowUnix + int64(math.Ceil(math.Max(0, r.deadlineLocked()-nowMono)))
	rows := make([]InspectionRow, len(r.rows))
	copy(rows, r.rows)
	for i := range rows {
		if slot, ok := r.schedules[rows[i].Identity.AuthIndex]; ok {
			rows[i].ActivityTotal = slot.schedule.Generation()
			rows[i].NextCheck = nowUnix + int64(math.Ceil(math.Max(0, slot.schedule.Due-nowMono)))
		}
	}
	events := make([]InspectionEvent, len(r.events))
	copy(events, r.events)
	history := make([]InspectionRow, len(r.history))
	copy(history, r.history)
	return InspectionStateResponse{
		Config:          cloneInspectionConfig(r.config),
		CPAConfigured:   cpaConfigured,
		Rows:            rows,
		Events:          events,
		History:         history,
		Running:         r.running,
		LastChecked:     r.lastChecked,
		CheckGeneration: r.checkGeneration,
		NextCheck:       next,
		Error:           r.lastError,
	}
}

func (r *AccountInspectionRunner) SaveConfig(ctx context.Context, next InspectionConfig) (InspectionStateResponse, error) {
	if err := validateInspectionConfig(&next); err != nil {
		return InspectionStateResponse{}, err
	}
	r.mutationMu.Lock()
	defer r.mutationMu.Unlock()

	r.mu.Lock()
	old := r.config
	r.config = cloneInspectionConfig(next)
	nowMono := r.tickSec()
	limits := r.limitsLocked()
	for _, slot := range r.schedules {
		_ = slot.schedule.Reconfigure(nowMono, limits)
	}
	if err := r.persistLocked(ctx); err != nil {
		r.config = old
		r.mu.Unlock()
		return InspectionStateResponse{}, err
	}
	r.forceWake = true
	r.mu.Unlock()
	r.signalWake()
	return r.State(ctx), nil
}

func (svc *Service) ensureInspectionRunner(ctx context.Context) *AccountInspectionRunner {
	svc.runnerMu.Lock()
	if svc.runner == nil {
		svc.runner = NewAccountInspectionRunner(svc)
		svc.runner.loadPersisted(ctx)
	}
	r := svc.runner
	svc.runnerMu.Unlock()
	return r
}

func (svc *Service) handleAccountInspection(w http.ResponseWriter, r *http.Request) error {
	if _, err := svc.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	runner := svc.ensureInspectionRunner(r.Context())
	sub := strings.TrimPrefix(r.URL.Path, "/api/account-inspection")
	switch sub {
	case "/state":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, runner.State(r.Context()))
		return nil
	case "/settings":
		if err := core.RequireMethod(r, http.MethodPut); err != nil {
			return err
		}
		var payload InspectionConfig
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		state, err := runner.SaveConfig(r.Context(), payload)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, state)
		return nil
	case "/check":
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		runner.TriggerCheck()
		core.WriteJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
		return nil
	default:
		return core.NotFoundError("Not Found")
	}
}
