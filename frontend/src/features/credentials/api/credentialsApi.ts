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
export interface CredentialQuota {
  plan_type: string | null
  subscription_active_until: string | null
  reset_credits?: {
    available_count: number | null
    observed: boolean
    expiries: Array<{ id: string; expires_at: string }>
    error?: string | null
    can_reset: boolean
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
