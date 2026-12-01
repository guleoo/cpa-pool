package apptest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func pricingModePointer[T any](v T) *T { return &v }

func TestPricingModesStrictThresholdIncludesCacheAndLongOverridesFast(t *testing.T) {
	provider, model := "openai", "mode-test"
	base := ModelPrice{Provider: provider, Model: model, InputUSDPerMillion: 2, OutputUSDPerMillion: 4, CacheReadUSDPerMillion: 1,
		LongContextThresholdTokens: pricingModePointer(100000), LongContextInputUSDPerMillion: pricingModePointer(6.0), LongContextOutputUSDPerMillion: pricingModePointer(12.0), LongContextCacheReadUSDPerMillion: pricingModePointer(3.0),
		FastEnabled: true, FastInputUSDPerMillion: pricingModePointer(10.0), FastOutputUSDPerMillion: pricingModePointer(20.0), FastCacheReadUSDPerMillion: pricingModePointer(5.0)}
	for _, tc := range []struct {
		name, tier, mode string
		input            int
		disable          bool
		cost             float64
	}{
		{"equal threshold priority", "priority", "fast", 100000, false, 0.8},
		{"above threshold priority", "priority", "long_context", 100001, false, 0.480006},
		{"above threshold fast", "fast", "long_context", 100001, false, 0.480006},
		{"equal threshold standard", "default", "standard", 100000, false, 0.16},
		{"fast disabled", "priority", "standard", 100000, true, 0.16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			price := base
			price.FastEnabled = !tc.disable
			r := UsageRecord{Provider: &provider, Model: &model, ServiceTier: &tc.tier, InputTokens: tc.input, CachedTokens: 80000, OutputTokens: 10000, TotalTokens: tc.input + 10000}
			_, mode := effectiveModelPrice(price, r)
			amount, unpriced := recordCost(r, map[[2]string]ModelPrice{priceKey(provider, model): price})
			if mode != tc.mode || unpriced || math.Abs(amount-tc.cost) > 1e-10 {
				t.Fatalf("mode=%s cost=%v unpriced=%v, want%s/%v", mode, amount, unpriced, tc.mode, tc.cost)
			}
		})
	}
	// Claude input excludes caches in telemetry; its normalized input includes
	// both cache read and creation, and determines the same strict threshold.
	provider = "claude"
	r := UsageRecord{Provider: &provider, InputTokens: 60000, CacheReadTokens: 30000, CacheCreationTokens: 10001}
	if _, mode := effectiveModelPrice(base, r); mode != "long_context" {
		t.Fatalf("Claude cache-inclusive threshold mode=%s", mode)
	}
	// Historical billing flags are audit evidence, never a replacement for the
	// configured threshold evaluated against the current request's input.
	r = UsageRecord{InputTokens: 1, RawJSON: `{"long_context_billing_applied":true}`}
	if _, mode := effectiveModelPrice(base, r); mode != "standard" {
		t.Fatalf("historical long flag forced mode=%s", mode)
	}
}

func TestPricingModesInheritEachNullableRateAndKeepZeroFree(t *testing.T) {
	base := ModelPrice{InputUSDPerMillion: 2, OutputUSDPerMillion: 4, CacheReadUSDPerMillion: 1, CacheCreationUSDPerMillion: 3,
		LongContextThresholdTokens: pricingModePointer(100), FastEnabled: true,
		LongContextOutputUSDPerMillion: pricingModePointer(0.0), LongContextCacheCreationUSDPerMillion: pricingModePointer(7.0),
		FastInputUSDPerMillion: pricingModePointer(20.0), FastOutputUSDPerMillion: pricingModePointer(40.0), FastCacheReadUSDPerMillion: pricingModePointer(0.0)}
	tier := "priority"
	price, mode := effectiveModelPrice(base, UsageRecord{InputTokens: 101, ServiceTier: &tier})
	if mode != "long_context" || price.InputUSDPerMillion != 2 || price.OutputUSDPerMillion != 0 || price.CacheReadUSDPerMillion != 1 || price.CacheCreationUSDPerMillion != 7 {
		t.Fatalf("long inheritance must use base, never fast: %+v mode=%s", price, mode)
	}
	price, mode = effectiveModelPrice(base, UsageRecord{InputTokens: 100, ServiceTier: &tier})
	if mode != "fast" || price.InputUSDPerMillion != 20 || price.OutputUSDPerMillion != 40 || price.CacheReadUSDPerMillion != 0 || price.CacheCreationUSDPerMillion != 3 {
		t.Fatalf("fast inheritance/zero: %+v mode=%s", price, mode)
	}
}

