package apptest

import (
	"context"
	"cpa-pool/backend/internal/pricecatalog"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func priceSyncTestApp(t *testing.T, models []string) (*App, *atomic.Bool) {
	t.Helper()
	empty := &atomic.Bool{}
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/api-keys":
			writeJSON(w, 200, map[string]any{"api-keys": []string{"native-unbound-key"}})
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer native-unbound-key" {
				t.Error("wrong native key")
			}
			data := []any{}
			if !empty.Load() {
				for _, id := range models {
					owner := "openai"
					if id == "protected" {
						owner = "codex"
					}
					data = append(data, map[string]any{"id": id, "owned_by": owner})
				}
			}
			writeJSON(w, 200, map[string]any{"data": data})
		default:
			http.NotFound(w, r)
		}
	})
	return a, empty
}
func sourceOptions(server *httptest.Server) []pricecatalog.Source {
	return []pricecatalog.Source{{Name: pricecatalog.SyncSourceModelsDev, URL: server.URL + "/modelsdev"}, {Name: pricecatalog.SyncSourceLiteLLM, URL: server.URL + "/litellm"}, {Name: pricecatalog.SyncSourceOpenRouter, URL: server.URL + "/openrouter"}}
}
func TestPriceSyncOnlyNativeAvailableModelsAndProtectsManualPrices(t *testing.T) {
	t.Parallel()
	a, empty := priceSyncTestApp(t, []string{"protected", "gpt-new", "fallback-model", "router-only"})
	ctx := context.Background()
	manual, err := a.createPrice(ctx, modelPricePayload{Provider: "openai", Model: "protected", InputUSDPerMillion: 99, OutputUSDPerMillion: 199})
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.createPrice(ctx, modelPricePayload{Provider: "openai", Model: "old-retired", InputUSDPerMillion: 88})
	if err != nil {
		t.Fatal(err)
	}
	a.db.Exec(`UPDATE model_prices SET source='litellm',auto_synced=1 WHERE id=?`, old.ID)
	if _, err := a.db.Exec(`INSERT INTO usage_snapshots(day,usage_username,api_key_hash,provider,model,endpoint,failed,api_key_description,requests,cost_usd,updated_at) VALUES('2020-01-01','','','openai','model','',0,'',1,123.456,'2020-01-02')`); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/modelsdev":
			w.Write([]byte(`{"openai":{"models":{"protected":{"cost":{"input":1,"output":2}},"gpt-new":{"cost":{"input":1.25,"output":10,"cache_read":0.125,"tiers":[{"tier":{"type":"context","size":272000},"input":0,"output":20}]},"experimental":{"modes":{"fast":{"cost":{"input":5,"output":30,"cache_read":0}}}}},"unavailable-model":{"cost":{"input":1,"output":2}}}}}`))
		case "/litellm":
			w.Write([]byte(`{"fallback-model":{"litellm_provider":"openai","input_cost_per_token":0.000001,"output_cost_per_token":0.000002}}`))
		case "/openrouter":
			w.Write([]byte(`{"data":[{"id":"openai/router-only","pricing":{"prompt":"0.000003","completion":"0.000004"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	result, err := a.syncCurrentModelPrices(ctx, sourceOptions(server))
	if err != nil {
		t.Fatal(err)
	}
	if result["imported"] != 3 || result["skipped_manual"] != 1 || calls.Load() != 3 {
		t.Fatalf("sync result=%+v calls=%d", result, calls.Load())
	}
	retained, err := a.getPrice(ctx, manual.ID)
	if err != nil || retained.Source != "manual" || retained.InputUSDPerMillion != 99 || retained.SourceModel != nil {
		t.Fatalf("manual modified %+v %v", retained, err)
	}
	var count int
	a.db.QueryRow(`SELECT count(*) FROM model_prices WHERE model IN ('unavailable-model','protected') AND provider<>'openai' OR model='unavailable-model'`).Scan(&count)
	if count != 0 {
		t.Fatal("scope widened or manual price bypassed with another provider")
	}
	prices, err := a.listPrices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var synced ModelPrice
	for _, p := range prices {
		if p.Model == "gpt-new" {
			synced = p
		}
	}
	if synced.Source != "models.dev" || synced.SourceModel == nil || *synced.SourceModel != "openai/gpt-new" || synced.InputUSDPerMillion != 1.25 {
		t.Fatalf("wrong source/units %+v", synced)
	}
	if synced.LongContextThresholdTokens == nil || *synced.LongContextThresholdTokens != 272000 || synced.LongContextInputUSDPerMillion == nil || *synced.LongContextInputUSDPerMillion != 0 || synced.LongContextCacheReadUSDPerMillion != nil || !synced.FastEnabled || synced.FastCacheReadUSDPerMillion == nil || *synced.FastCacheReadUSDPerMillion != 0 {
		t.Fatalf("mode semantics lost %+v", synced)
	}
	if _, err := a.getPrice(ctx, old.ID); err != nil {
		t.Fatal("unavailable old automatic price deleted")
	}
	var snapRequests int
	var snapCost float64
	a.db.QueryRow(`SELECT requests, cost_usd FROM usage_snapshots`).Scan(&snapRequests, &snapCost)
	if snapRequests != 1 || snapCost != 123.456 {
		t.Fatalf("frozen snapshot modified: %d/%v", snapRequests, snapCost)
	}
	empty.Store(true)
	before := calls.Load()
	if _, err := a.syncCurrentModelPrices(ctx, sourceOptions(server)); err == nil {
		t.Fatal("empty CPA list accepted")
	}
	if calls.Load() != before {
		t.Fatal("empty list downloaded the full catalog")
	}
}

func TestPriceSyncPreferredFailurePreservesExistingPrice(t *testing.T) {
	t.Parallel()
	a, _ := priceSyncTestApp(t, []string{"priced"})
	ctx := context.Background()
	p, err := a.createPrice(ctx, modelPricePayload{Provider: "openai", Model: "priced", InputUSDPerMillion: 77})
	if err != nil {
		t.Fatal(err)
	}
	a.db.Exec(`UPDATE model_prices SET source='models.dev',auto_synced=1 WHERE id=?`, p.ID)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/modelsdev" {
			http.Error(w, "down", 503)
			return
		}
		w.Write([]byte(`{"priced":{"litellm_provider":"openai","input_cost_per_token":0.000001}}`))
	}))
	defer server.Close()
	sources := sourceOptions(server)[:2]
	result, err := a.syncCurrentModelPrices(ctx, sources)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := a.getPrice(ctx, p.ID)
	if after.Source != "models.dev" || after.InputUSDPerMillion != 77 || result["imported"] != 0 {
		t.Fatalf("preferred price downgraded %+v result %+v", after, result)
	}
}

func TestPriceSyncRechecksManualPriceAfterDownload(t *testing.T) {
	t.Parallel()
	a, _ := priceSyncTestApp(t, []string{"new-model"})
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.Write([]byte(`{"openai":{"models":{"new-model":{"cost":{"input":1,"output":2}}}}}`))
	}))
	defer server.Close()
	done := make(chan error, 1)
	go func() { _, e := a.syncCurrentModelPrices(ctx, sourceOptions(server)[:1]); done <- e }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("fetch not started")
	}
	p, err := a.createPrice(ctx, modelPricePayload{Provider: "openai", Model: "new-model", InputUSDPerMillion: 55})
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, _ := a.getPrice(ctx, p.ID)
	if got.Source != "manual" || got.InputUSDPerMillion != 55 {
		t.Fatal("concurrent manual edit overwritten")
	}
}

func TestPriceSyncRejectsUnrepresentableModesAndIsAtomic(t *testing.T) {
	t.Parallel()
	a, _ := priceSyncTestApp(t, []string{"many-contexts"})
	ctx := context.Background()
	item := ModelPriceCatalogItem{ID: "many-contexts", SuggestedProvider: "openai"}
	price := pricecatalog.ModelPrice{Source: "models.dev", SourceModelID: "openai/many-contexts", Prompt: 1, ContextTiers: []pricecatalog.ModelPriceContextTier{{ThresholdTokens: 100, Prompt: 2, PromptConfigured: true}, {ThresholdTokens: 200, Prompt: 3, PromptConfigured: true}}}
	result, err := a.applySyncedModelPrices(ctx, []ModelPriceCatalogItem{item}, pricecatalog.Result{Prices: map[string]pricecatalog.ModelPrice{item.ID: price}})
	if err != nil {
		t.Fatal(err)
	}
	if result["imported"] != 0 || len(result["unsupported"].([]modelPriceSyncUnsupported)) != 1 {
		t.Fatal(result)
	}
	result, err = a.applySyncedModelPrices(ctx, []ModelPriceCatalogItem{item}, pricecatalog.Result{Prices: map[string]pricecatalog.ModelPrice{}, Candidates: []pricecatalog.SyncCandidateSet{{Model: item.ID, Candidates: []pricecatalog.SyncCandidate{{SourceModelID: "openai/many-contexts", Price: price}}}}})
	if err != nil || len(result["unsupported"].([]modelPriceSyncUnsupported)) != 1 || len(result["candidates"].([]modelPriceSyncCandidateSet)) != 0 {
		t.Fatalf("candidate conversion error hidden: %+v %v", result, err)
	}
	if _, err := a.db.Exec(`CREATE TRIGGER reject_sync BEFORE INSERT ON model_prices WHEN NEW.model='z' BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	prices := map[string]pricecatalog.ModelPrice{"a": {Source: "models.dev", SourceModelID: "openai/a", Prompt: 1}, "z": {Source: "models.dev", SourceModelID: "openai/z", Prompt: 2}}
	if _, err := a.applySyncedModelPrices(ctx, []ModelPriceCatalogItem{{ID: "a", SuggestedProvider: "openai"}, {ID: "z", SuggestedProvider: "openai"}}, pricecatalog.Result{Prices: prices}); err == nil {
		t.Fatal("injected write succeeded")
	}
	var count int
	a.db.QueryRow(`SELECT count(*) FROM model_prices WHERE model IN ('a','z')`).Scan(&count)
	if count != 0 {
		t.Fatal("partial sync committed")
	}
}

func TestPriceSyncRouteOnlyAllowsAdmin(t *testing.T) {
	t.Parallel()
	a, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"api-keys": []string{}})
	})
	_ = a
	if got := credentialRecorder(handler, "/api/model-prices/sync", nil, nil); got.Code != http.StatusUnauthorized {
		t.Fatal(got.Code)
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "member", "nickname": "Member", "password": "test-password", "is_admin": false}, cookies, nil)
	member := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "member", "password": "test-password"}, nil, nil)
	if got := credentialRecorder(handler, "/api/model-prices/sync", nil, member); got.Code != http.StatusForbidden {
		t.Fatal(got.Code)
	}
	got := credentialRecorder(handler, "/api/model-prices/sync", nil, cookies)
	if got.Code != http.StatusUnprocessableEntity || !strings.Contains(got.Body.String(), "CPA") {
		var body any
		json.Unmarshal(got.Body.Bytes(), &body)
		t.Fatalf("empty inventory response %d %+v", got.Code, body)
	}
}

