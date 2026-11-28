package credentials

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"context"
	"database/sql"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"time"
)

type credentialUsageCoverage struct {
	First      string
	Incomplete bool
}

type archivedCredentialIdentity struct {
	provider, index, account, auth, source string
}

func credentialUsageProvider(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	// This family is also used by credentialWindowUsage. Historical sub2api
	// OpenAI usage can carry the operator-assigned exact Codex account email.
	if normalized == "codex" {
		return "openai"
	}
	if normalized == "anthropic" {
		return "claude"
	}
	return normalized
}
func observedCredentialIdentity(r core.UsageRecord) archivedCredentialIdentity {
	return archivedCredentialIdentity{
		strings.ToLower(strings.TrimSpace(core.ValueOr(r.Provider, ""))),
		strings.TrimSpace(core.ValueOr(r.AuthIndex, "")),
		strings.TrimSpace(core.ValueOr(r.SourceAccount, "")),
		strings.TrimSpace(core.ValueOr(r.Auth, "")),
		strings.TrimSpace(core.ValueOr(r.Source, "")),
	}
}
func exactCredentialEmail(value string) string {
	value = strings.TrimSpace(value)
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || !strings.Contains(value, "@") {
		return ""
	}
	return strings.ToLower(value)
}
func exactCredentialFilename(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasSuffix(strings.ToLower(value), ".json") {
		return value
	}
	return ""
}

type credentialUsageMatcher struct {
	items     []credentialItem
	byIndex   map[string][]int
	byName    map[string][]int
	byEmail   map[string][]int
	providers map[string]bool
}

func newCredentialUsageMatcher(items []credentialItem) *credentialUsageMatcher {
	m := &credentialUsageMatcher{items: items, byIndex: map[string][]int{}, byName: map[string][]int{}, byEmail: map[string][]int{}, providers: map[string]bool{}}
	for i, item := range items {
		provider := credentialUsageProvider(item.Provider)
		if provider == "" {
			continue
		}
		m.providers[provider] = true
		if index := strings.TrimSpace(item.AuthIndex); index != "" {
			m.byIndex[index] = append(m.byIndex[index], i)
		}
		if name := strings.TrimSpace(item.Name); name != "" {
			m.byName[name] = append(m.byName[name], i)
		}
		if email := exactCredentialEmail(item.Account); email != "" {
			m.byEmail[email] = append(m.byEmail[email], i)
		}
	}
	return m
}
func (m *credentialUsageMatcher) providerCandidates(indices []int, provider string) []int {
	result := []int{}
	for _, i := range indices {
		if credentialUsageProvider(m.items[i].Provider) == provider {
			result = append(result, i)
		}
	}
	return result
}
func (m *credentialUsageMatcher) conflictingEvidence(identity archivedCredentialIdentity, item credentialItem) bool {
	expectedEmail := exactCredentialEmail(item.Account)
	for _, label := range []string{identity.account, identity.auth, identity.source} {
		if name := exactCredentialFilename(label); name != "" && name != item.Name {
			return true
		}
		if email := exactCredentialEmail(label); email != "" && expectedEmail != "" && email != expectedEmail {
			return true
		}
	}
	return false
}

// The second result marks uncertainty that can affect a displayed credential.
// Unknown indexes never fall back to a convenient email or filename.
func (m *credentialUsageMatcher) match(identity archivedCredentialIdentity) (int, bool) {
	provider := credentialUsageProvider(identity.provider)
	if provider == "" {
		return -1, len(m.items) > 0
	}
	if !m.providers[provider] {
		return -1, false
	}
	if identity.index != "" {
		candidates := m.providerCandidates(m.byIndex[identity.index], provider)
		if len(candidates) != 1 {
			return -1, len(candidates) > 1
		}
		i := candidates[0]
		if m.conflictingEvidence(identity, m.items[i]) {
			return -1, true
		}
		return i, false
	}
	candidates := map[int]bool{}
	recognizable := false
	for _, label := range []string{identity.account, identity.auth, identity.source} {
		if name := exactCredentialFilename(label); name != "" {
			recognizable = true
			for _, i := range m.providerCandidates(m.byName[name], provider) {
				candidates[i] = true
			}
		}
		if email := exactCredentialEmail(label); email != "" {
			recognizable = true
			for _, i := range m.providerCandidates(m.byEmail[email], provider) {
				candidates[i] = true
			}
		}
	}
	if len(candidates) != 1 {
		return -1, len(candidates) > 1 || !recognizable
	}
	for i := range candidates {
		if m.conflictingEvidence(identity, m.items[i]) {
			return -1, true
		}
		return i, false
	}
	return -1, false
}

