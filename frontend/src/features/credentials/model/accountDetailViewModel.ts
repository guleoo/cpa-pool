// Keeps the source overview/quota/history view-model structure; unsupported Manager
// inspection/cooldown evidence is deliberately absent, never inferred as healthy.
import type {
  Credential,
  CredentialQuota,
  QuotaWindow,
} from '../api/credentialsApi'
import {
  buildAccountSubscriptionPresentation,
  isCodexCredential,
  codexResetCount,
} from './accountSubscriptionPresentation'
import { credentialHealth, credentialHealthLabel } from './credentialHealth'
import { windowUsagePresentation } from './windowUsageAdapter'
import type { AccountDetailWindowUsageSummary } from './accountQuotaWindowUsagePresentation'
import type { WindowUsageForecast } from './estimateWindowUsage'
export interface AccountDetailField {
  key: string
  label: string
  value: string | number | null
  valueKind?: 'text' | 'number' | 'percent' | 'money' | 'timestamp' | 'decimal'
}
export interface AccountDetailQuotaWindow {
  key: string
  label: string
  kind: string
  group: 'standard' | 'model' | 'other'
  description: string | null
  remainingPercent: number | null
  usedPercent: number | null
  windowMode: string
  resetAtMs: number | null
  observedAtMs: number | null
  boundaryAccuracy: string
  cycleStartMs: number | null
  cycleEndMs: number | null
  stale: boolean
  modelScope: QuotaWindow['model_scope']
  currentUsage: AccountDetailWindowUsageSummary | null
  previousUsage: AccountDetailWindowUsageSummary | null
  previousPeriod: 'previous' | 'previous_equal_range' | null
  forecast: WindowUsageForecast | null
}
export function timestamp(
  value: string | number | null | undefined,
): number | null {
  if (value === null || value === undefined || value === '') return null
  const numeric = Number(value)
  if (Number.isFinite(numeric) && numeric <= 0) return null
  const ms =
    Number.isFinite(numeric) && numeric > 0
      ? numeric < 1e12
        ? numeric * 1000
        : numeric
      : Date.parse(String(value))
  return Number.isFinite(ms) && ms > 0 ? ms : null
}
export function buildAccountDetailViewModel(
  item: Credential,
  quota: CredentialQuota | undefined,
  options: {
    t: (zh: string, en: string) => string
    identity: (value: string) => string
    incomplete: boolean
  },
) {
  const { t, identity } = options
  const health = credentialHealth(item, quota)
  const subscription = buildAccountSubscriptionPresentation({
    row: item,
    codexQuota: quota,
  })
  const codex = isCodexCredential(item.provider)
  const statusLabel = credentialHealthLabel(health.status, t)
  const basis =
    {
      quota: t('额度观测', 'Quota observation'),
      credential: t('CPA 凭证状态', 'CPA credential status'),
      request: t('最近成功请求', 'Latest successful request'),
      configuration: t('凭证配置', 'Credential configuration'),
      missing: t('缺少有效观测', 'No reliable observation'),
    }[health.basis] ?? '—'
  const reasons = {
    available: t(
      '有效的额度、凭证状态或最近成功调用表明此凭证可用。',
      'A quota observation, explicit credential status, or latest successful request indicates availability.',
    ),
    limited: t(
      '至少一个额度窗口已耗尽，请等待重置或刷新额度。',
      'At least one quota window is exhausted. Wait for its reset or refresh the quota.',
    ),
    exception: t(
      'CPA 返回了明确的凭证异常状态，请检查认证信息。',
      'CPA returned an explicit credential error. Check the authentication information.',
    ),
    disabled: t(
      '此凭证已在配置中禁用。',
      'This credential is disabled in configuration.',
    ),
    unknown: t(
      '尚无足够的额度、认证状态或成功调用证据，暂不能确认可用性。',
      'There is not enough quota, credential-state, or successful-request evidence to confirm availability.',
    ),
  }
  const windows: AccountDetailQuotaWindow[] = (quota?.windows ?? []).map(
    (window) => {
      const key = window.provider_window_id ?? window.name
      const lastName = window.name.split(' / ').slice(-1)[0] ?? window.name
      const kind =
        window.kind ??
        (
          {
            five_hour: 'five_hour',
            primary_window: 'five_hour',
            seven_day: 'weekly',
            weekly: 'weekly',
            daily: 'daily',
            monthly: 'monthly',
          } as Record<string, string>
        )[lastName] ??
        'unknown'
      const label =
        window.label ??
        (
          {
            five_hour: t('5 小时额度', '5-hour quota'),
            seven_day: t('每周额度', 'Weekly quota'),
            weekly: t('每周额度', 'Weekly quota'),
            daily: t('每日额度', 'Daily quota'),
            primary_window: t('主窗口', 'Primary window'),
            secondary_window: t('次窗口', 'Secondary window'),
          } as Record<string, string>
        )[lastName] ??
        window.name.replace('rate_limit / ', '')
      const start = window.cycle_start_ms ?? null
      const end = window.cycle_end_ms ?? null
      const known = start !== null && end !== null && start < end
      return {
        key,
        label,
        kind,
        // Plus treats the main Codex family as account-level quota, rather
        // than a model-specific quota. Helper supplies an explicit scope kind.
        group:
          window.window_mode === 'non_window' ||
          ['payg', 'product', 'billing', 'summary'].includes(kind)
            ? 'other'
            : window.model_scope?.complete === false ||
                (window.model_scope?.kind !== undefined &&
                  !['all', 'codex_main'].includes(window.model_scope.kind))
              ? 'model'
              : 'standard',
        description:
          window.model_scope?.models?.join(', ') ||
          window.model_scope?.key ||
          null,
        remainingPercent: Number.isFinite(window.remaining_percent)
          ? window.remaining_percent
          : null,
        usedPercent:
          typeof window.used_percent === 'number' ? window.used_percent : null,
        windowMode: window.window_mode ?? 'unknown',
        resetAtMs: timestamp(window.reset_at),
        observedAtMs: window.observed_at_ms ?? timestamp(quota?.observed_at),
        boundaryAccuracy:
          window.boundary_accuracy ?? (known ? 'derived' : 'unknown'),
        cycleStartMs: start,
        cycleEndMs: end,
        stale:
          window.window_mode !== 'rolling' && end !== null && end <= Date.now(),
        modelScope: window.model_scope,
        ...windowUsagePresentation(item, window),
      }
    },
  )
  const remaining = windows.flatMap((window) =>
    window.remainingPercent === null ? [] : [window.remainingPercent],
  )
  const requests = item.stats.requests
  const success =
    requests > 0 ? ((requests - item.stats.failed) / requests) * 100 : null
  const field = (
    key: string,
    label: string,
    value: AccountDetailField['value'],
    valueKind: AccountDetailField['valueKind'] = 'text',
  ): AccountDetailField => ({ key, label, value, valueKind })
  const metrics = [
    field('requests', t('请求次数', 'Requests'), requests, 'number'),
    field('successRate', t('成功率', 'Success rate'), success, 'percent'),
    field(
      'failureCalls',
      t('失败调用', 'Failed calls'),
      item.stats.failed,
      'number',
    ),
    field('cost', t('累计费用', 'Total cost'), item.stats.cost, 'money'),
    field('tokens', 'Token', item.stats.tokens, 'number'),
    field(
      'inputTokens',
      t('输入 Token', 'Input tokens'),
      item.stats.input_tokens ?? null,
      'number',
    ),
    field(
      'outputTokens',
      t('输出 Token', 'Output tokens'),
      item.stats.output_tokens ?? null,
      'number',
    ),
    field(
      'cachedTokens',
      t('缓存 Token', 'Cached tokens'),
      item.stats.cached_tokens ?? null,
      'number',
    ),
  ]
  return {
    identity: {
      provider: item.provider,
      name: identity(item.name),
      account: identity(item.account),
    },
    health,
    overview: {
      decision: {
        status: health.status,
        label: statusLabel,
        reason: reasons[health.status],
        basisLabel: basis,
        observedAtMs: timestamp(health.observedAt),
      },
      capacity: {
        remainingPercent: remaining.length ? Math.min(...remaining) : null,
        statusLabel,
        description: t(
          '以所有已识别额度窗口中的最低剩余比例为准。',
          'The lowest remaining percentage among identified quota windows.',
        ),
        fields: [
          field(
            'windows',
            t('额度窗口', 'Quota windows'),
            windows.length,
            'number',
          ),
          field(
            'observed',
            t('最近观测', 'Last observed'),
            timestamp(quota?.observed_at),
            'timestamp',
          ),
          ...(codex
            ? [
                field(
                  'credits',
                  'Credits',
                  quota?.credits_balance ?? null,
                  'decimal',
                ),
              ]
            : []),
        ],
      },
      credential: {
        statusLabel,
        sourceLabel: t('CPA 实时凭证', 'CPA runtime credential'),
        fields: [
          field('account', t('账号', 'Account'), identity(item.account)),
          field('name', t('凭证文件', 'Credential file'), identity(item.name)),
          field('provider', t('供应商', 'Provider'), item.provider),
          field(
            'plan',
            t('套餐', 'Plan'),
            (subscription.planPresentation?.fullLabel ?? item.plan) || null,
          ),
          ...(subscription.subscriptionUntilMs !== null
            ? [
                field(
                  'subscriptionUntil',
                  subscription.liveSubscriptionUntilMs !== null
                    ? t('订阅到期', 'Subscription expiry')
                    : t('Token 订阅到期', 'Token subscription expiry'),
                  subscription.subscriptionUntilMs,
                  'timestamp',
                ),
              ]
            : []),
          field('priority', t('优先级', 'Priority'), item.priority, 'number'),
          field('alias', t('别名', 'Alias'), item.note || null),
          field(
            'created',
            t('创建时间', 'Created'),
            timestamp(item.created),
            'timestamp',
          ),
          field(
            'files',
            t('关联凭证数', 'Credentials in file'),
            item.file_count,
            'number',
          ),
        ],
      },
      recentStatus: {
        recentRequests: item.stats.recent,
        statusMessage: item.status_message,
      },
      activity: {
        hasActivity: requests > 0,
        metrics,
        incomplete: options.incomplete,
        unpriced: item.stats.unpriced,
      },
      attention:
        health.status === 'exception' || health.status === 'limited'
          ? { reason: reasons[health.status] }
          : null,
    },
    quota: {
      windows,
      resetCreditsAvailableCount: codexResetCount(item.provider, quota),
      resetCreditExpiries: (codex ? (quota?.reset_credits?.expiries ?? []) : [])
        .map((expiry) => ({
          id: expiry.id,
          expiresAtMs: timestamp(expiry.expires_at),
        }))
        .filter(
          (expiry): expiry is { id: string; expiresAtMs: number } =>
            expiry.expiresAtMs !== null,
        ),
      resetError: codex ? (quota?.reset_credits?.error ?? null) : null,
      canReset: codex && quota?.reset_credits?.can_reset === true,
      resetValueEvaluation: codex
        ? (quota?.reset_credits?.value_evaluation ?? null)
        : null,
    },
    history: {
      totalRequests: requests,
      failureCalls: item.stats.failed,
      totalTokens: item.stats.tokens,
      totalCost: item.stats.cost,
      successRate: success,
      firstSeenMs: timestamp(item.stats.first),
      lastSeenMs: timestamp(item.stats.latest),
      incomplete: options.incomplete,
    },
  }
}
export type AccountDetailViewModel = ReturnType<
  typeof buildAccountDetailViewModel
>
