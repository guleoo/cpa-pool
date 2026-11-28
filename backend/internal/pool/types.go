package pool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	KindCredential = "credential"
	KindProvider   = "provider"

	StatusActive   = "active"
	StatusDisabled = "disabled"
	StatusMissing  = "missing"

	WindowNone    = "none"
	Window5h      = "5h"
	WindowDaily   = "daily"
	WindowWeekly  = "weekly"
	WindowMonthly = "monthly"

	FiveHourPeriodSeconds = 5 * 3600
	DailyPeriodSeconds    = 24 * 3600
	WeeklyPeriodSeconds   = 7 * 24 * 3600
	MonthlyApproxSeconds  = 30 * 24 * 3600
)

type ProviderCapabilities struct {
	WindowQuota      bool     `json:"window_quota"`
	SupportedWindows []string `json:"supported_windows,omitempty"`
	FollowCycle      bool     `json:"follow_cycle"`
	Inspection       bool     `json:"inspection"`
	ModelConfig      bool     `json:"model_config"`
	Subscription     bool     `json:"subscription"`
	ResetCredits     bool     `json:"reset_credits"`
}

type PoolResource struct {
	ResourceKey         string               `json:"resource_key"`
	Kind                string               `json:"kind"`
	Provider            string               `json:"provider"`
	DisplayName         string               `json:"display_name"`
	Account             string               `json:"account"`
	Status              string               `json:"status"`
	Priority            int                  `json:"priority"`
	Note                string               `json:"note"`
	RuntimeOnly         bool                 `json:"runtime_only"`
	RouteProvider       string               `json:"route_provider"`
	RouteAuthIndex      string               `json:"route_auth_index"`
	RouteCredentialID   string               `json:"route_credential_id"`
	RouteCredentialName string               `json:"route_credential_name"`
	RouteCompatName     string               `json:"route_compat_name"`
	Capabilities        ProviderCapabilities `json:"capabilities"`
	Metadata            map[string]any       `json:"metadata,omitempty"`
	LastSyncedAt        time.Time            `json:"last_synced_at"`
	UpdatedAt           time.Time            `json:"updated_at"`
}

type ObservedWindow struct {
	WindowKey        string         `json:"window_key"`
	WindowLabel      string         `json:"window_label"`
	RemainingPercent float64        `json:"remaining_percent"`
	UsedPercent      float64        `json:"used_percent"`
	PeriodSeconds    int64          `json:"period_seconds"`
	CycleStartMS     int64          `json:"cycle_start_ms"`
	CycleEndMS       int64          `json:"cycle_end_ms"`
	ResetAtMS        int64          `json:"reset_at_ms"`
	Raw              map[string]any `json:"raw,omitempty"`
}

type UsageIdentity struct {
	Provider  string
	AuthIndex string
	AuthName  string
	Model     string
}

type RouteTarget struct {
	PlanID         int     `json:"plan_id"`
	PlanName       string  `json:"plan_name"`
	ResourceKey    string  `json:"resource_key"`
	ResourceKind   string  `json:"resource_kind"`
	Provider       string  `json:"provider"`
	CredentialID   string  `json:"credential_id,omitempty"`
	CredentialName string  `json:"credential_name,omitempty"`
	AuthIndex      string  `json:"auth_index,omitempty"`
	CompatName     string  `json:"compat_name,omitempty"`
	RemainingUSD   float64 `json:"remaining_usd"`
}

type RawAuthFile struct {
	ID                      string
	Name                    string
	AuthIndex               string
	Provider                string
	Account                 string
	Plan                    string
	SubscriptionActiveUntil *string
	Note                    string
	Priority                int
	Disabled                bool
	RuntimeOnly             bool
	Status                  string
	StatusMessage           string
	Raw                     map[string]any
}

type AuthStatusUpdate struct {
	Name      string
	AuthIndex string
	Disabled  bool
}

type AuthFieldsPatch struct {
	Name      string
	AuthIndex string
	Fields    map[string]any
}

