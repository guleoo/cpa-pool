package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

var ModelRequestTestTimeout = 45 * time.Second

const (
	ModelRequestEndpointChatCompletions = "chat_completions"
	ModelRequestEndpointResponses       = "responses"
	ModelRequestEndpointClaudeMessages  = "claude_messages"
)

type ModelRequestTestPayload struct {
	APIKeyHash string `json:"api_key_hash"`
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	Message    string `json:"message"`
}

type ModelRequestTestResponse struct {
	Endpoint   string         `json:"endpoint"`
	Model      string         `json:"model"`
	Reply      string         `json:"reply"`
	StatusCode int            `json:"status_code"`
	DurationMS int64          `json:"duration_ms"`
	Usage      map[string]any `json:"usage,omitempty"`
}

func (s *Service) HandleCurrentModelRequestGuide(w http.ResponseWriter, r *http.Request) error {
	if err := core.RequireMethod(r, http.MethodGet); err != nil {
		return err
	}
	if _, err := s.rt.CurrentUser(r.Context(), r); err != nil {
		return err
	}
	cfg, err := s.rt.LoadConfig(r.Context())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, ModelRequestGuideResponse(cfg.ModelRequestURL))
	return nil
}

func (s *Service) HandleCurrentModelRequestTest(w http.ResponseWriter, r *http.Request) error {
	if err := core.RequireMethod(r, http.MethodPost); err != nil {
		return err
	}
	user, err := s.rt.ReadyUser(r.Context(), r)
	if err != nil {
		return err
	}
	var payload ModelRequestTestPayload
	if err := core.DecodeJSON(r, &payload); err != nil {
		return err
	}
	response, err := s.TestCurrentUserModelRequest(r.Context(), user, payload)
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, response)
	return nil
}

func (s *Service) TestCurrentUserModelRequest(ctx context.Context, user *core.AuthUser, payload ModelRequestTestPayload) (ModelRequestTestResponse, error) {
	apiKeyHash := strings.TrimSpace(payload.APIKeyHash)
	model := strings.TrimSpace(payload.Model)
	message := strings.TrimSpace(payload.Message)
	if apiKeyHash == "" {
		return ModelRequestTestResponse{}, core.ValidationError("API KEY 不能为空")
	}
	if model == "" {
		return ModelRequestTestResponse{}, core.ValidationError("测试模型不能为空")
	}
	if len(model) > 256 {
		return ModelRequestTestResponse{}, core.ValidationError("测试模型名称过长")
	}
	if message == "" {
		message = "请用一句中文回复：连接测试成功。"
	}
	if len(message) > 4000 {
		return ModelRequestTestResponse{}, core.ValidationError("测试消息不能超过 4000 个字符")
	}
	endpoint, err := normalizeModelRequestEndpoint(payload.Endpoint)
	if err != nil {
		return ModelRequestTestResponse{}, err
	}

	apiKey, err := s.deps.GetAPIKey(ctx, apiKeyHash)
	if err != nil {
		return ModelRequestTestResponse{}, err
	}
	if apiKey.UserID != user.ID {
		return ModelRequestTestResponse{}, core.NotFoundError("API KEY 不存在")
	}
	if apiKey.QuotaExhausted {
		return ModelRequestTestResponse{}, core.ConflictError("API KEY 额度已用尽")
	}
	if apiKey.APIKey == nil || strings.TrimSpace(*apiKey.APIKey) == "" {
		return ModelRequestTestResponse{}, core.ConflictError("当前 API KEY 缺少完整密钥，无法发起测试")
	}
	cfg, err := s.rt.LoadConfig(ctx)
	if err != nil {
		return ModelRequestTestResponse{}, err
	}
	target := strings.TrimRight(ModelRequestOpenAIBaseURL(cfg.ModelRequestURL), "/") + ModelRequestEndpointPath(endpoint)
	headers := modelRequestEndpointHeaders(endpoint, strings.TrimSpace(*apiKey.APIKey))
	requestBody := modelRequestEndpointBody(endpoint, model, message)

	start := time.Now()
	client := core.HTTPClient(ModelRequestTestTimeout)
	// Model generation must never silently become GET after a redirect.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, responseBody, err := core.DoJSON(ctx, client, http.MethodPost, target, headers, requestBody)
	durationMS := time.Since(start).Milliseconds()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return ModelRequestTestResponse{}, core.ValidationError("模型请求超时，请检查模型请求地址或稍后重试")
		}
		return ModelRequestTestResponse{}, core.ValidationError("模型请求失败：" + err.Error())
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		return ModelRequestTestResponse{}, core.ValidationError(fmt.Sprintf("模型请求地址发生重定向（HTTP %d），请在系统设置中填写最终模型请求地址后重试", response.StatusCode))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail := compactRemoteResponse(responseBody)
		if detail != "" {
			return ModelRequestTestResponse{}, core.ValidationError(fmt.Sprintf("模型请求失败：HTTP %d：%s", response.StatusCode, detail))
		}
		return ModelRequestTestResponse{}, core.ValidationError(fmt.Sprintf("模型请求失败：HTTP %d", response.StatusCode))
	}
	reply, usage, err := ParseModelRequestTestResponse(endpoint, responseBody)
	if err != nil {
		return ModelRequestTestResponse{}, err
	}
	return ModelRequestTestResponse{
		Endpoint:   endpoint,
		Model:      model,
		Reply:      reply,
		StatusCode: response.StatusCode,
		DurationMS: durationMS,
		Usage:      usage,
	}, nil
}

