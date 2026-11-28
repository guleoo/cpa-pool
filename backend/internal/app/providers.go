package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"cpa-pool/backend/internal/pool"
)

var providerSections = map[string]string{"gemini": "gemini-api-key", "interactions": "interactions-api-key", "codex": "codex-api-key", "xai": "xai-api-key", "meta": "meta-api-key", "claude": "claude-api-key", "vertex": "vertex-api-key", "openai": "openai-compatibility"}
var providerKinds = []string{"gemini", "interactions", "codex", "xai", "meta", "claude", "vertex", "openai"}

type providerRecord map[string]any
type providerRow struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	Config providerRecord `json:"config"`
}
type providerMutation struct {
	Config   providerRecord `json:"config"`
	Original providerRecord `json:"original"`
}

func providerString(m providerRecord, key string) string {
	if value, ok := m[key].(string); ok {
		return value
	}
	if key == "auth-index" {
		if value, ok := m[key].(float64); ok {
			return strconv.FormatFloat(value, 'f', -1, 64)
		}
	}
	return ""
}
func providerIdentity(kind string, record providerRecord) string {
	identity := providerString(record, "auth-index")
	if kind == "openai" {
		identity = providerString(record, "name")
	} else if identity == "" {
		identity = providerString(record, "api-key") + "\x00" + providerString(record, "base-url")
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + identity))
	return hex.EncodeToString(sum[:])
}
func (a *App) providerConfig(ctx context.Context) (map[string]any, error) {
	config, err := a.gateway().GetManagementConfig(ctx)
	if err != nil {
		return nil, err
	}
	if config == nil {
		return nil, appError("cpa_invalid_response", 502, "CPA 返回的配置无效")
	}
	for _, section := range providerSections {
		value, exists := config[section]
		if !exists || value == nil {
			continue
		}
		items, ok := value.([]any)
		if !ok {
			return nil, appError("cpa_invalid_response", 502, "CPA 返回的提供商配置无效")
		}
		for _, item := range items {
			if _, ok := item.(map[string]any); !ok {
				return nil, appError("cpa_invalid_response", 502, "CPA 返回的提供商条目无效")
			}
		}
	}
	return config, nil
}
func providerList(config map[string]any, section string) []providerRecord {
	result := []providerRecord{}
	if items, ok := config[section].([]any); ok {
		for _, item := range items {
			if record, ok := item.(map[string]any); ok {
				result = append(result, record)
			}
		}
	}
	return result
}

