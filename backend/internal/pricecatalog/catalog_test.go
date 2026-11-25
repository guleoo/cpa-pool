package pricecatalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDecodeModelsDevCatalogSelectsCanonicalOfficialPrice(t *testing.T) {
	fetched, skipped, err := decodeModelsDevPriceSource(strings.NewReader(`{
		"models": {
			"openai/gpt-5.5": {"name":"GPT 5.5"}
		},
		"providers": {
			"abacus": {"models": {"gpt-5.5": {"cost":{"input":9,"output":18}}}},
			"openai": {"models": {"gpt-5.5": {"cost":{"input":1,"output":2}}}},
			"third-party": {"models": {"gpt-5.5": {"cost":{"input":7,"output":14}}}}
		}
	}`))
	if err != nil {
		t.Fatalf("decode models.dev catalog: %v", err)
	}
	if skipped != 0 {
		t.Fatalf("skipped = %d", skipped)
	}

	collection := collectionFromFetchedSource(fetched)
	selection := selectModelPriceCollection(collection, []string{"gpt-5.5"})
	price, ok := selection.Prices["gpt-5.5"]
	if !ok || price.Source != SyncSourceModelsDev || price.SourceModelID != "openai/gpt-5.5" || price.Prompt != 1 {
		t.Fatalf("official selection = %#v", selection)
	}
	if len(selection.Candidates) != 0 || len(selection.Unmatched) != 0 {
		t.Fatalf("official selection required confirmation: %#v", selection)
	}

	scoped := selectModelPriceCollection(collection, []string{"abacus/gpt-5.5"})
	price, ok = scoped.Prices["abacus/gpt-5.5"]
	if !ok || price.SourceModelID != "abacus/gpt-5.5" || price.Prompt != 9 {
		t.Fatalf("explicit provider selection = %#v", scoped)
	}
}

func TestDecodeModelsDevContextTiersPreservesConfiguredZerosAndIgnoresUnsafeRules(t *testing.T) {
	prices, skipped, err := decodeModelsDevModelPrices(strings.NewReader(`{
		"provider-a":{"models":{
			"tiered":{"cost":{"input":1,"output":2,"tiers":[
				{"input":0,"output":8,"cache_read":0,"tier":{"type":"context","size":200000}},
				{"input":3,"output":4,"cache_write":0.5,"tier":{"type":"context","size":32000}},
				{"input":99,"output":99,"tier":{"type":"future-mode","size":1}}
			]}},
			"duplicate":{"cost":{"input":1,"tiers":[
				{"input":2,"tier":{"type":"context","size":32000}},
				{"input":3,"tier":{"type":"context","size":32000}}
			]}},
			"invalid":{"cost":{"input":1,"tiers":[
				{"input":2,"tier":{"type":"context","size":0}}
			]}},
			"unknown-only":{"cost":{"input":1,"tiers":[
				{"input":2,"tier":{"type":"requests","size":10}}
			]}}
		}}
	}`))
	if err != nil {
		t.Fatalf("decode models.dev prices: %v", err)
	}
	if skipped != 0 {
		t.Fatalf("skipped = %d", skipped)
	}

	tiers := prices["provider-a/tiered"].ContextTiers
	if len(tiers) != 2 || tiers[0].ThresholdTokens != 32_000 || tiers[1].ThresholdTokens != 200_000 {
		t.Fatalf("sorted tiers = %#v", tiers)
	}
	if !tiers[1].PromptConfigured || tiers[1].Prompt != 0 || !tiers[1].CacheReadConfigured || tiers[1].CacheRead != 0 ||
		tiers[1].CacheCreationConfigured {
		t.Fatalf("explicit zero and missing flags = %#v", tiers[1])
	}
	if tiers[0].CacheReadConfigured || !tiers[0].CacheCreationConfigured || tiers[0].CacheCreation != 0.5 {
		t.Fatalf("optional cache fields = %#v", tiers[0])
	}
	for _, modelID := range []string{"provider-a/duplicate", "provider-a/invalid", "provider-a/unknown-only"} {
		if len(prices[modelID].ContextTiers) != 0 {
			t.Fatalf("unsafe tiers activated for %s: %#v", modelID, prices[modelID].ContextTiers)
		}
		if !strings.Contains(prices[modelID].RawJSON, `"tiers"`) {
			t.Fatalf("raw tiers missing for %s: %s", modelID, prices[modelID].RawJSON)
		}
	}
}

