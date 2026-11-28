package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/pricecatalog"
)

type modelPriceSyncCandidate struct {
	SourceModel string            `json:"source_model"`
	Source      string            `json:"source"`
	Reason      string            `json:"reason"`
	Score       float64           `json:"score"`
	Price       modelPricePayload `json:"price"`
}
type modelPriceSyncCandidateSet struct {
	Model      string                    `json:"model"`
	Candidates []modelPriceSyncCandidate `json:"candidates"`
}
type modelPriceSyncUnsupported struct {
	Model  string `json:"model"`
	Reason string `json:"reason"`
}

func (a *App) handleSyncModelPrices(w http.ResponseWriter, r *http.Request) error {
	result, err := a.syncCurrentModelPrices(r.Context(), nil)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

// Read every current native CPA key, including unbound keys. Only model IDs
// actually returned by /v1/models may enter the price synchronization scope.
func (a *App) currentPriceSyncModels(ctx context.Context) ([]ModelPriceCatalogItem, error) {
	cfg, err := a.apiKeySyncConfig(ctx)
	if err != nil {
		return nil, err
	}
	a.runtime().RemoteKeysMu.Lock()
	keys, err := a.strictUnboundRemoteAPIKeys(ctx, cfg)
	a.runtime().RemoteKeysMu.Unlock()
	if err != nil {
		return nil, err
	}
	bindings := make([]modelCatalogAPIKey, 0, len(keys))
	seen := map[string]bool{}
	for _, raw := range keys {
		if seen[raw] {
			continue
		}
		seen[raw] = true
		key := raw
		bindings = append(bindings, modelCatalogAPIKey{UserAPIKey: UserAPIKey{APIKey: &key}})
	}
	models := map[string]AvailableModelItem{}
	for _, result := range fetchModelCatalogLists(ctx, cfg, bindings) {
		if result.Err != nil {
			continue
		}
		for _, raw := range result.Models {
			item := parseAvailableModel(raw, AvailableModelSource{})
			if item != nil {
				models[item.ID] = *item
			}
		}
	}
	if len(models) == 0 {
		return nil, validationError("CPA 未返回可用模型，未修改任何模型价格")
	}
	items := make([]ModelPriceCatalogItem, 0, len(models))
	for _, model := range models {
		items = append(items, ModelPriceCatalogItem{ID: model.ID, Owner: model.Owner, SuggestedProvider: suggestedPriceProvider(model)})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, nil
}

func (a *App) syncCurrentModelPrices(ctx context.Context, sources []pricecatalog.Source) (map[string]any, error) {
	items, err := a.currentPriceSyncModels(ctx)
	if err != nil {
		return nil, err
	}
	cfg, err := a.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	client, err := liteLLMHTTPClient(30*time.Second, cfg.LiteLLMProxy)
	if err != nil {
		return nil, err
	}
	old, err := a.listPrices(ctx)
	if err != nil {
		return nil, err
	}
	existing := priceSyncExisting(items, old)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	result, err := pricecatalog.Fetch(ctx, ids, existing, pricecatalog.Options{Sources: sources, Client: client})
	if err != nil {
		return nil, validationError(err.Error())
	}
	return a.applySyncedModelPrices(ctx, items, result)
}

func priceSyncExisting(items []ModelPriceCatalogItem, prices []ModelPrice) map[string]pricecatalog.ModelPrice {
	lookup := pricesByKey(prices)
	out := map[string]pricecatalog.ModelPrice{}
	for _, item := range items {
		if p := findCatalogPrice(lookup, prices, item.SuggestedProvider, item.Owner, item.ID); p != nil {
			out[item.ID] = pricecatalog.ModelPrice{Source: p.Source}
		}
	}
	return out
}

func syncPricePayload(item ModelPriceCatalogItem, p pricecatalog.ModelPrice, existing *ModelPrice) (modelPricePayload, error) {
	provider := strings.TrimSpace(item.SuggestedProvider)
	// CPA provider/model remains the billing identity. Catalog provenance is
	// stored separately in source/source_model, as Plus keys prices by model.
	payload := modelPricePayload{Provider: provider, Model: item.ID, InputUSDPerMillion: p.Prompt, OutputUSDPerMillion: p.Completion, CacheReadUSDPerMillion: p.CacheRead, CacheCreationUSDPerMillion: p.CacheCreation}
	if !p.CacheReadConfigured {
		payload.CacheReadUSDPerMillion = p.Cache
	}
	if existing != nil {
		payload.Provider, payload.Model = existing.Provider, existing.Model
	}
	if len(p.ContextTiers) > 1 {
		return payload, fmt.Errorf("存在多个长上下文档位，现有固定字段无法无损保存")
	}
	optional := func(value float64, configured bool) *float64 {
		if !configured {
			return nil
		}
		return &value
	}
	if len(p.ContextTiers) == 1 {
		tier := p.ContextTiers[0]
		threshold := int(tier.ThresholdTokens)
		if int64(threshold) != tier.ThresholdTokens {
			return payload, fmt.Errorf("长上下文阈值超出支持范围")
		}
		payload.LongContextThresholdTokens = &threshold
		payload.LongContextInputUSDPerMillion = optional(tier.Prompt, tier.PromptConfigured)
		payload.LongContextOutputUSDPerMillion = optional(tier.Completion, tier.CompletionConfigured)
		cache, configured := tier.CacheRead, tier.CacheReadConfigured
		if !configured && tier.CacheConfigured {
			cache, configured = tier.Cache, true
		}
		payload.LongContextCacheReadUSDPerMillion = optional(cache, configured)
		payload.LongContextCacheCreationUSDPerMillion = optional(tier.CacheCreation, tier.CacheCreationConfigured)
	}
	if len(p.ServiceTiers) > 1 {
		return payload, fmt.Errorf("存在多个服务计价模式，现有固定字段无法无损保存")
	}
	if len(p.ServiceTiers) == 1 {
		tier := p.ServiceTiers[0]
		if tier.Mode != "fast" || tier.ServiceTier != "priority" {
			return payload, fmt.Errorf("服务计价模式不是 Fast/priority")
		}
		payload.FastEnabled = true
		payload.FastInputUSDPerMillion = optional(tier.Prompt, tier.PromptConfigured)
		payload.FastOutputUSDPerMillion = optional(tier.Completion, tier.CompletionConfigured)
		cache, configured := tier.CacheRead, tier.CacheReadConfigured
		if !configured && tier.CacheConfigured {
			cache, configured = tier.Cache, true
		}
		payload.FastCacheReadUSDPerMillion = optional(cache, configured)
		payload.FastCacheCreationUSDPerMillion = optional(tier.CacheCreation, tier.CacheCreationConfigured)
	}
	return validatePricePayload(payload)
}

func (a *App) applySyncedModelPrices(ctx context.Context, items []ModelPriceCatalogItem, result pricecatalog.Result) (map[string]any, error) {
	// Recheck the manual guard inside the write transaction: a user may have
	// edited a price while the public catalogs were downloading.
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,provider,model,source FROM model_prices`)
	if err != nil {
		return nil, err
	}
	current := []ModelPrice{}
	for rows.Next() {
		var p ModelPrice
		if err = rows.Scan(&p.ID, &p.Provider, &p.Model, &p.Source); err != nil {
			rows.Close()
			return nil, err
		}
		current = append(current, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	result = result.Preserve(priceSyncExisting(items, current), ids)
	lookup := pricesByKey(current)
	created, updated, manual := 0, 0, 0
	unsupported := []modelPriceSyncUnsupported{}
	unsupportedSeen := map[string]bool{}
	addUnsupported := func(model, reason string) {
		key := model + "\x00" + reason
		if !unsupportedSeen[key] {
			unsupportedSeen[key] = true
			unsupported = append(unsupported, modelPriceSyncUnsupported{model, reason})
		}
	}
	preserved := map[string]bool{}
	for _, id := range result.Preserved {
		preserved[id] = true
	}
	now := dbTime(time.Now())
	for _, item := range items {
		existing := findCatalogPrice(lookup, current, item.SuggestedProvider, item.Owner, item.ID)
		if existing != nil && existing.Source == "manual" {
			manual++
			preserved[item.ID] = true
			continue
		}
		candidate, ok := result.Prices[item.ID]
		if !ok {
			continue
		}
		payload, e := syncPricePayload(item, candidate, existing)
		if e != nil {
			addUnsupported(item.ID, e.Error())
			continue
		}
		if e = writeSyncedModelPrice(ctx, tx, payload, candidate.Source, candidate.SourceModelID, now, existing); e != nil {
			return nil, e
		}
		if existing == nil {
			created++
		} else {
			updated++
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if created > 0 || updated > 0 {
		a.bumpUsageRev()
	}
	candidates := []modelPriceSyncCandidateSet{}
	itemByID := map[string]ModelPriceCatalogItem{}
	for _, item := range items {
		itemByID[item.ID] = item
	}
	for _, set := range result.Candidates {
		item, ok := itemByID[set.Model]
		if !ok || preserved[set.Model] {
			continue
		}
		group := modelPriceSyncCandidateSet{Model: set.Model, Candidates: []modelPriceSyncCandidate{}}
		for _, candidate := range set.Candidates {
			payload, e := syncPricePayload(item, candidate.Price, nil)
			if e != nil {
				addUnsupported(item.ID, candidate.SourceModelID+": "+e.Error())
			} else {
				group.Candidates = append(group.Candidates, modelPriceSyncCandidate{candidate.SourceModelID, candidate.Price.Source, candidate.Reason, candidate.Score, payload})
			}
		}
		if len(group.Candidates) > 0 {
			candidates = append(candidates, group)
		}
	}
	preservedIDs := make([]string, 0, len(preserved))
	for id := range preserved {
		preservedIDs = append(preservedIDs, id)
	}
	sort.Strings(preservedIDs)
	return map[string]any{"source": result.Source, "sources": result.Sources, "source_results": result.SourceResults, "available_models": len(items), "imported": created + updated, "created": created, "updated": updated, "skipped_manual": manual, "skipped_invalid": result.Skipped, "preserved": preservedIDs, "unmatched": result.Unmatched, "candidates": candidates, "unsupported": unsupported}, nil
}
func writeSyncedModelPrice(ctx context.Context, tx *sql.Tx, p modelPricePayload, source, sourceModel, now string, existing *ModelPrice) error {
	values := []any{p.Provider, p.Model, p.InputUSDPerMillion, p.OutputUSDPerMillion, p.CacheReadUSDPerMillion, p.CacheCreationUSDPerMillion, source, sourceModel, now, now, p.LongContextThresholdTokens, p.FastEnabled, p.LongContextInputUSDPerMillion, p.LongContextOutputUSDPerMillion, p.LongContextCacheReadUSDPerMillion, p.LongContextCacheCreationUSDPerMillion, p.FastInputUSDPerMillion, p.FastOutputUSDPerMillion, p.FastCacheReadUSDPerMillion, p.FastCacheCreationUSDPerMillion}
	if existing == nil {
		_, err := tx.ExecContext(ctx, `INSERT INTO model_prices(provider,model,input_usd_per_million,output_usd_per_million,cache_read_usd_per_million,cache_creation_usd_per_million,source,source_model,last_synced_at,updated_at,long_context_threshold_tokens,fast_enabled,long_context_input_usd_per_million,long_context_output_usd_per_million,long_context_cache_read_usd_per_million,long_context_cache_creation_usd_per_million,fast_input_usd_per_million,fast_output_usd_per_million,fast_cache_read_usd_per_million,fast_cache_creation_usd_per_million,auto_synced) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`, values...)
		return err
	}
	values = append(values, existing.ID)
	_, err := tx.ExecContext(ctx, `UPDATE model_prices SET provider=?,model=?,input_usd_per_million=?,output_usd_per_million=?,cache_read_usd_per_million=?,cache_creation_usd_per_million=?,source=?,source_model=?,last_synced_at=?,updated_at=?,long_context_threshold_tokens=?,fast_enabled=?,long_context_input_usd_per_million=?,long_context_output_usd_per_million=?,long_context_cache_read_usd_per_million=?,long_context_cache_creation_usd_per_million=?,fast_input_usd_per_million=?,fast_output_usd_per_million=?,fast_cache_read_usd_per_million=?,fast_cache_creation_usd_per_million=?,auto_synced=1 WHERE id=? AND source<>'manual'`, values...)
	return err
}
