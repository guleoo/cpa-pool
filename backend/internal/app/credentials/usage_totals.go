package credentials

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"context"
	"database/sql"
	"encoding/json"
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

const credentialRecentLimit = 20

type credentialRecentEntry struct {
	Timestamp string `json:"t"`
	ID        int    `json:"i"`
	OK        bool   `json:"ok"`
}

func parseCredentialRecentJSON(raw string) []credentialRecentEntry {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []credentialRecentEntry
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func marshalCredentialRecentJSON(entries []credentialRecentEntry) string {
	if len(entries) == 0 {
		return "[]"
	}
	encoded, err := json.Marshal(entries)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func compareCredentialRecentDesc(a, b credentialRecentEntry) int {
	if a.Timestamp != b.Timestamp {
		ta, okA := core.ParseDBTime(a.Timestamp)
		tb, okB := core.ParseDBTime(b.Timestamp)
		if okA && okB {
			if ta.After(tb) {
				return -1
			}
			if ta.Before(tb) {
				return 1
			}
		}
		if a.Timestamp > b.Timestamp {
			return -1
		}
		return 1
	}
	if a.ID != b.ID {
		if a.ID > b.ID {
			return -1
		}
		return 1
	}
	return 0
}

func mergeCredentialRecentEntries(existing, additions []credentialRecentEntry, limit int) []credentialRecentEntry {
	if limit <= 0 {
		return nil
	}
	if len(existing) == 0 && len(additions) == 0 {
		return nil
	}
	combined := make([]credentialRecentEntry, 0, len(existing)+len(additions))
	seenID := make(map[int]bool, len(existing)+len(additions))
	appendUnique := func(list []credentialRecentEntry) {
		for _, entry := range list {
			if entry.ID > 0 {
				if seenID[entry.ID] {
					continue
				}
				seenID[entry.ID] = true
			}
			combined = append(combined, entry)
		}
	}
	appendUnique(existing)
	appendUnique(additions)
	sort.SliceStable(combined, func(i, j int) bool {
		return compareCredentialRecentDesc(combined[i], combined[j]) < 0
	})
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined
}

type credentialSnapshotBucket struct {
	requests, failed, input, output, cached, total, unpriced int
	cost                                                     float64
	first, last                                              time.Time
	recent                                                   []credentialRecentEntry
}

func credentialSnapshotDay(ts time.Time) string {
	return ts.In(core.TimeLocation).Format("2006-01-02")
}

// Upsert daily credential snapshots inside an existing transaction.
// When keepRecent is true, up to 20 newest request outcomes for each
// (day, identity) are merged and persisted in recent_json.
func upsertCredentialSnapshotsTx(ctx context.Context, tx *sql.Tx, day string, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, now time.Time, keepRecent bool) error {
	if len(records) == 0 {
		return nil
	}
	buckets := make(map[archivedCredentialIdentity]*credentialSnapshotBucket)
	for _, r := range records {
		identity := observedCredentialIdentity(r)
		b := buckets[identity]
		if b == nil {
			b = &credentialSnapshotBucket{}
			buckets[identity] = b
		}
		amount, unpriced := pricing.RecordCost(r, prices)
		b.requests++
		if r.Failed {
			b.failed++
		}
		b.input += pricing.UsageAggregateInputTokens(r)
		b.output += pricing.NonNegativeTokens(r.OutputTokens)
		b.cached += pricing.NonNegativeTokens(r.CachedTokens)
		b.total += pricing.UsageAggregateTotalTokens(r)
		b.cost = core.MathRound(b.cost+core.MathRound(amount, 8), 8)
		if unpriced {
			b.unpriced++
		}
		if b.first.IsZero() || r.Timestamp.Before(b.first) {
			b.first = r.Timestamp
		}
		if b.last.IsZero() || r.Timestamp.After(b.last) {
			b.last = r.Timestamp
		}
		if keepRecent {
			b.recent = append(b.recent, credentialRecentEntry{
				Timestamp: core.DBTime(r.Timestamp),
				ID:        r.ID,
				OK:        !r.Failed,
			})
			if len(b.recent) > credentialRecentLimit*4 {
				b.recent = mergeCredentialRecentEntries(nil, b.recent, credentialRecentLimit)
			}
		}
	}
	nowStr := core.DBTime(now)
	for identity, b := range buckets {
		recentJSON := "[]"
		if keepRecent {
			var existingRaw string
			err := tx.QueryRowContext(ctx, `SELECT recent_json FROM credential_usage_snapshots WHERE day=? AND provider=? AND auth_index=? AND source_account=? AND auth_label=? AND source=?`,
				day, identity.provider, identity.index, identity.account, identity.auth, identity.source).Scan(&existingRaw)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			merged := mergeCredentialRecentEntries(parseCredentialRecentJSON(existingRaw), b.recent, credentialRecentLimit)
			recentJSON = marshalCredentialRecentJSON(merged)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO credential_usage_snapshots(
 day,provider,auth_index,source_account,auth_label,source,
 requests,failed,input_tokens,output_tokens,cached_tokens,total_tokens,
 cost_usd,unpriced,first_at,last_at,recent_json,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(day,provider,auth_index,source_account,auth_label,source) DO UPDATE SET
 requests=requests+excluded.requests,
 failed=failed+excluded.failed,
 input_tokens=input_tokens+excluded.input_tokens,
 output_tokens=output_tokens+excluded.output_tokens,
 cached_tokens=cached_tokens+excluded.cached_tokens,
 total_tokens=total_tokens+excluded.total_tokens,
 cost_usd=round(cost_usd+excluded.cost_usd,8),
 unpriced=unpriced+excluded.unpriced,
 first_at=CASE WHEN first_at='' THEN excluded.first_at WHEN excluded.first_at='' THEN first_at ELSE min(first_at,excluded.first_at) END,
 last_at=max(last_at,excluded.last_at),
 recent_json=CASE WHEN ? THEN excluded.recent_json ELSE recent_json END,
 updated_at=excluded.updated_at`,
			day, identity.provider, identity.index, identity.account, identity.auth, identity.source,
			b.requests, b.failed, b.input, b.output, b.cached, b.total,
			core.MathRound(b.cost, 8), b.unpriced, core.DBTime(b.first), core.DBTime(b.last), recentJSON, nowStr,
			keepRecent)
		if err != nil {
			return err
		}
	}
	return nil
}

func deleteCredentialSnapshotDayTx(ctx context.Context, tx *sql.Tx, day string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM credential_usage_snapshots WHERE day=?`, day)
	return err
}

func clearArchivedCredentialRecentTx(ctx context.Context, tx *sql.Tx, day string, start, end time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE credential_usage_snapshots SET recent_json='[]'
 WHERE day=? AND recent_json<>'[]'
   AND NOT EXISTS (SELECT 1 FROM usage_records WHERE timestamp>=? AND timestamp<?)`,
		day, core.DBTime(start), core.DBTime(end))
	return err
}

// Call only for details that passed archive billing eligibility, immediately
// after creating their archive tombstones and before deleting them in the same
// tx. Claim each existing tombstone once, also supporting explicitly verified
// historical backfills without a second per-request dedupe table.
// Records already materialized in credential_usage_snapshots (alreadySnapshotted[r.ID])
// only claim their tombstone and are not double-counted.
// No balances, quota ledgers or source details are modified.
func archiveCredentialUsageWithCoverage(ctx context.Context, tx *sql.Tx, records []core.UsageRecord, alreadySnapshotted map[int]bool, prices map[[2]string]pricing.ModelPrice, now time.Time) error {
	byDay := make(map[string][]core.UsageRecord)
	dayOrder := make([]string, 0)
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
		if alreadySnapshotted != nil && alreadySnapshotted[r.ID] {
			continue
		}
		day := credentialSnapshotDay(r.Timestamp)
		if _, seen := byDay[day]; !seen {
			dayOrder = append(dayOrder, day)
		}
		byDay[day] = append(byDay[day], r)
	}
	sort.Strings(dayOrder)
	for _, day := range dayOrder {
		if err := upsertCredentialSnapshotsTx(ctx, tx, day, byDay[day], prices, now, false); err != nil {
			return err
		}
	}
	return nil
}

func archiveCredentialUsage(ctx context.Context, tx *sql.Tx, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) error {
	return archiveCredentialUsageWithCoverage(ctx, tx, records, nil, prices, time.Now())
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

func (s *Service) uncoveredCredentialSnapshotDays(ctx context.Context) ([]string, error) {
	rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT day FROM usage_snapshot_days WHERE credential_covered=0 ORDER BY day`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var days []string
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			return nil, err
		}
		days = append(days, day)
	}
	return days, rows.Err()
}

// Merge durable credential_usage_snapshots (legacy archived totals + daily snapshots)
// with only uncovered retained details (typically today's rows via the partial index).
// The shared UsageMu read lock makes snapshot/archive transitions atomic to readers.
func (s *Service) loadCredentialUsage(ctx context.Context, items []credentialItem) (credentialUsageCoverage, error) {
	coverage := credentialUsageCoverage{}
	if err := core.RLockUsage(ctx, &s.rt.UsageMu); err != nil {
		return coverage, err
	}
	defer s.rt.UsageMu.RUnlock()

	var hasUnaccounted bool
	if err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_archive_dedup WHERE credential_accounted=0)`).Scan(&hasUnaccounted); err != nil {
		return coverage, err
	}
	if hasUnaccounted {
		coverage.Incomplete = true
	} else {
		if err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT legacy_requests<>(SELECT count(*) FROM usage_archive_dedup WHERE credential_legacy=1 AND credential_accounted=1) FROM credential_usage_coverage WHERE id=1`).Scan(&coverage.Incomplete); err != nil {
			return coverage, err
		}
	}

	uncoveredDays, err := s.uncoveredCredentialSnapshotDays(ctx)
	if err != nil {
		return coverage, err
	}
	uncoveredDaySet := make(map[string]bool, len(uncoveredDays))
	for _, d := range uncoveredDays {
		uncoveredDaySet[d] = true
	}

	matcher := newCredentialUsageMatcher(items)
	totals := newCredentialUsageAccumulator(items)
	snapshotRecent := make([][]credentialRecentEntry, len(items))

	rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT day,provider,auth_index,source_account,auth_label,source,requests,failed,input_tokens,output_tokens,cached_tokens,total_tokens,cost_usd,unpriced,first_at,last_at,recent_json FROM credential_usage_snapshots`)
	if err != nil {
		return coverage, err
	}
	for rows.Next() {
		var day, recentRaw string
		var identity archivedCredentialIdentity
		var requests, failed, input, output, cached, tokens, unpriced int
		var cost float64
		var firstText, lastText string
		if err = rows.Scan(&day, &identity.provider, &identity.index, &identity.account, &identity.auth, &identity.source, &requests, &failed, &input, &output, &cached, &tokens, &cost, &unpriced, &firstText, &lastText, &recentRaw); err != nil {
			rows.Close()
			return coverage, err
		}
		if day != "" && uncoveredDaySet[day] {
			continue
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
		if day != "" && recentRaw != "" && recentRaw != "[]" {
			if entries := parseCredentialRecentJSON(recentRaw); len(entries) > 0 {
				snapshotRecent[i] = append(snapshotRecent[i], entries...)
			}
		}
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
		extraWhere := "u.snapshot_covered=0"
		var extraArgs []any
		if len(uncoveredDays) > 0 {
			extraWhere = "(u.snapshot_covered=0 OR substr(u.timestamp,1,10) IN (" + credentialMarks(len(uncoveredDays)) + "))"
			extraArgs = make([]any, len(uncoveredDays))
			for idx, d := range uncoveredDays {
				extraArgs[idx] = d
			}
		}
		if err := s.accumulateCredentialDetailsFiltered(ctx, items, matcher, totals, &coverage, prices, extraWhere, extraArgs, snapshotRecent); err != nil {
			return coverage, err
		}
	}
	totals.finish(&coverage)
	return coverage, nil
}
