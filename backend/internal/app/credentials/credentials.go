package credentials

import (
	"cpa-pool/backend/internal/app/core"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"cpa-pool/backend/internal/pool"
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
	Raw map[string]any `json:"-"`
	usageMatcher            *credentialUsageMatcher
}

func (item credentialItem) target() CredentialTarget {
	return CredentialTarget{ID: item.ID, Name: item.Name, AuthIndex: item.AuthIndex}
}
func extractObjectList(payload any, keys []string) []map[string]any {
	if items, ok := payload.([]any); ok {
		return mapItems(items)
	}
	object, ok := payload.(map[string]any)
	if !ok {
		return []map[string]any{}
	}
	for _, key := range keys {
		if items, ok := object[key].([]any); ok {
			return mapItems(items)
		}
	}
	return []map[string]any{}
}

func mapItems(items []any) []map[string]any {
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			result = append(result, object)
		}
	}
	return result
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
func (s *Service) credentialInventory(ctx context.Context) ([]credentialItem, error) {
	key, err := s.credentialAliasKey(ctx)
	if err != nil {
		return nil, err
	}
	generation := s.beginCredentialAliasObservation(key)
	items, err := s.fetchCredentialInventory(ctx)
	if err == nil {
		s.publishCredentialAliases(key, generation, items)
	}
	return items, err
}
func (s *Service) fetchCredentialInventory(ctx context.Context) ([]credentialItem, error) {
	rawFiles, err := s.rt.Gateway().ListAuthFiles(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]credentialItem, 0, len(rawFiles))
	counts := map[string]int{}
	for _, rf := range rawFiles {
		if rf.Name == "" {
			continue
		}
		counts[rf.Name]++
		items = append(items, RawAuthFileToItem(rf))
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
func (s *Service) credentialUsage(ctx context.Context, items []credentialItem) (string, error) {
	coverage, err := s.loadCredentialUsage(ctx, items)
	return coverage.First, err
}

func (s *Service) handleCredentials(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	suffix := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/credentials"), "/")
	if suffix == "" {
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		items, err := s.credentialInventory(r.Context())
		if err != nil {
			return err
		}
		coverage, err := s.loadCredentialUsage(r.Context(), items)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "usage_from": coverage.First, "usage_scope": "lifetime", "usage_incomplete": coverage.Incomplete})
		return nil
	}
	if err := core.RequireMethod(r, http.MethodPost); err != nil {
		return err
	}
	if suffix == "import" {
		return s.importCredential(w, r)
	}
	if suffix != "action" {
		return core.NotFoundError("Not Found")
	}
	var payload struct {
		Targets []CredentialTarget `json:"targets"`
		Action  string             `json:"action"`
		Fields  map[string]any     `json:"fields"`
	}
	if err := core.DecodeJSON(r, &payload); err != nil {
		return err
	}
	if len(payload.Targets) == 0 || len(payload.Targets) > 500 {
		return core.ValidationError("请选择 1–500 个凭证")
	}
	switch payload.Action {
	case "status", "priority", "note", "fields", "delete", "detail", "models", "quota", "refresh", "reset-quota":
	default:
		return core.ValidationError("未知凭证操作")
	}
	if payload.Action != "quota" && payload.Action != "detail" && payload.Action != "models" {
		s.rt.CredentialsMu.Lock()
		defer s.rt.CredentialsMu.Unlock()
	}
	inventory, err := s.credentialInventory(r.Context())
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
			return core.ValidationError("凭证身份已变化，请刷新后重试")
		}
	}
	// Deleting a physical file removes every runtime credential derived from it.
	if payload.Action == "delete" {
		for _, item := range inventory {
			for _, chosen := range selected {
				if item.Name == chosen.Name && !seen[item.ID] {
					return core.ValidationError("删除文件须选择其关联的全部凭证")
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
		value, err := s.credentialAction(r.Context(), item, payload.Action, payload.Fields)
		if err != nil {
			result["error"] = err.Error()
		} else {
			result["value"] = value
		}
		results = append(results, result)
		deleted[item.Name] = true
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"items": results})
	return nil
}
func (s *Service) credentialAction(ctx context.Context, item credentialItem, action string, fields map[string]any) (any, error) {
	targetName := item.Name
	if id := credentialFirst(item.Raw, "id", "runtime_id"); id != "" {
		targetName = id
	}
	var response []byte
	var err error
	switch action {
	case "detail":
		response, err = s.rt.Gateway().DownloadAuthFile(ctx, item.Name)
	case "models":
		return s.credentialModels(ctx, item)
	case "quota", "reset-quota":
		inventory, inventoryErr := s.credentialInventory(ctx)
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
			return nil, core.ValidationError("凭证索引对应多个身份，无法安全查询额度")
		}
		if action == "reset-quota" {
			return s.resetCredentialQuota(ctx, item, fields)
		}
		return s.credentialQuota(ctx, item)
	case "delete":
		if item.RuntimeOnly {
			return nil, core.ValidationError("运行时凭证不能删除")
		}
		err = s.rt.Gateway().DeleteAuthFile(ctx, item.Name)
	default:
		if item.RuntimeOnly {
			return nil, core.ValidationError("运行时凭证不能修改")
		}
		if action != "status" && item.FileCount > 1 && credentialFirst(item.Raw, "id", "runtime_id") == "" {
			return nil, core.ValidationError("共享认证文件缺少运行时凭证 ID，无法安全修改单个凭证字段")
		}
		if action == "refresh" {
			err = s.rt.Gateway().RefreshAuthFile(ctx, targetName, item.AuthIndex)
		} else if action == "status" {
			disabled, ok := fields["disabled"].(bool)
			if !ok {
				return nil, core.ValidationError("禁用状态必须是布尔值")
			}
			err = s.rt.Gateway().SetAuthStatus(ctx, pool.AuthStatusUpdate{
				Name:      targetName,
				AuthIndex: item.AuthIndex,
				Disabled:  disabled,
			})
		} else {
			allowed := map[string]bool{"priority": true, "note": true, "prefix": true, "proxy_url": true, "base_url": true, "websockets": true, "using_api": true, "headers": true, "weight": true, "excluded_models": true, "disable_cooling": true, "request_retry": true}
			patchFields := map[string]any{}
			for k, v := range fields {
				if !allowed[k] {
					return nil, core.ValidationError("不支持的凭证字段：" + k)
				}
				patchFields[k] = v
			}
			if len(fields) == 0 {
				return nil, core.ValidationError("没有需要保存的字段")
			}
			if v, ok := fields["priority"]; ok {
				n, ok := v.(float64)
				if !ok || n != float64(int(n)) {
					return nil, core.ValidationError("优先级必须为整数")
				}
			}
			err = s.rt.Gateway().PatchAuthFields(ctx, pool.AuthFieldsPatch{
				Name:      targetName,
				AuthIndex: item.AuthIndex,
				Fields:    patchFields,
			})
		}
	}
	if err != nil {
		return nil, err
	}
	s.credentialAliasChanged(item, action, fields)
	if action == "status" || action == "priority" || action == "note" || action == "fields" || action == "delete" || action == "refresh" {
		if action == "delete" {
			res := s.NormalizeItemToPool(item)
			if res.ResourceKey != "" {
				_, _ = s.rt.DB.ExecContext(ctx, `UPDATE pool_resources SET status = 'missing', updated_at = ? WHERE resource_key = ?`, core.DBTime(time.Now()), res.ResourceKey)
				s.rt.NotifyRouterInvalidate()
			}
		} else {
			updated := item
			if action == "status" {
				if d, ok := fields["disabled"].(bool); ok {
					updated.Disabled = d
				}
			}
			if action == "note" || action == "fields" {
				if n, ok := fields["note"].(string); ok {
					updated.Note = n
				}
			}
			if action == "priority" || action == "fields" {
				if p, ok := fields["priority"].(float64); ok {
					updated.Priority = int(p)
				}
			}
			_ = s.ensurePoolResourceExists(ctx, s.NormalizeItemToPool(updated))
			s.rt.NotifyRouterInvalidate()
		}
	}
	var value any
	if len(response) == 0 {
		return map[string]any{"status": "ok"}, nil
	}
	if json.Unmarshal(response, &value) != nil {
		return nil, core.ValidationError("CPA 返回无效 JSON")
	}
	return value, nil
}
func (s *Service) importCredential(w http.ResponseWriter, r *http.Request) error {
	var payload struct {
		Name    string          `json:"name"`
		Content json.RawMessage `json:"content"`
	}
	if err := core.DecodeJSON(r, &payload); err != nil {
		return err
	}
	if payload.Name == "" || filepath.Base(payload.Name) != payload.Name || strings.ContainsAny(payload.Name, "\\\r\n") || !strings.HasSuffix(strings.ToLower(payload.Name), ".json") {
		return core.ValidationError("请输入不含路径的 JSON 文件名")
	}
	var value any
	if json.Unmarshal(payload.Content, &value) != nil {
		return core.ValidationError("请输入有效凭证 JSON")
	}
	switch value.(type) {
	case map[string]any, []any:
	default:
		return core.ValidationError("凭证 JSON 须为对象或数组")
	}
	s.rt.CredentialsMu.Lock()
	defer s.rt.CredentialsMu.Unlock()
	items, err := s.credentialInventory(r.Context())
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Name == payload.Name {
			return core.ValidationError("已存在同名凭证文件，请使用配置编辑")
		}
	}
	if err := s.rt.Gateway().ImportAuthFile(r.Context(), payload.Name, payload.Content); err != nil {
		return err
	}
	s.credentialAliasChanged(credentialItem{}, "import", nil)
	core.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	return nil
}

