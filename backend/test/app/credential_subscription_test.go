package apptest

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestCredentialSubscriptionSafeTokenTransportAndRealTimePrecedence(t *testing.T) {
	t.Parallel()
	payload := `{"plan_type":"pro_20x","chatgpt_subscription_active_until":"2026-11-28T00:00:00Z","private":"never_return_token"}`
	jwt := "header." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".signature"
	for _, value := range []any{json.RawMessage(nil), jwt, payload, map[string]any{"chatgpt_subscription_active_until": "2026-11-28T00:00:00Z", "plan_type": "pro_20x"}} {
		raw := map[string]any{"id_token": value, "account_type": "unknown"}
		got := credentialTokenSubscriptionUntil(raw, "codex")
		if got == nil {
			if _, isInvalid := value.(json.RawMessage); !isInvalid {
				t.Fatalf("expiry missing for type %T", value)
			}
			continue
		}
		if *got != "2026-11-28T08:00:00+08:00" || credentialSubscriptionPlan(raw, "codex") != "pro_20x" {
			t.Fatalf("expiry=%s plan=%s", *got, credentialSubscriptionPlan(raw, "codex"))
		}
		if credentialTokenSubscriptionUntil(raw, "claude") != nil {
			t.Fatal("non-Codex token expiry exposed")
		}
	}
	raw := map[string]any{"metadata": map[string]any{"id_token": jwt}}
	if credentialTokenSubscriptionUntil(raw, "codex") == nil {
		t.Fatal("nested token expiry missing")
	}
	for _, invalid := range []any{nil, "invalid", -1.0, "Infinity", 1e30} {
		if credentialSubscriptionTime(invalid) != nil {
			t.Fatal("invalid date accepted")
		}
	}
	for _, valid := range []any{1795824000.0, 1795824000000.0, "1795824000", "2026-11-28T00:00:00Z"} {
		if credentialSubscriptionTime(valid) == nil {
			t.Fatal("valid date missing")
		}
	}
	plan, until := credentialLiveSubscription(map[string]any{"plan_type": "pro_5x", "subscription_active_until": "2026-11-20T00:00:00Z"}, "codex")
	if plan == nil || *plan != "pro_5x" || until == nil || *until != "2026-11-20T08:00:00+08:00" {
		t.Fatal("live transport")
	}
	item := map[string]any{"name": "sub.json", "auth_index": "index", "provider": "codex", "id_token": jwt}
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"files": []any{item}})
	})
	request := credentialRecorder(handler, "/api/credentials/action", map[string]any{"targets": []CredentialTarget{credentialIdentity(item)}, "action": "quota"}, cookies)
	// Quota error bodies also must not contain identity-token material.
	if strings.Contains(request.Body.String(), jwt) || strings.Contains(request.Body.String(), "never_return_token") {
		t.Fatal("quota leaked token")
	}
	var list struct {
		Items []credentialItem `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/credentials", nil, cookies, &list)
	if len(list.Items) != 1 || list.Items[0].SubscriptionActiveUntil == nil || list.Items[0].Plan != "pro_20x" {
		t.Fatalf("safe inventory fields %+v", list.Items)
	}
	encoded, _ := json.Marshal(list)
	if strings.Contains(string(encoded), "never_return_token") || strings.Contains(string(encoded), jwt) {
		t.Fatal("list leaked token")
	}
}
