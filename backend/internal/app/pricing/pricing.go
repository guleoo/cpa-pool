package pricing

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

const ModelBillingUnitToken = "token"

type ModelPrice struct {
	LongContextThresholdTokens            *int     `json:"long_context_threshold_tokens"`
	FastEnabled                           bool     `json:"fast_enabled"`
	LongContextInputUSDPerMillion         *float64 `json:"long_context_input_usd_per_million"`
	LongContextOutputUSDPerMillion        *float64 `json:"long_context_output_usd_per_million"`
	LongContextCacheReadUSDPerMillion     *float64 `json:"long_context_cache_read_usd_per_million"`
	LongContextCacheCreationUSDPerMillion *float64 `json:"long_context_cache_creation_usd_per_million"`
	FastInputUSDPerMillion                *float64 `json:"fast_input_usd_per_million"`
	FastOutputUSDPerMillion               *float64 `json:"fast_output_usd_per_million"`
	FastCacheReadUSDPerMillion            *float64 `json:"fast_cache_read_usd_per_million"`
	FastCacheCreationUSDPerMillion        *float64 `json:"fast_cache_creation_usd_per_million"`
	UltrafastMultiplier                   *float64 `json:"ultrafast_multiplier"`

	ID                         int        `json:"id"`
	Provider                   string     `json:"provider"`
	Model                      string     `json:"model"`
	InputUSDPerMillion         float64    `json:"input_usd_per_million"`
	OutputUSDPerMillion        float64    `json:"output_usd_per_million"`
	CacheReadUSDPerMillion     float64    `json:"cache_read_usd_per_million"`
	CacheCreationUSDPerMillion float64    `json:"cache_creation_usd_per_million"`
	BillingUnit                string     `json:"billing_unit"`
	Source                     string     `json:"source"`
	SourceModel                *string    `json:"source_model"`
	AutoSynced                 bool       `json:"auto_synced"`
	LastSyncedAt               *time.Time `json:"last_synced_at"`
	UpdatedAt                  time.Time  `json:"updated_at"`
}

type ModelPricePayload struct {
	LongContextThresholdTokens            *int     `json:"long_context_threshold_tokens"`
	FastEnabled                           bool     `json:"fast_enabled"`
	LongContextInputUSDPerMillion         *float64 `json:"long_context_input_usd_per_million"`
	LongContextOutputUSDPerMillion        *float64 `json:"long_context_output_usd_per_million"`
	LongContextCacheReadUSDPerMillion     *float64 `json:"long_context_cache_read_usd_per_million"`
	LongContextCacheCreationUSDPerMillion *float64 `json:"long_context_cache_creation_usd_per_million"`
	FastInputUSDPerMillion                *float64 `json:"fast_input_usd_per_million"`
	FastOutputUSDPerMillion               *float64 `json:"fast_output_usd_per_million"`
	FastCacheReadUSDPerMillion            *float64 `json:"fast_cache_read_usd_per_million"`
	FastCacheCreationUSDPerMillion        *float64 `json:"fast_cache_creation_usd_per_million"`
	UltrafastMultiplier                   *float64 `json:"ultrafast_multiplier"`

	Provider                   string  `json:"provider"`
	Model                      string  `json:"model"`
	InputUSDPerMillion         float64 `json:"input_usd_per_million"`
	OutputUSDPerMillion        float64 `json:"output_usd_per_million"`
	CacheReadUSDPerMillion     float64 `json:"cache_read_usd_per_million"`
	CacheCreationUSDPerMillion float64 `json:"cache_creation_usd_per_million"`
}

type LiteLLMProxySettingsPayload struct {
	Enabled  *bool   `json:"enabled"`
	ProxyURL *string `json:"proxy_url"`
}

type ModelPriceCatalogItem struct {
	ID                string                      `json:"id"`
	Name              string                      `json:"name"`
	Object            *string                     `json:"object"`
	Owner             *string                     `json:"owner"`
	Created           *int                        `json:"created"`
	Metadata          map[string]any              `json:"metadata"`
	SuggestedProvider string                      `json:"suggested_provider"`
	Price             *ModelPrice                 `json:"price"`
	Sources           []core.AvailableModelSource `json:"sources"`
}

