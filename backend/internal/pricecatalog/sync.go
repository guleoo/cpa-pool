package pricecatalog

import (
	"context"
	"errors"
	"net/http"
	"time"
)

type Source struct {
	Name string
	URL  string
}
type Options struct {
	Sources []Source
	Client  *http.Client
	Timeout time.Duration
}
type Result struct {
	Source        string
	Sources       []string
	Skipped       int
	SourceResults []SyncSourceResult
	Prices        map[string]ModelPrice
	Matched       map[string]ModelPrice
	Candidates    []SyncCandidateSet
	Unmatched     []string
	Preserved     []string
}

var modelsDevCache modelsDevPriceCache

// Fetch requires an explicit nonempty target scope. An empty CPA inventory must
// never be interpreted as a request to import the complete public catalog.
func Fetch(ctx context.Context, models []string, existing map[string]ModelPrice, options Options) (Result, error) {
	models = normalizedRequestedModels(models)
	if len(models) == 0 {
		return Result{}, errors.New("no available CPA models to synchronize")
	}
	sources := options.Sources
	if sources == nil {
		sources = []Source{
			{SyncSourceModelsDev, "https://models.dev/catalog.json"},
			{SyncSourceLiteLLM, "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"},
			{SyncSourceOpenRouter, "https://openrouter.ai/api/v1/models"},
		}
	}
	chain := make([]priceSyncSource, 0, len(sources))
	for _, source := range sources {
		var fetch fetchModelPricesFunc
		switch source.Name {
		case SyncSourceModelsDev:
			fetch = modelsDevCache.fetchSource
		case SyncSourceLiteLLM:
			fetch = wrapModelPriceMapFetcher(fetchLiteLLMModelPrices)
		case SyncSourceOpenRouter:
			fetch = wrapModelPriceMapFetcher(fetchOpenRouterModelPrices)
		default:
			return Result{}, errors.New("unsupported price sync source")
		}
		url := source.URL
		chain = append(chain, priceSyncSource{Source: source.Name, URL: &url, Fetch: fetch})
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultSyncSourceTimeout
	}
	collection, skipped, used, statuses, err := fetchAllModelPrices(ctx, options.Client, models, chain, timeout)
	if err != nil {
		return Result{}, err
	}
	selection := selectModelPriceCollection(collection, models)
	selection, preserved := preserveFailedSourcePrices(selection, existing, statuses, models)
	selection = filterSelectionFeedback(selection, existing)
	return Result{Source: syncResultSource(used), Sources: used, Skipped: skipped, SourceResults: statuses, Prices: selection.Prices, Matched: selection.Matched, Candidates: selection.Candidates, Unmatched: selection.Unmatched, Preserved: preserved}, nil
}

// Preserve protects a newly saved preferred-source price if sync observations
// were gathered before another request committed that price.
func (r Result) Preserve(existing map[string]ModelPrice, models []string) Result {
	selection := priceSelectionResult{Prices: r.Prices, Matched: r.Matched, Candidates: r.Candidates, Unmatched: r.Unmatched}
	selection, preserved := preserveFailedSourcePrices(selection, existing, r.SourceResults, models)
	r.Prices, r.Matched, r.Candidates, r.Unmatched = selection.Prices, selection.Matched, selection.Candidates, selection.Unmatched
	r.Preserved = append(r.Preserved, preserved...)
	return r
}
