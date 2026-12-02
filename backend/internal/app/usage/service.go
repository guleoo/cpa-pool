package usage

import (
	"context"
	"net/http"
	"time"

	"cpa-pool/backend/internal/app/auth"
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/pricing"
)

type Deps struct {
	Auth        *auth.Service
	Pricing     *pricing.Service
	Credentials *credentials.Service

	AllUsers                         func(ctx context.Context) ([]core.UserRecord, error)
	GetUser                          func(ctx context.Context, id int) (core.UserRecord, error)
	DisplayUserName                  func(u core.UserRecord) string
	ApplyQuotaChargeWithPrices       func(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error
	ApplyAPIKeyQuotaChargeWithPrices func(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error
	SettleUsageAfterInsertWithPrices func(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error
}

type Service struct {
	rt   *core.Runtime
	deps Deps
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

func NewSnapshotRunner(svc *Service) *UsageSnapshotRunner {
	return &UsageSnapshotRunner{svc: svc}
}

func (s *Service) checkUsageETag(ctx context.Context, w http.ResponseWriter, r *http.Request, kind string, user *core.AuthUser, scope usageAccessScope, realtime bool) bool {
	return s.rt.CheckUsageETag(ctx, w, r, kind, user, scope.IsAdmin, realtime)
}

func (s *Service) HandleUsage(w http.ResponseWriter, r *http.Request) error {
	return s.handleUsage(w, r)
}

func (s *Service) HandleRefreshUsageSnapshots(w http.ResponseWriter, r *http.Request) error {
	return s.handleRefreshUsageSnapshots(w, r)
}

func (s *Service) SaveUsageMessage(ctx context.Context, raw []byte) (core.UsageRecord, bool, error) {
	return s.saveUsageMessage(ctx, raw)
}

func (s *Service) GetUsageRecord(ctx context.Context, id int) (core.UsageRecord, error) {
	return s.getUsageRecord(ctx, id)
}

func (s *Service) LoadPriceMapOnce(ctx context.Context, cached *map[[2]string]pricing.ModelPrice) (map[[2]string]pricing.ModelPrice, error) {
	return s.loadPriceMapOnce(ctx, cached)
}

func (s *Service) StreamSnapshotUsageRecords(ctx context.Context, filters UsageFilters, visit func(core.UsageRecord)) error {
	return s.streamSnapshotUsageRecords(ctx, filters, visit)
}

func (s *Service) ArchiveUsage(ctx context.Context, now time.Time) error {
	return s.archiveUsage(ctx, now)
}

func (s *Service) BackfillCredentialSnapshots(ctx context.Context, now time.Time) error {
	return s.backfillCredentialSnapshots(ctx, now)
}

func (s *Service) QueryUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]core.UsageRecord, error) {
	return s.queryUsageRecords(ctx, filters, orderBy)
}

func (s *Service) DashboardResponse(ctx context.Context, filters UsageFilters, user *core.AuthUser, realtime bool, now time.Time) (map[string]any, error) {
	return s.usageDashboardResponse(ctx, filters, user, realtime, now)
}

func (r *CollectorRunner) SignalPending() {
	r.signalPending()
}

func (r *CollectorRunner) SetEnabled(enabled bool) {
	r.enabled.Store(enabled)
}

func (r *CollectorRunner) Spool() *usagePendingSpool {
	return r.spool
}

func (r *CollectorRunner) DrainPending(ctx context.Context, cfg core.CollectorConfig, attempts *pendingUsageAttempts) {
	r.drainPending(ctx, cfg, attempts)
}

func (r *CollectorRunner) SetIssue(ctx context.Context, kind string, err error) {
	r.setIssue(ctx, kind, err)
}

func (r *CollectorRunner) WaitSubscriptionRetry(ctx context.Context, cfg core.CollectorConfig, delay time.Duration) bool {
	return r.waitSubscriptionRetry(ctx, cfg, delay)
}

func (s *usagePendingSpool) Prepare() error            { return s.prepare() }
func (s *usagePendingSpool) Put(payload []byte) error  { return s.put(payload) }
func (s *usagePendingSpool) List() ([]string, error)   { return s.list() }
func (s *usagePendingSpool) Read(path string) ([]byte, error) { return s.read(path) }
func (s *usagePendingSpool) Acknowledge(path string, payload []byte) error {
	return s.acknowledge(path, payload)
}

func (r *UsageSnapshotRunner) Tick(ctx context.Context, now time.Time) {
	r.tick(ctx, now)
}

func (s *Service) SnapshotUsageRecords(ctx context.Context, filters UsageFilters) ([]core.UsageRecord, error) {
	return s.snapshotUsageRecords(ctx, filters)
}

func (s *Service) StatisticsUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]core.UsageRecord, error) {
	return s.statisticsUsageRecords(ctx, filters, orderBy)
}