type ModelPriceCatalogResponse struct {
	HasAPIKeys           bool                          `json:"has_api_keys"`
	APIKeyCount          int                           `json:"api_key_count"`
	QueryableAPIKeyCount int                           `json:"queryable_api_key_count"`
	Models               []ModelPriceCatalogItem       `json:"models"`
	Errors               []core.AvailableModelKeyError `json:"errors"`
	PricedModels         int                           `json:"priced_models"`
	UnpricedModels       int                           `json:"unpriced_models"`
}

type CatalogAPIKey struct {
	APIKeyHash  string
	UserID      int
	APIKey      *string
	Description string
	CreatedAt   *time.Time
	UpdatedAt   *time.Time
	UserLabel   string
}

type Deps struct {
	StrictUnboundRemoteAPIKeys func(ctx context.Context, cfg core.AppConfig) ([]string, error)
	APIKeyQuotaAvailable       func(ctx context.Context, apiKeyHash string) (bool, error)
	FetchAvailableModelItems   func(ctx context.Context, cfg core.AppConfig, apiKey string) ([]any, error)
	ParseAvailableModel        func(raw any, source core.AvailableModelSource) *core.AvailableModelItem
	MergeAvailableModel        func(dst *core.AvailableModelItem, src core.AvailableModelItem)
}

type Service struct {
	rt   *core.Runtime
	deps Deps
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

func (s *Service) HandleModelPrices(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	switch r.Method {
	case http.MethodGet:
		prices, err := s.ListPrices(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, prices)
		return nil
	case http.MethodPost:
		var payload ModelPricePayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		price, err := s.CreatePrice(r.Context(), payload)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusCreated, price)
		return nil
	default:
		return core.MethodNotAllowed()
	}
}

func (s *Service) HandleModelPriceByPath(w http.ResponseWriter, r *http.Request) error {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/model-prices/"), "/")
	if path == "sync" {
		if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
			return err
		}
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		return s.HandleSyncModelPrices(w, r)
	}
	if path == "litellm-proxy" {
		if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
			return err
		}
		return s.HandleLiteLLMProxySettings(w, r)
	}
	if path == "catalog" {
		if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
			return err
		}
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		response, err := s.ModelPriceCatalog(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, response)
		return nil
	}
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	id, err := core.ParseIntPath(path)
	if err != nil {
		return err
	}
	switch r.Method {
	case http.MethodPut:
		var payload ModelPricePayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		price, err := s.UpdatePrice(r.Context(), id, payload)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, price)
		return nil
	case http.MethodDelete:
		if err := s.DeletePrice(r.Context(), id); err != nil {
			return err
		}
		core.WriteNoContent(w)
		return nil
	default:
		return core.MethodNotAllowed()
	}
}

func (s *Service) HandleLiteLLMProxySettings(w http.ResponseWriter, r *http.Request) error {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.rt.LoadConfig(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, liteLLMProxySettingsResponse(cfg.LiteLLMProxy))
		return nil
	case http.MethodPut:
		var payload LiteLLMProxySettingsPayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		cfg, err := s.rt.LoadConfig(r.Context())
		if err != nil {
			return err
		}
		next := cfg.LiteLLMProxy
		if payload.Enabled != nil {
			next.Enabled = *payload.Enabled
		}
		if payload.ProxyURL != nil {
			next.ProxyURL = strings.TrimSpace(*payload.ProxyURL)
		}
		normalized, err := NormalizeLiteLLMProxyConfig(next)
		if err != nil {
			return err
		}
		cfg.LiteLLMProxy = normalized
		if err := s.rt.SaveConfig(r.Context(), cfg); err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, liteLLMProxySettingsResponse(cfg.LiteLLMProxy))
		return nil
	default:
		return core.MethodNotAllowed()
	}
}

func liteLLMProxySettingsResponse(cfg core.LiteLLMProxyConfig) map[string]any {
	return map[string]any{
		"enabled":   cfg.Enabled,
		"proxy_url": cfg.ProxyURL,
	}
}

func ValidatePricePayload(payload ModelPricePayload) (ModelPricePayload, error) {
	payload.Provider = strings.TrimSpace(payload.Provider)
	payload.Model = strings.TrimSpace(payload.Model)
	if payload.Provider == "" || payload.Model == "" {
		return payload, core.ValidationError("provider/model 不能为空")
	}
	if !finiteNonNegative(payload.InputUSDPerMillion) ||
		!finiteNonNegative(payload.OutputUSDPerMillion) ||
		!finiteNonNegative(payload.CacheReadUSDPerMillion) ||
		!finiteNonNegative(payload.CacheCreationUSDPerMillion) {
		return payload, core.ValidationError("价格不能为负数")
	}
	if err := ValidatePricingModes(payload); err != nil {
		return payload, err
	}
	return payload, nil
}

