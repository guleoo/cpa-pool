export type ThemePreference = 'system' | 'light' | 'dark'

export interface AuthUser {
  id: number
  username: string
  is_admin: boolean
  must_change_password: boolean
}

export interface LoginPayload {
  username: string
  password: string
}

export interface ChangeCredentialsPayload {
  password: string
  current_password?: string | undefined
}

export interface SetupState {
  setup_required: boolean
}

export interface FirstAdminSetupPayload {
  username: string
  password: string
  nickname: string
}

export interface SettingsResponse {
  usage_retention_days: number
  usage_snapshot_time: string
  cliaproxy_url: string
  model_request_url: string
  management_key: string
  management_key_set: boolean
  collector_enabled: boolean
  queue_name: string
  batch_size: number
  poll_interval_seconds: number
  retry_interval_seconds: number
  cpa_entry_url: string
}

export interface SettingsUpdatePayload {
  usage_retention_days?: number
  usage_snapshot_time?: string
  cliaproxy_url?: string
  model_request_url?: string
  management_key?: string
  collector_enabled?: boolean
  queue_name?: string
  batch_size?: number
  poll_interval_seconds?: number
  retry_interval_seconds?: number
  cpa_entry_url?: string
}

export interface AppUiSettings {
  cpa_entry_url: string
  cpa_version: string
}

export interface ModelRequestGuide {
  model_request_url: string
  openai_base_url: string
  chat_completions_url: string
}

export type ModelRequestEndpoint = 'chat_completions' | 'responses' | 'claude_messages'

export interface ModelRequestTestPayload {
  api_key_hash: string
  endpoint: ModelRequestEndpoint
  model: string
  message: string
}

export interface ModelRequestTestResponse {
  endpoint: ModelRequestEndpoint
  model: string
  reply: string
  status_code: number
  duration_ms: number
  usage?: Record<string, unknown>
}

export interface CollectorStatus {
  enabled: boolean
  running: boolean
  queue_name: string
  batch_size: number
  poll_interval_seconds: number
  retry_interval_seconds: number
  last_poll_at: string | null
  last_success_at: string | null
  last_error: string | null
  remote_enabled: boolean | null
  records_collected: number
  cpa_version?: string
}

export interface InspectionIdentity {
  id: string
  auth_index: string
  name: string
  email: string
}

export interface InspectionOverride {
  identity: InspectionIdentity
  managed?: boolean
  five_hour?: number
  weekly?: number
}

export interface InspectionConfig {
  enabled: boolean
  ignore_external_changes: boolean
  interval_minutes: number
  min_interval_seconds: number
  five_hour: number
  weekly: number
  overrides: Record<string, InspectionOverride>
}

export interface InspectionEvent {
  time: number
  name: string
  action: string
  reason: string
}

export interface InspectionRow {
  identity: InspectionIdentity
  account: string
  alias: string
  plan?: string
  disabled: boolean
  managed: boolean
  owned: boolean
  five_hour: number | null
  weekly: number | null
  primary_window?: string
  five_reset?: number
  weekly_reset?: number
  five_hour_threshold: number
  weekly_threshold: number
  checked_at: number
  status: string
  reason: string
  activity_count?: number
  activity_total?: number
  last_activity_at?: number
  next_check?: number
  interval_seconds?: number
  five_peak_per_minute?: number
  weekly_peak_per_minute?: number
}

export interface InspectionStateResponse {
  config: InspectionConfig
  cpa_configured: boolean
  rows: InspectionRow[]
  events: InspectionEvent[]
  history: InspectionRow[]
  running: boolean
  last_checked: number
  check_generation: number
  next_check: number
  error: string
}

export interface UsageFilters {
  scope?: 'admin' | 'account' | undefined
  start?: string | undefined
  end?: string | undefined
  user_id?: number | undefined
  api_key_description?: string | undefined
  api_key_hash?: string | undefined
  unknown_user?: boolean | undefined
  unknown_key?: boolean | undefined
  provider?: string | undefined
  model?: string | undefined
  source_key?: string | undefined
  endpoint?: string | undefined
  failed?: boolean | undefined
  request_id?: string | undefined
}

export interface UsageSummary {
  contains_snapshots: boolean
  snapshot_records: number
  start: string
  end: string
  total_records: number
  failed_records: number
  success_records: number
  input_tokens: number
  output_tokens: number
  cached_tokens: number
  reasoning_tokens: number
  total_tokens: number
  average_ttft_ms: number | null
  estimated_cost_usd: number
  unpriced_records: number
}

export interface TrendPoint {
  bucket: string
  records: number
  failed_records: number
  total_tokens: number
  estimated_cost_usd: number
}

export interface RankingItem {
  key: string
  label: string
  records: number
  failed_records: number
  total_tokens: number
  estimated_cost_usd: number
  user_id: number | null
  api_key_description: string | null
}

export interface UsageRankingsResponse {
  group_by: 'api_key_description' | 'model' | 'user'
  items: RankingItem[]
}

