export interface ModelScope {
  kind: string
  key?: string | undefined
  models?: string[] | undefined
  complete: boolean
}
export interface MonitoringAccountWindowUsageItem {
  from_ms: number
  to_ms: number
  matched: boolean
  total_requests: number
  success_calls: number
  failure_calls: number
  total_tokens: number
  total_cost: number
  success_rate: number | null
  last_seen_ms: number | null
  sync_status: string
  scope_match_status?: string
  unmatched_requests?: number
}
export interface AccountQuotaCycleDefinition {
  forecastEligible: boolean
}
export interface AccountQuotaDisplayWindow {
  key: string
  providerWindowId?: string
  windowMode?: string
  modelScope?: ModelScope
  usedPercent?: number | null
  forecastCapacityUsd?: number | null
  quotaProgressObservedAtMs?: number | null
  cycleStartMs?: number | null
  cycleEndMs?: number | null
}
export interface AccountRow {
  selectionKey: string
}
export const accountWindowUsageRequestKey = (
  rowKey: string,
  providerWindowId: string,
  period = 'current',
  scope?: Partial<ModelScope>,
) =>
  `${rowKey}\u0000${providerWindowId}\u0000${JSON.stringify([(scope?.kind ?? 'all').trim().toLowerCase(), scope?.key?.trim().toLowerCase() ?? '', scope?.complete !== false, ...Array.from(new Set((scope?.models ?? []).map((model) => model.trim().toLowerCase()).filter(Boolean))).sort()])}\u0000${period}`
