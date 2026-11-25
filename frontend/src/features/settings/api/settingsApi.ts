import { apiClient } from '@/shared/api/apiClient'
import type {
  AppUiSettings,
  CollectorStatus,
  SettingsResponse,
  SettingsUpdatePayload,
} from '@/shared/types/api'

export function getSettings(): Promise<SettingsResponse> {
  return apiClient.get<SettingsResponse>('/settings')
}

export function updateSettings(payload: SettingsUpdatePayload): Promise<SettingsResponse> {
  return apiClient.put<SettingsResponse>('/settings', payload)
}

export function getAppUiSettings(): Promise<AppUiSettings> {
  return apiClient.get<AppUiSettings>('/settings/ui')
}

export function getCollectorStatus(): Promise<CollectorStatus> {
  return apiClient.get<CollectorStatus>('/collector/status')
}

export function refreshUsageSnapshots(): Promise<unknown> {
 return apiClient.post<unknown>('/usage/snapshots/refresh')
}
