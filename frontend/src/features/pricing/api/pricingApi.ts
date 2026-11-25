import { apiClient } from '@/shared/api/apiClient'
import type {
  LiteLLMProxySettings,
  LiteLLMProxySettingsPayload,
  ModelPrice,
  ModelPriceCatalogResponse,
  ModelPricePayload,
  ModelPriceSyncResponse,
} from '@/shared/types/api'

export function listModelPrices(): Promise<ModelPrice[]> {
  return apiClient.get<ModelPrice[]>('/model-prices')
}

export function listModelPriceCatalog(): Promise<ModelPriceCatalogResponse> {
  return apiClient.get<ModelPriceCatalogResponse>('/model-prices/catalog')
}

export function createModelPrice(payload: ModelPricePayload): Promise<ModelPrice> {
  return apiClient.post<ModelPrice>('/model-prices', payload)
}

export function updateModelPrice(id: number, payload: ModelPricePayload): Promise<ModelPrice> {
  return apiClient.put<ModelPrice>(`/model-prices/${id}`, payload)
}

export function deleteModelPrice(id: number): Promise<void> {
  return apiClient.delete(`/model-prices/${id}`)
}

export function syncModelPrices(): Promise<ModelPriceSyncResponse> {
  return apiClient.post<ModelPriceSyncResponse>('/model-prices/sync')
}

export function getLiteLLMProxySettings(): Promise<LiteLLMProxySettings> {
  return apiClient.get<LiteLLMProxySettings>('/model-prices/litellm-proxy')
}

export function updateLiteLLMProxySettings(
  payload: LiteLLMProxySettingsPayload,
): Promise<LiteLLMProxySettings> {
  return apiClient.put<LiteLLMProxySettings>('/model-prices/litellm-proxy', payload)
}
