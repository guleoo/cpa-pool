package app

import (
	"context"
	"database/sql"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"cpa-pool/backend/internal/app/auth"
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/inspection"
	"cpa-pool/backend/internal/app/plans"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/providers"
	"cpa-pool/backend/internal/app/usage"
	"cpa-pool/backend/internal/app/users"
	"cpa-pool/backend/internal/app/web"
	"cpa-pool/backend/internal/pool"
	"cpa-pool/backend/internal/pricecatalog"
	"cpa-pool/backend/internal/security"

	"github.com/robfig/cron/v3"
)

const defaultCPAURL = core.DefaultCPAURL

var appTimeLocation = core.TimeLocation

// Re-export shared core types for backward compatibility across package callers and tests.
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
	usageComputedCost         = core.UsageComputedCost
	CollectorRunner           = usage.CollectorRunner
	UsageSnapshotRunner       = usage.UsageSnapshotRunner
	usageRedactionOptions     = usage.RedactionOptions
	usageAccessScope          = usage.AccessScope
	UserRecord                = core.UserRecord
	UserPlanBrief             = core.UserPlanBrief
	AvailableModelSource      = core.AvailableModelSource
	AvailableModelPrice       = core.AvailableModelPrice
	AvailableModelItem        = core.AvailableModelItem
	AvailableModelKeyError    = core.AvailableModelKeyError
	AvailableModelsResponse   = core.AvailableModelsResponse
	UserAPIKey                = users.UserAPIKey
	UserApiKeySummary         = users.UserApiKeySummary
	UserSummaryResponse       = users.UserSummaryResponse
	APIKeyQuotaStatus         = users.APIKeyQuotaStatus
	APIKeyQuotaRunner         = users.APIKeyQuotaRunner
	apiKeyPayload             = users.APIKeyPayload
	userAPIKeyBindPayload     = users.UserAPIKeyBindPayload
	userUsageSummary          = users.UserUsageSummary
	unboundAPIKeySummary      = users.UnboundAPIKeySummary
	unboundAPIKeyBindPayload  = users.UnboundAPIKeyBindPayload
	PlanRow                   = plans.PlanRow
	PlanMemberRow             = plans.PlanMemberRow
	PlanLogItem               = plans.PlanLogItem
	PlanUserOption            = plans.PlanUserOption
	PlanResourcesResponse     = plans.PlanResourcesResponse
	PlansStateResponse        = plans.PlansStateResponse
	CurrentUserPlansResponse  = plans.CurrentUserPlansResponse
	PlanRunner                = plans.PlanRunner
	PoolResourceWindow        = plans.PoolResourceWindow
	PoolResourceView          = plans.PoolResourceView
	RouterRuleTarget          = plans.RouterRuleTarget
	RouterKeyRule             = plans.RouterKeyRule
	RouterRulesSnapshot       = plans.RouterRulesSnapshot
	RouterSyncStatusView      = plans.RouterSyncStatusView
	planMemberInput           = plans.PlanMemberInput
	planSavePayload           = plans.PlanSavePayload
	routerSyncUpdatePayload   = plans.RouterSyncUpdatePayload
	InspectionIdentity        = inspection.InspectionIdentity
	InspectionOverride        = inspection.InspectionOverride
	InspectionConfig          = inspection.InspectionConfig
	InspectionOwner           = inspection.InspectionOwner
	InspectionEvent           = inspection.InspectionEvent
	InspectionRow             = inspection.InspectionRow
	InspectionStateResponse   = inspection.InspectionStateResponse
	AccountInspectionRunner   = inspection.AccountInspectionRunner
)

const (
	PlanBudgetWindowForecast = plans.PlanBudgetWindowForecast
	PlanBudgetFixed          = plans.PlanBudgetFixed
	PlanWindowNone           = plans.PlanWindowNone
	PlanWindow5h             = plans.PlanWindow5h
	PlanWindowDaily          = plans.PlanWindowDaily
	PlanWindowWeekly         = plans.PlanWindowWeekly
	PlanWindowMonthly        = plans.PlanWindowMonthly
	PlanCycleOneTime         = plans.PlanCycleOneTime
	PlanCycleFixedCycle      = plans.PlanCycleFixedCycle
	PlanCycleFollowResource  = plans.PlanCycleFollowResource
	PlanAllocationPercent    = plans.PlanAllocationPercent
	PlanAllocationFixed      = plans.PlanAllocationFixed
	planMaxLogs              = plans.PlanMaxLogs
	planFiveHourPeriodSeconds = plans.PlanFiveHourPeriodSeconds
)

type App struct {
	rt *core.Runtime

	authSvc        *auth.Service
	pricingSvc     *pricing.Service
	providersSvc   *providers.Service
	credentialsSvc *credentials.Service
	usageSvc       *usage.Service
	usersSvc       *users.Service
	plansSvc       *plans.Service
	inspectionSvc  *inspection.Service

	db       *sql.DB
	dbPath   string
	repoRoot string
	dataDir  string

	keyQuotas  *APIKeyQuotaRunner
	snapshots  *UsageSnapshotRunner
	collector  *CollectorRunner
	inspection *AccountInspectionRunner
	plans      *PlanRunner
}

func (a *App) runtime() *core.Runtime {
	if a.rt == nil {
		a.rt = &core.Runtime{
			DB:       a.db,
			DBPath:   a.dbPath,
			RepoRoot: a.repoRoot,
			DataDir:  a.dataDir,
			PoolReg:  pool.NewDefaultRegistry(),
		}
	}
	return a.rt
}

func (a *App) readConn() *sql.DB {
	return a.runtime().ReadConn()
}

func (a *App) bumpUsageRev() {
	a.runtime().BumpUsageRev()
}

func New() (*App, error) {
	return NewWithOptions(context.Background(), NewOptions{
		Migrate:         true,
		StartBackground: true,
	})
}

