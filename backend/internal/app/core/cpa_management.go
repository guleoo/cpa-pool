package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cpa-pool/backend/internal/pool"
)

const (
	CPAManagementTimeout           = 15 * time.Second
	APIKeySyncMissingConfigMessage = "CPA 配置未完成：请先到「系统设置」填写 CLIProxyAPI 地址和管理密钥，再返回 API 密钥页操作。"
)

var APIKeySyncTimeout = 8 * time.Second

// These calls stay on the server: the browser authenticates with its session
// and never receives the CPA management key.
func (rt *Runtime) CPAManagementRequest(ctx context.Context, method, path string, query url.Values, body any) (*http.Response, []byte, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reader = bytes.NewReader(payload)
	}
	return rt.CPAManagementRawRequest(ctx, method, path, query, reader, "application/json")
}

func (rt *Runtime) CPAManagementRawRequest(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType string) (*http.Response, []byte, error) {
	cfg, err := rt.LoadConfig(ctx)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(cfg.Collector.CLIProxyURL) == "" || strings.TrimSpace(cfg.Collector.ManagementKey) == "" {
		return nil, nil, ValidationError(APIKeySyncMissingConfigMessage)
	}
	request, err := http.NewRequestWithContext(ctx, method, MakeURL(cfg.Collector.CLIProxyURL, path, query), body)
	if err != nil {
		return nil, nil, ValidationError("CPA 管理接口地址无效")
	}
	request.Header = ManagementHeaders(cfg.Collector.ManagementKey)
	if body != nil {
		request.Header.Set("Content-Type", contentType)
	}
	client := HTTPClient(CPAManagementTimeout)
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, NewAppError("cpa_unavailable", http.StatusBadGateway, "无法连接 CPA 管理接口")
	}
	defer response.Body.Close()
	rt.RecordCPAVersion(cfg.Collector.CLIProxyURL, response)
	const maxResponseBytes = 16 << 20
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(payload) > maxResponseBytes {
		return response, nil, NewAppError("cpa_invalid_response", http.StatusBadGateway, "读取 CPA 管理接口响应失败")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// Upstream error bodies can contain provider tokens and request headers.
		return response, nil, NewAppError("cpa_request_failed", http.StatusBadGateway, fmt.Sprintf("CPA 管理请求失败：HTTP %d", response.StatusCode))
	}
	return response, payload, nil
}

func ExtractCPAVersion(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	for _, header := range []string{"X-CPA-VERSION", "X-Server-Version"} {
		if v := strings.TrimSpace(resp.Header.Get(header)); v != "" {
			return v
		}
	}
	return ""
}

func (rt *Runtime) RecordCPAVersion(targetURL string, resp *http.Response) string {
	version := ExtractCPAVersion(resp)
	if version == "" {
		return ""
	}
	normalizedTarget := strings.TrimRight(strings.TrimSpace(targetURL), "/")
	rt.cpaVersionMu.Lock()
	rt.cpaVersion = version
	rt.cpaVersionTarget = normalizedTarget
	rt.cpaVersionAt = time.Now()
	rt.cpaVersionMu.Unlock()
	return version
}

func (rt *Runtime) ClearCPAVersionCache() {
	rt.cpaVersionMu.Lock()
	rt.cpaVersion = ""
	rt.cpaVersionTarget = ""
	rt.cpaVersionAt = time.Time{}
	rt.cpaVersionMu.Unlock()
}

func (rt *Runtime) ResolveCPAVersion(ctx context.Context, cfg AppConfig, forceRefresh bool) string {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.Collector.CLIProxyURL), "/")
	mgmtKey := strings.TrimSpace(cfg.Collector.ManagementKey)
	if baseURL == "" || mgmtKey == "" {
		return ""
	}
	rt.cpaVersionMu.RLock()
	cachedVer := rt.cpaVersion
	cachedTarget := rt.cpaVersionTarget
	cachedAt := rt.cpaVersionAt
	rt.cpaVersionMu.RUnlock()

	if !forceRefresh && cachedTarget == baseURL && cachedVer != "" && time.Since(cachedAt) < 2*time.Minute {
		return cachedVer
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, MakeURL(baseURL, "/v0/management/usage-statistics-enabled", nil), nil)
	if err != nil {
		if cachedTarget == baseURL {
			return cachedVer
		}
		return ""
	}
	req.Header = ManagementHeaders(mgmtKey)
	client := HTTPClient(3 * time.Second)
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		if cachedTarget == baseURL {
			return cachedVer
		}
		return ""
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if v := rt.RecordCPAVersion(baseURL, resp); v != "" {
		return v
	}
	if cachedTarget == baseURL {
		return cachedVer
	}
	return ""
}

