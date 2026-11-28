package pricing

import (
	"context"
	"sync"

	"cpa-pool/backend/internal/app/core"
)

const ModelCatalogConcurrency = 4

type ModelCatalogListResult struct {
	Models []any
	Err    error
}

// FetchModelCatalogLists retains binding order, keeping per-key error and source semantics.
// Workers never access the shared database connection.
func (s *Service) FetchModelCatalogLists(ctx context.Context, cfg core.AppConfig, bindings []CatalogAPIKey) []ModelCatalogListResult {
	results := make([]ModelCatalogListResult, len(bindings))
	jobs := make(chan int, len(bindings))
	for i := range bindings {
		jobs <- i
	}
	close(jobs)
	var workers sync.WaitGroup
	for worker := 0; worker < min(ModelCatalogConcurrency, len(bindings)); worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				if err := ctx.Err(); err != nil {
					results[i].Err = err
					continue
				}
				results[i].Models, results[i].Err = s.deps.FetchAvailableModelItems(ctx, cfg, *bindings[i].APIKey)
			}
		}()
	}
	workers.Wait()
	return results
}
