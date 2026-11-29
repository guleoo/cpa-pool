package apptest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"cpa-pool/backend/internal/app/core"
)

func TestAvailableModelsIncludeLongContextAndFastPrices(t *testing.T) {
	t.Setenv("CPA_POOL_DATA_DIR", t.TempDir())
	ctx := context.Background()
	a, err := NewWithOptions(ctx, NewOptions{Migrate: true, StartBackground: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	cpa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer pricing-test-key" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"test-model","name":"Test Model","owned_by":"openai"}]}`)
	}))
	defer cpa.Close()

	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup",
		map[string]any{"username": "admin", "password": "test-password", "nickname": "Admin"}, nil, nil)
	requestJSONForPricingTest(t, handler, http.MethodPut, "/api/settings",
		map[string]any{"cliaproxy_url": cpa.URL, "management_key": "test-management-key"}, cookies, nil)
	seedQuotaTestAPIKey(t, a, 1, "pricing-test-key")
	seedQuotaTestPrice(t, a, "openai", "test-model", 1)
	_, err = a.db.Exec(`
		UPDATE model_prices SET long_context_threshold_tokens=200000,
			long_context_input_usd_per_million=3, long_context_cache_read_usd_per_million=0,
			fast_enabled=1, fast_output_usd_per_million=6
		WHERE provider='openai' AND model='test-model'
	`)
	if err != nil {
		t.Fatal(err)
	}
	var response core.AvailableModelsResponse
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/account/models", nil, cookies, &response)
	if len(response.Models) != 1 || response.Models[0].Price == nil {
		t.Fatalf("expected one priced model, got %+v", response.Models)
	}
	price := response.Models[0].Price
	if price.InputUSDPerMillion != 1 ||
		price.LongContextThresholdTokens == nil || *price.LongContextThresholdTokens != 200000 ||
		price.LongContextInputUSDPerMillion == nil || *price.LongContextInputUSDPerMillion != 3 ||
		price.LongContextCacheReadUSDPerMillion == nil || *price.LongContextCacheReadUSDPerMillion != 0 ||
		!price.FastEnabled || price.FastOutputUSDPerMillion == nil || *price.FastOutputUSDPerMillion != 6 ||
		price.FastInputUSDPerMillion != nil {
		t.Fatalf("unexpected model price: %+v", price)
	}
}
