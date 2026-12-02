package credentials

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Keep the live scan bounded by credential identities rather than request count.
// Rates are captured from the same priceMap used by the normal recordCost path;
// archive totals are still read separately and retain their frozen prices.
func credentialUsagePricesJSON(prices map[[2]string]pricing.ModelPrice) ([]byte, error) {
	expanded := make(map[[2]string]pricing.ModelPrice, len(prices)*2)
	for key, price := range prices {
		expanded[key] = price
	}
	for key, price := range prices {
		alias := ""
		switch key[0] {
		case "openai":
			alias = "codex"
		case "anthropic":
			alias = "claude"
		}
		if alias != "" {
			key[0] = alias
			if _, exists := expanded[key]; !exists {
				expanded[key] = price
			}
		}
	}
	keys := make([][2]string, 0, len(expanded))
	for key := range expanded {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	beforeCutoff := pricing.UltrafastGPT62CutoffUTC.Add(-time.Second)
	afterCutoff := pricing.UltrafastGPT62CutoffUTC
	rows := make([][]any, 0, len(keys))
	for _, key := range keys {
		p := expanded[key]
		ufBefore := pricing.EffectiveUltrafastMultiplier(p, key[1], beforeCutoff)
		ufAfter := pricing.EffectiveUltrafastMultiplier(p, key[1], afterCutoff)
		rows = append(rows, []any{key[0], key[1], p.InputUSDPerMillion, p.OutputUSDPerMillion,
			p.CacheReadUSDPerMillion, p.CacheCreationUSDPerMillion, p.LongContextThresholdTokens,
			p.FastEnabled, p.LongContextInputUSDPerMillion, p.LongContextOutputUSDPerMillion,
			p.LongContextCacheReadUSDPerMillion, p.LongContextCacheCreationUSDPerMillion,
			p.FastInputUSDPerMillion, p.FastOutputUSDPerMillion, p.FastCacheReadUSDPerMillion,
			p.FastCacheCreationUSDPerMillion, ufBefore, ufAfter})
	}
	return json.Marshal(rows)
}

// Match usageServiceTier's nonempty string fields, Codex request-side priority,
// and all current camelCase aliases. Invalid JSON has no service tier.
func credentialUsageTierSQL() string {
	// strings.TrimSpace's Unicode whitespace set, shared by all tier/identity fields.
	space := "char(9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,8232,8233,8239,8287,12288)"
	read := func(names ...string) string {
		parts := make([]string, 0, len(names)+1)
		for _, name := range names {
			path := "'$." + name + "'"
			parts = append(parts, "CASE WHEN json_type(raw_json,"+path+")='text' THEN nullif(trim(json_extract(raw_json,"+path+"),"+space+"),'') END")
		}
		return "coalesce(" + strings.Join(append(parts, "''"), ",") + ")"
	}
	request := read("request_service_tier", "requestServiceTier")
	response := read("response_service_tier", "responseServiceTier")
	service := read("service_tier", "serviceTier")
	identity := "coalesce(u.provider,'')||' '||" + read("provider") + "||' '||" + read("executor_type", "executorType") + "||' '||" + read("auth_provider_snapshot", "authProviderSnapshot") + "||' '||" + read("auth_type", "authType")
	first := func(values ...string) string {
		for i := range values {
			values[i] = "nullif(" + values[i] + ",'')"
		}
		return "coalesce(" + strings.Join(append(values, "''"), ",") + ")"
	}
	return "CASE WHEN json_valid(raw_json) THEN lower(CASE WHEN instr(lower(" + identity + "),'codex')>0 THEN " + first(request, service, response) + " ELSE " + first(response, service, request) + " END) ELSE '' END"
}

func credentialUsageAggregateSQL(where string) string {
	names := []string{"provider", "model", "input_rate", "output_rate", "cache_rate", "creation_rate", "threshold", "fast_enabled", "long_input", "long_output", "long_cache", "long_creation", "fast_input", "fast_output", "fast_cache", "fast_creation", "uf_before", "uf_after"}
	columns := make([]string, len(names))
	for i, name := range names {
		columns[i] = fmt.Sprintf("json_extract(value,'$[%d]') AS %s", i, name)
	}
	trim := func(value string) string {
		return "trim(" + value + ",char(9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,8232,8233,8239,8287,12288))"
	}
	claude := "lower(" + trim("coalesce(u.provider,'')") + ") IN ('claude','anthropic')"
	input := "max(u.input_tokens,0)"
	read := "max(u.cache_read_tokens,0)"
	creation := "max(u.cache_creation_tokens,0)"
	aggregateInput := "CASE WHEN " + claude + " THEN " + input + "+" + read + "+" + creation + " ELSE " + input + " END"
	long := "p.threshold IS NOT NULL AND (" + aggregateInput + ")>p.threshold"
	// Use the materialized service_tier column directly (zero raw_json parsing).
	tier := "lower(coalesce(u.service_tier,''))"
	ufMult := fmt.Sprintf("CASE WHEN CAST(coalesce(strftime('%%s',timestamp),'0') AS INTEGER)<%d THEN uf_before ELSE uf_after END", pricing.UltrafastGPT62CutoffUnix)
	rates := make([]string, 0, 4)
	for _, field := range []string{"input", "output", "cache", "creation"} {
		baseOrLong := "CASE WHEN is_long THEN coalesce(long_" + field + "," + field + "_rate) ELSE " + field + "_rate END"
		rates = append(rates, "CASE WHEN tier IN ('ultrafast','ultra_fast','ultra-fast') THEN ("+baseOrLong+")*("+ufMult+") WHEN is_long THEN coalesce(long_"+field+","+field+"_rate) WHEN fast_enabled=1 AND tier IN ('fast','priority') THEN coalesce(fast_"+field+","+field+"_rate) ELSE "+field+"_rate END AS effective_"+field)
	}
	return `WITH prices AS MATERIALIZED (SELECT ` + strings.Join(columns, ",") + ` FROM json_each(?)),
 prepared AS MATERIALIZED (
 SELECT coalesce(u.provider,'') AS provider,coalesce(u.auth_index,'') AS auth_index,
 coalesce(u.source_account,'') AS source_account,coalesce(u.auth,'') AS auth,coalesce(u.source,'') AS source,
 u.timestamp,u.failed,` + input + ` AS input_tokens,max(u.output_tokens,0) AS output_tokens,
 max(u.cached_tokens,0) AS cached_tokens,` + read + ` AS cache_read_tokens,` + creation + ` AS cache_creation_tokens,
 max(u.reasoning_tokens,0) AS reasoning_tokens,max(u.total_tokens,0) AS total_tokens,
 ` + claude + ` AS is_claude,p.model IS NOT NULL AS priced,` + aggregateInput + ` AS aggregate_input,
 ` + long + ` AS is_long,` + tier + ` AS tier,
 p.input_rate,p.output_rate,p.cache_rate,p.creation_rate,p.fast_enabled,
 p.long_input,p.long_output,p.long_cache,p.long_creation,p.fast_input,p.fast_output,p.fast_cache,p.fast_creation,p.uf_before,p.uf_after
 FROM usage_records u LEFT JOIN prices p ON lower(` + trim("u.provider") + `)=p.provider AND lower(` + trim("u.model") + `)=p.model
 WHERE ` + where + `),
 rated AS (SELECT *,` + strings.Join(rates, ",") + ` FROM prepared),
 measured AS (
 SELECT *,CASE WHEN is_claude THEN aggregate_input+output_tokens+reasoning_tokens ELSE total_tokens END AS aggregate_total,
 CASE WHEN NOT priced THEN 0 WHEN is_claude THEN
 (input_tokens/1000000.0*effective_input + cache_read_tokens/1000000.0*effective_cache + cache_creation_tokens/1000000.0*effective_creation + output_tokens/1000000.0*effective_output)
 ELSE ((input_tokens-min(cached_tokens,input_tokens))/1000000.0*effective_input + min(cached_tokens,input_tokens)/1000000.0*effective_cache + output_tokens/1000000.0*effective_output) END AS amount
 FROM rated)
 SELECT provider,auth_index,source_account,auth,source,count(*),sum(CASE WHEN failed THEN 1 ELSE 0 END),
 sum(aggregate_input),sum(output_tokens),sum(cached_tokens),sum(aggregate_total),
 total(CAST(amount*100000000.0+0.5 AS INTEGER))/100000000.0,
 sum(CASE WHEN NOT priced AND aggregate_total>0 THEN 1 ELSE 0 END),min(timestamp),max(timestamp)
 FROM measured GROUP BY provider,auth_index,source_account,auth,source`
}

func (s *Service) accumulateCredentialDetails(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, totals *credentialUsageAccumulator, coverage *credentialUsageCoverage, prices map[[2]string]pricing.ModelPrice) error {
	return s.accumulateCredentialDetailsFiltered(ctx, items, matcher, totals, coverage, prices, "", nil, nil)
}

func (s *Service) accumulateCredentialDetailsFiltered(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, totals *credentialUsageAccumulator, coverage *credentialUsageCoverage, prices map[[2]string]pricing.ModelPrice, extraWhere string, extraArgs []any, snapshotRecent [][]credentialRecentEntry) error {
	where, args := matcher.detailCandidatesSQL()
	if where == "" {
		return nil
	}
	fullWhere := where
	fullArgs := args
	if extraWhere != "" {
		fullWhere = extraWhere + " AND " + where
		fullArgs = make([]any, 0, len(extraArgs)+len(args))
		fullArgs = append(fullArgs, extraArgs...)
		fullArgs = append(fullArgs, args...)
	}
	encoded, err := credentialUsagePricesJSON(prices)
	if err != nil {
		return err
	}
	detailCounts := make([]int, len(items))
	arguments := make([]any, 0, 1+len(fullArgs))
	arguments = append(arguments, string(encoded))
	arguments = append(arguments, fullArgs...)
	rows, err := s.rt.ReadConn().QueryContext(ctx, credentialUsageAggregateSQL(fullWhere), arguments...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var identity archivedCredentialIdentity
		var requests, failed, input, output, cached, tokens, unpriced int
		var cost float64
		var firstText, lastText string
		if err = rows.Scan(&identity.provider, &identity.index, &identity.account, &identity.auth, &identity.source, &requests, &failed, &input, &output, &cached, &tokens, &cost, &unpriced, &firstText, &lastText); err != nil {
			rows.Close()
			return err
		}
		i, uncertain := matcher.match(identity)
		coverage.Incomplete = coverage.Incomplete || uncertain
		if i < 0 {
			continue
		}
		first, firstOK := core.ParseDBTime(firstText)
		last, lastOK := core.ParseDBTime(lastText)
		if !firstOK || !lastOK {
			rows.Close()
			return fmt.Errorf("credential detail timestamp is invalid")
		}
		detailCounts[i] += requests
		totals.add(i, requests, failed, input, output, cached, tokens, cost, unpriced, first, last)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	return s.loadCredentialRecentMerged(ctx, items, matcher, fullWhere, fullArgs, detailCounts, snapshotRecent)
}

func (s *Service) loadCredentialRecent(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, where string, args []any, detailCounts []int) error {
	return s.loadCredentialRecentMerged(ctx, items, matcher, where, args, detailCounts, nil)
}

func (s *Service) loadCredentialRecentMerged(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, where string, args []any, detailCounts []int, snapshotRecent [][]credentialRecentEntry) error {
	remaining := 0
	for _, count := range detailCounts {
		if count > 0 {
			remaining++
		}
	}
	liveRecent := make([][]credentialRecentEntry, len(items))
	if remaining > 0 {
		rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT u.id,CAST(u.timestamp AS TEXT),u.provider,u.auth_index,u.source_account,u.auth,u.source,u.failed FROM usage_records u WHERE `+where+` ORDER BY u.timestamp DESC,u.id DESC`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int
			var ts string
			var provider, index, account, auth, source sql.NullString
			var failed bool
			if err := rows.Scan(&id, &ts, &provider, &index, &account, &auth, &source, &failed); err != nil {
				return err
			}
			i, _ := matcher.match(archivedCredentialIdentity{provider.String, index.String, account.String, auth.String, source.String})
			if i < 0 || len(liveRecent[i]) >= min(credentialRecentLimit, detailCounts[i]) {
				continue
			}
			liveRecent[i] = append(liveRecent[i], credentialRecentEntry{Timestamp: ts, ID: id, OK: !failed})
			if len(liveRecent[i]) == min(credentialRecentLimit, detailCounts[i]) {
				remaining--
				if remaining == 0 {
					break
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for i := range items {
		var snap []credentialRecentEntry
		if i < len(snapshotRecent) {
			snap = snapshotRecent[i]
		}
		merged := mergeCredentialRecentEntries(snap, liveRecent[i], credentialRecentLimit)
		if len(merged) == 0 {
			continue
		}
		recent := make([]bool, len(merged))
		for j, entry := range merged {
			recent[j] = entry.OK
		}
		items[i].Stats.Recent = recent
	}
	return nil
}
