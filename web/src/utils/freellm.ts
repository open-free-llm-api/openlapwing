export const buildFreeLLMFreeKeysUrl = (campaign: string): string => {
  const params = new URLSearchParams({
    utm_source: 'lapwing',
    utm_medium: 'app',
    utm_campaign: campaign,
  })
  return `https://freellm.net/free-llm-api-keys?${params.toString()}`
}

export const buildFreeLLMProviderQuickStartUrl = (slug: string, campaign: string): string => {
  const params = new URLSearchParams({
    utm_source: 'lapwing',
    utm_medium: 'app',
    utm_campaign: campaign,
  })
  return `https://freellm.net/providers/${slug}?${params.toString()}#quick-start`
}

export interface FreeStarterProvider {
  id: 'aistudio' | 'groq' | 'nvidia' | 'openrouter'
  name: string
  slug: string
}

export const FREE_STARTER_PROVIDERS: FreeStarterProvider[] = [
  { id: 'aistudio', name: 'AI Studio', slug: 'google-gemini' },
  { id: 'groq', name: 'Groq', slug: 'groq' },
  { id: 'nvidia', name: 'NVIDIA NIM', slug: 'nvidia-nim' },
  { id: 'openrouter', name: 'OpenRouter', slug: 'openrouter' },
]
