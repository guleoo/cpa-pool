package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const cpaManagementTimeout = 15 * time.Second

// These calls stay on the server: the browser authenticates with its Helper
// session and never receives the CPA management key.
func (a *App) cpaManagementRequest(ctx context.Context, method, path string, query url.Values, body any) (*http.Response, []byte, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reader = bytes.NewReader(payload)
	}
	return a.cpaManagementRawRequest(ctx, method, path, query, reader, "application/json")
}

func (a *App) cpaManagementRawRequest(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType string) (*http.Response, []byte, error) {
	cfg, err := a.loadConfig(ctx)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(cfg.Collector.CLIProxyURL) == "" || strings.TrimSpace(cfg.Collector.ManagementKey) == "" {
		return nil, nil, validationError(apiKeySyncMissingConfigMessage)
	}
	request, err := http.NewRequestWithContext(ctx, method, makeURL(cfg.Collector.CLIProxyURL, path, query), body)
	if err != nil {
		return nil, nil, validationError("CPA 管理接口地址无效")
	}
	request.Header = managementHeaders(cfg.Collector.ManagementKey)
	if body != nil {
		request.Header.Set("Content-Type", contentType)
	}
	client := httpClient(cpaManagementTimeout)
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, appError("cpa_unavailable", http.StatusBadGateway, "无法连接 CPA 管理接口")
	}
	defer response.Body.Close()
	a.recordCPAVersion(cfg.Collector.CLIProxyURL, response)
	const maxResponseBytes = 16 << 20
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(payload) > maxResponseBytes {
		return response, nil, appError("cpa_invalid_response", http.StatusBadGateway, "读取 CPA 管理接口响应失败")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// Upstream error bodies can contain provider tokens and request headers.
		return response, nil, appError("cpa_request_failed", http.StatusBadGateway, fmt.Sprintf("CPA 管理请求失败：HTTP %d", response.StatusCode))
	}
	return response, payload, nil
}

func extractCPAVersion(resp *http.Response) string {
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

func (a *App) recordCPAVersion(targetURL string, resp *http.Response) string {
	version := extractCPAVersion(resp)
	if version == "" {
		return ""
	}
	normalizedTarget := strings.TrimRight(strings.TrimSpace(targetURL), "/")
	a.cpaVersionMu.Lock()
	a.cpaVersion = version
	a.cpaVersionTarget = normalizedTarget
	a.cpaVersionAt = time.Now()
	a.cpaVersionMu.Unlock()
	return version
}

func (a *App) clearCPAVersionCache() {
	a.cpaVersionMu.Lock()
	a.cpaVersion = ""
	a.cpaVersionTarget = ""
	a.cpaVersionAt = time.Time{}
	a.cpaVersionMu.Unlock()
}

func (a *App) resolveCPAVersion(ctx context.Context, cfg AppConfig, forceRefresh bool) string {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.Collector.CLIProxyURL), "/")
	mgmtKey := strings.TrimSpace(cfg.Collector.ManagementKey)
	if baseURL == "" || mgmtKey == "" {
		return ""
	}
	a.cpaVersionMu.RLock()
	cachedVer := a.cpaVersion
	cachedTarget := a.cpaVersionTarget
	cachedAt := a.cpaVersionAt
	a.cpaVersionMu.RUnlock()

	if !forceRefresh && cachedTarget == baseURL && cachedVer != "" && time.Since(cachedAt) < 2*time.Minute {
		return cachedVer
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, makeURL(baseURL, "/v0/management/usage-statistics-enabled", nil), nil)
	if err != nil {
		if cachedTarget == baseURL {
			return cachedVer
		}
		return ""
	}
	req.Header = managementHeaders(mgmtKey)
	client := httpClient(3 * time.Second)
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
	if v := a.recordCPAVersion(baseURL, resp); v != "" {
		return v
	}
	if cachedTarget == baseURL {
		return cachedVer
	}
	return ""
}
