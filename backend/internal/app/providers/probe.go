package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

type ProbePayload struct {
	Config   Record `json:"config"`
	KeyIndex int    `json:"key_index"`
	Model    string `json:"model"`
	Test     bool   `json:"test"`
}

func (s *Service) handleProviderProbe(w http.ResponseWriter, r *http.Request, kind string) error {
	var p ProbePayload
	if err := core.DecodeJSON(r, &p); err != nil {
		return err
	}
	if kind == "meta" {
		p.Test = false
	}
	if p.Config == nil {
		return core.ValidationError("请填写提供商配置")
	}
	request, err := ProbeRequest(kind, p)
	if err != nil {
		return err
	}
	started := time.Now()
	models := []string{}
	seen := map[string]bool{}
	lastStatus := 0
	for page := 0; page < 20; page++ {
		status, upstream, err := s.providerProbeResponse(r.Context(), request)
		// Vertex gateways expose either /v1/models or /models, as in the source UI.
		if !p.Test && kind == "vertex" && page == 0 && (err != nil || status < 200 || status >= 300 || len(ProbeModels(upstream)) == 0) {
			request["url"] = strings.TrimSuffix(request["url"].(string), "/v1/models") + "/models"
			status, upstream, err = s.providerProbeResponse(r.Context(), request)
		}
		if err != nil {
			return err
		}
		if status < 200 || status >= 300 {
			return core.NewAppError("provider_probe_failed", 502, fmt.Sprintf("Provider request failed (HTTP %d)", status))
		}
		lastStatus = status
		for _, id := range ProbeModels(upstream) {
			if !seen[id] {
				models = append(models, id)
				seen[id] = true
			}
		}
		if p.Test || (kind != "gemini" && kind != "interactions") {
			break
		}
		next, _ := upstream["nextPageToken"].(string)
		if next == "" {
			break
		}
		target, _ := url.Parse(request["url"].(string))
		query := target.Query()
		query.Set("pageToken", next)
		target.RawQuery = query.Encode()
		request["url"] = target.String()
	}
	if !p.Test && len(models) == 0 {
		return core.NewAppError("provider_models_empty", 502, "提供商未返回可发现的模型")
	}
	core.WriteJSON(w, 200, map[string]any{"ok": true, "models": models, "latency_ms": time.Since(started).Milliseconds(), "status_code": lastStatus})
	return nil
}

func (s *Service) providerProbeResponse(ctx context.Context, request map[string]any) (int, map[string]any, error) {
	_, body, err := s.rt.CPAManagementRequest(ctx, http.MethodPost, "/v0/management/api-call", nil, request)
	if err != nil {
		return 0, nil, err
	}
	var result map[string]any
	if json.Unmarshal(body, &result) != nil {
		return 0, nil, core.NewAppError("cpa_invalid_response", 502, "CPA 返回的测试响应无效")
	}
	status, _ := result["status_code"].(float64)
	if status == 0 {
		status, _ = result["statusCode"].(float64)
	}
	var upstream any = result["body"]
	if text, ok := upstream.(string); ok {
		if json.Unmarshal([]byte(text), &upstream) != nil {
			upstream = nil
		}
	}
	value, _ := upstream.(map[string]any)
	return int(status), value, nil
}

func ProbeModels(upstream map[string]any) []string {
	result := []string{}
	items, _ := upstream["data"].([]any)
	if items == nil {
		items, _ = upstream["models"].([]any)
	}
	for _, item := range items {
		if record, ok := item.(map[string]any); ok {
			id, _ := record["id"].(string)
			if id == "" {
				id, _ = record["name"].(string)
			}
			id = strings.TrimPrefix(id, "models/")
			if id != "" {
				result = append(result, id)
			}
		}
	}
	return result
}

