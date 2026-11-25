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