func TestPricingModesServiceTierUsesExecutorSemantics(t *testing.T) {
	for _, tc := range []struct{ name, raw, provider, auth, want string }{
		{"codex executor", `{"executor_type":"codex","request_service_tier":" PRIORITY ","response_service_tier":"default"}`, "openai", "", "priority"},
		{"codex provider", `{"request_service_tier":"fast","response_service_tier":"default"}`, "codex", "", "fast"},
		{"codex auth type", `{"auth_type":"codex","request_service_tier":"priority","response_service_tier":"auto"}`, "openai", "", "priority"},
		{"account label does not determine executor", `{"request_service_tier":"priority","response_service_tier":"auto"}`, "openai", "codex", "auto"},
		{"codex camel metadata", `{"authProviderSnapshot":"codex","requestServiceTier":"fast","responseServiceTier":"default"}`, "openai", "", "fast"},
		{"ordinary response wins", `{"request_service_tier":"priority","response_service_tier":"default"}`, "openai-compatible", "", "default"},
		{"legacy service fallback", `{"service_tier":" FAST "}`, "openai", "", "fast"},
		{"codex legacy before response", `{"executor_type":"codex","service_tier":"priority","response_service_tier":"default"}`, "openai", "", "priority"},
		{"ordinary service before request", `{"service_tier":"default","request_service_tier":"priority"}`, "openai", "", "default"},
		{"missing telemetry", `{}`, "openai", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := usageServiceTier(tc.raw, &tc.provider, &tc.auth)
			if (got == nil && tc.want != "") || (got != nil && *got != tc.want) {
				t.Fatalf("tier=%v, want%q", got, tc.want)
			}
		})
	}
}

