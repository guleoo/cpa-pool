import { apiClient } from '@/shared/api/apiClient'
import type { InspectionConfig, InspectionStateResponse } from '@/shared/types/api'

export function getAccountInspectionState(): Promise<InspectionStateResponse> {
  return apiClient.get<InspectionStateResponse>('/account-inspection/state')
}

export function updateAccountInspectionSettings(
  payload: InspectionConfig,
): Promise<InspectionStateResponse> {
  return apiClient.put<InspectionStateResponse>('/account-inspection/settings', payload)
}

export function triggerAccountInspectionCheck(): Promise<{ ok: boolean }> {
  return apiClient.post<{ ok: boolean }>('/account-inspection/check')
}
