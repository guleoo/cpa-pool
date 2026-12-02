package credentials

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/pool"
)

const (
	autoResetCooldown       = 10 * time.Minute
	autoResetMaxEvents      = 100
	defaultWeeklyPeriodSecs = int64(7 * 24 * 3600)
)

// AutoResetConfig controls automatic Codex reset-credit consumption based on
// the computed value ratio (性价比系数).
type AutoResetConfig struct {
	Enabled                 bool     `json:"enabled"`
	CheckIntervalMinutes    int      `json:"check_interval_minutes"`
	MinValueRatio           float64  `json:"min_value_ratio"`
	TriggerRemainingPercent float64  `json:"trigger_remaining_percent"`
	ExpiryBoostHours        int      `json:"expiry_boost_hours"`
	ExcludedAuthIndexes     []string `json:"excluded_auth_indexes"`
}

// ResetCardEvaluation describes the cost-effectiveness calculation for spending
// a Codex reset card on a credential at a given point in time.
type ResetCardEvaluation struct {
	Eligible               bool    `json:"eligible"`
	ShouldReset            bool    `json:"should_reset"`
	ValueRatio             float64 `json:"value_ratio"`
	BaseRatio              float64 `json:"base_ratio"`
	UsedRatio              float64 `json:"used_ratio"`
	TimeSavedRatio         float64 `json:"time_saved_ratio"`
	ExpiryBoost            float64 `json:"expiry_boost"`
	ExpiresBeforeReset     bool    `json:"expires_before_reset"`
	WeeklyUsedPercent      float64 `json:"weekly_used_percent"`
	WeeklyRemainingPercent float64 `json:"weekly_remaining_percent"`
	WeeklyResetAt          *string `json:"weekly_reset_at,omitempty"`
	EarliestExpiryAt       *string `json:"earliest_expiry_at,omitempty"`
	Threshold              float64 `json:"threshold"`
	Reason                 string  `json:"reason"`
}

type AutoResetEvent struct {
	Time              int64   `json:"time"`
	AuthIndex         string  `json:"auth_index"`
	Name              string  `json:"name"`
	Account           string  `json:"account"`
	Action            string  `json:"action"` // "auto_reset" | "failed"
	ValueRatio        float64 `json:"value_ratio"`
	Threshold         float64 `json:"threshold"`
	WeeklyUsedPercent float64 `json:"weekly_used_percent"`
	TimeSavedRatio    float64 `json:"time_saved_ratio"`
	ExpiryBoost       float64 `json:"expiry_boost"`
	Reason            string  `json:"reason"`
}

type AutoResetStateResponse struct {
	Config      AutoResetConfig  `json:"config"`
	Events      []AutoResetEvent `json:"events"`
	Running     bool             `json:"running"`
	LastChecked int64            `json:"last_checked"`
	NextCheck   int64            `json:"next_check"`
	LastError   string           `json:"last_error"`
}

func DefaultAutoResetConfig() AutoResetConfig {
	return AutoResetConfig{
		Enabled:                 false,
		CheckIntervalMinutes:    10,
		MinValueRatio:           0.50,
		TriggerRemainingPercent: 5.0,
		ExpiryBoostHours:        48,
		ExcludedAuthIndexes:     []string{},
	}
}

func cloneAutoResetConfig(cfg AutoResetConfig) AutoResetConfig {
	out := cfg
	if len(cfg.ExcludedAuthIndexes) > 0 {
		out.ExcludedAuthIndexes = append([]string(nil), cfg.ExcludedAuthIndexes...)
	} else {
		out.ExcludedAuthIndexes = []string{}
	}
	return out
}

func validateAutoResetConfig(cfg *AutoResetConfig) error {
	if cfg.CheckIntervalMinutes < 1 || cfg.CheckIntervalMinutes > 1440 {
		return core.ValidationError("自动重置检查间隔须为 1–1440 分钟的整数")
	}
	if math.IsNaN(cfg.MinValueRatio) || math.IsInf(cfg.MinValueRatio, 0) || cfg.MinValueRatio < 0.05 || cfg.MinValueRatio > 1.0 {
		return core.ValidationError("性价比系数阈值必须在 0.05 到 1.00 之间")
	}
	if math.IsNaN(cfg.TriggerRemainingPercent) || math.IsInf(cfg.TriggerRemainingPercent, 0) || cfg.TriggerRemainingPercent < 0 || cfg.TriggerRemainingPercent > 100 {
		return core.ValidationError("周剩余额度触发阈值必须在 0 到 100 之间")
	}
	if cfg.ExpiryBoostHours < 0 || cfg.ExpiryBoostHours > 720 {
		return core.ValidationError("临期加速窗口须为 0–720 小时之间的整数")
	}
	seen := make(map[string]bool, len(cfg.ExcludedAuthIndexes))
	cleaned := make([]string, 0, len(cfg.ExcludedAuthIndexes))
	for _, raw := range cfg.ExcludedAuthIndexes {
		idx := strings.TrimSpace(raw)
		if idx == "" || seen[idx] {
			continue
		}
		seen[idx] = true
		cleaned = append(cleaned, idx)
	}
	sort.Strings(cleaned)
	cfg.ExcludedAuthIndexes = cleaned
	return nil
}

