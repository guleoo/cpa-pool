package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/pool"
)

var Sections = map[string]string{
	"gemini":       "gemini-api-key",
	"interactions": "interactions-api-key",
	"codex":        "codex-api-key",
	"xai":          "xai-api-key",
	"meta":         "meta-api-key",
	"claude":       "claude-api-key",
	"vertex":       "vertex-api-key",
	"openai":       "openai-compatibility",
}

var Kinds = []string{"gemini", "interactions", "codex", "xai", "meta", "claude", "vertex", "openai"}

type Record map[string]any

type Row struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Config Record `json:"config"`
}

type Mutation struct {
	Config   Record `json:"config"`
	Original Record `json:"original"`
}

type Deps struct {
	UpsertPoolResources func(ctx context.Context, resources []pool.PoolResource, purgeKinds map[string]bool) error
}

type Service struct {
	rt   *core.Runtime
	deps Deps
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

func String(m Record, key string) string {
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

func Identity(kind string, record Record) string {
	identity := String(record, "auth-index")
	if kind == "openai" {
		identity = String(record, "name")
	} else if identity == "" {
		identity = String(record, "api-key") + "\x00" + String(record, "base-url")
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + identity))
	return hex.EncodeToString(sum[:])
}

func List(config map[string]any, section string) []Record {
	result := []Record{}
	if items, ok := config[section].([]any); ok {
		for _, item := range items {
			if record, ok := item.(map[string]any); ok {
				result = append(result, record)
			}
		}
	}
	return result
}

func (s *Service) Config(ctx context.Context) (map[string]any, error) {
	config, err := s.rt.Gateway().GetManagementConfig(ctx)
	if err != nil {
		return nil, err
	}
	if config == nil {
		return nil, core.NewAppError("cpa_invalid_response", 502, "CPA 返回的配置无效")
	}
	for _, section := range Sections {
		value, exists := config[section]
		if !exists || value == nil {
			continue
		}
		items, ok := value.([]any)
		if !ok {
			return nil, core.NewAppError("cpa_invalid_response", 502, "CPA 返回的提供商配置无效")
		}
		for _, item := range items {
			if _, ok := item.(map[string]any); !ok {
				return nil, core.NewAppError("cpa_invalid_response", 502, "CPA 返回的提供商条目无效")
			}
		}
	}
	return config, nil
}

// HandleProviders exposes only the specific management capabilities used by the providers page.
func (s *Service) HandleProviders(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/providers"), "/")
	if path == "" {
		if r.Method != http.MethodGet {
			return core.MethodNotAllowed()
		}
		config, err := s.Config(r.Context())
		if err != nil {
			return err
		}
		rows := []Row{}
		for _, kind := range Kinds {
			for _, record := range List(config, Sections[kind]) {
				rows = append(rows, Row{Identity(kind, record), kind, record})
			}
		}
		core.WriteJSON(w, 200, rows)
		return nil
	}
	if path == "recent" {
		if r.Method != http.MethodGet {
			return core.MethodNotAllowed()
		}
		_, body, err := s.rt.CPAManagementRequest(r.Context(), http.MethodGet, "/v0/management/api-key-usage", nil, nil)
		if err != nil {
			return err
		}
		var value any
		if json.Unmarshal(body, &value) != nil {
			return core.NewAppError("cpa_invalid_response", 502, "CPA 返回的请求统计无效")
		}
		core.WriteJSON(w, 200, value)
		return nil
	}
	parts := strings.Split(path, "/")
	kind := parts[0]
	section, ok := Sections[kind]
	if !ok {
		return core.NotFoundError("Provider type not found")
	}
	if len(parts) == 2 && parts[1] == "probe" {
		if r.Method != http.MethodPost {
			return core.MethodNotAllowed()
		}
		return s.handleProviderProbe(w, r, kind)
	}
	if (len(parts) == 1 && r.Method != http.MethodPost) || (len(parts) == 2 && r.Method != http.MethodPut && r.Method != http.MethodDelete) || len(parts) > 2 {
		return core.MethodNotAllowed()
	}
	var payload Mutation
	if r.Method != http.MethodDelete {
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		if payload.Config == nil {
			return core.ValidationError("请填写提供商配置")
		}
	}
	s.rt.ProviderMu.Lock()
	defer s.rt.ProviderMu.Unlock()
	config, err := s.Config(r.Context())
	if err != nil {
		return err
	}
	list := List(config, section)
	if len(parts) == 1 {
		if err := Validate(kind, payload.Config); err != nil {
			return err
		}
		id := Identity(kind, payload.Config)
		for _, record := range list {
			if Identity(kind, record) == id {
				return core.ConflictError("提供商已存在")
			}
		}
		list = append(list, payload.Config)
	} else {
		index := -1
		for i, record := range list {
			if Identity(kind, record) == parts[1] {
				if index >= 0 {
					return core.ConflictError("提供商身份不唯一")
				}
				index = i
			}
		}
		if index < 0 {
			return core.ConflictError("提供商配置已变化，请刷新后重试")
		}
		if r.Method == http.MethodDelete {
			list = append(list[:index], list[index+1:]...)
		} else {
			// The browser sends only changed top-level fields; merge onto the latest CPA record.
			merged := Record{}
			for k, v := range list[index] {
				merged[k] = v
			}
			for k, v := range payload.Config {
				if v == nil {
					delete(merged, k)
				} else {
					merged[k] = MergeValue(merged[k], v, payload.Original[k])
				}
			}
			if err := Validate(kind, merged); err != nil {
				return err
			}
			for i, record := range list {
				if i != index && Identity(kind, record) == Identity(kind, merged) {
					return core.ConflictError("提供商已存在")
				}
			}
			list[index] = merged
		}
	}
	rawItems := make([]map[string]any, len(list))
	for i, rec := range list {
		rawItems[i] = map[string]any(rec)
	}
	if err = s.rt.Gateway().PutProviderSection(r.Context(), section, rawItems); err != nil {
		return err
	}
	// Mirror updated providers into pool_resources best-effort so Plan Mode sees changes immediately.
	if updatedCfg, cfgErr := s.rt.Gateway().GetManagementConfig(r.Context()); cfgErr == nil {
		var synced []pool.PoolResource
		for _, pk := range Kinds {
			sec := Sections[pk]
			for _, rec := range List(updatedCfg, sec) {
				res := s.rt.Adapters().NormalizeProvider(sec, rec)
				if res.ResourceKey != "" {
					synced = append(synced, res)
				}
			}
		}
		if s.deps.UpsertPoolResources != nil {
			_ = s.deps.UpsertPoolResources(r.Context(), synced, map[string]bool{pool.KindProvider: true})
		}
		s.rt.NotifyRouterInvalidate()
	}
	core.WriteJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func Validate(kind string, config Record) error {
	if kind == "openai" {
		if strings.TrimSpace(String(config, "name")) == "" {
			return core.ValidationError("请填写提供商名称")
		}
		if strings.TrimSpace(String(config, "base-url")) == "" {
			return core.ValidationError("请填写接口地址")
		}
	} else if strings.TrimSpace(String(config, "api-key")) == "" && strings.TrimSpace(String(config, "auth-index")) == "" {
		return core.ValidationError("请填写 API 密钥或凭证索引")
	}
	for _, field := range []string{"priority", "weight"} {
		if v, ok := config[field]; ok {
			n, valid := v.(float64)
			if !valid || n != float64(int(n)) || (field == "weight" && n < 0) {
				return core.ValidationError(fmt.Sprintf("Invalid %s", field))
			}
		}
	}
	return nil
}

// MergeValue merges only the fields edited relative to the opened form. Nested unknown CPA
// fields and edits to unrelated fields made by another administrator survive.
func MergeValue(latest, next, original any) any {
	if nextMap, ok := next.(map[string]any); ok {
		current, _ := latest.(map[string]any)
		before, _ := original.(map[string]any)
		result := map[string]any{}
		for k, v := range current {
			result[k] = v
		}
		for k, v := range nextMap {
			old, exists := before[k]
			if exists && valuesEqual(old, v) {
				continue
			}
			result[k] = MergeValue(current[k], v, old)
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
					if m, ok := candidate.(map[string]any); ok && nestedIdentity(m) == nestedIdentity(itemMap) {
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
					if m, ok := candidate.(map[string]any); ok && nestedIdentity(m) == nestedIdentity(oldMap) {
						now = candidate
						break
					}
				}
			}
			result = append(result, MergeValue(now, item, old))
		}
		return result
	}
	return next
}

func nestedIdentity(value map[string]any) string {
	for _, key := range []string{"name", "auth-index", "api-key"} {
		if s, ok := value[key].(string); ok && s != "" {
			return key + ":" + s
		}
	}
	return ""
}

func valuesEqual(a, b any) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return string(left) == string(right)
}
