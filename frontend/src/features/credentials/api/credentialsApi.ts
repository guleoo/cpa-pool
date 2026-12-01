import { apiClient } from '@/shared/api/apiClient'
import type {
  ModelScope,
  MonitoringAccountWindowUsageItem,
} from '../model/windowUsageTypes'
import { localizedServerMessage } from '@/shared/i18n'

export interface CredentialTarget {
  id: string
  name: string
  auth_index: string
}
export interface Credential extends CredentialTarget {
  provider: string
  account: string
  plan: string
  subscription_active_until: string | null
  note: string
  priority: number
  disabled: boolean
  runtime_only: boolean
  status: string
  status_message: string
  created: string
  file_count: number
  stats: {
    first?: string | null
    input_tokens?: number
    output_tokens?: number
    cached_tokens?: number
    requests: number
    failed: number
    tokens: number
    cost: number
    unpriced: number
    latest: string
    recent: boolean[]
  }
}
export interface QuotaWindow {
  label?: string
  kind?: string
  boundary_accuracy?: string
  name: string
  remaining_percent: number
  reset_at: string
  provider_window_id?: string
  period_seconds?: number
  window_mode?: string
  cycle_start_ms?: number
  cycle_end_ms?: number
  observed_at_ms?: number
  used_percent?: number
  // Pool estimator's window capacity in USD, frozen once the window is exhausted.
  forecast_capacity_usd?: number
  model_scope?: ModelScope
  current_usage?: MonitoringAccountWindowUsageItem
  previous_usage?: MonitoringAccountWindowUsageItem
}
export interface ResetCardEvaluation {
  eligible: boolean
  should_reset: boolean
  value_ratio: number
  base_ratio: number
  used_ratio: number
  time_saved_ratio: number
  expiry_boost: number
  expires_before_reset: boolean
  weekly_used_percent: number
  weekly_remaining_percent: number
  weekly_reset_at?: string | null
  earliest_expiry_at?: string | null
  threshold: number
  reason: string
}

export interface AutoResetConfig {
  enabled: boolean
  check_interval_minutes: number
  min_value_ratio: number
  trigger_remaining_percent: number
  expiry_boost_hours: number
  excluded_auth_indexes: string[]
}

export interface AutoResetEvent {
  time: number
  auth_index: string
  name: string
  account: string
  action: 'auto_reset' | 'failed' | string
  value_ratio: number
  threshold: number
  weekly_used_percent: number
  time_saved_ratio: number
  expiry_boost: number
  reason: string
}

export interface AutoResetStateResponse {
  config: AutoResetConfig
  events: AutoResetEvent[]
  running: boolean
  last_checked: number
  next_check: number
  last_error: string
}

export interface CredentialQuota {
  plan_type: string | null
  subscription_active_until: string | null
  reset_credits?: {
    available_count: number | null
    observed: boolean
    expiries: Array<{ id: string; expires_at: string }>
    error?: string | null
    can_reset: boolean
    value_evaluation?: ResetCardEvaluation | null
  }
  credits_balance?: number | null
  observed_at: string
  windows: QuotaWindow[]
  available: boolean
}
export interface CredentialResult {
  id: string
  name: string
  error?: string
  value?: unknown
}
export function listCredentials() {
  return apiClient.get<{
    items: Credential[]
    usage_from: string
    usage_scope: string
    usage_incomplete: boolean
  }>('/credentials')
}
export async function actOnCredentials(
  targets: CredentialTarget[],
  action: string,
  fields: Record<string, unknown> = {},
) {
  const response = await apiClient.post<{ items: CredentialResult[] }>(
    '/credentials/action',
    {
      targets: targets.map(({ id, name, auth_index }) => ({
        id,
        name,
        auth_index,
      })),
      action,
      fields,
    },
  )
  return {
    items: response.items.map((item) =>
      item.error
        ? { ...item, error: localizedServerMessage(item.error) }
        : item,
    ),
  }
}
export function importCredential(name: string, content: unknown) {
  return apiClient.post('/credentials/import', { name, content })
}

export function getAutoResetState() {
  return apiClient.get<AutoResetStateResponse>('/credentials/auto-reset')
}

export function updateAutoResetSettings(config: AutoResetConfig) {
  return apiClient.put<AutoResetStateResponse>('/credentials/auto-reset', config)
}

export function triggerAutoResetCheck() {
  return apiClient.post<{ ok: boolean }>('/credentials/auto-reset/check')
}

export interface CredentialModel {
  id: string
  display_name?: string
  type?: string
  owned_by?: string
}
export type CredentialModelSourceState = 'ready' | 'unsupported' | 'error'
export interface CredentialModels {
  models: CredentialModel[]
  model_definitions: CredentialModel[]
  runtime_state: CredentialModelSourceState
  definitions_state: CredentialModelSourceState
  global_rules_state: CredentialModelSourceState
  aliases_state: CredentialModelSourceState
  global_excluded: Record<string, string[]>
  aliases: Record<
    string,
    Array<{ name: string; alias: string; fork?: boolean }>
  >
  server_version: string | null
}