func NewWithOptions(ctx context.Context, options NewOptions) (*App, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	paths, err := core.ResolveRuntimePaths()
	if err != nil {
		return nil, err
	}
	if options.RequireReady && !options.Migrate {
		if _, err := core.CheckStartupPaths(ctx, paths); err != nil {
			return nil, err
		}
	}
	db, err := core.OpenRuntimeDB(paths, false)
	if err != nil {
		return nil, err
	}

	frontendDist, frontendEnv := core.FrontendDistDir(paths.RepoRoot)
	frontendFS, _ := web.DistFS()
	rt := &core.Runtime{
		DB:           db,
		DBPath:       paths.DBPath,
		RepoRoot:     paths.RepoRoot,
		DataDir:      paths.DataDir,
		FrontendDist: frontendDist,
		FrontendFS:   frontendFS,
		FrontendEnv:  frontendEnv,
		PoolReg:      pool.NewDefaultRegistry(),
	}
	app := &App{
		rt:       rt,
		db:       db,
		dbPath:   paths.DBPath,
		repoRoot: paths.RepoRoot,
		dataDir:  paths.DataDir,
	}
	rt.OnConfigSaved = func() {
		if app.collector != nil {
			app.collector.SignalPending()
		}
	}
	rt.OnRouterInvalidate = func() {
		if app.plansSvc != nil {
			app.plansSvc.InvalidateRouterSnapshotCache()
		}
	}
	rt.OnRouterDirty = func(c context.Context) {
		if app.plansSvc != nil {
			app.plansSvc.BumpRouterRulesAndPushAsync(c)
		}
	}
	rt.ParseAuthFiles = credentials.ParseRawAuthFilesPayload

	app.authSvc = auth.NewService(rt, auth.Deps{
		GetAPIKey: func(c context.Context, apiKeyHash string) (auth.APIKeyTestInfo, error) {
			k, err := app.usersSvc.GetAPIKey(c, apiKeyHash)
			if err != nil {
				return auth.APIKeyTestInfo{}, err
			}
			return auth.APIKeyTestInfo{
				UserID:         k.UserID,
				APIKey:         k.APIKey,
				QuotaExhausted: k.Quota.Exhausted,
			}, nil
		},
	})
	app.providersSvc = providers.NewService(rt, providers.Deps{
		UpsertPoolResources: func(c context.Context, resources []pool.PoolResource, markMissingKinds map[string]bool) error {
			return app.plansSvc.UpsertPoolResources(c, resources, markMissingKinds)
		},
	})
	app.pricingSvc = pricing.NewService(rt, pricing.Deps{
		StrictUnboundRemoteAPIKeys: func(c context.Context, cfg core.AppConfig) ([]string, error) {
			return app.usersSvc.StrictUnboundRemoteAPIKeys(c, cfg)
		},
		APIKeyQuotaAvailable: func(c context.Context, apiKeyHash string) (bool, error) {
			return app.usersSvc.APIKeyQuotaAvailable(c, apiKeyHash)
		},
		FetchAvailableModelItems: users.FetchAvailableModelItems,
		ParseAvailableModel:      users.ParseAvailableModel,
		MergeAvailableModel:      users.MergeAvailableModel,
	})
	app.credentialsSvc = credentials.NewService(rt, credentials.Deps{
		Pricing: app.pricingSvc,
		EnsurePoolResourceExists: func(c context.Context, res pool.PoolResource) error {
			return app.plansSvc.EnsurePoolResourceExists(c, res)
		},
		ObserveCredentialWindowForecast: func(c context.Context, item credentials.Item, windows []map[string]any, observed time.Time) {
			app.plansSvc.ObserveCredentialWindowForecast(c, item, windows, observed)
		},
	})
	app.usageSvc = usage.NewService(rt, usage.Deps{
		Auth:        app.authSvc,
		Pricing:     app.pricingSvc,
		Credentials: app.credentialsSvc,
		AllUsers: func(c context.Context) ([]core.UserRecord, error) {
			return app.usersSvc.AllUsers(c)
		},
		GetUser: func(c context.Context, id int) (core.UserRecord, error) {
			return app.usersSvc.GetUser(c, id)
		},
		DisplayUserName: users.DisplayUserName,
		ApplyQuotaChargeWithPrices: func(c context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
			return app.usersSvc.ApplyQuotaChargeWithPrices(c, record, cachedPrices)
		},
		ApplyAPIKeyQuotaChargeWithPrices: func(c context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
			return app.usersSvc.ApplyAPIKeyQuotaChargeWithPrices(c, record, cachedPrices)
		},
		SettleUsageAfterInsertWithPrices: func(c context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
			return app.plansSvc.SettleUsageAfterInsertWithPrices(c, record, cachedPrices)
		},
	})
	app.usersSvc = users.NewService(rt, users.Deps{
		Auth:    app.authSvc,
		Pricing: app.pricingSvc,
		Usage:   app.usageSvc,
		ApplyPlanChargeWithPrices: func(c context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
			return app.plansSvc.ApplyPlanChargeWithPrices(c, record, cachedPrices)
		},
		LoadUserPlansBriefMap: func(c context.Context) (map[int][]core.UserPlanBrief, error) {
			return app.plansSvc.LoadUserPlansBriefMap(c)
		},
	})
	app.plansSvc = plans.NewService(rt, plans.Deps{
		Credentials: app.credentialsSvc,
		Usage:       app.usageSvc,
		Users:       app.usersSvc,
		RecordInspectionActivity: func(authIndex, requestID string) {
			if app.inspectionSvc != nil {
				app.inspectionSvc.RecordActivity(authIndex, requestID)
			}
		},
	})
	app.inspectionSvc = inspection.NewService(rt, inspection.Deps{
		Credentials: app.credentialsSvc,
		Plans:       app.plansSvc,
	})

	if options.Migrate {
		if err := rt.RunMigrations(ctx); err != nil {
			db.Close()
			return nil, err
		}
	}
	if options.RequireReady {
		if _, err := core.CheckDatabaseReady(ctx, db, paths.DBPath); err != nil {
			db.Close()
			return nil, err
		}
	}
	if readDB, readErr := core.OpenRuntimeDB(paths, true); readErr == nil {
		rt.ReadDB = readDB
	}
	if _, err := rt.LoadConfig(ctx); err != nil {
		rt.CloseDB()
		return nil, err
	}
	if options.StartBackground {
		app.startBackground(ctx)
	}
	return app, nil
}

func (a *App) startBackground(ctx context.Context) {
	a.keyQuotas = users.NewAPIKeyQuotaRunner(a.usersSvc)
	a.keyQuotas.Start(ctx)
	a.snapshots = usage.NewSnapshotRunner(a.usageSvc)
	a.snapshots.Start(ctx)
	a.collector = usage.NewCollectorRunner(a.usageSvc)
	a.collector.Start()
	a.inspection = a.inspectionSvc.Start(ctx)
	a.plans = plans.NewPlanRunner(a.plansSvc)
	a.plans.Start(ctx)
}

