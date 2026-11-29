package plans

import (
	"context"
	"database/sql"
	"net/http"
	"sync"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/usage"
	"cpa-pool/backend/internal/app/users"
	"cpa-pool/backend/internal/pool"
)

type Deps struct {
	Credentials *credentials.Service
	Usage       *usage.Service
	Users       *users.Service

	RecordInspectionActivity func(authIndex, requestID string)
}

type Service struct {
	rt   *core.Runtime
	deps Deps

	runnerMu sync.RWMutex
	runner   *PlanRunner

	routerCacheMu    sync.RWMutex
	routerCache      *cachedRouterSnapshot
	routerCacheGen   uint64
	routerPushMu     sync.Mutex
	routerPushCh     chan struct{}
	routerPushCancel context.CancelFunc
	routerPushWG     sync.WaitGroup
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

func (svc *Service) SetRunner(r *PlanRunner) {
	svc.runnerMu.Lock()
	svc.runner = r
	svc.runnerMu.Unlock()
}

func (svc *Service) wakeRunner() {
	svc.runnerMu.RLock()
	r := svc.runner
	svc.runnerMu.RUnlock()
	if r != nil {
		r.Wake()
	}
}

func (svc *Service) HandlePlans(w http.ResponseWriter, r *http.Request) error {
	return svc.handlePlans(w, r)
}

func (svc *Service) HandleCurrentUserPlans(w http.ResponseWriter, r *http.Request) error {
	return svc.handleCurrentUserPlans(w, r)
}

func (svc *Service) HandlePool(w http.ResponseWriter, r *http.Request) error {
	return svc.handlePool(w, r)
}

func (svc *Service) HandleInternalRouterRules(w http.ResponseWriter, r *http.Request) error {
	return svc.handleInternalRouterRules(w, r)
}

func (svc *Service) UpsertPoolResources(ctx context.Context, resources []pool.PoolResource, markMissingKinds map[string]bool) error {
	return svc.upsertPoolResources(ctx, resources, markMissingKinds)
}

func (svc *Service) EnsurePoolResourceExists(ctx context.Context, res pool.PoolResource) error {
	return svc.ensurePoolResourceExists(ctx, res)
}

func (svc *Service) SyncPoolResources(ctx context.Context) ([]pool.PoolResource, error) {
	return svc.syncPoolResources(ctx)
}

func (svc *Service) LoadPoolResourceByKey(ctx context.Context, key string) (pool.PoolResource, bool, error) {
	return svc.loadPoolResourceByKey(ctx, key)
}

func (svc *Service) LoadPoolResourceWindowsMap(ctx context.Context) (map[string]map[string]PoolResourceWindow, []PoolResourceWindow, error) {
	return svc.loadPoolResourceWindowsMap(ctx)
}

func (svc *Service) ObservePoolResourceWindows(ctx context.Context, res pool.PoolResource, windows []pool.ObservedWindow, curCosts, prevCosts map[string]float64, observed time.Time) error {
	return svc.observePoolResourceWindows(ctx, res, windows, curCosts, prevCosts, observed)
}

func (svc *Service) ObserveCredentialWindowForecast(ctx context.Context, item credentials.Item, windows []map[string]any, observed time.Time) {
	svc.observeCredentialWindowForecast(ctx, item, windows, observed)
}

func (svc *Service) ApplyPlanChargeWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	return svc.applyPlanChargeWithPrices(ctx, record, cachedPrices)
}

func (svc *Service) SettleUsageAfterInsertWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	return svc.settleUsageAfterInsertWithPrices(ctx, record, cachedPrices)
}

func (svc *Service) LoadUserPlansBriefMap(ctx context.Context) (map[int][]core.UserPlanBrief, error) {
	return svc.loadUserPlansBriefMap(ctx)
}

func (svc *Service) CurrentUserPlansSummary(ctx context.Context, userID int) (CurrentUserPlansResponse, error) {
	return svc.currentUserPlansSummary(ctx, userID)
}

func (svc *Service) CreatePlan(ctx context.Context, payload PlanSavePayload) (PlanRow, error) {
	return svc.createPlan(ctx, payload)
}

func (svc *Service) UpdatePlan(ctx context.Context, planID int, payload PlanSavePayload) (PlanRow, error) {
	return svc.updatePlan(ctx, planID, payload)
}

func (svc *Service) GetPlanRow(ctx context.Context, planID int) (PlanRow, error) {
	return svc.getPlanRow(ctx, planID)
}

func (svc *Service) ReconcileAllPlans(ctx context.Context, forceNoTolerance bool, reason string) (int, error) {
	return svc.reconcileAllPlans(ctx, forceNoTolerance, reason)
}

func (svc *Service) InvalidateRouterSnapshotCache() {
	svc.invalidateRouterSnapshotCache()
}

func (svc *Service) BumpRouterRulesAndPushAsync(ctx context.Context) {
	svc.bumpRouterRulesAndPushAsync(ctx)
}

func (svc *Service) StopRouterPushWorker() {
	svc.stopRouterPushWorker()
}

func (svc *Service) EnsureRouterSyncSettings(ctx context.Context) (RouterSyncSettingsRecord, error) {
	return svc.ensureRouterSyncSettings(ctx)
}

func (svc *Service) UpdateRouterSyncSettings(ctx context.Context, payload RouterSyncUpdatePayload) (RouterSyncStatusView, error) {
	return svc.updateRouterSyncSettings(ctx, payload)
}

func (svc *Service) PushRouterRulesNow(ctx context.Context) (RouterSyncStatusView, error) {
	return svc.pushRouterRulesNow(ctx)
}

func (svc *Service) BuildRouterRulesSnapshot(ctx context.Context) (RouterRulesSnapshot, error) {
	return svc.buildRouterRulesSnapshot(ctx)
}

func (svc *Service) InsertPlanLogTx(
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
	svc.insertPlanLogTx(ctx, tx, planID, planName, userID, username, action, prevBal, targetBal, newBal, delta, sharePercent, consumedUSD, planPoolUSD, cycleKey, reason, nowStr)
}

func CPACallerScope(apiKey string) string {
	return cpaCallerScope(apiKey)
}

const (
	PlanMaxLogs               = planMaxLogs
	PlanFiveHourPeriodSeconds = planFiveHourPeriodSeconds
)

type (
	PlanMemberInput          = planMemberInput
	PlanSavePayload          = planSavePayload
	RouterSyncSettingsRecord = routerSyncSettingsRecord
	RouterSyncUpdatePayload  = routerSyncUpdatePayload
)