func ParseModelRequestTestResponse(endpoint string, payload []byte) (string, map[string]any, error) {
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil {
		return "", nil, core.ValidationError("模型响应不是有效 JSON")
	}
	if raw == nil {
		return "", nil, core.ValidationError("模型响应格式不符合所选请求格式")
	}
	if remoteError, exists := raw["error"]; exists && remoteError != nil {
		detail, _ := json.Marshal(remoteError)
		return "", nil, core.ValidationError("模型返回错误：" + compactRemoteResponse(detail))
	}
	if status, _ := raw["status"].(string); status != "" && status != "completed" {
		switch status {
		case "failed", "cancelled", "incomplete", "queued", "in_progress":
			detail := ""
			if value, ok := raw["incomplete_details"]; ok && value != nil {
				encoded, _ := json.Marshal(value)
				detail = "：" + compactRemoteResponse(encoded)
			}
			return "", nil, core.ValidationError("模型响应未完成（" + status + "）" + detail)
		}
	}
	if !validModelRequestResponse(endpoint, raw) {
		return "", nil, core.ValidationError("模型响应格式不符合所选请求格式")
	}
	var usage map[string]any
	if value, ok := raw["usage"].(map[string]any); ok {
		usage = value
	}
	var reply string
	switch endpoint {
	case ModelRequestEndpointResponses:
		reply = extractResponsesReply(raw)
	case ModelRequestEndpointClaudeMessages:
		reply = extractClaudeMessagesReply(raw)
	default:
		reply = extractChatCompletionReply(raw)
	}
	return reply, usage, nil
}

func validModelRequestResponse(endpoint string, raw map[string]any) bool {
	switch endpoint {
	case ModelRequestEndpointResponses:
		if blocks, ok := raw["output"].([]any); ok {
			return validModelResponseBlocks(blocks)
		}
		_, ok := raw["output_text"].(string)
		return ok
	case ModelRequestEndpointClaudeMessages:
		blocks, ok := raw["content"].([]any)
		return ok && validModelResponseBlocks(blocks)
	default:
		choices, ok := raw["choices"].([]any)
		if !ok || len(choices) == 0 {
			return false
		}
		for _, value := range choices {
			choice, ok := value.(map[string]any)
			if !ok {
				continue
			}
			if _, ok := choice["text"].(string); ok {
				return true
			}
			message, ok := choice["message"].(map[string]any)
			if !ok {
				continue
			}
			if content, exists := message["content"]; exists {
				switch content.(type) {
				case nil, string, []any:
					return true
				}
			}
			if calls, ok := message["tool_calls"].([]any); ok && len(calls) > 0 {
				return true
			}
			if _, ok := message["function_call"].(map[string]any); ok {
				return true
			}
			if _, ok := message["refusal"].(string); ok {
				return true
			}
		}
		return false
	}
}

func validModelResponseBlocks(blocks []any) bool {
	for _, value := range blocks {
		block, ok := value.(map[string]any)
		if !ok {
			return false
		}
		kind, ok := block["type"].(string)
		if !ok || strings.TrimSpace(kind) == "" {
			return false
		}
	}
	return true
}