export interface DistributionItem {
  key: string
  label: string
  records: number
  total_tokens: number
  estimated_cost_usd: number
}

export interface UsageDistributionsResponse {
  providers: DistributionItem[]
  models: DistributionItem[]
  endpoints: DistributionItem[]
}

export interface UsageOptionsResponse {
  users: RankingItem[]
  api_key_descriptions: RankingItem[]
  providers: string[]
  plan_ids?: string[]
  models: string[]
  sources: UsageSourceOption[]
  endpoints: string[]
}

export interface UsageSourceOption {
  key: string
  label: string
}

export interface UsageOverviewResponse {
  summary: UsageSummary
  trends: TrendPoint[]
  user_ranking: UsageRankingsResponse
  api_key_description_ranking?: UsageRankingsResponse
  api_key_ranking?: UsageRankingsResponse
  model_ranking: UsageRankingsResponse
  distributions: UsageDistributionsResponse
  options: UsageOptionsResponse
}

export interface UsageDashboardResponse {
 cost_ranking: UsageRankingsResponse
 overview: UsageOverviewResponse
 today_trends: TrendPoint[]
 failed_summary: UsageSummary
 failed_trends: TrendPoint[]
 failed_endpoints: DistributionItem[]
 realtime_summary: UsageSummary | null
}

export type PricingMode = 'standard' | 'long_context' | 'fast' | 'ultrafast'

export interface UsageRecordListItem {
  source_alias?: string | null
  requested_model: string | null
  resolved_model: string | null
  response_model: string | null
  fail_status_code: number | null
  fail_summary: string | null
  service_tier: string | null
  pricing_mode: PricingMode
  id: number
  plan_id?: string | null
  plan_name?: string | null
  timestamp: string
  api_key_description: string | null
  user_id: number | null
  user_label: string
  provider: string | null
  model: string | null
  reasoning_effort: string | null
  endpoint: string | null
  source: string | null
  request_id: string | null
  auth_index: string | null
  auth: string | null
  latency_ms: number | null
  ttft_ms: number | null
  failed: boolean
  input_tokens: number
  output_tokens: number
  cached_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  reasoning_tokens: number
  total_tokens: number
  estimated_cost_usd: number
  unpriced: boolean
}

export interface UsageRecordsResponse {
  summary: UsageSummary
  items: UsageRecordListItem[]
  total: number
  page: number
  page_size: number
  start: string
  end: string
}

export interface UsageRecordDetail extends UsageRecordListItem {
  raw_json: Record<string, unknown> | unknown[] | string
}

export interface ModelPriceModes {
  long_context_threshold_tokens: number | null
  long_context_input_usd_per_million: number | null
  long_context_output_usd_per_million: number | null
  long_context_cache_read_usd_per_million: number | null
  long_context_cache_creation_usd_per_million: number | null
  fast_enabled: boolean
  fast_input_usd_per_million: number | null
  fast_output_usd_per_million: number | null
  fast_cache_read_usd_per_million: number | null
  fast_cache_creation_usd_per_million: number | null
  ultrafast_multiplier: number | null
}

export interface ModelPrice extends ModelPriceModes {
  id: number
  provider: string
  model: string
  input_usd_per_million: number
  output_usd_per_million: number
  cache_read_usd_per_million: number
  cache_creation_usd_per_million: number
  billing_unit: 'token'
  source: 'manual' | 'litellm' | string
  source_model: string | null
  auto_synced: boolean
  last_synced_at: string | null
  updated_at: string
}

export interface ModelPricePayload extends Partial<ModelPriceModes> {
  provider: string
  model: string
  input_usd_per_million: number
  output_usd_per_million: number
  cache_read_usd_per_million: number
  cache_creation_usd_per_million: number
}

export interface ModelPriceSyncCandidate {
 source_model: string
 source: string
 reason: string
 score: number
 price: ModelPricePayload
}
export interface ModelPriceSyncResponse {
 source: string
 sources: string[]
 source_results: Array<{source: string; models: number; skipped: number; error?: string}>
 available_models: number
 imported: number
 created: number
 updated: number
 skipped_manual: number
 skipped_invalid: number
 preserved: string[]
 unmatched: string[]
 candidates: Array<{model: string; candidates: ModelPriceSyncCandidate[]}>
 unsupported: Array<{model: string; reason: string}>
}

export interface ModelPriceCatalogItem {
  id: string
  name: string
  object: string | null
  owner: string | null
  created: number | null
  metadata: Record<string, string | number | boolean | null>
  suggested_provider: string
  price: ModelPrice | null
  sources: AvailableModelSource[]
}

export interface ModelPriceCatalogResponse {
  has_api_keys: boolean
  api_key_count: number
  queryable_api_key_count: number
  models: ModelPriceCatalogItem[]
  errors: AvailableModelKeyError[]
  priced_models: number
  unpriced_models: number
}

export interface LiteLLMProxySettings {
  enabled: boolean
  proxy_url: string
}

