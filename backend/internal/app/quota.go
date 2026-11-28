package app

import (
	"context"
	"math"
	"strings"
)

// Users no longer hold fixed balances; quotas are governed exclusively by Plans.
// Key creation is never blocked by user-level fixed balances.
func (a *App) ensureUserQuotaReadyForKeys(_ context.Context, _ int) error {
	return nil
}

func (a *App) applyQuotaCharge(ctx context.Context, record UsageRecord) error {
	return a.applyQuotaChargeWithPrices(ctx, record, nil)
}

func (a *App) applyQuotaChargeWithPrices(ctx context.Context, record UsageRecord, cachedPrices *map[[2]string]ModelPrice) error {
	return a.applyPlanChargeWithPrices(ctx, record, cachedPrices)
}

func normalizedQuotaAmount(value *float64) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
		return nil, validationError("额度金额不能小于 0")
	}
	normalized := mathRound(*value, 8)
	if math.IsInf(normalized, 0) {
		return nil, validationError("额度金额过大")
	}
	return &normalized, nil
}

func quotaAmountArg(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

func minQuotaAmount(left, right float64) float64 {
	if left < right {
		return mathRound(left, 8)
	}
	return mathRound(right, 8)
}

func maxQuotaAmount(left, right float64) float64 {
	if left > right {
		return left
	}
	return right
}

func isUniqueConstraintError(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "unique")
}