func (a *App) Close() {
	if a.plans != nil {
		a.plans.Stop()
	}
	if a.plansSvc != nil {
		a.plansSvc.StopRouterPushWorker()
	}
	if a.inspectionSvc != nil {
		a.inspectionSvc.Stop()
	}
	if a.keyQuotas != nil {
		a.keyQuotas.Stop()
	}
	if a.snapshots != nil {
		a.snapshots.Stop()
	}
	if a.collector != nil {
		a.collector.Stop()
	}
	if a.credentialsSvc != nil {
		a.credentialsSvc.Close()
	}
	if a.rt != nil {
		a.rt.CloseDB()
	} else if a.db != nil {
		a.db.Close()
	}
}

func (a *App) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", a.wrap(func(w http.ResponseWriter, r *http.Request) error {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return nil
	}))
	mux.HandleFunc("GET /api/ready", a.wrap(func(w http.ResponseWriter, r *http.Request) error {
		report, err := a.Readiness(r.Context())
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not_ready",
				"detail": map[string]string{
					"code":    "startup_check_failed",
					"message": err.Error(),
				},
			})
			return nil
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":          "ready",
			"current_version": report.CurrentVersion,
			"target_version":  report.TargetVersion,
		})
		return nil
	}))
	mux.HandleFunc("/api/auth/", a.wrap(a.authSvc.HandleAuth))
	mux.HandleFunc("/api/settings", a.wrap(a.authSvc.HandleSettings))
	mux.HandleFunc("GET /api/settings/ui", a.wrap(a.authSvc.HandleUISettings))
	mux.HandleFunc("/api/collector/status", a.wrap(a.authSvc.HandleCollectorStatus))
	mux.HandleFunc("/api/usage/", a.wrap(a.usageSvc.HandleUsage))
	mux.HandleFunc("POST /api/usage/snapshots/refresh", a.wrap(a.usageSvc.HandleRefreshUsageSnapshots))
	mux.HandleFunc("/api/providers", a.wrap(a.providersSvc.HandleProviders))
	mux.HandleFunc("/api/providers/", a.wrap(a.providersSvc.HandleProviders))
	mux.HandleFunc("/api/credentials", a.wrap(a.credentialsSvc.HandleCredentials))
	mux.HandleFunc("/api/credentials/", a.wrap(a.credentialsSvc.HandleCredentials))
	mux.HandleFunc("/api/model-prices", a.wrap(a.pricingSvc.HandleModelPrices))
	mux.HandleFunc("/api/model-prices/", a.wrap(a.pricingSvc.HandleModelPriceByPath))
	mux.HandleFunc("/api/users", a.wrap(a.usersSvc.HandleUsers))
	mux.HandleFunc("/api/users/", a.wrap(a.usersSvc.HandleUserByPath))
	mux.HandleFunc("/api/account/plans", a.wrap(a.plansSvc.HandleCurrentUserPlans))
	mux.HandleFunc("/api/api-keys", a.wrap(a.usersSvc.HandleCurrentUserAPIKeys))
	mux.HandleFunc("/api/api-keys/", a.wrap(a.usersSvc.HandleCurrentUserAPIKeyByHash))
	mux.HandleFunc("/api/account/models", a.wrap(a.usersSvc.HandleAvailableModels))
	mux.HandleFunc("/api/account/model-request/test", a.wrap(a.authSvc.HandleCurrentModelRequestTest))
	mux.HandleFunc("/api/account/model-request", a.wrap(a.authSvc.HandleCurrentModelRequestGuide))
	mux.HandleFunc("/api/account-inspection/", a.wrap(a.inspectionSvc.HandleAccountInspection))
	mux.HandleFunc("/api/pool/", a.wrap(a.plansSvc.HandlePool))
	mux.HandleFunc("/api/plans", a.wrap(a.plansSvc.HandlePlans))
	mux.HandleFunc("/api/plans/", a.wrap(a.plansSvc.HandlePlans))
	mux.HandleFunc("/api/internal/router-rules", a.wrap(a.plansSvc.HandleInternalRouterRules))
	mux.HandleFunc("/", a.wrap(a.handleSPA))
	return core.WithCompression(core.WithCORS(mux))
}

type handlerFunc = core.HandlerFunc

func (a *App) wrap(fn handlerFunc) http.HandlerFunc { return core.Wrap(fn) }

func (a *App) handleSPA(w http.ResponseWriter, r *http.Request) error {
	if len(r.URL.Path) >= 5 && r.URL.Path[:5] == "/api/" {
		return notFoundError("Not Found")
	}
	rt := a.runtime()
	if rt.FrontendEnv {
		served, err := a.serveExternalSPA(w, r)
		if err != nil || served {
			return err
		}
		return a.serveFrontendNotBuilt(w)
	}
	if rt.FrontendFS != nil {
		served, err := a.serveEmbeddedSPA(w, r)
		if err != nil || served {
			return err
		}
	}
	served, err := a.serveExternalSPA(w, r)
	if err != nil || served {
		return err
	}
	return a.serveFrontendNotBuilt(w)
}

func (a *App) serveExternalSPA(w http.ResponseWriter, r *http.Request) (bool, error) {
	rt := a.runtime()
	requested := core.CleanSPAPath(r.URL.Path)
	if requested != "" {
		staticPath := filepath.Join(rt.FrontendDist, filepath.FromSlash(requested))
		if core.InsideDir(rt.FrontendDist, staticPath) {
			if info, err := os.Stat(staticPath); err == nil && !info.IsDir() {
				core.ServeExternalStaticFile(w, r, staticPath, requested)
				return true, nil
			}
		}
	}
	indexPath := filepath.Join(rt.FrontendDist, "index.html")
	if _, err := os.Stat(indexPath); err == nil {
		core.ServeExternalStaticFile(w, r, indexPath, "index.html")
		return true, nil
	}
	return false, nil
}

func (a *App) serveEmbeddedSPA(w http.ResponseWriter, r *http.Request) (bool, error) {
	rt := a.runtime()
	requested := core.CleanSPAPath(r.URL.Path)
	if requested != "" && fs.ValidPath(requested) {
		if info, err := fs.Stat(rt.FrontendFS, requested); err == nil && !info.IsDir() {
			return true, core.ServeEmbeddedStaticFile(w, r, rt.FrontendFS, requested)
		}
	}
	if _, err := fs.Stat(rt.FrontendFS, "index.html"); err == nil {
		return true, core.ServeEmbeddedStaticFile(w, r, rt.FrontendFS, "index.html")
	}
	return false, nil
}

func (a *App) serveFrontendNotBuilt(w http.ResponseWriter) error {
	writeJSON(w, http.StatusOK, map[string]string{"status": "frontend_not_built"})
	return nil
}

