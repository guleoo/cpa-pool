package apptest

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"
)

func TestCredentialCreditsBalanceRequiresRealPositiveFiniteBalance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, provider, payload string
		want                    *float64
	}{
		{"positive numeric", "codex", `{"credits":{"has_credits":true,"balance":12.3456}}`, creditsTestPointer(12.3456)},
		{"positive string", "codex", `{"credits":{"hasCredits":"true","unlimited":false,"balance":" 2.500 "}}`, creditsTestPointer(2.5)},
		{"explicit balance without flag", "codex", `{"credits":{"balance":"1.25"}}`, creditsTestPointer(1.25)},
		{"zero", "codex", `{"credits":{"balance":"0"}}`, nil},
		{"negative", "codex", `{"credits":{"balance":-2}}`, nil},
		{"unlimited flag", "codex", `{"credits":{"unlimited":true,"balance":12}}`, nil},
		{"unlimited string flag", "codex", `{"credits":{"unlimited":"yes","balance":12}}`, nil},
		{"no credits", "codex", `{"credits":{"has_credits":false,"balance":12}}`, nil},
		{"non numeric", "codex", `{"credits":{"balance":"unknown"}}`, nil},
		{"infinity", "codex", `{"credits":{"balance":"Infinity"}}`, nil},
		{"nan", "codex", `{"credits":{"balance":"NaN"}}`, nil},
		{"boolean balance", "codex", `{"credits":{"balance":true}}`, nil},
		{"reset count is separate", "codex", `{"rate_limit_reset_credits":{"available_count":3}}`, nil},
		{"OpenAI transport is not a Codex credential", "openai", `{"credits":{"balance":12}}`, nil},
		{"another provider", "claude", `{"credits":{"balance":12}}`, nil},
		{"empty", "codex", `{}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw any
			if err := json.Unmarshal([]byte(tc.payload), &raw); err != nil {
				t.Fatal(err)
			}
			got := credentialCreditsBalance(raw, tc.provider)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("balance=%v, expected hidden", *got)
				}
				return
			}
			if got == nil || math.Abs(*got-*tc.want) > 1e-12 {
				t.Fatalf("balance=%v want=%v", got, tc.want)
			}
		})
	}
}
func creditsTestPointer(value float64) *float64 { return &value }

func TestCredentialQuotaReturnsCreditsBalanceWithoutResetCountConfusion(t *testing.T) {
	t.Parallel()
	item := map[string]any{"name": "credits.json", "auth_index": "credits-index", "provider": "codex"}
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			json.NewEncoder(w).Encode(map[string]any{"files": []any{item}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": `{"credits":{"has_credits":true,"unlimited":false,"balance":"6.789"},"rate_limit_reset_credits":{"available_count":99},"rate_limit":{"primary_window":{"used_percent":10}}}`})
	})
	var response struct {
		Items []struct {
			Value struct {
				Credits *float64 `json:"credits_balance"`
			} `json:"value"`
		} `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(item)}, "action": "quota"}, cookies, &response)
	if len(response.Items) != 1 || response.Items[0].Value.Credits == nil || *response.Items[0].Value.Credits != 6.789 {
		t.Fatalf("quota response %+v", response)
	}
}

func TestCredentialQuotaExhaustedWindowReportsFrozenCapacity(t *testing.T) {
	t.Parallel()
	item := map[string]any{"name": "exhausted.json", "auth_index": "exhausted-index", "provider": "codex"}
	resetAt := time.Now().Add(time.Hour).Unix()
	used := 20.0
	a, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			json.NewEncoder(w).Encode(map[string]any{"files": []any{item}})
			return
		}
		body := fmt.Sprintf(`{"credits":{"has_credits":true,"balance":"5"},"rate_limit":{"primary_window":{"used_percent":%g,"limit_window_seconds":18000,"reset_at":%d}}}`, used, resetAt)
		json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": body})
	})
	type quotaResponse struct {
		Items []struct {
			Value struct {
				Windows []struct {
					WindowKey string   `json:"window_key"`
					Capacity  *float64 `json:"forecast_capacity_usd"`
				} `json:"windows"`
			} `json:"value"`
		} `json:"items"`
	}
	fetch := func() quotaResponse {
		var response quotaResponse
		requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(item)}, "action": "quota"}, cookies, &response)
		if len(response.Items) != 1 || len(response.Items[0].Value.Windows) != 1 {
			t.Fatalf("quota response %+v", response)
		}
		return response
	}
	if got := fetch().Items[0].Value.Windows[0].Capacity; got != nil {
		t.Fatalf("no estimate yet, got capacity %v", *got)
	}

	// The estimator settled on a 50 USD capacity before the window ran out.
	state := `{"origin_ok":true,"has_segment":true,"has_last":true,"last_used":96,"last_cost":48.24,"capacity_usd":50,"segments":1}`
	if _, err := a.db.Exec(`UPDATE pool_resource_windows SET forecast_state_json = ?, forecast_total_usd = 50, forecast_basis = 'quota' WHERE resource_key = ? AND window_key = '5h'`, state, "cred:codex:exhausted-index"); err != nil {
		t.Fatal(err)
	}
	used = 100
	window := fetch().Items[0].Value.Windows[0]
	if window.Capacity == nil || math.Abs(*window.Capacity-50) > 1e-9 {
		t.Fatalf("exhausted window capacity = %v, want frozen 50", window.Capacity)
	}
}