func (rt *Runtime) APIKeySyncConfig(ctx context.Context) (AppConfig, error) {
	cfg, err := rt.LoadConfig(ctx)
	if err != nil {
		return AppConfig{}, err
	}
	if strings.TrimSpace(cfg.Collector.ManagementKey) == "" {
		return AppConfig{}, ValidationError(APIKeySyncMissingConfigMessage)
	}
	return cfg, nil
}

func (rt *Runtime) AddRemoteAPIKey(ctx context.Context, apiKey string) error {
	cfg, err := rt.APIKeySyncConfig(ctx)
	if err != nil {
		return err
	}
	return rt.AddRemoteAPIKeyWithConfig(ctx, cfg, apiKey)
}

func (rt *Runtime) AddRemoteAPIKeyWithConfig(ctx context.Context, cfg AppConfig, apiKey string) error {
	rt.RemoteKeysMu.Lock()
	defer rt.RemoteKeysMu.Unlock()
	syncCtx, cancel := context.WithTimeout(ctx, APIKeySyncTimeout)
	defer cancel()
	unsupported, err := rt.patchRemoteAPIKey(syncCtx, cfg, apiKey, apiKey)
	if err != nil {
		return err
	}
	if !unsupported {
		return nil
	}
	keys, err := rt.RemoteAPIKeys(syncCtx, cfg)
	if err != nil {
		return err
	}
	for _, existing := range keys {
		if existing == apiKey {
			return nil
		}
	}
	keys = append(keys, apiKey)
	return rt.PutRemoteAPIKeys(syncCtx, cfg, keys)
}

func (rt *Runtime) RemoveRemoteAPIKeyHash(ctx context.Context, apiKeyHash string) error {
	cfg, err := rt.APIKeySyncConfig(ctx)
	if err != nil {
		return err
	}
	return rt.RemoveRemoteAPIKeyHashWithConfig(ctx, cfg, apiKeyHash)
}

func (rt *Runtime) RemoveRemoteAPIKeyHashWithConfig(ctx context.Context, cfg AppConfig, apiKeyHash string) error {
	rt.RemoteKeysMu.Lock()
	defer rt.RemoteKeysMu.Unlock()
	syncCtx, cancel := context.WithTimeout(ctx, APIKeySyncTimeout)
	defer cancel()
	keys, err := rt.RemoteAPIKeys(syncCtx, cfg)
	if err != nil {
		return err
	}
	next := make([]string, 0, len(keys))
	changed := false
	for _, key := range keys {
		if HashAPIKey(key) == apiKeyHash {
			changed = true
			continue
		}
		next = append(next, key)
	}
	if !changed {
		return nil
	}
	return rt.PutRemoteAPIKeys(syncCtx, cfg, next)
}

func (rt *Runtime) ReplaceRemoteAPIKey(ctx context.Context, cfg AppConfig, oldHash, apiKey string) (func(context.Context) error, error) {
	rt.RemoteKeysMu.Lock()
	defer rt.RemoteKeysMu.Unlock()
	syncCtx, cancel := context.WithTimeout(ctx, APIKeySyncTimeout)
	defer cancel()
	keys, err := rt.RemoteAPIKeys(syncCtx, cfg)
	if err != nil {
		return nil, err
	}
	// CPA expects an array when restoring an originally empty key list.
	keys = append([]string{}, keys...)
	oldKey := apiKey
	next := make([]string, 0, len(keys)+1)
	replaced := false
	for _, key := range keys {
		if key == apiKey {
			return nil, ConflictError("API KEY 已存在，请使用其他值")
		}
		if HashAPIKey(key) == oldHash {
			oldKey = key
			if !replaced {
				next = append(next, apiKey)
			}
			replaced = true
		} else {
			next = append(next, key)
		}
	}
	if !replaced {
		next = append(next, apiKey)
	}
	undo := func(rollbackCtx context.Context) error {
		rt.RemoteKeysMu.Lock()
		defer rt.RemoteKeysMu.Unlock()
		return rt.PutRemoteAPIKeys(rollbackCtx, cfg, keys)
	}
	unsupported, err := rt.patchRemoteAPIKey(syncCtx, cfg, oldKey, apiKey)
	if err == nil && unsupported {
		err = rt.PutRemoteAPIKeys(syncCtx, cfg, next)
	}
	return undo, err
}

