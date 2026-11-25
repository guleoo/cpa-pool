package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type CredentialTarget struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	AuthIndex string `json:"auth_index"`
}
type credentialStats struct {
	First        *string `json:"first"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CachedTokens int     `json:"cached_tokens"`
	Requests     int     `json:"requests"`
	Failed       int     `json:"failed"`
	Tokens       int     `json:"tokens"`
	Cost         float64 `json:"cost"`
	Unpriced     int     `json:"unpriced"`
	Latest       string  `json:"latest"`
	Recent       []bool  `json:"recent"`
}
type credentialItem struct {
	ID                      string          `json:"id"`
	Name                    string          `json:"name"`
	AuthIndex               string          `json:"auth_index"`
	Provider                string          `json:"provider"`
	Account                 string          `json:"account"`
	Plan                    string          `json:"plan"`
	SubscriptionActiveUntil *string         `json:"subscription_active_until"`
	Note                    string          `json:"note"`
	Priority                int             `json:"priority"`
	Disabled                bool            `json:"disabled"`
	RuntimeOnly             bool            `json:"runtime_only"`
	Status                  string          `json:"status"`
	StatusMessage           string          `json:"status_message"`
	Created                 string          `json:"created"`
	FileCount               int             `json:"file_count"`
	Stats                   credentialStats `json:"stats"`
	raw                     map[string]any
	usageMatcher            *credentialUsageMatcher
}

func (item credentialItem) target() CredentialTarget {
	return CredentialTarget{ID: item.ID, Name: item.Name, AuthIndex: item.AuthIndex}
}
func credentialText(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func credentialFirst(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := credentialText(m[k]); s != "" {
			return s
		}
	}
	return ""
}
func credentialBool(v any) bool { b, _ := v.(bool); return b }
func credentialIdentity(m map[string]any) CredentialTarget {
	name := credentialFirst(m, "name", "file_name")
	idx := credentialFirst(m, "auth_index", "authIndex")
	identity := []string{name, idx, credentialFirst(m, "id", "runtime_id"), credentialFirst(m, "provider", "type"), credentialFirst(m, "account_id", "email"), credentialFirst(m, "account_snapshot")}
	sum := sha256.Sum256([]byte(strings.Join(identity, "\x00")))
	return CredentialTarget{ID: hex.EncodeToString(sum[:]), Name: name, AuthIndex: idx}
}
func (a *App) credentialInventory(ctx context.Context) ([]credentialItem, error) {
	key, err := a.credentialAliasKey(ctx)
	if err != nil {
		return nil, err
	}
	generation := a.beginCredentialAliasObservation(key)
	items, err := a.fetchCredentialInventory(ctx)
	if err == nil {
		a.publishCredentialAliases(key, generation, items)
	}
	return items, err
}
func (a *App) fetchCredentialInventory(ctx context.Context) ([]credentialItem, error) {
	_, body, err := a.cpaManagementRequest(ctx, http.MethodGet, "/v0/management/auth-files", nil, nil)
	if err != nil {
		return nil, err
	}
	var payload any
	if json.Unmarshal(body, &payload) != nil {
		return nil, validationError("凭证列表返回无效 JSON")
	}
	objects := extractKeeperObjects(payload, []string{"files", "items", "data"})
	items := make([]credentialItem, 0, len(objects))
	counts := map[string]int{}
	for _, m := range objects {
		target := credentialIdentity(m)
		if target.Name == "" {
			continue
		}
		counts[target.Name]++
		priority, _ := strconv.Atoi(credentialText(m["priority"]))
		items = append(items, credentialItem{ID: target.ID, Name: target.Name, AuthIndex: target.AuthIndex, Provider: strings.ToLower(credentialFirst(m, "provider", "type")), Account: credentialFirst(m, "email", "account", "account_id", "name"), Plan: credentialSubscriptionPlan(m, strings.ToLower(credentialFirst(m, "provider", "type"))), SubscriptionActiveUntil: credentialTokenSubscriptionUntil(m, strings.ToLower(credentialFirst(m, "provider", "type"))), Note: credentialFirst(m, "note"), Priority: priority, Disabled: credentialBool(m["disabled"]), RuntimeOnly: credentialBool(m["runtime_only"]), Status: credentialFirst(m, "status"), StatusMessage: credentialFirst(m, "status_message"), Created: credentialFirst(m, "created_at", "created"), Stats: credentialStats{Recent: []bool{}}, raw: m})
	}
	for i := range items {
		items[i].FileCount = counts[items[i].Name]
	}
	matcher := newCredentialUsageMatcher(items)
	for i := range items {
		items[i].usageMatcher = matcher
	}
	return items, nil
}
func (a *App) credentialUsage(ctx context.Context, items []credentialItem) (string, error) {
	coverage, err := a.loadCredentialUsage(ctx, items)
	return coverage.First, err
}

func (a *App) handleCredentials(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.adminUser(r.Context(), r); err != nil {
		return err
	}
	suffix := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/credentials"), "/")
	if suffix == "" {
		if err := requireMethod(r, http.MethodGet); err != nil {
			return err
		}
		items, err := a.credentialInventory(r.Context())
		if err != nil {
			return err
		}
		coverage, err := a.loadCredentialUsage(r.Context(), items)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "usage_from": coverage.First, "usage_scope": "lifetime", "usage_incomplete": coverage.Incomplete})
		return nil
	}
	if err := requireMethod(r, http.MethodPost); err != nil {
		return err
	}
	if suffix == "import" {
		return a.importCredential(w, r)
	}
	if suffix != "action" {
		return notFoundError("Not Found")
	}
	var payload struct {
		Targets []CredentialTarget `json:"targets"`
		Action  string             `json:"action"`
		Fields  map[string]any     `json:"fields"`
	}
	if err := decodeJSON(r, &payload); err != nil {
		return err
	}
	if len(payload.Targets) == 0 || len(payload.Targets) > 500 {
		return validationError("请选择 1–500 个凭证")
	}
	switch payload.Action {
	case "status", "priority", "note", "fields", "delete", "detail", "models", "quota", "refresh", "reset-quota":
	default:
		return validationError("未知凭证操作")
	}
	if payload.Action != "quota" && payload.Action != "detail" && payload.Action != "models" {
		a.credentialsMu.Lock()
		defer a.credentialsMu.Unlock()
	}
	inventory, err := a.credentialInventory(r.Context())
	if err != nil {
		return err
	}
	selected := make([]credentialItem, 0, len(payload.Targets))
	seen := map[string]bool{}
	for _, target := range payload.Targets {
		found := false
		for _, item := range inventory {
			if item.ID == target.ID && item.Name == target.Name && item.AuthIndex == target.AuthIndex {
				if !seen[item.ID] {
					selected = append(selected, item)
					seen[item.ID] = true
				}
				found = true
				break
			}
		}
		if !found {
			return validationError("凭证身份已变化，请刷新后重试")
		}
	}
	// Deleting a physical file removes every runtime credential derived from it.
	if payload.Action == "delete" {
		for _, item := range inventory {
			for _, chosen := range selected {
				if item.Name == chosen.Name && !seen[item.ID] {
					return validationError("删除文件须选择其关联的全部凭证")
				}
			}
		}
	}
	results := []map[string]any{}
	deleted := map[string]bool{}
	for _, item := range selected {
		if payload.Action == "delete" && deleted[item.Name] {
			continue
		}
		result := map[string]any{"id": item.ID, "name": item.Name}
		value, err := a.credentialAction(r.Context(), item, payload.Action, payload.Fields)
		if err != nil {
			result["error"] = err.Error()
		} else {
			result["value"] = value
		}
		results = append(results, result)
		deleted[item.Name] = true
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": results})
	return nil
}
func (a *App) credentialAction(ctx context.Context, item credentialItem, action string, fields map[string]any) (any, error) {
	query := url.Values{"name": {item.Name}}
	body := map[string]any{"name": item.Name}
	if item.AuthIndex != "" {
		body["auth_index"] = item.AuthIndex
	}
	if id := credentialFirst(item.raw, "id", "runtime_id"); id != "" {
		body["name"] = id
	}
	var response []byte
	var err error
	switch action {
	case "detail":
		_, response, err = a.cpaManagementRequest(ctx, http.MethodGet, "/v0/management/auth-files/download", query, nil)
	case "models":
		return a.credentialModels(ctx, item)
	case "quota", "reset-quota":
		inventory, inventoryErr := a.credentialInventory(ctx)
		if inventoryErr != nil {
			return nil, inventoryErr
		}
		matches := 0
		for _, candidate := range inventory {
			if candidate.AuthIndex == item.AuthIndex && candidate.Provider == item.Provider {
				matches++
			}
		}
		if matches > 1 {
			return nil, validationError("凭证索引对应多个身份，无法安全查询额度")
		}
		if action == "reset-quota" {
			return a.resetCredentialQuota(ctx, item, fields)
		}
		return a.credentialQuota(ctx, item)
	case "delete":
		if item.RuntimeOnly {
			return nil, validationError("运行时凭证不能删除")
		}
		_, response, err = a.cpaManagementRequest(ctx, http.MethodDelete, "/v0/management/auth-files", query, nil)
	default:
		if item.RuntimeOnly {
			return nil, validationError("运行时凭证不能修改")
		}
		path := "/v0/management/auth-files/fields"
		if action != "status" && item.FileCount > 1 && credentialFirst(item.raw, "id", "runtime_id") == "" {
			return nil, validationError("共享认证文件缺少运行时凭证 ID，无法安全修改单个凭证字段")
		}
		if action == "refresh" {
			body["expired"] = "2000-01-01T00:00:00Z"
			body["last_refresh"] = "2000-01-01T00:00:00Z"
		} else if action == "status" {
			disabled, ok := fields["disabled"].(bool)
			if !ok {
				return nil, validationError("禁用状态必须是布尔值")
			}
			body["disabled"] = disabled
			path = "/v0/management/auth-files/status"
		} else {
			allowed := map[string]bool{"priority": true, "note": true, "prefix": true, "proxy_url": true, "base_url": true, "websockets": true, "using_api": true, "headers": true, "weight": true, "excluded-models": true, "disable_cooling": true, "request_retry": true, "baseUrl": true, "base-url": true, "proxyUrl": true, "proxy-url": true, "usingApi": true, "using-api": true, "disableCooling": true, "disable-cooling": true, "requestRetry": true, "request-retry": true, "excluded_models": true, "excludedModels": true}
			for k, v := range fields {
				if !allowed[k] {
					return nil, validationError("不支持的凭证字段：" + k)
				}
				if strings.Contains(k, "-") && k != "excluded-models" || k == "baseUrl" || k == "proxyUrl" || k == "usingApi" || k == "disableCooling" || k == "requestRetry" || k == "excludedModels" || k == "excluded_models" {
					if v != nil {
						return nil, validationError("别名字段仅用于清除旧值")
					}
				}
				body[k] = v
			}
			if len(fields) == 0 {
				return nil, validationError("没有需要保存的字段")
			}
			if v, ok := fields["priority"]; ok {
				n, ok := v.(float64)
				if !ok || n != float64(int(n)) {
					return nil, validationError("优先级必须为整数")
				}
			}
		}
		_, response, err = a.cpaManagementRequest(ctx, http.MethodPatch, path, nil, body)
	}
	if err != nil {
		return nil, err
	}
	a.credentialAliasChanged(item, action, fields)
	var value any
	if len(response) == 0 {
		return map[string]any{"status": "ok"}, nil
	}
	if json.Unmarshal(response, &value) != nil {
		return nil, validationError("CPA 返回无效 JSON")
	}
	return value, nil
}
func (a *App) importCredential(w http.ResponseWriter, r *http.Request) error {
	var payload struct {
		Name    string          `json:"name"`
		Content json.RawMessage `json:"content"`
	}
	if err := decodeJSON(r, &payload); err != nil {
		return err
	}
	if payload.Name == "" || filepath.Base(payload.Name) != payload.Name || strings.ContainsAny(payload.Name, "\\\r\n") || !strings.HasSuffix(strings.ToLower(payload.Name), ".json") {
		return validationError("请输入不含路径的 JSON 文件名")
	}
	var value any
	if json.Unmarshal(payload.Content, &value) != nil {
		return validationError("请输入有效凭证 JSON")
	}
	switch value.(type) {
	case map[string]any, []any:
	default:
		return validationError("凭证 JSON 须为对象或数组")
	}
	a.credentialsMu.Lock()
	defer a.credentialsMu.Unlock()
	items, err := a.credentialInventory(r.Context())
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Name == payload.Name {
			return validationError("已存在同名凭证文件，请使用配置编辑")
		}
	}
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	part, err := writer.CreateFormFile("file", payload.Name)
	if err != nil {
		return err
	}
	if _, err = part.Write(payload.Content); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	_, _, err = a.cpaManagementRawRequest(r.Context(), http.MethodPost, "/v0/management/auth-files", nil, &buffer, writer.FormDataContentType())
	if err != nil {
		return err
	}
	a.credentialAliasChanged(credentialItem{}, "import", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	return nil
}

// Provider quota observations are read-only and never trigger keeper automation.
func (a *App) credentialQuota(ctx context.Context, item credentialItem) (any, error) {
	if item.AuthIndex == "" {
		return nil, validationError("此凭证缺少 auth_index，无法查询额度")
	}
	method := http.MethodGet
	headers := map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json"}
	target := ""
	data := ""
	switch item.Provider {
	case "codex", "openai":
		target = "https://chatgpt.com/backend-api/wham/usage"
		var headerErr error
		headers, headerErr = credentialCodexHeaders(item, false)
		if headerErr != nil {
			return nil, headerErr
		}
	case "claude":
		target = "https://api.anthropic.com/api/oauth/usage"
		headers["anthropic-beta"] = "oauth-2025-04-20"
	case "devin":
		target = "https://server.codeium.com/exa.seat_management_pb.SeatManagementService/GetUserStatus"
		method = http.MethodPost
		headers = map[string]string{"Content-Type": "application/json", "Connect-Protocol-Version": "1"}
		data = `{"metadata":{"ideName":"chisel","ideVersion":"3000.10.21","apiKey":"$TOKEN$","locale":"en","os":"darwin","extensionVersion":"3000.10.21","clientName":"chisel"}}`
	case "meta":
		_, raw, downloadErr := a.cpaManagementRequest(ctx, http.MethodGet, "/v0/management/auth-files/download", url.Values{"name": {item.Name}}, nil)
		if downloadErr != nil {
			return nil, downloadErr
		}
		var auth map[string]any
		if json.Unmarshal(raw, &auth) != nil {
			return nil, validationError("认证文件格式无效")
		}
		token := credentialFirst(auth, "dca_token")
		if token == "" {
			return nil, validationError("此凭证缺少 dca_token")
		}
		target = "https://api.meta.ai/muse-code/key"
		method = http.MethodPost
		headers["Authorization"] = "Bearer " + token
		headers["x-api-version"] = "1.0.0"
		data = "{}"
	case "kimi":
		target = "https://api.kimi.com/coding/v1/usages"
	case "xai", "grok":
		target = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	case "antigravity":
		target = "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary"
		method = http.MethodPost
		project := credentialFirst(item.raw, "project_id", "project")
		if project == "" {
			return nil, validationError("此凭证缺少 project_id，无法查询额度")
		}
		encoded, _ := json.Marshal(map[string]string{"project": project})
		data = string(encoded)
	default:
		return nil, validationError("此平台尚不提供额度查询")
	}
	request := map[string]any{"authIndex": item.AuthIndex, "method": method, "url": target, "header": headers}
	if data != "" {
		request["data"] = data
	}
	_, raw, err := a.cpaManagementRequest(ctx, http.MethodPost, "/v0/management/api-call", nil, request)
	if err != nil {
		return nil, err
	}
	var result struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil, validationError("额度查询返回无效数据")
	}
	if result.StatusCode < 200 || result.StatusCode >= 300 {
		return nil, validationError(fmt.Sprintf("额度查询失败（HTTP %d）", result.StatusCode))
	}
	body := result.Body
	var text string
	if json.Unmarshal(body, &text) == nil {
		body = []byte(text)
	}
	var decoded any
	if json.Unmarshal(body, &decoded) != nil {
		return nil, validationError("额度响应不是 JSON")
	}
	windows := []map[string]any{}
	credentialQuotaWindows(decoded, "", &windows)
	observed := time.Now()
	if err := a.credentialWindowUsage(ctx, item, windows, observed); err != nil {
		return nil, err
	}
	plan, subscriptionUntil := credentialLiveSubscription(decoded, item.Provider)
	return map[string]any{"plan_type": plan, "subscription_active_until": subscriptionUntil, "observed_at": apiDateTime(observed), "windows": windows, "available": len(windows) > 0, "credits_balance": credentialCreditsBalance(decoded, item.Provider), "reset_credits": a.credentialResetCredits(ctx, item, decoded)}, nil
}

// independent rate_limit_reset_credits.available_count reset allowance.
func credentialCreditsBalance(payload any, provider string) *float64 {
	if provider != "codex" {
		return nil
	}
	root, ok := payload.(map[string]any)
	if !ok {
		return nil
	}
	credits, ok := root["credits"].(map[string]any)
	if !ok {
		return nil
	}
	truth := func(value any) (bool, bool) {
		switch v := value.(type) {
		case bool:
			return v, true
		case float64:
			if v == 1 {
				return true, true
			}
			if v == 0 {
				return false, true
			}
		case string:
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "true", "1", "yes", "y", "on":
				return true, true
			case "false", "0", "no", "n", "off":
				return false, true
			}
		}
		return false, false
	}
	if unlimited, known := truth(credits["unlimited"]); known && unlimited {
		return nil
	}
	has := credits["has_credits"]
	if has == nil {
		has = credits["hasCredits"]
	}
	if hasCredits, known := truth(has); known && !hasCredits {
		return nil
	}
	var balance float64
	switch value := credits["balance"].(type) {
	case float64:
		balance = value
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return nil
		}
		balance = n
	default:
		return nil
	}
	if balance <= 0 || math.IsNaN(balance) || math.IsInf(balance, 0) {
		return nil
	}
	return &balance
}
func credentialQuotaWindows(value any, path string, windows *[]map[string]any) {
	credentialQuotaWindowsWithScope(value, path, windows, nil)
}
func credentialQuotaWindowsWithScope(value any, path string, windows *[]map[string]any, inheritedScope map[string]any) {
	switch v := value.(type) {
	case map[string]any:
		scope := inheritedScope
		if feature := credentialFirst(v, "metered_feature", "meteredFeature", "limit_name", "limitName"); feature != "" {
			normalized := strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(strings.ToLower(feature))
			if normalized == "spark" || normalized == "codex_spark" || normalized == "gpt_5_3_codex_spark" {
				scope = map[string]any{"kind": "codex_spark", "complete": true}
			} else {
				scope = map[string]any{"kind": "feature", "key": feature, "complete": false}
			}
		}
		remaining, hasRemaining := v["remaining_fraction"].(float64)
		if !hasRemaining {
			remaining, hasRemaining = v["remainingFraction"].(float64)
		}
		if limit, ok := v["limit"].(float64); ok && limit > 0 {
			if rem, ok := v["remaining"].(float64); ok {
				remaining = rem / limit
				hasRemaining = true
			} else if used, ok := v["used"].(float64); ok {
				remaining = 1 - used/limit
				hasRemaining = true
			}
		}
		for _, period := range []string{"daily", "weekly"} {
			if percent, ok := v[period+"QuotaRemainingPercent"].(float64); ok {
				window := map[string]any{"name": period, "provider_window_id": path + " / " + period, "remaining_percent": percent, "reset_at": credentialText(v[period+"QuotaResetAtUnix"]), "period_seconds": int64(86400)}
				if period == "weekly" {
					window["period_seconds"] = int64(604800)
				}
				*windows = append(*windows, window)
			}
		}
		used, hasUsed := v["used_percent"].(float64)
		if !hasUsed {
			used, hasUsed = v["creditUsagePercent"].(float64)
		}
		if !hasUsed {
			used, hasUsed = v["credit_usage_percent"].(float64)
		}
		if !hasUsed {
			if _, isLimit := v["kind"]; isLimit {
				used, hasUsed = v["percent"].(float64)
			}
		}
		if direct, ok := v["remaining_percent"].(float64); ok {
			remaining = direct / 100
			hasRemaining = true
		}
		util, hasUtil := v["utilization"].(float64)
		if hasRemaining || hasUsed || hasUtil {
			label := path
			if seconds, ok := v["limit_window_seconds"].(float64); ok {
				switch seconds {
				case 18000:
					label = "five_hour"
				case 86400:
					label = "daily"
				case 604800:
					label = "weekly"
				}
			}
			percent := remaining * 100
			if hasUsed {
				percent = 100 - used
			}
			if hasUtil {
				percent = 100 - util
			}
			if percent < 0 {
				percent = 0
			}
			if percent > 100 {
				percent = 100
			}
			window := map[string]any{"name": label, "remaining_percent": percent}
			credentialQuotaMetadata(v, path, window)
			if scope != nil {
				window["model_scope"] = scope
			}
			*windows = append(*windows, window)
		}
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, k := range keys {
			x := v[k]
			// Kimi keeps duration in window while usage counters live in detail.
			if child, ok := x.(map[string]any); ok && (k == "detail" || k == "usage") {
				if definition, ok := v["window"].(map[string]any); ok {
					copy := map[string]any{}
					for name, value := range child {
						copy[name] = value
					}
					for _, name := range []string{"duration", "timeUnit", "resetTime", "reset_at", "resets_at"} {
						if _, exists := copy[name]; !exists {
							copy[name] = definition[name]
						}
					}
					x = copy
				}
			}
			next := k
			if path != "" {
				next = path + " / " + k
			}
			credentialQuotaWindowsWithScope(x, next, windows, scope)
		}
	case []any:
		for i, x := range v {
			credentialQuotaWindowsWithScope(x, fmt.Sprintf("%s %d", path, i+1), windows, inheritedScope)
		}
	}
}
