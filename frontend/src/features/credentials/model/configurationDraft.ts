// Shared draft mechanics for the models/configuration tabs. Selection and changed
// fields follow the existing Helper editor; rule normalization comes from Plus.
import type { Credential } from '../api/credentialsApi'
export const configurationFieldAliases: Record<string, string[]> = {
  base_url: ['baseUrl', 'base-url'],
  proxy_url: ['proxyUrl', 'proxy-url'],
  using_api: ['usingApi', 'using-api'],
  disable_cooling: ['disableCooling', 'disable-cooling'],
  request_retry: ['requestRetry', 'request-retry'],
  'excluded-models': ['excluded_models', 'excludedModels'],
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
export function configurationChanges(
  current: Record<string, unknown>,
  baseline: Record<string, unknown>,
  sourceAliases: string[],
) {
  const changed = Object.fromEntries(
    Object.entries(current).filter(
      ([key, value]) => JSON.stringify(value) !== JSON.stringify(baseline[key]),
    ),
  )
  for (const key of Object.keys(changed))
    for (const alias of configurationFieldAliases[key] ?? [])
      if (sourceAliases.includes(alias)) changed[alias] = null
  return changed
}