func (rt *Runtime) RemoteAPIKeys(ctx context.Context, cfg AppConfig) ([]string, error) {
	response, payload, err := DoJSON(ctx, HTTPClient(APIKeySyncTimeout), http.MethodGet, MakeURL(cfg.Collector.CLIProxyURL, "/v0/management/api-keys", nil), ManagementHeaders(cfg.Collector.ManagementKey), nil)
	if err != nil {
		return nil, RemoteAPIKeyError("读取 CPA API KEY", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, ValidationError(fmt.Sprintf("读取 CPA API KEY 失败：HTTP %d", response.StatusCode))
	}
	return ParseStringList(payload), nil
}

func (rt *Runtime) PutRemoteAPIKeys(ctx context.Context, cfg AppConfig, keys []string) error {
	response, _, err := DoJSON(ctx, HTTPClient(APIKeySyncTimeout), http.MethodPut, MakeURL(cfg.Collector.CLIProxyURL, "/v0/management/api-keys", nil), ManagementHeaders(cfg.Collector.ManagementKey), keys)
	if err != nil {
		return RemoteAPIKeyError("写入 CPA API KEY", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ValidationError(fmt.Sprintf("写入 CPA API KEY 失败：HTTP %d", response.StatusCode))
	}
	return nil
}

func (rt *Runtime) patchRemoteAPIKey(ctx context.Context, cfg AppConfig, oldKey, apiKey string) (bool, error) {
	payload := map[string]string{"old": oldKey, "new": apiKey}
	response, _, err := DoJSON(ctx, HTTPClient(APIKeySyncTimeout), http.MethodPatch, MakeURL(cfg.Collector.CLIProxyURL, "/v0/management/api-keys", nil), ManagementHeaders(cfg.Collector.ManagementKey), payload)
	if err != nil {
		return false, RemoteAPIKeyError("写入 CPA API KEY", err)
	}
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
		return true, nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false, ValidationError(fmt.Sprintf("写入 CPA API KEY 失败：HTTP %d", response.StatusCode))
	}
	return false, nil
}

func RemoteAPIKeyError(action string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return ValidationError(action + " 超时，请检查 CLIProxyAPI 地址和管理密钥")
	}
	return ValidationError(fmt.Sprintf("%s 失败：%s", action, err.Error()))
}

func ParseStringList(payload []byte) []string {
	var raw any
	if json.Unmarshal(payload, &raw) != nil {
		return nil
	}
	var result []string
	var walk func(any)
	walk = func(value any) {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
					result = append(result, strings.TrimSpace(text))
				}
			}
		case map[string]any:
			for _, key := range []string{"api-keys", "api_keys", "items", "value", "data"} {
				if child, ok := typed[key]; ok {
					walk(child)
					return
				}
			}
		}
	}
	walk(raw)
	return result
}

// cpaHTTPGateway implements pool.CPAGateway over Runtime's authenticated CPA Management API transport.
type cpaHTTPGateway struct {
	rt *Runtime
}

func (g *cpaHTTPGateway) ListAuthFiles(ctx context.Context) ([]pool.RawAuthFile, error) {
	_, body, err := g.rt.CPAManagementRequest(ctx, http.MethodGet, "/v0/management/auth-files", nil, nil)
	if err != nil {
		return nil, err
	}
	if g.rt.ParseAuthFiles != nil {
		return g.rt.ParseAuthFiles(body)
	}
	return nil, ValidationError("未配置凭证列表解析器")
}

func (g *cpaHTTPGateway) GetManagementConfig(ctx context.Context) (map[string]any, error) {
	_, body, err := g.rt.CPAManagementRequest(ctx, http.MethodGet, "/v0/management/config", nil, nil)
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if err = json.Unmarshal(body, &config); err != nil || config == nil {
		return nil, NewAppError("cpa_invalid_response", http.StatusBadGateway, "CPA 返回的配置无效")
	}
	return config, nil
}

func (g *cpaHTTPGateway) ImportAuthFile(ctx context.Context, name string, content []byte) error {
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		return err
	}
	if _, err = part.Write(content); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	_, _, err = g.rt.CPAManagementRawRequest(ctx, http.MethodPost, "/v0/management/auth-files", nil, &buffer, writer.FormDataContentType())
	return err
}

func (g *cpaHTTPGateway) DownloadAuthFile(ctx context.Context, name string) ([]byte, error) {
	_, response, err := g.rt.CPAManagementRequest(ctx, http.MethodGet, "/v0/management/auth-files/download", url.Values{"name": {name}}, nil)
	return response, err
}

func (g *cpaHTTPGateway) DeleteAuthFile(ctx context.Context, name string) error {
	_, _, err := g.rt.CPAManagementRequest(ctx, http.MethodDelete, "/v0/management/auth-files", url.Values{"name": {name}}, nil)
	return err
}