func TestPriceSyncKeepsCPABillingIdentityAcrossCatalogProviders(t *testing.T) {
	t.Parallel()
	for _, source := range []string{pricecatalog.SyncSourceModelsDev, pricecatalog.SyncSourceLiteLLM, pricecatalog.SyncSourceOpenRouter} {
		t.Run(source, func(t *testing.T) {
			a, _ := priceSyncTestApp(t, []string{"gpt-custom"})
			item := ModelPriceCatalogItem{ID: "gpt-custom", SuggestedProvider: "openai"}
			candidate := pricecatalog.ModelPrice{Source: source, SourceModelID: "reseller/gpt-custom", RawJSON: `{"litellm_provider":"reseller"}`, Prompt: 2, Completion: 3}
			if _, err := a.applySyncedModelPrices(context.Background(), []ModelPriceCatalogItem{item}, pricecatalog.Result{Prices: map[string]pricecatalog.ModelPrice{"gpt-custom": candidate}}); err != nil {
				t.Fatal(err)
			}
			prices, err := a.listPrices(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(prices) != 1 || prices[0].Provider != "openai" || prices[0].SourceModel == nil || *prices[0].SourceModel != "reseller/gpt-custom" {
				t.Fatalf("incorrect identity/provenance: %+v", prices)
			}
			provider, model := "openai", "gpt-custom"
			amount, missing := recordCost(UsageRecord{Provider: &provider, Model: &model, InputTokens: 1000000}, pricesByKey(prices))
			if missing || amount != 2 {
				t.Fatalf("synced price not used for billing: %v %v", amount, missing)
			}
		})
	}
}