// Call only for details that passed archive billing eligibility, immediately
// after creating their archive tombstones and before deleting them in the same
// tx. Claim each existing tombstone once, also supporting explicitly verified
// historical backfills without a second per-request dedupe table.
// No balances, quota ledgers or source details are modified.
func archiveCredentialUsage(ctx context.Context, tx *sql.Tx, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) error {
	for _, r := range records {
		if r.Snapshot || r.DedupeKey == "" {
			return fmt.Errorf("credential totals require identified request details")
		}
		claim, err := tx.ExecContext(ctx, `UPDATE usage_archive_dedup SET credential_accounted=1 WHERE dedupe_key=? AND credential_accounted=0`, r.DedupeKey)
		if err != nil {
			return err
		}
		changed, err := claim.RowsAffected()
		if err != nil {
			return err
		}
		if changed == 0 {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_archive_dedup WHERE dedupe_key=?)`, r.DedupeKey).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("credential totals require an existing archive tombstone")
			}
			continue
		}
		identity := observedCredentialIdentity(r)
		amount, unpriced := pricing.RecordCost(r, prices)
		failed, missing := 0, 0
		if r.Failed {
			failed = 1
		}
		if unpriced {
			missing = 1
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO credential_usage_totals(provider,auth_index,source_account,auth_label,source,requests,failed,input_tokens,output_tokens,cached_tokens,total_tokens,cost_usd,unpriced,first_at,last_at)
 VALUES(?,?,?,?,?,1,?,?,?,?,?,?,?, ?,?)
 ON CONFLICT(provider,auth_index,source_account,auth_label,source) DO UPDATE SET
 requests=requests+excluded.requests,failed=failed+excluded.failed,
 input_tokens=input_tokens+excluded.input_tokens,output_tokens=output_tokens+excluded.output_tokens,cached_tokens=cached_tokens+excluded.cached_tokens,total_tokens=total_tokens+excluded.total_tokens,
 cost_usd=round(cost_usd+excluded.cost_usd,8),unpriced=unpriced+excluded.unpriced,
 first_at=min(first_at,excluded.first_at),last_at=max(last_at,excluded.last_at)`,
			identity.provider, identity.index, identity.account, identity.auth, identity.source,
			failed, pricing.UsageAggregateInputTokens(r), pricing.NonNegativeTokens(r.OutputTokens), pricing.NonNegativeTokens(r.CachedTokens), pricing.UsageAggregateTotalTokens(r), core.MathRound(amount, 8), missing, core.DBTime(r.Timestamp), core.DBTime(r.Timestamp))
		if err != nil {
			return err
		}
	}
	return nil
}

type credentialUsageAccumulator struct {
	items       []credentialItem
	first, last []time.Time
}