// Transitional delegation helpers into core.Runtime while domain modules are extracted.
func (a *App) invalidateConfigCache()                         { a.runtime().InvalidateConfigCache() }
func (a *App) loadConfig(ctx context.Context) (AppConfig, error) { return a.runtime().LoadConfig(ctx) }
func (a *App) saveConfig(ctx context.Context, cfg AppConfig) error { return a.runtime().SaveConfig(ctx, cfg) }
func (a *App) runMigrations(ctx context.Context) error        { return a.runtime().RunMigrations(ctx) }
func (a *App) currentUser(ctx context.Context, r *http.Request) (*AuthUser, error) { return a.runtime().CurrentUser(ctx, r) }
func (a *App) readyUser(ctx context.Context, r *http.Request) (*AuthUser, error)   { return a.runtime().ReadyUser(ctx, r) }
func (a *App) adminUser(ctx context.Context, r *http.Request) (*AuthUser, error)   { return a.runtime().AdminUser(ctx, r) }
func (a *App) cpaManagementRequest(ctx context.Context, method, path string, query url.Values, body any) (*http.Response, []byte, error) {
	return a.runtime().CPAManagementRequest(ctx, method, path, query, body)
}
func (a *App) cpaManagementRawRequest(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType string) (*http.Response, []byte, error) {
	return a.runtime().CPAManagementRawRequest(ctx, method, path, query, body, contentType)
}
func (a *App) recordCPAVersion(targetURL string, resp *http.Response) string { return a.runtime().RecordCPAVersion(targetURL, resp) }
func (a *App) clearCPAVersionCache()                                         { a.runtime().ClearCPAVersionCache() }
func (a *App) resolveCPAVersion(ctx context.Context, cfg AppConfig, forceRefresh bool) string {
	return a.runtime().ResolveCPAVersion(ctx, cfg, forceRefresh)
}
func (a *App) apiKeySyncConfig(ctx context.Context) (AppConfig, error)     { return a.runtime().APIKeySyncConfig(ctx) }
func (a *App) addRemoteAPIKey(ctx context.Context, apiKey string) error    { return a.runtime().AddRemoteAPIKey(ctx, apiKey) }
func (a *App) addRemoteAPIKeyWithConfig(ctx context.Context, cfg AppConfig, apiKey string) error {
	return a.runtime().AddRemoteAPIKeyWithConfig(ctx, cfg, apiKey)
}
func (a *App) removeRemoteAPIKeyHash(ctx context.Context, apiKeyHash string) error {
	return a.runtime().RemoveRemoteAPIKeyHash(ctx, apiKeyHash)
}
func (a *App) removeRemoteAPIKeyHashWithConfig(ctx context.Context, cfg AppConfig, apiKeyHash string) error {
	return a.runtime().RemoveRemoteAPIKeyHashWithConfig(ctx, cfg, apiKeyHash)
}
func (a *App) replaceRemoteAPIKey(ctx context.Context, cfg AppConfig, oldHash, apiKey string) (func(context.Context) error, error) {
	return a.runtime().ReplaceRemoteAPIKey(ctx, cfg, oldHash, apiKey)
}
func (a *App) remoteAPIKeys(ctx context.Context, cfg AppConfig) ([]string, error) {
	return a.runtime().RemoteAPIKeys(ctx, cfg)
}
func (a *App) putRemoteAPIKeys(ctx context.Context, cfg AppConfig, keys []string) error {
	return a.runtime().PutRemoteAPIKeys(ctx, cfg, keys)
}
func (a *App) checkUsageETag(ctx context.Context, w http.ResponseWriter, r *http.Request, kind string, user *AuthUser, scope usageAccessScope, realtime bool) bool {
	return a.runtime().CheckUsageETag(ctx, w, r, kind, user, scope.IsAdmin, realtime)
}

const (
	apiKeySyncMissingConfigMessage = core.APIKeySyncMissingConfigMessage
	cpaManagementTimeout           = core.CPAManagementTimeout
)

var apiKeySyncTimeout = core.APIKeySyncTimeout

func apiJSONValue(value any) any { return core.APIJSONValue(value) }

func appError(code string, status int, message string) *AppError { return core.NewAppError(code, status, message) }
func authenticationError(message string) *AppError               { return core.AuthenticationError(message) }
func forbiddenError(message string) *AppError                    { return core.ForbiddenError(message) }
func notFoundError(message string) *AppError                     { return core.NotFoundError(message) }
func conflictError(message string) *AppError                     { return core.ConflictError(message) }
func validationError(message string) *AppError                   { return core.ValidationError(message) }
func methodNotAllowed() error                                    { return core.MethodNotAllowed() }
func requireMethod(r *http.Request, methods ...string) error     { return core.RequireMethod(r, methods...) }
func writeJSON(w http.ResponseWriter, status int, value any)     { core.WriteJSON(w, status, value) }
func writeNoContent(w http.ResponseWriter)                       { core.WriteNoContent(w) }
func decodeJSON(r *http.Request, target any) error               { return core.DecodeJSON(r, target) }
func readAllAndRestore(r *http.Request) []byte                   { return core.ReadAllAndRestore(r) }
func parseIntPath(value string) (int, error)                     { return core.ParseIntPath(value) }
func splitPath(path, prefix string) []string                     { return core.SplitPath(path, prefix) }
func computeContentETag(data []byte) string                      { return core.ComputeContentETag(data) }
func etagMatches(ifNoneMatch, etag string) bool                  { return core.ETagMatches(ifNoneMatch, etag) }
func dbTime(t time.Time) string                                  { return core.DBTime(t) }
func dbTimePtr(t *time.Time) any                                 { return core.DBTimePtr(t) }
func apiDateTime(t time.Time) string                             { return core.APIDateTime(t) }
func apiDateTimePtr(t *time.Time) *string                        { return core.APIDateTimePtr(t) }
func apiDateTimes(times []time.Time) []string                    { return core.APIDateTimes(times) }
func parseDBTime(value string) (time.Time, bool)                 { return core.ParseDBTime(value) }
func parseInputTime(value string) (time.Time, bool)              { return core.ParseInputTime(value) }
func timePtr(value sql.NullString) *time.Time                    { return core.TimePtr(value) }
func nullableString(value sql.NullString) *string                { return core.NullableString(value) }
func nullableInt(value sql.NullInt64) *int                       { return core.NullableInt(value) }
func nullableFloat(value sql.NullFloat64) *float64               { return core.NullableFloat(value) }
func createSalt() (string, error)                                { return core.CreateSalt() }
func createSecret() (string, error)                              { return core.CreateSecret() }
func hashPassword(password, salt string) string                  { return core.HashPassword(password, salt) }
func verifyPassword(password, salt, expected string) bool        { return core.VerifyPassword(password, salt, expected) }
func hashAPIKey(apiKey string) string                            { return core.HashAPIKey(apiKey) }
func maskSecret(value *string) string                            { return core.MaskSecret(value) }
func readSessionToken(token, secret string) (*security.Identity, bool) { return core.ReadSessionToken(token, secret) }
func setSessionCookie(w http.ResponseWriter, userID int, secret string) error { return core.SetSessionCookie(w, userID, secret) }
func clearSessionCookie(w http.ResponseWriter)                   { core.ClearSessionCookie(w) }
func nonBlank(value, fallback string) string                     { return core.NonBlank(value, fallback) }
func clampInt(value, minValue, maxValue, fallback int) int       { return core.ClampInt(value, minValue, maxValue, fallback) }
func maxInt(value, minValue, fallback int) int                   { return core.MaxInt(value, minValue, fallback) }
func clampFloat(value, minValue, maxValue, fallback float64) float64 { return core.ClampFloat(value, minValue, maxValue, fallback) }
func mathRound(value float64, places int) float64                { return core.MathRound(value, places) }
func httpClient(timeout time.Duration) *http.Client              { return core.HTTPClient(timeout) }
func managementHeaders(key string) http.Header                   { return core.ManagementHeaders(key) }
func makeURL(baseURL, path string, query url.Values) string      { return core.MakeURL(baseURL, path, query) }
func doJSON(ctx context.Context, client *http.Client, method, target string, headers http.Header, body any) (*http.Response, []byte, error) {
	return core.DoJSON(ctx, client, method, target, headers, body)
}
func ensureHTTPSURL(sourceURL string) error                      { return core.EnsureHTTPSURL(sourceURL) }
func parseCronExpression(expression string) (cron.Schedule, string, error) { return core.ParseCronExpression(expression) }
func nextRunTimes(expression string, count int, base time.Time) ([]time.Time, string, error) {
	return core.NextRunTimes(expression, count, base)
}
func sortedPriorityRules(rules map[string]int) []map[string]any  { return core.SortedPriorityRules(rules) }
func remoteAPIKeyError(action string, err error) error           { return core.RemoteAPIKeyError(action, err) }
func detectRepoRootFrom(cwd, executablePath string) (string, error) { return core.DetectRepoRootFrom(cwd, executablePath) }
func detectRepoRoot() (string, error)                            { return core.DetectRepoRoot() }
func envWithFallbacks(names ...string) string                    { return core.EnvWithFallbacks(names...) }
func envWithFallback(primary, legacy string) string              { return core.EnvWithFallback(primary, legacy) }
func defaultConfig() (AppConfig, error)                          { return core.DefaultConfig() }
func appendVary(header http.Header, token string)                { core.AppendVary(header, token) }