// Provider quota observations are read-only and never trigger keeper automation.
func (s *Service) credentialQuota(ctx context.Context, item credentialItem) (any, error) {
	if item.AuthIndex == "" {
		return nil, core.ValidationError("此凭证缺少 auth_index，无法查询额度")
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
		raw, downloadErr := s.rt.Gateway().DownloadAuthFile(ctx, item.Name)
		if downloadErr != nil {
			return nil, downloadErr
		}
		var auth map[string]any
		if json.Unmarshal(raw, &auth) != nil {
			return nil, core.ValidationError("认证文件格式无效")
		}
		token := credentialFirst(auth, "dca_token")
		if token == "" {
			return nil, core.ValidationError("此凭证缺少 dca_token")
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
		project := credentialFirst(item.Raw, "project_id", "project")
		if project == "" {
			return nil, core.ValidationError("此凭证缺少 project_id，无法查询额度")
		}
		encoded, _ := json.Marshal(map[string]string{"project": project})
		data = string(encoded)
	default:
		return nil, core.ValidationError("此平台尚不提供额度查询")
	}
	proxyResp, err := s.rt.Gateway().ProxyAPICall(ctx, pool.ProxyAPICallRequest{
		AuthIndex: item.AuthIndex,
		Method:    method,
		URL:       target,
		Headers:   headers,
		Data:      data,
	})
	if err != nil {
		return nil, err
	}
	if proxyResp.StatusCode < 200 || proxyResp.StatusCode >= 300 {
		return nil, core.ValidationError(fmt.Sprintf("额度查询失败（HTTP %d）", proxyResp.StatusCode))
	}
	var decoded any
	if json.Unmarshal(proxyResp.Body, &decoded) != nil {
		return nil, core.ValidationError("额度响应不是 JSON")
	}
	windows := []map[string]any{}
	credentialQuotaWindows(decoded, "", &windows)
	observed := time.Now()
	if err := s.credentialWindowUsage(ctx, item, windows, observed); err != nil {
		return nil, err
	}
	s.observeCredentialWindowForecast(ctx, item, windows, observed)
	plan, subscriptionUntil := credentialLiveSubscription(decoded, item.Provider)
	return map[string]any{"plan_type": plan, "subscription_active_until": subscriptionUntil, "observed_at": core.APIDateTime(observed), "windows": windows, "available": len(windows) > 0, "credits_balance": credentialCreditsBalance(decoded, item.Provider), "reset_credits": s.credentialResetCredits(ctx, item, decoded)}, nil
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
