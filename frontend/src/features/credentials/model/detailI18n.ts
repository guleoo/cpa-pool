import { shallowRef, watch } from 'vue'
import { useI18n } from '@/shared/i18n'

type MessageDictionary = Record<string, string>

const loaded = new Map<'zh' | 'en', MessageDictionary>()
const activeDictionary = shallowRef<MessageDictionary>({})

async function loadDictionary(lang: 'zh' | 'en'): Promise<MessageDictionary> {
  const cached = loaded.get(lang)
  if (cached) {
    return cached
  }
  const mod =
    lang === 'en'
      ? await import('./detailMessages.en.json')
      : await import('./detailMessages.zh.json')
  const dict = (mod.default ?? mod) as MessageDictionary
  loaded.set(lang, dict)
  return dict
}

export function useDetailI18n() {
  const { isEnglish, language, t } = useI18n()

  watch(
    language,
    async (lang) => {
      const target: 'zh' | 'en' = lang === 'en' ? 'en' : 'zh'
      const dict = await loadDictionary(target)
      if ((language.value === 'en' ? 'en' : 'zh') === target) {
        activeDictionary.value = dict
      }
    },
    { immediate: true },
  )

  function detailText(key: string, params: Record<string, unknown> = {}) {
    const dictionary = activeDictionary.value
    const value = dictionary[key] ?? String(params.defaultValue ?? key)
    return value.replace(/{{\s*(\w+)\s*}}/g, (_, name: string) =>
      String(params[name] ?? '—'),
    )
  }
  return { d: detailText, t, isEnglish }
}
