package credentials

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/pool"
)

type Deps struct {
	Pricing                    *pricing.Service
	EnsurePoolResourceExists   func(ctx context.Context, res pool.PoolResource) error
	ObservePoolResourceWindows func(ctx context.Context, res pool.PoolResource, windows []pool.ObservedWindow, curCosts, prevCosts map[string]float64, observed time.Time) error
	IsInspectionOwned          func(authIndex string) bool
	TriggerInspectionCheck     func()
}

type Service struct {
	rt          *core.Runtime
	deps        Deps
	aliases     credentialAliasCache
	autoResetMu sync.Mutex
	autoReset   *AutoResetRunner
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

func (s *Service) Close() {
	s.StopAutoReset()
	s.aliases.close()
}

func (s *Service) ensureAutoResetRunner(ctx context.Context) *AutoResetRunner {
	s.autoResetMu.Lock()
	if s.autoReset == nil {
		s.autoReset = NewAutoResetRunner(s)
		s.autoReset.loadPersisted(ctx)
	}
	r := s.autoReset
	s.autoResetMu.Unlock()
	return r
}

func (s *Service) StartAutoReset(ctx context.Context) *AutoResetRunner {
	s.autoResetMu.Lock()
	if s.autoReset == nil {
		s.autoReset = NewAutoResetRunner(s)
	}
	r := s.autoReset
	s.autoResetMu.Unlock()
	r.Start(ctx)
	return r
}

func (s *Service) StopAutoReset() {
	s.autoResetMu.Lock()
	r := s.autoReset
	s.autoResetMu.Unlock()
	if r != nil {
		r.Stop()
	}
}

func (s *Service) isInspectionOwned(authIndex string) bool {
	if s.deps.IsInspectionOwned != nil {
		return s.deps.IsInspectionOwned(authIndex)
	}
	return false
}

func (s *Service) triggerInspectionCheck() {
	if s.deps.TriggerInspectionCheck != nil {
		s.deps.TriggerInspectionCheck()
	}
}

func (s *Service) ensurePoolResourceExists(ctx context.Context, res pool.PoolResource) error {
	if s.deps.EnsurePoolResourceExists != nil {
		return s.deps.EnsurePoolResourceExists(ctx, res)
	}
	return nil
}

func (s *Service) observePoolResourceWindows(ctx context.Context, res pool.PoolResource, windows []pool.ObservedWindow, curCosts, prevCosts map[string]float64, observed time.Time) {
	if s.deps.ObservePoolResourceWindows != nil && len(windows) > 0 {
		_ = s.deps.ObservePoolResourceWindows(ctx, res, windows, curCosts, prevCosts, observed)
	}
}

func (s *Service) NormalizeItemToPool(item credentialItem) pool.PoolResource {
	raw := pool.RawAuthFile{
		ID:                      item.ID,
		Name:                    item.Name,
		AuthIndex:               item.AuthIndex,
		Provider:                item.Provider,
		Account:                 item.Account,
		Plan:                    item.Plan,
		SubscriptionActiveUntil: item.SubscriptionActiveUntil,
		Note:                    item.Note,
		Priority:                item.Priority,
		Disabled:                item.Disabled,
		RuntimeOnly:             item.RuntimeOnly,
		Status:                  item.Status,
		StatusMessage:           item.StatusMessage,
		Raw:                     item.Raw,
	}
	return s.rt.Adapters().NormalizeCredential(raw)
}

func RawAuthFileToItem(raw pool.RawAuthFile) credentialItem {
	return credentialItem{
		ID:                      raw.ID,
		Name:                    raw.Name,
		AuthIndex:               raw.AuthIndex,
		Provider:                raw.Provider,
		Account:                 raw.Account,
		Plan:                    raw.Plan,
		SubscriptionActiveUntil: raw.SubscriptionActiveUntil,
		Note:                    raw.Note,
		Priority:                raw.Priority,
		Disabled:                raw.Disabled,
		RuntimeOnly:             raw.RuntimeOnly,
		Status:                  raw.Status,
		StatusMessage:           raw.StatusMessage,
		Created:                 credentialFirst(raw.Raw, "created_at", "created"),
		Stats:                   credentialStats{Recent: []bool{}},
		Raw:                     raw.Raw,
	}
}

func ParseRawAuthFilesPayload(body []byte) ([]pool.RawAuthFile, error) {
	var payload any
	if json.Unmarshal(body, &payload) != nil {
		return nil, core.ValidationError("凭证列表返回无效 JSON")
	}
	objects := extractObjectList(payload, []string{"files", "items", "data"})
	out := make([]pool.RawAuthFile, 0, len(objects))
	for _, m := range objects {
		target := credentialIdentity(m)
		if target.Name == "" {
			continue
		}
		prov := strings.ToLower(credentialFirst(m, "provider", "type"))
		priority, _ := strconv.Atoi(credentialText(m["priority"]))
		out = append(out, pool.RawAuthFile{
			ID:                      target.ID,
			Name:                    target.Name,
			AuthIndex:               target.AuthIndex,
			Provider:                prov,
			Account:                 credentialFirst(m, "email", "account", "account_id", "name"),
			Plan:                    credentialSubscriptionPlan(m, prov),
			SubscriptionActiveUntil: credentialTokenSubscriptionUntil(m, prov),
			Note:                    credentialFirst(m, "note"),
			Priority:                priority,
			Disabled:                credentialBool(m["disabled"]),
			RuntimeOnly:             credentialBool(m["runtime_only"]),
			Status:                  credentialFirst(m, "status"),
			StatusMessage:           credentialFirst(m, "status_message"),
			Raw:                     m,
		})
	}
	return out, nil
}

// Exported public API aliases & helpers for peer modules and integration tests.
type (
	Item             = credentialItem
	Stats            = credentialStats
	Target           = CredentialTarget
	UsageCoverage    = credentialUsageCoverage
	ModelsPayload    = credentialModelsPayload
	UsageMatcher     = credentialUsageMatcher
	UsageAccumulator = credentialUsageAccumulator
	ArchivedIdentity = archivedCredentialIdentity
	WindowRange      = credentialWindowRange
)

const ResetCreditsURL = credentialResetCreditsURL

func (item credentialItem) Target() CredentialTarget                    { return item.target() }
func (item *credentialItem) SetUsageMatcher(m *credentialUsageMatcher)  { item.usageMatcher = m }
func (m *credentialUsageMatcher) Match(obs archivedCredentialIdentity) (int, bool) {
	return m.match(obs)
}
func (m *credentialUsageMatcher) DetailCandidatesSQL() (string, []any) {
	return m.detailCandidatesSQL()
}
func (a *credentialUsageAccumulator) Add(idx int, req, fail, in, out, cache, total int, cost float64, unpriced int, first, last time.Time) {
	a.add(idx, req, fail, in, out, cache, total, cost, unpriced, first, last)
}
func (a *credentialUsageAccumulator) Finish(coverage *credentialUsageCoverage) { a.finish(coverage) }

func Bool(v any) bool                                   { return credentialBool(v) }
func First(m map[string]any, keys ...string) string     { return credentialFirst(m, keys...) }
func Identity(m map[string]any) CredentialTarget        { return credentialIdentity(m) }
func Text(v any) string                                 { return credentialText(v) }
func SubscriptionPlan(m map[string]any, provider string) string {
	return credentialSubscriptionPlan(m, provider)
}
func TokenSubscriptionUntil(m map[string]any, provider string) *string {
	return credentialTokenSubscriptionUntil(m, provider)
}
func SubscriptionTime(value any) *string { return credentialSubscriptionTime(value) }
func LiveSubscription(raw any, provider string) (*string, *string) {
	return credentialLiveSubscription(raw, provider)
}
func CreditsBalance(raw any, provider string) *float64 { return credentialCreditsBalance(raw, provider) }
func QuotaWindows(value any, provider string, out *[]map[string]any) {
	credentialQuotaWindows(value, provider, out)
}
func ExtractObjectList(v any, keys []string) []map[string]any { return extractObjectList(v, keys) }
func NewUsageMatcher(items []credentialItem) *credentialUsageMatcher {
	return newCredentialUsageMatcher(items)
}
func NewUsageAccumulator(items []credentialItem) *credentialUsageAccumulator {
	return newCredentialUsageAccumulator(items)
}
func ObservedIdentity(record core.UsageRecord) archivedCredentialIdentity {
	return observedCredentialIdentity(record)
}
func WindowScope(item credentialItem, path string, window map[string]any) map[string]any {
	return credentialWindowScope(item, path, window)
}

func (s *Service) HandleCredentials(w http.ResponseWriter, r *http.Request) error {
	return s.handleCredentials(w, r)
}

func (s *Service) Inventory(ctx context.Context) ([]credentialItem, error) {
	return s.credentialInventory(ctx)
}

func (s *Service) Quota(ctx context.Context, item credentialItem) (any, error) {
	return s.credentialQuota(ctx, item)
}

func (s *Service) Models(ctx context.Context, item credentialItem) (any, error) {
	return s.credentialModels(ctx, item)
}

func (s *Service) Usage(ctx context.Context, items []credentialItem) (string, error) {
	return s.credentialUsage(ctx, items)
}

func (s *Service) LoadUsage(ctx context.Context, items []credentialItem) (credentialUsageCoverage, error) {
	return s.loadCredentialUsage(ctx, items)
}

func (s *Service) AccumulateDetails(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, totals *credentialUsageAccumulator, coverage *credentialUsageCoverage, prices map[[2]string]pricing.ModelPrice) error {
	return s.accumulateCredentialDetails(ctx, items, matcher, totals, coverage, prices)
}

func (s *Service) LoadRecent(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, where string, args []any, detailCounts []int) error {
	return s.loadCredentialRecent(ctx, items, matcher, where, args, detailCounts)
}

func (s *Service) WindowUsage(ctx context.Context, item credentialItem, windows []map[string]any, observed time.Time) error {
	return s.credentialWindowUsage(ctx, item, windows, observed)
}

func (s *Service) UsageAliases(ctx context.Context, records []core.UsageRecord, isAdmin bool) map[int]string {
	return s.usageCredentialAliases(ctx, records, isAdmin)
}

func ArchiveUsage(ctx context.Context, tx *sql.Tx, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) error {
	return archiveCredentialUsage(ctx, tx, records, prices)
}

func ArchiveUsageWithCoverage(ctx context.Context, tx *sql.Tx, records []core.UsageRecord, alreadySnapshotted map[int]bool, prices map[[2]string]pricing.ModelPrice, now time.Time) error {
	return archiveCredentialUsageWithCoverage(ctx, tx, records, alreadySnapshotted, prices, now)
}

func UpsertSnapshotRecordsTx(ctx context.Context, tx *sql.Tx, day string, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, now time.Time, keepRecent bool) error {
	return upsertCredentialSnapshotsTx(ctx, tx, day, records, prices, now, keepRecent)
}

func DeleteSnapshotDayTx(ctx context.Context, tx *sql.Tx, day string) error {
	return deleteCredentialSnapshotDayTx(ctx, tx, day)
}

func ClearArchivedRecentTx(ctx context.Context, tx *sql.Tx, day string, start, end time.Time) error {
	return clearArchivedCredentialRecentTx(ctx, tx, day, start, end)
}
