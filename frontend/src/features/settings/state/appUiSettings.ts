import { readonly, ref } from 'vue'

import { getAppUiSettings } from '@/features/settings/api/settingsApi'
import type { AppUiSettings } from '@/shared/types/api'

const DEFAULT_APP_UI_SETTINGS: AppUiSettings = {
  cpa_entry_url: '',
}

const appUiSettings = ref<AppUiSettings>({ ...DEFAULT_APP_UI_SETTINGS })
let inFlightLoad: Promise<void> | null = null
let hasLoaded = false

function normalizeAppUiSettings(value: Partial<AppUiSettings> | null | undefined): AppUiSettings {
  return {
    cpa_entry_url: typeof value?.cpa_entry_url === 'string' ? value.cpa_entry_url : '',
  }
}

export function setAppUiSettings(value: Partial<AppUiSettings> | null | undefined): void {
  appUiSettings.value = normalizeAppUiSettings(value)
  hasLoaded = true
}

export async function loadAppUiSettings(): Promise<void> {
  if (hasLoaded) {
    return
  }
  if (inFlightLoad) {
    return inFlightLoad
  }
  inFlightLoad = (async () => {
    try {
      setAppUiSettings(await getAppUiSettings())
    } catch {
      // Navigation must never break because settings cannot be read; retry on the next load.
    } finally {
      inFlightLoad = null
    }
  })()
  return inFlightLoad
}

export function useAppUiSettings() {
  return {
    appUiSettings: readonly(appUiSettings),
    setAppUiSettings,
    loadAppUiSettings,
  }
}