func ProbeRequest(kind string, p ProbePayload) (map[string]any, error) {
	config := p.Config
	credential := config
	if kind == "openai" {
		credential = nil
		if items, ok := config["api-key-entries"].([]any); ok && len(items) > 0 {
			if p.KeyIndex < 0 || p.KeyIndex >= len(items) {
				return nil, core.ValidationError("密钥索引无效")
			}
			if entry, ok := items[p.KeyIndex].(map[string]any); ok {
				credential = entry
			}
		}
	}
	base := strings.TrimRight(String(config, "base-url"), "/")
	if base == "" {
		base = map[string]string{
			"gemini":       "https://generativelanguage.googleapis.com/v1beta",
			"interactions": "https://generativelanguage.googleapis.com/v1beta",
			"claude":       "https://api.anthropic.com/v1",
			"xai":          "https://api.x.ai/v1",
			"meta":         "https://api.meta.ai/v1",
		}[kind]
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, core.ValidationError("接口地址必须使用 HTTP 或 HTTPS")
	}
	headers := map[string]string{}
	for _, record := range []Record{config, credential} {
		if values, ok := record["headers"].(map[string]any); ok {
			for k, v := range values {
				if s, ok := v.(string); ok {
					headers[k] = s
				}
			}
		}
	}
	hasHeader := func(name string) bool {
		for k := range headers {
			if strings.EqualFold(k, name) {
				return true
			}
		}
		return false
	}
	key := String(credential, "api-key")
	if kind == "meta" {
		for name, value := range headers {
			if strings.EqualFold(name, "Authorization") {
				v := strings.TrimSpace(value)
				if strings.HasPrefix(strings.ToLower(v), "bearer ") {
					v = strings.TrimSpace(v[7:])
				}
				if strings.HasPrefix(strings.ToLower(v), "dca:") {
					return nil, core.ValidationError("DCA 凭证不能用于 Meta API 提供商认证")
				}
			}
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(key)), "dca:") {
			return nil, core.ValidationError("DCA 凭证不能用于 Meta API 提供商认证")
		}
	}

	auth := String(credential, "auth-index")
	if auth == "" && (kind != "openai" || credential != nil) {
		auth = String(config, "auth-index")
	}
	if auth != "" && (key != "" || kind != "openai") {
		key = "$TOKEN$"
	}
	switch kind {
	case "gemini", "interactions":
		if !hasHeader("x-goog-api-key") && key != "" {
			headers["x-goog-api-key"] = key
		}
	case "claude":
		firstParty := strings.EqualFold(parsed.Hostname(), "api.anthropic.com") && parsed.Scheme == "https" && (parsed.Port() == "" || parsed.Port() == "443")
		oauth := strings.Contains(String(credential, "api-key"), "sk-ant-oat")
		if !hasHeader("x-api-key") && !hasHeader("Authorization") && key != "" {
			if firstParty && !oauth {
				headers["x-api-key"] = key
			} else {
				headers["Authorization"] = "Bearer " + key
			}
		}
		if !hasHeader("anthropic-version") {
			headers["anthropic-version"] = "2023-06-01"
		}
		if oauth {
			headers["anthropic-beta"] = "oauth-2025-04-20"
		} else if firstParty {
			for name := range headers {
				if strings.EqualFold(name, "anthropic-beta") {
					delete(headers, name)
				}
			}
		}
	default:
		if !hasHeader("Authorization") && key != "" {
			headers["Authorization"] = "Bearer " + key
		}
	}
	if kind == "claude" {
		base = strings.Split(base, "/v1")[0] + "/v1"
	}
	if kind == "gemini" || kind == "interactions" {
		base = strings.Split(base, "/v1beta")[0] + "/v1beta"
	}
	if kind == "codex" || kind == "xai" || kind == "meta" || kind == "vertex" {
		if !strings.HasSuffix(base, "/v1") && !strings.HasSuffix(base, "/v1/models") {
			base += "/v1"
		}
	}
	endpoint := base
	if !strings.HasSuffix(endpoint, "/models") {
		endpoint += "/models"
	}
	method := "GET"
	var data any
	if kind == "meta" {
		p.Test = false
	}
	if p.Test {
		base = strings.TrimSuffix(base, "/models")
		if kind == "gemini" || kind == "interactions" || kind == "vertex" {
			return nil, core.ValidationError("请使用模型发现检查此提供商")
		}
		if strings.TrimSpace(p.Model) == "" {
			return nil, core.ValidationError("请选择测试模型")
		}
		method = "POST"
		headers["Content-Type"] = "application/json"
		switch kind {
		case "claude":
			endpoint = base + "/messages"
			data = map[string]any{"model": p.Model, "max_tokens": 1, "messages": []any{map[string]string{"role": "user", "content": "Hi"}}}
		case "codex", "xai":
			endpoint = base + "/responses"
			data = map[string]any{"model": p.Model, "input": "Hi", "max_output_tokens": 16}
		default:
			endpoint = base + "/chat/completions"
			data = map[string]any{"model": p.Model, "max_tokens": 1, "messages": []any{map[string]string{"role": "user", "content": "Hi"}}}
		}
	}
	request := map[string]any{"method": method, "url": endpoint, "header": headers}
	if auth != "" {
		request["authIndex"] = auth
	}
	proxy := String(credential, "proxy-url")
	if proxy == "" {
		proxy = String(config, "proxy-url")
	}
	if proxy != "" {
		request["proxy_url"] = proxy
	}
	if data != nil {
		encoded, _ := json.Marshal(data)
		request["data"] = string(encoded)
	}
	return request, nil
}