// Transitional delegates for pricing and providers while remaining modules migrate.
var (
	providerSections = providers.Sections
	providerKinds    = providers.Kinds
)

func providerList(config map[string]any, section string) []providerRecord   { return providers.List(config, section) }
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

func (a *App) getPrice(ctx context.Context, id int) (ModelPrice, error)                 { return a.pricingSvc.GetPrice(ctx, id) }
func (a *App) modelCatalogAPIKeys(ctx context.Context) ([]modelCatalogAPIKey, error)    { return a.pricingSvc.ModelCatalogAPIKeys(ctx) }
func fetchModelCatalogLists(ctx context.Context, cfg AppConfig, bindings []modelCatalogAPIKey) []modelCatalogListResult {
	svc := pricing.NewService(nil, pricing.Deps{FetchAvailableModelItems: users.FetchAvailableModelItems})
	return svc.FetchModelCatalogLists(ctx, cfg, bindings)
}
func (a *App) listPrices(ctx context.Context) ([]ModelPrice, error)                      { return a.pricingSvc.ListPrices(ctx) }
func (a *App) priceMap(ctx context.Context) (map[[2]string]ModelPrice, error)            { return a.pricingSvc.PriceMap(ctx) }
func (a *App) createPrice(ctx context.Context, payload modelPricePayload) (ModelPrice, error) { return a.pricingSvc.CreatePrice(ctx, payload) }
func (a *App) updatePrice(ctx context.Context, id int, payload modelPricePayload) (ModelPrice, error) { return a.pricingSvc.UpdatePrice(ctx, id, payload) }
func (a *App) deletePrice(ctx context.Context, id int) error                             { return a.pricingSvc.DeletePrice(ctx, id) }
func (a *App) syncCurrentModelPrices(ctx context.Context, sources []pricecatalog.Source) (map[string]any, error) {
	return a.pricingSvc.SyncCurrentModelPrices(ctx, sources)
}
func (a *App) applySyncedModelPrices(ctx context.Context, items []ModelPriceCatalogItem, result pricecatalog.Result) (map[string]any, error) {
	return a.pricingSvc.ApplySyncedModelPrices(ctx, items, result)
}
func modelPriceReadyForBilling(price *ModelPrice) bool                 { return pricing.ModelPriceReadyForBilling(price) }
func normalizeLiteLLMProxyURL(value string) (string, error)            { return pricing.NormalizeLiteLLMProxyURL(value) }
func priceKey(provider, model string) [2]string                                          { return pricing.PriceKey(provider, model) }
func pricesByKey(prices []ModelPrice) map[[2]string]ModelPrice                           { return pricing.PricesByKey(prices) }
func findMatchingPrice(prices map[[2]string]ModelPrice, provider, model *string) *ModelPrice { return pricing.FindMatchingPrice(prices, provider, model) }
func findCatalogPrice(prices map[[2]string]ModelPrice, allPrices []ModelPrice, suggestedProvider string, owner *string, modelID string) *ModelPrice {
	return pricing.FindCatalogPrice(prices, allPrices, suggestedProvider, owner, modelID)
}
func suggestedPriceProvider(model AvailableModelItem) string                             { return pricing.SuggestedPriceProvider(model) }
func recordCost(record UsageRecord, prices map[[2]string]ModelPrice) (float64, bool)     { return pricing.RecordCost(record, prices) }
func effectiveModelPrice(base ModelPrice, r UsageRecord) (ModelPrice, string)            { return pricing.EffectiveModelPrice(base, r) }
func recordPricingMode(r UsageRecord, prices map[[2]string]ModelPrice) string            { return pricing.RecordPricingMode(r, prices) }
func usageServiceTier(raw string, provider, auth *string) *string                        { return pricing.UsageServiceTier(raw, provider, auth) }
func usagePricingProjectionSQL() string                                                  { return pricing.UsagePricingProjectionSQL() }
func usageAggregateInputTokens(record UsageRecord) int                                   { return pricing.UsageAggregateInputTokens(record) }
func usageAggregateTotalTokens(record UsageRecord) int                                   { return pricing.UsageAggregateTotalTokens(record) }
func isClaudeProvider(provider *string) bool                                             { return pricing.IsClaudeProvider(provider) }
func nonNegativeTokens(tokens int) int                                                   { return pricing.NonNegativeTokens(tokens) }
func boundedTokens(tokens, max int) int                                                  { return pricing.BoundedTokens(tokens, max) }
func liteLLMHTTPClient(timeout time.Duration, proxyCfg LiteLLMProxyConfig) (*http.Client, error) {
	return pricing.LiteLLMHTTPClient(timeout, proxyCfg)
}
func normalizeLiteLLMProxyConfig(input LiteLLMProxyConfig) (LiteLLMProxyConfig, error) {
	return pricing.NormalizeLiteLLMProxyConfig(input)
}