func TestFetchModelsDevModelPrices(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"provider-a": {"models": {
					"shared-model": {"name":"Shared A", "cost":{"input":1,"output":2,"cache_read":0.1,"cache_write":0.2,"tiers":[{"input":3,"output":4,"tier":{"type":"context","size":200000}}]},"experimental":{"modes":{"fast":{"cost":{"input":2.5,"output":5,"cache_read":0}}}}},
				"unique-model": {"cost":{"input":3,"output":4}}
			}},
			"provider-b": {"models": {
				"shared-model": {"cost":{"input":1.5,"output":2.5,"cache_read":0.15,"cache_write":0.25}},
				"same-rule": {"cost":{"input":5,"output":6}}
			}},
			"provider-c": {"models": {
				"same-rule": {"cost":{"output":6,"input":5}}
			}},
			"provider-empty": {"models": {"uncosted": {"limit":{"context":1000}}}}
		}`))
	}))
	t.Cleanup(source.Close)

	prices, skipped, err := fetchModelsDevModelPrices(context.Background(), source.URL, source.Client())
	if err != nil {
		t.Fatalf("fetch models.dev prices: %v", err)
	}
	if skipped != 1 {
		t.Fatalf("skipped = %d", skipped)
	}

	shared, ok := prices["provider-a/shared-model"]
	if !ok {
		t.Fatalf("missing provider-scoped model: %#v", prices)
	}
	if shared.Prompt != 1 || shared.Completion != 2 || shared.CacheRead != 0.1 || shared.CacheCreation != 0.2 ||
		!shared.PromptConfigured || !shared.CompletionConfigured || !shared.CacheReadConfigured || !shared.CacheCreationConfigured {
		t.Fatalf("base price mapping = %#v", shared)
	}
	if shared.Source != SyncSourceModelsDev || shared.SourceModelID != "provider-a/shared-model" {
		t.Fatalf("source metadata = %#v", shared)
	}
	if !strings.Contains(shared.RawJSON, `"tiers"`) {
		t.Fatalf("raw model metadata was not retained: %s", shared.RawJSON)
	}
	if len(shared.ContextTiers) != 1 || shared.ContextTiers[0].ThresholdTokens != 200_000 ||
		shared.ContextTiers[0].Prompt != 3 || shared.ContextTiers[0].Completion != 4 ||
		!shared.ContextTiers[0].PromptConfigured || !shared.ContextTiers[0].CompletionConfigured {
		t.Fatalf("context tiers = %#v", shared.ContextTiers)
	}
	if len(shared.ServiceTiers) != 1 || shared.ServiceTiers[0].Mode != "fast" ||
		shared.ServiceTiers[0].ServiceTier != "priority" || shared.ServiceTiers[0].Prompt != 2.5 ||
		shared.ServiceTiers[0].Completion != 5 || !shared.ServiceTiers[0].CacheReadConfigured ||
		shared.ServiceTiers[0].CacheRead != 0 {
		t.Fatalf("service tiers = %#v", shared.ServiceTiers)
	}

	for _, alias := range []string{"shared-model", "unique-model", "same-rule"} {
		if _, ok := prices[alias]; ok {
			t.Fatalf("fetch catalog unexpectedly materialized alias %q: %#v", alias, prices[alias])
		}
	}
	selection := selectModelPrices(prices, []string{"unique-model", "same-rule"})
	unique, ok := selection.Prices["unique-model"]
	if !ok || unique.SourceModelID != "provider-a/unique-model" {
		t.Fatalf("unique alias = %#v", unique)
	}
	if _, ok := selection.Prices["same-rule"]; ok ||
		!hasCandidate(selection, "same-rule", "provider-b/same-rule") ||
		!hasCandidate(selection, "same-rule", "provider-c/same-rule") {
		t.Fatalf("same-rule ambiguity = %#v", selection)
	}
	if len(selection.Candidates) != 1 || len(selection.Unmatched) != 0 {
		t.Fatalf("unexpected selection result = %#v", selection)
	}
}

func TestFetchOpenRouterModelPrices(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{
					"id": "openai/gpt-test",
					"pricing": {
						"prompt": "0.000001",
						"completion": "0.000002",
						"input_cache_read": "0.00000025"
					}
				},
				{"id": "skip-no-pricing"}
			]
		}`))
	}))
	t.Cleanup(source.Close)

	prices, skipped, err := fetchOpenRouterModelPrices(context.Background(), source.URL, source.Client())
	if err != nil {
		t.Fatalf("fetch openrouter prices: %v", err)
	}
	if skipped != 1 {
		t.Fatalf("skipped = %d", skipped)
	}
	price := prices["openai/gpt-test"]
	if price.Source != SyncSourceOpenRouter || price.SourceModelID != "openai/gpt-test" {
		t.Fatalf("source metadata = %#v", price)
	}
	if !closePrice(price.Prompt, 1) || !closePrice(price.Completion, 2) || !closePrice(price.Cache, 0.25) ||
		!price.PromptConfigured || !price.CompletionConfigured || !price.CacheReadConfigured || price.CacheCreationConfigured {
		t.Fatalf("price = %#v", price)
	}
}