func TestPricingModesPriceAPICRUDPreservesModesAndValidation(t *testing.T) {
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "admin"}, nil, nil)
	payload := map[string]any{"provider": "openai", "model": "modes-api", "input_usd_per_million": 2, "output_usd_per_million": 4, "cache_read_usd_per_million": 1, "cache_creation_usd_per_million": 3,
		"long_context_threshold_tokens": 100000, "fast_enabled": true,
		"long_context_input_usd_per_million": 6, "long_context_output_usd_per_million": 7, "long_context_cache_read_usd_per_million": 8, "long_context_cache_creation_usd_per_million": 9,
		"fast_input_usd_per_million": 10, "fast_output_usd_per_million": 11, "fast_cache_read_usd_per_million": 12, "fast_cache_creation_usd_per_million": 13}
	var created ModelPrice
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/model-prices", payload, cookies, &created)
	if created.LongContextThresholdTokens == nil || *created.LongContextThresholdTokens != 100000 || !created.FastEnabled {
		t.Fatalf("created modes=%+v", created)
	}
	fields := []*float64{created.LongContextInputUSDPerMillion, created.LongContextOutputUSDPerMillion, created.LongContextCacheReadUSDPerMillion, created.LongContextCacheCreationUSDPerMillion, created.FastInputUSDPerMillion, created.FastOutputUSDPerMillion, created.FastCacheReadUSDPerMillion, created.FastCacheCreationUSDPerMillion}
	for i, v := range fields {
		if v == nil || *v != float64(6+i) {
			t.Fatalf("rate %d=%v, want%d", i, v, 6+i)
		}
	}
	var listed []ModelPrice
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/model-prices", nil, cookies, &listed)
	if len(listed) != 1 || !reflect.DeepEqual(listed[0], created) {
		t.Fatalf("list differs from creation: %+v", listed)
	}
	payload["long_context_threshold_tokens"], payload["fast_enabled"] = nil, false
	payload["long_context_input_usd_per_million"], payload["fast_output_usd_per_million"] = nil, 0
	var updated ModelPrice
	requestJSONForPricingTest(t, handler, http.MethodPut, fmt.Sprintf("/api/model-prices/%d", created.ID), payload, cookies, &updated)
	if updated.LongContextThresholdTokens != nil || updated.FastEnabled || updated.LongContextInputUSDPerMillion != nil || updated.FastOutputUSDPerMillion == nil || *updated.FastOutputUSDPerMillion != 0 {
		t.Fatalf("nullable/disabled update=%+v", updated)
	}
	persisted, err := a.getPrice(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	// HTTP timestamps deliberately use the app's second-resolution format.
	// Compare the observable representation rather than SQL time precision.
	persistedJSON, _ := json.Marshal(apiJSONValue(persisted))
	updatedJSON, _ := json.Marshal(apiJSONValue(updated))
	if string(persistedJSON) != string(updatedJSON) {
		t.Fatalf("get price differs from update: %+v err=%v", persisted, err)
	}
	for _, threshold := range []int{0, -1} {
		_, err := a.createPrice(context.Background(), modelPricePayload{Provider: "openai", Model: "invalid", LongContextThresholdTokens: &threshold})
		requireAPIKeyErrorStatus(t, err, http.StatusUnprocessableEntity)
	}
	for _, v := range []float64{-1, math.Inf(1), math.NaN()} {
		_, err := a.createPrice(context.Background(), modelPricePayload{Provider: "openai", Model: "invalid", FastInputUSDPerMillion: &v})
		requireAPIKeyErrorStatus(t, err, http.StatusUnprocessableEntity)
	}
	if err := a.deletePrice(context.Background(), created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.getPrice(context.Background(), created.ID); err == nil {
		t.Fatal("deleted mode price remains")
	}
}

func TestPricingModesIngestionScanAndListExposeTierAndMode(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	price, err := a.createPrice(ctx, modelPricePayload{Provider: "openai", Model: "modes-ingest", InputUSDPerMillion: 1,
		LongContextThresholdTokens: pricingModePointer(1000), LongContextInputUSDPerMillion: pricingModePointer(5.0),
		FastEnabled: true, FastInputUSDPerMillion: pricingModePointer(3.0)})
	if err != nil {
		t.Fatal(err)
	}
	prices := map[[2]string]ModelPrice{priceKey(price.Provider, price.Model): price}
	for _, tc := range []struct {
		name, executor, tier, mode string
		input                      int
		cost                       float64
	}{
		{"codex request wins", "codex", "priority", "fast", 1000, 0.003},
		{"ordinary response wins", "openai", "default", "standard", 1000, 0.001},
		{"long overrides requested fast", "codex", "priority", "long_context", 1001, 0.005005},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"api_key": "sk-snapshot-one", "request_id": tc.name, "timestamp": "2026-11-17T12:00:00+08:00", "provider": "openai", "model": price.Model,
				"executor_type": tc.executor, "request_service_tier": "priority", "response_service_tier": "default", "input_tokens": tc.input, "total_tokens": tc.input})
			if err != nil {
				t.Fatal(err)
			}
			saved, created, err := a.saveUsageMessage(ctx, raw)
			if err != nil || !created {
				t.Fatalf("save created=%v err=%v", created, err)
			}
			record, err := a.getUsageRecord(ctx, saved.ID)
			if err != nil {
				t.Fatal(err)
			}
			if record.ServiceTier == nil || *record.ServiceTier != tc.tier {
				t.Fatalf("scanned tier=%v, want %s", record.ServiceTier, tc.tier)
			}
			encoded, err := json.Marshal(listItemFromRecord(record, nil, prices, usageRedactionOptions{}))
			if err != nil {
				t.Fatal(err)
			}
			var item struct {
				ServiceTier string  `json:"service_tier"`
				PricingMode string  `json:"pricing_mode"`
				Cost        float64 `json:"estimated_cost_usd"`
			}
			if err := json.Unmarshal(encoded, &item); err != nil {
				t.Fatal(err)
			}
			if item.ServiceTier != tc.tier || item.PricingMode != tc.mode || math.Abs(item.Cost-tc.cost) > 1e-10 {
				t.Fatalf("list item=%+v, want tier=%s mode=%s cost=%v", item, tc.tier, tc.mode, tc.cost)
			}
		})
	}
}

