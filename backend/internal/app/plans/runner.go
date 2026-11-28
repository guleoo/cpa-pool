package plans

import (
	"context"
	"database/sql"
	"sync"
	"time"
)

type PlanRunner struct {
	svc    *Service
	mu     sync.Mutex
	wakeCh chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewPlanRunner(svc *Service) *PlanRunner {
	r := &PlanRunner{
		svc:    svc,
		wakeCh: make(chan struct{}, 1),
	}
	svc.SetRunner(r)
	return r
}

func (r *PlanRunner) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()
	r.wg.Add(1)
	go r.loop(ctx)
}

func (r *PlanRunner) Stop() {
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.Wake()
	r.wg.Wait()
}

func (r *PlanRunner) Wake() {
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

func (r *PlanRunner) loop(ctx context.Context) {
	defer r.wg.Done()
	for {
		if ctx.Err() != nil {
			return
		}
		runCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		_, _ = r.svc.reconcileAllPlans(runCtx, false, "定时周期重算")
		cancel()

		interval := r.svc.nextPlanRecalcInterval(ctx)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (svc *Service) nextPlanRecalcInterval(ctx context.Context) time.Duration {
	var minMinutes sql.NullInt64
	_ = svc.rt.ReadConn().QueryRowContext(ctx, `SELECT MIN(recalc_interval_minutes) FROM plans WHERE enabled = 1`).Scan(&minMinutes)
	if !minMinutes.Valid || minMinutes.Int64 <= 0 {
		return 5 * time.Minute
	}
	d := time.Duration(minMinutes.Int64) * time.Minute
	if d < time.Minute {
		return time.Minute
	}
	if d > 15*time.Minute {
		return 15 * time.Minute
	}
	return d
}