func (s *Service) ListPrices(ctx context.Context) ([]ModelPrice, error) {
	rows, err := s.rt.DB.QueryContext(ctx, `
		SELECT id, provider, model, input_usd_per_million, output_usd_per_million,
		       cache_read_usd_per_million, cache_creation_usd_per_million,
		       source, source_model, auto_synced, CAST(last_synced_at AS TEXT), CAST(updated_at AS TEXT),
		       long_context_threshold_tokens, fast_enabled,
		       long_context_input_usd_per_million, long_context_output_usd_per_million,
		       long_context_cache_read_usd_per_million, long_context_cache_creation_usd_per_million,
		       fast_input_usd_per_million, fast_output_usd_per_million,
		       fast_cache_read_usd_per_million, fast_cache_creation_usd_per_million,
		       ultrafast_multiplier
		FROM model_prices
		ORDER BY auto_synced ASC, lower(provider), lower(model)
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPrices(rows)
}

func (s *Service) PriceMap(ctx context.Context) (map[[2]string]ModelPrice, error) {
	prices, err := s.ListPrices(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[[2]string]ModelPrice, len(prices))
	for _, price := range prices {
		result[PriceKey(price.Provider, price.Model)] = price
	}
	return result, nil
}

func (s *Service) ModelPriceCatalog(ctx context.Context) (ModelPriceCatalogResponse, error) {
	bindings, err := s.ModelCatalogAPIKeys(ctx)
	if err != nil {
		return ModelPriceCatalogResponse{}, err
	}
	response := ModelPriceCatalogResponse{
		HasAPIKeys:  len(bindings) > 0,
		APIKeyCount: len(bindings),
		Models:      []ModelPriceCatalogItem{},
		Errors:      []core.AvailableModelKeyError{},
	}
	queryable := make([]CatalogAPIKey, 0, len(bindings))
	for _, binding := range bindings {
		if binding.APIKey != nil && strings.TrimSpace(*binding.APIKey) != "" {
			queryable = append(queryable, binding)
		}
	}
	response.QueryableAPIKeyCount = len(queryable)
	if len(queryable) == 0 {
		return response, nil
	}
	cfg, err := s.rt.LoadConfig(ctx)
	if err != nil {
		return ModelPriceCatalogResponse{}, err
	}
	prices, err := s.ListPrices(ctx)
	if err != nil {
		return ModelPriceCatalogResponse{}, err
	}
	priceLookup := PricesByKey(prices)
	modelsByID := map[string]core.AvailableModelItem{}
	for i, result := range s.FetchModelCatalogLists(ctx, cfg, queryable) {
		binding := queryable[i]
		source := catalogAvailableModelSource(binding)
		models, err := result.Models, result.Err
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
			model := s.deps.ParseAvailableModel(raw, source)
			if model == nil {
				continue
			}
			existing, ok := modelsByID[model.ID]
			if !ok {
				modelsByID[model.ID] = *model
				continue
			}
			s.deps.MergeAvailableModel(&existing, *model)
			modelsByID[model.ID] = existing
		}
	}
	for _, model := range modelsByID {
		suggestedProvider := SuggestedPriceProvider(model)
		price := FindCatalogPrice(priceLookup, prices, suggestedProvider, model.Owner, model.ID)
		item := ModelPriceCatalogItem{
			ID:                model.ID,
			Name:              model.Name,
			Object:            model.Object,
			Owner:             model.Owner,
			Created:           model.Created,
			Metadata:          model.Metadata,
			SuggestedProvider: suggestedProvider,
			Price:             price,
			Sources:           model.Sources,
		}
		if item.Metadata == nil {
			item.Metadata = map[string]any{}
		}
		if !ModelPriceReadyForBilling(item.Price) {
			response.UnpricedModels++
		} else {
			response.PricedModels++
		}
		response.Models = append(response.Models, item)
	}
	sort.Slice(response.Models, func(i, j int) bool {
		left, right := response.Models[i], response.Models[j]
		if (left.Price == nil) != (right.Price == nil) {
			return left.Price == nil
		}
		return strings.ToLower(left.ID) < strings.ToLower(right.ID)
	})
	return response, nil
}

func (s *Service) ModelCatalogAPIKeys(ctx context.Context) ([]CatalogAPIKey, error) {
	rows, err := s.rt.DB.QueryContext(ctx, `
		SELECT k.api_key_hash, k.user_id, k.api_key, k.description, CAST(k.created_at AS TEXT), CAST(k.updated_at AS TEXT),
		       u.username, u.nickname
		FROM user_api_keys k
		INNER JOIN users u ON u.id = k.user_id
		WHERE u.disabled_at IS NULL
		ORDER BY lower(u.username), lower(k.description), k.api_key_hash
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []CatalogAPIKey
	for rows.Next() {
		var item CatalogAPIKey
		var apiKey, createdAt, updatedAt, username, nickname sql.NullString
		if err := rows.Scan(&item.APIKeyHash, &item.UserID, &apiKey, &item.Description, &createdAt, &updatedAt, &username, &nickname); err != nil {
			return nil, err
		}
		item.APIKey = core.NullableString(apiKey)
		item.CreatedAt = core.TimePtr(createdAt)
		item.UpdatedAt = core.TimePtr(updatedAt)
		item.UserLabel = userLabelFromParts(username, nickname)
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	available := make([]CatalogAPIKey, 0, len(result))
	for _, item := range result {
		allowed := true
		if s.deps.APIKeyQuotaAvailable != nil {
			var err error
			allowed, err = s.deps.APIKeyQuotaAvailable(ctx, item.APIKeyHash)
			if err != nil {
				return nil, err
			}
		}
		if allowed {
			available = append(available, item)
		}
	}
	return available, nil
}

func PricesByKey(prices []ModelPrice) map[[2]string]ModelPrice {
	result := make(map[[2]string]ModelPrice, len(prices))
	for _, price := range prices {
		result[PriceKey(price.Provider, price.Model)] = price
	}
	return result
}

func catalogAvailableModelSource(binding CatalogAPIKey) core.AvailableModelSource {
	preview := core.MaskSecret(binding.APIKey)
	if preview == "" {
		if len(binding.APIKeyHash) >= 12 {
			preview = binding.APIKeyHash[:12] + "..."
		} else {
			preview = binding.APIKeyHash
		}
	}
	userID := binding.UserID
	return core.AvailableModelSource{
		APIKeyHash:    binding.APIKeyHash,
		APIKeyPreview: preview,
		Description:   strings.TrimSpace(binding.Description),
		UserID:        &userID,
		UserLabel:     binding.UserLabel,
	}
}

func userLabelFromParts(username, nickname sql.NullString) string {
	label := strings.TrimSpace(nickname.String)
	if label == "" {
		label = strings.TrimSpace(username.String)
	}
	if label == "" {
		label = "未知用户"
	}
	return label
}

func SuggestedPriceProvider(model core.AvailableModelItem) string {
	if model.Owner != nil {
		if owner := strings.TrimSpace(*model.Owner); owner != "" {
			return owner
		}
	}
	if idx := strings.Index(model.ID, "/"); idx > 0 {
		return strings.TrimSpace(model.ID[:idx])
	}
	return ""
}

func FindCatalogPrice(prices map[[2]string]ModelPrice, allPrices []ModelPrice, suggestedProvider string, owner *string, modelID string) *ModelPrice {
	providers := []string{}
	if owner != nil {
		providers = append(providers, *owner)
	}
	if strings.TrimSpace(suggestedProvider) != "" {
		providers = append(providers, suggestedProvider)
	}
	modelCandidates := catalogModelCandidates(modelID)
	for _, provider := range providers {
		for _, candidate := range modelCandidates {
			if price := FindMatchingPrice(prices, &provider, &candidate); price != nil {
				return price
			}
		}
	}
	var matched *ModelPrice
	for _, price := range allPrices {
		priceModel := strings.ToLower(strings.TrimSpace(price.Model))
		modelMatches := false
		for _, candidate := range modelCandidates {
			if priceModel == strings.ToLower(strings.TrimSpace(candidate)) {
				modelMatches = true
				break
			}
		}
		if !modelMatches {
			continue
		}
		if matched != nil {
			return nil
		}
		candidate := price
		matched = &candidate
	}
	return matched
}

func catalogModelCandidates(modelID string) []string {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil
	}
	candidates := []string{modelID}
	if idx := strings.Index(modelID, "/"); idx > 0 && idx < len(modelID)-1 {
		candidates = append(candidates, strings.TrimSpace(modelID[idx+1:]))
	}
	return candidates
}

func scanPrices(rows *sql.Rows) ([]ModelPrice, error) {
	var prices []ModelPrice
	for rows.Next() {
		var price ModelPrice
		var sourceModel, lastSynced, updatedAt sql.NullString
		if err := rows.Scan(&price.ID, &price.Provider, &price.Model, &price.InputUSDPerMillion, &price.OutputUSDPerMillion, &price.CacheReadUSDPerMillion, &price.CacheCreationUSDPerMillion, &price.Source, &sourceModel, &price.AutoSynced, &lastSynced, &updatedAt, &price.LongContextThresholdTokens, &price.FastEnabled, &price.LongContextInputUSDPerMillion, &price.LongContextOutputUSDPerMillion, &price.LongContextCacheReadUSDPerMillion, &price.LongContextCacheCreationUSDPerMillion, &price.FastInputUSDPerMillion, &price.FastOutputUSDPerMillion, &price.FastCacheReadUSDPerMillion, &price.FastCacheCreationUSDPerMillion, &price.UltrafastMultiplier); err != nil {
			return nil, err
		}
		price.BillingUnit = ModelBillingUnitToken
		price.SourceModel = core.NullableString(sourceModel)
		price.LastSyncedAt = core.TimePtr(lastSynced)
		if parsed, ok := core.ParseDBTime(updatedAt.String); ok {
			price.UpdatedAt = parsed
		}
		prices = append(prices, price)
	}
	return prices, rows.Err()
}

func (s *Service) CreatePrice(ctx context.Context, payload ModelPricePayload) (ModelPrice, error) {
	payload, err := ValidatePricePayload(payload)
	if err != nil {
		return ModelPrice{}, err
	}
	now := core.DBTime(time.Now())
	result, err := s.rt.DB.ExecContext(ctx, `
		INSERT INTO model_prices (
			provider, model, input_usd_per_million, output_usd_per_million,
			cache_read_usd_per_million, cache_creation_usd_per_million,
			source, source_model, auto_synced, last_synced_at, updated_at,
			long_context_threshold_tokens, fast_enabled,
			long_context_input_usd_per_million, long_context_output_usd_per_million,
			long_context_cache_read_usd_per_million, long_context_cache_creation_usd_per_million,
			fast_input_usd_per_million, fast_output_usd_per_million,
			fast_cache_read_usd_per_million, fast_cache_creation_usd_per_million,
			ultrafast_multiplier
		) VALUES (?, ?, ?, ?, ?, ?, 'manual', NULL, 0, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, payload.Provider, payload.Model, payload.InputUSDPerMillion, payload.OutputUSDPerMillion, payload.CacheReadUSDPerMillion, payload.CacheCreationUSDPerMillion, now, payload.LongContextThresholdTokens, payload.FastEnabled, payload.LongContextInputUSDPerMillion, payload.LongContextOutputUSDPerMillion, payload.LongContextCacheReadUSDPerMillion, payload.LongContextCacheCreationUSDPerMillion, payload.FastInputUSDPerMillion, payload.FastOutputUSDPerMillion, payload.FastCacheReadUSDPerMillion, payload.FastCacheCreationUSDPerMillion, payload.UltrafastMultiplier)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return ModelPrice{}, core.ConflictError("该 provider/model 价格已存在")
		}
		return ModelPrice{}, err
	}
	id, _ := result.LastInsertId()
	s.rt.BumpUsageRev()
	return s.GetPrice(ctx, int(id))
}

func (s *Service) UpdatePrice(ctx context.Context, id int, payload ModelPricePayload) (ModelPrice, error) {
	payload, err := ValidatePricePayload(payload)
	if err != nil {
		return ModelPrice{}, err
	}
	result, err := s.rt.DB.ExecContext(ctx, `
		UPDATE model_prices
		SET provider = ?, model = ?, input_usd_per_million = ?, output_usd_per_million = ?,
		    cache_read_usd_per_million = ?, cache_creation_usd_per_million = ?,
		    source = 'manual',
		    source_model = NULL, auto_synced = 0, last_synced_at = NULL, updated_at = ?,
		    long_context_threshold_tokens = ?, fast_enabled = ?,
		    long_context_input_usd_per_million = ?, long_context_output_usd_per_million = ?,
		    long_context_cache_read_usd_per_million = ?, long_context_cache_creation_usd_per_million = ?,
		    fast_input_usd_per_million = ?, fast_output_usd_per_million = ?,
		    fast_cache_read_usd_per_million = ?, fast_cache_creation_usd_per_million = ?,
		    ultrafast_multiplier = ?
		WHERE id = ?
	`, payload.Provider, payload.Model, payload.InputUSDPerMillion, payload.OutputUSDPerMillion, payload.CacheReadUSDPerMillion, payload.CacheCreationUSDPerMillion, core.DBTime(time.Now()), payload.LongContextThresholdTokens, payload.FastEnabled, payload.LongContextInputUSDPerMillion, payload.LongContextOutputUSDPerMillion, payload.LongContextCacheReadUSDPerMillion, payload.LongContextCacheCreationUSDPerMillion, payload.FastInputUSDPerMillion, payload.FastOutputUSDPerMillion, payload.FastCacheReadUSDPerMillion, payload.FastCacheCreationUSDPerMillion, payload.UltrafastMultiplier, id)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return ModelPrice{}, core.ConflictError("该 provider/model 价格已存在")
		}
		return ModelPrice{}, err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ModelPrice{}, core.NotFoundError("模型价格不存在")
	}
	s.rt.BumpUsageRev()
	return s.GetPrice(ctx, id)
}

func (s *Service) DeletePrice(ctx context.Context, id int) error {
	result, err := s.rt.DB.ExecContext(ctx, `DELETE FROM model_prices WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return core.NotFoundError("模型价格不存在")
	}
	s.rt.BumpUsageRev()
	return nil
}

func (s *Service) GetPrice(ctx context.Context, id int) (ModelPrice, error) {
	rows, err := s.rt.DB.QueryContext(ctx, `
		SELECT id, provider, model, input_usd_per_million, output_usd_per_million,
		       cache_read_usd_per_million, cache_creation_usd_per_million,
		       source, source_model, auto_synced, CAST(last_synced_at AS TEXT), CAST(updated_at AS TEXT),
		       long_context_threshold_tokens, fast_enabled,
		       long_context_input_usd_per_million, long_context_output_usd_per_million,
		       long_context_cache_read_usd_per_million, long_context_cache_creation_usd_per_million,
		       fast_input_usd_per_million, fast_output_usd_per_million,
		       fast_cache_read_usd_per_million, fast_cache_creation_usd_per_million,
		       ultrafast_multiplier
		FROM model_prices WHERE id = ?
	`, id)
	if err != nil {
		return ModelPrice{}, err
	}
	defer rows.Close()
	prices, err := scanPrices(rows)
	if err != nil {
		return ModelPrice{}, err
	}
	if len(prices) == 0 {
		return ModelPrice{}, core.NotFoundError("模型价格不存在")
	}
	return prices[0], nil
}

func PriceKey(provider, model string) [2]string {
	return [2]string{strings.ToLower(strings.TrimSpace(provider)), strings.ToLower(strings.TrimSpace(model))}
}

func FindMatchingPrice(prices map[[2]string]ModelPrice, provider, model *string) *ModelPrice {
	if provider == nil || model == nil {
		return nil
	}
	providerKey := strings.ToLower(strings.TrimSpace(*provider))
	modelKey := strings.ToLower(strings.TrimSpace(*model))
	if providerKey == "" || modelKey == "" {
		return nil
	}
	candidates := []string{providerKey}
	if providerKey == "codex" {
		candidates = append(candidates, "openai")
	}
	if providerKey == "claude" {
		candidates = append(candidates, "anthropic")
	}
	for _, candidate := range candidates {
		if price, ok := prices[[2]string{candidate, modelKey}]; ok {
			return &price
		}
	}
	return nil
}

func RecordCost(record core.UsageRecord, prices map[[2]string]ModelPrice) (float64, bool) {
	if record.StatisticCost != nil {
		return record.StatisticCost.Amount, record.StatisticCost.Unpriced
	}
	if record.FrozenCostUSD != nil {
		return *record.FrozenCostUSD, record.UnpricedCount > 0
	}
	price := FindMatchingPrice(prices, record.Provider, record.Model)
	if price == nil {
		return 0, UsageAggregateTotalTokens(record) > 0
	}
	effective, _ := EffectiveModelPrice(*price, record)
	price = &effective
	inputTokens := NonNegativeTokens(record.InputTokens)
	outputTokens := NonNegativeTokens(record.OutputTokens)
	amount := 0.0
	if IsClaudeProvider(record.Provider) {
		amount = millionTokenCost(inputTokens, price.InputUSDPerMillion) +
			millionTokenCost(NonNegativeTokens(record.CacheReadTokens), price.CacheReadUSDPerMillion) +
			millionTokenCost(NonNegativeTokens(record.CacheCreationTokens), price.CacheCreationUSDPerMillion) +
			millionTokenCost(outputTokens, price.OutputUSDPerMillion)
	} else {
		cacheRead := BoundedTokens(record.CachedTokens, inputTokens)
		normalInput := inputTokens - cacheRead
		amount = millionTokenCost(normalInput, price.InputUSDPerMillion) +
			millionTokenCost(cacheRead, price.CacheReadUSDPerMillion) +
			millionTokenCost(outputTokens, price.OutputUSDPerMillion)
	}
	return core.MathRound(amount, 8), false
}

func LiteLLMHTTPClient(timeout time.Duration, proxyCfg core.LiteLLMProxyConfig) (*http.Client, error) {
	client := core.HTTPClient(timeout)
	if !proxyCfg.Enabled {
		return client, nil
	}
	normalized, err := NormalizeLiteLLMProxyConfig(proxyCfg)
	if err != nil {
		return nil, err
	}
	proxyURL, err := url.Parse(normalized.ProxyURL)
	if err != nil {
		return nil, core.ValidationError("代理地址必须是有效的 http://、https:// 或 socks5:// 地址")
	}
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("default HTTP transport has unexpected type")
	}
	cloned := transport.Clone()
	cloned.Proxy = http.ProxyURL(proxyURL)
	client.Transport = cloned
	return client, nil
}

