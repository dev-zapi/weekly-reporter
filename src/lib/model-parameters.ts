import { apiFetch } from '@/lib/api-client'

export const reasoningEfforts = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const
export type ReasoningEffort = typeof reasoningEfforts[number]
export const reasoningEffortLabels: Record<ReasoningEffort | 'auto', string> = {
  auto: 'Automatic',
  none: 'Off',
  minimal: 'Minimal',
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Maximum',
}

export type ModelPreferences = {
  model: string
  temperature?: number
  temperatureLimit?: number
  verifiedEfforts?: ReasoningEffort[]
  enabledEfforts?: ReasoningEffort[]
}

export type ModelPreferencesResponse = { current?: ModelPreferences; models?: ModelPreferences[] }
export const modelPreferencesChanged = 'wrp:model-preferences-changed'

export async function loadModelPreferences(signal?: AbortSignal): Promise<ModelPreferencesResponse> {
  const response = await apiFetch('/api/settings/ai/model-parameters', { signal })
  if (!response.ok) throw new Error('Could not load model parameters.')
  return response.json()
}
