package app

import (
	"context"
	"sync"
)

const modelCatalogConcurrency = 4

type modelCatalogListResult struct {
	Models []any
	Err    error
}

// Results retain binding order, keeping per-key error and source semantics.
// Workers never access the shared database connection.
func fetchModelCatalogLists(ctx context.Context, cfg AppConfig, bindings []modelCatalogAPIKey) []modelCatalogListResult {
	results := make([]modelCatalogListResult, len(bindings))
	jobs := make(chan int, len(bindings))
	for i := range bindings {
		jobs <- i
	}
	close(jobs)
	var workers sync.WaitGroup
	for worker := 0; worker < min(modelCatalogConcurrency, len(bindings)); worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				if err := ctx.Err(); err != nil {
					results[i].Err = err
					continue
				}
				results[i].Models, results[i].Err = fetchAvailableModelItems(ctx, cfg, *bindings[i].APIKey)
			}
		}()
	}
	workers.Wait()
	return results
}
