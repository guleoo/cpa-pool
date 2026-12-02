package apptest

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestCredentialUsageAggregateMatchesRecordCosts(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	ctx := context.Background()
	threshold := 200
	zero, longOut, fastIn := 0.0, 6.25, 3.125
	base := ModelPrice{InputUSDPerMillion: .005, OutputUSDPerMillion: 1.25, CacheReadUSDPerMillion: .125, CacheCreationUSDPerMillion: .625, FastEnabled: true, LongContextThresholdTokens: &threshold, LongContextInputUSDPerMillion: &zero, LongContextOutputUSDPerMillion: &longOut, FastInputUSDPerMillion: &fastIn, FastCacheReadUSDPerMillion: &zero}
	prices := map[[2]string]ModelPrice{}
	for _, provider := range []string{"openai", "anthropic", "codex"} {
		p := base
		if provider == "codex" {
			p.InputUSDPerMillion = 2.75 // Explicit Codex price overrides OpenAI fallback.
		}
		prices[priceKey(provider, "priced")] = p
		p.FastEnabled = false
		prices[priceKey(provider, "no-fast")] = p
		prices[priceKey(provider, "half")] = ModelPrice{InputUSDPerMillion: .005}
		prices[priceKey(provider, "below-half")] = ModelPrice{InputUSDPerMillion: .0049999999}
		prices[priceKey(provider, "free")] = ModelPrice{FastEnabled: true, FastInputUSDPerMillion: &zero}
	}
	priceRNG := rand.New(rand.NewSource(918))
	for n := 0; n < 40; n++ {
		for _, provider := range []string{"openai", "anthropic", "codex"} {
			p := base
			p.InputUSDPerMillion = priceRNG.Float64() * 25
			p.OutputUSDPerMillion = priceRNG.Float64() * 125
			p.CacheReadUSDPerMillion = priceRNG.Float64()
			p.CacheCreationUSDPerMillion = priceRNG.Float64() * 5
			prices[priceKey(provider, fmt.Sprintf("random-%d", n))] = p
		}
	}
	newItems := func() []credentialItem {
		return []credentialItem{
			{Name: "one.json", AuthIndex: "one", Provider: "codex", Account: "one@example.test"},
			{Name: "two.json", AuthIndex: "two", Provider: "claude", Account: "two@example.test"},
		}
	}
	expected := newItems()
	matcher := newCredentialUsageMatcher(expected)
	reference := newCredentialUsageAccumulator(expected)
	coverage := credentialUsageCoverage{}
	baseTime := time.Now().Add(-time.Hour)
	rng := rand.New(rand.NewSource(218))
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	statement, err := tx.Prepare(`INSERT INTO usage_records(created_at,timestamp,provider,model,source,source_account,auth,auth_index,failed,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,dedupe_key,service_tier) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	models := []string{"priced", "priced", "no-fast", "missing", "half", "below-half", "free"}
	for i := 0; i < 2048; i++ {
		provider, index, source := "openai", "one", "one@example.test"
		if i%4 == 1 {
			provider = "codex"
		} else if i%4 > 1 {
			provider, index, source = "claude", "two", "two@example.test"
			if i%4 == 3 {
				provider = "anthropic"
			}
		}
		model := models[i%len(models)]
		if i%3 == 0 {
			model = fmt.Sprintf("random-%d", i%40)
		}
		if i%13 == 0 {
			provider = "\t\n\u3000" + provider + "\u3000\r"
			model = "\u3000\t" + model + "\n\u3000"
		}
		metadata := map[string]any{}
		switch i % 8 {
		case 0:
			metadata["service_tier"] = " priority "
		case 1:
			metadata["request_service_tier"], metadata["response_service_tier"] = "fast", "default"
		case 2:
			metadata["requestServiceTier"], metadata["responseServiceTier"], metadata["executorType"] = "default", "priority", "codex"
		case 3:
			metadata["request_service_tier"], metadata["service_tier"], metadata["response_service_tier"] = 5, "\t FAST\n", "default"
		case 4:
			metadata["service_tier"], metadata["serviceTier"], metadata["responseServiceTier"] = "\u3000", "priority", "fast"
		case 5:
			metadata["authProviderSnapshot"], metadata["response_service_tier"], metadata["request_service_tier"] = "CODEX", "fast", "default"
		}
		encoded, _ := json.Marshal(metadata)
		r := UsageRecord{Provider: &provider, Model: &model, Source: &source, AuthIndex: &index, Timestamp: baseTime.Add(time.Duration(i) * time.Millisecond), Failed: i%5 == 0, InputTokens: rng.Intn(400) - 10, OutputTokens: rng.Intn(150) - 10, CachedTokens: rng.Intn(450) - 10, CacheReadTokens: rng.Intn(250) - 10, CacheCreationTokens: rng.Intn(40) - 10, ReasoningTokens: rng.Intn(50) - 10, TotalTokens: rng.Intn(700) - 10, RawJSON: string(encoded)}
		if model == "half" || model == "below-half" {
			r.InputTokens, r.CachedTokens = 1, 0 // Eight-place per-request rounding boundary.
		}
		if i%19 == 0 {
			r.InputTokens = threshold // Strict threshold boundary; Claude includes its caches.
		}
		if i%23 == 0 {
			r.RawJSON = "invalid JSON"
		}
		if i%29 == 0 {
			index = "unknown" // Authoritative unknown index must never match email.
		}
		if i%31 == 0 {
			source = "conflict@example.test"
		}
		r.ServiceTier = usageServiceTier(r.RawJSON, r.Provider, nil)
		tierStr := ""
		if r.ServiceTier != nil {
			tierStr = *r.ServiceTier
		}
		if _, err = statement.Exec(dbTime(baseTime), dbTime(r.Timestamp), provider, model, source, nil, nil, index, r.Failed, r.InputTokens, r.OutputTokens, r.CachedTokens, r.CacheReadTokens, r.CacheCreationTokens, r.ReasoningTokens, r.TotalTokens, fmt.Sprint("perf-", i), tierStr); err != nil {
			t.Fatal(err)
		}
		at, uncertain := matcher.Match(observedCredentialIdentity(r))
		coverage.Incomplete = coverage.Incomplete || uncertain
		if at >= 0 {
			cost, missing := recordCost(r, prices)
			failed, unpriced := 0, 0
			if r.Failed {
				failed = 1
			}
			if missing {
				unpriced = 1
			}
			reference.Add(at, 1, failed, usageAggregateInputTokens(r), nonNegativeTokens(r.OutputTokens), nonNegativeTokens(r.CachedTokens), usageAggregateTotalTokens(r), cost, unpriced, r.Timestamp, r.Timestamp)
			expected[at].Stats.Recent = append([]bool{!r.Failed}, expected[at].Stats.Recent...)
			if len(expected[at].Stats.Recent) > 20 {
				expected[at].Stats.Recent = expected[at].Stats.Recent[:20]
			}
		}
	}
	statement.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	reference.Finish(&coverage)
	actual := newItems()
	totals := newCredentialUsageAccumulator(actual)
	gotCoverage := credentialUsageCoverage{}
	if err := a.accumulateCredentialDetails(ctx, actual, newCredentialUsageMatcher(actual), totals, &gotCoverage, prices); err != nil {
		t.Fatal(err)
	}
	totals.Finish(&gotCoverage)
	for i := range actual {
		if math.Abs(actual[i].Stats.Cost-expected[i].Stats.Cost) > 1e-10 {
			t.Fatalf("credential %d cost %.12f != reference %.12f", i, actual[i].Stats.Cost, expected[i].Stats.Cost)
		}
		actual[i].Stats.Cost = expected[i].Stats.Cost
		if !reflect.DeepEqual(actual[i].Stats, expected[i].Stats) {
			t.Fatalf("credential %d stats=%+v reference=%+v", i, actual[i].Stats, expected[i].Stats)
		}
	}
	if gotCoverage != coverage {
		t.Fatalf("coverage=%+v reference=%+v", gotCoverage, coverage)
	}
}

// Opt-in local-only comparison using the compact anonymized production fixture.
// No network or production access is performed by this test.
func TestCredentialUsagePerformanceFixture(t *testing.T) {
	t.Parallel()
	path := os.Getenv("CPA_CREDENTIAL_STATS_FIXTURE")
	if path == "" {
		t.Skip("set CPA_CREDENTIAL_STATS_FIXTURE to a compact anonymized .jsonl.gz")
	}
	a := newSnapshotTestApp(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	decoder := json.NewDecoder(z)
	tx, _ := a.db.Begin()
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO usage_records(created_at,timestamp,provider,model,source,auth_index,failed,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,dedupe_key,service_tier) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for decoder.More() {
		var row []any
		if err := decoder.Decode(&row); err != nil {
			t.Fatal(err)
		}
		providerStr, _ := row[1].(string)
		rawStr, _ := row[11].(string)
		tierStr := ""
		if tier := usageServiceTier(rawStr, &providerStr, nil); tier != nil {
			tierStr = *tier
		}
		args := []any{row[0], row[0], row[1], row[2], "fixture@example.test", "fixture", row[3]}
		args = append(args, row[4:11]...)
		args = append(args, fmt.Sprint("fixture-", count), tierStr)
		if _, err := stmt.Exec(args...); err != nil {
			t.Fatal(err)
		}
		count++
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	items := []credentialItem{{Name: "fixture.json", AuthIndex: "fixture", Provider: "codex", Account: "fixture@example.test"}}
	prices := map[[2]string]ModelPrice{}
	rows, _ := a.db.Query(`SELECT DISTINCT provider,model FROM usage_records`)
	for rows.Next() {
		var provider, model sql.NullString
		rows.Scan(&provider, &model)
		threshold := 272000
		prices[priceKey(provider.String, model.String)] = ModelPrice{InputUSDPerMillion: 1.25, OutputUSDPerMillion: 10, CacheReadUSDPerMillion: .125, LongContextThresholdTokens: &threshold, FastEnabled: true}
	}
	rows.Close()
	for _, aggregate := range []bool{false, true} {
		start := time.Now()
		matcher := newCredentialUsageMatcher(items)
		totals := newCredentialUsageAccumulator(items)
		coverage := credentialUsageCoverage{}
		if aggregate {
			err = a.accumulateCredentialDetails(context.Background(), items, matcher, totals, &coverage, prices)
		} else {
			where, args := matcher.DetailCandidatesSQL()
			rows, queryErr := a.db.Query(`SELECT CAST(timestamp AS TEXT),provider,model,source,source_account,auth,auth_index,failed,input_tokens,output_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,total_tokens,`+usagePricingProjectionSQL()+` FROM usage_records WHERE `+where+` ORDER BY timestamp DESC,id DESC`, args...)
			if queryErr != nil {
				t.Fatal(queryErr)
			}
			for rows.Next() {
				var r UsageRecord
				var stamp string
				var provider, model, source, account, auth, index sql.NullString
				if err := rows.Scan(&stamp, &provider, &model, &source, &account, &auth, &index, &r.Failed, &r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.ReasoningTokens, &r.TotalTokens, &r.RawJSON); err != nil {
					t.Fatal(err)
				}
				r.Provider, r.Model, r.Source, r.SourceAccount, r.Auth, r.AuthIndex = nullableString(provider), nullableString(model), nullableString(source), nullableString(account), nullableString(auth), nullableString(index)
				i, _ := matcher.Match(observedCredentialIdentity(r))
				if i < 0 {
					continue
				}
				r.Timestamp, _ = parseDBTime(stamp)
				r.ServiceTier = usageServiceTier(r.RawJSON, r.Provider, nil)
				cost, _ := recordCost(r, prices)
				totals.Add(i, 1, 0, usageAggregateInputTokens(r), nonNegativeTokens(r.OutputTokens), nonNegativeTokens(r.CachedTokens), usageAggregateTotalTokens(r), cost, 0, r.Timestamp, r.Timestamp)
			}
			err = rows.Err()
			rows.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("aggregate=%v rows=%d duration=%v requests=%d cost=%.8f", aggregate, count, time.Since(start), items[0].Stats.Requests, items[0].Stats.Cost)
	}
}

func TestCredentialUsageEmptyInventoryDoesNotRequirePriceTables(t *testing.T) {
	t.Parallel()
	a := legacyCredentialTotalsDB(t)
	if _, err := a.loadCredentialUsage(context.Background(), nil); err != nil {
		t.Fatalf("empty inventory unexpectedly queried live model prices: %v", err)
	}
}

func TestCredentialRecentUsesRetainedCountsAndSkipsArchiveOnlyCredentials(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	now := time.Now().Add(-time.Hour)
	for i := 0; i < 7; i++ {
		credentialTotalsMessage(t, a, fmt.Sprintf("short-recent-%d", i), "one", "one@example.test", "openai", now.Add(time.Duration(i)*time.Second), i%2 == 0)
	}
	items := []credentialItem{
		{Name: "one.json", Provider: "codex", AuthIndex: "one", Account: "one@example.test"},
		{Name: "archived.json", Provider: "codex", AuthIndex: "archived", Account: "archive@example.test"},
		{Name: "new.json", Provider: "codex", AuthIndex: "new", Account: "new@example.test"},
	}
	if _, err := a.db.Exec(`INSERT INTO credential_usage_snapshots(day,provider,auth_index,source_account,auth_label,source,requests,first_at,last_at) VALUES ('','codex','archived','','','',5,?,?)`, dbTime(now.Add(-24*time.Hour)), dbTime(now.Add(-23*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := a.loadCredentialUsage(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	if items[0].Stats.Requests != 7 || len(items[0].Stats.Recent) != 7 || items[0].Stats.Recent[0] || !items[0].Stats.Recent[1] || items[1].Stats.Requests != 5 || len(items[1].Stats.Recent) != 0 || items[2].Stats.Requests != 0 || len(items[2].Stats.Recent) != 0 {
		t.Fatalf("retained/archive/new credential statistics: %+v", items)
	}
	// No retained records means recent status is empty even if all lifetime
	// activity is archived; this path must not start an unbounded detail query.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.loadCredentialRecent(cancelled, items, newCredentialUsageMatcher(items), "1", nil, []int{0, 0, 0}); err != nil {
		t.Fatalf("empty retained status should not perform database I/O: %v", err)
	}
}
