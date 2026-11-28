import {
  currentLanguage,
  isEnglish,
  localize,
  setLanguage,
  toggleLanguage,
  useLanguagePreference,
} from './language'
import { copiedText, errorText, localizedServerMessage } from './messages'

export {
  currentLanguage,
  isEnglish,
  localize,
  setLanguage,
  toggleLanguage,
  useLanguagePreference,
  type AppLanguage,
} from './language'
export { copiedText, errorText, localizedApiErrorMessage, localizedServerMessage } from './messages'

export function useI18n() {
  return {
    copiedText,
    currentLanguage,
    errorText,
    isEnglish,
    language: currentLanguage,
    localize,
    serverText: localizedServerMessage,
    setLanguage,
    t: localize,
    toggleLanguage,
    useLanguagePreference,
  }
}
