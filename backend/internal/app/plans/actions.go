package plans

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"cpa-pool/backend/internal/app/core"
)

func (svc *Service) resetPlan(ctx context.Context, planID int, restartCycle bool) (PlanRow, error) {
	svc.rt.UsageMu.Lock()
	err := svc.resetPlanLocked(ctx, planID, restartCycle)
	svc.rt.UsageMu.Unlock()
	if err != nil {
		return PlanRow{}, err
	}
	svc.bumpRouterRulesAndPushAsync(ctx)
	return svc.getPlanRow(ctx, planID)
}

func (svc *Service) resetPlanLocked(ctx context.Context, planID int, restartCycle bool) error {
	plan, err := scanPlanRecord(svc.rt.DB.QueryRowContext(ctx, "SELECT "+planSelectColumns+" FROM plans WHERE id = ?", planID))
	if errors.Is(err, sql.ErrNoRows) {
		return core.NotFoundError("计划不存在")
	}
	if err != nil {
		return err
	}
	now := time.Now().Truncate(time.Second)
	action, reason := "plan_reset", "手动恢复成员余额"
	if restartCycle {
		switch plan.CycleMode {
		case PlanCycleFixedCycle:
			if plan.EndsAt != nil && !plan.EndsAt.After(now) {
				return core.ValidationError("计划总截止时间已到，请先在编辑中调整截止时间")
			}
			plan.StartsAt = &now
		case PlanCycleOneTime:
			if plan.StartsAt == nil || plan.EndsAt == nil || !plan.EndsAt.After(*plan.StartsAt) {
				return core.ValidationError("请先在编辑中设置有效的起止时间")
			}
			end := now.Add(plan.EndsAt.Sub(*plan.StartsAt))
			plan.StartsAt, plan.EndsAt = &now, &end
		default:
			return core.ValidationError("只有固定周期和单次时段可以重新建立周期")
		}
		action, reason = "plan_cycle_restarted", "手动恢复成员余额并重新建立周期"
	}
	windows, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return err
	}
	key, start, end, _ := resolvePlanCycle(plan, windows, now)
	_, poolUSD, _, _ := computePlanEffectivePool(plan, windows)
	nowStr := core.DBTime(now)

	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		UPDATE plans SET starts_at = ?, ends_at = ?, current_cycle_key = ?, current_cycle_start_at = ?,
			current_cycle_end_at = ?, updated_at = ? WHERE id = ?
	`, core.DBTimePtr(plan.StartsAt), core.DBTimePtr(plan.EndsAt), key, core.DBTime(start),
		core.DBTimePtr(cycleEndPointer(end)), nowStr, planID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE plan_members SET used_usd = 0, exhausted = (allocated_usd <= 0), cycle_key = ?, updated_at = ?
		WHERE plan_id = ?
	`, key, nowStr, planID); err != nil {
		return err
	}
	svc.insertPlanLogTx(ctx, tx, planID, plan.Name, 0, "", action, nil, nil, nil, 0, 0, 0, poolUSD, key, reason, nowStr)
	return tx.Commit()
}

func (svc *Service) setPlanEnabled(ctx context.Context, planID int, enabled bool) (PlanRow, error) {
	svc.rt.UsageMu.Lock()
	changed, err := svc.setPlanEnabledLocked(ctx, planID, enabled)
	svc.rt.UsageMu.Unlock()
	if err != nil {
		return PlanRow{}, err
	}
	if changed {
		svc.bumpRouterRulesAndPushAsync(ctx)
	}
	return svc.getPlanRow(ctx, planID)
}

func (svc *Service) setPlanEnabledLocked(ctx context.Context, planID int, enabled bool) (bool, error) {
	plan, err := scanPlanRecord(svc.rt.DB.QueryRowContext(ctx, "SELECT "+planSelectColumns+" FROM plans WHERE id = ?", planID))
	if errors.Is(err, sql.ErrNoRows) {
		return false, core.NotFoundError("计划不存在")
	}
	if err != nil || plan.Enabled == enabled {
		return false, err
	}
	if enabled {
		if err := svc.validateEnabledPlanShare(ctx, planID, plan.ResourceKey, plan.ResourceKind, plan.ResourceSharePercent); err != nil {
			return false, err
		}
	}
	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := core.DBTime(time.Now())
	if _, err := tx.ExecContext(ctx, "UPDATE plans SET enabled = ?, updated_at = ? WHERE id = ?", enabled, now, planID); err != nil {
		return false, err
	}
	reason := "停用计划"
	if enabled {
		reason = "启用计划"
	}
	svc.insertPlanLogTx(ctx, tx, planID, plan.Name, 0, "", "plan_updated", nil, nil, nil, 0, 0, 0, 0, plan.CurrentCycleKey, reason, now)
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