func TestModelsDevPriceCacheDoesNotServeStaleDataAndInvalidatesURL(t *testing.T) {
	var invalidResponse atomic.Bool
	firstSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if invalidResponse.Load() {
			w.Header().Set("ETag", `"catalog-v2"`)
			_, _ = w.Write([]byte(`{"provider-a":`))
			return
		}
		w.Header().Set("ETag", `"catalog-v1"`)
		_, _ = w.Write([]byte(`{"provider-a":{"models":{"cached":{"cost":{"input":1}}}}}`))
	}))
	t.Cleanup(firstSource.Close)

	cache := &modelsDevPriceCache{}
	if _, _, err := cache.fetch(context.Background(), firstSource.URL, firstSource.Client()); err != nil {
		t.Fatalf("prime models.dev cache: %v", err)
	}
	invalidResponse.Store(true)
	prices, skipped, err := cache.fetch(context.Background(), firstSource.URL, firstSource.Client())
	if err == nil || prices != nil || skipped != 0 {
		t.Fatalf("stale cache served after parse failure: prices=%#v skipped=%d err=%v", prices, skipped, err)
	}

	secondSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if received := r.Header.Get("If-None-Match"); received != "" {
			http.Error(w, "etag leaked across URLs", http.StatusPreconditionFailed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"other-catalog"`)
		_, _ = w.Write([]byte(`{"provider-b":{"models":{"fresh":{"cost":{"input":9}}}}}`))
	}))
	t.Cleanup(secondSource.Close)

	prices, skipped, err = cache.fetch(context.Background(), secondSource.URL, secondSource.Client())
	if err != nil {
		t.Fatalf("fetch changed models.dev URL: %v", err)
	}
	if skipped != 0 || prices["provider-b/fresh"].Prompt != 9 {
		t.Fatalf("changed URL prices = %#v, skipped = %d", prices, skipped)
	}
}

func TestModelsDevPriceCacheReusesETagConcurrently(t *testing.T) {
	const etag = `"catalog-v1"`
	var requestCount atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestNumber := requestCount.Add(1)
		if requestNumber == 1 {
			if received := r.Header.Get("If-None-Match"); received != "" {
				http.Error(w, "unexpected conditional request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("ETag", etag)
			_, _ = w.Write([]byte(`{
				"provider-a":{"models":{
					"cached":{"cost":{"input":1,"output":2}},
					"uncosted":{"limit":{"context":1000}}
				}}
			}`))
			return
		}
		if received := r.Header.Get("If-None-Match"); received != etag {
			http.Error(w, "missing cache validator", http.StatusPreconditionFailed)
			return
		}
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
	}))
	t.Cleanup(source.Close)

	cache := &modelsDevPriceCache{}
	prices, skipped, err := cache.fetch(context.Background(), source.URL, source.Client())
	if err != nil {
		t.Fatalf("prime models.dev cache: %v", err)
	}
	if skipped != 1 || prices["provider-a/cached"].Prompt != 1 {
		t.Fatalf("primed prices = %#v, skipped = %d", prices, skipped)
	}

	const workers = 8
	type fetchResult struct {
		prices  map[string]ModelPrice
		skipped int
		err     error
	}
	results := make(chan fetchResult, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cachedPrices, cachedSkipped, fetchErr := cache.fetch(context.Background(), source.URL, source.Client())
			results <- fetchResult{prices: cachedPrices, skipped: cachedSkipped, err: fetchErr}
		}()
	}
	wg.Wait()
	close(results)
	for result := range results {
		if result.err != nil {
			t.Fatalf("reuse models.dev cache: %v", result.err)
		}
		if result.skipped != 1 || result.prices["provider-a/cached"].Completion != 2 {
			t.Fatalf("cached prices = %#v, skipped = %d", result.prices, result.skipped)
		}
	}
	if got := requestCount.Load(); got != workers+1 {
		t.Fatalf("request count = %d", got)
	}
}

func TestPreserveFailedSourcePricesReportsOnlyRequestedModels(t *testing.T) {
	selection := priceSelectionResult{
		Prices:  map[string]ModelPrice{},
		Matched: map[string]ModelPrice{},
	}
	existing := map[string]ModelPrice{
		"requested":   {Prompt: 1, Source: SyncSourceModelsDev},
		"unrequested": {Prompt: 2, Source: SyncSourceModelsDev},
	}
	_, preserved := preserveFailedSourcePrices(selection, existing, []SyncSourceResult{
		{Source: SyncSourceModelsDev, Error: "offline"},
	}, []string{" requested "})
	if len(preserved) != 1 || preserved[0] != "requested" {
		t.Fatalf("preserved prices = %#v, want requested model only", preserved)
	}
}

func TestSelectModelPricesIncludesResolvedAndProviderVariants(t *testing.T) {
	remote := map[string]ModelPrice{
		"anthropic/claude-sonnet-4-5": {
			Prompt:        3,
			Completion:    15,
			Cache:         0.3,
			Source:        SyncSource,
			SourceModelID: "anthropic/claude-sonnet-4-5",
		},
		"openai/GPT-4.1": {
			Prompt:        2,
			Completion:    8,
			Source:        SyncSource,
			SourceModelID: "openai/GPT-4.1",
		},
	}

	selection := selectModelPrices(remote, []string{"claude-sonnet-4-5", "gpt-4.1"})

	if len(selection.Prices) != 2 {
		t.Fatalf("selected prices = %#v", selection.Prices)
	}
	if selection.Prices["claude-sonnet-4-5"].SourceModelID != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("claude source = %#v", selection.Prices["claude-sonnet-4-5"])
	}
	if selection.Prices["gpt-4.1"].SourceModelID != "openai/GPT-4.1" {
		t.Fatalf("gpt source = %#v", selection.Prices["gpt-4.1"])
	}
	if len(selection.Candidates) != 0 || len(selection.Unmatched) != 0 {
		t.Fatalf("unexpected candidates/unmatched = %#v %#v", selection.Candidates, selection.Unmatched)
	}
}

func TestSelectModelPricesTreatsAdvancedPricingDifferencesAsAmbiguous(t *testing.T) {
	prices := map[string]ModelPrice{
		"provider-a/shared": {
			Prompt:               1,
			Completion:           2,
			PromptConfigured:     true,
			CompletionConfigured: true,
			Source:               SyncSourceModelsDev,
			SourceModelID:        "provider-a/shared",
			RawJSON:              `{"cost":{"input":1,"output":2,"tiers":[{"input":2,"output":4,"tier":{"type":"context","size":200000}}]}}`,
		},
		"provider-b/shared": {
			Prompt:               1,
			Completion:           2,
			PromptConfigured:     true,
			CompletionConfigured: true,
			Source:               SyncSourceModelsDev,
			SourceModelID:        "provider-b/shared",
			RawJSON:              `{"cost":{"input":1,"output":2}}`,
		},
	}

	selection := selectModelPrices(prices, []string{"shared"})
	if len(selection.Prices) != 0 || len(selection.Candidates) != 1 ||
		!hasCandidate(selection, "shared", "provider-a/shared") ||
		!hasCandidate(selection, "shared", "provider-b/shared") {
		t.Fatalf("advanced price conflict = %#v", selection)
	}
}

func closePrice(left float64, right float64) bool {
	if left > right {
		return left-right < 0.0000001
	}
	return right-left < 0.0000001
}

func collectionFromFetchedSource(fetched fetchedModelPriceSource) modelPriceCollection {
	collection := modelPriceCollection{Metadata: fetched.Metadata}
	for _, key := range sortedPriceKeys(fetched.Prices) {
		collection.Entries = append(collection.Entries, modelPriceSourceEntry{
			Key:   key,
			Price: fetched.Prices[key],
		})
	}
	return collection
}

func hasCandidate(selection priceSelectionResult, model string, sourceModelID string) bool {
	for _, set := range selection.Candidates {
		if set.Model != model {
			continue
		}
		for _, candidate := range set.Candidates {
			if candidate.SourceModelID == sourceModelID {
				return true
			}
		}
	}
	return false
}
