package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const credentialResetCreditsURL = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"

type credentialResetCreditExpiry struct {
	ID        string `json:"id"`
	ExpiresAt string `json:"expires_at"`
}
type credentialResetCreditState struct {
	AvailableCount *int                          `json:"available_count"`
	Observed       bool                          `json:"observed"`
	Expiries       []credentialResetCreditExpiry `json:"expiries"`
	Error          *string                       `json:"error"`
	CanReset       bool                          `json:"can_reset"`
}

func credentialCodexAccountID(raw map[string]any) (string, error) {
	candidates := map[string]bool{}
	invalid := false
	var visit func(any, int)
	visit = func(value any, depth int) {
		if depth > 8 {
			return
		}
		object, ok := value.(map[string]any)
		if !ok {
			if token, ok := value.(string); ok {
				parts := strings.Split(token, ".")
				if len(parts) == 3 {
					if decoded, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
						var payload map[string]any
						if json.Unmarshal(decoded, &payload) == nil {
							visit(payload, depth+1)
						}
					}
				}
			}
			return
		}
		for _, key := range []string{"chatgpt_account_id", "chatgptAccountId", "account_id", "accountId"} {
			value, exists := object[key]
			if !exists || value == nil {
				continue
			}
			switch v := value.(type) {
			case string:
				if id := strings.Trim(v, " "); id != "" {
					candidates[id] = true
				}
			case float64:
				if !math.IsNaN(v) && !math.IsInf(v, 0) {
					candidates[strconv.FormatFloat(v, 'f', -1, 64)] = true
				} else {
					invalid = true
				}
			default:
				invalid = true
			}
		}
		for _, key := range []string{"id_token", "idToken", "metadata", "attributes", "https://api.openai.com/auth"} {
			if nested, ok := object[key]; ok {
				visit(nested, depth+1)
			}
		}
	}
	visit(raw, 0)
	if invalid || len(candidates) > 1 {
		return "", validationError("凭证工作区身份不明确，请刷新后重试")
	}
	for id := range candidates {
		return id, nil
	}
	return "", nil
}

func credentialCodexHeaders(item credentialItem, resetDetails bool) (map[string]string, error) {
	id, err := credentialCodexAccountID(item.raw)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json", "User-Agent": "codex-tui/0.149.1 (Mac OS 26.5.2; arm64) iTerm.app/3.6.11 (codex-tui; 0.149.1)"}
	if id != "" {
		headers["Chatgpt-Account-Id"] = id
	}
	if resetDetails {
		headers["Accept"] = "application/json"
		headers["OpenAI-Beta"] = "codex-1"
		headers["Originator"] = "Codex Desktop"
	}
	return headers, nil
}

func normalizeCredentialResetCredits(payload any) credentialResetCreditState {
	result := credentialResetCreditState{Expiries: []credentialResetCreditExpiry{}}
	object, ok := payload.(map[string]any)
	if !ok {
		return result
	}
	value, present := object["available_count"]
	if !present {
		value, present = object["availableCount"]
	}
	if present && value != nil {
		var count float64
		valid := false
		switch v := value.(type) {
		case float64:
			count = v
			valid = true
		case string:
			parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			count = parsed
			valid = err == nil
		}
		if valid && !math.IsNaN(count) && !math.IsInf(count, 0) && count >= 0 && count == math.Trunc(count) && count < float64(math.MaxInt) {
			n := int(count)
			result.AvailableCount = &n
			result.Observed = true
		}
	}
	if credits, ok := object["credits"].([]any); ok {
		result.Observed = true
		for _, v := range credits {
			credit, ok := v.(map[string]any)
			if !ok {
				continue
			}
			if credentialFirst(credit, "reset_type", "resetType") != "codex_rate_limits" || credentialFirst(credit, "status") != "available" {
				continue
			}
			expires := credentialFirst(credit, "expires_at", "expiresAt")
			if expires == "" {
				continue
			}
			result.Expiries = append(result.Expiries, credentialResetCreditExpiry{ID: credentialFirst(credit, "id"), ExpiresAt: expires})
		}
		if result.AvailableCount == nil {
			n := len(result.Expiries)
			result.AvailableCount = &n
		}
	}
	result.CanReset = result.Observed && result.AvailableCount != nil && *result.AvailableCount > 0
	return result
}

