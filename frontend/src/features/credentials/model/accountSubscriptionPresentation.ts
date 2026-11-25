// Safe Helper transport replaces raw ID-token parsing: only the parsed expiry
// and plan identity cross the API boundary; the token stays on the server.
import type { Credential, CredentialQuota } from '../api/credentialsApi'
import { readRawPlanType } from './plans/normalize'
import { getPlanPresentation } from './plans/presentation'
import type { PlanPresentation } from './plans/types'
import { parseTimestampMs } from './plans/timestamp'
import type { PlanTranslator } from './plans/translation'
export interface AccountSubscriptionPresentation {
  effectivePlanType: string | null
  planPresentation: PlanPresentation | null
  isPaidCodex: boolean
  liveSubscriptionUntilMs: number | null
  tokenSubscriptionUntilMs: number | null
  subscriptionUntilMs: number | null
  subscriptionUntilLabelKey: string
  remainingDays: number | null
}
export const isCodexCredential = (provider: string): boolean =>
  provider === 'codex'
export const parseValidSubscriptionUntilMs = (
  value: unknown,
): number | null => {
  const numeric =
    typeof value === 'number'
      ? value
      : typeof value === 'string' && /^\d+(?:\.\d+)?$/.test(value.trim())
        ? Number(value.trim())
        : null
  const parsed =
    numeric !== null && Number.isFinite(numeric)
      ? numeric < 1e12
        ? numeric * 1000
        : numeric
      : parseTimestampMs(value)
  if (!Number.isFinite(parsed) || parsed <= 0) return null
  return Number.isNaN(new Date(parsed).getTime()) ? null : parsed
}

export const resolveCodexSubscriptionUntilMs = (
  row: Pick<Credential, 'provider' | 'subscription_active_until'>,
  codexQuota?:
    Pick<CredentialQuota, 'subscription_active_until'> | null | undefined,
) => {
  if (!isCodexCredential(row.provider))
    return {
      liveSubscriptionUntilMs: null,
      tokenSubscriptionUntilMs: null,
      subscriptionUntilMs: null,
    }
  const liveSubscriptionUntilMs = parseValidSubscriptionUntilMs(
    codexQuota?.subscription_active_until,
  )
  const tokenSubscriptionUntilMs = parseValidSubscriptionUntilMs(
    row.subscription_active_until,
  )
  return {
    liveSubscriptionUntilMs,
    tokenSubscriptionUntilMs,
    subscriptionUntilMs: liveSubscriptionUntilMs ?? tokenSubscriptionUntilMs,
  }
}
export const buildAccountSubscriptionPresentation = (input: {
  row: Pick<Credential, 'provider' | 'plan' | 'subscription_active_until'>
  codexQuota?:
    | Pick<CredentialQuota, 'plan_type' | 'subscription_active_until'>
    | null
    | undefined
  t?: PlanTranslator | undefined
  nowMs?: number
}): AccountSubscriptionPresentation => {
  const { row, codexQuota, t, nowMs = Date.now() } = input
  const effectivePlanType = readRawPlanType(codexQuota?.plan_type ?? row.plan)
  const planPresentation = getPlanPresentation({
    provider: row.provider,
    planType: effectivePlanType,
    ...(t ? { t } : {}),
  })
  // Unknown identities retain their raw label, but do not prove a paid plan.
  const isPaidCodex =
    isCodexCredential(row.provider) &&
    effectivePlanType !== null &&
    planPresentation?.known === true &&
    planPresentation.canonicalPlanType !== 'free'
  let liveSubscriptionUntilMs: number | null = null
  let tokenSubscriptionUntilMs: number | null = null
  let subscriptionUntilMs: number | null = null
  if (isPaidCodex) {
    const resolved = resolveCodexSubscriptionUntilMs(row, codexQuota)
    liveSubscriptionUntilMs = resolved.liveSubscriptionUntilMs
    tokenSubscriptionUntilMs = resolved.tokenSubscriptionUntilMs
    subscriptionUntilMs = resolved.subscriptionUntilMs
  }
  const subscriptionUntilLabelKey =
    liveSubscriptionUntilMs !== null
      ? 'accounts.detail_subscription_until'
      : 'accounts.detail_subscription_until_token'
  const remainingDays =
    isPaidCodex && subscriptionUntilMs !== null && subscriptionUntilMs > nowMs
      ? Math.max(1, Math.ceil((subscriptionUntilMs - nowMs) / 86400000))
      : null
  return {
    effectivePlanType,
    planPresentation,
    isPaidCodex,
    liveSubscriptionUntilMs,
    tokenSubscriptionUntilMs,
    subscriptionUntilMs,
    subscriptionUntilLabelKey,
    remainingDays,
  }
}

export function codexCreditsBalance(
  provider: string,
  quota?: CredentialQuota | null,
): number | null {
  const balance = quota?.credits_balance
  return isCodexCredential(provider) &&
    typeof balance === 'number' &&
    Number.isFinite(balance) &&
    balance > 0
    ? balance
    : null
}
export function codexResetCount(
  provider: string,
  quota?: CredentialQuota | null,
): number | null {
  const count = quota?.reset_credits?.available_count
  return isCodexCredential(provider) &&
    typeof count === 'number' &&
    Number.isFinite(count) &&
    count >= 0
    ? count
    : null
}
