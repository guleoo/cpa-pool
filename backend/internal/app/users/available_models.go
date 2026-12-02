package users

import (
	"context"
	"cpa-pool/backend/internal/app/pricing"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

const modelListTimeout = 8 * time.Second

var (
	modelContainerKeys       = []string{"data", "models", "items", "value"}
	modelIDKeys              = []string{"id", "model", "name"}
	modelOwnerKeys           = []string{"owner", "owned_by", "organization"}
	modelReservedMetadataKey = map[string]bool{
		"id": true, "model": true, "name": true,
		"owner": true, "owned_by": true, "organization": true,
		"object": true, "created": true,
	}
)

func (s *Service) handleAvailableModels(w http.ResponseWriter, r *http.Request) error {
	if err := core.RequireMethod(r, http.MethodGet); err != nil {
		return err
	}
	user, err := s.rt.ReadyUser(r.Context(), r)
	if err != nil {
		return err
	}
	response, err := s.availableModelsForUser(r.Context(), user.ID)
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, response)
	return nil
}

func (s *Service) availableModelsForUser(ctx context.Context, userID int) (core.AvailableModelsResponse, error) {
	user, err := s.getActiveUser(ctx, userID)
	if err != nil {
		return core.AvailableModelsResponse{}, err
	}
	bindings, err := s.userAPIKeys(ctx, userID)
	if err != nil {
		return core.AvailableModelsResponse{}, err
	}
	response := core.AvailableModelsResponse{
		HasAPIKeys:  len(bindings) > 0,
		APIKeyCount: len(bindings),
		Models:      []core.AvailableModelItem{},
		Errors:      []core.AvailableModelKeyError{},
	}
	if len(bindings) == 0 {
		return response, nil
	}
	queryable := make([]UserAPIKey, 0, len(bindings))
	for _, binding := range bindings {
		if user.DisabledAt == nil && !binding.Quota.Exhausted && binding.APIKey != nil && strings.TrimSpace(*binding.APIKey) != "" {
			queryable = append(queryable, binding)
		}
	}
	response.QueryableAPIKeyCount = len(queryable)
	if len(queryable) == 0 {
		return response, nil
	}
	cfg, err := s.rt.LoadConfig(ctx)
	if err != nil {
		return core.AvailableModelsResponse{}, err
	}
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return core.AvailableModelsResponse{}, err
	}
	modelsByID := map[string]core.AvailableModelItem{}
	for _, binding := range queryable {
		source := availableModelSource(binding)
		models, err := fetchAvailableModelItems(ctx, cfg, *binding.APIKey)
		if err != nil {
			response.Errors = append(response.Errors, core.AvailableModelKeyError{
				APIKeyHash:    source.APIKeyHash,
				APIKeyPreview: source.APIKeyPreview,
				Description:   source.Description,
				Message:       err.Error(),
			})
			continue
		}
		for _, raw := range models {
			model := parseAvailableModel(raw, source)
			if model == nil {
				continue
			}
			existing, ok := modelsByID[model.ID]
			if !ok {
				modelsByID[model.ID] = *model
				continue
			}
			mergeAvailableModel(&existing, *model)
			modelsByID[model.ID] = existing
		}
	}
	if len(response.Errors) > 0 && len(modelsByID) == 0 {
		messages := make([]string, 0, len(response.Errors))
		for _, item := range response.Errors {
			messages = append(messages, item.Description+": "+item.Message)
			if len(messages) >= 3 {
				break
			}
		}
		return core.AvailableModelsResponse{}, core.ValidationError("查询 CPA 可用模型失败：" + strings.Join(messages, "；"))
	}
	for _, model := range modelsByID {
		if price := pricing.FindMatchingPrice(prices, model.Owner, &model.ID); price != nil {
			model.Price = &core.AvailableModelPrice{
				Provider:                              price.Provider,
				Model:                                 price.Model,
				InputUSDPerMillion:                    price.InputUSDPerMillion,
				OutputUSDPerMillion:                   price.OutputUSDPerMillion,
				CacheReadUSDPerMillion:                price.CacheReadUSDPerMillion,
				CacheCreationUSDPerMillion:            price.CacheCreationUSDPerMillion,
				BillingUnit:                           price.BillingUnit,
				LongContextThresholdTokens:            price.LongContextThresholdTokens,
				FastEnabled:                           price.FastEnabled,
				LongContextInputUSDPerMillion:         price.LongContextInputUSDPerMillion,
				LongContextOutputUSDPerMillion:        price.LongContextOutputUSDPerMillion,
				LongContextCacheReadUSDPerMillion:     price.LongContextCacheReadUSDPerMillion,
				LongContextCacheCreationUSDPerMillion: price.LongContextCacheCreationUSDPerMillion,
				FastInputUSDPerMillion:                price.FastInputUSDPerMillion,
				FastOutputUSDPerMillion:               price.FastOutputUSDPerMillion,
				FastCacheReadUSDPerMillion:            price.FastCacheReadUSDPerMillion,
				FastCacheCreationUSDPerMillion:        price.FastCacheCreationUSDPerMillion,
				UltrafastMultiplier:                   price.UltrafastMultiplier,
			}
		}
		response.Models = append(response.Models, model)
	}
	sort.Slice(response.Models, func(i, j int) bool {
		return strings.ToLower(response.Models[i].ID) < strings.ToLower(response.Models[j].ID)
	})
	return response, nil
}

