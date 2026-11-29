import { useI18n } from '@/shared/i18n'
import type { PlanRow } from '../api/plansApi'

export function planCycleLabel(
  plan: Pick<PlanRow, 'cycle_mode' | 'window_key'> & { cycle_duration_seconds?: number },
  t: ReturnType<typeof useI18n>['t'],
): string {
  if (plan.cycle_mode === 'never_expires') return t('永不过期', 'Never expires')
  if (plan.cycle_mode === 'one_time') return t('单次时段', 'One-time')
  if (plan.cycle_mode === 'follow_resource') return t('跟随官方周期', 'Follow official cycle')
  const seconds = plan.cycle_duration_seconds ?? 0
  if (!seconds) return plan.window_key === 'monthly' ? t('每月循环', 'Monthly cycle') : t('固定周期', 'Fixed cycle')
  if (seconds % 86400 === 0) return t(`每 ${seconds / 86400} 天`, `Every ${seconds / 86400}d`)
  if (seconds % 3600 === 0) return t(`每 ${seconds / 3600} 小时`, `Every ${seconds / 3600}h`)
  if (seconds % 60 === 0) return t(`每 ${seconds / 60} 分钟`, `Every ${seconds / 60} min`)
  return t(`每 ${seconds} 秒`, `Every ${seconds}s`)
}
