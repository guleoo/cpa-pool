import { apiClient } from '@/shared/api/apiClient'
export const providerKinds = [
  'gemini',
  'interactions',
  'codex',
  'xai',
  'meta',
  'claude',
  'vertex',
  'openai',
] as const
export type ProviderKind = (typeof providerKinds)[number]
export const providerLabels: Record<ProviderKind, string> = {
  gemini: 'Gemini',
  interactions: 'Interactions',
  codex: 'Codex',
  xai: 'xAI',
  meta: 'Meta',
  claude: 'Claude',
  vertex: 'Vertex',
  openai: 'OpenAI Compatible',
}
export type ProviderConfig = Record<string, unknown>
export interface ProviderRow {
  id: string
  kind: ProviderKind
  config: ProviderConfig
}
export interface ProbeResult {
  models: string[]
  latency_ms: number
  status_code: number
}
export const listProviders = () => apiClient.get<ProviderRow[]>('/providers')
export const providerRecent = () =>
  apiClient.get<Record<string, Record<string, unknown>>>('/providers/recent')
export const createProvider = (kind: ProviderKind, config: ProviderConfig) =>
  apiClient.post(`/providers/${kind}`, { config })
export const updateProvider = (row: ProviderRow, config: ProviderConfig) =>
  apiClient.put(`/providers/${row.kind}/${row.id}`, {
    config,
    original: row.config,
  })
export const deleteProvider = (row: ProviderRow) =>
  apiClient.delete(`/providers/${row.kind}/${row.id}`)
export const probeProvider = (
  kind: ProviderKind,
  config: ProviderConfig,
  model = '',
  test = false,
  keyIndex = 0,
) =>
  apiClient.post<ProbeResult>(`/providers/${kind}/probe`, {
    config,
    model,
    test,
    key_index: keyIndex,
  })
export function providerEnabled(row: ProviderRow) {
  return row.kind === 'openai'
    ? !row.config.disabled
    : !(row.config['excluded-models'] as string[] | undefined)?.includes('*')
}
export function providerEnablePatch(
  row: ProviderRow,
  enabled: boolean,
): ProviderConfig {
  return row.kind === 'openai'
    ? { disabled: !enabled }
    : {
        'excluded-models': enabled
          ? (
              (row.config['excluded-models'] as string[] | undefined) ?? []
            ).filter((x) => x !== '*')
          : [
              ...new Set([
                ...((row.config['excluded-models'] as string[] | undefined) ??
                  []),
                '*',
              ]),
            ],
      }
}
