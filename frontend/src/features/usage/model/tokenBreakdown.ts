import type { UsageSummary } from '@/shared/types/api'

type TokenSummary = Pick<UsageSummary, 'input_tokens' | 'output_tokens' | 'cached_tokens' | 'reasoning_tokens'>

export function tokenBreakdown(summary: TokenSummary | null) {
  return [
    { key: 'input', value: summary?.input_tokens ?? 0, included: summary?.cached_tokens ?? 0 },
    { key: 'output', value: summary?.output_tokens ?? 0, included: summary?.reasoning_tokens ?? 0 },
  ] as const
}
