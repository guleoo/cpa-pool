package users

import (
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"context"
)

// Users no longer hold fixed balances; quotas are governed exclusively by Plans.
// Key creation is never blocked by user-level fixed balances.
func (s *Service) ensureUserQuotaReadyForKeys(_ context.Context, _ int) error {
	return nil
}

func (s *Service) applyQuotaCharge(ctx context.Context, record core.UsageRecord) error {
	return s.applyQuotaChargeWithPrices(ctx, record, nil)
}

func (s *Service) applyQuotaChargeWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	return s.deps.ApplyPlanChargeWithPrices(ctx, record, cachedPrices)
}

