package plans

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/pool"
)

var planIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

func buildPlanRow(
	plan planRecord,
	members []planMemberRecord,
	resByKey map[string]pool.PoolResource,
	windowsByRes map[string]map[string]PoolResourceWindow,
	now time.Time,
) PlanRow {
	windowUSD, poolUSD, basis, remPct := computePlanEffectivePool(plan, windowsByRes)
	cycleKey, cycleStart, cycleEnd, active := resolvePlanCycle(plan, windowsByRes, now)
	activeNow := plan.Enabled && active

	resStatus := pool.StatusActive
	resLabel := plan.ResourceLabel
	if res, ok := resByKey[plan.ResourceKey]; ok {
		resStatus = res.Status
		if strings.TrimSpace(res.DisplayName) != "" {
			resLabel = res.DisplayName
		}
	} else {
		resStatus = pool.StatusMissing
	}

	memberRows := make([]PlanMemberRow, 0, len(members))
	totalShare := 0.0
	totalAlloc := 0.0
	totalUsed := 0.0
	for _, m := range members {
		used := m.UsedUSD
		if m.CycleKey != "" && m.CycleKey != cycleKey {
			used = 0
		}
		alloc := m.AllocatedUSD
		rem := core.MathRound(math.Max(0, alloc-used), 4)
		consumedPct := 0.0
		if alloc > 0 {
			consumedPct = core.MathRound(math.Min(100, (used/alloc)*100.0), 2)
		}
		exhausted := alloc <= 0 || used >= alloc
		totalShare += m.SharePercent
		totalAlloc += alloc
		totalUsed += used
		memberRows = append(memberRows, PlanMemberRow{
			ID:              m.ID,
			PlanID:          m.PlanID,
			UserID:          m.UserID,
			Username:        m.Username,
			Nickname:        m.Nickname,
			IsAdmin:         m.IsAdmin,
			Disabled:        m.Disabled,
			SharePercent:    core.MathRound(m.SharePercent, 2),
			FixedBalanceUSD: core.MathRound(m.FixedBalanceUSD, 2),
			AllocatedUSD:    core.MathRound(alloc, 2),
			UsedUSD:         core.MathRound(used, 4),
			RemainingUSD:    rem,
			ConsumedPercent: consumedPct,
			CycleKey:        core.NonBlank(m.CycleKey, cycleKey),
			Exhausted:       exhausted,
			UpdatedAt:       core.APIDateTime(m.UpdatedAt),
		})
	}
	startStr := core.APIDateTime(cycleStart)
	endStr := core.APIDateTimePtr(cycleEndPointer(cycleEnd))
	return PlanRow{
		ID:                     plan.ID,
		PlanID:                 plan.PlanID,
		Name:                   plan.Name,
		Description:            plan.Description,
		Enabled:                plan.Enabled,
		ActiveNow:              activeNow,
		ResourceKey:            plan.ResourceKey,
		ResourceKind:           plan.ResourceKind,
		ResourceProvider:       plan.ResourceProvider,
		ResourceLabel:          core.NonBlank(resLabel, plan.ResourceKey),
		ResourceStatus:         resStatus,
		ResourceSharePercent:   core.MathRound(plan.ResourceSharePercent, 2),
		BudgetMode:             plan.BudgetMode,
		WindowKey:              plan.WindowKey,
		BaselineUSD:            core.MathRound(plan.BaselineUSD, 2),
		CycleMode:              plan.CycleMode,
		CycleDurationSeconds:   plan.CycleDurationSeconds,
		StartsAt:               core.APIDateTimePtr(plan.StartsAt),
		EndsAt:                 core.APIDateTimePtr(plan.EndsAt),
		CurrentCycleKey:        cycleKey,
		CurrentCycleStartAt:    &startStr,
		CurrentCycleEndAt:      endStr,
		AllocationMode:         plan.AllocationMode,
		RecalcIntervalMinutes:  plan.RecalcIntervalMinutes,
		ToleranceUSD:           core.MathRound(plan.ToleranceUSD, 2),
		Priority:               plan.Priority,
		AllowedModels:          plan.AllowedModels.Slice(),
		LastRecalcAt:           core.APIDateTimePtr(plan.LastRecalcAt),
		EffectiveWindowUSD:     core.MathRound(windowUSD, 2),
		EffectivePoolUSD:       core.MathRound(poolUSD, 2),
		PoolBasis:              basis,
		WindowRemainingPercent: remPct,
		TotalAssignedPercent:   core.MathRound(totalShare, 2),
		TotalAllocatedUSD:      core.MathRound(totalAlloc, 2),
		TotalUsedUSD:           core.MathRound(totalUsed, 4),
		TotalRemainingUSD:      core.MathRound(math.Max(0, totalAlloc-totalUsed), 4),
		Members:                memberRows,
		CreatedAt:              core.APIDateTime(plan.CreatedAt),
		UpdatedAt:              core.APIDateTime(plan.UpdatedAt),
	}
}