func fetchAvailableModelItems(ctx context.Context, cfg core.AppConfig, apiKey string) ([]any, error) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+apiKey)
	response, payload, err := core.DoJSON(ctx, core.HTTPClient(modelListTimeout), http.MethodGet, core.MakeURL(cfg.Collector.CLIProxyURL, "/v1/models", nil), headers, nil)
	if err != nil {
		return nil, fmt.Errorf("CPA 模型列表请求失败：%s", err.Error())
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("CPA 模型列表请求失败：HTTP %d", response.StatusCode)
	}
	var raw any
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, fmt.Errorf("CPA 模型列表响应不是有效 JSON")
	}
	return extractAvailableModelItems(raw)
}

func extractAvailableModelItems(payload any) ([]any, error) {
	if items, ok := payload.([]any); ok {
		return items, nil
	}
	object, ok := payload.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("CPA 模型列表响应格式不支持")
	}
	for _, key := range modelContainerKeys {
		if value, exists := object[key]; exists {
			if items, ok := value.([]any); ok {
				return items, nil
			}
			return nil, fmt.Errorf("CPA 模型列表响应字段 %s 不是列表", key)
		}
	}
	for _, key := range modelIDKeys {
		if _, exists := object[key]; exists {
			return []any{object}, nil
		}
	}
	return nil, fmt.Errorf("CPA 模型列表响应缺少模型列表")
}

func parseAvailableModel(raw any, source core.AvailableModelSource) *core.AvailableModelItem {
	if text, ok := raw.(string); ok {
		modelID := strings.TrimSpace(text)
		if modelID == "" {
			return nil
		}
		return &core.AvailableModelItem{
			ID:       modelID,
			Name:     modelID,
			Metadata: map[string]any{},
			Sources:  []core.AvailableModelSource{source},
		}
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	modelID := firstStringValue(object, modelIDKeys)
	if modelID == nil {
		return nil
	}
	name := modelID
	if value := stringValue(object["name"]); value != nil {
		name = value
	}
	return &core.AvailableModelItem{
		ID:       *modelID,
		Name:     *name,
		Object:   stringValue(object["object"]),
		Owner:    firstStringValue(object, modelOwnerKeys),
		Created:  intValuePtr(object["created"]),
		Metadata: metadataFromModelObject(object),
		Sources:  []core.AvailableModelSource{source},
	}
}

func mergeAvailableModel(target *core.AvailableModelItem, incoming core.AvailableModelItem) {
	if target.Name == target.ID && incoming.Name != incoming.ID {
		target.Name = incoming.Name
	}
	if target.Object == nil {
		target.Object = incoming.Object
	}
	if target.Owner == nil {
		target.Owner = incoming.Owner
	}
	if target.Created == nil {
		target.Created = incoming.Created
	}
	if target.Metadata == nil {
		target.Metadata = map[string]any{}
	}
	for key, value := range incoming.Metadata {
		if _, exists := target.Metadata[key]; !exists {
			target.Metadata[key] = value
		}
	}
	seen := map[string]bool{}
	for _, source := range target.Sources {
		seen[source.APIKeyHash] = true
	}
	for _, source := range incoming.Sources {
		if !seen[source.APIKeyHash] {
			target.Sources = append(target.Sources, source)
		}
	}
	sort.Slice(target.Sources, func(i, j int) bool {
		left := strings.ToLower(target.Sources[i].Description) + target.Sources[i].APIKeyHash
		right := strings.ToLower(target.Sources[j].Description) + target.Sources[j].APIKeyHash
		return left < right
	})
}

func metadataFromModelObject(object map[string]any) map[string]any {
	metadata := map[string]any{}
	for key, value := range object {
		if modelReservedMetadataKey[key] || !isJSONScalar(value) {
			continue
		}
		metadata[key] = value
	}
	return metadata
}

func availableModelSource(binding UserAPIKey) core.AvailableModelSource {
	description := strings.TrimSpace(binding.Description)
	if description == "" {
		description = "未命名 Key"
	}
	return core.AvailableModelSource{
		APIKeyHash:    binding.APIKeyHash,
		APIKeyPreview: core.MaskSecret(binding.APIKey),
		Description:   description,
	}
}

func firstStringValue(object map[string]any, keys []string) *string {
	for _, key := range keys {
		if value := stringValue(object[key]); value != nil {
			return value
		}
	}
	return nil
}

func stringValue(value any) *string {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	normalized := strings.TrimSpace(text)
	if normalized == "" {
		return nil
	}
	return &normalized
}

func intValuePtr(value any) *int {
	switch typed := value.(type) {
	case float64:
		if typed < 0 {
			return nil
		}
		converted := int(typed)
		return &converted
	case int:
		if typed < 0 {
			return nil
		}
		return &typed
	default:
		return nil
	}
}

func isJSONScalar(value any) bool {
	switch value.(type) {
	case nil, string, float64, bool:
		return true
	default:
		return false
	}
}
