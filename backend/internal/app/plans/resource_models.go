package plans

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/pool"
)

// ResourceModelsResponse lists the models a pool resource can serve, for the
// plan editor's model picker.
type ResourceModelsResponse struct {
	Models []string `json:"models"`
	// Source is "config" (models configured on the provider entry),
	// "credential" (models CPA registered for the credential),
	// "definitions" (CPA's built-in models for the channel) or "".
	Source string `json:"source"`
	Error  string `json:"error,omitempty"`
}

func (svc *Service) loadResourceModels(ctx context.Context, resourceKey string) (ResourceModelsResponse, error) {
	resourceKey = strings.TrimSpace(resourceKey)
	if resourceKey == "" {
		return ResourceModelsResponse{}, core.ValidationError("缺少 resource_key")
	}
	res, found, err := svc.loadPoolResourceByKey(ctx, resourceKey)
	if err != nil {
		return ResourceModelsResponse{}, err
	}
	if !found {
		return ResourceModelsResponse{}, core.ValidationError("所选资源不存在于资源池，请先同步资源池")
	}

	out := ResourceModelsResponse{Models: []string{}}
	if models := metadataModels(res.Metadata); len(models) > 0 {
		out.Models, out.Source = models, "config"
		return out, nil
	}

	var errs []string
	if res.Kind == pool.KindCredential {
		name := core.NonBlank(res.RouteCredentialName, res.RouteCredentialID)
		if name != "" {
			models, err := svc.fetchCPAModels(ctx, "/v0/management/auth-files/models", url.Values{"name": {name}})
			if err != nil {
				errs = append(errs, err.Error())
			} else if len(models) > 0 {
				out.Models, out.Source = models, "credential"
				return out, nil
			}
		}
	}

	if channel := modelDefinitionChannel(res); channel != "" {
		models, err := svc.fetchCPAModels(ctx, "/v0/management/model-definitions/"+url.PathEscape(channel), nil)
		if err != nil {
			errs = append(errs, err.Error())
		} else if len(models) > 0 {
			out.Models, out.Source = models, "definitions"
			return out, nil
		}
	}
	out.Error = strings.Join(errs, "; ")
	return out, nil
}

// fetchCPAModels reads a CPA management endpoint that returns {"models": [{"id": ...}]}.
func (svc *Service) fetchCPAModels(ctx context.Context, path string, query url.Values) ([]string, error) {
	resp, body, err := svc.rt.CPAManagementRequest(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return nil, err
	}
	if resp != nil && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return nil, core.ValidationError("CPA " + path + " 返回 " + resp.Status)
	}
	var payload struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(payload.Models))
	for _, m := range payload.Models {
		ids = append(ids, m.ID)
	}
	return uniqueSortedModels(ids), nil
}

func metadataModels(meta map[string]any) []string {
	var ids []string
	switch v := meta["models"].(type) {
	case []string:
		ids = v
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				ids = append(ids, s)
			}
		}
	}
	return uniqueSortedModels(ids)
}

// modelDefinitionChannel maps a resource to CPA's static model channel.
// OpenAI-compatible providers have no built-in models.
func modelDefinitionChannel(res pool.PoolResource) string {
	channel := strings.ToLower(strings.TrimSpace(res.Provider))
	switch channel {
	case "", "openai-compatibility", "openai-compatible":
		return ""
	case "gemini-cli":
		return "gemini"
	}
	if strings.HasPrefix(channel, "openai-compatible") {
		return ""
	}
	return channel
}

func uniqueSortedModels(ids []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