func NormalizeLiteLLMProxyConfig(input core.LiteLLMProxyConfig) (core.LiteLLMProxyConfig, error) {
	proxyURL, err := NormalizeLiteLLMProxyURL(input.ProxyURL)
	if err != nil {
		return core.LiteLLMProxyConfig{}, err
	}
	if input.Enabled && proxyURL == "" {
		return core.LiteLLMProxyConfig{}, core.ValidationError("启用代理时必须填写代理地址")
	}
	return core.LiteLLMProxyConfig{Enabled: input.Enabled, ProxyURL: proxyURL}, nil
}

func NormalizeLiteLLMProxyURL(value string) (string, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return "", nil
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Host == "" || strings.TrimSpace(parsed.Hostname()) == "" {
		return "", core.ValidationError("代理地址必须是有效的 http://、https:// 或 socks5:// 地址")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5":
		parsed.Scheme = strings.ToLower(parsed.Scheme)
	case "sock5":
		parsed.Scheme = "socks5"
	default:
		return "", core.ValidationError("代理地址必须是有效的 http://、https:// 或 socks5:// 地址")
	}
	return parsed.String(), nil
}

func UsageAggregateInputTokens(record core.UsageRecord) int {
	if record.Snapshot {
		return NonNegativeTokens(record.InputTokens)
	}
	inputTokens := NonNegativeTokens(record.InputTokens)
	if IsClaudeProvider(record.Provider) {
		return inputTokens + NonNegativeTokens(record.CacheReadTokens) + NonNegativeTokens(record.CacheCreationTokens)
	}
	return inputTokens
}

func UsageAggregateTotalTokens(record core.UsageRecord) int {
	if record.Snapshot {
		return NonNegativeTokens(record.TotalTokens)
	}
	if IsClaudeProvider(record.Provider) {
		return UsageAggregateInputTokens(record) + NonNegativeTokens(record.OutputTokens) + NonNegativeTokens(record.ReasoningTokens)
	}
	return NonNegativeTokens(record.TotalTokens)
}

func IsClaudeProvider(provider *string) bool {
	if provider == nil {
		return false
	}
	normalized := strings.ToLower(strings.TrimSpace(*provider))
	return normalized == "claude" || normalized == "anthropic"
}

func BoundedTokens(tokens, max int) int {
	tokens = NonNegativeTokens(tokens)
	max = NonNegativeTokens(max)
	if tokens > max {
		return max
	}
	return tokens
}

func NonNegativeTokens(tokens int) int {
	if tokens < 0 {
		return 0
	}
	return tokens
}

func millionTokenCost(tokens int, usdPerMillion float64) float64 {
	return float64(tokens) / 1_000_000 * usdPerMillion
}

func finiteNonNegative(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func ModelPriceReadyForBilling(price *ModelPrice) bool {
	return price != nil
}