// Transitional delegates for auth/settings while remaining modules migrate.
type (
	collectorState           = auth.CollectorState
	modelRequestTestPayload  = auth.ModelRequestTestPayload
	modelRequestTestResponse = auth.ModelRequestTestResponse
)

const (
	modelRequestEndpointChatCompletions = auth.ModelRequestEndpointChatCompletions
	modelRequestEndpointResponses       = auth.ModelRequestEndpointResponses
	modelRequestEndpointClaudeMessages  = auth.ModelRequestEndpointClaudeMessages
)

func (a *App) firstActiveUserID(ctx context.Context) (*int, error)   { return a.authSvc.FirstActiveUserID(ctx) }
func (a *App) ensureUsersInitialized(ctx context.Context) error        { return a.authSvc.EnsureUsersInitialized(ctx) }
func (a *App) collectorState(ctx context.Context) (collectorState, error) { return a.authSvc.CollectorState(ctx) }
func (a *App) testCurrentUserModelRequest(ctx context.Context, user *AuthUser, payload modelRequestTestPayload) (modelRequestTestResponse, error) {
	return a.authSvc.TestCurrentUserModelRequest(ctx, user, payload)
}
func modelRequestEndpointPath(endpoint string) string                  { return auth.ModelRequestEndpointPath(endpoint) }
func parseModelRequestTestResponse(endpoint string, payload []byte) (string, map[string]any, error) {
	return auth.ParseModelRequestTestResponse(endpoint, payload)
}
func validUsageRetentionDays(days int) bool                            { return auth.ValidUsageRetentionDays(days) }
func validUsageSnapshotTime(value string) bool                         { return auth.ValidUsageSnapshotTime(value) }

// Transitional delegates for credentials & gateway while remaining modules migrate.
func (a *App) gateway() pool.CPAGateway                                { return a.runtime().Gateway() }
func (a *App) adapters() *pool.AdapterRegistry                         { return a.runtime().Adapters() }
func (a *App) SetPoolGateway(gw pool.CPAGateway)                       { a.runtime().SetPoolGateway(gw) }
func formatProxyHTTPError(prefix string, statusCode int) error         { return core.FormatProxyHTTPError(prefix, statusCode) }
func (a *App) credentialInventory(ctx context.Context) ([]credentialItem, error) {
	return a.credentialsSvc.Inventory(ctx)
}
func (a *App) credentialQuota(ctx context.Context, item credentialItem) (any, error) {
	return a.credentialsSvc.Quota(ctx, item)
}
func (a *App) credentialWindowUsage(ctx context.Context, item credentialItem, windows []map[string]any, observed time.Time) error {
	return a.credentialsSvc.WindowUsage(ctx, item, windows, observed)
}
func (a *App) usageCredentialAliases(ctx context.Context, records []UsageRecord, isAdmin bool) map[int]string {
	return a.credentialsSvc.UsageAliases(ctx, records, isAdmin)
}
func (a *App) normalizeCredentialItemToPool(item credentialItem) pool.PoolResource {
	return a.credentialsSvc.NormalizeItemToPool(item)
}
func rawAuthFileToCredentialItem(raw pool.RawAuthFile) credentialItem         { return credentials.RawAuthFileToItem(raw) }
func credentialBool(v any) bool                                               { return credentials.Bool(v) }
func credentialFirst(m map[string]any, keys ...string) string                 { return credentials.First(m, keys...) }
func credentialIdentity(m map[string]any) CredentialTarget                    { return credentials.Identity(m) }
func credentialText(v any) string                                             { return credentials.Text(v) }
func credentialSubscriptionPlan(m map[string]any, provider string) string     { return credentials.SubscriptionPlan(m, provider) }
func credentialTokenSubscriptionUntil(m map[string]any, provider string) *string {
	return credentials.TokenSubscriptionUntil(m, provider)
}
func credentialQuotaWindows(value any, provider string, out *[]map[string]any) {
	credentials.QuotaWindows(value, provider, out)
}
func extractObjectList(v any, keys []string) []map[string]any { return credentials.ExtractObjectList(v, keys) }
func archiveCredentialUsage(ctx context.Context, tx *sql.Tx, records []UsageRecord, prices map[[2]string]ModelPrice) error {
	return credentials.ArchiveUsage(ctx, tx, records, prices)
}

type (
	credentialModelsPayload    = credentials.ModelsPayload
	credentialUsageMatcher     = credentials.UsageMatcher
	credentialUsageAccumulator = credentials.UsageAccumulator
	archivedCredentialIdentity = credentials.ArchivedIdentity
	credentialWindowRange      = credentials.WindowRange
)

const credentialResetCreditsURL = credentials.ResetCreditsURL