func (g *cpaHTTPGateway) SetAuthStatus(ctx context.Context, req pool.AuthStatusUpdate) error {
	body := map[string]any{
		"name":     req.Name,
		"disabled": req.Disabled,
	}
	if strings.TrimSpace(req.AuthIndex) != "" {
		body["auth_index"] = req.AuthIndex
	}
	_, _, err := g.rt.CPAManagementRequest(ctx, http.MethodPatch, "/v0/management/auth-files/status", nil, body)
	return err
}

func (g *cpaHTTPGateway) PatchAuthFields(ctx context.Context, req pool.AuthFieldsPatch) error {
	body := map[string]any{"name": req.Name}
	for k, v := range req.Fields {
		body[k] = v
	}
	_, _, err := g.rt.CPAManagementRequest(ctx, http.MethodPatch, "/v0/management/auth-files/fields", nil, body)
	return err
}

func (g *cpaHTTPGateway) RefreshAuthFile(ctx context.Context, name, authIndex string) error {
	reqBody := map[string]any{}
	if strings.TrimSpace(name) != "" {
		reqBody["name"] = strings.TrimSpace(name)
	}
	if strings.TrimSpace(authIndex) != "" {
		reqBody["auth_index"] = strings.TrimSpace(authIndex)
	}
	resp, _, err := g.rt.CPAManagementRequest(ctx, http.MethodPost, "/v0/management/auth-files/refresh", nil, reqBody)
	if err == nil {
		return nil
	}
	if resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) {
		return g.PatchAuthFields(ctx, pool.AuthFieldsPatch{
			Name:      name,
			AuthIndex: authIndex,
			Fields: map[string]any{
				"expired":      "2000-01-01T00:00:00Z",
				"last_refresh": "2000-01-01T00:00:00Z",
			},
		})
	}
	return err
}

func (g *cpaHTTPGateway) ClearRoutingCooldown(ctx context.Context, authIndex string) error {
	_, _, err := g.rt.CPAManagementRequest(ctx, http.MethodPost, "/v0/management/reset-quota", nil, map[string]string{
		"auth_index": strings.TrimSpace(authIndex),
	})
	return err
}

func (g *cpaHTTPGateway) PutProviderSection(ctx context.Context, section string, items []map[string]any) error {
	_, _, err := g.rt.CPAManagementRequest(ctx, http.MethodPut, "/v0/management/"+section, nil, items)
	return err
}

func (g *cpaHTTPGateway) FetchPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error) {
	reqBody := map[string]string{
		"auth_index": strings.TrimSpace(authIndex),
		"provider":   strings.TrimSpace(provider),
	}
	resp, body, err := g.rt.CPAManagementRequest(ctx, http.MethodPost, "/v0/management/quota/fetch", nil, reqBody)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented || resp.StatusCode == http.StatusMethodNotAllowed) {
			return nil, false, nil
		}
		var appErr *AppError
		if errors.As(err, &appErr) && resp == nil {
			return nil, false, nil
		}
		return nil, true, err
	}
	return body, true, nil
}

func (g *cpaHTTPGateway) ResetPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error) {
	reqBody := map[string]string{
		"auth_index": strings.TrimSpace(authIndex),
		"provider":   strings.TrimSpace(provider),
	}
	resp, body, err := g.rt.CPAManagementRequest(ctx, http.MethodPost, "/v0/management/quota/reset", nil, reqBody)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented || resp.StatusCode == http.StatusMethodNotAllowed) {
			return nil, false, nil
		}
		return nil, true, err
	}
	return body, true, nil
}

func (g *cpaHTTPGateway) ProxyAPICall(ctx context.Context, req pool.ProxyAPICallRequest) (pool.ProxyAPICallResponse, error) {
	body := map[string]any{
		"authIndex":  req.AuthIndex,
		"auth_index": req.AuthIndex,
		"method":     req.Method,
		"url":        req.URL,
		"header":     req.Headers,
	}
	if req.Data != "" {
		body["data"] = req.Data
	}
	_, raw, err := g.rt.CPAManagementRequest(ctx, http.MethodPost, "/v0/management/api-call", nil, body)
	if err != nil {
		return pool.ProxyAPICallResponse{}, err
	}
	var decoded struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return pool.ProxyAPICallResponse{}, ValidationError("代理调用返回无效数据")
	}
	inner := decoded.Body
	var str string
	if json.Unmarshal(inner, &str) == nil {
		inner = []byte(str)
	}
	return pool.ProxyAPICallResponse{
		StatusCode: decoded.StatusCode,
		Body:       inner,
	}, nil
}

func FormatProxyHTTPError(prefix string, statusCode int) error {
	return ValidationError(fmt.Sprintf("%s（HTTP %d）", prefix, statusCode))
}
