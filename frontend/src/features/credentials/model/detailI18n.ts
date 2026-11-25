import messages from './detailMessages.json'
import { useI18n } from '@/shared/i18n'
export function useDetailI18n() {
  const { isEnglish, t } = useI18n()
  function detailText(key: string, params: Record<string, unknown> = {}) {
    const dictionary = messages[isEnglish.value ? 'en' : 'zh-CN'] as Record<
      string,
      string
    >
    const value = dictionary[key] ?? String(params.defaultValue ?? key)
    return value.replace(/{{\s*(\w+)\s*}}/g, (_, name: string) =>
      String(params[name] ?? '—'),
    )
  }
  return { d: detailText, t, isEnglish }
}