func (a *App) credentialModels(ctx context.Context, item credentialItem) (any, error) {
	return a.credentialsSvc.Models(ctx, item)
}
func (a *App) credentialUsage(ctx context.Context, items []credentialItem) (string, error) {
	return a.credentialsSvc.Usage(ctx, items)
}
func (a *App) loadCredentialUsage(ctx context.Context, items []credentialItem) (credentialUsageCoverage, error) {
	return a.credentialsSvc.LoadUsage(ctx, items)
}
func (a *App) accumulateCredentialDetails(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, totals *credentialUsageAccumulator, coverage *credentialUsageCoverage, prices map[[2]string]ModelPrice) error {
	return a.credentialsSvc.AccumulateDetails(ctx, items, matcher, totals, coverage, prices)
}
func (a *App) loadCredentialRecent(ctx context.Context, items []credentialItem, matcher *credentialUsageMatcher, where string, args []any, detailCounts []int) error {
	return a.credentialsSvc.LoadRecent(ctx, items, matcher, where, args, detailCounts)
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

// Transitional delegates for usage & collector while remaining modules migrate.
func (a *App) saveUsageMessage(ctx context.Context, raw []byte) (UsageRecord, bool, error) {
	return a.usageSvc.SaveUsageMessage(ctx, raw)
}
func (a *App) getUsageRecord(ctx context.Context, id int) (UsageRecord, error) {
	return a.usageSvc.GetUsageRecord(ctx, id)
}
func (a *App) loadPriceMapOnce(ctx context.Context, cached *map[[2]string]ModelPrice) (map[[2]string]ModelPrice, error) {
	return a.usageSvc.LoadPriceMapOnce(ctx, cached)
}
func (a *App) streamSnapshotUsageRecords(ctx context.Context, filters UsageFilters, visit func(UsageRecord)) error {
	return a.usageSvc.StreamSnapshotUsageRecords(ctx, filters, visit)
}
func (a *App) archiveUsage(ctx context.Context, now time.Time) error {
	return a.usageSvc.ArchiveUsage(ctx, now)
}
func (a *App) queryUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]UsageRecord, error) {
	return a.usageSvc.QueryUsageRecords(ctx, filters, orderBy)
}
func (a *App) usageDashboardResponse(ctx context.Context, filters UsageFilters, user *AuthUser, realtime bool, now time.Time) (map[string]any, error) {
	return a.usageSvc.DashboardResponse(ctx, filters, user, realtime, now)
}
func (a *App) snapshotUsageRecords(ctx context.Context, filters UsageFilters) ([]UsageRecord, error) {
	return a.usageSvc.SnapshotUsageRecords(ctx, filters)
}
func (a *App) statisticsUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]UsageRecord, error) {
	return a.usageSvc.StatisticsUsageRecords(ctx, filters, orderBy)
}
func (a *App) pagedUsageRecords(ctx context.Context, filters UsageFilters, page, pageSize int) ([]UsageRecord, error) {
	return a.usageSvc.PagedUsageRecords(ctx, filters, page, pageSize)
}
func (a *App) filteredUsageSummary(ctx context.Context, filters UsageFilters, prices map[[2]string]ModelPrice) (map[string]any, error) {
	return a.usageSvc.FilteredUsageSummary(ctx, filters, prices)
}
func (a *App) buildDailyUsageSnapshots(ctx context.Context, cutoff, now time.Time) error {
	return a.usageSvc.BuildDailyUsageSnapshots(ctx, cutoff, now)
}
func (a *App) refreshUsageSnapshots(ctx context.Context, now time.Time) (usage.SnapshotRefreshResult, error) {
	return a.usageSvc.RefreshUsageSnapshots(ctx, now)
}
func (a *App) snapshotLateUsage(ctx context.Context, record UsageRecord, now time.Time) error {
	return a.usageSvc.SnapshotLateUsage(ctx, record, now)
}
func (a *App) usageOptionsResponse(ctx context.Context, user *AuthUser, filters UsageFilters) (map[string]any, error) {
	return a.usageSvc.UsageOptionsResponse(ctx, user, filters)
}
func (a *App) normalizeSnapshotFilters(ctx context.Context, filters UsageFilters) (UsageFilters, error) {
	return a.usageSvc.NormalizeSnapshotFilters(ctx, filters)
}
func snapshotCutoff(now time.Time, days int) time.Time           { return usage.SnapshotCutoff(now, days) }
func snapshotDueDay(now time.Time, hhmm string) (string, error)  { return usage.SnapshotDueDay(now, hhmm) }

type (
	userInfo            = usage.UserInfo
	snapshotBucket      = usage.SnapshotBucket
	snapshotCharge      = usage.SnapshotCharge
	collectorRESPClient = usage.CollectorRESPClient
)

func snapshotMidnight(now time.Time) time.Time                { return usage.SnapshotMidnight(now) }
func newPendingUsageAttempts() *usage.PendingUsageAttempts    { return usage.NewPendingUsageAttempts() }
func dialCollectorSubscription(ctx context.Context, rawURL string) (*collectorRESPClient, error) {
	return usage.DialCollectorSubscription(ctx, rawURL)
}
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
func usageRecordUnpricedCount(r UsageRecord, unpriced bool) int {
	return usage.RecordUnpricedCount(r, unpriced)
}
func normalizeUsage(raw []byte) (usage.NormalizedUsage, error) { return usage.NormalizeUsage(raw) }
func valueOr(value *string, fallback string) string      { return core.ValueOr(value, fallback) }
func rawJSONStringField(rawJSON, fieldName string) *string { return core.RawJSONStringField(rawJSON, fieldName) }
func lockUsageForCollector(ctx context.Context, mu core.TryLocker) error { return core.LockUsage(ctx, mu) }
func rLockUsageForCollector(ctx context.Context, mu *sync.RWMutex) error { return core.RLockUsage(ctx, mu) }
func NewCollectorRunner(a *App) *CollectorRunner         { return usage.NewCollectorRunner(a.usageSvc) }