func (svc *Service) loadPlansState(ctx context.Context) (PlansStateResponse, error) {
	plans, membersByPlan, err := svc.loadAllPlanRecords(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	resByKey, _, err := svc.loadPoolResourcesMap(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	windowsByRes, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	now := time.Now()
	planRows := make([]PlanRow, 0, len(plans))
	for _, p := range plans {
		planRows = append(planRows, buildPlanRow(p, membersByPlan[p.ID], resByKey, windowsByRes, now))
	}
	logs, err := svc.loadPlanLogs(ctx, 200)
	if err != nil {
		return PlansStateResponse{}, err
	}
	syncView, err := svc.loadRouterSyncStatusViewFromData(ctx, plans, membersByPlan, resByKey, windowsByRes, now)
	if err != nil {
		return PlansStateResponse{}, err
	}
	resourceViews, err := svc.buildPoolResourceViews(ctx)
	if err != nil {
		return PlansStateResponse{}, err
	}
	return PlansStateResponse{
		Plans:      planRows,
		Logs:       logs,
		RouterSync: syncView,
		Resources:  resourceViews,
	}, nil
}

func (svc *Service) loadPlanLogs(ctx context.Context, limit int) ([]PlanLogItem, error) {
	if limit <= 0 || limit > planMaxLogs {
		limit = 200
	}
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT id, plan_id, plan_name, user_id, username, action,
		       previous_balance_usd, target_balance_usd, new_balance_usd, delta_usd,
		       share_percent, consumed_usd, plan_pool_usd, cycle_key, reason, CAST(created_at AS TEXT)
		FROM plan_logs
		ORDER BY id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlanLogItem{}
	for rows.Next() {
		var item PlanLogItem
		var prev, tgt, next sql.NullFloat64
		var createdAt string
		if err := rows.Scan(
			&item.ID, &item.PlanID, &item.PlanName, &item.UserID, &item.Username, &item.Action,
			&prev, &tgt, &next, &item.DeltaUSD,
			&item.SharePercent, &item.ConsumedUSD, &item.PlanPoolUSD, &item.CycleKey, &item.Reason, &createdAt,
		); err != nil {
			return nil, err
		}
		item.PreviousBalanceUSD = core.NullableFloat(prev)
		item.TargetBalanceUSD = core.NullableFloat(tgt)
		item.NewBalanceUSD = core.NullableFloat(next)
		if t, ok := core.ParseDBTime(createdAt); ok {
			item.CreatedAt = core.APIDateTime(t)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (svc *Service) loadPlanLogsForUser(ctx context.Context, userID int, limit int) ([]PlanLogItem, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT id, plan_id, plan_name, user_id, username, action,
		       previous_balance_usd, target_balance_usd, new_balance_usd, delta_usd,
		       share_percent, consumed_usd, plan_pool_usd, cycle_key, reason, CAST(created_at AS TEXT)
		FROM plan_logs
		WHERE user_id = ?
		ORDER BY id DESC
		LIMIT ?
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlanLogItem{}
	for rows.Next() {
		var item PlanLogItem
		var prev, tgt, next sql.NullFloat64
		var createdAt string
		if err := rows.Scan(
			&item.ID, &item.PlanID, &item.PlanName, &item.UserID, &item.Username, &item.Action,
			&prev, &tgt, &next, &item.DeltaUSD,
			&item.SharePercent, &item.ConsumedUSD, &item.PlanPoolUSD, &item.CycleKey, &item.Reason, &createdAt,
		); err != nil {
			return nil, err
		}
		item.PreviousBalanceUSD = core.NullableFloat(prev)
		item.TargetBalanceUSD = core.NullableFloat(tgt)
		item.NewBalanceUSD = core.NullableFloat(next)
		if t, ok := core.ParseDBTime(createdAt); ok {
			item.CreatedAt = core.APIDateTime(t)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (svc *Service) loadUserPlansBriefMap(ctx context.Context) (map[int][]core.UserPlanBrief, error) {
	plans, membersByPlan, err := svc.loadAllPlanRecords(ctx)
	if err != nil {
		return nil, err
	}
	resByKey, _, err := svc.loadPoolResourcesMap(ctx)
	if err != nil {
		return nil, err
	}
	windowsByRes, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := map[int][]core.UserPlanBrief{}
	for _, p := range plans {
		row := buildPlanRow(p, membersByPlan[p.ID], resByKey, windowsByRes, now)
		for _, m := range row.Members {
			out[m.UserID] = append(out[m.UserID], core.UserPlanBrief{
				PlanID:               row.ID,
				PlanCode:             row.PlanID,
				PlanName:             row.Name,
				Description:          row.Description,
				ResourceKey:          row.ResourceKey,
				ResourceKind:         row.ResourceKind,
				ResourceProvider:     row.ResourceProvider,
				ResourceLabel:        row.ResourceLabel,
				ResourceStatus:       row.ResourceStatus,
				BudgetMode:           row.BudgetMode,
				WindowKey:            row.WindowKey,
				CycleMode:            row.CycleMode,
				CycleDurationSeconds: row.CycleDurationSeconds,
				AllocationMode:       row.AllocationMode,
				SharePercent:         m.SharePercent,
				AllocatedUSD:         m.AllocatedUSD,
				UsedUSD:              m.UsedUSD,
				RemainingUSD:         m.RemainingUSD,
				ConsumedPercent:      m.ConsumedPercent,
				Enabled:              row.Enabled,
				ActiveNow:            row.ActiveNow,
				Exhausted:            m.Exhausted,
				CurrentCycleStartAt:  row.CurrentCycleStartAt,
				CurrentCycleEndAt:    row.CurrentCycleEndAt,
				EffectivePoolUSD:     row.EffectivePoolUSD,
				PoolBasis:            row.PoolBasis,
				ResourceSharePercent: row.ResourceSharePercent,
			})
		}
	}
	return out, nil
}

func (svc *Service) currentUserPlansSummary(ctx context.Context, userID int) (CurrentUserPlansResponse, error) {
	rows, err := svc.rt.ReadConn().QueryContext(ctx, `
		SELECT p.id, p.plan_id, p.name, p.description, p.enabled,
		       p.resource_key, p.resource_kind, p.resource_provider, p.resource_label, p.resource_share_percent,
		       p.budget_mode, p.window_key, p.baseline_usd, p.cycle_mode, p.cycle_duration_seconds,
		       CAST(p.starts_at AS TEXT), CAST(p.ends_at AS TEXT),
		       p.current_cycle_key, CAST(p.current_cycle_start_at AS TEXT), CAST(p.current_cycle_end_at AS TEXT),
		       p.allocation_mode, p.recalc_interval_minutes, p.tolerance_usd, p.priority, p.allowed_models_json,
		       CAST(p.last_recalc_at AS TEXT), CAST(p.created_at AS TEXT), CAST(p.updated_at AS TEXT),
		       pm.id, pm.share_percent, pm.fixed_balance_usd, pm.allocated_usd, pm.used_usd,
		       pm.cycle_key, pm.exhausted, CAST(pm.updated_at AS TEXT)
		FROM plan_members pm
		JOIN plans p ON p.id = pm.plan_id
		WHERE pm.user_id = ?
		ORDER BY p.id ASC
	`, userID)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	defer rows.Close()

	type userPlanEntry struct {
		plan   planRecord
		member planMemberRecord
	}
	var entries []userPlanEntry
	var neededKeys []string
	for rows.Next() {
		var p planRecord
		var m planMemberRecord
		var startsAt, endsAt, curStart, curEnd, lastRecalc sql.NullString
		var createdAt, updatedAt, mUpdatedAt string
		if err := rows.Scan(
			&p.ID, &p.PlanID, &p.Name, &p.Description, &p.Enabled,
			&p.ResourceKey, &p.ResourceKind, &p.ResourceProvider, &p.ResourceLabel, &p.ResourceSharePercent,
			&p.BudgetMode, &p.WindowKey, &p.BaselineUSD, &p.CycleMode, &p.CycleDurationSeconds,
			&startsAt, &endsAt,
			&p.CurrentCycleKey, &curStart, &curEnd,
			&p.AllocationMode, &p.RecalcIntervalMinutes, &p.ToleranceUSD, &p.Priority, &p.AllowedModels,
			&lastRecalc, &createdAt, &updatedAt,
			&m.ID, &m.SharePercent, &m.FixedBalanceUSD, &m.AllocatedUSD, &m.UsedUSD,
			&m.CycleKey, &m.Exhausted, &mUpdatedAt,
		); err != nil {
			return CurrentUserPlansResponse{}, err
		}
		p.StartsAt = core.TimePtr(startsAt)
		p.EndsAt = core.TimePtr(endsAt)
		p.CurrentCycleStartAt = core.TimePtr(curStart)
		p.CurrentCycleEndAt = core.TimePtr(curEnd)
		p.LastRecalcAt = core.TimePtr(lastRecalc)
		p.CreatedAt = mustParseDBTime(createdAt)
		p.UpdatedAt = mustParseDBTime(updatedAt)
		m.PlanID = p.ID
		m.UserID = userID
		m.UpdatedAt = mustParseDBTime(mUpdatedAt)
		entries = append(entries, userPlanEntry{plan: p, member: m})
		if p.ResourceKey != "" {
			neededKeys = append(neededKeys, p.ResourceKey)
		}
	}
	if err := rows.Err(); err != nil {
		return CurrentUserPlansResponse{}, err
	}

	resByKey, _, err := svc.loadPoolResourcesMap(ctx)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	windowsByRes, err := svc.loadPoolResourceWindowsForKeys(ctx, neededKeys)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	now := time.Now()
	items := make([]core.UserPlanBrief, 0, len(entries))
	resp := CurrentUserPlansResponse{}
	for _, entry := range entries {
		row := buildPlanRow(entry.plan, []planMemberRecord{entry.member}, resByKey, windowsByRes, now)
		if len(row.Members) == 0 {
			continue
		}
		m := row.Members[0]
		item := core.UserPlanBrief{
			PlanID:               row.ID,
			PlanCode:             row.PlanID,
			PlanName:             row.Name,
			Description:          row.Description,
			ResourceKey:          row.ResourceKey,
			ResourceKind:         row.ResourceKind,
			ResourceProvider:     row.ResourceProvider,
			ResourceLabel:        row.ResourceLabel,
			ResourceStatus:       row.ResourceStatus,
			BudgetMode:           row.BudgetMode,
			WindowKey:            row.WindowKey,
			CycleMode:            row.CycleMode,
			CycleDurationSeconds: row.CycleDurationSeconds,
			AllocationMode:       row.AllocationMode,
			SharePercent:         m.SharePercent,
			AllocatedUSD:         m.AllocatedUSD,
			UsedUSD:              m.UsedUSD,
			RemainingUSD:         m.RemainingUSD,
			ConsumedPercent:      m.ConsumedPercent,
			Enabled:              row.Enabled,
			ActiveNow:            row.ActiveNow,
			Exhausted:            m.Exhausted,
			CurrentCycleStartAt:  row.CurrentCycleStartAt,
			CurrentCycleEndAt:    row.CurrentCycleEndAt,
			EffectivePoolUSD:     row.EffectivePoolUSD,
			PoolBasis:            row.PoolBasis,
			ResourceSharePercent: row.ResourceSharePercent,
		}
		items = append(items, item)
		if item.ActiveNow {
			resp.ActivePlanCount++
			if !item.Exhausted && item.RemainingUSD > 0 {
				resp.EligiblePlanCount++
			}
			resp.TotalAllocatedUSD = core.MathRound(resp.TotalAllocatedUSD+item.AllocatedUSD, 2)
			resp.TotalUsedUSD = core.MathRound(resp.TotalUsedUSD+item.UsedUSD, 4)
			resp.TotalRemainingUSD = core.MathRound(resp.TotalRemainingUSD+item.RemainingUSD, 4)
		}
	}
	userLogs, err := svc.loadPlanLogsForUser(ctx, userID, 50)
	if err != nil {
		return CurrentUserPlansResponse{}, err
	}
	resp.Plans = items
	resp.Logs = userLogs
	return resp, nil
}

func (svc *Service) loadPlanResources(ctx context.Context) (PlanResourcesResponse, error) {
	// Best-effort live sync from CPA so newly added credentials/providers appear immediately.
	_, _ = svc.syncPoolResources(ctx)

	resources, err := svc.buildPoolResourceViews(ctx)
	if err != nil {
		return PlanResourcesResponse{}, err
	}
	users, err := svc.deps.Users.AllUsers(ctx)
	if err != nil {
		return PlanResourcesResponse{}, err
	}
	userOpts := make([]PlanUserOption, 0, len(users))
	for _, u := range users {
		userOpts = append(userOpts, PlanUserOption{
			UserID:   u.ID,
			Username: u.Username,
			Nickname: u.Nickname,
			IsAdmin:  u.IsAdmin,
			Disabled: u.DisabledAt != nil,
		})
	}
	sort.Slice(userOpts, func(i, j int) bool { return userOpts[i].UserID < userOpts[j].UserID })

	return PlanResourcesResponse{
		Resources: resources,
		Users:     userOpts,
	}, nil
}

func parseOptionalPlanTime(raw *string) (*time.Time, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	text := strings.TrimSpace(*raw)
	if t, ok := core.ParseDBTime(text); ok {
		inLoc := t.In(core.TimeLocation)
		return &inLoc, nil
	}
	return nil, core.ValidationError("时间格式无效，请使用 ISO-8601 格式")
}

func (svc *Service) validateAndNormalizePlanPayload(ctx context.Context, editingPlanID int, p planSavePayload) (planRecord, []planMemberInput, error) {
	planID := strings.TrimSpace(p.PlanID)
	if editingPlanID == 0 {
		if planID == "" || len(planID) > 80 || !planIDPattern.MatchString(planID) {
			return planRecord{}, nil, core.ValidationError("计划 ID 不能为空，且只能包含数字、字母、下划线和短横线，开头必须为数字或字母（最多 80 个字符）")
		}
		var dup bool
		if err := svc.rt.ReadConn().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM plans WHERE plan_id = ?)`, planID).Scan(&dup); err != nil {
			return planRecord{}, nil, err
		}
		if dup {
			return planRecord{}, nil, core.ConflictError("计划 ID 已存在，请使用其他值")
		}
	}
	name := strings.TrimSpace(p.Name)
	if name == "" || len(name) > 160 {
		return planRecord{}, nil, core.ValidationError("计划名称不能为空且不能超过 160 个字符")
	}
	enabled := true
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	allocMode := strings.TrimSpace(p.AllocationMode)
	if allocMode != PlanAllocationPercent && allocMode != PlanAllocationFixed {
		return planRecord{}, nil, core.ValidationError("分配模式必须是占比模式 (percent) 或固定余额模式 (fixed)")
	}
	recalcMin := p.RecalcIntervalMinutes
	if recalcMin <= 0 {
		recalcMin = 5
	}
	if recalcMin > 1440 {
		recalcMin = 1440
	}
	tolerance := p.ToleranceUSD
	if math.IsNaN(tolerance) || math.IsInf(tolerance, 0) || tolerance < 0 {
		return planRecord{}, nil, core.ValidationError("金额容差不能为负数")
	}
	if p.Priority < planMinPriority || p.Priority > planMaxPriority {
		return planRecord{}, nil, core.ValidationError(fmt.Sprintf("优先级必须在 %d 到 %d 之间", planMinPriority, planMaxPriority))
	}
	allowedModels, err := cleanAllowedModels(p.AllowedModels)
	if err != nil {
		return planRecord{}, nil, err
	}
	startsAt, err := parseOptionalPlanTime(p.StartsAt)
	if err != nil {
		return planRecord{}, nil, err
	}
	endsAt, err := parseOptionalPlanTime(p.EndsAt)
	if err != nil {
		return planRecord{}, nil, err
	}

	resourceKey := strings.TrimSpace(p.ResourceKey)
	if resourceKey == "" {
		return planRecord{}, nil, core.ValidationError("请选择要绑定的资源（凭证或 AI 供应商）")
	}
	res, found, err := svc.loadPoolResourceByKey(ctx, resourceKey)
	if err != nil {
		return planRecord{}, nil, err
	}
	if !found {
		// Try one live sync in case the resource was just added in CPA.
		if _, syncErr := svc.syncPoolResources(ctx); syncErr == nil {
			res, found, err = svc.loadPoolResourceByKey(ctx, resourceKey)
			if err != nil {
				return planRecord{}, nil, err
			}
		}
	}
	if !found {
		return planRecord{}, nil, core.ValidationError("所选资源不存在于资源池，请先同步资源池")
	}

	share := p.ResourceSharePercent
	if share == 0 && res.Kind == pool.KindProvider {
		share = 100
	}
	if math.IsNaN(share) || math.IsInf(share, 0) || share <= 0 || share > 100 {
		return planRecord{}, nil, core.ValidationError("资源占比必须在 (0, 100] 范围内")
	}
	share = core.MathRound(share, 2)
	if enabled {
		if err := svc.validateEnabledPlanShare(ctx, editingPlanID, resourceKey, res.Kind, share); err != nil {
			return planRecord{}, nil, err
		}
	}

	budgetMode := strings.TrimSpace(p.BudgetMode)
	if budgetMode == "" {
		if res.Capabilities.WindowQuota {
			budgetMode = PlanBudgetWindowForecast
		} else {
			budgetMode = PlanBudgetFixed
		}
	}
	if budgetMode != PlanBudgetWindowForecast && budgetMode != PlanBudgetFixed {
		return planRecord{}, nil, core.ValidationError("预算模式必须是窗口推测 (window_forecast) 或固定总额 (fixed)")
	}
	if budgetMode == PlanBudgetWindowForecast && !res.Capabilities.WindowQuota {
		return planRecord{}, nil, core.ValidationError("当前资源不支持官方窗口额度推测，请选择固定总额 (fixed) 模式")
	}

	windowKey := strings.TrimSpace(p.WindowKey)
	if budgetMode == PlanBudgetFixed {
		if windowKey == "" {
			windowKey = PlanWindowNone
		}
		if math.IsNaN(p.BaselineUSD) || math.IsInf(p.BaselineUSD, 0) || p.BaselineUSD < 0 {
			return planRecord{}, nil, core.ValidationError("固定总额不能小于 0")
		}
	} else {
		if windowKey == "" || windowKey == PlanWindowNone {
			return planRecord{}, nil, core.ValidationError("窗口推测模式必须选择对应窗口（如 5h / daily / weekly / monthly）")
		}
		if math.IsNaN(p.BaselineUSD) || math.IsInf(p.BaselineUSD, 0) || p.BaselineUSD <= 0 {
			return planRecord{}, nil, core.ValidationError("窗口推测模式必须填写大于 0 的额度基线（作为无观测推测时的保底额度）")
		}
	}

	cm := strings.TrimSpace(p.CycleMode)
	var cycleDur int64
	switch cm {
	case PlanCycleNeverExpires:
		startsAt, endsAt = nil, nil
	case PlanCycleOneTime:
		if startsAt == nil || endsAt == nil || !endsAt.After(*startsAt) {
			return planRecord{}, nil, core.ValidationError("单次时间段周期必须填写有效的开始和结束时间，且结束时间晚于开始时间")
		}
		cycleDur = int64(endsAt.Sub(*startsAt).Seconds())
	case PlanCycleFixedCycle:
		if p.CycleDurationSeconds != 0 {
			if p.CycleDurationSeconds < 300 || p.CycleDurationSeconds > int64(math.MaxInt64)/int64(time.Second) {
				return planRecord{}, nil, core.ValidationError("固定循环周期必须是可用的时长，且不短于 5 分钟")
			}
			cycleDur = p.CycleDurationSeconds
		} else if windowKey == PlanWindowMonthly {
			// A zero duration keeps the calendar-month behavior of existing plans.
		} else if windowKey != "" && windowKey != PlanWindowNone {
			cycleDur = defaultPeriodSecondsForWindow(windowKey)
		} else {
			return planRecord{}, nil, core.ValidationError("固定循环周期必须填写有效的周期时长（至少 300 秒）")
		}
	case PlanCycleFollowResource:
		if !res.Capabilities.FollowCycle {
			return planRecord{}, nil, core.ValidationError("当前资源不支持跟随资源官方重置周期，请选择固定循环周期或单次时间段")
		}
		if windowKey == "" || windowKey == PlanWindowNone || windowKey == PlanWindowMonthly {
			return planRecord{}, nil, core.ValidationError("跟随资源周期模式需要绑定具体官方窗口（不支持月度外推窗口）")
		}
		cycleDur = defaultPeriodSecondsForWindow(windowKey)
	default:
		return planRecord{}, nil, core.ValidationError("周期模式必须是 one_time、fixed_cycle、follow_resource 或 never_expires")
	}

	rec := planRecord{
		ID:                    editingPlanID,
		PlanID:                planID,
		Name:                  name,
		Description:           strings.TrimSpace(p.Description),
		Enabled:               enabled,
		ResourceKey:           res.ResourceKey,
		ResourceKind:          res.Kind,
		ResourceProvider:      res.Provider,
		ResourceLabel:         core.NonBlank(res.DisplayName, res.ResourceKey),
		ResourceSharePercent:  share,
		BudgetMode:            budgetMode,
		WindowKey:             windowKey,
		BaselineUSD:           core.MathRound(p.BaselineUSD, 2),
		CycleMode:             cm,
		CycleDurationSeconds:  cycleDur,
		StartsAt:              startsAt,
		EndsAt:                endsAt,
		AllocationMode:        allocMode,
		RecalcIntervalMinutes: recalcMin,
		ToleranceUSD:          core.MathRound(tolerance, 4),
		Priority:              p.Priority,
		AllowedModels:         allowedModels,
	}

	seenUsers := map[int]struct{}{}
	cleanMembers := make([]planMemberInput, 0, len(p.Members))
	totalShare := 0.0
	for _, m := range p.Members {
		if m.UserID <= 0 {
			continue
		}
		if _, dup := seenUsers[m.UserID]; dup {
			return planRecord{}, nil, core.ValidationError("同一计划内不能重复添加相同用户")
		}
		seenUsers[m.UserID] = struct{}{}
		var exists bool
		if err := svc.rt.ReadConn().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = ?)`, m.UserID).Scan(&exists); err != nil {
			return planRecord{}, nil, err
		}
		if !exists {
			return planRecord{}, nil, core.ValidationError(fmt.Sprintf("用户 ID %d 不存在", m.UserID))
		}
		if allocMode == PlanAllocationPercent {
			if math.IsNaN(m.SharePercent) || math.IsInf(m.SharePercent, 0) || m.SharePercent < 0 || m.SharePercent > 100 {
				return planRecord{}, nil, core.ValidationError("成员占比必须在 0 到 100 之间")
			}
			totalShare += m.SharePercent
			cleanMembers = append(cleanMembers, planMemberInput{
				UserID:       m.UserID,
				SharePercent: core.MathRound(m.SharePercent, 2),
			})
		} else {
			if math.IsNaN(m.FixedBalanceUSD) || math.IsInf(m.FixedBalanceUSD, 0) || m.FixedBalanceUSD < 0 {
				return planRecord{}, nil, core.ValidationError("成员固定余额不能小于 0")
			}
			cleanMembers = append(cleanMembers, planMemberInput{
				UserID:          m.UserID,
				FixedBalanceUSD: core.MathRound(m.FixedBalanceUSD, 2),
			})
		}
	}
	if allocMode == PlanAllocationPercent && totalShare > 100.0001 {
		return planRecord{}, nil, core.ValidationError(fmt.Sprintf("计划内成员占比之和为 %.2f%%，不能超过 100%%", totalShare))
	}

	return rec, cleanMembers, nil
}

func (svc *Service) validateEnabledPlanShare(ctx context.Context, planID int, resourceKey, kind string, share float64) error {
	if kind != pool.KindCredential {
		return nil
	}
	var otherSum float64
	if err := svc.rt.ReadConn().QueryRowContext(ctx, `
		SELECT COALESCE(SUM(resource_share_percent), 0) FROM plans
		WHERE enabled = 1 AND resource_key = ? AND id <> ?
	`, resourceKey, planID).Scan(&otherSum); err != nil {
		return err
	}
	if otherSum+share > 100.0001 {
		return core.ValidationError(fmt.Sprintf("该凭证资源已分配 %.2f%%，加上本次 %.2f%% 将超过 100%%", otherSum, share))
	}
	return nil
}

func (svc *Service) createPlan(ctx context.Context, payload planSavePayload) (PlanRow, error) {
	svc.rt.UsageMu.Lock()
	rec, members, err := svc.validateAndNormalizePlanPayload(ctx, 0, payload)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	windowsByRes, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	now := time.Now()
	nowStr := core.DBTime(now)
	rec.CreatedAt = now
	rec.UpdatedAt = now
	cycleKey, cycleStart, cycleEnd, _ := resolvePlanCycle(rec, windowsByRes, now)
	_, poolUSD, _, _ := computePlanEffectivePool(rec, windowsByRes)

	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO plans (
			plan_id, name, description, enabled,
			resource_key, resource_kind, resource_provider, resource_label, resource_share_percent,
			budget_mode, window_key, baseline_usd, cycle_mode, cycle_duration_seconds,
			starts_at, ends_at, current_cycle_key, current_cycle_start_at, current_cycle_end_at,
			allocation_mode, recalc_interval_minutes, tolerance_usd, priority, allowed_models_json,
			last_recalc_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		rec.PlanID, rec.Name, rec.Description, rec.Enabled,
		rec.ResourceKey, rec.ResourceKind, rec.ResourceProvider, rec.ResourceLabel, rec.ResourceSharePercent,
		rec.BudgetMode, rec.WindowKey, rec.BaselineUSD, rec.CycleMode, rec.CycleDurationSeconds,
		core.DBTimePtr(rec.StartsAt), core.DBTimePtr(rec.EndsAt), cycleKey, core.DBTime(cycleStart), core.DBTimePtr(cycleEndPointer(cycleEnd)),
		rec.AllocationMode, rec.RecalcIntervalMinutes, rec.ToleranceUSD, rec.Priority, rec.AllowedModels,
		nowStr, nowStr, nowStr,
	)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		if core.IsUniqueConstraintError(err) {
			return PlanRow{}, core.ConflictError("计划 ID 已存在，请使用其他值")
		}
		return PlanRow{}, err
	}
	planID64, _ := res.LastInsertId()
	planID := int(planID64)

	for _, m := range members {
		var alloc float64
		if rec.AllocationMode == PlanAllocationFixed {
			alloc = core.MathRound(m.FixedBalanceUSD, 2)
		} else {
			alloc = core.MathRound(poolUSD*(m.SharePercent/100.0), 2)
		}
		exhausted := alloc <= 0
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO plan_members (
				plan_id, user_id, share_percent, fixed_balance_usd, allocated_usd, used_usd, cycle_key, exhausted, updated_at
			) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?)
		`, planID, m.UserID, m.SharePercent, m.FixedBalanceUSD, alloc, cycleKey, exhausted, nowStr); err != nil {
			svc.rt.UsageMu.Unlock()
			return PlanRow{}, err
		}
	}
	svc.insertPlanLogTx(ctx, tx, planID, rec.Name, 0, "", "plan_created", nil, nil, nil, 0, 0, 0, poolUSD, cycleKey, fmt.Sprintf("创建计划（%d 位成员）", len(members)), nowStr)
	if err := tx.Commit(); err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed = true
	svc.rt.BumpUsageRev()
	svc.rt.UsageMu.Unlock()

	svc.bumpRouterRulesAndPushAsync(ctx)
	return svc.getPlanRow(ctx, planID)
}

func (svc *Service) updatePlan(ctx context.Context, planID int, payload planSavePayload) (PlanRow, error) {
	svc.rt.UsageMu.Lock()
	existing, err := scanPlanRecord(svc.rt.DB.QueryRowContext(ctx, `SELECT `+planSelectColumns+` FROM plans WHERE id = ?`, planID))
	if errors.Is(err, sql.ErrNoRows) {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, core.NotFoundError("计划不存在")
	}
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}

	if incomingPlanID := strings.TrimSpace(payload.PlanID); incomingPlanID != "" && incomingPlanID != existing.PlanID {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, core.ValidationError("计划 ID 创建后不可修改")
	}

	rec, members, err := svc.validateAndNormalizePlanPayload(ctx, planID, payload)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	rec.PlanID = existing.PlanID
	windowsByRes, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	rec.CreatedAt = existing.CreatedAt
	rec.CurrentCycleKey = existing.CurrentCycleKey
	rec.CurrentCycleStartAt = existing.CurrentCycleStartAt
	rec.CurrentCycleEndAt = existing.CurrentCycleEndAt
	if rec.ResourceKey != existing.ResourceKey || rec.BudgetMode != existing.BudgetMode || rec.WindowKey != existing.WindowKey || rec.CycleMode != existing.CycleMode || rec.CycleDurationSeconds != existing.CycleDurationSeconds {
		rec.CurrentCycleKey = ""
		rec.CurrentCycleStartAt = nil
		rec.CurrentCycleEndAt = nil
	}

	now := time.Now()
	nowStr := core.DBTime(now)
	cycleKey, cycleStart, cycleEnd, _ := resolvePlanCycle(rec, windowsByRes, now)
	_, poolUSD, _, _ := computePlanEffectivePool(rec, windowsByRes)

	existingMembers := map[int]planMemberRecord{}
	mRows, err := svc.rt.DB.QueryContext(ctx, `
		SELECT id, user_id, allocated_usd, used_usd, cycle_key FROM plan_members WHERE plan_id = ?
	`, planID)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	for mRows.Next() {
		var m planMemberRecord
		if err := mRows.Scan(&m.ID, &m.UserID, &m.AllocatedUSD, &m.UsedUSD, &m.CycleKey); err == nil {
			existingMembers[m.UserID] = m
		}
	}
	mRows.Close()

	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(ctx, `
		UPDATE plans
		SET name = ?, description = ?, enabled = ?,
		    resource_key = ?, resource_kind = ?, resource_provider = ?, resource_label = ?, resource_share_percent = ?,
		    budget_mode = ?, window_key = ?, baseline_usd = ?, cycle_mode = ?, cycle_duration_seconds = ?,
		    starts_at = ?, ends_at = ?, current_cycle_key = ?, current_cycle_start_at = ?, current_cycle_end_at = ?,
		    allocation_mode = ?, recalc_interval_minutes = ?, tolerance_usd = ?, priority = ?, allowed_models_json = ?,
		    last_recalc_at = ?, updated_at = ?
		WHERE id = ?
	`,
		rec.Name, rec.Description, rec.Enabled,
		rec.ResourceKey, rec.ResourceKind, rec.ResourceProvider, rec.ResourceLabel, rec.ResourceSharePercent,
		rec.BudgetMode, rec.WindowKey, rec.BaselineUSD, rec.CycleMode, rec.CycleDurationSeconds,
		core.DBTimePtr(rec.StartsAt), core.DBTimePtr(rec.EndsAt), cycleKey, core.DBTime(cycleStart), core.DBTimePtr(cycleEndPointer(cycleEnd)),
		rec.AllocationMode, rec.RecalcIntervalMinutes, rec.ToleranceUSD, rec.Priority, rec.AllowedModels,
		nowStr, nowStr, planID,
	); err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}

	keepUserIDs := map[int]bool{}
	for _, m := range members {
		keepUserIDs[m.UserID] = true
		var alloc float64
		if rec.AllocationMode == PlanAllocationFixed {
			alloc = core.MathRound(m.FixedBalanceUSD, 2)
		} else {
			alloc = core.MathRound(poolUSD*(m.SharePercent/100.0), 2)
		}
		used := 0.0
		if old, ok := existingMembers[m.UserID]; ok {
			if old.CycleKey == cycleKey {
				used = old.UsedUSD
			}
			exhausted := alloc <= 0 || used >= alloc
			if _, err := tx.ExecContext(ctx, `
				UPDATE plan_members
				SET share_percent = ?, fixed_balance_usd = ?, allocated_usd = ?, used_usd = ?, cycle_key = ?, exhausted = ?, updated_at = ?
				WHERE id = ?
			`, m.SharePercent, m.FixedBalanceUSD, alloc, core.MathRound(used, 8), cycleKey, exhausted, nowStr, old.ID); err != nil {
				svc.rt.UsageMu.Unlock()
				return PlanRow{}, err
			}
		} else {
			exhausted := alloc <= 0
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO plan_members (
					plan_id, user_id, share_percent, fixed_balance_usd, allocated_usd, used_usd, cycle_key, exhausted, updated_at
				) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?)
			`, planID, m.UserID, m.SharePercent, m.FixedBalanceUSD, alloc, cycleKey, exhausted, nowStr); err != nil {
				svc.rt.UsageMu.Unlock()
				return PlanRow{}, err
			}
		}
	}
	for uid, old := range existingMembers {
		if !keepUserIDs[uid] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM plan_members WHERE id = ?`, old.ID); err != nil {
				svc.rt.UsageMu.Unlock()
				return PlanRow{}, err
			}
		}
	}

	svc.insertPlanLogTx(ctx, tx, planID, rec.Name, 0, "", "plan_updated", nil, nil, nil, 0, 0, 0, poolUSD, cycleKey, fmt.Sprintf("更新计划配置（%d 位成员）", len(members)), nowStr)
	if err := tx.Commit(); err != nil {
		svc.rt.UsageMu.Unlock()
		return PlanRow{}, err
	}
	committed = true
	if rec.Name != existing.Name {
		svc.rt.BumpUsageRev()
	}
	svc.rt.UsageMu.Unlock()

	svc.bumpRouterRulesAndPushAsync(ctx)
	return svc.getPlanRow(ctx, planID)
}

func (svc *Service) deletePlan(ctx context.Context, planID int) error {
	svc.rt.UsageMu.Lock()
	var name string
	err := svc.rt.DB.QueryRowContext(ctx, `SELECT name FROM plans WHERE id = ?`, planID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		svc.rt.UsageMu.Unlock()
		return core.NotFoundError("计划不存在")
	}
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return err
	}
	tx, err := svc.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		svc.rt.UsageMu.Unlock()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM plans WHERE id = ?`, planID); err != nil {
		_ = tx.Rollback()
		svc.rt.UsageMu.Unlock()
		return err
	}
	svc.insertPlanLogTx(ctx, tx, planID, name, 0, "", "plan_deleted", nil, nil, nil, 0, 0, 0, 0, "", "删除计划", core.DBTime(time.Now()))
	if err := tx.Commit(); err != nil {
		svc.rt.UsageMu.Unlock()
		return err
	}
	svc.rt.BumpUsageRev()
	svc.rt.UsageMu.Unlock()
	svc.bumpRouterRulesAndPushAsync(ctx)
	return nil
}

func (svc *Service) getPlanRow(ctx context.Context, planID int) (PlanRow, error) {
	plans, membersByPlan, err := svc.loadAllPlanRecords(ctx)
	if err != nil {
		return PlanRow{}, err
	}
	resByKey, _, err := svc.loadPoolResourcesMap(ctx)
	if err != nil {
		return PlanRow{}, err
	}
	windowsByRes, _, err := svc.loadPoolResourceWindowsMap(ctx)
	if err != nil {
		return PlanRow{}, err
	}
	now := time.Now()
	for _, p := range plans {
		if p.ID == planID {
			return buildPlanRow(p, membersByPlan[p.ID], resByKey, windowsByRes, now), nil
		}
	}
	return PlanRow{}, core.NotFoundError("计划不存在")
}

func (svc *Service) handlePlans(w http.ResponseWriter, r *http.Request) error {
	if _, err := svc.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/plans"), "/")
	switch path {
	case "", "state":
		switch r.Method {
		case http.MethodGet:
			state, err := svc.loadPlansState(r.Context())
			if err != nil {
				return err
			}
			raw, err := json.Marshal(state)
			if err != nil {
				return err
			}
			etag := core.ComputeContentETag(raw)
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "no-cache")
			if core.ETagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return nil
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(raw)
			return nil
		case http.MethodPost:
			var payload planSavePayload
			if err := core.DecodeJSON(r, &payload); err != nil {
				return err
			}
			row, err := svc.createPlan(r.Context(), payload)
			if err != nil {
				return err
			}
			core.WriteJSON(w, http.StatusCreated, row)
			return nil
		default:
			return core.MethodNotAllowed()
		}
	case "resources":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		res, err := svc.loadPlanResources(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, res)
		return nil
	case "resource-models":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		res, err := svc.loadResourceModels(r.Context(), r.URL.Query().Get("resource_key"))
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, res)
		return nil
	case "recalculate":
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		if _, err := svc.reconcileAllPlans(r.Context(), true, "手动触发计划重算"); err != nil {
			return err
		}
		state, err := svc.loadPlansState(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, state)
		return nil
	case "router-sync":
		switch r.Method {
		case http.MethodGet:
			view, err := svc.loadRouterSyncStatusView(r.Context())
			if err != nil {
				return err
			}
			core.WriteJSON(w, http.StatusOK, view)
			return nil
		case http.MethodPut:
			var payload routerSyncUpdatePayload
			if err := core.DecodeJSON(r, &payload); err != nil {
				return err
			}
			view, err := svc.updateRouterSyncSettings(r.Context(), payload)
			if err != nil {
				return err
			}
			core.WriteJSON(w, http.StatusOK, view)
			return nil
		default:
			return core.MethodNotAllowed()
		}
	case "router-sync/push":
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		view, err := svc.pushRouterRulesNow(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, view)
		return nil
	default:
		parts := strings.Split(path, "/")
		planID, err := core.ParseIntPath(parts[0])
		if err != nil {
			return core.NotFoundError("Not Found")
		}
		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				row, err := svc.getPlanRow(r.Context(), planID)
				if err != nil {
					return err
				}
				core.WriteJSON(w, http.StatusOK, row)
				return nil
			case http.MethodPut:
				var payload planSavePayload
				if err := core.DecodeJSON(r, &payload); err != nil {
					return err
				}
				row, err := svc.updatePlan(r.Context(), planID, payload)
				if err != nil {
					return err
				}
				core.WriteJSON(w, http.StatusOK, row)
				return nil
			case http.MethodPatch:
				var payload struct {
					Enabled *bool `json:"enabled"`
				}
				if err := core.DecodeJSON(r, &payload); err != nil {
					return err
				}
				if payload.Enabled == nil {
					return core.ValidationError("请选择计划启用状态")
				}
				row, err := svc.setPlanEnabled(r.Context(), planID, *payload.Enabled)
				if err != nil {
					return err
				}
				core.WriteJSON(w, http.StatusOK, row)
				return nil
			case http.MethodDelete:
				if err := svc.deletePlan(r.Context(), planID); err != nil {
					return err
				}
				core.WriteNoContent(w)
				return nil
			default:
				return core.MethodNotAllowed()
			}
		}
		if len(parts) == 2 && parts[1] == "reset" {
			if err := core.RequireMethod(r, http.MethodPost); err != nil {
				return err
			}
			var payload struct {
				RestartCycle bool `json:"restart_cycle"`
			}
			if err := core.DecodeJSON(r, &payload); err != nil {
				return err
			}
			row, err := svc.resetPlan(r.Context(), planID, payload.RestartCycle)
			if err != nil {
				return err
			}
			core.WriteJSON(w, http.StatusOK, row)
			return nil
		}
		if len(parts) == 2 && parts[1] == "recalculate" {
			if err := core.RequireMethod(r, http.MethodPost); err != nil {
				return err
			}
			svc.rt.UsageMu.Lock()
			plans, membersByPlan, err := svc.loadAllPlanRecords(r.Context())
			if err != nil {
				svc.rt.UsageMu.Unlock()
				return err
			}
			windowsByRes, _, err := svc.loadPoolResourceWindowsMap(r.Context())
			if err != nil {
				svc.rt.UsageMu.Unlock()
				return err
			}
			found := false
			dirty := false
			for _, p := range plans {
				if p.ID == planID {
					found = true
					_, dirty, err = svc.reconcileSinglePlanLocked(r.Context(), p, membersByPlan[p.ID], windowsByRes, time.Now(), true, "手动重算单个计划")
					break
				}
			}
			svc.rt.UsageMu.Unlock()
			if err != nil {
				return err
			}
			if !found {
				return core.NotFoundError("计划不存在")
			}
			if dirty {
				svc.bumpRouterRulesAndPushAsync(r.Context())
			}
			row, err := svc.getPlanRow(r.Context(), planID)
			if err != nil {
				return err
			}
			core.WriteJSON(w, http.StatusOK, row)
			return nil
		}
		return core.NotFoundError("Not Found")
	}
}

func (svc *Service) handleCurrentUserPlans(w http.ResponseWriter, r *http.Request) error {
	user, err := svc.rt.ReadyUser(r.Context(), r)
	if err != nil {
		return err
	}
	if err := core.RequireMethod(r, http.MethodGet); err != nil {
		return err
	}
	summary, err := svc.currentUserPlansSummary(r.Context(), user.ID)
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, summary)
	return nil
}
