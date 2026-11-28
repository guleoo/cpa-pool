import { readonly, ref } from 'vue'

import { getAppUiSettings } from '@/features/settings/api/settingsApi'
import type { AppUiSettings } from '@/shared/types/api'

const DEFAULT_APP_UI_SETTINGS: AppUiSettings = {
  cpa_entry_url: '',
  cpa_version: '',
}

const appUiSettings = ref<AppUiSettings>({ ...DEFAULT_APP_UI_SETTINGS })
let inFlightLoad: Promise<void> | null = null
let hasLoaded = false

function normalizeAppUiSettings(
  value: Partial<AppUiSettings> | null | undefined,
  previous: AppUiSettings = DEFAULT_APP_UI_SETTINGS,
): AppUiSettings {
  return {
    cpa_entry_url:
      typeof value?.cpa_entry_url === 'string' ? value.cpa_entry_url : previous.cpa_entry_url,
    cpa_version:
      typeof value?.cpa_version === 'string' ? value.cpa_version.trim() : previous.cpa_version,
  }
}

export function setAppUiSettings(value: Partial<AppUiSettings> | null | undefined): void {
  appUiSettings.value = normalizeAppUiSettings(value, appUiSettings.value)
  hasLoaded = true
}

export function resetAppUiSettings(): void {
  appUiSettings.value = { ...DEFAULT_APP_UI_SETTINGS }
  hasLoaded = false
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