// Transitional delegates for users & api keys while remaining modules migrate.
func (a *App) allUsers(ctx context.Context) ([]UserRecord, error)       { return a.usersSvc.AllUsers(ctx) }
func (a *App) getUser(ctx context.Context, id int) (UserRecord, error)  { return a.usersSvc.GetUser(ctx, id) }
func (a *App) userByUsername(ctx context.Context, username string) (UserRecord, error) {
	return a.usersSvc.UserByUsername(ctx, username)
}
func (a *App) getAPIKey(ctx context.Context, apiKeyHash string) (UserAPIKey, error) {
	return a.usersSvc.GetAPIKey(ctx, apiKeyHash)
}
func (a *App) apiKeyQuotaStatus(ctx context.Context, hash string) (APIKeyQuotaStatus, error) {
	return a.usersSvc.APIKeyQuotaStatus(ctx, hash)
}
func (a *App) updateAPIKeyQuota(ctx context.Context, userID int, hash string, limit *float64) (UserApiKeySummary, error) {
	return a.usersSvc.UpdateAPIKeyQuota(ctx, userID, hash, limit)
}
func (a *App) recoverQuotaCharges(ctx context.Context) error            { return a.usersSvc.RecoverQuotaCharges(ctx) }
func (a *App) syncAPIKeyQuotas(ctx context.Context, onlyID string) error { return a.usersSvc.SyncAPIKeyQuotas(ctx, onlyID) }
func (a *App) createAPIKeyForUser(ctx context.Context, userID int, username string, payload apiKeyPayload) (UserApiKeySummary, error) {
	return a.usersSvc.CreateAPIKeyForUser(ctx, userID, username, payload)
}
func (a *App) updateCurrentUserAPIKey(ctx context.Context, user *AuthUser, apiKeyHash string, payload apiKeyPayload) (UserApiKeySummary, error) {
	return a.usersSvc.UpdateCurrentUserAPIKey(ctx, user, apiKeyHash, payload)
}
func (a *App) deleteCurrentUserAPIKey(ctx context.Context, user *AuthUser, apiKeyHash string) error {
	return a.usersSvc.DeleteCurrentUserAPIKey(ctx, user, apiKeyHash)
}
func (a *App) bindUserAPIKey(ctx context.Context, userID int, payload userAPIKeyBindPayload) (UserApiKeySummary, error) {
	return a.usersSvc.BindUserAPIKey(ctx, userID, payload)
}
func (a *App) disableUser(ctx context.Context, id int) error            { return a.usersSvc.DisableUser(ctx, id) }
func (a *App) enableUser(ctx context.Context, id int) error             { return a.usersSvc.EnableUser(ctx, id) }
func (a *App) availableModelsForUser(ctx context.Context, userID int) (AvailableModelsResponse, error) {
	return a.usersSvc.AvailableModelsForUser(ctx, userID)
}
func (a *App) streamUserUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	return a.usersSvc.StreamUserUsageSummaries(ctx)
}
func (a *App) unboundAPIKeyHistory(ctx context.Context) (map[string]unboundAPIKeySummary, error) {
	return a.usersSvc.UnboundAPIKeyHistory(ctx)
}
func (a *App) unboundAPIKeys(ctx context.Context) ([]unboundAPIKeySummary, error) {
	return a.usersSvc.UnboundAPIKeys(ctx)
}
func (a *App) deleteUnboundAPIKey(ctx context.Context, hash string) error {
	return a.usersSvc.DeleteUnboundAPIKey(ctx, hash)
}
func (a *App) bindUnboundAPIKey(ctx context.Context, hash string, payload unboundAPIKeyBindPayload) error {
	return a.usersSvc.BindUnboundAPIKey(ctx, hash, payload)
}
func sameUnboundRemoteKeys(left, right []string) bool                   { return users.SameUnboundRemoteKeys(left, right) }

const (
	generatedAPIKeyPrefix = users.GeneratedAPIKeyPrefix
	generatedAPIKeyLength = users.GeneratedAPIKeyLength
)
func (a *App) userUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	return a.usersSvc.UserUsageSummaries(ctx)
}
func quotaAmountArg(value *float64) any                                  { return core.QuotaAmountArg(value) }
func isUniqueConstraintError(err error) bool                             { return core.IsUniqueConstraintError(err) }
func displayUserName(u UserRecord) string                                { return users.DisplayUserName(u) }
func stringValue(value any) *string                                      { return users.StringValue(value) }
func fetchAvailableModelItems(ctx context.Context, cfg AppConfig, apiKey string) ([]any, error) {
	return users.FetchAvailableModelItems(ctx, cfg, apiKey)
}
func parseAvailableModel(raw any, source AvailableModelSource) *AvailableModelItem {
	return users.ParseAvailableModel(raw, source)
}
func mergeAvailableModel(dst *AvailableModelItem, src AvailableModelItem) {
	users.MergeAvailableModel(dst, src)
}

// Transitional delegates for plans, pool sync, and router sync while inspection migrates.
func (a *App) ensurePoolResourceExists(ctx context.Context, res pool.PoolResource) error {
	return a.plansSvc.EnsurePoolResourceExists(ctx, res)
}
func (a *App) syncPoolResources(ctx context.Context) ([]pool.PoolResource, error) {
	return a.plansSvc.SyncPoolResources(ctx)
}
func (a *App) loadPoolResourceByKey(ctx context.Context, key string) (pool.PoolResource, bool, error) {
	return a.plansSvc.LoadPoolResourceByKey(ctx, key)
}
func (a *App) loadPoolResourceWindowsMap(ctx context.Context) (map[string]map[string]PoolResourceWindow, []PoolResourceWindow, error) {
	return a.plansSvc.LoadPoolResourceWindowsMap(ctx)
}
func (a *App) observePoolResourceWindows(ctx context.Context, res pool.PoolResource, windows []pool.ObservedWindow, curCosts, prevCosts map[string]float64, observed time.Time) error {
	return a.plansSvc.ObservePoolResourceWindows(ctx, res, windows, curCosts, prevCosts, observed)
}
func (a *App) observeCredentialWindowForecast(ctx context.Context, item credentialItem, windows []map[string]any, observed time.Time) {
	a.plansSvc.ObserveCredentialWindowForecast(ctx, item, windows, observed)
}
func (a *App) createPlan(ctx context.Context, payload planSavePayload) (PlanRow, error) {
	return a.plansSvc.CreatePlan(ctx, payload)
}
func (a *App) getPlanRow(ctx context.Context, planID int) (PlanRow, error) {
	return a.plansSvc.GetPlanRow(ctx, planID)
}
func (a *App) reconcileAllPlans(ctx context.Context, forceNoTolerance bool, reason string) (int, error) {
	return a.plansSvc.ReconcileAllPlans(ctx, forceNoTolerance, reason)
}
func (a *App) currentUserPlansSummary(ctx context.Context, userID int) (CurrentUserPlansResponse, error) {
	return a.plansSvc.CurrentUserPlansSummary(ctx, userID)
}
func (a *App) ensureRouterSyncSettings(ctx context.Context) (plans.RouterSyncSettingsRecord, error) {
	return a.plansSvc.EnsureRouterSyncSettings(ctx)
}
func (a *App) updateRouterSyncSettings(ctx context.Context, payload routerSyncUpdatePayload) (RouterSyncStatusView, error) {
	return a.plansSvc.UpdateRouterSyncSettings(ctx, payload)
}
func (a *App) pushRouterRulesNow(ctx context.Context) (RouterSyncStatusView, error) {
	return a.plansSvc.PushRouterRulesNow(ctx)
}
func (a *App) buildRouterRulesSnapshot(ctx context.Context) (RouterRulesSnapshot, error) {
	return a.plansSvc.BuildRouterRulesSnapshot(ctx)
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
	a.plansSvc.InsertPlanLogTx(ctx, tx, planID, planName, userID, username, action, prevBal, targetBal, newBal, delta, sharePercent, consumedUSD, planPoolUSD, cycleKey, reason, nowStr)
}
func cpaCallerScope(apiKey string) string { return plans.CPACallerScope(apiKey) }

func (a *App) ensureInspectionRunner(ctx context.Context) *AccountInspectionRunner {
	return a.inspectionSvc.EnsureRunner(ctx)
}
