package credentials

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestCredentialResetCreditsSeparateBalanceAndAccountIdentity(t *testing.T) {
	t.Parallel()
	item := credentialItem{Provider: "codex", AuthIndex: "index", Raw: map[string]any{"id_token": map[string]any{"chatgpt_account_id": "workspace"}}}
	dedicated := 0
	a, _ := newTestCredentialsService(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			URL    string            `json:"url"`
			Header map[string]string `json:"header"`
		}
		json.NewDecoder(r.Body).Decode(&request)
		if request.URL != credentialResetCreditsURL || request.Header["Chatgpt-Account-Id"] != "workspace" || request.Header["OpenAI-Beta"] != "codex-1" {
			t.Errorf("incorrect scoped reset-credit request")
		}
		dedicated++
		json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": map[string]any{"available_count": 3, "credits": []any{map[string]any{"id": "one", "reset_type": "codex_rate_limits", "status": "available", "expires_at": "2026-12-01T00:00:00Z"}, map[string]any{"id": "spent", "reset_type": "codex_rate_limits", "status": "used", "expires_at": "2026-12-01T00:00:00Z"}}}})
	})
	summary := map[string]any{"credits": map[string]any{"balance": 12.345}, "rate_limit_reset_credits": map[string]any{"available_count": 99.0}}
	state := a.credentialResetCredits(context.Background(), item, summary)
	if dedicated != 1 || !state.Observed || state.AvailableCount == nil || *state.AvailableCount != 3 || len(state.Expiries) != 1 || !state.CanReset {
		t.Fatalf("state=%+v", state)
	}
	if balance := credentialCreditsBalance(summary, "codex"); balance == nil || *balance != 12.345 {
		t.Fatal("balance replaced by reset count")
	}
	item.Raw["account_id"] = "other-workspace"
	if _, err := credentialCodexHeaders(item, true); err == nil {
		t.Fatal("conflicting workspace identity accepted")
	}
}
func TestCredentialResetQuotaRequiresConfirmationFreshCreditsAndExplicitOutcome(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"reset", "already_redeemed", "nothing_to_reset", "no_credit", "", "other"} {
		t.Run(outcome, func(t *testing.T) {
			reads, consumes, cooldowns := 0, 0, 0
			a, _ := newTestCredentialsService(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v0/management/reset-quota" {
					cooldowns++
					json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
					return
				}
				var request struct {
					URL    string `json:"url"`
					Method string `json:"method"`
					Data   string `json:"data"`
				}
				json.NewDecoder(r.Body).Decode(&request)
				if request.URL == credentialResetCreditsURL {
					reads++
					json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": map[string]any{"available_count": 1}})
					return
				}
				if request.URL != credentialResetCreditsURL+"/consume" || request.Method != "POST" {
					t.Error("unexpected consuming destination")
				}
				var nonce map[string]string
				json.Unmarshal([]byte(request.Data), &nonce)
				if len(nonce["redeem_request_id"]) != 36 {
					t.Error("missing redemption identity")
				}
				consumes++
				json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": map[string]any{"code": outcome}})
			})
			item := credentialItem{Provider: "codex", AuthIndex: "index"}
			if _, err := a.resetCredentialQuota(context.Background(), item, nil); err == nil || reads != 0 || consumes != 0 {
				t.Fatal("spent without confirmation")
			}
			_, err := a.resetCredentialQuota(context.Background(), item, map[string]any{"confirmed": true})
			valid := outcome == "reset" || outcome == "already_redeemed"
			if (err == nil) != valid || reads != 1 || consumes != 1 || (valid && cooldowns != 1) || (!valid && cooldowns != 0) {
				t.Fatalf("outcome=%q err=%v reads%d consumes%d cooldowns%d", outcome, err, reads, consumes, cooldowns)
			}
		})
	}
}
func TestCredentialResetCreditFailureDoesNotEnableSpendOrLeakProviderBody(t *testing.T) {
	t.Parallel()
	a, _ := newTestCredentialsService(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"status_code": 401, "body": "private-provider-secret"})
	})
	item := credentialItem{Provider: "codex", AuthIndex: "index"}
	state := a.credentialResetCredits(context.Background(), item, map[string]any{"rate_limit_reset_credits": map[string]any{"available_count": 3.0}})
	if state.AvailableCount == nil || *state.AvailableCount != 3 || state.CanReset || state.Error == nil || strings.Contains(*state.Error, "private-provider-secret") {
		t.Fatalf("state=%+v", state)
	}
	if _, err := a.resetCredentialQuota(context.Background(), item, map[string]any{"confirmed": true}); err == nil || strings.Contains(err.Error(), "private-provider-secret") {
		t.Fatalf("err=%v", err)
	}
}
