import { apiClient } from '@/shared/api/apiClient'

export type PoolResourceKind = 'credential' | 'provider'
export type PlanBudgetMode = 'window_forecast' | 'fixed'
export type PlanCycleMode = 'one_time' | 'fixed_cycle' | 'follow_resource' | 'never_expires'
export type PlanAllocationMode = 'percent' | 'fixed'

export interface ProviderCapabilities {
  window_quota: boolean
  supported_windows?: string[]
  follow_cycle: boolean
  inspection: boolean
  model_config: boolean
  subscription: boolean
  reset_credits: boolean
}

export interface PoolResourceWindow {
  resource_key: string
  window_key: string
  window_label: string
  remaining_percent: number
  used_percent: number
  period_seconds: number
  cycle_start_ms: number
  cycle_end_ms: number
  reset_at_ms: number
  current_cost_usd: number
  previous_cost_usd: number
  forecast_total_usd: number
  forecast_remaining_usd: number
  forecast_basis: string
  observed_at: string
  updated_at: string
}

export interface PoolResourceView {
  resource_key: string
  kind: PoolResourceKind
  provider: string
  display_name: string
  account: string
  status: 'active' | 'disabled' | 'missing'
  priority: number
  note: string
  runtime_only: boolean
  route_provider: string
  route_auth_index: string
  route_credential_id: string
  route_credential_name: string
  route_compat_name: string
  capabilities: ProviderCapabilities
  metadata?: Record<string, unknown>
  allocated_share_percent: number
  available_share_percent: number
  windows: PoolResourceWindow[]
  window_budget_usd?: Record<string, number>
  last_synced_at: string
  updated_at: string
}

export interface PoolSyncResult {
  synced_at: string
  total_count: number
  credential_count: number
  provider_count: number
  resources: PoolResourceView[]
}

export interface PlanMemberRow {
  id: number
  plan_id: number
  user_id: number
  username: string
  nickname: string
  is_admin: boolean
  disabled: boolean
  share_percent: number
  fixed_balance_usd: number
  allocated_usd: number
  used_usd: number
  remaining_usd: number
  consumed_percent: number
  cycle_key: string
  exhausted: boolean
  updated_at: string
}

export interface PlanRow {
  id: number
  plan_id: string
  name: string
  description: string
  enabled: boolean
  active_now: boolean
  resource_key: string
  resource_kind: PoolResourceKind
  resource_provider: string
  resource_label: string
  resource_status: 'active' | 'disabled' | 'missing'
  resource_share_percent: number
  budget_mode: PlanBudgetMode
  window_key: string
  baseline_usd: number
  cycle_mode: PlanCycleMode
  cycle_duration_seconds: number
  starts_at: string | null
  ends_at: string | null
  current_cycle_key: string
  current_cycle_start_at: string | null
  current_cycle_end_at: string | null
  allocation_mode: PlanAllocationMode
  recalc_interval_minutes: number
  tolerance_usd: number
  priority: number
  allowed_models: string[]
  last_recalc_at: string | null
  effective_window_usd: number
  effective_pool_usd: number
  pool_basis: string
  window_remaining_percent: number | null
  total_assigned_percent: number
  total_allocated_usd: number
  total_used_usd: number
  total_remaining_usd: number
  members: PlanMemberRow[]
  created_at: string
  updated_at: string
}

export interface PlanLogItem {
  id: number
  plan_id: number
  plan_name: string
  user_id: number
  username: string
  action: string
  previous_balance_usd: number | null
  target_balance_usd: number | null
  new_balance_usd: number | null
  delta_usd: number
  share_percent: number
  consumed_usd: number
  plan_pool_usd: number
  cycle_key: string
  reason: string
  created_at: string
}

export interface RouterSyncStatusView {
  sync_token: string
  plugin_push_url: string
  default_allow_unbound: boolean
  rules_version: number
  active_key_count: number
  eligible_key_count: number
  last_push_at: string | null
  last_push_error: string | null
  config_yaml_snippet: string
}

export interface PlansStateResponse {
  plans: PlanRow[]
  logs: PlanLogItem[]
  router_sync: RouterSyncStatusView
  resources: PoolResourceView[]
}

export interface PlanUserOption {
  user_id: number
  username: string
  nickname: string
  is_admin: boolean
  disabled: boolean
}

export interface PlanResourcesResponse {
  resources: PoolResourceView[]
  users: PlanUserOption[]
}

export interface PlanMemberInput {
  user_id: number
  share_percent: number
  fixed_balance_usd: number
}

export interface PlanSavePayload {
  plan_id: string
  name: string
  description: string
  enabled: boolean
  resource_key: string
  resource_share_percent: number
  budget_mode: PlanBudgetMode
  window_key: string
  baseline_usd: number
  cycle_mode: PlanCycleMode
  cycle_duration_seconds: number
  starts_at: string | null
  ends_at: string | null
  allocation_mode: PlanAllocationMode
  recalc_interval_minutes: number
  tolerance_usd: number
  priority: number
  allowed_models: string[]
  members: PlanMemberInput[]
}

export interface RouterSyncUpdatePayload {
  plugin_push_url?: string
  default_allow_unbound?: boolean
  rotate_token?: boolean
}

export function getPlansState(): Promise<PlansStateResponse> {
  return apiClient.get<PlansStateResponse>('/plans/state')
}

export function getPlanResources(): Promise<PlanResourcesResponse> {
  return apiClient.get<PlanResourcesResponse>('/plans/resources')
}

export interface ResourceModelsResponse {
  models: string[]
  source: 'config' | 'credential' | 'definitions' | ''
  error?: string
}

export function getResourceModels(resourceKey: string): Promise<ResourceModelsResponse> {
  return apiClient.get<ResourceModelsResponse>(`/plans/resource-models?resource_key=${encodeURIComponent(resourceKey)}`)
}

export function syncPoolResources(): Promise<PoolSyncResult> {
  return apiClient.post<PoolSyncResult>('/pool/sync')
}

export function createPlan(payload: PlanSavePayload): Promise<PlanRow> {
  return apiClient.post<PlanRow>('/plans', payload)
}

export function updatePlan(planId: number, payload: PlanSavePayload): Promise<PlanRow> {
  return apiClient.put<PlanRow>(`/plans/${planId}`, payload)
}

export function setPlanEnabled(planId: number, enabled: boolean): Promise<PlanRow> {
  return apiClient.patch<PlanRow>(`/plans/${planId}`, { enabled })
}

export function resetPlan(planId: number, restartCycle: boolean): Promise<PlanRow> {
  return apiClient.post<PlanRow>(`/plans/${planId}/reset`, { restart_cycle: restartCycle })
}

export function deletePlan(planId: number): Promise<void> {
  return apiClient.delete(`/plans/${planId}`)
}

export function recalculateAllPlans(): Promise<PlansStateResponse> {
  return apiClient.post<PlansStateResponse>('/plans/recalculate')
}

export function recalculatePlan(planId: number): Promise<PlanRow> {
  return apiClient.post<PlanRow>(`/plans/${planId}/recalculate`)
}

export function getRouterSyncStatus(): Promise<RouterSyncStatusView> {
  return apiClient.get<RouterSyncStatusView>('/plans/router-sync')
}

export function updateRouterSync(payload: RouterSyncUpdatePayload): Promise<RouterSyncStatusView> {
  return apiClient.put<RouterSyncStatusView>('/plans/router-sync', payload)
}

export function pushRouterSyncNow(): Promise<RouterSyncStatusView> {
  return apiClient.post<RouterSyncStatusView>('/plans/router-sync/push')
}
