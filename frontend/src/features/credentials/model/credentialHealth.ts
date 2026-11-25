// A runtime message is descriptive evidence, not an error classification by itself.
import type { Credential, CredentialQuota } from '../api/credentialsApi'
export type CredentialHealthStatus =
  'available' | 'limited' | 'exception' | 'disabled' | 'unknown'
export function credentialHealth(
  item: Credential,
  quota?: CredentialQuota | null,
) {
  const raw = item.status.trim().toLowerCase()
  const windows = (quota?.windows ?? []).filter((window) =>
    Number.isFinite(window.remaining_percent),
  )
  if (item.disabled)
    return {
      status: 'disabled' as const,
      basis: 'configuration',
      observedAt: null,
    }
  if (windows.some((window) => window.remaining_percent <= 0))
    return {
      status: 'limited' as const,
      basis: 'quota',
      observedAt: quota?.observed_at ?? null,
    }
  if (
    [
      'error',
      'invalid',
      'expired',
      'unavailable',
      'revoked',
      'unauthorized',
      'failed',
    ].includes(raw)
  )
    return {
      status: 'exception' as const,
      basis: 'credential',
      observedAt: null,
    }
  // Directly retained Plus latest-positive-evidence ordering: known timestamps
  // first, newest first, request evidence wins a timestamp tie.
  const candidates: Array<{
    basis: string
    observedAt: string | null
    priority: number
  }> = []
  if (
    quota?.available &&
    windows.length > 0 &&
    windows.every((window) => window.remaining_percent > 0)
  )
    candidates.push({
      basis: 'quota',
      observedAt: quota.observed_at || null,
      priority: 1,
    })
  if (
    [
      'active',
      'success',
      'successful',
      'ok',
      'ready',
      'healthy',
      'available',
    ].includes(raw)
  )
    candidates.push({ basis: 'credential', observedAt: null, priority: 2 })
  if (item.stats.recent[0] === true)
    candidates.push({
      basis: 'request',
      observedAt: item.stats.latest || null,
      priority: 3,
    })
  const positive = candidates.sort((left, right) => {
    const leftMs = left.observedAt ? Date.parse(left.observedAt) : NaN
    const rightMs = right.observedAt ? Date.parse(right.observedAt) : NaN
    const leftUnknown = !Number.isFinite(leftMs)
    const rightUnknown = !Number.isFinite(rightMs)
    if (leftUnknown !== rightUnknown) return leftUnknown ? 1 : -1
    return (
      (leftUnknown ? 0 : rightMs - leftMs) || right.priority - left.priority
    )
  })[0]
  if (positive)
    return {
      status: 'available' as const,
      basis: positive.basis,
      observedAt: positive.observedAt,
    }
  return { status: 'unknown' as const, basis: 'missing', observedAt: null }
}
export function credentialHealthLabel(
  status: CredentialHealthStatus,
  t: (zh: string, en: string) => string,
) {
  return {
    available: t('可用', 'Available'),
    limited: t('额度耗尽', 'Quota exhausted'),
    exception: t('异常', 'Problem'),
    disabled: t('已禁用', 'Disabled'),
    unknown: t('待确认', 'Unconfirmed'),
  }[status]
}
