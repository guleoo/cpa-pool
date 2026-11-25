export type AuthFileModelItem = {
  id: string
  display_name?: string | undefined
  type?: string | undefined
  owned_by?: string | undefined
}

export const normalizeProviderKey = (value: string) => {
  const key = value.trim().toLowerCase().replace(/_/g, '-')
  if (key === 'x-ai' || key === 'grok') return 'xai'
  if (key === 'muse') return 'meta'
  return key
}

export const getEquivalentProviderKeys = (value: string): string[] => {
  const providerKey = normalizeProviderKey(value)
  if (!providerKey) return []
  if (providerKey === 'gemini') return ['gemini', 'gemini-cli']
  if (providerKey === 'gemini-cli') return ['gemini-cli', 'gemini']
  return [providerKey]
}

export const getProviderRecordValues = <T>(
  record: Record<string, T>,
  provider: string,
): T[] => {
  const providerKeys = getEquivalentProviderKeys(provider)
  if (providerKeys.length === 0) return []
  const entries = Object.entries(record)
  return providerKeys.flatMap((providerKey) =>
    entries
      .filter(([key]) => normalizeProviderKey(key) === providerKey)
      .map(([, value]) => value),
  )
}

export const normalizeExcludedModels = (value: unknown): string[] => {
  if (!Array.isArray(value)) return []

  const seen = new Set<string>()
  const normalized: string[] = []
  value.forEach((entry) => {
    const model = String(entry ?? '')
      .trim()
      .toLowerCase()
    if (!model || seen.has(model)) return
    seen.add(model)
    normalized.push(model)
  })

  return normalized.sort((a, b) => a.localeCompare(b))
}

export const parseExcludedModelsText = (value: string): string[] =>
  normalizeExcludedModels(value.split(/[\n,]+/))
