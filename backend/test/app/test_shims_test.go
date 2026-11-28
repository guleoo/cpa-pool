package apptest

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"time"

	backendApp "cpa-pool/backend/internal/app"
	"cpa-pool/backend/internal/app/auth"
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/inspection"
	"cpa-pool/backend/internal/app/plans"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/providers"
	"cpa-pool/backend/internal/app/usage"
	"cpa-pool/backend/internal/app/users"
	"cpa-pool/backend/internal/pool"
	"cpa-pool/backend/internal/pricecatalog"
)

// Test shims keeping existing integration tests concise while production app.go
// stays a thin composition root.


type App struct {
	*backendApp.App
	rt       *core.Runtime
	db       *sql.DB
	usageSvc *usage.Service
}

func wrapApp(inner *backendApp.App) *App {
	if inner == nil {
		return nil
	}
	rt := inner.Runtime()
	return &App{
		App:      inner,
		rt:       rt,
		db:       rt.DB,
		usageSvc: inner.Usage(),
	}
}

func (a *App) runtime() *core.Runtime {
	if a.App != nil {
		return a.App.Runtime()
	}
	return a.rt
}

func (a *App) handleSPA(w http.ResponseWriter, r *http.Request) error {
	if a.App != nil {
		return a.App.HandleSPA(w, r)
	}
	return backendApp.NewWithRuntime(a.rt).HandleSPA(w, r)
}

func New() (*App, error) {
	inner, err := backendApp.New()
	if err != nil {
		return nil, err
	}
	return wrapApp(inner), nil
}

func NewWithOptions(ctx context.Context, options NewOptions) (*App, error) {
	inner, err := backendApp.NewWithOptions(ctx, options)
	if err != nil {
		return nil, err
	}
	return wrapApp(inner), nil
}

func Migrate(ctx context.Context) (MigrationReport, error) {
	return backendApp.Migrate(ctx)
}

func CheckStartup(ctx context.Context) (StartupCheck, error) {
	return backendApp.CheckStartup(ctx)
}

type (
	NewOptions      = backendApp.NewOptions
	RuntimePaths    = backendApp.RuntimePaths
	MigrationReport = backendApp.MigrationReport
	StartupCheck    = backendApp.StartupCheck
)

var (
	ErrDatabaseNotInitialized = backendApp.ErrDatabaseNotInitialized
	ErrDatabaseNeedsMigration = backendApp.ErrDatabaseNeedsMigration
	ErrDatabaseTooNew         = backendApp.ErrDatabaseTooNew
	ErrAppSettingsMissing     = backendApp.ErrAppSettingsMissing
)

const (
	defaultDBFileName = core.DefaultDBFileName
	legacyDBFileName  = core.LegacyDBFileName
)

func resolveRuntimePaths() (RuntimePaths, error)                                       { return core.ResolveRuntimePaths() }
func openRuntimeDB(paths RuntimePaths, readOnly bool) (*sql.DB, error)                 { return core.OpenRuntimeDB(paths, readOnly) }
func checkDatabaseReady(ctx context.Context, db *sql.DB, dbPath string) (StartupCheck, error) { return core.CheckDatabaseReady(ctx, db, dbPath) }
func currentMigrationVersion(ctx context.Context, db *sql.DB) (int64, error)           { return core.CurrentMigrationVersion(ctx, db) }
func columnExists(ctx context.Context, db *sql.DB, table, column string) (bool, error) { return core.ColumnExists(ctx, db, table, column) }
func requireSchemaShape(ctx context.Context, db *sql.DB) error                         { return core.RequireSchemaShape(ctx, db) }

var appTimeLocation = core.TimeLocation