func newCredentialUsageAccumulator(items []credentialItem) *credentialUsageAccumulator {
	for i := range items {
		items[i].Stats = credentialStats{Recent: []bool{}}
	}
	return &credentialUsageAccumulator{items: items, first: make([]time.Time, len(items)), last: make([]time.Time, len(items))}
}
func (a *credentialUsageAccumulator) add(i int, requests, failed, input, output, cached, tokens int, cost float64, unpriced int, first, last time.Time) {
	stat := &a.items[i].Stats
	stat.Requests += requests
	stat.Failed += failed
	stat.InputTokens += input
	stat.OutputTokens += output
	stat.CachedTokens += cached
	stat.Tokens += tokens
	stat.Cost = core.MathRound(stat.Cost+cost, 8)
	stat.Unpriced += unpriced
	if a.first[i].IsZero() || first.Before(a.first[i]) {
		a.first[i] = first
	}
	if a.last[i].IsZero() || last.After(a.last[i]) {
		a.last[i] = last
	}
}
func (a *credentialUsageAccumulator) finish(coverage *credentialUsageCoverage) {
	var earliest time.Time
	for i := range a.items {
		if !a.first[i].IsZero() {
			stamp := core.DBTime(a.first[i])
			a.items[i].Stats.First = &stamp
			if earliest.IsZero() || a.first[i].Before(earliest) {
				earliest = a.first[i]
			}
		}
		if !a.last[i].IsZero() {
			a.items[i].Stats.Latest = core.DBTime(a.last[i])
		}
	}
	if !earliest.IsZero() {
		coverage.First = core.DBTime(earliest)
	}
}
func sortedCredentialMatcherKeys(values map[string][]int) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
func credentialMarks(length int) string { return strings.TrimSuffix(strings.Repeat("?,", length), ",") }
func (m *credentialUsageMatcher) detailCandidatesSQL() (string, []any) {
	clauses := []string{}
	args := []any{}
	indices, names, emails := sortedCredentialMatcherKeys(m.byIndex), sortedCredentialMatcherKeys(m.byName), sortedCredentialMatcherKeys(m.byEmail)
	if len(indices) > 0 {
		clauses = append(clauses, "auth_index IN ("+credentialMarks(len(indices))+")")
		for _, v := range indices {
			args = append(args, v)
		}
	}
	for _, column := range []string{"source_account", "auth", "source"} {
		if len(names) > 0 {
			clauses = append(clauses, column+" IN ("+credentialMarks(len(names))+")")
			for _, v := range names {
				args = append(args, v)
			}
		}
		if len(emails) > 0 {
			clauses = append(clauses, "lower(trim("+column+")) IN ("+credentialMarks(len(emails))+")")
			for _, v := range emails {
				args = append(args, v)
			}
		}
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

// Merge the durable archived measures with only matching retained details.
// The shared archive lock makes the move invisible to this combined read.
func (s *Service) loadCredentialUsage(ctx context.Context, items []credentialItem) (credentialUsageCoverage, error) {
	coverage := credentialUsageCoverage{}
	if err := core.RLockUsage(ctx, &s.rt.UsageMu); err != nil {
		return coverage, err
	}
	defer s.rt.UsageMu.RUnlock()
	if err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT legacy_requests<>(SELECT count(*) FROM usage_archive_dedup WHERE credential_legacy=1 AND credential_accounted=1)
 OR EXISTS(SELECT 1 FROM usage_archive_dedup WHERE credential_accounted=0)
 FROM credential_usage_coverage WHERE id=1`).Scan(&coverage.Incomplete); err != nil {
		return coverage, err
	}
	matcher := newCredentialUsageMatcher(items)
	totals := newCredentialUsageAccumulator(items)
	rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT provider,auth_index,source_account,auth_label,source,requests,failed,input_tokens,output_tokens,cached_tokens,total_tokens,cost_usd,unpriced,first_at,last_at FROM credential_usage_totals`)
	if err != nil {
		return coverage, err
	}
	for rows.Next() {
		var identity archivedCredentialIdentity
		var requests, failed, input, output, cached, tokens, unpriced int
		var cost float64
		var firstText, lastText string
		if err = rows.Scan(&identity.provider, &identity.index, &identity.account, &identity.auth, &identity.source, &requests, &failed, &input, &output, &cached, &tokens, &cost, &unpriced, &firstText, &lastText); err != nil {
			rows.Close()
			return coverage, err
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
			return coverage, fmt.Errorf("credential archived timestamps are invalid")
		}
		totals.add(i, requests, failed, input, output, cached, tokens, cost, unpriced, first, last)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return coverage, err
	}
	if where, _ := matcher.detailCandidatesSQL(); where != "" {
		prices, err := s.deps.Pricing.PriceMap(ctx)
		if err != nil {
			return coverage, err
		}
		if err := s.accumulateCredentialDetails(ctx, items, matcher, totals, &coverage, prices); err != nil {
			return coverage, err
		}
	}
	totals.finish(&coverage)
	return coverage, nil
}