export interface LiteLLMProxySettingsPayload {
  enabled: boolean
  proxy_url: string
}

export interface ApiKeyQuota {
  limit_usd: number | null
  used_usd: number
  remaining_usd: number | null
  started_at: string | null
  unpriced_records: number
  exhausted: boolean
  sync_error: string | null
}

export interface ApiKeyQuotaPayload {
  limit_usd: number | null
}

export interface UserApiKeySummary {
  quota: ApiKeyQuota
  api_key_hash: string
  api_key: string | null
  description: string
  user_id: number | null
  user_name: string | null
  created_at: string | null
  updated_at: string | null
  records: number
  success_records: number
  failed_records: number
  total_tokens: number
  today_records: number
  today_success_records: number
  today_failed_records: number
  today_input_tokens: number
  today_output_tokens: number
  today_cached_tokens: number
  today_reasoning_tokens: number
  today_total_tokens: number
  today_estimated_cost_usd: number
  today_unpriced_records: number
  first_seen_at: string | null
  last_seen_at: string | null
  last_provider: string | null
  last_model: string | null
  providers: string[]
  models: string[]
}

export interface UserPlanBrief {
  plan_id: number
  plan_code?: string
  plan_name: string
  description?: string
  resource_key: string
  resource_kind: 'credential' | 'provider'
  resource_provider: string
  resource_label: string
  resource_status?: 'active' | 'disabled' | 'missing'
  budget_mode: 'window_forecast' | 'fixed'
  window_key: string
  cycle_mode: 'one_time' | 'fixed_cycle' | 'follow_resource' | 'never_expires'
  cycle_duration_seconds?: number
  allocation_mode: 'percent' | 'fixed'
  share_percent: number
  allocated_usd: number
  used_usd: number
  remaining_usd: number
  consumed_percent: number
  enabled: boolean
  active_now: boolean
  exhausted: boolean
  current_cycle_start_at: string | null
  current_cycle_end_at: string | null
  effective_pool_usd: number
  pool_basis: string
  resource_share_percent: number
}

export interface UserPlanLogItem {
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

export interface CurrentUserPlansResponse {
  plans: UserPlanBrief[]
  logs?: UserPlanLogItem[]
  active_plan_count: number
  eligible_plan_count: number
  total_allocated_usd: number
  total_used_usd: number
  total_remaining_usd: number
}

export interface AvailableModelSource {
  api_key_hash: string
  api_key_preview: string
  description: string
  user_id?: number
  user_label?: string
}

export interface AvailableModelPrice {
  provider: string
  model: string
  input_usd_per_million: number
  output_usd_per_million: number
  cache_read_usd_per_million: number
  cache_creation_usd_per_million: number
  billing_unit: 'token'
  long_context_threshold_tokens: number | null
  fast_enabled: boolean
  long_context_input_usd_per_million: number | null
  long_context_output_usd_per_million: number | null
  long_context_cache_read_usd_per_million: number | null
  long_context_cache_creation_usd_per_million: number | null
  fast_input_usd_per_million: number | null
  fast_output_usd_per_million: number | null
  fast_cache_read_usd_per_million: number | null
  fast_cache_creation_usd_per_million: number | null
  ultrafast_multiplier: number | null
}

export interface AvailableModel {
  id: string
  name: string
  object: string | null
  owner: string | null
  created: number | null
  metadata: Record<string, string | number | boolean | null>
  price: AvailableModelPrice | null
  sources: AvailableModelSource[]
}

export interface AvailableModelKeyError {
  api_key_hash: string
  api_key_preview: string
  description: string
  message: string
}

export interface AvailableModelsResponse {
  has_api_keys: boolean
  api_key_count: number
  queryable_api_key_count: number
  models: AvailableModel[]
  errors: AvailableModelKeyError[]
}

export interface UserSummary {
  id: number
  username: string
  is_admin: boolean
  nickname: string
  disabled_at: string | null
  password_set: boolean
  created_at: string
  updated_at: string
  api_keys: UserApiKeySummary[]
  key_count: number
  records: number
  success_records: number
  failed_records: number
  total_tokens: number
  today_records: number
  today_success_records: number
  today_failed_records: number
  today_input_tokens: number
  today_output_tokens: number
  today_cached_tokens: number
  today_reasoning_tokens: number
  today_total_tokens: number
  today_estimated_cost_usd: number
  today_unpriced_records: number
  first_seen_at: string | null
  last_seen_at: string | null
  last_provider: string | null
  last_model: string | null
  providers: string[]
  models: string[]
  plans: UserPlanBrief[]
}

export interface UserPayload {
  username: string
  password?: string | undefined
  is_admin: boolean
  nickname: string
}

export interface UserApiKeyBindPayload {
  api_key?: string
  api_key_hash?: string
  description: string
}

export interface ApiKeyCreatePayload {
  limit_usd?: number | null
  api_key?: string
  description: string
}

export interface ApiKeyUpdatePayload {
  api_key?: string
  description?: string
}