type (
	AppError                  = core.AppError
	AuthUser                  = core.AuthUser
	CollectorConfig           = core.CollectorConfig
	LiteLLMProxyConfig        = core.LiteLLMProxyConfig
	AppConfig                 = core.AppConfig
	ModelPrice                = pricing.ModelPrice
	modelPricePayload         = pricing.ModelPricePayload
	ModelPriceCatalogItem     = pricing.ModelPriceCatalogItem
	ModelPriceCatalogResponse = pricing.ModelPriceCatalogResponse
	providerRecord            = providers.Record
	providerRow               = providers.Row
	providerProbePayload      = providers.ProbePayload
	credentialItem            = credentials.Item
	credentialStats           = credentials.Stats
	CredentialTarget          = credentials.Target
	credentialUsageCoverage   = credentials.UsageCoverage
	UsageFilters              = usage.UsageFilters
	UsageRecord               = core.UsageRecord
	CollectorRunner           = usage.CollectorRunner
	usageRedactionOptions     = usage.RedactionOptions
	UserRecord                = core.UserRecord
	AvailableModelsResponse   = core.AvailableModelsResponse
	UserAPIKey                = users.UserAPIKey
	UserApiKeySummary         = users.UserApiKeySummary
	APIKeyQuotaStatus         = users.APIKeyQuotaStatus
	apiKeyPayload             = users.APIKeyPayload
	userAPIKeyBindPayload     = users.UserAPIKeyBindPayload
	userUsageSummary          = users.UserUsageSummary
	unboundAPIKeySummary      = users.UnboundAPIKeySummary
	unboundAPIKeyBindPayload  = users.UnboundAPIKeyBindPayload
	PlanRow                   = plans.PlanRow
	CurrentUserPlansResponse  = plans.CurrentUserPlansResponse
	PoolResourceWindow        = plans.PoolResourceWindow
	RouterRulesSnapshot       = plans.RouterRulesSnapshot
	RouterSyncStatusView      = plans.RouterSyncStatusView
	planMemberInput           = plans.PlanMemberInput
	planSavePayload           = plans.PlanSavePayload
	routerSyncUpdatePayload   = plans.RouterSyncUpdatePayload
	InspectionRow             = inspection.InspectionRow
	AccountInspectionRunner   = inspection.AccountInspectionRunner
	modelRequestTestResponse  = auth.ModelRequestTestResponse
	credentialUsageMatcher    = credentials.UsageMatcher
	credentialUsageAccumulator = credentials.UsageAccumulator
	archivedCredentialIdentity = credentials.ArchivedIdentity
	userInfo                  = usage.UserInfo
)

const (
	PlanBudgetWindowForecast = plans.PlanBudgetWindowForecast
	PlanBudgetFixed          = plans.PlanBudgetFixed
	PlanWindowNone           = plans.PlanWindowNone
	PlanWindow5h             = plans.PlanWindow5h
	PlanWindowWeekly         = plans.PlanWindowWeekly
	PlanWindowMonthly        = plans.PlanWindowMonthly
	PlanCycleFixedCycle      = plans.PlanCycleFixedCycle
	PlanCycleFollowResource  = plans.PlanCycleFollowResource
	PlanAllocationPercent    = plans.PlanAllocationPercent
	PlanAllocationFixed      = plans.PlanAllocationFixed
	planMaxLogs              = plans.PlanMaxLogs
	planFiveHourPeriodSeconds = plans.PlanFiveHourPeriodSeconds
)