func normalizeModelRequestEndpoint(value string) (string, error) {
	switch strings.TrimSpace(value) {
	case "", ModelRequestEndpointChatCompletions:
		return ModelRequestEndpointChatCompletions, nil
	case ModelRequestEndpointResponses:
		return ModelRequestEndpointResponses, nil
	case ModelRequestEndpointClaudeMessages:
		return ModelRequestEndpointClaudeMessages, nil
	default:
		return "", core.ValidationError("请求格式不支持")
	}
}

func ModelRequestEndpointPath(endpoint string) string {
	switch endpoint {
	case ModelRequestEndpointResponses:
		return "/responses"
	case ModelRequestEndpointClaudeMessages:
		return "/messages"
	default:
		return "/chat/completions"
	}
}

func modelRequestEndpointHeaders(endpoint string, apiKey string) http.Header {
	headers := http.Header{}
	if endpoint == ModelRequestEndpointClaudeMessages {
		headers.Set("x-api-key", apiKey)
		headers.Set("anthropic-version", "2023-06-01")
		return headers
	}
	headers.Set("Authorization", "Bearer "+apiKey)
	return headers
}

func modelRequestEndpointBody(endpoint string, model string, message string) map[string]any {
	switch endpoint {
	case ModelRequestEndpointResponses:
		return map[string]any{
			"model":  model,
			"input":  message,
			"stream": false,
		}
	case ModelRequestEndpointClaudeMessages:
		return map[string]any{
			"model":      model,
			"max_tokens": 1024,
			"messages": []map[string]string{
				{"role": "user", "content": message},
			},
		}
	default:
		return map[string]any{
			"model": model,
			"messages": []map[string]string{
				{"role": "user", "content": message},
			},
			"stream": false,
		}
	}
}

func trimNonEmptyString(value any) *string {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func extractChatCompletionReply(raw map[string]any) string {
	choices, ok := raw["choices"].([]any)
	if !ok || len(choices) == 0 {
		return ""
	}
	for _, item := range choices {
		choice, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if message, ok := choice["message"].(map[string]any); ok {
			if content := chatContentText(message["content"]); content != "" {
				return content
			}
		}
		if text := trimNonEmptyString(choice["text"]); text != nil {
			return *text
		}
	}
	return ""
}

func extractResponsesReply(raw map[string]any) string {
	if text := trimNonEmptyString(raw["output_text"]); text != nil {
		return *text
	}
	output, ok := raw["output"].([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, item := range output {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if content := chatContentText(object["content"]); content != "" {
			parts = append(parts, content)
		}
		if text := trimNonEmptyString(object["text"]); text != nil {
			parts = append(parts, *text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func extractClaudeMessagesReply(raw map[string]any) string {
	if content := chatContentText(raw["content"]); content != "" {
		return content
	}
	if text := trimNonEmptyString(raw["completion"]); text != nil {
		return *text
	}
	return ""
}

func chatContentText(value any) string {
	if text := trimNonEmptyString(value); text != nil {
		return *text
	}
	items, ok := value.([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if text := trimNonEmptyString(object["text"]); text != nil {
			parts = append(parts, *text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func compactRemoteResponse(payload []byte) string {
	text := strings.TrimSpace(string(payload))
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > 800 {
		text = string(runes[:800]) + "..."
	}
	return text
}

func NormalizeModelRequestURL(value string) (string, error) {
	normalized := strings.TrimRight(strings.TrimSpace(value), "/")
	if normalized == "" {
		return "", core.ValidationError("模型请求地址不能为空")
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", core.ValidationError("模型请求地址必须是有效的 http:// 或 https:// 地址")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", core.ValidationError("模型请求地址必须使用 http:// 或 https://")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", core.ValidationError("模型请求地址不能包含查询参数或锚点")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func ModelRequestGuideResponse(modelRequestURL string) map[string]any {
	requestURL := strings.TrimRight(strings.TrimSpace(modelRequestURL), "/")
	if requestURL == "" {
		requestURL = core.DefaultCPAURL
	}
	openAIBaseURL := ModelRequestOpenAIBaseURL(requestURL)
	return map[string]any{
		"model_request_url":    requestURL,
		"openai_base_url":      openAIBaseURL,
		"chat_completions_url": strings.TrimRight(openAIBaseURL, "/") + "/chat/completions",
	}
}

func ModelRequestOpenAIBaseURL(requestURL string) string {
	normalized := strings.TrimRight(strings.TrimSpace(requestURL), "/")
	if normalized == "" {
		normalized = core.DefaultCPAURL
	}
	if strings.HasSuffix(strings.ToLower(normalized), "/v1") {
		return normalized
	}
	return normalized + "/v1"
}
