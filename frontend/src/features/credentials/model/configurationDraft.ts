// Shared draft mechanics for the models/configuration tabs. Selection and changed
// fields follow the existing Helper editor; rule normalization comes from Plus.
import type { Credential } from '../api/credentialsApi'
export const configurationFieldAliases: Record<string, string[]> = {
  proxy_url: ['proxyUrl', 'proxy-url'],
  using_api: ['usingApi', 'using-api'],
  disable_cooling: ['disableCooling', 'disable-cooling'],
  request_retry: ['requestRetry', 'request-retry'],
  excluded_models: ['excluded-models', 'excludedModels'],
}

function normalizedCredentialProvider(provider: string | null | undefined): string {
  const key = String(provider ?? '').trim().toLowerCase()
  if (key === 'grok') return 'xai'
  if (key === 'openai-codex') return 'codex'
  return key
}

export function supportsCredentialWebsockets(provider: string | null | undefined): boolean {
  const key = normalizedCredentialProvider(provider)
  return key === 'codex' || key === 'xai'
}

export function supportsCredentialUsingApi(provider: string | null | undefined): boolean {
  return normalizedCredentialProvider(provider) === 'xai'
}
export function selectConfigurationRecord(
  raw: unknown,
  credential: Pick<Credential, 'auth_index' | 'file_count'>,
) {
  if (Array.isArray(raw)) {
    const records = raw.filter(
      (value): value is Record<string, unknown> =>
        Boolean(value) &&
        typeof value === 'object' &&
        !Array.isArray(value) &&
        Boolean(credential.auth_index) &&
        String(value.auth_index ?? value.authIndex ?? '') ===
          credential.auth_index,
    )
    if (records.length !== 1) return null
    return { record: records[0]!, sharedReadOnly: false }
  }
  if (!raw || typeof raw !== 'object') return null
  return {
    record: raw as Record<string, unknown>,
    sharedReadOnly: credential.file_count > 1,
  }
}
// CPA merges headers; an omitted key does not remove an existing header.
export function configurationChanges(
  current: Record<string, unknown>,
  baseline: Record<string, unknown>,
) {
  const changed = Object.fromEntries(
    Object.entries(current).filter(
      ([key, value]) => JSON.stringify(value) !== JSON.stringify(baseline[key]),
    ),
  )
  if ('headers' in changed) {
    const headers = { ...(current.headers as Record<string, string>) }
    for (const key of Object.keys((baseline.headers ?? {}) as object))
      if (!(key in headers)) headers[key] = ''
    changed.headers = headers
  }
  return changed
}
