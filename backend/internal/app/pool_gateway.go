package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"cpa-pool/backend/internal/pool"
)

// cpaHTTPGateway implements pool.CPAGateway over App's authenticated CPA Management API transport.
type cpaHTTPGateway struct {
	app *App
}

func (g *cpaHTTPGateway) ListAuthFiles(ctx context.Context) ([]pool.RawAuthFile, error) {
	_, body, err := g.app.cpaManagementRequest(ctx, http.MethodGet, "/v0/management/auth-files", nil, nil)
	if err != nil {
		return nil, err
	}
	var payload any
	if json.Unmarshal(body, &payload) != nil {
		return nil, validationError("凭证列表返回无效 JSON")
	}
	objects := extractObjectList(payload, []string{"files", "items", "data"})
	out := make([]pool.RawAuthFile, 0, len(objects))
	for _, m := range objects {
		target := credentialIdentity(m)
		if target.Name == "" {
			continue
		}
		prov := strings.ToLower(credentialFirst(m, "provider", "type"))
		priority, _ := strconv.Atoi(credentialText(m["priority"]))
		out = append(out, pool.RawAuthFile{
			ID:                      target.ID,
			Name:                    target.Name,
			AuthIndex:               target.AuthIndex,
			Provider:                prov,
			Account:                 credentialFirst(m, "email", "account", "account_id", "name"),
			Plan:                    credentialSubscriptionPlan(m, prov),
			SubscriptionActiveUntil: credentialTokenSubscriptionUntil(m, prov),
			Note:                    credentialFirst(m, "note"),
			Priority:                priority,
			Disabled:                credentialBool(m["disabled"]),
			RuntimeOnly:             credentialBool(m["runtime_only"]),
			Status:                  credentialFirst(m, "status"),
			StatusMessage:           credentialFirst(m, "status_message"),
			Raw:                     m,
		})
	}
	return out, nil
}

func (g *cpaHTTPGateway) GetManagementConfig(ctx context.Context) (map[string]any, error) {
	_, body, err := g.app.cpaManagementRequest(ctx, http.MethodGet, "/v0/management/config", nil, nil)
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if err = json.Unmarshal(body, &config); err != nil || config == nil {
		return nil, appError("cpa_invalid_response", http.StatusBadGateway, "CPA 返回的配置无效")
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
	_, _, err = g.app.cpaManagementRawRequest(ctx, http.MethodPost, "/v0/management/auth-files", nil, &buffer, writer.FormDataContentType())
	return err
}

func (g *cpaHTTPGateway) DownloadAuthFile(ctx context.Context, name string) ([]byte, error) {
	_, response, err := g.app.cpaManagementRequest(ctx, http.MethodGet, "/v0/management/auth-files/download", url.Values{"name": {name}}, nil)
	return response, err
}

func (g *cpaHTTPGateway) DeleteAuthFile(ctx context.Context, name string) error {
	_, _, err := g.app.cpaManagementRequest(ctx, http.MethodDelete, "/v0/management/auth-files", url.Values{"name": {name}}, nil)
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
	_, _, err := g.app.cpaManagementRequest(ctx, http.MethodPatch, "/v0/management/auth-files/status", nil, body)
	return err
}

func (g *cpaHTTPGateway) PatchAuthFields(ctx context.Context, req pool.AuthFieldsPatch) error {
	body := map[string]any{"name": req.Name}
	for k, v := range req.Fields {
		body[k] = v
	}
	_, _, err := g.app.cpaManagementRequest(ctx, http.MethodPatch, "/v0/management/auth-files/fields", nil, body)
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
	resp, _, err := g.app.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/auth-files/refresh", nil, reqBody)
	if err == nil {
		return nil
	}
	// Fallback for older CPA versions without native /auth-files/refresh endpoint.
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
	_, _, err := g.app.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/reset-quota", nil, map[string]string{
		"auth_index": strings.TrimSpace(authIndex),
	})
	return err
}

func (g *cpaHTTPGateway) PutProviderSection(ctx context.Context, section string, items []map[string]any) error {
	_, _, err := g.app.cpaManagementRequest(ctx, http.MethodPut, "/v0/management/"+section, nil, items)
	return err
}

func (g *cpaHTTPGateway) FetchPluginQuota(ctx context.Context, authIndex, provider string) ([]byte, bool, error) {
	reqBody := map[string]string{
		"auth_index": strings.TrimSpace(authIndex),
		"provider":   strings.TrimSpace(provider),
	}
	resp, body, err := g.app.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/quota/fetch", nil, reqBody)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented || resp.StatusCode == http.StatusMethodNotAllowed) {
			return nil, false, nil
		}
		var appErr *AppError
		if errors.As(err, &appErr) && resp == nil {
			// Transport unavailable: allow caller/adapter to report or fallback.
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
	resp, body, err := g.app.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/quota/reset", nil, reqBody)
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
	_, raw, err := g.app.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/api-call", nil, body)
	if err != nil {
		return pool.ProxyAPICallResponse{}, err
	}
	var decoded struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return pool.ProxyAPICallResponse{}, validationError("代理调用返回无效数据")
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

func (a *App) gateway() pool.CPAGateway {
	if a.poolGW != nil {
		return a.poolGW
	}
	return &cpaHTTPGateway{app: a}
}

func (a *App) adapters() *pool.AdapterRegistry {
	if a.poolReg != nil {
		return a.poolReg
	}
	return pool.NewDefaultRegistry()
}

// SetPoolGateway allows tests (or custom wiring) to inject a FakeCPAGateway without touching HTTP.
func (a *App) SetPoolGateway(gw pool.CPAGateway) {
	a.poolGW = gw
}

func (a *App) normalizeCredentialItemToPool(item credentialItem) pool.PoolResource {
	raw := pool.RawAuthFile{
		ID:                      item.ID,
		Name:                    item.Name,
		AuthIndex:               item.AuthIndex,
		Provider:                item.Provider,
		Account:                 item.Account,
		Plan:                    item.Plan,
		SubscriptionActiveUntil: item.SubscriptionActiveUntil,
		Note:                    item.Note,
		Priority:                item.Priority,
		Disabled:                item.Disabled,
		RuntimeOnly:             item.RuntimeOnly,
		Status:                  item.Status,
		StatusMessage:           item.StatusMessage,
		Raw:                     item.raw,
	}
	return a.adapters().NormalizeCredential(raw)
}

func rawAuthFileToCredentialItem(raw pool.RawAuthFile) credentialItem {
	return credentialItem{
		ID:                      raw.ID,
		Name:                    raw.Name,
		AuthIndex:               raw.AuthIndex,
		Provider:                raw.Provider,
		Account:                 raw.Account,
		Plan:                    raw.Plan,
		SubscriptionActiveUntil: raw.SubscriptionActiveUntil,
		Note:                    raw.Note,
		Priority:                raw.Priority,
		Disabled:                raw.Disabled,
		RuntimeOnly:             raw.RuntimeOnly,
		Status:                  raw.Status,
		StatusMessage:           raw.StatusMessage,
		Created:                 credentialFirst(raw.Raw, "created_at", "created"),
		Stats:                   credentialStats{Recent: []bool{}},
		raw:                     raw.Raw,
	}
}

func formatProxyHTTPError(prefix string, statusCode int) error {
	return validationError(fmt.Sprintf("%s（HTTP %d）", prefix, statusCode))
}
