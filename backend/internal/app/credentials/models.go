package credentials

// (MIT). Requests stay behind Helper's admin/credential identity boundary.
import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

type credentialModel struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	Type        string `json:"type,omitempty"`
	OwnedBy     string `json:"owned_by,omitempty"`
}
type credentialModelAlias struct {
	Name  string `json:"name"`
	Alias string `json:"alias"`
	Fork  bool   `json:"fork,omitempty"`
}
type credentialModelsPayload struct {
	Models           []credentialModel                 `json:"models"`
	Definitions      []credentialModel                 `json:"model_definitions"`
	RuntimeState     string                            `json:"runtime_state"`
	DefinitionsState string                            `json:"definitions_state"`
	GlobalRulesState string                            `json:"global_rules_state"`
	AliasesState     string                            `json:"aliases_state"`
	GlobalExcluded   map[string][]string               `json:"global_excluded"`
	Aliases          map[string][]credentialModelAlias `json:"aliases"`
	ServerVersion    *string                           `json:"server_version"`
}
type credentialModelRead struct {
	payload any
	state   string
	version string
}

func (s *Service) readCredentialModelSource(ctx context.Context, path string, query url.Values) credentialModelRead {
	response, body, err := s.rt.CPAManagementRequest(ctx, http.MethodGet, path, query, nil)
	result := credentialModelRead{state: "error"}
	if response != nil {
		result.version = strings.TrimSpace(response.Header.Get("X-Cpa-Version"))
		if result.version == "" {
			result.version = strings.TrimSpace(response.Header.Get("X-Server-Version"))
		}
		if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
			result.state = "unsupported"
		}
	}
	if err != nil {
		return result
	}
	if json.Unmarshal(body, &result.payload) != nil {
		return result
	}
	result.state = "ready"
	return result
}

// Called only by credentialAction("models") after handleCredentials has checked
// admin authorization and matched ID/name/auth_index against current inventory.
func (s *Service) credentialModels(ctx context.Context, item credentialItem) (any, error) {
	channel := strings.ToLower(strings.TrimSpace(item.Provider))
	if channel == "gemini-cli" {
		channel = "gemini"
	}
	sources := make([]credentialModelRead, 4)
	paths := []string{"/v0/management/auth-files/models", "/v0/management/model-definitions/" + url.PathEscape(channel), "/v0/management/oauth-excluded-models", "/v0/management/oauth-model-alias"}
	var workers sync.WaitGroup
	for index, path := range paths {
		workers.Add(1)
		go func(index int, path string) {
			defer workers.Done()
			var query url.Values
			if index == 0 {
				query = url.Values{"name": {item.Name}}
			}
			sources[index] = s.readCredentialModelSource(ctx, path, query)
		}(index, path)
	}
	workers.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	result := credentialModelsPayload{Models: []credentialModel{}, Definitions: []credentialModel{}, GlobalExcluded: map[string][]string{}, Aliases: map[string][]credentialModelAlias{}, RuntimeState: sources[0].state, DefinitionsState: sources[1].state, GlobalRulesState: sources[2].state, AliasesState: sources[3].state}
	if models, ok := credentialModelItems(sources[0].payload); ok {
		result.Models = models
	} else if result.RuntimeState == "ready" {
		result.RuntimeState = "error"
	}
	if models, ok := credentialModelItems(sources[1].payload); ok {
		result.Definitions = models
	} else if result.DefinitionsState == "ready" {
		result.DefinitionsState = "error"
	}
	if excluded, ok := credentialModelExclusions(sources[2].payload); ok {
		result.GlobalExcluded = excluded
	} else if result.GlobalRulesState == "ready" {
		result.GlobalRulesState = "error"
	}
	if aliases, ok := credentialModelAliases(sources[3].payload); ok {
		result.Aliases = aliases
	} else if result.AliasesState == "ready" {
		result.AliasesState = "error"
	}
	for _, source := range sources {
		if source.version != "" {
			version := source.version
			result.ServerVersion = &version
			break
		}
	}
	return result, nil
}
func credentialModelItems(payload any) ([]credentialModel, bool) {
	if record, ok := payload.(map[string]any); ok {
		value, exists := record["models"]
		if exists && value == nil {
			return []credentialModel{}, true
		}
		payload = value
	}
	list, ok := payload.([]any)
	if !ok {
		return nil, false
	}
	result := []credentialModel{}
	for _, value := range list {
		record, ok := value.(map[string]any)
		if !ok {
			continue
		}
		id, ok := record["id"].(string)
		if !ok || strings.TrimSpace(id) == "" {
			continue
		}
		text := func(key string) string { value, _ := record[key].(string); return strings.TrimSpace(value) }
		result = append(result, credentialModel{ID: strings.TrimSpace(id), DisplayName: text("display_name"), Type: text("type"), OwnedBy: text("owned_by")})
	}
	return result, true
}
func credentialModelExclusions(payload any) (map[string][]string, bool) {
	if payload == nil {
		return map[string][]string{}, true
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return nil, false
	}
	if nested, exists := record["oauth-excluded-models"]; exists {
		if nested == nil {
			return map[string][]string{}, true
		}
		record, ok = nested.(map[string]any)
		if !ok {
			return nil, false
		}
	}
	result := map[string][]string{}
	for provider, value := range record {
		list, ok := value.([]any)
		if !ok {
			return nil, false
		}
		models := []string{}
		for _, value := range list {
			model, ok := value.(string)
			if !ok {
				return nil, false
			}
			if model = strings.TrimSpace(model); model != "" {
				models = append(models, model)
			}
		}
		result[provider] = models
	}
	return result, true
}
func credentialModelAliases(payload any) (map[string][]credentialModelAlias, bool) {
	if payload == nil {
		return map[string][]credentialModelAlias{}, true
	}
	record, ok := payload.(map[string]any)
	if !ok {
		return nil, false
	}
	if nested, exists := record["oauth-model-alias"]; exists {
		if nested == nil {
			return map[string][]credentialModelAlias{}, true
		}
		record, ok = nested.(map[string]any)
		if !ok {
			return nil, false
		}
	}
	result := map[string][]credentialModelAlias{}
	for provider, value := range record {
		list, ok := value.([]any)
		if !ok {
			return nil, false
		}
		aliases := []credentialModelAlias{}
		for _, value := range list {
			row, ok := value.(map[string]any)
			if !ok {
				return nil, false
			}
			name, _ := row["name"].(string)
			alias, _ := row["alias"].(string)
			fork, _ := row["fork"].(bool)
			if name = strings.TrimSpace(name); name != "" && strings.TrimSpace(alias) != "" {
				aliases = append(aliases, credentialModelAlias{Name: name, Alias: strings.TrimSpace(alias), Fork: fork})
			}
		}
		result[provider] = aliases
	}
	return result, true
}