type ProxyAPICallRequest struct {
	AuthIndex string            `json:"authIndex"`
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"header,omitempty"`
	Data      string            `json:"data,omitempty"`
}

type ProxyAPICallResponse struct {
	StatusCode int
	Body       []byte
}

type QuotaResetResult struct {
	Success bool           `json:"success"`
	Message string         `json:"message,omitempty"`
	Data    map[string]any `json:"data,omitempty"`
}

func NormalizeProviderName(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case "openai", "openai-codex":
		return "codex"
	case "anthropic":
		return "claude"
	case "grok":
		return "xai"
	default:
		return p
	}
}

func OpenAICompatibleProviderKey(name string) string {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return ""
	}
	if trimmed == "openai-compatibility" || strings.HasPrefix(trimmed, "openai-compatible-") {
		return trimmed
	}
	return "openai-compatible-" + trimmed
}

func ResourceKeyForCredential(provider, authIndex, credID, credName string) string {
	normProvider := NormalizeProviderName(provider)
	if normProvider == "" {
		normProvider = "unknown"
	}
	ident := strings.TrimSpace(authIndex)
	if ident == "" {
		ident = strings.TrimSpace(credID)
	}
	if ident == "" {
		ident = strings.TrimSpace(credName)
	}
	return "cred:" + normProvider + ":" + ident
}

func ResourceKeyForProvider(section, nameOrIdentity string) string {
	sec := strings.ToLower(strings.TrimSpace(section))
	if sec == "" {
		sec = "custom"
	}
	trimmed := strings.ToLower(strings.TrimSpace(nameOrIdentity))
	if sec == "openai-compatibility" || sec == "openai" {
		return "provider:" + OpenAICompatibleProviderKey(trimmed)
	}
	if trimmed == "" {
		return "provider:" + sec
	}
	sum := sha256.Sum256([]byte(sec + "\x00" + trimmed))
	return "provider:" + sec + ":" + hex.EncodeToString(sum[:8])
}

func ClassifyWindowKey(periodSeconds int64, name, providerWindowID string) string {
	if periodSeconds >= 5*24*3600 {
		return WindowWeekly
	}
	if periodSeconds >= 20*3600 && periodSeconds <= 36*3600 {
		return WindowDaily
	}
	if periodSeconds > 0 && periodSeconds <= 12*3600 {
		return Window5h
	}
	combined := strings.ToLower(strings.TrimSpace(name + " " + providerWindowID))
	switch {
	case strings.Contains(combined, "week") || strings.Contains(combined, "7d") || strings.Contains(combined, "secondary"):
		return WindowWeekly
	case strings.Contains(combined, "day") || strings.Contains(combined, "24h") || strings.Contains(combined, "daily"):
		return WindowDaily
	case strings.Contains(combined, "5h") || strings.Contains(combined, "five") || strings.Contains(combined, "primary") || strings.Contains(combined, "hour"):
		return Window5h
	}
	if id := strings.TrimSpace(providerWindowID); id != "" {
		return strings.ToLower(id)
	}
	if n := strings.TrimSpace(name); n != "" {
		return strings.ToLower(strings.ReplaceAll(n, " ", "_"))
	}
	return ""
}

func EstimateWindowForecastUSD(usedPercent, currentCost, previousCost float64) (totalUSD float64, basis string) {
	if currentCost > 0 && !math.IsNaN(usedPercent) && !math.IsInf(usedPercent, 0) && usedPercent > 0 && usedPercent <= 100 {
		multiplier := 100.0 / usedPercent
		forecast := math.Round(currentCost*multiplier*100) / 100
		if forecast < currentCost {
			forecast = currentCost
		}
		if !math.IsNaN(forecast) && !math.IsInf(forecast, 0) {
			return RoundUSD(forecast, 4), "quota"
		}
	}
	if previousCost > 0 && !math.IsNaN(previousCost) && !math.IsInf(previousCost, 0) {
		return RoundUSD(previousCost, 4), "previous"
	}
	return 0, ""
}

func ForecastRemainingUSD(totalUSD, remainingPercent float64) float64 {
	if totalUSD <= 0 || remainingPercent <= 0 {
		return 0
	}
	if remainingPercent > 100 {
		remainingPercent = 100
	}
	return RoundUSD(totalUSD*(remainingPercent/100.0), 4)
}

func RoundUSD(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}

func MarshalCapabilities(caps ProviderCapabilities) string {
	raw, err := json.Marshal(caps)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func UnmarshalCapabilities(raw string) ProviderCapabilities {
	var caps ProviderCapabilities
	if strings.TrimSpace(raw) == "" {
		return caps
	}
	_ = json.Unmarshal([]byte(raw), &caps)
	return caps
}

func MarshalMetadata(m map[string]any) string {
	if len(m) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func UnmarshalMetadata(raw string) map[string]any {
	out := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func mapText(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func mapFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func mapInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	default:
		return 0
	}
}

func parseTimeMS(v any) int64 {
	switch x := v.(type) {
	case float64:
		if x <= 0 {
			return 0
		}
		if x < 10_000_000_000 {
			return int64(x * 1000)
		}
		return int64(x)
	case int64:
		if x <= 0 {
			return 0
		}
		if x < 10_000_000_000 {
			return x * 1000
		}
		return x
	case int:
		return parseTimeMS(int64(x))
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UnixMilli()
			}
		}
	}
	return 0
}