// handleProviders exposes only the specific management capabilities used by this page.
func (a *App) handleProviders(w http.ResponseWriter, r *http.Request) error {
	if _, err := a.adminUser(r.Context(), r); err != nil {
		return err
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/providers"), "/")
	if path == "" {
		if r.Method != http.MethodGet {
			return methodNotAllowed()
		}
		config, err := a.providerConfig(r.Context())
		if err != nil {
			return err
		}
		rows := []providerRow{}
		for _, kind := range providerKinds {
			for _, record := range providerList(config, providerSections[kind]) {
				rows = append(rows, providerRow{providerIdentity(kind, record), kind, record})
			}
		}
		writeJSON(w, 200, rows)
		return nil
	}
	if path == "recent" {
		if r.Method != http.MethodGet {
			return methodNotAllowed()
		}
		_, body, err := a.cpaManagementRequest(r.Context(), http.MethodGet, "/v0/management/api-key-usage", nil, nil)
		if err != nil {
			return err
		}
		var value any
		if json.Unmarshal(body, &value) != nil {
			return appError("cpa_invalid_response", 502, "CPA 返回的请求统计无效")
		}
		writeJSON(w, 200, value)
		return nil
	}
	parts := strings.Split(path, "/")
	kind := parts[0]
	section, ok := providerSections[kind]
	if !ok {
		return notFoundError("Provider type not found")
	}
	if len(parts) == 2 && parts[1] == "probe" {
		if r.Method != http.MethodPost {
			return methodNotAllowed()
		}
		return a.handleProviderProbe(w, r, kind)
	}
	if (len(parts) == 1 && r.Method != http.MethodPost) || (len(parts) == 2 && r.Method != http.MethodPut && r.Method != http.MethodDelete) || len(parts) > 2 {
		return methodNotAllowed()
	}
	var payload providerMutation
	if r.Method != http.MethodDelete {
		if err := decodeJSON(r, &payload); err != nil {
			return err
		}
		if payload.Config == nil {
			return validationError("请填写提供商配置")
		}
	}
	a.providerMu.Lock()
	defer a.providerMu.Unlock()
	config, err := a.providerConfig(r.Context())
	if err != nil {
		return err
	}
	list := providerList(config, section)
	if len(parts) == 1 {
		if err := validateProvider(kind, payload.Config); err != nil {
			return err
		}
		id := providerIdentity(kind, payload.Config)
		for _, record := range list {
			if providerIdentity(kind, record) == id {
				return conflictError("提供商已存在")
			}
		}
		list = append(list, payload.Config)
	} else {
		index := -1
		for i, record := range list {
			if providerIdentity(kind, record) == parts[1] {
				if index >= 0 {
					return conflictError("提供商身份不唯一")
				}
				index = i
			}
		}
		if index < 0 {
			return conflictError("提供商配置已变化，请刷新后重试")
		}
		if r.Method == http.MethodDelete {
			list = append(list[:index], list[index+1:]...)
		} else {
			// The browser sends only changed top-level fields; merge onto the latest CPA record.
			merged := providerRecord{}
			for k, v := range list[index] {
				merged[k] = v
			}
			for k, v := range payload.Config {
				if v == nil {
					delete(merged, k)
				} else {
					merged[k] = mergeProviderValue(merged[k], v, payload.Original[k])
				}
			}
			if err := validateProvider(kind, merged); err != nil {
				return err
			}
			for i, record := range list {
				if i != index && providerIdentity(kind, record) == providerIdentity(kind, merged) {
					return conflictError("提供商已存在")
				}
			}
			list[index] = merged
		}
	}
	rawItems := make([]map[string]any, len(list))
	for i, rec := range list {
		rawItems[i] = map[string]any(rec)
	}
	if err = a.gateway().PutProviderSection(r.Context(), section, rawItems); err != nil {
		return err
	}
	// Mirror updated providers into pool_resources best-effort so Plan Mode sees changes immediately.
	if updatedCfg, cfgErr := a.gateway().GetManagementConfig(r.Context()); cfgErr == nil {
		var synced []pool.PoolResource
		for _, pk := range providerKinds {
			sec := providerSections[pk]
			for _, rec := range providerList(updatedCfg, sec) {
				res := a.adapters().NormalizeProvider(sec, rec)
				if res.ResourceKey != "" {
					synced = append(synced, res)
				}
			}
		}
		_ = a.upsertPoolResources(r.Context(), synced, map[string]bool{pool.KindProvider: true})
		a.invalidateRouterSnapshotCache()
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}
func validateProvider(kind string, config providerRecord) error {
	if kind == "openai" {
		if strings.TrimSpace(providerString(config, "name")) == "" {
			return validationError("请填写提供商名称")
		}
		if strings.TrimSpace(providerString(config, "base-url")) == "" {
			return validationError("请填写接口地址")
		}
	} else if strings.TrimSpace(providerString(config, "api-key")) == "" && strings.TrimSpace(providerString(config, "auth-index")) == "" {
		return validationError("请填写 API 密钥或凭证索引")
	}
	for _, field := range []string{"priority", "weight"} {
		if v, ok := config[field]; ok {
			n, valid := v.(float64)
			if !valid || n != float64(int(n)) || (field == "weight" && n < 0) {
				return validationError(fmt.Sprintf("Invalid %s", field))
			}
		}
	}
	return nil
}

// Merge only the fields edited relative to the opened form. Nested unknown CPA
// fields and edits to unrelated fields made by another administrator survive.
func mergeProviderValue(latest, next, original any) any {
	if nextMap, ok := next.(map[string]any); ok {
		current, _ := latest.(map[string]any)
		before, _ := original.(map[string]any)
		result := map[string]any{}
		for k, v := range current {
			result[k] = v
		}
		for k, v := range nextMap {
			old, exists := before[k]
			if exists && providerValuesEqual(old, v) {
				continue
			}
			result[k] = mergeProviderValue(current[k], v, old)
		}
		for k := range before {
			if _, exists := nextMap[k]; !exists {
				delete(result, k)
			}
		}
		return result
	}
	if nextList, ok := next.([]any); ok {
		current, _ := latest.([]any)
		before, _ := original.([]any)
		result := make([]any, 0, len(nextList))
		for index, item := range nextList {
			var old, now any
			// Lists consist of model aliases or key entries; use the original identity
			// before falling back to the unchanged positional entry for identity edits.
			itemMap, isMap := item.(map[string]any)
			if isMap {
				for _, candidate := range before {
					if m, ok := candidate.(map[string]any); ok && providerNestedIdentity(m) == providerNestedIdentity(itemMap) {
						old = candidate
						break
					}
				}
			}
			if old == nil && index < len(before) {
				old = before[index]
			}
			if oldMap, ok := old.(map[string]any); ok {
				for _, candidate := range current {
					if m, ok := candidate.(map[string]any); ok && providerNestedIdentity(m) == providerNestedIdentity(oldMap) {
						now = candidate
						break
					}
				}
			}
			result = append(result, mergeProviderValue(now, item, old))
		}
		return result
	}
	return next
}
func providerNestedIdentity(value map[string]any) string {
	for _, key := range []string{"name", "auth-index", "api-key"} {
		if s, ok := value[key].(string); ok && s != "" {
			return key + ":" + s
		}
	}
	return ""
}
func providerValuesEqual(a, b any) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return string(left) == string(right)
}
