package apptest

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"
)

func TestCredentialCreditsBalanceRequiresRealPositiveFiniteBalance(t *testing.T) {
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