type ResetCardEvalInput struct {
	HasWeekly              bool
	WeeklyUsedPercent      float64
	WeeklyRemainingPercent float64
	WeeklyResetAt          time.Time
	WeeklyPeriodSeconds    int64
	AvailableCredits       int
	EarliestExpiry         *time.Time
	Now                    time.Time
	Config                 AutoResetConfig
}

func clampUnit(v float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

// EvaluateResetCardValue computes the cost-effectiveness coefficient (性价比系数)
// for consuming a Codex reset credit.
//
// Core formula:
//   - used_ratio       = clamp(weekly_used_percent / 100, 0, 1)
//   - time_saved_ratio = clamp((weekly_reset_at - now) / weekly_period, 0, 1)
//   - base_ratio       = used_ratio * time_saved_ratio
//   - expiry_boost:
//       * If the earliest reset card expires before the weekly window naturally
//         resets, saving the card from expiring is at least worth used_ratio:
//         value_ratio = max(base_ratio, used_ratio).
//       * Else if expiry_boost_hours > 0 and remaining card life < expiry_boost_hours,
//         linearly boost up to 2.0x as expiry approaches:
//         expiry_boost = 1 + (1 - remaining_life / expiry_boost_hours),
//         value_ratio = min(1, base_ratio * expiry_boost).
//
// A reset is recommended (ShouldReset=true) when AvailableCredits > 0,
// ValueRatio >= Config.MinValueRatio, and either WeeklyRemainingPercent <=
// Config.TriggerRemainingPercent or the card expires before the natural reset.
func EvaluateResetCardValue(in ResetCardEvalInput) ResetCardEvaluation {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	cfg := in.Config
	if cfg.MinValueRatio <= 0 {
		cfg = DefaultAutoResetConfig()
	}
	eval := ResetCardEvaluation{
		ExpiryBoost: 1.0,
		Threshold:   core.MathRound(cfg.MinValueRatio, 4),
	}
	if !in.HasWeekly {
		eval.Reason = "缺少周额度窗口数据，无法评估性价比"
		return eval
	}
	periodSecs := in.WeeklyPeriodSeconds
	if periodSecs <= 0 {
		periodSecs = defaultWeeklyPeriodSecs
	}
	usedPct := math.Max(0, math.Min(100, in.WeeklyUsedPercent))
	remPct := math.Max(0, math.Min(100, in.WeeklyRemainingPercent))
	usedRatio := clampUnit(usedPct / 100.0)

	var timeSavedRatio float64
	if !in.WeeklyResetAt.IsZero() && in.WeeklyResetAt.After(now) {
		resetStr := core.APIDateTime(in.WeeklyResetAt)
		eval.WeeklyResetAt = &resetStr
		remainingSecs := in.WeeklyResetAt.Sub(now).Seconds()
		timeSavedRatio = clampUnit(remainingSecs / float64(periodSecs))
	}

	baseRatio := usedRatio * timeSavedRatio
	valueRatio := baseRatio
	expiryBoost := 1.0
	expiresBeforeReset := false

	if in.EarliestExpiry != nil && in.EarliestExpiry.After(now) {
		expStr := core.APIDateTime(*in.EarliestExpiry)
		eval.EarliestExpiryAt = &expStr
		remainingLife := in.EarliestExpiry.Sub(now)
		if !in.WeeklyResetAt.IsZero() && !in.EarliestExpiry.After(in.WeeklyResetAt) {
			expiresBeforeReset = true
			if usedRatio > valueRatio {
				if baseRatio > 0 {
					expiryBoost = usedRatio / baseRatio
				} else if usedRatio > 0 {
					expiryBoost = 2.0
				}
				valueRatio = usedRatio
			}
		} else if cfg.ExpiryBoostHours > 0 {
			boostWindow := time.Duration(cfg.ExpiryBoostHours) * time.Hour
			if remainingLife < boostWindow {
				expiryBoost = 1.0 + (1.0 - remainingLife.Seconds()/boostWindow.Seconds())
				valueRatio = clampUnit(baseRatio * expiryBoost)
			}
		}
	}

	eval.Eligible = true
	eval.WeeklyUsedPercent = core.MathRound(usedPct, 2)
	eval.WeeklyRemainingPercent = core.MathRound(remPct, 2)
	eval.UsedRatio = core.MathRound(usedRatio, 4)
	eval.TimeSavedRatio = core.MathRound(timeSavedRatio, 4)
	eval.BaseRatio = core.MathRound(baseRatio, 4)
	eval.ExpiryBoost = core.MathRound(expiryBoost, 4)
	eval.ExpiresBeforeReset = expiresBeforeReset
	eval.ValueRatio = core.MathRound(valueRatio, 4)

	if in.AvailableCredits <= 0 {
		eval.Reason = fmt.Sprintf("性价比系数 %.2f，但暂无可用重置卡", eval.ValueRatio)
		return eval
	}
	triggered := remPct <= cfg.TriggerRemainingPercent || (expiresBeforeReset && valueRatio >= cfg.MinValueRatio)
	if !triggered {
		eval.Reason = fmt.Sprintf("周剩余额度 %.1f%% 高于触发阈值 %.1f%%（当前性价比系数 %.2f）", remPct, cfg.TriggerRemainingPercent, eval.ValueRatio)
		return eval
	}
	if valueRatio < cfg.MinValueRatio {
		eval.Reason = fmt.Sprintf("性价比系数 %.2f 低于阈值 %.2f，等待自然重置更划算", eval.ValueRatio, cfg.MinValueRatio)
		return eval
	}

	eval.ShouldReset = true
	if expiresBeforeReset {
		eval.Reason = fmt.Sprintf("重置卡将在自然重置前过期，性价比系数 %.2f ≥ 阈值 %.2f，建议自动重置", eval.ValueRatio, cfg.MinValueRatio)
	} else {
		eval.Reason = fmt.Sprintf("性价比系数 %.2f ≥ 阈值 %.2f（周已用 %.1f%%，剩余周期 %.0f%%），满足自动重置条件", eval.ValueRatio, cfg.MinValueRatio, usedPct, timeSavedRatio*100)
	}
	return eval
}

func earliestResetCreditExpiry(expiries []credentialResetCreditExpiry, now time.Time) *time.Time {
	var earliest *time.Time
	for _, entry := range expiries {
		ms := credentialQuotaTime(entry.ExpiresAt)
		if ms <= 0 {
			continue
		}
		t := time.UnixMilli(ms).UTC()
		if !t.After(now) {
			continue
		}
		if earliest == nil || t.Before(*earliest) {
			cp := t
			earliest = &cp
		}
	}
	return earliest
}

// EvaluateResetCardFromWindows extracts the main Codex weekly window and
// earliest card expiry to compute the credential's ResetCardEvaluation.
func EvaluateResetCardFromWindows(windows []pool.ObservedWindow, credits credentialResetCreditState, now time.Time, cfg AutoResetConfig) ResetCardEvaluation {
	var weekly *pool.ObservedWindow
	for i := range windows {
		w := &windows[i]
		if w.WindowKey == pool.WindowWeekly {
			weekly = w
			break
		}
	}
	if weekly == nil {
		for i := range windows {
			w := &windows[i]
			if strings.EqualFold(w.WindowLabel, "weekly") || w.PeriodSeconds >= 6*24*3600 {
				weekly = w
				break
			}
		}
	}
	in := ResetCardEvalInput{
		Now:            now,
		Config:         cfg,
		EarliestExpiry: earliestResetCreditExpiry(credits.Expiries, now),
	}
	if credits.CanReset && credits.AvailableCount != nil {
		in.AvailableCredits = *credits.AvailableCount
	}
	if weekly != nil {
		in.HasWeekly = true
		in.WeeklyUsedPercent = weekly.UsedPercent
		in.WeeklyRemainingPercent = weekly.RemainingPercent
		in.WeeklyPeriodSeconds = weekly.PeriodSeconds
		if weekly.ResetAtMS > 0 {
			in.WeeklyResetAt = time.UnixMilli(weekly.ResetAtMS).UTC()
		}
	}
	return EvaluateResetCardValue(in)
}

type AutoResetRunner struct {
	svc *Service

	mu    sync.Mutex
	runMu sync.Mutex

	wakeCh chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup

	stopping    bool
	forceWake   bool
	running     bool
	config      AutoResetConfig
	events      []AutoResetEvent
	lastChecked int64
	nextCheck   int64
	lastError   string
	lastResetAt map[string]time.Time
}

func NewAutoResetRunner(svc *Service) *AutoResetRunner {
	return &AutoResetRunner{
		svc:         svc,
		wakeCh:      make(chan struct{}, 1),
		config:      DefaultAutoResetConfig(),
		events:      []AutoResetEvent{},
		lastResetAt: map[string]time.Time{},
	}
}

func (r *AutoResetRunner) signalWake() {
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

func (r *AutoResetRunner) loadPersisted(ctx context.Context) {
	var cfgRaw, eventsRaw string
	err := r.svc.rt.ReadConn().QueryRowContext(ctx, `
		SELECT config_json, events_json
		FROM credential_auto_reset_state WHERE id = 1
	`).Scan(&cfgRaw, &eventsRaw)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cfg := DefaultAutoResetConfig()
	if strings.TrimSpace(cfgRaw) != "" && strings.TrimSpace(cfgRaw) != "{}" {
		if json.Unmarshal([]byte(cfgRaw), &cfg) == nil {
			if cfg.CheckIntervalMinutes == 0 {
				cfg.CheckIntervalMinutes = 10
			}
			if cfg.MinValueRatio == 0 {
				cfg.MinValueRatio = 0.50
			}
			if validateAutoResetConfig(&cfg) == nil {
				r.config = cfg
			}
		}
	}
	if strings.TrimSpace(eventsRaw) != "" {
		var events []AutoResetEvent
		if json.Unmarshal([]byte(eventsRaw), &events) == nil && events != nil {
			if len(events) > autoResetMaxEvents {
				events = events[len(events)-autoResetMaxEvents:]
			}
			r.events = events
		}
	}
}

func (r *AutoResetRunner) persistLocked(ctx context.Context) error {
	cfgBytes, err := json.Marshal(r.config)
	if err != nil {
		return err
	}
	eventsBytes, err := json.Marshal(r.events)
	if err != nil {
		return err
	}
	_, err = r.svc.rt.DB.ExecContext(ctx, `
		INSERT INTO credential_auto_reset_state (id, config_json, events_json, updated_at)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			config_json = excluded.config_json,
			events_json = excluded.events_json,
			updated_at = excluded.updated_at
	`, string(cfgBytes), string(eventsBytes), core.DBTime(time.Now()))
	return err
}

func (r *AutoResetRunner) pushEventLocked(ev AutoResetEvent) {
	r.events = append(r.events, ev)
	if len(r.events) > autoResetMaxEvents {
		r.events = r.events[len(r.events)-autoResetMaxEvents:]
	}
}

func (r *AutoResetRunner) Config() AutoResetConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cloneAutoResetConfig(r.config)
}

func (r *AutoResetRunner) State() AutoResetStateResponse {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := make([]AutoResetEvent, len(r.events))
	copy(events, r.events)
	return AutoResetStateResponse{
		Config:      cloneAutoResetConfig(r.config),
		Events:      events,
		Running:     r.running,
		LastChecked: r.lastChecked,
		NextCheck:   r.nextCheck,
		LastError:   r.lastError,
	}
}

func (r *AutoResetRunner) SaveConfig(ctx context.Context, next AutoResetConfig) (AutoResetStateResponse, error) {
	if err := validateAutoResetConfig(&next); err != nil {
		return AutoResetStateResponse{}, err
	}
	r.mu.Lock()
	old := r.config
	r.config = cloneAutoResetConfig(next)
	if err := r.persistLocked(ctx); err != nil {
		r.config = old
		r.mu.Unlock()
		return AutoResetStateResponse{}, err
	}
	if r.config.Enabled {
		r.forceWake = true
	}
	r.mu.Unlock()
	r.signalWake()
	return r.State(), nil
}

func (r *AutoResetRunner) TriggerCheck() {
	r.mu.Lock()
	r.forceWake = true
	r.mu.Unlock()
	r.signalWake()
}

func (r *AutoResetRunner) Start(parent context.Context) {
	r.loadPersisted(parent)
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	r.cancel = cancel
	r.stopping = false
	r.mu.Unlock()

	r.wg.Add(1)
	go r.loop(ctx)
}

func (r *AutoResetRunner) Stop() {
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

func (r *AutoResetRunner) loop(ctx context.Context) {
	defer r.wg.Done()
	for {
		r.mu.Lock()
		if r.stopping || ctx.Err() != nil {
			r.mu.Unlock()
			return
		}
		interval := time.Duration(r.config.CheckIntervalMinutes) * time.Minute
		if interval < time.Minute {
			interval = 10 * time.Minute
		}
		force := r.forceWake
		r.forceWake = false
		enabled := r.config.Enabled
		if enabled {
			r.nextCheck = time.Now().Add(interval).Unix()
		} else {
			r.nextCheck = 0
		}
		r.mu.Unlock()

		if force && enabled {
			r.Scan(ctx)
			continue
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.wakeCh:
			timer.Stop()
			continue
		case <-timer.C:
		}

		r.mu.Lock()
		shouldRun := !r.stopping && r.config.Enabled
		r.mu.Unlock()
		if shouldRun {
			r.Scan(ctx)
		}
	}
}

func (r *AutoResetRunner) Scan(ctx context.Context) {
	if !r.runMu.TryLock() {
		return
	}
	defer r.runMu.Unlock()

	r.mu.Lock()
	cfg := cloneAutoResetConfig(r.config)
	if !cfg.Enabled {
		r.mu.Unlock()
		return
	}
	r.running = true
	r.lastError = ""
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		r.running = false
		r.lastChecked = time.Now().Unix()
		interval := time.Duration(r.config.CheckIntervalMinutes) * time.Minute
		if interval < time.Minute {
			interval = 10 * time.Minute
		}
		if r.config.Enabled {
			r.nextCheck = time.Now().Add(interval).Unix()
		} else {
			r.nextCheck = 0
		}
		_ = r.persistLocked(ctx)
		r.mu.Unlock()
	}()

	appCfg, err := r.svc.rt.LoadConfig(ctx)
	if err != nil || strings.TrimSpace(appCfg.Collector.CLIProxyURL) == "" || strings.TrimSpace(appCfg.Collector.ManagementKey) == "" {
		return
	}

	items, err := r.svc.credentialInventory(ctx)
	if err != nil {
		r.mu.Lock()
		r.lastError = "无法读取 CPA 凭证列表"
		r.mu.Unlock()
		return
	}

	excluded := make(map[string]bool, len(cfg.ExcludedAuthIndexes))
	for _, idx := range cfg.ExcludedAuthIndexes {
		excluded[idx] = true
	}

	anyReset := false
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		if pool.NormalizeProviderName(item.Provider) != "codex" {
			continue
		}
		if item.RuntimeOnly || item.FileCount != 1 || strings.TrimSpace(item.AuthIndex) == "" {
			continue
		}
		if excluded[item.AuthIndex] {
			continue
		}
		if item.Disabled && !r.svc.isInspectionOwned(item.AuthIndex) {
			continue
		}

		r.mu.Lock()
		lastAt, hasCooldown := r.lastResetAt[item.AuthIndex]
		r.mu.Unlock()
		if hasCooldown && time.Since(lastAt) < autoResetCooldown {
			continue
		}

		res := r.svc.NormalizeItemToPool(item)
		obs, obsErr := r.svc.rt.Adapters().ObserveQuota(ctx, r.svc.rt.Gateway(), res)
		if obsErr != nil || len(obs.Windows) == 0 {
			continue
		}
		var decoded any
		if len(obs.RawBody) > 0 {
			_ = json.Unmarshal(obs.RawBody, &decoded)
		}
		credits := r.svc.credentialResetCredits(ctx, item, decoded)
		if !credits.CanReset {
			continue
		}
		now := time.Now()
		eval := EvaluateResetCardFromWindows(obs.Windows, credits, now, cfg)
		if !eval.ShouldReset {
			continue
		}

		r.svc.rt.CredentialsMu.Lock()
		_, resetErr := r.svc.resetCredentialQuota(ctx, item, map[string]any{"confirmed": true})
		r.svc.rt.CredentialsMu.Unlock()

		ev := AutoResetEvent{
			Time:              now.Unix(),
			AuthIndex:         item.AuthIndex,
			Name:              item.Name,
			Account:           item.Account,
			ValueRatio:        eval.ValueRatio,
			Threshold:         eval.Threshold,
			WeeklyUsedPercent: eval.WeeklyUsedPercent,
			TimeSavedRatio:    eval.TimeSavedRatio,
			ExpiryBoost:       eval.ExpiryBoost,
		}
		if resetErr != nil {
			ev.Action = "failed"
			ev.Reason = resetErr.Error()
		} else {
			ev.Action = "auto_reset"
			ev.Reason = eval.Reason
			anyReset = true
			r.mu.Lock()
			r.lastResetAt[item.AuthIndex] = now
			r.mu.Unlock()
		}
		r.mu.Lock()
		r.pushEventLocked(ev)
		_ = r.persistLocked(ctx)
		r.mu.Unlock()
	}

	if anyReset {
		r.svc.triggerInspectionCheck()
	}
}