func (s *Service) PagedUsageRecords(ctx context.Context, filters UsageFilters, page, pageSize int) ([]core.UsageRecord, error) {
	return s.pagedUsageRecords(ctx, filters, page, pageSize)
}

func (s *Service) FilteredUsageSummary(ctx context.Context, filters UsageFilters, prices map[[2]string]pricing.ModelPrice) (map[string]any, error) {
	return s.filteredUsageSummary(ctx, filters, prices)
}

func (s *Service) BuildDailyUsageSnapshots(ctx context.Context, cutoff, now time.Time) error {
	return s.buildDailyUsageSnapshots(ctx, cutoff, now)
}

func (s *Service) RefreshUsageSnapshots(ctx context.Context, now time.Time) (usageSnapshotRefreshResult, error) {
	return s.refreshUsageSnapshots(ctx, now)
}

func (s *Service) SnapshotLateUsage(ctx context.Context, record core.UsageRecord, now time.Time) error {
	return s.snapshotLateUsage(ctx, record, now)
}

func (s *Service) UsageOptionsResponse(ctx context.Context, user *core.AuthUser, filters UsageFilters) (map[string]any, error) {
	return s.usageOptionsResponse(ctx, user, filters)
}

func (s *Service) NormalizeSnapshotFilters(ctx context.Context, filters UsageFilters) (UsageFilters, error) {
	return s.normalizeSnapshotFilters(ctx, filters)
}

func SnapshotDueDay(now time.Time, hhmm string) (string, error) {
	return snapshotDueDay(now, hhmm)
}

// Exported stateless helpers for peer modules and tests.
type (
	RedactionOptions      = usageRedactionOptions
	AccessScope           = usageAccessScope
	NormalizedUsage       = normalizedUsage
	UserInfo              = userInfo
	SnapshotBucket        = snapshotBucket
	SnapshotCharge        = snapshotCharge
	CollectorRESPClient   = collectorRESPClient
	PendingUsageAttempts  = pendingUsageAttempts
	SnapshotRefreshResult = usageSnapshotRefreshResult
)

func NewPendingUsageAttempts() *pendingUsageAttempts { return newPendingUsageAttempts() }
func DialCollectorSubscription(ctx context.Context, rawURL string) (*collectorRESPClient, error) {
	return dialCollectorSubscription(ctx, rawURL)
}
func ListItemFromRecord(record core.UsageRecord, users map[string]userInfo, prices map[[2]string]pricing.ModelPrice, redaction usageRedactionOptions) map[string]any {
	return listItemFromRecord(record, users, prices, redaction)
}
func UsageSummaryFromRecords(filters UsageFilters, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) map[string]any {
	return usageSummaryFromRecords(filters, records, prices)
}
func TrendPointsFromRecords(filters UsageFilters, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) []map[string]any {
	return trendPointsFromRecords(filters, records, prices)
}
func RankingFromRecords(records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, groupBy string, users map[string]userInfo) map[string]any {
	return rankingFromRecords(records, prices, groupBy, users)
}
func DistributionsFromRecords(records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) map[string]any {
	return distributionsFromRecords(records, prices)
}

func DefaultTodayRange() (time.Time, time.Time) { return defaultTodayRange() }
func RecordCount(r core.UsageRecord) int        { return usageRecordCount(r) }
func RecordUnpricedCount(r core.UsageRecord, unpriced bool) int {
	return usageRecordUnpricedCount(r, unpriced)
}
func NormalizeUsage(raw []byte) (normalizedUsage, error) { return normalizeUsage(raw) }
func SnapshotMidnight(now time.Time) time.Time           { return snapshotMidnight(now) }
func SnapshotCutoff(now time.Time, days int) time.Time   { return snapshotCutoff(now, days) }
func ParseUsageTimestamp(value any, milliseconds bool) (time.Time, error) {
	return parseUsageTimestamp(value, milliseconds)
}
