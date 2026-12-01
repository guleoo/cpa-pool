package app

import (
	"context"
	"database/sql"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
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

	keyQuotas  *users.APIKeyQuotaRunner
	snapshots  *usage.UsageSnapshotRunner
	collector  *usage.CollectorRunner
	inspection *inspection.AccountInspectionRunner
	plans      *plans.PlanRunner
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

func (a *App) SetPoolGateway(gw pool.CPAGateway) {
	a.runtime().SetPoolGateway(gw)
}

func NewWithRuntime(rt *core.Runtime) *App {
	return &App{rt: rt}
}

func (a *App) Runtime() *core.Runtime          { return a.runtime() }
func (a *App) Auth() *auth.Service             { return a.authSvc }
func (a *App) Pricing() *pricing.Service       { return a.pricingSvc }
func (a *App) Providers() *providers.Service   { return a.providersSvc }
func (a *App) Credentials() *credentials.Service { return a.credentialsSvc }
func (a *App) Usage() *usage.Service           { return a.usageSvc }
func (a *App) Users() *users.Service           { return a.usersSvc }
func (a *App) Plans() *plans.Service           { return a.plansSvc }
func (a *App) Inspection() *inspection.Service { return a.inspectionSvc }
func (a *App) HandleSPA(w http.ResponseWriter, r *http.Request) error {
	return a.handleSPA(w, r)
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
	paths, err := core.ResolveRuntimePathsForDataDir(options.DataDir)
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
	if options.FrontendDist != "" {
		frontendDist = options.FrontendDist
		frontendEnv = true
	}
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
		ObservePoolResourceWindows: func(c context.Context, res pool.PoolResource, windows []pool.ObservedWindow, curCosts, prevCosts map[string]float64, observed time.Time) error {
			return app.plansSvc.ObservePoolResourceWindows(c, res, windows, curCosts, prevCosts, observed)
		},
		IsInspectionOwned: func(authIndex string) bool {
			return app.inspectionSvc != nil && app.inspectionSvc.IsOwned(authIndex)
		},
		TriggerInspectionCheck: func() {
			if app.inspectionSvc != nil {
				app.inspectionSvc.TriggerCheck()
			}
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
	a.credentialsSvc.StartAutoReset(ctx)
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
	mux.HandleFunc("GET /api/health", core.Wrap(func(w http.ResponseWriter, r *http.Request) error {
		core.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return nil
	}))
	mux.HandleFunc("GET /api/ready", core.Wrap(func(w http.ResponseWriter, r *http.Request) error {
		report, err := a.Readiness(r.Context())
		if err != nil {
			core.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not_ready",
				"detail": map[string]string{
					"code":    "startup_check_failed",
					"message": err.Error(),
				},
			})
			return nil
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{
			"status":          "ready",
			"current_version": report.CurrentVersion,
			"target_version":  report.TargetVersion,
		})
		return nil
	}))
	mux.HandleFunc("/api/auth/", core.Wrap(a.authSvc.HandleAuth))
	mux.HandleFunc("/api/settings", core.Wrap(a.authSvc.HandleSettings))
	mux.HandleFunc("GET /api/settings/ui", core.Wrap(a.authSvc.HandleUISettings))
	mux.HandleFunc("/api/collector/status", core.Wrap(a.authSvc.HandleCollectorStatus))
	mux.HandleFunc("/api/usage/", core.Wrap(a.usageSvc.HandleUsage))
	mux.HandleFunc("POST /api/usage/snapshots/refresh", core.Wrap(a.usageSvc.HandleRefreshUsageSnapshots))
	mux.HandleFunc("/api/providers", core.Wrap(a.providersSvc.HandleProviders))
	mux.HandleFunc("/api/providers/", core.Wrap(a.providersSvc.HandleProviders))
	mux.HandleFunc("/api/credentials", core.Wrap(a.credentialsSvc.HandleCredentials))
	mux.HandleFunc("/api/credentials/", core.Wrap(a.credentialsSvc.HandleCredentials))
	mux.HandleFunc("/api/model-prices", core.Wrap(a.pricingSvc.HandleModelPrices))
	mux.HandleFunc("/api/model-prices/", core.Wrap(a.pricingSvc.HandleModelPriceByPath))
	mux.HandleFunc("/api/users", core.Wrap(a.usersSvc.HandleUsers))
	mux.HandleFunc("/api/users/", core.Wrap(a.usersSvc.HandleUserByPath))
	mux.HandleFunc("/api/account/plans", core.Wrap(a.plansSvc.HandleCurrentUserPlans))
	mux.HandleFunc("/api/api-keys", core.Wrap(a.usersSvc.HandleCurrentUserAPIKeys))
	mux.HandleFunc("/api/api-keys/", core.Wrap(a.usersSvc.HandleCurrentUserAPIKeyByHash))
	mux.HandleFunc("/api/account/models", core.Wrap(a.usersSvc.HandleAvailableModels))
	mux.HandleFunc("/api/account/model-request/test", core.Wrap(a.authSvc.HandleCurrentModelRequestTest))
	mux.HandleFunc("/api/account/model-request", core.Wrap(a.authSvc.HandleCurrentModelRequestGuide))
	mux.HandleFunc("/api/account-inspection/", core.Wrap(a.inspectionSvc.HandleAccountInspection))
	mux.HandleFunc("/api/pool/", core.Wrap(a.plansSvc.HandlePool))
	mux.HandleFunc("/api/plans", core.Wrap(a.plansSvc.HandlePlans))
	mux.HandleFunc("/api/plans/", core.Wrap(a.plansSvc.HandlePlans))
	mux.HandleFunc("/api/internal/router-rules", core.Wrap(a.plansSvc.HandleInternalRouterRules))
	mux.HandleFunc("/", core.Wrap(a.handleSPA))
	return core.WithCompression(core.WithCORS(mux))
}

func (a *App) handleSPA(w http.ResponseWriter, r *http.Request) error {
	if len(r.URL.Path) >= 5 && r.URL.Path[:5] == "/api/" {
		return core.NotFoundError("Not Found")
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
	core.WriteJSON(w, http.StatusOK, map[string]string{"status": "frontend_not_built"})
	return nil
}