func TestPricingModesDetailRecomputesWhileChargesAndSnapshotsStayFrozen(t *testing.T) {
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	payload := modelPricePayload{Provider: "openai", Model: "modes-freeze", InputUSDPerMillion: 1, OutputUSDPerMillion: 2, CacheReadUSDPerMillion: 0.5}
	price, err := a.createPrice(ctx, payload)
	if err != nil {
		t.Fatal(err)
	}
	resKey := seedTestOpenAICompatResource(t, a, "openai")
	enabledPlan := true
	modePlan, err := a.createPlan(ctx, planSavePayload{
		PlanID:               "pricing-modes-plan",
		Name:                 "Pricing Modes Plan",
		Enabled:              &enabledPlan,
		ResourceKey:          resKey,
		ResourceSharePercent: 100,
		BudgetMode:           PlanBudgetFixed,
		WindowKey:            PlanWindowNone,
		BaselineUSD:          100,
		CycleMode:            PlanCycleFixedCycle,
		CycleDurationSeconds: 30 * 24 * 3600,
		AllocationMode:       PlanAllocationFixed,
		Members:              []planMemberInput{{UserID: 1, FixedBalanceUSD: 100}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var retained UsageRecord
	for i, at := range []string{"2026-11-09T12:00:00+08:00", "2026-11-17T12:00:00+08:00"} {
		raw, _ := json.Marshal(map[string]any{"api_key": "sk-snapshot-one", "request_id": fmt.Sprintf("modes-freeze-%d", i), "provider": "openai", "model": payload.Model, "timestamp": at, "input_tokens": 1000000, "cached_tokens": 250000, "output_tokens": 100000, "total_tokens": 1100000, "service_tier": "priority"})
		record, created, err := a.saveUsageMessage(ctx, raw)
		if err != nil || !created {
			t.Fatalf("save=%v err=%v", created, err)
		}
		if record.ServiceTier == nil || *record.ServiceTier != "priority" {
			t.Fatalf("tier not restored from RawJSON on SQL read: %+v", record)
		}
		if i == 1 {
			retained = record
		}
	}
	if err := a.archiveUsage(ctx, snapshotTestTime("2026-11-17T02:00:00+08:00")); err != nil {
		t.Fatal(err)
	}
	payload.FastEnabled = true
	payload.FastInputUSDPerMillion = pricingModePointer(10.0)
	payload.FastOutputUSDPerMillion = pricingModePointer(20.0)
	payload.FastCacheReadUSDPerMillion = pricingModePointer(5.0)
	if _, err := a.updatePrice(ctx, price.ID, payload); err != nil {
		t.Fatal(err)
	}
	prices, err := a.priceMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cost, unpriced := recordCost(retained, prices); unpriced || cost != 10.75 {
		t.Fatalf("retained detail not recalculated: %v %v", cost, unpriced)
	}
	snapshots, err := a.snapshotUsageRecords(ctx, UsageFilters{})
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("snapshots=%+v err=%v", snapshots, err)
	}
	if cost, unpriced := recordCost(snapshots[0], prices); unpriced || cost != 1.075 {
		t.Fatalf("historical snapshot repriced=%v %v", cost, unpriced)
	}
	var amount, used float64
	if err := a.db.QueryRow(`SELECT amount_usd FROM plan_charges WHERE dedupe_key=?`, retained.DedupeKey).Scan(&amount); err != nil || amount != 1.075 {
		t.Fatalf("posted detail charge changed=%v err=%v", amount, err)
	}
	if err := a.db.QueryRow(`SELECT used_usd FROM plan_members WHERE plan_id=? AND user_id=1`, modePlan.ID).Scan(&used); err != nil || math.Abs(used-2.15) > 1e-6 {
		t.Fatalf("repricing changed plan used=%v err=%v", used, err)
	}
}

func TestPricingModesCodexUltrafastBuiltInScheduleAndOverride(t *testing.T) {
	beforeCutoff := time.Date(2027, time.March, 1, 7, 59, 59, 0, time.UTC)
	atCutoff := time.Date(2027, time.March, 1, 8, 0, 0, 0, time.UTC)
	tier := "ultrafast"
	provider := "codex"

	cases := []struct {
		name     string
		model    string
		at       time.Time
		override *float64
		wantMult float64
	}{
		{"gpt-6.2-sol before 2027-03-01 PT", "gpt-6.2-sol", beforeCutoff, nil, 3.0},
		{"gpt-6.2-sol at 2027-03-01 PT", "gpt-6.2-sol", atCutoff, nil, 6.0},
		{"gpt-6.2-sol effort suffix before cutoff", "gpt-6.2-sol-high", beforeCutoff, nil, 3.0},
		{"gpt-6.2-astra before cutoff", "gpt-6.2-astra", beforeCutoff, nil, 3.0},
		{"gpt-6.2-astra after cutoff", "gpt-6.2-astra", atCutoff, nil, 6.0},
		{"gpt-6-astra always 6x", "gpt-6-astra", beforeCutoff, nil, 6.0},
		{"gpt-6.1-sol always 6x", "gpt-6.1-sol", beforeCutoff, nil, 6.0},
		{"other model defaults 2x", "gpt-5.6-sol", beforeCutoff, nil, 2.0},
		{"explicit override wins before cutoff", "gpt-6.2-sol", beforeCutoff, pricingModePointer(8.0), 8.0},
		{"explicit override stays fixed after cutoff", "gpt-6.2-sol", atCutoff, pricingModePointer(4.0), 4.0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model := tc.model
			base := ModelPrice{
				Provider:                 "openai",
				Model:                    model,
				InputUSDPerMillion:       2,
				OutputUSDPerMillion:      10,
				CacheReadUSDPerMillion:   0.1,
				FastEnabled:              true,
				FastInputUSDPerMillion:   pricingModePointer(99.0),
				FastOutputUSDPerMillion:  pricingModePointer(99.0),
				UltrafastMultiplier:      tc.override,
			}
			r := UsageRecord{
				Timestamp:    tc.at,
				Provider:     &provider,
				Model:        &model,
				ServiceTier:  &tier,
				InputTokens:  1_000_000,
				CachedTokens: 0,
				OutputTokens: 100_000,
				TotalTokens:  1_100_000,
			}
			eff, mode := effectiveModelPrice(base, r)
			if mode != "ultrafast" {
				t.Fatalf("mode = %q, want ultrafast", mode)
			}
			// Fast rates must never leak into ultrafast.
			if math.Abs(eff.InputUSDPerMillion-2*tc.wantMult) > 1e-9 || math.Abs(eff.OutputUSDPerMillion-10*tc.wantMult) > 1e-9 {
				t.Fatalf("effective rates = (%v, %v), want (%v, %v)", eff.InputUSDPerMillion, eff.OutputUSDPerMillion, 2*tc.wantMult, 10*tc.wantMult)
			}
			cost, unpriced := recordCost(r, map[[2]string]ModelPrice{priceKey("openai", model): base})
			wantCost := (2.0 + 1.0) * tc.wantMult
			if unpriced || math.Abs(cost-wantCost) > 1e-8 {
				t.Fatalf("cost = %v (unpriced=%v), want %v", cost, unpriced, wantCost)
			}
		})
	}

	// Verify API CRUD & validation for ultrafast_multiplier.
	t.Setenv("CPA_HELPER_NEXT_DATA_DIR", t.TempDir())
	a, err := NewWithOptions(context.Background(), NewOptions{Migrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	handler := a.Routes()
	cookies := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/setup", map[string]any{"username": "admin", "password": "test-password", "nickname": "admin"}, nil, nil)

	var created ModelPrice
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/model-prices", map[string]any{
		"provider":              "openai",
		"model":                 "gpt-6.2-sol",
		"input_usd_per_million": 2,
		"output_usd_per_million": 10,
		"ultrafast_multiplier":  8.0,
	}, cookies, &created)
	if created.UltrafastMultiplier == nil || *created.UltrafastMultiplier != 8.0 {
		t.Fatalf("created ultrafast_multiplier = %v, want 8.0", created.UltrafastMultiplier)
	}
	for _, bad := range []float64{0, -2, math.NaN(), math.Inf(1)} {
		_, err := a.createPrice(context.Background(), modelPricePayload{
			Provider:            "openai",
			Model:               "bad-uf",
			UltrafastMultiplier: &bad,
		})
		requireAPIKeyErrorStatus(t, err, http.StatusUnprocessableEntity)
	}
}