func (a *App) invalidateConfigCache()                         { a.runtime().InvalidateConfigCache() }
func (a *App) loadConfig(ctx context.Context) (AppConfig, error) { return a.runtime().LoadConfig(ctx) }
func (a *App) saveConfig(ctx context.Context, cfg AppConfig) error { return a.runtime().SaveConfig(ctx, cfg) }
func (a *App) runMigrations(ctx context.Context) error        { return a.runtime().RunMigrations(ctx) }
func (a *App) cpaManagementRequest(ctx context.Context, method, path string, query url.Values, body any) (*http.Response, []byte, error) {
	return a.runtime().CPAManagementRequest(ctx, method, path, query, body)
}
func apiJSONValue(value any) any { return core.APIJSONValue(value) }
func writeJSON(w http.ResponseWriter, status int, value any)     { core.WriteJSON(w, status, value) }
func dbTime(t time.Time) string                                  { return core.DBTime(t) }
func apiDateTime(t time.Time) string                             { return core.APIDateTime(t) }
func parseDBTime(value string) (time.Time, bool)                 { return core.ParseDBTime(value) }
func parseInputTime(value string) (time.Time, bool)              { return core.ParseInputTime(value) }
func nullableString(value sql.NullString) *string                { return core.NullableString(value) }
func createSalt() (string, error)                                { return core.CreateSalt() }
func hashPassword(password, salt string) string                  { return core.HashPassword(password, salt) }
func hashAPIKey(apiKey string) string                            { return core.HashAPIKey(apiKey) }
func maskSecret(value *string) string                            { return core.MaskSecret(value) }
func setSessionCookie(w http.ResponseWriter, userID int, secret string) error { return core.SetSessionCookie(w, userID, secret) }
func mathRound(value float64, places int) float64                { return core.MathRound(value, places) }
func detectRepoRootFrom(cwd, executablePath string) (string, error) { return core.DetectRepoRootFrom(cwd, executablePath) }
func defaultConfig() (AppConfig, error)                          { return core.DefaultConfig() }
func providerIdentity(kind string, record providerRecord) string            { return providers.Identity(kind, record) }
func providerProbeRequest(kind string, p providerProbePayload) (map[string]any, error) { return providers.ProbeRequest(kind, p) }
const (
	modelBillingUnitToken   = pricing.ModelBillingUnitToken
	modelCatalogConcurrency = pricing.ModelCatalogConcurrency
)
type (
	modelCatalogAPIKey         = pricing.CatalogAPIKey
	modelCatalogListResult     = pricing.ModelCatalogListResult
	modelPriceSyncUnsupported  = pricing.SyncUnsupported
	modelPriceSyncCandidateSet = pricing.SyncCandidateSet
)
func (a *App) getPrice(ctx context.Context, id int) (ModelPrice, error)                 { return a.Pricing().GetPrice(ctx, id) }
func (a *App) modelCatalogAPIKeys(ctx context.Context) ([]modelCatalogAPIKey, error)    { return a.Pricing().ModelCatalogAPIKeys(ctx) }
func fetchModelCatalogLists(ctx context.Context, cfg AppConfig, bindings []modelCatalogAPIKey) []modelCatalogListResult {
	svc := pricing.NewService(nil, pricing.Deps{FetchAvailableModelItems: users.FetchAvailableModelItems})
	return svc.FetchModelCatalogLists(ctx, cfg, bindings)
}
func (a *App) listPrices(ctx context.Context) ([]ModelPrice, error)                      { return a.Pricing().ListPrices(ctx) }
func (a *App) priceMap(ctx context.Context) (map[[2]string]ModelPrice, error)            { return a.Pricing().PriceMap(ctx) }
func (a *App) createPrice(ctx context.Context, payload modelPricePayload) (ModelPrice, error) { return a.Pricing().CreatePrice(ctx, payload) }
func (a *App) updatePrice(ctx context.Context, id int, payload modelPricePayload) (ModelPrice, error) { return a.Pricing().UpdatePrice(ctx, id, payload) }
func (a *App) deletePrice(ctx context.Context, id int) error                             { return a.Pricing().DeletePrice(ctx, id) }
func (a *App) syncCurrentModelPrices(ctx context.Context, sources []pricecatalog.Source) (map[string]any, error) {
	return a.Pricing().SyncCurrentModelPrices(ctx, sources)
}
func (a *App) applySyncedModelPrices(ctx context.Context, items []ModelPriceCatalogItem, result pricecatalog.Result) (map[string]any, error) {
	return a.Pricing().ApplySyncedModelPrices(ctx, items, result)
}
func modelPriceReadyForBilling(price *ModelPrice) bool                 { return pricing.ModelPriceReadyForBilling(price) }
func normalizeLiteLLMProxyURL(value string) (string, error)            { return pricing.NormalizeLiteLLMProxyURL(value) }
func priceKey(provider, model string) [2]string                                          { return pricing.PriceKey(provider, model) }
func pricesByKey(prices []ModelPrice) map[[2]string]ModelPrice                           { return pricing.PricesByKey(prices) }
func recordCost(record UsageRecord, prices map[[2]string]ModelPrice) (float64, bool)     { return pricing.RecordCost(record, prices) }
func effectiveModelPrice(base ModelPrice, r UsageRecord) (ModelPrice, string)            { return pricing.EffectiveModelPrice(base, r) }
func usageServiceTier(raw string, provider, auth *string) *string                        { return pricing.UsageServiceTier(raw, provider, auth) }
func usagePricingProjectionSQL() string                                                  { return pricing.UsagePricingProjectionSQL() }
func usageAggregateInputTokens(record UsageRecord) int                                   { return pricing.UsageAggregateInputTokens(record) }
func usageAggregateTotalTokens(record UsageRecord) int                                   { return pricing.UsageAggregateTotalTokens(record) }
func nonNegativeTokens(tokens int) int                                                   { return pricing.NonNegativeTokens(tokens) }
func liteLLMHTTPClient(timeout time.Duration, proxyCfg LiteLLMProxyConfig) (*http.Client, error) {
	return pricing.LiteLLMHTTPClient(timeout, proxyCfg)
}
type (
	collectorState           = auth.CollectorState
	modelRequestTestPayload  = auth.ModelRequestTestPayload
)
const (
	modelRequestEndpointChatCompletions = auth.ModelRequestEndpointChatCompletions
	modelRequestEndpointResponses       = auth.ModelRequestEndpointResponses
	modelRequestEndpointClaudeMessages  = auth.ModelRequestEndpointClaudeMessages
)
func (a *App) collectorState(ctx context.Context) (collectorState, error) { return a.Auth().CollectorState(ctx) }
func (a *App) testCurrentUserModelRequest(ctx context.Context, user *AuthUser, payload modelRequestTestPayload) (modelRequestTestResponse, error) {
	return a.Auth().TestCurrentUserModelRequest(ctx, user, payload)
}
func modelRequestEndpointPath(endpoint string) string                  { return auth.ModelRequestEndpointPath(endpoint) }
func parseModelRequestTestResponse(endpoint string, payload []byte) (string, map[string]any, error) {
	return auth.ParseModelRequestTestResponse(endpoint, payload)
}
func (a *App) gateway() pool.CPAGateway                                { return a.runtime().Gateway() }
func (a *App) adapters() *pool.AdapterRegistry                         { return a.runtime().Adapters() }
func (a *App) credentialWindowUsage(ctx context.Context, item credentialItem, windows []map[string]any, observed time.Time) error {
	return a.Credentials().WindowUsage(ctx, item, windows, observed)
}
func credentialIdentity(m map[string]any) CredentialTarget                    { return credentials.Identity(m) }
func credentialSubscriptionPlan(m map[string]any, provider string) string     { return credentials.SubscriptionPlan(m, provider) }
func credentialTokenSubscriptionUntil(m map[string]any, provider string) *string {
	return credentials.TokenSubscriptionUntil(m, provider)
}
func credentialQuotaWindows(value any, provider string, out *[]map[string]any) {
	credentials.QuotaWindows(value, provider, out)
}
func archiveCredentialUsage(ctx context.Context, tx *sql.Tx, records []UsageRecord, prices map[[2]string]ModelPrice) error {
	return credentials.ArchiveUsage(ctx, tx, records, prices)
}
type (
	credentialModelsPayload    = credentials.ModelsPayload
	credentialWindowRange      = credentials.WindowRange
)
const credentialResetCreditsURL = credentials.ResetCreditsURL
func (a *App) credentialModels(ctx context.Context, item credentialItem) (any, error) {
	return a.Credentials().Models(ctx, item)
}
func (a *App) credentialUsage(ctx context.Context, items []credentialItem) (string, error) {
	return a.Credentials().Usage(ctx, items)
}
func (a *App) loadCredentialUsage(ctx context.Context, items []credentialItem) (credentialUsageCoverage, error) {
	return a.Credentials().LoadUsage(ctx, items)
}
func (a *App) accumulateCredentialDetails(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, totals *credentialUsageAccumulator, coverage *credentialUsageCoverage, prices map[[2]string]ModelPrice) error {
	return a.Credentials().AccumulateDetails(ctx, items, matcher, totals, coverage, prices)
}
func (a *App) loadCredentialRecent(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, where string, args []any, detailCounts []int) error {
	return a.Credentials().LoadRecent(ctx, items, matcher, where, args, detailCounts)
}
func credentialSubscriptionTime(value any) *string                  { return credentials.SubscriptionTime(value) }
func credentialLiveSubscription(raw any, provider string) (*string, *string) { return credentials.LiveSubscription(raw, provider) }
func credentialCreditsBalance(raw any, provider string) *float64    { return credentials.CreditsBalance(raw, provider) }
func newCredentialUsageMatcher(items []credentialItem) *credentialUsageMatcher { return credentials.NewUsageMatcher(items) }
func newCredentialUsageAccumulator(items []credentialItem) *credentialUsageAccumulator { return credentials.NewUsageAccumulator(items) }
func observedCredentialIdentity(record UsageRecord) archivedCredentialIdentity { return credentials.ObservedIdentity(record) }
func credentialWindowScope(item credentialItem, path string, window map[string]any) map[string]any {
	return credentials.WindowScope(item, path, window)
}
func (a *App) saveUsageMessage(ctx context.Context, raw []byte) (UsageRecord, bool, error) {
	return a.Usage().SaveUsageMessage(ctx, raw)
}
func (a *App) getUsageRecord(ctx context.Context, id int) (UsageRecord, error) {
	return a.Usage().GetUsageRecord(ctx, id)
}
func (a *App) archiveUsage(ctx context.Context, now time.Time) error {
	return a.Usage().ArchiveUsage(ctx, now)
}
func (a *App) usageDashboardResponse(ctx context.Context, filters UsageFilters, user *AuthUser, realtime bool, now time.Time) (map[string]any, error) {
	return a.Usage().DashboardResponse(ctx, filters, user, realtime, now)
}
func (a *App) snapshotUsageRecords(ctx context.Context, filters UsageFilters) ([]UsageRecord, error) {
	return a.Usage().SnapshotUsageRecords(ctx, filters)
}
func (a *App) statisticsUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]UsageRecord, error) {
	return a.Usage().StatisticsUsageRecords(ctx, filters, orderBy)
}
func (a *App) pagedUsageRecords(ctx context.Context, filters UsageFilters, page, pageSize int) ([]UsageRecord, error) {
	return a.Usage().PagedUsageRecords(ctx, filters, page, pageSize)
}
func (a *App) filteredUsageSummary(ctx context.Context, filters UsageFilters, prices map[[2]string]ModelPrice) (map[string]any, error) {
	return a.Usage().FilteredUsageSummary(ctx, filters, prices)
}
func (a *App) buildDailyUsageSnapshots(ctx context.Context, cutoff, now time.Time) error {
	return a.Usage().BuildDailyUsageSnapshots(ctx, cutoff, now)
}
func (a *App) refreshUsageSnapshots(ctx context.Context, now time.Time) (usage.SnapshotRefreshResult, error) {
	return a.Usage().RefreshUsageSnapshots(ctx, now)
}
func (a *App) snapshotLateUsage(ctx context.Context, record UsageRecord, now time.Time) error {
	return a.Usage().SnapshotLateUsage(ctx, record, now)
}
func (a *App) usageOptionsResponse(ctx context.Context, user *AuthUser, filters UsageFilters) (map[string]any, error) {
	return a.Usage().UsageOptionsResponse(ctx, user, filters)
}
func (a *App) normalizeSnapshotFilters(ctx context.Context, filters UsageFilters) (UsageFilters, error) {
	return a.Usage().NormalizeSnapshotFilters(ctx, filters)
}
func snapshotCutoff(now time.Time, days int) time.Time           { return usage.SnapshotCutoff(now, days) }
func snapshotDueDay(now time.Time, hhmm string) (string, error)  { return usage.SnapshotDueDay(now, hhmm) }
type (
	snapshotBucket      = usage.SnapshotBucket
	snapshotCharge      = usage.SnapshotCharge
)
func snapshotMidnight(now time.Time) time.Time                { return usage.SnapshotMidnight(now) }
func newPendingUsageAttempts() *usage.PendingUsageAttempts    { return usage.NewPendingUsageAttempts() }
func listItemFromRecord(record UsageRecord, users map[string]userInfo, prices map[[2]string]ModelPrice, redaction usageRedactionOptions) map[string]any {
	return usage.ListItemFromRecord(record, users, prices, redaction)
}
func usageSummaryFromRecords(filters UsageFilters, records []UsageRecord, prices map[[2]string]ModelPrice) map[string]any {
	return usage.UsageSummaryFromRecords(filters, records, prices)
}
func trendPointsFromRecords(filters UsageFilters, records []UsageRecord, prices map[[2]string]ModelPrice) []map[string]any {
	return usage.TrendPointsFromRecords(filters, records, prices)
}
func rankingFromRecords(records []UsageRecord, prices map[[2]string]ModelPrice, groupBy string, users map[string]userInfo) map[string]any {
	return usage.RankingFromRecords(records, prices, groupBy, users)
}
func distributionsFromRecords(records []UsageRecord, prices map[[2]string]ModelPrice) map[string]any {
	return usage.DistributionsFromRecords(records, prices)
}
func defaultTodayRange() (time.Time, time.Time)          { return usage.DefaultTodayRange() }
func usageRecordCount(r UsageRecord) int                 { return usage.RecordCount(r) }
func normalizeUsage(raw []byte) (usage.NormalizedUsage, error) { return usage.NormalizeUsage(raw) }
func NewCollectorRunner(a *App) *CollectorRunner         { return usage.NewCollectorRunner(a.Usage()) }
func (a *App) getUser(ctx context.Context, id int) (UserRecord, error)  { return a.Users().GetUser(ctx, id) }
func (a *App) userByUsername(ctx context.Context, username string) (UserRecord, error) {
	return a.Users().UserByUsername(ctx, username)
}
func (a *App) getAPIKey(ctx context.Context, apiKeyHash string) (UserAPIKey, error) {
	return a.Users().GetAPIKey(ctx, apiKeyHash)
}
func (a *App) apiKeyQuotaStatus(ctx context.Context, hash string) (APIKeyQuotaStatus, error) {
	return a.Users().APIKeyQuotaStatus(ctx, hash)
}
func (a *App) updateAPIKeyQuota(ctx context.Context, userID int, hash string, limit *float64) (UserApiKeySummary, error) {
	return a.Users().UpdateAPIKeyQuota(ctx, userID, hash, limit)
}
func (a *App) recoverQuotaCharges(ctx context.Context) error            { return a.Users().RecoverQuotaCharges(ctx) }
func (a *App) syncAPIKeyQuotas(ctx context.Context, onlyID string) error { return a.Users().SyncAPIKeyQuotas(ctx, onlyID) }
func (a *App) createAPIKeyForUser(ctx context.Context, userID int, username string, payload apiKeyPayload) (UserApiKeySummary, error) {
	return a.Users().CreateAPIKeyForUser(ctx, userID, username, payload)
}
func (a *App) updateCurrentUserAPIKey(ctx context.Context, user *AuthUser, apiKeyHash string, payload apiKeyPayload) (UserApiKeySummary, error) {
	return a.Users().UpdateCurrentUserAPIKey(ctx, user, apiKeyHash, payload)
}
func (a *App) deleteCurrentUserAPIKey(ctx context.Context, user *AuthUser, apiKeyHash string) error {
	return a.Users().DeleteCurrentUserAPIKey(ctx, user, apiKeyHash)
}
func (a *App) bindUserAPIKey(ctx context.Context, userID int, payload userAPIKeyBindPayload) (UserApiKeySummary, error) {
	return a.Users().BindUserAPIKey(ctx, userID, payload)
}
func (a *App) disableUser(ctx context.Context, id int) error            { return a.Users().DisableUser(ctx, id) }
func (a *App) enableUser(ctx context.Context, id int) error             { return a.Users().EnableUser(ctx, id) }
func (a *App) availableModelsForUser(ctx context.Context, userID int) (AvailableModelsResponse, error) {
	return a.Users().AvailableModelsForUser(ctx, userID)
}
func (a *App) streamUserUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	return a.Users().StreamUserUsageSummaries(ctx)
}
func (a *App) unboundAPIKeyHistory(ctx context.Context) (map[string]unboundAPIKeySummary, error) {
	return a.Users().UnboundAPIKeyHistory(ctx)
}
func (a *App) unboundAPIKeys(ctx context.Context) ([]unboundAPIKeySummary, error) {
	return a.Users().UnboundAPIKeys(ctx)
}
func (a *App) deleteUnboundAPIKey(ctx context.Context, hash string) error {
	return a.Users().DeleteUnboundAPIKey(ctx, hash)
}
func (a *App) bindUnboundAPIKey(ctx context.Context, hash string, payload unboundAPIKeyBindPayload) error {
	return a.Users().BindUnboundAPIKey(ctx, hash, payload)
}
func sameUnboundRemoteKeys(left, right []string) bool                   { return users.SameUnboundRemoteKeys(left, right) }
const (
	generatedAPIKeyPrefix = users.GeneratedAPIKeyPrefix
	generatedAPIKeyLength = users.GeneratedAPIKeyLength
)
func (a *App) userUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	return a.Users().UserUsageSummaries(ctx)
}
func (a *App) ensurePoolResourceExists(ctx context.Context, res pool.PoolResource) error {
	return a.Plans().EnsurePoolResourceExists(ctx, res)
}
func (a *App) syncPoolResources(ctx context.Context) ([]pool.PoolResource, error) {
	return a.Plans().SyncPoolResources(ctx)
}
func (a *App) loadPoolResourceByKey(ctx context.Context, key string) (pool.PoolResource, bool, error) {
	return a.Plans().LoadPoolResourceByKey(ctx, key)
}
func (a *App) loadPoolResourceWindowsMap(ctx context.Context) (map[string]map[string]PoolResourceWindow, []PoolResourceWindow, error) {
	return a.Plans().LoadPoolResourceWindowsMap(ctx)
}
func (a *App) observePoolResourceWindows(ctx context.Context, res pool.PoolResource, windows []pool.ObservedWindow, curCosts, prevCosts map[string]float64, observed time.Time) error {
	return a.Plans().ObservePoolResourceWindows(ctx, res, windows, curCosts, prevCosts, observed)
}
func (a *App) observeCredentialWindowForecast(ctx context.Context, item credentialItem, windows []map[string]any, observed time.Time) {
	a.Plans().ObserveCredentialWindowForecast(ctx, item, windows, observed)
}
func (a *App) createPlan(ctx context.Context, payload planSavePayload) (PlanRow, error) {
	return a.Plans().CreatePlan(ctx, payload)
}
func (a *App) getPlanRow(ctx context.Context, planID int) (PlanRow, error) {
	return a.Plans().GetPlanRow(ctx, planID)
}
func (a *App) reconcileAllPlans(ctx context.Context, forceNoTolerance bool, reason string) (int, error) {
	return a.Plans().ReconcileAllPlans(ctx, forceNoTolerance, reason)
}
func (a *App) currentUserPlansSummary(ctx context.Context, userID int) (CurrentUserPlansResponse, error) {
	return a.Plans().CurrentUserPlansSummary(ctx, userID)
}
func (a *App) ensureRouterSyncSettings(ctx context.Context) (plans.RouterSyncSettingsRecord, error) {
	return a.Plans().EnsureRouterSyncSettings(ctx)
}
func (a *App) updateRouterSyncSettings(ctx context.Context, payload routerSyncUpdatePayload) (RouterSyncStatusView, error) {
	return a.Plans().UpdateRouterSyncSettings(ctx, payload)
}
func (a *App) pushRouterRulesNow(ctx context.Context) (RouterSyncStatusView, error) {
	return a.Plans().PushRouterRulesNow(ctx)
}
func (a *App) buildRouterRulesSnapshot(ctx context.Context) (RouterRulesSnapshot, error) {
	return a.Plans().BuildRouterRulesSnapshot(ctx)
}
func (a *App) insertPlanLogTx(
	ctx context.Context,
	tx *sql.Tx,
	planID int,
	planName string,
	userID int,
	username string,
	action string,
	prevBal, targetBal, newBal *float64,
	delta, sharePercent, consumedUSD, planPoolUSD float64,
	cycleKey, reason, nowStr string,
) {
	a.Plans().InsertPlanLogTx(ctx, tx, planID, planName, userID, username, action, prevBal, targetBal, newBal, delta, sharePercent, consumedUSD, planPoolUSD, cycleKey, reason, nowStr)
}
func cpaCallerScope(apiKey string) string { return plans.CPACallerScope(apiKey) }
func (a *App) ensureInspectionRunner(ctx context.Context) *AccountInspectionRunner {
	return a.Inspection().EnsureRunner(ctx)
}
