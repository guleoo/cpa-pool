import { apiClient } from '@/shared/api/apiClient'
import type {
  UserApiKeyBindPayload,
  ApiKeyQuotaPayload,
  UserApiKeySummary,
  UserPayload,
  UserQuotaPayload,
  UserQuotaStatus,
  UserSummary,
} from '@/shared/types/api'

export function listUsers(): Promise<UserSummary[]> {
  return apiClient.get<UserSummary[]>('/users')
}

export function createUser(payload: UserPayload): Promise<UserSummary> {
  return apiClient.post<UserSummary>('/users', payload)
}

export function updateUser(
  userId: number,
  payload: UserPayload,
): Promise<UserSummary> {
  return apiClient.put<UserSummary>(`/users/${userId}`, payload)
}

export function updateUserQuota(
  userId: number,
  payload: UserQuotaPayload,
): Promise<UserQuotaStatus> {
  return apiClient.put<UserQuotaStatus>(`/users/${userId}/quota`, payload)
}

export function getCurrentUserQuota(): Promise<UserQuotaStatus> {
  return apiClient.get<UserQuotaStatus>('/account/quota')
}

export function disableUser(userId: number): Promise<void> {
  return apiClient.post<void>(`/users/${userId}/disable`)
}

export function enableUser(userId: number): Promise<void> {
  return apiClient.post<void>(`/users/${userId}/enable`)
}

export function listObservedApiKeys(): Promise<UserApiKeySummary[]> {
  return apiClient.get<UserApiKeySummary[]>('/users/observed-api-keys')
}

export function bindUserApiKey(
  userId: number,
  payload: UserApiKeyBindPayload,
): Promise<UserApiKeySummary> {
  return apiClient.post<UserApiKeySummary>(`/users/${userId}/api-keys`, payload)
}

export function unbindUserApiKey(
  userId: number,
  apiKeyHash: string,
): Promise<void> {
  return apiClient.delete(`/users/${userId}/api-keys/${apiKeyHash}`)
}

export function updateUserApiKeyQuota(
  userId: number,
  apiKeyHash: string,
  payload: ApiKeyQuotaPayload,
): Promise<UserApiKeySummary> {
  return apiClient.put<UserApiKeySummary>(
    `/users/${userId}/api-keys/${apiKeyHash}/quota`,
    payload,
  )
}

export interface UnboundApiKeySummary {
  api_key_hash: string
  api_key_preview: string
  request_count: number
  first_seen_at: string | null
  last_seen_at: string | null
}

export function listUnboundApiKeys(): Promise<{
  items: UnboundApiKeySummary[]
}> {
  return apiClient.get('/users/unbound-api-keys')
}

export function deleteUnboundApiKey(apiKeyHash: string): Promise<void> {
  const hash = encodeURIComponent(apiKeyHash)
  return apiClient.delete(`/users/unbound-api-keys/${hash}?confirm_hash=${hash}`)
}

export function bindUnboundApiKey(
  apiKeyHash: string,
  payload: { user_id: number; description: string },
): Promise<void> {
  return apiClient.post<void>(`/users/unbound-api-keys/${encodeURIComponent(apiKeyHash)}/bind`, payload)
}
