package credentials

// resolve subscription fields server-side, never return the identity token.
import (
	"cpa-pool/backend/internal/app/core"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

func credentialTokenPayload(value any) map[string]any {
	if object, ok := value.(map[string]any); ok {
		return object
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	text = strings.TrimSpace(text)
	var payload map[string]any
	if json.Unmarshal([]byte(text), &payload) == nil {
		return payload
	}
	parts := strings.Split(text, ".")
	if len(parts) < 2 {
		return nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	if json.Unmarshal(decoded, &payload) != nil {
		return nil
	}
	return payload
}
func credentialTokenCandidates(raw map[string]any) []map[string]any {
	result := []map[string]any{credentialTokenPayload(raw["id_token"])}
	for _, name := range []string{"metadata", "attributes"} {
		if nested, ok := raw[name].(map[string]any); ok {
			result = append(result, credentialTokenPayload(nested["id_token"]))
		}
	}
	return result
}
func credentialSubscriptionTime(value any) *string {
	millis := credentialQuotaTime(value)
	// A syntactically valid number can still lie outside the representable API
	// date range. Return unknown rather than a fabricated expiration.
	if millis <= 0 || millis > 253402300799999 {
		return nil
	}
	formatted := core.APIDateTime(time.UnixMilli(millis))
	return &formatted
}
func credentialTokenSubscriptionUntil(raw map[string]any, provider string) *string {
	if provider != "codex" {
		return nil
	}
	for _, payload := range credentialTokenCandidates(raw) {
		value := payload["chatgpt_subscription_active_until"]
		if value == nil {
			value = payload["chatgptSubscriptionActiveUntil"]
		}
		if parsed := credentialSubscriptionTime(value); parsed != nil {
			return parsed
		}
	}
	return nil
}
func credentialSubscriptionPlan(raw map[string]any, provider string) string {
	// Retain the Plus source precedence: current direct identity, token, nested
	// metadata/attributes, then the credential's existing generic plan labels.
	candidates := []string{credentialFirst(raw, "plan_type", "planType")}
	if provider == "codex" {
		for _, payload := range credentialTokenCandidates(raw) {
			candidates = append(candidates, credentialFirst(payload, "plan_type", "planType"))
		}
	}
	for _, name := range []string{"metadata", "attributes"} {
		if nested, ok := raw[name].(map[string]any); ok {
			candidates = append(candidates, credentialFirst(nested, "plan_type", "planType"))
		}
	}
	candidates = append(candidates, credentialFirst(raw, "plan", "account_type", "accountType"))
	fallback := ""
	for _, value := range candidates {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if fallback == "" {
			fallback = value
		}
		if !strings.EqualFold(value, "unknown") {
			return value
		}
	}
	return fallback
}
func credentialLiveSubscription(decoded any, provider string) (*string, *string) {
	root, ok := decoded.(map[string]any)
	if !ok {
		return nil, nil
	}
	var plan *string
	if value := strings.TrimSpace(credentialFirst(root, "plan_type", "planType")); value != "" {
		plan = &value
	}
	if provider != "codex" {
		return plan, nil
	}
	value := root["subscription_active_until"]
	if value == nil {
		value = root["subscriptionActiveUntil"]
	}
	return plan, credentialSubscriptionTime(value)
}
