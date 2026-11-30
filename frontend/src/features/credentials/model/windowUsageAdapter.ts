import type { Credential, QuotaWindow } from '../api/credentialsApi'
import { resolveAccountQuotaWindowUsageAndForecast } from './accountQuotaWindowUsagePresentation'
import {
  accountWindowUsageRequestKey,
  type MonitoringAccountWindowUsageItem,
} from './windowUsageTypes'
export function windowUsagePresentation(item: Credential, window: QuotaWindow) {
  const key = window.provider_window_id ?? window.name
  const scope = window.model_scope ?? { kind: 'all', complete: false }
  const map = new Map<string, MonitoringAccountWindowUsageItem>()
  if (window.current_usage)
    map.set(
      accountWindowUsageRequestKey(item.id, key, 'current', scope),
      window.current_usage,
    )
  if (window.previous_usage)
    map.set(
      accountWindowUsageRequestKey(
        item.id,
        key,
        window.window_mode === 'rolling' ? 'previous_equal_range' : 'previous',
        scope,
      ),
      window.previous_usage,
    )
  return resolveAccountQuotaWindowUsageAndForecast(
    { selectionKey: item.id },
    {
      key,
      providerWindowId: key,
      windowMode: window.window_mode ?? 'unknown',
      modelScope: scope,
      usedPercent: window.used_percent ?? null,
      forecastCapacityUsd: window.forecast_capacity_usd ?? null,
      availability:
        typeof window.cycle_end_ms === 'number' &&
        window.cycle_end_ms > Date.now()
          ? 'active'
          : 'inactive',
      currentCycle: {
        forecastEligible:
          typeof window.cycle_start_ms === 'number' &&
          typeof window.cycle_end_ms === 'number' &&
          window.cycle_start_ms < window.cycle_end_ms,
      },
      previousCycle: { forecastEligible: true },
      quotaProgressObservedAtMs: window.observed_at_ms ?? null,
      cycleStartMs: window.cycle_start_ms ?? null,
      cycleEndMs: window.cycle_end_ms ?? null,
      stale:
        window.window_mode !== 'rolling' &&
        typeof window.cycle_end_ms === 'number' &&
        window.cycle_end_ms <= Date.now(),
    },
    map,
  )
}