// Only this explicit transport reads provider bodies; no token or provider error
// body is sent back to the browser.
func (a *App) credentialCodexRequest(ctx context.Context, item credentialItem, method, target, data string, details bool) (any, error) {
	if item.AuthIndex == "" {
		return nil, validationError("此凭证缺少 auth_index，无法查询额度")
	}
	headers, err := credentialCodexHeaders(item, details)
	if err != nil {
		return nil, err
	}
	request := map[string]any{"authIndex": item.AuthIndex, "method": method, "url": target, "header": headers}
	if data != "" {
		request["data"] = data
	}
	_, raw, err := a.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/api-call", nil, request)
	if err != nil {
		return nil, err
	}
	var response struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return nil, validationError("额度查询返回无效数据")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, validationError(fmt.Sprintf("额度查询失败（HTTP %d）", response.StatusCode))
	}
	body := response.Body
	var text string
	if json.Unmarshal(body, &text) == nil {
		body = []byte(text)
	}
	var decoded any
	if json.Unmarshal(body, &decoded) != nil {
		return nil, validationError("额度响应不是 JSON")
	}
	return decoded, nil
}

func (a *App) credentialResetCredits(ctx context.Context, item credentialItem, summary any) credentialResetCreditState {
	empty := credentialResetCreditState{Expiries: []credentialResetCreditExpiry{}}
	if item.Provider != "codex" {
		return empty
	}
	if root, ok := summary.(map[string]any); ok {
		source := root["rate_limit_reset_credits"]
		if source == nil {
			source = root["rateLimitResetCredits"]
		}
		empty = normalizeCredentialResetCredits(source)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	decoded, err := a.credentialCodexRequest(lookupCtx, item, http.MethodGet, credentialResetCreditsURL, "", true)
	if err == nil {
		result := normalizeCredentialResetCredits(decoded)
		if result.Observed {
			return result
		}
		err = validationError("重置次数响应无有效数据")
	}
	// The summary may retain an observed count, but a failed dedicated verification
	// must never enable a consuming operation.
	empty.CanReset = false
	message := "重置次数详情暂不可用"
	empty.Error = &message
	return empty
}

func (a *App) resetCredentialQuota(ctx context.Context, item credentialItem, fields map[string]any) (any, error) {
	if confirmed, ok := fields["confirmed"].(bool); !ok || !confirmed {
		return nil, validationError("请先确认使用一次重置次数")
	}
	if item.Provider != "codex" {
		return nil, validationError("此平台不支持使用重置次数")
	}
	// Re-read immediately before spending; a cached card is not authorization to
	// spend a credit that has already expired or been consumed elsewhere.
	decoded, err := a.credentialCodexRequest(ctx, item, http.MethodGet, credentialResetCreditsURL, "", true)
	if err != nil {
		return nil, err
	}
	credits := normalizeCredentialResetCredits(decoded)
	if !credits.CanReset {
		return nil, validationError("暂无可用重置次数")
	}
	nonce := make([]byte, 16)
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	nonce[6] = (nonce[6] & 0x0f) | 0x40
	nonce[8] = (nonce[8] & 0x3f) | 0x80
	id := hex.EncodeToString(nonce)
	requestID := id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
	body, _ := json.Marshal(map[string]string{"redeem_request_id": requestID})
	result, err := a.credentialCodexRequest(ctx, item, http.MethodPost, credentialResetCreditsURL+"/consume", string(body), false)
	if err != nil {
		return nil, err
	}
	object, ok := result.(map[string]any)
	if !ok {
		return nil, validationError("额度重置返回无效状态，请刷新额度后确认")
	}
	outcome := strings.ToLower(credentialFirst(object, "code"))
	if outcome != "reset" && outcome != "already_redeemed" {
		switch outcome {
		case "no_credit":
			return nil, validationError("暂无可用重置次数")
		case "nothing_to_reset":
			return nil, validationError("当前额度无需重置")
		default:
			return nil, validationError("额度重置未成功，请刷新额度后确认状态")
		}
	}
	// The provider resets its rate limit first; clear CPA's local cooldown only
	// for the two explicit successful outcomes, as the reference project does.
	if _, _, err = a.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/reset-quota", nil, map[string]string{"auth_index": item.AuthIndex}); err != nil {
		return nil, validationError("额度已重置，CPA 冷却状态清除失败，请刷新确认")
	}
	return map[string]string{"status": "ok"}, nil
}
