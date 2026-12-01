package inspection

import (
	"context"
	"net/http"
	"sync"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/credentials"
	"cpa-pool/backend/internal/app/plans"
)

type Deps struct {
	Credentials *credentials.Service
	Plans       *plans.Service
}

type Service struct {
	rt   *core.Runtime
	deps Deps

	runnerMu sync.Mutex
	runner   *AccountInspectionRunner
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

func (svc *Service) EnsureRunner(ctx context.Context) *AccountInspectionRunner {
	return svc.ensureInspectionRunner(ctx)
}

func (svc *Service) Start(ctx context.Context) *AccountInspectionRunner {
	svc.runnerMu.Lock()
	if svc.runner == nil {
		svc.runner = NewAccountInspectionRunner(svc)
	}
	r := svc.runner
	svc.runnerMu.Unlock()
	r.Start(ctx)
	return r
}

func (svc *Service) Stop() {
	svc.runnerMu.Lock()
	r := svc.runner
	svc.runnerMu.Unlock()
	if r != nil {
		r.Stop()
	}
}

func (svc *Service) RecordActivity(authIndex, requestID string) {
	svc.runnerMu.Lock()
	r := svc.runner
	svc.runnerMu.Unlock()
	if r != nil {
		r.RecordActivity(authIndex, requestID)
	}
}

func (svc *Service) IsOwned(authIndex string) bool {
	svc.runnerMu.Lock()
	r := svc.runner
	svc.runnerMu.Unlock()
	if r == nil {
		return false
	}
	return r.IsOwned(authIndex)
}

func (svc *Service) TriggerCheck() {
	svc.runnerMu.Lock()
	r := svc.runner
	svc.runnerMu.Unlock()
	if r != nil {
		r.TriggerCheck()
	}
}

func (svc *Service) HandleAccountInspection(w http.ResponseWriter, r *http.Request) error {
	return svc.handleAccountInspection(w, r)
}

func DefaultConfig() InspectionConfig {
	return defaultInspectionConfig()
}
