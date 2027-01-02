import React, { useEffect, useState, useMemo, useRef, useCallback } from 'react'
import { createPortal } from 'react-dom'
import { api, CloudSession, GatewayConfig, ModelHealth, ModelScoreEntry, ProviderConfig, ProviderHealth, QuotaSpec, LogItem, FrozenProviderStatus } from '../api'
import type { OpenCloudImportOptions } from '../components/CloudImportModal'
import {
  Plus,
  Edit2,
  Wifi,
  MoreHorizontal,
  Layers,
  Check,
  Server,
  Copy,
  X,
  Eye,
  EyeOff,
  Sparkles,
  KeyRound,
  Globe,
  Trash2,
  RefreshCw,
  RotateCcw,
  Play,
  Loader2,
  SlidersHorizontal,
  Search,
  ExternalLink,
  Clock,
  Upload,
  AlertCircle,
  Info,
  HelpCircle,
  Cloud,
  ChevronDown,
  Snowflake,
  Zap,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import {
  ProviderModelSelector,
  getModelCategoryInfo,
  isDefaultEnabledModel,
  isFreeModelId,
  splitModelNamesInput,
  type ModelCategoryInfo,
  type ModelSelectorItem,
  type ModelBatchProgress,
  type ModelBatchToggleMode,
} from '../components/ProviderModelSelector'
import { AutoPoolCounterPill } from '../components/AutoPoolCounterPill'
export { getModelCategoryInfo, type ModelCategoryInfo }
import {
  GcpIcon,
  AiStudioIcon,
  OpenRouterIcon,
  NvidiaIcon,
  CloudflareIcon,
  DeepSeekIcon,
  AnthropicIcon,
  OpenAIIcon,
  GroqIcon,
  MistralIcon,
  VolcengineIcon,
  KiloCodeIcon,
  AgnesAiIcon,
  OpenCodeMark,
  FalIcon,
  KieIcon,
  ReplicateIcon,
  SeeApiIcon,
  getProviderIcon,
} from '../components/ProviderIcons'
import { ConfirmModal } from '../components/ConfirmModal'
import { ModalSurface } from '../components/ModalSurface'
import { CustomSelect } from '../components/CustomSelect'
import { Checkbox } from '../components/Checkbox'
import { copyToClipboard } from '../utils/clipboard'
import { formatProviderLabel } from '../utils/providerDisplay'
import { FreeProviderQuickBar } from '../components/FreeProviderQuickBar'
import { FrozenProvidersBanner } from '../components/FrozenProvidersBanner'
import { formatFreezeRemaining, formatResumeClock, getFreezeReasonLabel } from '../utils/freezeFormat'
import type { CloudHintCue } from '../utils/cloudHint'

const normalizeFormProviderType = (rawType?: string): string => {
  const t = (rawType || '').trim().toLowerCase()
  if (t === 'gcp' || t === 'vertex_ai' || t === 'gcp_vertex_ai') return 'gcp_vertex_ai'
  if (t === 'ai_studio' || t === 'google_ai_studio') return 'google_ai_studio'
  if (t === 'openai_responses' || t === 'responses') return 'openai_responses'
  if (t === 'anthropic' || t === 'anthropic_messages' || t === 'anthropic_compatible') return 'anthropic'
  if (t === 'openrouter' || t === 'nvidia') return 'openai_chat'
  if (t === 'fal' || t === 'fal_ai') return 'fal'
  if (t === 'kie' || t === 'kie_ai') return 'kie'
  if (t === 'replicate') return 'replicate'
  if (t === 'seeapi' || t === 'see_api') return 'seeapi'
  if (t === 'openai_compatible') return 'openai_compatible'
  return 'openai_chat'
}

const isVertexProviderType = (type?: string) =>
  ['gcp_vertex_ai', 'vertex_ai', 'gcp'].includes((type || '').trim().toLowerCase())

const isAiStudioProviderType = (type?: string) =>
  ['google_ai_studio', 'ai_studio'].includes((type || '').trim().toLowerCase())

const isMaskedSecretValue = (val?: string) => {
  const trimmed = (val || '').trim()
  return trimmed !== '' && (trimmed === '••••••••' || /^[•*]+$/.test(trimmed))
}

const isLocalNoAuthEndpoint = (rawUrl?: string) => {
  const s = (rawUrl || '').trim().toLowerCase()
  if (!s) return false
  try {
    const u = new URL(s.includes('://') ? s : `http://${s}`)
    const host = u.hostname.replace(/^\[|\]$/g, '')
    return (
      host === 'localhost' ||
      host === '127.0.0.1' ||
      host === '0.0.0.0' ||
      host === '::1' ||
      host === 'host.docker.internal' ||
      host.endsWith('.local')
    )
  } catch {
    return false
  }
}

const isHardAuthProbeError = (raw?: string): boolean => {
  const msg = (raw || '').toLowerCase()
  return (
    msg.includes('401') ||
    msg.includes('unauthorized') ||
    msg.includes('unauthenticated') ||
    msg.includes('invalid api key') ||
    msg.includes('invalid_api_key') ||
    msg.includes('incorrect api key') ||
    msg.includes('api key not valid') ||
    msg.includes('api_key_invalid') ||
    msg.includes('invalid x-api-key') ||
    msg.includes('authentication') ||
    msg.includes('invalid_grant') ||
    msg.includes('credentials')
  )
}

const isAuthProbeError = (raw?: string): boolean => {
  const msg = (raw || '').toLowerCase()
  return (
    isHardAuthProbeError(raw) ||
    msg.includes('403') ||
    msg.includes('forbidden') ||
    msg.includes('permission_denied') ||
    msg.includes('permission denied')
  )
}

const isQuotaOrRateLimitProbeError = (raw?: string): boolean => {
  const msg = (raw || '').toLowerCase()
  return (
    msg.includes('429') ||
    msg.includes('402') ||
    msg.includes('rate_limit') ||
    msg.includes('rate limit') ||
    msg.includes('too many requests') ||
    msg.includes('freeusagelimiterror') ||
    msg.includes('usage limit') ||
    msg.includes('quota') ||
    msg.includes('insufficient_balance') ||
    msg.includes('insufficient balance') ||
    msg.includes('payment required')
  )
}

const isRateLimit429Error = (raw?: string): boolean => {
  const msg = (raw || '').toLowerCase()
  return (
    /(?:^|[^0-9a-zA-Z_])429(?:[^0-9a-zA-Z_]|$)/.test(msg) ||
    msg.includes('rate_limit') ||
    msg.includes('rate limit') ||
    msg.includes('resource_exhausted') ||
    msg.includes('too many requests')
  )
}

const isModelsEndpointUnsupported = (res: { status?: number; error?: string }): boolean => {
  if (res.status === 404 || res.status === 405 || res.status === 501) return true
  return /\breturned HTTP (404|405|501)\b/i.test(res.error || '')
}

const getFallbackSafeDelayMs = (type?: string, baseURL?: string, providerName?: string): number => {
  if (isLocalNoAuthEndpoint(baseURL || '')) {
    return 0
  }
  const normType = (type || '').toLowerCase()
  const normUrl = (baseURL || '').toLowerCase()
  const normName = (providerName || '').toLowerCase()

  // 1. Cerebras (Free Trial 5 RPM -> ~6s safe delay)
  if (normUrl.includes('cerebras.ai') || normName.includes('cerebras')) {
    return 6000
  }
  // 2. Groq (Free tier 10-15 RPM -> ~5s safe delay)
  if (normUrl.includes('groq.com') || normName.includes('groq')) {
    return 5000
  }
  // 3. Google AI Studio (Free tier 5-15 RPM -> 4.5s safe delay)
  if (
    isAiStudioProviderType(normType) ||
    normUrl.includes('generativelanguage.googleapis.com') ||
    normName.includes('aistudio') ||
    normName.includes('google-gemini')
  ) {
    return 4500
  }
  // 4. OpenRouter :free / Agnes AI (~20 RPM -> 3.2s safe delay)
  if (normUrl.includes('openrouter.ai') || normName.includes('openrouter')) {
    return 3200
  }
  if (normUrl.includes('agnes') || normName.includes('agnes')) {
    return 3200
  }
  // 5. NVIDIA NIM (shared endpoints ~40 RPM -> 1.8s safe delay)
  if (normUrl.includes('nvidia.com') || normName.includes('nvidia') || /(?:^|[-_])nim(?:$|[-_])/.test(normName)) {
    return 1800
  }
  // 6. GCP Vertex AI (project tier dynamic -> 1.5s safe delay)
  if (isVertexProviderType(normType) || normUrl.includes('aiplatform.googleapis.com') || normName.includes('vertex')) {
    return 1500
  }
  // 7. ModelScope / Z.ai / Zhipu (dynamic concurrency & quota -> 1.5s safe delay)
  if (normUrl.includes('modelscope') || normName.includes('modelscope')) {
    return 1500
  }
  if (
    normUrl.includes('bigmodel.cn') ||
    normUrl.includes('z.ai') ||
    normName.includes('zhipu') ||
    normName.includes('z-ai')
  ) {
    return 1500
  }
  // 8. Mistral AI (strict 1 RPS organization limit -> 1.2s to leave jitter headroom)
  if (normUrl.includes('mistral.ai') || normName.includes('mistral')) {
    return 1200
  }
  // 9. Conservative default floor for other commercial upstream APIs (75 RPM equivalent, replacing aggressive 500ms/120 RPM)
  return 800
}

const getProbeDelayMs = (
  params: {
    type?: string
    baseURL?: string
    name?: string
    quotaSpec?: QuotaSpec
    modelQuotas?: Record<string, QuotaSpec>
  },
  modelName: string
): number => {
  if (isLocalNoAuthEndpoint(params.baseURL || '')) {
    return 0
  }
  const modelRpm = params.modelQuotas?.[modelName]?.rpm || 0
  const provRpm = params.quotaSpec?.rpm || 0
  const effectiveRpm = modelRpm > 0 ? modelRpm : provRpm
  if (effectiveRpm > 0) {
    // Spread probes across the sliding minute window with 15% headroom,
    // bounded to [400ms, 6000ms] so high-RPM APIs stay gentle and low-RPM APIs don't stall the UI.
    return Math.min(6000, Math.max(400, Math.ceil((60_000 / effectiveRpm) * 1.15)))
  }
  return getFallbackSafeDelayMs(params.type, params.baseURL, params.name)
}

const parseRetryCooldownMs = (res?: { retry_after_ms?: number; error?: string }, streak = 1): number => {
  if (res?.retry_after_ms && res.retry_after_ms > 0) {
    return Math.min(45000, Math.max(2000, res.retry_after_ms))
  }
  const text = res?.error || ''
  const secMatch =
    text.match(/try again in ([\d\.]+)s/i) ||
    text.match(/retry after ([\d\.]+)s?/i) ||
    text.match(/wait ([\d\.]+)s/i) ||
    text.match(/reset in ([\d\.]+)s/i)
  if (secMatch && secMatch[1]) {
    const s = parseFloat(secMatch[1])
    if (!isNaN(s) && s > 0) {
      return Math.min(45000, Math.max(2000, Math.ceil(s * 1000)))
    }
  }
  return Math.min(25000, 6000 + (streak - 1) * 4000)
}

const countdownWithSignal = async (
  cooldownMs: number,
  signal: AbortSignal,
  onTick: (remSec: number) => void
): Promise<void> => {
  let remMs = cooldownMs
  while (remMs > 0) {
    if (signal.aborted) return
    const remSec = Math.ceil(remMs / 1000)
    onTick(remSec)
    const step = Math.min(remMs, 1000)
    await sleepWithSignal(step, signal)
    remMs -= step
  }
  if (!signal.aborted) {
    onTick(0)
  }
}

const toFreeLLMPathSlug = (raw: string) =>
  raw
    .trim()
    .toLowerCase()
    .replace(/:free$/, '')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-|-$/g, '')

const buildFreeLLMProviderUrl = (slug: string, campaign?: string): string => {
  const path = slug ? `/providers/${slug}` : '/providers/'
  const params = new URLSearchParams({ utm_source: 'lapwing' })
  if (campaign) params.set('utm_campaign', campaign)
  return `https://freellm.net${path}?${params.toString()}`
}

const resolveFreeLLMProviderUrl = (
  p: {
    cloudId?: string
    source?: string
    name?: string
    baseUrl?: string
    type?: string
  },
  campaign?: string
): string => {
  const url = resolveFreeLLMProviderUrlBase(p, campaign)
  // The key flow lands on the provider page's "How to get a free API key"
  // section instead of the top of a long page. Named provider pages only:
  // the generic /providers/ index has no such section.
  if (url && campaign === 'get_key') {
    try {
      const path = new URL(url).pathname
      if (path.startsWith('/providers/') && path !== '/providers/') {
        return `${url}#quick-start`
      }
    } catch {
      // Not a parseable URL: return it untouched.
    }
  }
  return url
}

const resolveFreeLLMProviderUrlBase = (
  p: {
    cloudId?: string
    source?: string
    name?: string
    baseUrl?: string
    type?: string
  },
  campaign?: string
): string => {
  if (isLocalNoAuthEndpoint(p.baseUrl)) return ''

  const cid = (p.cloudId || '').trim()
  if (cid.toLowerCase().startsWith('curated:')) {
    const slug = toFreeLLMPathSlug(cid.slice('curated:'.length))
    if (slug) return buildFreeLLMProviderUrl(slug, campaign)
  }

  const url = (p.baseUrl || '').toLowerCase()
  const type = (p.type || '').toLowerCase()
  const domainMap: Array<[string, string]> = [
    ['openrouter.ai', 'openrouter'],
    ['groq.com', 'groq'],
    ['mistral.ai', 'mistral-ai'],
    ['generativelanguage.googleapis.com', 'google-gemini'],
    ['cerebras.ai', 'cerebras'],
    ['integrate.api.nvidia.com', 'nvidia-nim'],
    ['glhf.chat', 'glhf-chat'],
    ['chutes.ai', 'chutes-ai'],
    ['api.x.ai', 'grok-xai'],
    ['cohere.ai', 'cohere'],
    ['cohere.com', 'cohere'],
    ['cloudflare.com', 'cloudflare-workers-ai'],
    ['models.inference.ai.azure.com', 'github-models'],
    ['models.github.ai', 'github-models'],
    ['siliconflow.cn', 'siliconflow'],
    ['siliconflow.com', 'siliconflow'],
    ['huggingface.co', 'hugging-face'],
    ['modelscope.cn', 'modelscope'],
    ['bigmodel.cn', 'z-ai-zhipu-ai'],
    ['deepseek.com', 'deepseek'],
    ['kilo.ai', 'kilo-code'],
    ['ai21.com', 'ai21-labs'],
    ['aionlabs.ai', 'aion-labs'],
    ['llm7.io', 'llm7-io'],
    ['ollama.com', 'ollama-cloud'],
    ['dashscope.aliyuncs.com', 'alibaba-cloud-model-studio'],
    ['dashscope-intl.aliyuncs.com', 'alibaba-cloud-model-studio'],
    ['nebius.com', 'nebius'],
    ['nscale.com', 'nscale'],
    ['ovh.net', 'ovhcloud-ai-endpoints'],
    ['sambanova.ai', 'sambanova'],
    ['opencode.ai', 'opencode'],
    ['agnes-ai.com', 'agnes-ai'],
    ['cline.bot', 'cline'],
    ['perch.ai', 'perch-ai'],
    ['fal.run', 'fal-ai'],
    ['fal.ai', 'fal-ai'],
    ['kie.ai', 'kie-ai'],
    ['replicate.com', 'replicate'],
    ['seeapi.com', 'seeapi'],
  ]
  for (const [host, slug] of domainMap) {
    if (url.includes(host)) {
      return buildFreeLLMProviderUrl(slug, campaign)
    }
  }
  if (isAiStudioProviderType(type)) {
    return buildFreeLLMProviderUrl('google-gemini', campaign)
  }
  if (type === 'fal' || type === 'fal_ai') {
    return buildFreeLLMProviderUrl('fal-ai', campaign)
  }
  if (type === 'kie' || type === 'kie_ai') {
    return buildFreeLLMProviderUrl('kie-ai', campaign)
  }
  if (type === 'replicate') {
    return buildFreeLLMProviderUrl('replicate', campaign)
  }
  if (type === 'seeapi' || type === 'see_api') {
    return buildFreeLLMProviderUrl('seeapi', campaign)
  }
  if (p.source === 'freellm_curated' || p.source === 'freellm_vault') {
    return buildFreeLLMProviderUrl('', campaign)
  }
  return ''
}

const inferProviderAuthType = (p: ProviderConfig): 'api_key' | 'credentials_json' => {
  const raw = (p.auth_type || '').trim().toLowerCase()
  if (raw === 'credentials_json') return 'credentials_json'
  if (raw === 'api_key') return 'api_key'
  if ((p.credentials_json || '').trim() !== '' && !(p.api_key || '').trim()) {
    return 'credentials_json'
  }
  return 'api_key'
}

const sleepWithSignal = (ms: number, signal?: AbortSignal): Promise<void> =>
  new Promise((resolve) => {
    if (signal?.aborted) {
      resolve()
      return
    }
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      window.clearTimeout(timer)
      resolve()
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })

const isValidVertexLocation = (loc: string): boolean => /^[a-z]+(?:-[a-z0-9]+)*$/.test(loc)

const vertexHostForLocation = (location?: string): string => {
  const loc = (location || '').trim().toLowerCase()
  if (!loc || loc === 'global') return 'https://aiplatform.googleapis.com'
  if (loc === 'us' || loc === 'eu') return `https://aiplatform.${loc}.rep.googleapis.com`
  if (!isValidVertexLocation(loc)) return 'https://aiplatform.googleapis.com'
  return `https://${loc}-aiplatform.googleapis.com`
}

const isDefaultVertexGlobalBaseURL = (rawUrl?: string): boolean => {
  const trimmed = (rawUrl || '').trim().replace(/\/+$/, '').toLowerCase()
  return trimmed === 'https://aiplatform.googleapis.com'
}

const isOfficialVertexHostURL = (rawUrl?: string): boolean => {
  const trimmed = (rawUrl || '').trim().replace(/\/+$/, '').toLowerCase()
  if (!trimmed) return false
  return (
    trimmed === 'https://aiplatform.googleapis.com' ||
    trimmed === 'https://aiplatform.us.rep.googleapis.com' ||
    trimmed === 'https://aiplatform.eu.rep.googleapis.com' ||
    /^https:\/\/[a-z]+(?:-[a-z0-9]+)*-aiplatform\.googleapis\.com$/.test(trimmed)
  )
}

const CLOUDFLARE_AI_URL_TEMPLATE = 'https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1'
const CLOUDFLARE_AI_GUIDE_URL = 'https://developers.cloudflare.com/workers-ai/get-started/rest-api/'

const isCloudflareWorkersAIURL = (rawUrl?: string): boolean => {
  const u = (rawUrl || '').trim().toLowerCase()
  return u.includes('api.cloudflare.com/client/v4/accounts/') && u.includes('/ai')
}

const extractCloudflareAccountID = (rawUrl?: string): string => {
  const m = (rawUrl || '').trim().match(/api\.cloudflare\.com\/client\/v4\/accounts\/([^/?#]+)\/ai/i)
  if (!m) return ''
  const raw = m[1].trim()
  if (!raw || raw.includes('{') || raw.includes('}') || raw.toLowerCase() === 'account_id' || raw.toLowerCase() === 'your_account_id') {
    return ''
  }
  return raw
}

const cloudflareWorkersAIBaseURL = (accountId?: string): string => {
  const raw = (accountId || '').trim()
  const extracted = extractCloudflareAccountID(raw)
  const id = extracted || raw.replace(/[/?#\s]+/g, '')
  return `https://api.cloudflare.com/client/v4/accounts/${id || '{account_id}'}/ai/v1`
}

const hasUnfilledCloudflareAccountID = (rawUrl?: string): boolean =>
  isCloudflareWorkersAIURL(rawUrl) && !extractCloudflareAccountID(rawUrl)

type ProviderPresetId =
  | 'deepseek'
  | 'anthropic'
  | 'openai'
  | 'volcengine'
  | 'openrouter'
  | 'kilocode'
  | 'groq'
  | 'mistral'
  | 'agnes'
  | 'opencode'
  | 'opencode_go'
  | 'aistudio'
  | 'vertex'
  | 'nvidia'
  | 'cloudflare'
  | 'fal'
  | 'kie'
  | 'replicate'
  | 'seeapi'
  | 'custom'

const VERTEX_AI_GUIDE_URL = 'https://openlapwing.org/guides/claude-code-vertex-ai/'
const ANTHROPIC_KEYS_URL = 'https://console.anthropic.com/settings/keys'
const OPENAI_KEYS_URL = 'https://platform.openai.com/api-keys'
const VOLCENGINE_ARK_KEYS_URL = 'https://console.volcengine.com/ark/region:ark+cn-beijing/apiKey'
const BYTEPLUS_ARK_KEYS_URL = 'https://console.byteplus.com/ark'
const KILO_CODE_KEYS_URL = 'https://app.kilo.ai'
const AGNES_AI_KEYS_URL = 'https://platform.agnes-ai.com'

const VertexFieldHelpTip: React.FC<{
  text: string
  align?: 'left' | 'right'
  url?: string
}> = ({ text, align = 'left', url = VERTEX_AI_GUIDE_URL }) => (
  <span className="relative inline-flex items-center group/tip">
    <button
      type="button"
      onClick={(e) => {
        e.preventDefault()
        e.stopPropagation()
        void api.openExternal(url)
      }}
      aria-label={text}
      className="p-0.5 rounded-full text-label-slate-400 hover:text-label-violet-600 focus:text-label-violet-600 transition-colors cursor-pointer"
    >
      <HelpCircle className="w-3.5 h-3.5" />
    </button>
    <span
      role="tooltip"
      className={`pointer-events-none opacity-0 translate-y-0.5 group-hover/tip:opacity-100 group-hover/tip:translate-y-0 group-focus-within/tip:opacity-100 group-focus-within/tip:translate-y-0 transition-all duration-150 absolute top-full mt-1.5 z-50 w-64 max-w-[calc(100vw-3rem)] p-2.5 rounded-xl border border-white/10 bg-slate-900/95 text-white text-[11px] leading-relaxed font-normal shadow-xl text-left ${align === 'right' ? 'left-0 sm:left-auto sm:right-0' : 'left-0'
        }`}
    >
      {text}
    </span>
  </span>
)

const isMediaOnlyProviderType = (rawType?: string): boolean => {
  const t = (rawType || '').trim().toLowerCase()
  return t === 'fal' || t === 'fal_ai' || t === 'kie' || t === 'kie_ai' || t === 'replicate'
}

const resolveProviderKeyGuideUrl = (p: {
  cloudId?: string
  source?: string
  name?: string
  baseUrl?: string
  type?: string
  preset?: ProviderPresetId | null
}): string => {
  const freeUrl = resolveFreeLLMProviderUrl(p, 'get_key')
  if (freeUrl) return freeUrl
  if (isLocalNoAuthEndpoint(p.baseUrl)) return ''

  const url = (p.baseUrl || '').trim().toLowerCase()
  const type = (p.type || '').trim().toLowerCase()
  if (p.preset === 'cloudflare' || url.includes('cloudflare.com')) {
    return `${buildFreeLLMProviderUrl('cloudflare-workers-ai', 'get_key')}#quick-start`
  }
  if (p.preset === 'fal') {
    return `${buildFreeLLMProviderUrl('fal-ai', 'get_key')}#quick-start`
  }
  if (p.preset === 'kie') {
    return `${buildFreeLLMProviderUrl('kie-ai', 'get_key')}#quick-start`
  }
  if (p.preset === 'replicate') {
    return `${buildFreeLLMProviderUrl('replicate', 'get_key')}#quick-start`
  }
  if (p.preset === 'seeapi') {
    return `${buildFreeLLMProviderUrl('seeapi', 'get_key')}#quick-start`
  }
  if (p.preset === 'mistral' || url.includes('mistral.ai')) {
    return `${buildFreeLLMProviderUrl('mistral-ai', 'get_key')}#quick-start`
  }
  if (url.includes('bytepluses.com')) {
    return BYTEPLUS_ARK_KEYS_URL
  }
  if (p.preset === 'volcengine' || url.includes('volces.com')) {
    return VOLCENGINE_ARK_KEYS_URL
  }
  if (p.preset === 'kilocode' || url.includes('kilo.ai') || url.includes('kilocode.ai')) {
    return KILO_CODE_KEYS_URL
  }
  if (p.preset === 'agnes' || url.includes('agnes-ai.com')) {
    return AGNES_AI_KEYS_URL
  }
  if (isVertexProviderType(type)) {
    if (!url || isOfficialVertexHostURL(url)) {
      return VERTEX_AI_GUIDE_URL
    }
    return ''
  }
  if (type === 'anthropic' || type === 'anthropic_messages' || type === 'anthropic_compatible') {
    if ((!url && p.preset !== 'custom') || url.includes('api.anthropic.com')) {
      return ANTHROPIC_KEYS_URL
    }
    return ''
  }
  if (
    url.includes('api.openai.com') ||
    (!url && (p.preset === 'openai' || type === 'openai_responses'))
  ) {
    return OPENAI_KEYS_URL
  }
  return ''
}

const inferProviderPreset = (type?: string, baseURL?: string, name?: string): ProviderPresetId | null => {
  const t = (type || '').trim().toLowerCase()
  const u = (baseURL || '').trim().toLowerCase()
  const n = (name || '').trim().toLowerCase()
  if (t === 'gcp_vertex_ai' || t === 'vertex_ai' || t === 'gcp') return 'vertex'
  if (t === 'google_ai_studio' || t === 'ai_studio') return 'aistudio'
  if (u.includes('opencode.ai/inference/go') || u.includes('opencode.ai/zen/go')) return 'opencode_go'
  if (u.includes('opencode.ai/zen') || u.includes('opencode.ai/inference')) return 'opencode'
  if (u.includes('volces.com') || u.includes('bytepluses.com')) return 'volcengine'
  if (u.includes('kilo.ai') || u.includes('kilocode.ai')) return 'kilocode'
  if (u.includes('agnes-ai.com')) return 'agnes'
  if (u.includes('deepseek.com')) return 'deepseek'
  if (t === 'openrouter' || u.includes('openrouter.ai')) return 'openrouter'
  if (u.includes('groq.com')) return 'groq'
  if (u.includes('mistral.ai')) return 'mistral'
  if (t === 'nvidia' || u.includes('nvidia.com')) return 'nvidia'
  if (u.includes('cloudflare.com')) return 'cloudflare'
  if (t === 'fal' || t === 'fal_ai' || u.includes('fal.run') || u.includes('fal.ai')) return 'fal'
  if (t === 'kie' || t === 'kie_ai' || u.includes('kie.ai')) return 'kie'
  if (t === 'replicate' || u.includes('replicate.com')) return 'replicate'
  if (t === 'seeapi' || t === 'see_api' || u.includes('seeapi.com')) return 'seeapi'
  if (t === 'anthropic' || t === 'anthropic_messages' || t === 'anthropic_compatible' || u.includes('anthropic.com')) return 'anthropic'
  if (t === 'openai_responses' || t === 'responses' || u.includes('api.openai.com')) return 'openai'
  if (!u && n) {
    if (n === 'volcengine' || n.startsWith('volcengine-') || n === 'ark' || n.startsWith('ark-')) return 'volcengine'
    if (n === 'kilo-code' || n.startsWith('kilo-code-') || n === 'kilocode' || n.startsWith('kilocode-')) return 'kilocode'
    if (n === 'agnes' || n.startsWith('agnes-')) return 'agnes'
    if (n === 'openrouter' || n.startsWith('openrouter-')) return 'openrouter'
    if (n === 'nvidia' || n.startsWith('nvidia-')) return 'nvidia'
    if (n === 'cloudflare' || n.startsWith('cloudflare-')) return 'cloudflare'
    if (n === 'fal' || n.startsWith('fal-')) return 'fal'
    if (n === 'kie' || n.startsWith('kie-')) return 'kie'
    if (n === 'replicate' || n.startsWith('replicate-')) return 'replicate'
    if (n === 'seeapi' || n.startsWith('seeapi-')) return 'seeapi'
    if (n === 'groq' || n.startsWith('groq-')) return 'groq'
    if (n === 'mistral' || n.startsWith('mistral-') || n.startsWith('mistral_')) return 'mistral'
    if (n === 'deepseek' || n.startsWith('deepseek-')) return 'deepseek'
    if (n === 'opencode-go' || n.startsWith('opencode-go-')) return 'opencode_go'
    if (n === 'opencode' || n.startsWith('opencode-')) return 'opencode'
    if (n === 'openai' || n.startsWith('openai-')) return 'openai'
  }
  return null
}

const resolveEffectivePreset = (opts: {
  type?: string
  rawType?: string
  baseURL?: string
  preset?: ProviderPresetId | null
}): ProviderPresetId | null => {
  const rawT = (opts.rawType || '').trim().toLowerCase()
  const t = (opts.type || rawT).trim().toLowerCase()
  const inferred = inferProviderPreset(t, opts.baseURL)
  if (isVertexProviderType(t)) return 'vertex'
  if (isAiStudioProviderType(t)) return 'aistudio'
  if (t === 'anthropic' || t === 'anthropic_messages' || t === 'anthropic_compatible') {
    if (inferred === 'opencode_go' || inferred === 'opencode' || inferred === 'volcengine') return inferred
    if (opts.preset === 'opencode_go' || opts.preset === 'opencode' || opts.preset === 'volcengine') return opts.preset
    return 'anthropic'
  }
  if (rawT === 'openrouter') return 'openrouter'
  if (rawT === 'nvidia') return 'nvidia'
  if (inferred) return inferred
  if (
    opts.preset &&
    opts.preset !== 'vertex' &&
    opts.preset !== 'aistudio' &&
    opts.preset !== 'anthropic' &&
    opts.preset !== 'custom'
  ) {
    return opts.preset
  }
  return inferred
}

const resolveDefaultBaseURL = (opts: {
  type?: string
  rawType?: string
  location?: string
  preset?: ProviderPresetId | null
}): string => {
  const rawT = (opts.rawType || '').trim().toLowerCase()
  const t = (opts.type || rawT).trim().toLowerCase()
  if (isVertexProviderType(t) || (!t && opts.preset === 'vertex')) {
    return vertexHostForLocation(opts.location)
  }
  if (isAiStudioProviderType(t) || (!t && opts.preset === 'aistudio')) {
    return 'https://generativelanguage.googleapis.com'
  }
  if (t === 'anthropic' || t === 'anthropic_messages' || t === 'anthropic_compatible') {
    if (opts.preset === 'opencode_go') return 'https://opencode.ai/inference/go/anthropic/v1'
    if (opts.preset === 'opencode') return 'https://opencode.ai/zen/v1'
    if (opts.preset === 'volcengine') return 'https://ark.cn-beijing.volces.com/api/compatible'
    return 'https://api.anthropic.com'
  }
  if (rawT === 'openrouter' || opts.preset === 'openrouter') {
    return 'https://openrouter.ai/api/v1'
  }
  if (rawT === 'nvidia' || opts.preset === 'nvidia') {
    return 'https://integrate.api.nvidia.com/v1'
  }
  switch (opts.preset) {
    case 'deepseek':
      return 'https://api.deepseek.com/v1'
    case 'volcengine':
      return 'https://ark.cn-beijing.volces.com/api/v3'
    case 'kilocode':
      return 'https://ai-gateway.kilo.ai/api/v1'
    case 'agnes':
      return 'https://apihub.agnes-ai.com/v1'
    case 'groq':
      return 'https://api.groq.com/openai/v1'
    case 'mistral':
      return 'https://api.mistral.ai/v1'
    case 'opencode':
      return 'https://opencode.ai/zen/v1'
    case 'opencode_go':
      return 'https://opencode.ai/inference/go/openai/v1'
    case 'cloudflare':
      return CLOUDFLARE_AI_URL_TEMPLATE
    case 'fal':
      return 'https://queue.fal.run'
    case 'kie':
      return 'https://api.kie.ai'
    case 'replicate':
      return 'https://api.replicate.com/v1'
    case 'seeapi':
      return 'https://api.seeapi.com/v1'
    case 'openai':
      return 'https://api.openai.com/v1'
  }
  return 'https://api.openai.com/v1'
}

const isBuiltInOfficialBaseURL = (rawUrl?: string): boolean => {
  const u = (rawUrl || '').trim().replace(/\/+$/, '').toLowerCase()
  if (!u) return true
  return (
    u === 'https://api.deepseek.com/v1' ||
    u === 'https://api.anthropic.com' ||
    u === 'https://api.openai.com/v1' ||
    u === 'https://generativelanguage.googleapis.com' ||
    isOfficialVertexHostURL(u)
  )
}

const isKnownOpenAIPresetBaseURL = (rawUrl?: string): boolean => {
  const u = (rawUrl || '').trim().replace(/\/+$/, '').toLowerCase()
  return (
    u === 'https://api.deepseek.com/v1' ||
    u === 'https://ark.cn-beijing.volces.com/api/v3' ||
    u === 'https://ark.cn-beijing.volces.com/api/coding/v3' ||
    u === 'https://ark.cn-beijing.volces.com/api/plan/v3' ||
    u === 'https://ai-gateway.kilo.ai/api/v1' ||
    u === 'https://api.kilo.ai/api/gateway' ||
    u === 'https://apihub.agnes-ai.com/v1' ||
    u === 'https://openrouter.ai/api/v1' ||
    u === 'https://api.groq.com/openai/v1' ||
    u === 'https://api.mistral.ai/v1' ||
    u === 'https://integrate.api.nvidia.com/v1' ||
    hasUnfilledCloudflareAccountID(rawUrl)
  )
}

const resolveVolcenginePlanMode = (rawUrl?: string): 'payg' | 'coding' | 'agent' => {
  const lower = (rawUrl || '').trim().toLowerCase().replace(/\/+$/, '')
  if (lower.includes('/api/coding')) return 'coding'
  if (lower.includes('/api/plan')) return 'agent'
  return 'payg'
}

const buildVolcenginePlanBaseURL = (currentBaseURL: string, plan: 'payg' | 'coding' | 'agent', protocolType: string): string => {
  let origin = 'https://ark.cn-beijing.volces.com'
  try {
    const parsed = new URL(currentBaseURL.trim())
    if (parsed.hostname.toLowerCase().endsWith('.volces.com') || parsed.hostname.toLowerCase().endsWith('.bytepluses.com')) {
      origin = `${parsed.protocol}//${parsed.host}`
    }
  } catch {
    // keep default Beijing Ark origin
  }
  const isAnth = protocolType.trim().toLowerCase().startsWith('anthropic')
  if (plan === 'coding') return isAnth ? `${origin}/api/coding` : `${origin}/api/coding/v3`
  if (plan === 'agent') return isAnth ? `${origin}/api/plan` : `${origin}/api/plan/v3`
  return isAnth ? `${origin}/api/compatible` : `${origin}/api/v3`
}

const resolveBaseURLOnProtocolChange = (
  nextType: string,
  currentBaseURL: string,
  location?: string
): string => {
  const trimmed = currentBaseURL.trim()
  const lower = trimmed.toLowerCase()

  if (lower.includes('.volces.com') || lower.includes('.bytepluses.com')) {
    return buildVolcenginePlanBaseURL(trimmed, resolveVolcenginePlanMode(trimmed), nextType)
  }

  if (nextType === 'anthropic' && lower.includes('opencode.ai/inference/go/openai/v1')) {
    return trimmed.replace(/opencode\.ai\/inference\/go\/openai\/v1/i, 'opencode.ai/inference/go/anthropic/v1')
  }
  if (
    (nextType === 'openai_chat' || nextType === 'openai_responses' || nextType === 'openai_compatible') &&
    lower.includes('opencode.ai/inference/go/anthropic/v1')
  ) {
    return trimmed.replace(/opencode\.ai\/inference\/go\/anthropic\/v1/i, 'opencode.ai/inference/go/openai/v1')
  }

  if (nextType === 'google_ai_studio') {
    if (isBuiltInOfficialBaseURL(trimmed) || isKnownOpenAIPresetBaseURL(trimmed)) {
      return 'https://generativelanguage.googleapis.com'
    }
    return currentBaseURL
  }
  if (nextType === 'gcp_vertex_ai') {
    if (isBuiltInOfficialBaseURL(trimmed) || isKnownOpenAIPresetBaseURL(trimmed)) {
      return isOfficialVertexHostURL(trimmed) ? vertexHostForLocation(location) : ''
    }
    return currentBaseURL
  }
  if (nextType === 'anthropic') {
    if (isBuiltInOfficialBaseURL(trimmed)) {
      return 'https://api.anthropic.com'
    }
    return currentBaseURL
  }
  if (nextType === 'fal') {
    if (!trimmed || isBuiltInOfficialBaseURL(trimmed) || isKnownOpenAIPresetBaseURL(trimmed) || lower.includes('api.kie.ai') || lower.includes('api.replicate.com') || lower.includes('api.seeapi.com')) {
      return 'https://queue.fal.run'
    }
    return currentBaseURL
  }
  if (nextType === 'kie') {
    if (!trimmed || isBuiltInOfficialBaseURL(trimmed) || isKnownOpenAIPresetBaseURL(trimmed) || lower.includes('fal.run') || lower.includes('api.replicate.com') || lower.includes('api.seeapi.com')) {
      return 'https://api.kie.ai'
    }
    return currentBaseURL
  }
  if (nextType === 'replicate') {
    if (!trimmed || isBuiltInOfficialBaseURL(trimmed) || isKnownOpenAIPresetBaseURL(trimmed) || lower.includes('fal.run') || lower.includes('api.kie.ai') || lower.includes('api.seeapi.com')) {
      return 'https://api.replicate.com/v1'
    }
    return currentBaseURL
  }
  if (nextType === 'seeapi') {
    if (!trimmed || isBuiltInOfficialBaseURL(trimmed) || isKnownOpenAIPresetBaseURL(trimmed) || lower.includes('fal.run') || lower.includes('api.kie.ai') || lower.includes('api.replicate.com')) {
      return 'https://api.seeapi.com/v1'
    }
    return currentBaseURL
  }
  if (nextType === 'openai_chat' || nextType === 'openai_responses' || nextType === 'openai_compatible') {
    if (
      lower.replace(/\/+$/, '') === 'https://api.anthropic.com' ||
      lower.replace(/\/+$/, '') === 'https://generativelanguage.googleapis.com' ||
      lower.replace(/\/+$/, '') === 'https://queue.fal.run' ||
      lower.replace(/\/+$/, '') === 'https://api.kie.ai' ||
      lower.replace(/\/+$/, '') === 'https://api.replicate.com/v1' ||
      lower.replace(/\/+$/, '') === 'https://api.seeapi.com/v1' ||
      isOfficialVertexHostURL(trimmed)
    ) {
      return 'https://api.openai.com/v1'
    }
    return currentBaseURL
  }
  return currentBaseURL
}

const resolveApiKeyPlaceholder = (opts: {
  type?: string
  baseURL?: string
  preset?: ProviderPresetId | null
}): string => {
  const u = (opts.baseURL || '').trim().toLowerCase()
  const preset = resolveEffectivePreset(opts)
  if (preset === 'opencode' || preset === 'opencode_go' || u.includes('opencode.ai')) return 'oc_sk_...'
  if (preset === 'aistudio' || u.includes('generativelanguage.googleapis.com')) return 'AIza...'
  if (preset === 'vertex' || u.includes('aiplatform.googleapis.com')) return 'AQ....'
  if (preset === 'anthropic' || u.includes('anthropic.com')) return 'sk-ant-...'
  if (preset === 'openrouter' || u.includes('openrouter.ai')) return 'sk-or-...'
  if (preset === 'groq' || u.includes('groq.com')) return 'gsk_...'
  if (preset === 'volcengine' || u.includes('volces.com') || u.includes('bytepluses.com')) {
    return 'xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx'
  }
  if (preset === 'kilocode' || u.includes('kilo.ai') || u.includes('kilocode.ai')) return 'Kilo API key...'
  if (preset === 'agnes' || u.includes('agnes-ai.com')) return 'sk-...'
  if (preset === 'mistral' || u.includes('mistral.ai')) return 'Mistral API key...'
  if (preset === 'nvidia' || u.includes('nvidia.com')) return 'nvapi-...'
  if (preset === 'cloudflare' || u.includes('cloudflare.com')) return 'cf_...'
  if (preset === 'fal' || u.includes('fal.run') || u.includes('fal.ai')) return 'key_id:key_secret'
  if (preset === 'kie' || u.includes('kie.ai')) return 'kie_...'
  if (preset === 'replicate' || u.includes('replicate.com')) return 'r8_...'
  if (preset === 'seeapi' || u.includes('seeapi.com')) return 'sk_...'
  return 'sk-...'
}

const resolveModelsPlaceholder = (opts: {
  type?: string
  baseURL?: string
  preset?: ProviderPresetId | null
}): string => {
  const preset = resolveEffectivePreset(opts)
  switch (preset) {
    case 'deepseek':
      return 'deepseek-chat, deepseek-reasoner'
    case 'anthropic':
      return 'claude-sonnet-4-6, claude-opus-4-6'
    case 'openai':
      return 'gpt-5.4, gpt-5.3-codex, gpt-5.4-mini'
    case 'volcengine':
      return (opts.baseURL || '').toLowerCase().includes('/api/coding')
        ? 'ark-code-latest, doubao-seed-2-0-pro-260215, deepseek-v4-1-flash-260115'
        : 'doubao-seed-2-0-pro-260215, deepseek-v4-1-flash-260115'
    case 'kilocode':
      return 'kilo-auto/efficient, kilo-auto/free, anthropic/claude-sonnet-4.6'
    case 'agnes':
      return 'agnes-3.0-flash, agnes-2.5-flash, agnes-video-3.0-preview'
    case 'openrouter':
      return 'openai/gpt-4o-mini, anthropic/claude-sonnet-4'
    case 'groq':
      return 'llama-3.3-70b-versatile, openai/gpt-oss-120b'
    case 'mistral':
      return 'mistral-large-latest, mistral-small-latest, codestral-latest'
    case 'opencode':
    case 'opencode_go':
      return 'big-pickle, minimax-m2.5-free'
    case 'aistudio':
    case 'vertex':
      return 'gemini-2.5-flash, gemini-2.5-pro'
    case 'nvidia':
      return 'meta/llama-3.3-70b-instruct, deepseek-ai/deepseek-r1'
    case 'cloudflare':
      return '@cf/meta/llama-3.3-70b-instruct-fp8-fast, @cf/openai/gpt-oss-120b'
    case 'fal':
      return 'fal-ai/flux/dev, fal-ai/kling-video/v2.1/standard/image-to-video'
    case 'kie':
      return 'kling-v2, veo-3-fast, suno-v4_5'
    case 'replicate':
      return 'black-forest-labs/flux-schnell, kwaivgi/kling-v2'
    case 'seeapi':
      return 'nano-banana-3, happywan, seedance-2.5'
    default:
      if (isVertexProviderType(opts.type) || isAiStudioProviderType(opts.type)) {
        return 'gemini-2.5-flash, gemini-2.5-pro'
      }
      if ((opts.type || '').toLowerCase().startsWith('anthropic')) {
        return 'claude-sonnet-4-6, claude-opus-4-6'
      }
      return 'gpt-4o-mini, deepseek-chat'
  }
}

interface ProviderItem {
  id: string
  label?: string
  name: string
  type: string
  source?: string
  rawType?: string
  isGcp?: boolean
  isAiStudio?: boolean
  enabled?: boolean
  status: 'normal' | 'error' | 'untested'
  modelsCount: number
  totalModelsCount: number
  verifiedModelsCount: number
  enabledChatCount: number
  verifiedChatCount: number
  lastTested: string
  lastError?: string
  icon: React.ReactNode
  projectId?: string
  authMethod?: string
  authType?: 'api_key' | 'credentials_json'
  hasCredentials?: boolean
  missingApiKey?: boolean
  getApiKeyUrl?: string
  providerGuideUrl?: string
  location?: string
  apiUrl?: string
}

interface ProvidersPageProps {
  initialSelectedId?: string | null
  onInitialSelectionConsumed?: () => void
  openAddNonce?: number
  onAddNonceConsumed?: () => void
  openEditNonce?: number
  onEditNonceConsumed?: () => void
  onNavigateTab?: (tab: string, extra?: any) => void
  cloudSession?: CloudSession | null
  onOpenCloudImport?: (mode: 'vault' | 'catalog', options?: OpenCloudImportOptions) => void
  cloudHintCue?: CloudHintCue | null
  onDismissCloudHint?: () => void
  cloudRefreshNonce?: number
  cloudScopeKey?: string
  autoVerifyingIds?: string[]
  onConfigSaved?: () => Promise<void> | void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

export const ProvidersPage: React.FC<ProvidersPageProps> = ({
  initialSelectedId,
  onInitialSelectionConsumed,
  openAddNonce,
  onAddNonceConsumed,
  openEditNonce,
  onEditNonceConsumed,
  onNavigateTab,
  cloudSession,
  onOpenCloudImport,
  cloudHintCue,
  onDismissCloudHint,
  cloudRefreshNonce,
  cloudScopeKey,
  autoVerifyingIds,
  onConfigSaved,
  onNotify,
}) => {
  const { t } = useTranslation()
  const autoVerifyingSet = useMemo(
    () => new Set((autoVerifyingIds || []).map((id) => id.toLowerCase())),
    [autoVerifyingIds]
  )
  const [selectedId, setSelectedId] = useState<string>(initialSelectedId || '')
  const lastRow = useRef<HTMLElement | null>(null)
  const lastRowWasKeyboard = useRef(false)
  const selectedIdRef = useRef<string>(selectedId)
  selectedIdRef.current = selectedId
  const [logResponse, setLogResponse] = useState<{ id: string; items: LogItem[]; failed?: boolean } | null>(null)
  const [loadingConfig, setLoadingConfig] = useState(true)
  const [configLoadError, setConfigLoadError] = useState<string | null>(null)

  useEffect(() => {
    if (initialSelectedId) {
      setSelectedId(initialSelectedId)
      setTestResult('')
      // One-shot navigation intent: clear it in App so returning to this
      // page via the sidebar does not reopen the drawer. Internal
      // selectedId keeps the drawer open for this visit.
      onInitialSelectionConsumed?.()
    }
  }, [initialSelectedId, onInitialSelectionConsumed])

  const batchBusyRef = useRef(false)

  useEffect(() => {
    if (!cloudRefreshNonce || batchBusyRef.current) return
    void loadConfigData()
  }, [cloudRefreshNonce])

  const [cloudImportMenuOpen, setCloudImportMenuOpen] = useState(false)
  const cloudImportMenuRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!cloudImportMenuOpen) return
    const onPointerDown = (e: PointerEvent) => {
      if (!cloudImportMenuRef.current?.contains(e.target as Node)) {
        setCloudImportMenuOpen(false)
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setCloudImportMenuOpen(false)
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [cloudImportMenuOpen])
  const [activeTab, setActiveTab] = useState<'overview' | 'logs'>('overview')
  const [connectionTests, setConnectionTests] = useState<Record<string, { busy?: boolean; message: string; ok?: boolean }>>({})
  const [openMenuId, setOpenMenuId] = useState<string | null>(null)
  const [menuPos, setMenuPos] = useState<{ top?: number; bottom?: number; right: number }>({ right: 16 })
  const menuTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const menuRef = useRef<HTMLDivElement | null>(null)
  const [copiedId, setCopiedId] = useState<string | null>(null)

  const [isAddModalOpen, setIsAddModalOpen] = useState(false)
  const [isInlineEditing, setIsInlineEditing] = useState(false)
  const inlineEditProviderRef = useRef<string>('')
  const inlineApiKeyInputRef = useRef<HTMLInputElement | null>(null)
  const discardActionRef = useRef<'add_modal' | 'inline_edit' | 'close_drawer'>('add_modal')
  const [modalMode, setModalMode] = useState<'add' | 'edit'>('add')
  const [isSaving, setIsSaving] = useState(false)
  const [showKey, setShowKey] = useState(false)
  const [copiedModalKey, setCopiedModalKey] = useState(false)
  const [toastMsg, setToastMsg] = useState<{ text: string; type: 'success' | 'error' | 'info' } | null>(null)
  const toastTimerRef = useRef<number | null>(null)
  const showToast = useCallback((text: string, type: 'success' | 'error' | 'info' = 'success') => {
    if (onNotify && !isAddModalOpen && !isInlineEditing) {
      onNotify(text, type)
      return
    }
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
    }
    setToastMsg({ text, type })
    toastTimerRef.current = window.setTimeout(() => {
      setToastMsg(null)
      toastTimerRef.current = null
    }, 3500)
  }, [onNotify, isAddModalOpen, isInlineEditing])
  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current)
      }
    }
  }, [])
  const [isFetchingModels, setIsFetchingModels] = useState(false)

  const [selectedPreset, setSelectedPreset] = useState<ProviderPresetId | null>('deepseek')
  const [showEndpointConfig, setShowEndpointConfig] = useState(false)
  const [formName, setFormName] = useState('')
  const [formLabel, setFormLabel] = useState('')
  const [formType, setFormType] = useState('openai_chat')
  const [formAuthType, setFormAuthType] = useState<'api_key' | 'credentials_json'>('api_key')
  const [formBaseURL, setFormBaseURL] = useState('https://api.deepseek.com/v1')
  const [formApiKey, setFormApiKey] = useState('')
  const [formCredentialsJSON, setFormCredentialsJSON] = useState('')
  const [formProjectID, setFormProjectID] = useState('')
  const [formLocation, setFormLocation] = useState('')
  const [formModels, setFormModels] = useState('')
  const [formEnabled, setFormEnabled] = useState(true)
  const [isRevealingCreds, setIsRevealingCreds] = useState(false)
  const [isVerifyingAuth, setIsVerifyingAuth] = useState(false)
  const [verifiedAuth, setVerifiedAuth] = useState<{ fingerprint: string; kind: 'healthy' | 'quota_limited' } | null>(null)
  const [saveAuthFailure, setSaveAuthFailure] = useState<{ kind: 'auth' | 'transient'; error: string } | null>(null)
  const initialEditAuthRef = useRef<{
    type: string
    authType: 'api_key' | 'credentials_json'
    baseUrl: string
    apiKey: string
    credentialsJson: string
    projectId: string
    location: string
  } | null>(null)
  const authVerifyAbortRef = useRef<AbortController | null>(null)
  const [localGcpAdc, setLocalGcpAdc] = useState<{
    found: boolean
    type?: string
    project_id?: string
    client_email?: string
    display_path?: string
  } | null>(null)
  const [isImportingLocalAdc, setIsImportingLocalAdc] = useState(false)
  const credentialsFileInputRef = useRef<HTMLInputElement | null>(null)
  const secretFetchSeqRef = useRef<number>(0)
  const cardBatchRunRef = useRef<number>(0)
  const cardBatchAbortRef = useRef<AbortController | null>(null)
  const modalBatchRunRef = useRef<number>(0)
  const modalBatchAbortRef = useRef<AbortController | null>(null)

  const cancelCardBatchProbe = useCallback(() => {
    cardBatchRunRef.current += 1
    cardBatchAbortRef.current?.abort()
    cardBatchAbortRef.current = null
    setCardBatchTesting(false)
    setCardBatchProgress(null)
    setCardModelStatus((prev) => {
      let changed = false
      const next = { ...prev }
      Object.keys(next).forEach((m) => {
        if (next[m]?.status === 'testing') {
          changed = true
          next[m] = { ...next[m], status: 'idle' }
        }
      })
      return changed ? next : prev
    })
  }, [])

  const cancelModalBatchProbe = useCallback(() => {
    modalBatchRunRef.current += 1
    modalBatchAbortRef.current?.abort()
    modalBatchAbortRef.current = null
    authVerifyAbortRef.current?.abort()
    authVerifyAbortRef.current = null
    setIsBatchTesting(false)
    setIsVerifyingAuth(false)
    setModalBatchProgress(null)
    setModelPills((prev) =>
      prev.some((p) => p.status === 'testing')
        ? prev.map((p) => (p.status === 'testing' ? { ...p, status: 'idle' } : p))
        : prev
    )
  }, [])

  const currentAuthFingerprint = useMemo(
    () =>
      JSON.stringify([
        formType,
        formAuthType,
        formBaseURL.trim(),
        formApiKey.trim(),
        formCredentialsJSON.trim(),
        formProjectID.trim(),
        formLocation.trim(),
      ]),
    [formType, formAuthType, formBaseURL, formApiKey, formCredentialsJSON, formProjectID, formLocation]
  )
  const currentVerifiedAuthKind =
    verifiedAuth && verifiedAuth.fingerprint === currentAuthFingerprint ? verifiedAuth.kind : null
  const isCurrentAuthVerified = currentVerifiedAuthKind !== null

  const markAuthVerified = useCallback((fingerprint: string, kind: 'healthy' | 'quota_limited') => {
    setVerifiedAuth((prev) => {
      if (prev && prev.fingerprint === fingerprint && prev.kind === 'healthy') {
        return prev
      }
      return { fingerprint, kind }
    })
    setSaveAuthFailure(null)
  }, [])

  const isFormActive = isAddModalOpen || isInlineEditing
  const prevAuthFingerprintRef = useRef<string>('')
  useEffect(() => {
    setSaveAuthFailure(null)
    if (!isFormActive) {
      prevAuthFingerprintRef.current = ''
      return
    }
    if (prevAuthFingerprintRef.current && prevAuthFingerprintRef.current !== currentAuthFingerprint) {
      setVerifiedAuth((prev) => (prev && prev.fingerprint === currentAuthFingerprint ? prev : null))
      if (isAddModalOpen) {
        setModelPills((prev) =>
          prev.some((p) => p.status !== 'idle' || p.probedInSession || p.error || p.latency !== undefined)
            ? prev.map((p) => ({
              ...p,
              status: 'idle',
              latency: undefined,
              error: undefined,
              probedInSession: false,
              probedAuthFingerprint: undefined,
            }))
            : prev
        )
        setModalBatchProgress(null)
        setModalSelectorResetNonce((n) => n + 1)
      }
    }
    prevAuthFingerprintRef.current = currentAuthFingerprint
  }, [isFormActive, isAddModalOpen, currentAuthFingerprint])

  const [confirmDiscard, setConfirmDiscard] = useState(false)
  const [focusApiKeyOnEdit, setFocusApiKeyOnEdit] = useState(false)
  const [newModelInput, setNewModelInput] = useState('')
  const draftValues = JSON.stringify([formName, formLabel, formType, formAuthType, formBaseURL,
    formApiKey, formCredentialsJSON, formProjectID, formLocation, formModels, newModelInput, formEnabled])
  const originalDraft = useRef('')
  React.useLayoutEffect(() => {
    if (!isFormActive) { originalDraft.current = ''; return }
    if (!originalDraft.current) originalDraft.current = draftValues
  }, [isFormActive, draftValues])

  useEffect(() => {
    if (!isInlineEditing || !focusApiKeyOnEdit) return
    const raf = requestAnimationFrame(() => {
      inlineApiKeyInputRef.current?.focus()
    })
    return () => cancelAnimationFrame(raf)
  }, [isInlineEditing, focusApiKeyOnEdit, selectedId])

  const closeInlineEdit = useCallback(() => {
    secretFetchSeqRef.current++
    inlineEditProviderRef.current = ''
    setConfirmDiscard(false)
    setFocusApiKeyOnEdit(false)
    setSaveAuthFailure(null)
    setVerifiedAuth(null)
    initialEditAuthRef.current = null
    cancelModalBatchProbe()
    setIsInlineEditing(false)
  }, [cancelModalBatchProbe])

  const closeAddModal = useCallback(() => {
    secretFetchSeqRef.current++
    setConfirmDiscard(false)
    setFocusApiKeyOnEdit(false)
    setSaveAuthFailure(null)
    setVerifiedAuth(null)
    initialEditAuthRef.current = null
    cancelModalBatchProbe()
    setModalSelectorResetNonce((n) => n + 1)
    setIsAddModalOpen(false)
  }, [cancelModalBatchProbe])

  useEffect(() => {
    return () => {
      cancelCardBatchProbe()
      cancelModalBatchProbe()
    }
  }, [cancelCardBatchProbe, cancelModalBatchProbe])

  const lastObservedCloudScopeRef = useRef<string | null>(null)
  useEffect(() => {
    if (!cloudScopeKey) return
    if (lastObservedCloudScopeRef.current === null) {
      lastObservedCloudScopeRef.current = cloudScopeKey
      return
    }
    if (lastObservedCloudScopeRef.current === cloudScopeKey) return
    lastObservedCloudScopeRef.current = cloudScopeKey
    cancelCardBatchProbe()
    cancelModalBatchProbe()
    closeInlineEdit()
    closeAddModal()
    setFormApiKey('')
    setFormCredentialsJSON('')
    setSelectedId('')
    setCheckedProviderIds([])
    setTestResult('')
    setOpenMenuId(null)
    batchBusyRef.current = false
    void loadConfigData(false)
  }, [cloudScopeKey, cancelCardBatchProbe, cancelModalBatchProbe, closeInlineEdit, closeAddModal])

  interface ModelPill {
    name: string
    status: 'idle' | 'testing' | 'success' | 'error' | 'skipped'
    latency?: number
    error?: string
    selected?: boolean
    probedInSession?: boolean
    probedAuthFingerprint?: string
  }

  const isPillSelected = (p: ModelPill): boolean => p.selected !== false

  const MODELS_REFETCH_TTL_SEC = 7 * 24 * 60 * 60

  const [modelPills, setModelPills] = useState<ModelPill[]>([])
  const [formModelsFetchedAt, setFormModelsFetchedAt] = useState<number | undefined>(undefined)
  const [modalSelectorResetNonce, setModalSelectorResetNonce] = useState(0)
  const [modelViewMode, setModelViewMode] = useState<'pills' | 'text'>('pills')
  const [isBatchTesting, setIsBatchTesting] = useState(false)

  const selectedModelPills = useMemo(() => modelPills.filter(isPillSelected), [modelPills])
  const selectedTestedAllUnavailable = useMemo(() => {
    if (modelViewMode !== 'pills' || newModelInput.trim() || selectedModelPills.length === 0) return false
    const tested = selectedModelPills.filter((p) => p.status === 'success' || p.status === 'error')
    if (tested.length > 0 && tested.every((p) => p.status === 'error')) {
      return !selectedModelPills.some((p) => p.status === 'success')
    }
    const chatPills = selectedModelPills.filter((p) => getModelCategoryInfo(p.name).isChat)
    if (chatPills.length > 0 && chatPills.every((p) => p.status === 'error')) {
      return true
    }
    return false
  }, [modelViewMode, newModelInput, selectedModelPills])
  const canEnableProvider = !selectedTestedAllUnavailable
  const effectiveFormEnabled = canEnableProvider && formEnabled

  const modalSelectorItems: ModelSelectorItem[] = useMemo(
    () =>
      modelPills.map((p) => ({
        name: p.name,
        status: p.status,
        enabled: isPillSelected(p),
        latency: p.latency,
        error: p.error,
      })),
    [modelPills]
  )

  const updateModalSelection = (nextPills: ModelPill[]) => {
    setModelPills(nextPills)
    setModalBatchProgress(null)
    setFormModels(nextPills.filter(isPillSelected).map((p) => p.name).join(', '))
  }

  const handleTogglePillSelected = (name: string) => {
    if (isBatchTesting) return
    const next = modelPills.map((p) =>
      p.name === name ? { ...p, selected: !isPillSelected(p) } : p
    )
    updateModalSelection(next)
  }

  const handleModalBatchToggle = (mode: ModelBatchToggleMode, visibleModelNames: string[]) => {
    if (isBatchTesting || modelPills.length === 0) return
    const visibleSet = new Set(visibleModelNames)
    const next = modelPills.map((p) => {
      let nextSelected = isPillSelected(p)
      if (mode === 'only_filtered') {
        nextSelected = visibleSet.has(p.name)
      } else if (mode === 'only_free') {
        nextSelected = isFreeModelId(p.name)
      } else if (mode === 'only_paid') {
        nextSelected = !isFreeModelId(p.name)
      } else if (mode === 'enable_filtered') {
        if (visibleSet.has(p.name)) nextSelected = true
      } else if (mode === 'disable_filtered') {
        if (visibleSet.has(p.name)) nextSelected = false
      } else if (mode === 'enable_all') {
        nextSelected = true
      } else if (mode === 'disable_all') {
        nextSelected = false
      }
      return nextSelected !== isPillSelected(p) ? { ...p, selected: nextSelected } : p
    })
    updateModalSelection(next)
  }

  const handleDisableFailedModalPills = () => {
    if (isBatchTesting) return
    const next = modelPills.map((p) =>
      p.status === 'error' && getModelCategoryInfo(p.name).isChat ? { ...p, selected: false } : p
    )
    updateModalSelection(next)
  }

  const handleRemoveModalPill = (name: string) => {
    if (isBatchTesting) return
    if (modelPills.length <= 1) {
      showToast(t('providers.toast_keep_at_least_one_model'), 'info')
      return
    }
    const next = modelPills.filter((p) => p.name !== name)
    updateModalSelection(next)
  }

  const requestCloseEditor = () => {
    if (isSaving || isBatchTesting || isVerifyingAuth) return
    if (draftValues !== originalDraft.current) {
      discardActionRef.current = 'add_modal'
      setConfirmDiscard(true)
    } else {
      closeAddModal()
    }
  }

  const requestCloseInlineEdit = () => {
    if (isSaving || isVerifyingAuth) return
    if (isInlineEditing && draftValues !== originalDraft.current) {
      discardActionRef.current = 'inline_edit'
      setConfirmDiscard(true)
    } else {
      closeInlineEdit()
    }
  }
  const [rawConfig, setRawConfig] = useState<GatewayConfig | null>(null)
  const [liveProviderHealth, setLiveProviderHealth] = useState<Record<string, ProviderHealth>>({})
  const [modelScores, setModelScores] = useState<Record<string, ModelScoreEntry>>({})
  const queriedScoreIdsRef = useRef<Set<string>>(new Set())
  const [frozenProviders, setFrozenProviders] = useState<FrozenProviderStatus[]>([])
  const [unfreezingProvider, setUnfreezingProvider] = useState<string | null>(null)
  const cardDirtyEnabledRef = useRef<{ provider: string; overrides: Record<string, boolean> }>({
    provider: '',
    overrides: {},
  })

  const [cardModelStatus, setCardModelStatus] = useState<
    Record<
      string,
      {
        status: 'idle' | 'testing' | 'success' | 'error' | 'skipped'
        latency?: number
        error?: string
        enabled: boolean
      }
    >
  >({})
  const [sourceFilter, setSourceFilter] = useState<'all' | 'local' | 'cloud'>('all')
  const [availabilityFilter, setAvailabilityFilter] = useState<'all' | 'available' | 'unavailable' | 'needs_retry'>('available')
  const pendingCardBatchRef = useRef<string>('')
  const [pendingBatchStart, setPendingBatchStart] = useState<{ provider: string; models: string[] } | null>(null)
  const [checkedProviderIds, setCheckedProviderIds] = useState<string[]>([])
  const [bulkTesting, setBulkTesting] = useState(false)
  const [bulkProgress, setBulkProgress] = useState<{ done: number; total: number; ok: number; fail: number } | null>(null)
  const [rowTestResults, setRowTestResults] = useState<
    Record<string, { status: 'testing' | 'ok' | 'fail'; latencyMs?: number; error?: string }>
  >({})
  const clearRowTestResult = useCallback((providerId: string) => {
    setRowTestResults((prev) => {
      if (!(providerId in prev)) return prev
      const next = { ...prev }
      delete next[providerId]
      return next
    })
  }, [])
  const bulkAbortRef = useRef(false)
  const [cardBatchTesting, setCardBatchTesting] = useState(false)
  const cardFetchSequence = useRef(0)
  const cardFetchedExtraModelsRef = useRef<{ provider: string; models: string[] }>({ provider: '', models: [] })
  const cardRemovedModelsRef = useRef<{ provider: string; models: Set<string> }>({ provider: '', models: new Set() })
  const cardHydratedProviderRef = useRef<string>('')
  const [cardNewModelInput, setCardNewModelInput] = useState('')
  const [cardFetching, setCardFetching] = useState(false)
  const [cardSaving, setCardSaving] = useState(false)
  const [cardHasUnsavedChanges, setCardHasUnsavedChanges] = useState(false)
  const [cardDirtySeq, setCardDirtySeq] = useState(0)
  const cardDirtySeqRef = useRef(0)
  const cardLastAutoSaveSeqRef = useRef(0)
  const [cardAutoSaveStatus, setCardAutoSaveStatus] = useState<'idle' | 'saving' | 'saved' | 'blocked_empty' | 'error'>('idle')
  const cardAutoSaveTimerRef = useRef<number | null>(null)
  const cardAutoSaveFadeRef = useRef<number | null>(null)
  const markCardDirty = useCallback(() => {
    const nextSeq = cardDirtySeqRef.current + 1
    cardDirtySeqRef.current = nextSeq
    setCardDirtySeq(nextSeq)
    setCardHasUnsavedChanges(true)
  }, [])
  const resetCardDirty = useCallback(() => {
    cardDirtySeqRef.current = 0
    cardLastAutoSaveSeqRef.current = 0
    setCardDirtySeq(0)
    setCardHasUnsavedChanges(false)
  }, [])
  batchBusyRef.current = cardBatchTesting || bulkTesting || isBatchTesting || isVerifyingAuth
  const [cardBatchProgress, setCardBatchProgress] = useState<ModelBatchProgress | null>(null)
  const [modalBatchProgress, setModalBatchProgress] = useState<ModelBatchProgress | null>(null)

  const cardSelectorItems: ModelSelectorItem[] = useMemo(
    () =>
      Object.entries(cardModelStatus).map(([name, item]) => ({
        name,
        status: item.status,
        enabled: item.enabled,
        latency: item.latency,
        error: item.error,
      })),
    [cardModelStatus]
  )

  // Abort stale batch probe and reset provider-scoped refs on provider change.
  useEffect(() => {
    cancelCardBatchProbe()
    if (inlineEditProviderRef.current !== selectedId) {
      closeInlineEdit()
    }
    resetCardDirty()
    setCardNewModelInput('')
    cardFetchSequence.current++
    cardFetchedExtraModelsRef.current = { provider: '', models: [] }
    cardRemovedModelsRef.current = { provider: selectedId, models: new Set() }
    cardDirtyEnabledRef.current = { provider: selectedId, overrides: {} }
    cardHydratedProviderRef.current = ''
    setCardFetching(false)
  }, [selectedId, cancelCardBatchProbe, closeInlineEdit, resetCardDirty])

  useEffect(() => {
    if (!rawConfig) return
    const validNames = new Set((rawConfig.providers || []).map((item) => item.name))
    setCheckedProviderIds((prev) => {
      const next = prev.filter((id) => validNames.has(id))
      return next.length === prev.length ? prev : next
    })
    if (selectedId && !validNames.has(selectedId)) {
      setSelectedId('')
      setTestResult('')
      return
    }
    const prov = rawConfig?.providers?.find((item) => item.name === selectedId)
    if (prov && prov.models) {
      const extraModels =
        cardFetchedExtraModelsRef.current.provider === prov.name
          ? cardFetchedExtraModelsRef.current.models
          : []
      const removedModels =
        cardRemovedModelsRef.current.provider === prov.name
          ? cardRemovedModelsRef.current.models
          : new Set<string>()
      const dirtyOverrides =
        cardDirtyEnabledRef.current.provider === prov.name
          ? cardDirtyEnabledRef.current.overrides
          : {}
      const mergedList = Array.from(new Set([...prov.models, ...extraModels])).filter(
        (m) => !removedModels.has(m)
      )
      const isSameProviderRefresh = cardHydratedProviderRef.current === prov.name
      cardHydratedProviderRef.current = prov.name
      setCardModelStatus((prev) => {
        const next: Record<
          string,
          {
            status: 'idle' | 'testing' | 'success' | 'error' | 'skipped'
            latency?: number
            error?: string
            enabled: boolean
          }
        > = {}
        mergedList.forEach((m) => {
          const saved = prov.model_status?.[m]
          const prevItem = isSameProviderRefresh ? prev[m] : undefined
          const hasDirty = Object.prototype.hasOwnProperty.call(dirtyOverrides, m)
          const isMultimodal = getModelCategoryInfo(m).isSupportedMultimodal
          const isLegacyDisabled = Boolean(!isMultimodal && saved && !saved.available && !saved.error && !saved.disabled)
          const isCloudDeprecated = Boolean(saved && !saved.available && saved.error?.startsWith('cloud_deprecated:'))
          let restoredStatus: 'idle' | 'testing' | 'success' | 'error' | 'skipped' = saved
            ? saved.available
              ? (saved.latency_ms && saved.latency_ms > 0) || (saved.updated_at && saved.updated_at > 0)
                ? 'success'
                : 'idle'
              : saved.error
                ? 'error'
                : 'idle'
            : 'idle'
          let restoredError = saved?.error
          if (prevItem?.status === 'testing') {
            restoredStatus = 'testing'
            restoredError = prevItem.error
          } else if (prevItem?.status === 'skipped' && restoredStatus === 'idle') {
            restoredStatus = 'skipped'
            restoredError = prevItem.error
          } else if (prevItem?.status === 'error' && !saved) {
            restoredStatus = 'error'
            restoredError = prevItem.error
          }
          const restoredEnabled = hasDirty
            ? dirtyOverrides[m]
            : saved !== undefined
              ? !saved.disabled && !isLegacyDisabled && !isCloudDeprecated
              : isDefaultEnabledModel(m)
          next[m] = {
            status: restoredStatus,
            latency: saved?.latency_ms,
            error: restoredError,
            enabled: restoredEnabled,
          }
        })
        return next
      })
      if (pendingCardBatchRef.current === prov.name && mergedList.length > 0) {
        pendingCardBatchRef.current = ''
        setPendingBatchStart({ provider: prov.name, models: mergedList })
      }
    } else {
      cardHydratedProviderRef.current = ''
      setCardModelStatus({})
    }
  }, [selectedId, rawConfig])

  const applyLocalModelProbeStatuses = useCallback(
    (
      providerName: string,
      updates: Record<string, { available: boolean; latencyMs?: number; error?: string; updatedAt?: number }>
    ) => {
      const entries = Object.entries(updates)
      if (!providerName || entries.length === 0) return
      const fallbackTs = Math.floor(Date.now() / 1000)
      setRawConfig((prev) => {
        if (!prev?.providers) return prev
        let changed = false
        const providers = prev.providers.map((p) => {
          if (p.name !== providerName) return p
          changed = true
          const nextMap = { ...(p.model_status || {}) }
          entries.forEach(([modelName, next]) => {
            const prevStatus = nextMap[modelName]
            nextMap[modelName] = {
              ...prevStatus,
              available: next.available,
              latency_ms: next.latencyMs,
              error: next.error || '',
              updated_at: next.updatedAt && next.updatedAt > 0 ? next.updatedAt : fallbackTs,
            }
          })
          return {
            ...p,
            model_status: nextMap,
          }
        })
        return changed ? { ...prev, providers } : prev
      })
    },
    []
  )

  const applyLocalProviderDisabled = useCallback((providerName: string) => {
    if (!providerName) return
    const targetLower = providerName.toLowerCase()
    setRawConfig((prev) => {
      if (!prev) return prev
      const baseActive =
        prev.active_providers == null
          ? (prev.providers || []).map((p) => p.name)
          : prev.active_providers
      const nextActive = baseActive.filter((n) => n.toLowerCase() !== targetLower)
      if (prev.active_providers != null && nextActive.length === prev.active_providers.length) {
        return prev
      }
      return { ...prev, active_providers: nextActive }
    })
  }, [])

  const disableProviderOnServer = useCallback(async (providerName: string): Promise<boolean> => {
    if (!providerName) return false
    try {
      const current = (await api.getConfig()).config
      if (!current) return false
      const currentActive = getEffectiveActiveList(current)
      const targetLower = providerName.toLowerCase()
      if (!currentActive.some((n) => n.toLowerCase() === targetLower)) {
        return false
      }
      const updatedActive = currentActive.filter((n) => n.toLowerCase() !== targetLower)
      await api.saveConfig({
        ...current,
        active_providers: updatedActive,
      })
      applyLocalProviderDisabled(providerName)
      return true
    } catch {
      return false
    }
  }, [applyLocalProviderDisabled])

  const hasZeroAvailableModelsAfterTest = (
    models: string[],
    modelStatus?: Record<string, { available: boolean; disabled?: boolean }>
  ): boolean => {
    if (!models.length || !modelStatus || Object.keys(modelStatus).length === 0) return false
    let enabledTotal = 0
    let enabledChat = 0
    let testedEnabledChat = 0
    let testedEnabledAll = 0
    let enabledMultimodal = 0
    for (const m of models) {
      const st = modelStatus[m]
      if (st && st.available && !st.disabled) return false
      if (st && st.disabled) continue
      const cat = getModelCategoryInfo(m)
      enabledTotal++
      if (cat.isSupportedMultimodal) {
        enabledMultimodal++
        continue
      }
      if (st) testedEnabledAll++
      if (cat.isChat) {
        enabledChat++
        if (!st) return false
        testedEnabledChat++
      }
    }
    if (enabledTotal === 0) return true
    if (enabledChat > 0) return testedEnabledChat === enabledChat
    if (enabledMultimodal > 0) return false
    return testedEnabledAll === enabledTotal
  }

  const applyLocalModelProbeStatus = useCallback(
    (
      providerName: string,
      modelName: string,
      next: { available: boolean; latencyMs?: number; error?: string; updatedAt?: number }
    ) => {
      if (!providerName || !modelName) return
      applyLocalModelProbeStatuses(providerName, { [modelName]: next })
    },
    [applyLocalModelProbeStatuses]
  )

  const handleCardTestSingleModel = async (modelName: string) => {
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov) return
    const targetProviderName = prov.name
    const isModelEnabled = cardModelStatus[modelName]?.enabled !== false

    const cat = getModelCategoryInfo(modelName)
    if (!cat.isChat) {
      if (cat.isSupportedMultimodal) {
        setCardModelStatus((prev) => ({
          ...prev,
          [modelName]: {
            ...(prev[modelName] || { enabled: isModelEnabled }),
            status: 'skipped',
            error: cat.desc,
            enabled: isModelEnabled,
          },
        }))
        showToast(t('providers.toast_skip_multimodal_kept', { model: modelName, label: cat.label }), 'info')
        return
      }
      setCardModelStatus((prev) => ({
        ...prev,
        [modelName]: {
          status: 'skipped',
          error: cat.desc,
          enabled: false,
        },
      }))
      showToast(t('providers.toast_skip_non_chat', { model: modelName, label: cat.label, desc: cat.desc }), 'info')
      return
    }

    setCardModelStatus((prev) => ({
      ...prev,
      [modelName]: {
        ...(prev[modelName] || { enabled: true }),
        status: 'testing',
        error: undefined,
      },
    }))

    try {
      const res = await api.testModel({
        project_id: prov.project_id,
        location: prov.location,
        provider: prov.name,
        type: prov.type,
        auth_type: prov.auth_type,
        base_url: prov.base_url,
        api_key: prov.api_key,
        credentials_json: prov.credentials_json,
        model: modelName,
        persist: true,
      })
      if (res.status !== 'skipped') {
        applyLocalModelProbeStatus(targetProviderName, modelName, {
          available: res.status === 'healthy',
          latencyMs: res.latency_ms,
          error: res.error,
          updatedAt: res.updated_at,
        })
        if (res.status === 'healthy' && isModelEnabled) {
          setConnectionTests((prev) =>
            prev[targetProviderName]?.ok === false ? { ...prev, [targetProviderName]: { busy: false, message: '' } } : prev
          )
          setLiveProviderHealth((prev) => ({
            ...prev,
            [targetProviderName]: {
              ...(prev[targetProviderName] || { name: targetProviderName, type: prov.type, active: true, success_rate: 100 }),
              status: 'healthy',
              last_error: '',
              last_latency_ms: res.latency_ms || 0,
            },
          }))
          clearRowTestResult(targetProviderName)
        } else if (res.provider_disabled) {
          applyLocalProviderDisabled(targetProviderName)
          showToast(t('providers.toast_auto_disabled_zero_models', { name: targetProviderName }), 'info')
        }
        void onConfigSaved?.()
      }
      if (selectedIdRef.current !== targetProviderName) return
      setCardModelStatus((prev) => ({
        ...prev,
        [modelName]: {
          status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'skipped' : 'error',
          latency: res.latency_ms,
          error: res.error,
          enabled: prev[modelName]?.enabled ?? true,
        },
      }))
    } catch (err: any) {
      if (selectedIdRef.current !== targetProviderName) return
      setCardModelStatus((prev) => ({
        ...prev,
        [modelName]: {
          ...(prev[modelName] || { enabled: true }),
          status: 'error',
          error: err.message || String(err),
        },
      }))
    }
  }

  const buildCardStatusMap = (
    prov: ProviderConfig,
    modelsToSave: string[],
    statusSnapshot: typeof cardModelStatus,
    freshProbeUpdates?: Record<string, { available: boolean; latencyMs?: number; error?: string; updatedAt?: number }>
  ): Record<string, any> => {
    const statusMap: Record<string, any> = {}
    const nowTs = Math.floor(Date.now() / 1000)
    modelsToSave.forEach((m) => {
      const item = statusSnapshot[m]
      const prevSaved = prov.model_status?.[m]
      const freshTs = freshProbeUpdates?.[m]?.updatedAt
      if (item && !item.enabled) {
        const wasHealthy =
          item.status === 'success' ||
          (item.status !== 'error' && Boolean(prevSaved?.available))
        const hasRealProbeTs =
          item.status === 'success' ||
          item.status === 'error' ||
          Boolean(prevSaved && (prevSaved.available || prevSaved.error || (prevSaved.latency_ms ?? 0) > 0))
        statusMap[m] = {
          available: wasHealthy,
          disabled: true,
          latency_ms: item.latency ?? prevSaved?.latency_ms,
          error: wasHealthy ? undefined : (item.error ?? prevSaved?.error),
          updated_at: hasRealProbeTs ? (freshTs || prevSaved?.updated_at || nowTs) : undefined,
        }
      } else if (item && item.status === 'success') {
        statusMap[m] = {
          available: true,
          latency_ms: item.latency,
          updated_at: freshTs || prevSaved?.updated_at || nowTs,
        }
      } else if (item && item.status === 'error' && !getModelCategoryInfo(m).isSupportedMultimodal) {
        statusMap[m] = {
          available: false,
          latency_ms: item.latency ?? prevSaved?.latency_ms,
          error: item.error || prevSaved?.error || 'probe failed',
          updated_at: freshTs || prevSaved?.updated_at || nowTs,
        }
      } else if (prevSaved && prevSaved.available) {
        statusMap[m] = {
          available: true,
          latency_ms: prevSaved.latency_ms,
          updated_at: freshTs || prevSaved?.updated_at || nowTs,
        }
      }
      // Leave untested (idle) enabled models absent from model_status so they are not
      // falsely marked verified and admitted into the auto pool without probing.
    })
    return statusMap
  }

  const handleCardBatchTestAll = async (targetModels: string[], opts?: { isFilteredSubset?: boolean }) => {
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov || cardBatchTesting || cardFetching) return
    let effectiveProv = prov
    let effectiveCardStatus = cardModelStatus
    let allModels = Object.keys(cardModelStatus)
    let effectiveTargetModels = targetModels

    const nowSec = Math.floor(Date.now() / 1000)
    const isStale = !prov.models_fetched_at || nowSec - prov.models_fetched_at >= MODELS_REFETCH_TTL_SEC
    const canAutoFetch =
      !isVertexProviderType(prov.type) &&
      !hasUnfilledCloudflareAccountID(prov.base_url || '') &&
      (isLocalNoAuthEndpoint(prov.base_url || '') || Boolean((prov.api_key || '').trim()))

    const wasEmptyBeforeRefresh = allModels.length === 0
    if ((wasEmptyBeforeRefresh || (!opts?.isFilteredSubset && isStale)) && canAutoFetch) {
      const fetchRes = await handleCardFetchModels(prov, {
        skipAutoTest: true,
        silentNonAuthError: !wasEmptyBeforeRefresh,
      })
      if (!fetchRes.ok) {
        const allowFallback =
          !wasEmptyBeforeRefresh &&
          (isModelsEndpointUnsupported(fetchRes) || !isAuthProbeError(fetchRes.error))
        if (!allowFallback) {
          return
        }
      } else {
        effectiveProv = fetchRes.updatedProv || prov
        effectiveCardStatus = fetchRes.cardStatus || cardModelStatus
        allModels = fetchRes.models
        // After refreshing a non-empty list, skip models the user already unchecked (e.g. disabled or non-chat).
        const enabledAfterRefresh = fetchRes.models.filter((m) => effectiveCardStatus[m]?.enabled !== false)
        const hasEnabledChatAfterRefresh = enabledAfterRefresh.some((m) => getModelCategoryInfo(m).isChat)
        effectiveTargetModels =
          !wasEmptyBeforeRefresh && hasEnabledChatAfterRefresh ? enabledAfterRefresh : fetchRes.models
      }
    }

    if (effectiveTargetModels.length === 0) return

    const chatModels: string[] = []
    const multimodalModels: string[] = []
    const unsupportedSpecialModels: string[] = []

    effectiveTargetModels.forEach((m) => {
      const cat = getModelCategoryInfo(m)
      if (cat.isChat) {
        chatModels.push(m)
      } else if (cat.isSupportedMultimodal) {
        multimodalModels.push(m)
      } else {
        unsupportedSpecialModels.push(m)
      }
    })
    if (chatModels.length === 0) {
      if (multimodalModels.length > 0) {
        setCardModelStatus((prev) => {
          const next = { ...prev }
          multimodalModels.forEach((m) => {
            const cat = getModelCategoryInfo(m)
            const cur = next[m]
            next[m] = {
              ...(cur || { enabled: true }),
              status: 'skipped',
              error: cat.desc,
              enabled: cur ? cur.enabled : true,
            }
          })
          return next
        })
        showToast(t('providers.toast_batch_multimodal_only_kept', { count: multimodalModels.length }), 'info')
      }
      return
    }

    const enabledChatSet = new Set(
      allModels.filter((m) => getModelCategoryInfo(m).isChat && effectiveCardStatus[m]?.enabled !== false)
    )
    const initialEnabledMap: Record<string, boolean> = {}
    allModels.forEach((m) => {
      initialEnabledMap[m] = effectiveCardStatus[m]?.enabled !== false
    })
    const probedEnabledChatCount = chatModels.filter((m) => enabledChatSet.has(m)).length
    const isPartialProbe = enabledChatSet.size === 0 || probedEnabledChatCount < enabledChatSet.size

    cardBatchAbortRef.current?.abort()
    const runId = ++cardBatchRunRef.current
    const controller = new AbortController()
    cardBatchAbortRef.current = controller

    setCardBatchTesting(true)

    setCardBatchProgress({
      total: chatModels.length,
      completed: 0,
      available: 0,
      unavailable: 0,
    })

    if (multimodalModels.length > 0 || unsupportedSpecialModels.length > 0) {
      setCardModelStatus((prev) => {
        const next = { ...prev }
        multimodalModels.forEach((m) => {
          const cat = getModelCategoryInfo(m)
          const cur = next[m]
          next[m] = {
            ...(cur || { enabled: true }),
            status: 'skipped',
            error: cat.desc,
            enabled: cur ? cur.enabled : true,
          }
        })
        unsupportedSpecialModels.forEach((m) => {
          const cat = getModelCategoryInfo(m)
          next[m] = {
            ...(next[m] || { enabled: false }),
            status: 'skipped',
            error: cat.desc,
            enabled: false,
          }
        })
        return next
      })
    }

    let completedCount = 0
    let testedCount = 0
    let availableCount = 0
    let unavailableCount = 0
    let enabledAvailableCount = 0
    let enabledAvailableMinLatency = 0
    let lastEnabledError = ''
    const batchUpdates: Record<string, { available: boolean; latencyMs?: number; error?: string; updatedAt?: number }> = {}
    const probedOutcomes: Record<string, 'healthy' | 'error'> = {}
    let rateLimitStreak = 0
    let rateLimitedSlowdown = false
    let rateLimitPaused = false
    let skippedRemaining = 0
    let preservedHealthy429Count = 0

    for (let i = 0; i < chatModels.length; i++) {
      if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
        applyLocalModelProbeStatuses(prov.name, batchUpdates)
        return
      }
      const m = chatModels[i]
      if (i > 0) {
        const baseDelayMs = getProbeDelayMs(
          {
            type: effectiveProv.type,
            baseURL: effectiveProv.base_url,
            name: effectiveProv.name,
            quotaSpec: effectiveProv.quota_spec,
            modelQuotas: effectiveProv.model_quotas,
          },
          m
        )
        const waitMs = rateLimitedSlowdown
          ? Math.min(8000, Math.max(baseDelayMs * 2, 3000))
          : baseDelayMs
        if (waitMs > 0) {
          await sleepWithSignal(waitMs, controller.signal)
          if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
            applyLocalModelProbeStatuses(prov.name, batchUpdates)
            return
          }
        }
      }
      const isEnabledModel = enabledChatSet.has(m)
      const prevHealthy = effectiveCardStatus[m]?.status === 'success'
      setCardModelStatus((prev) => ({
        ...prev,
        [m]: { ...(prev[m] || { enabled: true }), status: 'testing', error: undefined },
      }))
      let probeOutcome: 'healthy' | 'error' | 'skipped' = 'error'
      let lastErrorText = ''
      let lastRetryAfterMs = 0
      try {
        const res = await api.testModel(
          {
            project_id: prov.project_id,
            location: prov.location,
            provider: prov.name,
            type: prov.type,
            auth_type: prov.auth_type,
            base_url: prov.base_url,
            api_key: prov.api_key,
            credentials_json: prov.credentials_json,
            model: m,
            persist: true,
            defer_auto_disable: true,
          },
          { signal: controller.signal }
        )
        if (res.status !== 'skipped') {
          const preserveHealthyOn429 =
            prevHealthy && res.status === 'error' && isRateLimit429Error(res.error)
          if (!preserveHealthyOn429) {
            batchUpdates[m] = {
              available: res.status === 'healthy',
              latencyMs: res.latency_ms,
              error: res.error,
              updatedAt: res.updated_at,
            }
          }
        }
        if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
          applyLocalModelProbeStatuses(prov.name, batchUpdates)
          return
        }
        probeOutcome = res.status
        lastErrorText = res.error || ''
        lastRetryAfterMs = res.retry_after_ms || 0
        const preserveHealthyOn429 =
          prevHealthy && probeOutcome === 'error' && isRateLimit429Error(lastErrorText)
        if (probeOutcome === 'healthy' && isEnabledModel) {
          enabledAvailableCount++
          if (res.latency_ms && (enabledAvailableMinLatency === 0 || res.latency_ms < enabledAvailableMinLatency)) {
            enabledAvailableMinLatency = res.latency_ms
          }
        } else if (probeOutcome === 'error' && isEnabledModel && res.error && !preserveHealthyOn429) {
          lastEnabledError = res.error
        }
        if (preserveHealthyOn429) {
          setCardModelStatus((prev) => ({
            ...prev,
            [m]: effectiveCardStatus[m] || {
              status: 'success',
              enabled: prev[m]?.enabled ?? true,
            },
          }))
        } else {
          setCardModelStatus((prev) => ({
            ...prev,
            [m]: {
              status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'skipped' : 'error',
              latency: res.latency_ms,
              error: res.error,
              enabled: prev[m]?.enabled ?? true,
            },
          }))
        }
      } catch (err: any) {
        if (runId !== cardBatchRunRef.current || controller.signal.aborted || err?.name === 'AbortError') {
          applyLocalModelProbeStatuses(prov.name, batchUpdates)
          return
        }
        probeOutcome = 'error'
        const errMsg = err.message || String(err)
        lastErrorText = errMsg
        if (isEnabledModel) {
          lastEnabledError = errMsg
        }
        setCardModelStatus((prev) => ({
          ...prev,
          [m]: {
            ...(prev[m] || { enabled: true }),
            status: 'error',
            error: errMsg,
          },
        }))
      }
      if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
        applyLocalModelProbeStatuses(prov.name, batchUpdates)
        return
      }
      let is429 = probeOutcome === 'error' && isRateLimit429Error(lastErrorText)
      if (is429) {
        rateLimitedSlowdown = true
        const cooldownMs = parseRetryCooldownMs({ retry_after_ms: lastRetryAfterMs, error: lastErrorText }, rateLimitStreak + 1)
        await countdownWithSignal(cooldownMs, controller.signal, (remSec) => {
          if (runId !== cardBatchRunRef.current || controller.signal.aborted) return
          setCardBatchProgress((prev) =>
            prev ? { ...prev, coolingDownSec: remSec, rateLimitedSlowdown: true } : prev
          )
        })
        if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
          applyLocalModelProbeStatuses(prov.name, batchUpdates)
          return
        }
        setCardBatchProgress((prev) => (prev ? { ...prev, coolingDownSec: undefined } : prev))
        try {
          const retryRes = await api.testModel(
            {
              project_id: prov.project_id,
              location: prov.location,
              provider: prov.name,
              type: prov.type,
              auth_type: prov.auth_type,
              base_url: prov.base_url,
              api_key: prov.api_key,
              credentials_json: prov.credentials_json,
              model: m,
              persist: true,
              defer_auto_disable: true,
            },
            { signal: controller.signal }
          )
          const retryPreserveHealthy =
            prevHealthy && retryRes.status === 'error' && isRateLimit429Error(retryRes.error)
          if (retryRes.status !== 'skipped' && !retryPreserveHealthy) {
            batchUpdates[m] = {
              available: retryRes.status === 'healthy',
              latencyMs: retryRes.latency_ms,
              error: retryRes.error,
              updatedAt: retryRes.updated_at,
            }
          }
          if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
            applyLocalModelProbeStatuses(prov.name, batchUpdates)
            return
          }
          probeOutcome = retryRes.status
          lastErrorText = retryRes.error || ''
          is429 = probeOutcome === 'error' && isRateLimit429Error(lastErrorText)
          if (probeOutcome === 'healthy' && isEnabledModel) {
            lastEnabledError = ''
            enabledAvailableCount++
            if (retryRes.latency_ms && (enabledAvailableMinLatency === 0 || retryRes.latency_ms < enabledAvailableMinLatency)) {
              enabledAvailableMinLatency = retryRes.latency_ms
            }
          } else if (probeOutcome === 'error' && isEnabledModel && retryRes.error && !retryPreserveHealthy) {
            lastEnabledError = retryRes.error
          }
          setCardModelStatus((prev) => ({
            ...prev,
            [m]: retryPreserveHealthy
              ? effectiveCardStatus[m]
              : {
                status: retryRes.status === 'healthy' ? 'success' : retryRes.status === 'skipped' ? 'skipped' : 'error',
                latency: retryRes.latency_ms,
                error: retryRes.error,
                enabled: prev[m]?.enabled ?? true,
              },
          }))
        } catch (err: any) {
          if (runId !== cardBatchRunRef.current || controller.signal.aborted || err?.name === 'AbortError') {
            applyLocalModelProbeStatuses(prov.name, batchUpdates)
            return
          }
          if (prevHealthy && effectiveCardStatus[m]) {
            setCardModelStatus((prev) => ({
              ...prev,
              [m]: effectiveCardStatus[m],
            }))
          }
        }
      }
      if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
        applyLocalModelProbeStatuses(prov.name, batchUpdates)
        return
      }
      completedCount++
      if (probeOutcome === 'healthy') {
        rateLimitStreak = 0
        testedCount++
        availableCount++
        probedOutcomes[m] = 'healthy'
      } else if (probeOutcome === 'error') {
        testedCount++
        if (is429) {
          rateLimitStreak++
          rateLimitedSlowdown = true
          if (prevHealthy) {
            preservedHealthy429Count++
          } else {
            unavailableCount++
          }
          // Do not write 429 models into probedOutcomes so existing selections stay intact.
        } else {
          unavailableCount++
          rateLimitStreak = 0
          probedOutcomes[m] = 'error'
        }
      } else {
        rateLimitStreak = 0
      }
      setCardBatchProgress({
        total: chatModels.length,
        completed: completedCount,
        available: availableCount,
        unavailable: unavailableCount,
        ...(rateLimitedSlowdown ? { rateLimitedSlowdown: true } : {}),
      })
      if (rateLimitStreak >= 2 && i < chatModels.length - 1) {
        rateLimitPaused = true
        skippedRemaining = chatModels.length - 1 - i
        break
      }
    }
    if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
      applyLocalModelProbeStatuses(prov.name, batchUpdates)
      return
    }
    cardBatchAbortRef.current = null
    setCardBatchProgress(null)
    let selectionChanged = false
    let selectionSaveFailed = false
    let selectionSaveError = ''
    const probedEntries = Object.entries(probedOutcomes)
    const disabledSpecialModels = unsupportedSpecialModels.filter((m) => initialEnabledMap[m] !== false)
    const shouldApplyChatSelection = availableCount > 0 && probedEntries.length > 0
    if (shouldApplyChatSelection || disabledSpecialModels.length > 0) {
      if (cardDirtyEnabledRef.current.provider !== prov.name) {
        cardDirtyEnabledRef.current = { provider: prov.name, overrides: {} }
      }
      if (shouldApplyChatSelection) {
        probedEntries.forEach(([mName, outcome]) => {
          const nextEnabled = outcome === 'healthy'
          if (initialEnabledMap[mName] !== nextEnabled) {
            selectionChanged = true
            cardDirtyEnabledRef.current.overrides[mName] = nextEnabled
          }
        })
      }
      disabledSpecialModels.forEach((mName) => {
        cardDirtyEnabledRef.current.overrides[mName] = false
      })
      if (selectionChanged || disabledSpecialModels.length > 0) {
        if (selectionChanged) {
          setCardModelStatus((prev) => {
            const next = { ...prev }
            probedEntries.forEach(([mName, outcome]) => {
              const cur = next[mName]
              if (!cur) return
              const nextEnabled = outcome === 'healthy'
              if (cur.enabled !== nextEnabled) {
                next[mName] = { ...cur, enabled: nextEnabled }
              }
            })
            return next
          })
        }
        if (selectedIdRef.current === prov.name) {
          setCardAutoSaveStatus('saving')
        }
        try {
          const nextSnapshot: typeof cardModelStatus = { ...effectiveCardStatus }
          Object.entries(batchUpdates).forEach(([mName, upd]) => {
            const prevItem = nextSnapshot[mName] || {
              status: 'idle' as const,
              enabled: initialEnabledMap[mName] ?? true,
            }
            nextSnapshot[mName] = {
              ...prevItem,
              status: upd.available ? 'success' : 'error',
              latency: upd.latencyMs,
              error: upd.error,
            }
          })
          disabledSpecialModels.forEach((mName) => {
            const cat = getModelCategoryInfo(mName)
            const cur = nextSnapshot[mName] || { status: 'skipped' as const, enabled: false }
            nextSnapshot[mName] = { ...cur, status: 'skipped', error: cat.desc, enabled: false }
          })
          if (shouldApplyChatSelection) {
            probedEntries.forEach(([mName, outcome]) => {
              const cur = nextSnapshot[mName]
              if (!cur) return
              nextSnapshot[mName] = { ...cur, enabled: outcome === 'healthy' }
            })
          }
          const statusMap = buildCardStatusMap(effectiveProv, allModels, nextSnapshot, batchUpdates)
          await api.saveProviderModelsStatus({
            provider: prov.name,
            models: allModels,
            model_status: statusMap,
          })
          if (selectedIdRef.current === prov.name) {
            cardFetchedExtraModelsRef.current = { provider: '', models: [] }
            cardRemovedModelsRef.current = { provider: prov.name, models: new Set() }
            cardDirtyEnabledRef.current = { provider: prov.name, overrides: {} }
            resetCardDirty()
            setCardAutoSaveStatus('saved')
            if (cardAutoSaveFadeRef.current !== null) {
              window.clearTimeout(cardAutoSaveFadeRef.current)
            }
            cardAutoSaveFadeRef.current = window.setTimeout(() => {
              setCardAutoSaveStatus((cur) => (cur === 'saved' ? 'idle' : cur))
              cardAutoSaveFadeRef.current = null
            }, 2200)
          }
          await loadConfigData(true)
        } catch (err: any) {
          selectionSaveFailed = true
          selectionSaveError = err?.message || String(err)
          if (selectedIdRef.current === prov.name) {
            markCardDirty()
            cardLastAutoSaveSeqRef.current = cardDirtySeqRef.current
            setCardAutoSaveStatus('error')
          }
        }
      }
    }
    setCardBatchTesting(false)
    applyLocalModelProbeStatuses(prov.name, batchUpdates)
    let autoDisabled = false
    if (enabledAvailableCount > 0) {
      setConnectionTests((prev) =>
        prev[prov.name]?.ok === false ? { ...prev, [prov.name]: { busy: false, message: '' } } : prev
      )
      setLiveProviderHealth((prev) => ({
        ...prev,
        [prov.name]: {
          ...(prev[prov.name] || { name: prov.name, type: prov.type, active: true, success_rate: 100 }),
          status: 'healthy',
          last_error: '',
          last_latency_ms: enabledAvailableMinLatency || prev[prov.name]?.last_latency_ms || 0,
        },
      }))
      clearRowTestResult(prov.name)
    } else if (
      availableCount === 0 &&
      preservedHealthy429Count === 0 &&
      probedEnabledChatCount > 0 &&
      !isPartialProbe &&
      !rateLimitPaused
    ) {
      setLiveProviderHealth((prev) => ({
        ...prev,
        [prov.name]: {
          ...(prev[prov.name] || { name: prov.name, type: prov.type, active: false, success_rate: 0 }),
          status: 'degraded',
          last_error: lastEnabledError || prev[prov.name]?.last_error || '',
        },
      }))
      autoDisabled = await disableProviderOnServer(prov.name)
    }
    void onConfigSaved?.()
    if (autoDisabled) {
      showToast(
        t('providers.toast_batch_done_disabled', {
          name: prov.name,
          total: testedCount,
        }),
        'error'
      )
    } else if (selectionSaveFailed) {
      showToast(t('providers.toast_save_failed', { error: selectionSaveError }), 'error')
    } else if (rateLimitPaused) {
      showToast(
        t('providers.toast_batch_paused_ratelimit', {
          remaining: skippedRemaining,
          done: testedCount,
          avail: availableCount,
        }),
        'info'
      )
    } else if (selectionChanged) {
      showToast(
        unavailableCount > 0
          ? t('providers.toast_batch_done_auto_select_save', {
            avail: availableCount,
            unavail: unavailableCount,
          })
          : t('providers.toast_batch_done_auto_selected_only_save', {
            avail: availableCount,
          }),
        'success'
      )
    } else {
      showToast(
        t('providers.toast_batch_done', {
          total: testedCount,
          avail: availableCount,
          unavail: unavailableCount,
        }),
        availableCount > 0 ? 'success' : 'error'
      )
    }
  }

  const handleCardFetchModels = async (
    overrideProv?: ProviderConfig,
    opts?: { skipAutoTest?: boolean; silentNonAuthError?: boolean }
  ): Promise<{
    ok: boolean
    models: string[]
    fetchedAt?: number
    status?: number
    cardStatus?: typeof cardModelStatus
    updatedProv?: ProviderConfig
    error?: string
  }> => {
    const prov = overrideProv || rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov) return { ok: false, models: [] }
    const sequence = ++cardFetchSequence.current
    setCardFetching(true)
    try {
      const res = await api.fetchProviderModels({
        name: prov.name,
        type: prov.type,
        base_url: prov.base_url,
        api_key: prov.api_key,
      })
      if (sequence !== cardFetchSequence.current || selectedIdRef.current !== prov.name) {
        return { ok: false, models: [] }
      }
      const nextModels = res?.models
        ? Array.from(new Set(res.models.map((m) => m.trim()).filter(Boolean)))
        : []
      if (nextModels.length > 0) {
        const wasEmpty = prov.models.length === 0
        const isHydratedCurrent =
          cardHydratedProviderRef.current === prov.name && selectedIdRef.current === prov.name
        const nextCardStatus: typeof cardModelStatus = {}
        nextModels.forEach((m) => {
          const prevItem = isHydratedCurrent ? cardModelStatus[m] : undefined
          if (prevItem) {
            nextCardStatus[m] = prevItem
            return
          }
          const saved = prov.model_status?.[m]
          if (saved) {
            const isMultimodal = getModelCategoryInfo(m).isSupportedMultimodal
            const isLegacyDisabled = !isMultimodal && !saved.available && !saved.error && !saved.disabled
            const isCloudDeprecated = !saved.available && Boolean(saved.error?.startsWith('cloud_deprecated:'))
            const restoredStatus: 'idle' | 'success' | 'error' = saved.available
              ? (saved.latency_ms && saved.latency_ms > 0) || (saved.updated_at && saved.updated_at > 0)
                ? 'success'
                : 'idle'
              : saved.error
                ? 'error'
                : 'idle'
            nextCardStatus[m] = {
              status: restoredStatus,
              latency: saved.latency_ms,
              error: saved.error,
              enabled: !saved.disabled && !isLegacyDisabled && !isCloudDeprecated,
            }
            return
          }
          nextCardStatus[m] = { status: 'idle', enabled: isDefaultEnabledModel(m) }
        })
        const nextStatusMap = buildCardStatusMap(prov, nextModels, nextCardStatus)
        const fetchedAt =
          res.fetched_at && res.fetched_at > 0
            ? res.fetched_at
            : isVertexProviderType(prov.type)
              ? undefined
              : Math.floor(Date.now() / 1000)
        try {
          await api.saveProviderModelsStatus({
            provider: prov.name,
            models: nextModels,
            model_status: nextStatusMap,
            ...(fetchedAt ? { models_fetched_at: fetchedAt } : {}),
          })
        } catch (saveErr: any) {
          showToast(
            t('providers.toast_save_failed', { error: saveErr?.message || t('providers.gateway_error_hint') }),
            'error'
          )
          return {
            ok: false,
            models: [],
            error: saveErr?.message || String(saveErr),
          }
        }
        if (sequence !== cardFetchSequence.current || selectedIdRef.current !== prov.name) {
          return { ok: false, models: [] }
        }
        cardFetchedExtraModelsRef.current = { provider: '', models: [] }
        cardRemovedModelsRef.current = { provider: prov.name, models: new Set() }
        cardDirtyEnabledRef.current = { provider: prov.name, overrides: {} }
        setCardModelStatus(nextCardStatus)
        resetCardDirty()
        await loadConfigData(true)
        showToast(t('providers.toast_fetch_card_ok', { count: nextModels.length }), 'success')
        if (wasEmpty && !opts?.skipAutoTest) {
          const isProvEnabled =
            overrideProv != null ||
            rawConfig?.active_providers == null ||
            rawConfig.active_providers.some((n) => n.toLowerCase() === prov.name.toLowerCase())
          if (isProvEnabled) {
            void handleTestConnection(prov.name)
          }
        }
        return {
          ok: true,
          models: nextModels,
          fetchedAt,
          cardStatus: nextCardStatus,
          updatedProv: {
            ...prov,
            models: nextModels,
            model_status: nextStatusMap,
            ...(fetchedAt ? { models_fetched_at: fetchedAt } : {}),
          },
        }
      }
      if (!opts?.silentNonAuthError) {
        showToast(t('providers.toast_fetch_empty'), 'error')
      }
      return { ok: false, models: [], error: 'empty' }
    } catch (err: any) {
      if (sequence !== cardFetchSequence.current) return { ok: false, models: [] }
      const errMsg = err?.message || String(err)
      if (!opts?.silentNonAuthError || isAuthProbeError(errMsg)) {
        showToast(t('providers.toast_fetch_err', { err: errMsg }), 'error')
      }
      return { ok: false, models: [], status: err?.status, error: errMsg }
    } finally {
      if (sequence === cardFetchSequence.current) setCardFetching(false)
    }
  }

  const handleCardAddModels = (rawOverride?: string) => {
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov || cardBatchTesting) return
    const names = splitModelNamesInput(rawOverride ?? cardNewModelInput)
    if (names.length === 0) return

    const existingExtras =
      cardFetchedExtraModelsRef.current.provider === prov.name
        ? cardFetchedExtraModelsRef.current.models
        : []
    cardFetchedExtraModelsRef.current = {
      provider: prov.name,
      models: Array.from(new Set([...existingExtras, ...names])),
    }
    if (cardRemovedModelsRef.current.provider === prov.name) {
      names.forEach((m) => cardRemovedModelsRef.current.models.delete(m))
    }
    if (cardDirtyEnabledRef.current.provider !== prov.name) {
      cardDirtyEnabledRef.current = { provider: prov.name, overrides: {} }
    }
    names.forEach((m) => {
      cardDirtyEnabledRef.current.overrides[m] = true
    })

    setCardModelStatus((prev) => {
      const next = { ...prev }
      names.forEach((m) => {
        next[m] = prev[m] ? { ...prev[m], enabled: true } : { status: 'idle', enabled: true }
      })
      return next
    })
    markCardDirty()
    setCardNewModelInput('')
  }

  const handleCardRemoveModel = (modelName: string) => {
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov || cardBatchTesting) return
    if (Object.keys(cardModelStatus).length <= 1) {
      showToast(t('providers.toast_keep_at_least_one_model'), 'info')
      return
    }
    if (cardRemovedModelsRef.current.provider !== prov.name) {
      cardRemovedModelsRef.current = { provider: prov.name, models: new Set() }
    }
    cardRemovedModelsRef.current.models.add(modelName)
    if (cardFetchedExtraModelsRef.current.provider === prov.name) {
      cardFetchedExtraModelsRef.current.models = cardFetchedExtraModelsRef.current.models.filter(
        (m) => m !== modelName
      )
    }
    if (cardDirtyEnabledRef.current.provider === prov.name) {
      delete cardDirtyEnabledRef.current.overrides[modelName]
    }
    setCardModelStatus((prev) => {
      const next = { ...prev }
      delete next[modelName]
      return next
    })
    markCardDirty()
  }

  useEffect(() => {
    if (!pendingBatchStart) return
    if (selectedId !== pendingBatchStart.provider) {
      setPendingBatchStart(null)
      return
    }
    if (cardHydratedProviderRef.current !== pendingBatchStart.provider) return
    if (Object.keys(cardModelStatus).length === 0) return
    if (cardBatchTesting) return
    const targetModels = pendingBatchStart.models
    setPendingBatchStart(null)
    void handleCardBatchTestAll(targetModels)
  }, [pendingBatchStart, selectedId, cardModelStatus, cardBatchTesting])

  const handleOpenAndTestAllModels = (providerId: string) => {
    if (providerId === selectedId && cardHydratedProviderRef.current === providerId) {
      const models = Object.keys(cardModelStatus)
      if (models.length > 0 && !cardBatchTesting) {
        void handleCardBatchTestAll(models)
      }
      return
    }
    pendingCardBatchRef.current = providerId
    if (providerId !== selectedId) setTestResult('')
    setSelectedId(providerId)
  }

  const handleCardSaveStatus = async (opts?: { silent?: boolean }) => {
    if (cardBatchTesting) {
      if (!opts?.silent) showToast(t('providers.toast_wait_card_batch'), 'info')
      return
    }
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov) return
    const targetProviderName = prov.name
    const saveStartSeq = cardDirtySeqRef.current
    cardLastAutoSaveSeqRef.current = Math.max(cardLastAutoSaveSeqRef.current, saveStartSeq)
    setCardSaving(true)
    if (opts?.silent) setCardAutoSaveStatus('saving')
    try {
      const pendingNewModels = splitModelNamesInput(cardNewModelInput)
      const modelKeys = Array.from(new Set([...Object.keys(cardModelStatus), ...pendingNewModels]))
      const modelsToSave = modelKeys.length > 0 ? modelKeys : prov.models
      const statusMap = buildCardStatusMap(prov, modelsToSave, cardModelStatus)
      const saveRes = await api.saveProviderModelsStatus({
        provider: targetProviderName,
        models: modelsToSave,
        model_status: statusMap,
      })
      const stillSameSnapshot =
        selectedIdRef.current === targetProviderName && cardDirtySeqRef.current === saveStartSeq
      if (stillSameSnapshot) {
        cardFetchedExtraModelsRef.current = { provider: '', models: [] }
        cardRemovedModelsRef.current = { provider: targetProviderName, models: new Set() }
        cardDirtyEnabledRef.current = { provider: targetProviderName, overrides: {} }
        setCardNewModelInput('')
        resetCardDirty()
      }
      clearRowTestResult(targetProviderName)
      await loadConfigData(true)
      if (opts?.silent) {
        if (stillSameSnapshot) {
          setCardAutoSaveStatus('saved')
          if (cardAutoSaveFadeRef.current !== null) {
            window.clearTimeout(cardAutoSaveFadeRef.current)
          }
          cardAutoSaveFadeRef.current = window.setTimeout(() => {
            setCardAutoSaveStatus((cur) => (cur === 'saved' ? 'idle' : cur))
            cardAutoSaveFadeRef.current = null
          }, 2200)
        }
        if (saveRes?.provider_disabled) {
          showToast(t('providers.toast_save_status_disabled', { name: targetProviderName }), 'info')
        }
      } else {
        showToast(
          saveRes?.provider_disabled
            ? t('providers.toast_save_status_disabled', { name: targetProviderName })
            : t('providers.toast_save_status_ok', { name: targetProviderName }),
          saveRes?.provider_disabled ? 'info' : 'success'
        )
      }
    } catch (err: any) {
      if (opts?.silent && selectedIdRef.current === targetProviderName) {
        setCardAutoSaveStatus('error')
      }
      showToast(t('providers.toast_save_failed', { error: err.message || err }), 'error')
    } finally {
      setCardSaving(false)
    }
  }

  // Auto-save drawer model selection / additions / removals with a short debounce,
  // pausing safely when 0 models remain selected so clearing before picking one
  // does not accidentally disable the provider. Uses monotonic dirty sequence so
  // a failed save stops immediately instead of retrying in an infinite loop.
  useEffect(() => {
    if (cardAutoSaveTimerRef.current !== null) {
      window.clearTimeout(cardAutoSaveTimerRef.current)
      cardAutoSaveTimerRef.current = null
    }
    if (
      !selectedId ||
      !cardHasUnsavedChanges ||
      cardDirtySeq === 0 ||
      cardDirtySeq <= cardLastAutoSaveSeqRef.current ||
      cardBatchTesting ||
      cardSaving
    ) {
      return
    }
    const entries = Object.values(cardModelStatus)
    const enabledCount = entries.filter((item) => item.enabled).length
    if (entries.length > 0 && enabledCount === 0) {
      setCardAutoSaveStatus('blocked_empty')
      return
    }
    setCardAutoSaveStatus('saving')
    const targetSeq = cardDirtySeq
    cardAutoSaveTimerRef.current = window.setTimeout(() => {
      cardAutoSaveTimerRef.current = null
      cardLastAutoSaveSeqRef.current = Math.max(cardLastAutoSaveSeqRef.current, targetSeq)
      void handleCardSaveStatus({ silent: true })
    }, 320)
    return () => {
      if (cardAutoSaveTimerRef.current !== null) {
        window.clearTimeout(cardAutoSaveTimerRef.current)
        cardAutoSaveTimerRef.current = null
      }
    }
  }, [selectedId, cardHasUnsavedChanges, cardDirtySeq, cardModelStatus, cardBatchTesting, cardSaving])

  useEffect(() => {
    setCardAutoSaveStatus('idle')
    if (cardAutoSaveFadeRef.current !== null) {
      window.clearTimeout(cardAutoSaveFadeRef.current)
      cardAutoSaveFadeRef.current = null
    }
  }, [selectedId])

  const handleCardToggleModelEnabled = (modelName: string) => {
    setCardModelStatus((prev) => {
      const current = prev[modelName] || { status: 'idle', enabled: true }
      const nextEnabled = !current.enabled
      if (selectedIdRef.current) {
        if (cardDirtyEnabledRef.current.provider !== selectedIdRef.current) {
          cardDirtyEnabledRef.current = { provider: selectedIdRef.current, overrides: {} }
        }
        cardDirtyEnabledRef.current.overrides[modelName] = nextEnabled
      }
      return {
        ...prev,
        [modelName]: {
          ...current,
          enabled: nextEnabled,
        },
      }
    })
    markCardDirty()
  }

  const handleCardBatchToggle = (mode: ModelBatchToggleMode, visibleModelNames: string[]) => {
    if (cardBatchTesting) return
    const allModels = Object.keys(cardModelStatus)
    if (allModels.length === 0) return
    const filteredSet = new Set(visibleModelNames)
    const freeCount = allModels.filter((m) => isFreeModelId(m)).length
    const paidCount = allModels.length - freeCount

    setCardModelStatus((prev) => {
      const next = { ...prev }
      if (selectedIdRef.current && cardDirtyEnabledRef.current.provider !== selectedIdRef.current) {
        cardDirtyEnabledRef.current = { provider: selectedIdRef.current, overrides: {} }
      }
      allModels.forEach((m) => {
        const cur = prev[m] || { status: 'idle' as const, enabled: true }
        let nextEnabled = cur.enabled
        if (mode === 'only_filtered') {
          nextEnabled = filteredSet.has(m)
        } else if (mode === 'only_free') {
          nextEnabled = isFreeModelId(m)
        } else if (mode === 'only_paid') {
          nextEnabled = !isFreeModelId(m)
        } else if (mode === 'enable_filtered') {
          if (filteredSet.has(m)) nextEnabled = true
        } else if (mode === 'disable_filtered') {
          if (filteredSet.has(m)) nextEnabled = false
        } else if (mode === 'enable_all') {
          nextEnabled = true
        } else if (mode === 'disable_all') {
          nextEnabled = false
        }
        if (nextEnabled !== cur.enabled) {
          next[m] = { ...cur, enabled: nextEnabled }
          if (selectedIdRef.current) {
            cardDirtyEnabledRef.current.overrides[m] = nextEnabled
          }
        }
      })
      return next
    })

    markCardDirty()
  }

  const handleCardDisableAllFailed = () => {
    setCardModelStatus((prev) => {
      const next = { ...prev }
      if (selectedIdRef.current && cardDirtyEnabledRef.current.provider !== selectedIdRef.current) {
        cardDirtyEnabledRef.current = { provider: selectedIdRef.current, overrides: {} }
      }
      Object.keys(next).forEach((m) => {
        if (next[m].status === 'error' && getModelCategoryInfo(m).isChat) {
          next[m] = { ...next[m], enabled: false }
          if (selectedIdRef.current) {
            cardDirtyEnabledRef.current.overrides[m] = false
          }
        }
      })
      return next
    })
    markCardDirty()
    showToast(t('providers.toast_disable_failed_ok'), 'success')
  }

  const parsePillsFromString = (str: string) => {
    const names = Array.from(
      new Set(
        str
          .split(/[,\uFF0C\s]+/)
          .map((s) => s.trim())
          .filter(Boolean)
      )
    )
    setModelPills((prev) => {
      const existingMap = new Map(prev.map((p) => [p.name, p]))
      return names.map((n) => {
        const existing = existingMap.get(n)
        return existing ? { ...existing, selected: true } : { name: n, status: 'idle' as const, selected: true }
      })
    })
  }

  const syncPillsFromString = (str: string) => {
    const names = Array.from(
      new Set(
        str
          .split(/[,\uFF0C\s]+/)
          .map((s) => s.trim())
          .filter(Boolean)
      )
    )
    setModelPills((prev) => {
      const existingMap = new Map(prev.map((p) => [p.name, p]))
      return names.map((n) => {
        const existing = existingMap.get(n)
        return existing ? { ...existing, selected: true } : { name: n, status: 'idle' as const, selected: true }
      })
    })
    setFormModels(names.join(', '))
  }

  const applyCredentialsJSONText = (rawText: string) => {
    setFormCredentialsJSON(rawText)
    const trimmed = rawText.trim()
    if (!trimmed || isMaskedSecretValue(trimmed)) return
    try {
      const parsed = JSON.parse(trimmed)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        const detectedProjectId =
          typeof parsed.project_id === 'string' && parsed.project_id.trim()
            ? parsed.project_id.trim()
            : typeof parsed.quota_project_id === 'string' && parsed.quota_project_id.trim()
              ? parsed.quota_project_id.trim()
              : ''
        if (detectedProjectId) {
          setFormProjectID((cur) => (cur.trim() ? cur : detectedProjectId))
        }
      }
    } catch {
      // Partial JSON while typing; full validation runs on save.
    }
  }

  const handleCredentialsFileUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    try {
      const text = await file.text()
      applyCredentialsJSONText(text)
      try {
        const parsed = JSON.parse(text.trim())
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          showToast(t('providers.credentials_json_invalid_format'), 'error')
        } else if (parsed.type !== 'service_account' && parsed.type !== 'authorized_user') {
          showToast(t('providers.credentials_json_invalid_type'), 'error')
        }
      } catch {
        showToast(t('providers.credentials_json_invalid_format'), 'error')
      }
    } catch (err: any) {
      showToast(t('providers.credentials_json_upload_error', { error: err?.message || String(err) }), 'error')
    }
  }

  const handleRevealCredentialsJSON = async () => {
    if (!formName || isRevealingCreds) return
    setIsRevealingCreds(true)
    try {
      const res = await api.getProviderSecret(formName)
      if (res && typeof res.credentials_json === 'string' && res.credentials_json.trim()) {
        if (initialEditAuthRef.current && isMaskedSecretValue(initialEditAuthRef.current.credentialsJson)) {
          initialEditAuthRef.current.credentialsJson = res.credentials_json.trim()
        }
        if (originalDraft.current) {
          try {
            const baseline = JSON.parse(originalDraft.current)
            if (isMaskedSecretValue(baseline[6])) {
              baseline[6] = res.credentials_json
              originalDraft.current = JSON.stringify(baseline)
            }
          } catch {
            // Ignore malformed baseline snapshot
          }
        }
        setFormCredentialsJSON(res.credentials_json)
      }
    } catch (err: any) {
      showToast(t('providers.credentials_json_reveal_failed', { error: err?.message || String(err) }), 'error')
    } finally {
      setIsRevealingCreds(false)
    }
  }

  useEffect(() => {
    if (!isFormActive || !isVertexProviderType(formType)) {
      setLocalGcpAdc(null)
      return
    }
    let cancelled = false
    api
      .discoverLocalGcpAdc()
      .then((res) => {
        if (!cancelled) {
          setLocalGcpAdc(res && res.found ? res : null)
        }
      })
      .catch(() => {
        if (!cancelled) setLocalGcpAdc(null)
      })
    return () => {
      cancelled = true
    }
  }, [isFormActive, formType])

  const handleImportLocalGcpAdc = async () => {
    if (isImportingLocalAdc) return
    setIsImportingLocalAdc(true)
    try {
      const res = await api.importLocalGcpAdc()
      if (res && res.credentials_json) {
        setFormAuthType('credentials_json')
        applyCredentialsJSONText(res.credentials_json)
        if (res.project_id && res.project_id.trim()) {
          setFormProjectID((cur) => (cur.trim() ? cur : res.project_id!.trim()))
        }
        showToast(t('providers.local_adc_import_success'), 'success')
      }
    } catch (err: any) {
      showToast(t('providers.local_adc_import_failed', { error: err?.message || String(err) }), 'error')
    } finally {
      setIsImportingLocalAdc(false)
    }
  }

  const buildModalTestParams = (modelName: string) => {
    const isVertex = isVertexProviderType(formType)
    const isCredsMode = isVertex && formAuthType === 'credentials_json'
    if (isCredsMode) {
      const credsTrimmed = formCredentialsJSON.trim()
      return {
        project_id: formProjectID.trim(),
        location: formLocation.trim(),
        provider: formName,
        type: formType,
        auth_type: 'credentials_json',
        base_url: '',
        api_key: '',
        credentials_json: isMaskedSecretValue(credsTrimmed) ? '••••••••' : credsTrimmed,
        model: modelName,
      }
    }
    const isMaskedOrEmpty = !formApiKey || formApiKey.includes('•') || formApiKey.includes('*')
    return {
      project_id: formProjectID.trim(),
      ...(isVertex ? { location: formLocation.trim(), auth_type: 'api_key' } : {}),
      provider: formName,
      type: formType,
      base_url: formBaseURL,
      api_key: isMaskedOrEmpty ? '' : formApiKey.trim(),
      model: modelName,
    }
  }

  const nextUniqueProviderName = (base: string) => {
    const existing = new Set((rawConfig?.providers || []).map((p) => p.name.toLowerCase()))
    if (!existing.has(base.toLowerCase())) return base
    let idx = 2
    while (existing.has(`${base}-${idx}`.toLowerCase())) {
      idx++
    }
    return `${base}-${idx}`
  }

  const handleOpenAdd = () => {
    closeInlineEdit()
    setSelectedId('')
    cancelModalBatchProbe()
    secretFetchSeqRef.current += 1
    setModalMode('add')
    setShowKey(false)
    setCopiedModalKey(false)
    setIsRevealingCreds(false)
    setNewModelInput('')
    setSelectedPreset('deepseek')
    setShowEndpointConfig(false)
    setFormName(nextUniqueProviderName('deepseek'))
    setFormLabel('')
    setFormType('openai_chat')
    setFormAuthType('api_key')
    setFormBaseURL('https://api.deepseek.com/v1')
    setFormApiKey('')
    setFormCredentialsJSON('')
    setFormProjectID('')
    setFormLocation('')
    setFormModels('')
    setFormEnabled(true)
    setModelViewMode('pills')
    setModelPills([])
    setFormModelsFetchedAt(undefined)
    setFocusApiKeyOnEdit(false)
    setSaveAuthFailure(null)
    setVerifiedAuth(null)
    initialEditAuthRef.current = null
    setModalSelectorResetNonce((n) => n + 1)
    setIsAddModalOpen(true)
  }

  useEffect(() => {
    if (openAddNonce && openAddNonce > 0) {
      handleOpenAdd()
      onAddNonceConsumed?.()
    }
  }, [openAddNonce, onAddNonceConsumed])

  useEffect(() => {
    if (openEditNonce && openEditNonce > 0) {
      // Wait for rawConfig to finish loading before opening inline editor; otherwise
      // handleOpenEdit falls back to blank defaults and could overwrite base_url.
      if (!rawConfig) return
      const targetId = selectedIdRef.current || initialSelectedId || ''
      if (targetId) {
        handleOpenEdit(targetId)
      }
      onEditNonceConsumed?.()
    }
  }, [openEditNonce, rawConfig, initialSelectedId, onEditNonceConsumed])

  const handleOpenAddSameType = (sourceId: string) => {
    closeInlineEdit()
    setSelectedId('')
    cancelModalBatchProbe()
    secretFetchSeqRef.current += 1
    const src = rawConfig?.providers?.find((p) => p.name === sourceId)
    const basePrefix = sourceId.replace(/-\d+$/, '')
    setModalMode('add')
    setShowKey(false)
    setCopiedModalKey(false)
    setIsRevealingCreds(false)
    setNewModelInput('')
    const inferredPreset = src ? inferProviderPreset(src.type, src.base_url, src.name) : 'vertex'
    const normalizedType = src ? normalizeFormProviderType(src.type) : 'gcp_vertex_ai'
    const resolvedBaseURL =
      (src?.base_url || '').trim() ||
      (isVertexProviderType(normalizedType)
        ? ''
        : resolveDefaultBaseURL({
          type: normalizedType,
          rawType: src?.type,
          location: src?.location,
          preset: inferredPreset,
        }))
    setSelectedPreset(inferredPreset)
    setShowEndpointConfig(!inferredPreset || inferredPreset === 'custom')
    setFormName(nextUniqueProviderName(basePrefix))
    setFormLabel('')
    setFormType(normalizedType)
    setFormAuthType(src ? inferProviderAuthType(src) : 'api_key')
    setFormBaseURL(resolvedBaseURL)
    setFormApiKey('')
    setFormCredentialsJSON('')
    setFormProjectID('')
    setFormLocation(src?.location || '')
    setFormModels('')
    setFormEnabled(true)
    setModelViewMode('pills')
    setModelPills([])
    setFormModelsFetchedAt(undefined)
    setFocusApiKeyOnEdit(false)
    setSaveAuthFailure(null)
    setVerifiedAuth(null)
    initialEditAuthRef.current = null
    setModalSelectorResetNonce((n) => n + 1)
    setIsAddModalOpen(true)
  }

  const handleTestSingleModel = async (modelName: string) => {
    const cat = getModelCategoryInfo(modelName)
    if (!cat.isChat) {
      if (cat.isSupportedMultimodal) {
        setModelPills((prev) =>
          prev.map((p) =>
            p.name === modelName
              ? { ...p, status: 'skipped' as const, error: cat.desc }
              : p
          )
        )
        showToast(t('providers.toast_skip_multimodal_kept', { model: modelName, label: cat.label }), 'info')
        return
      }
      const nextPills = modelPills.map((p) =>
        p.name === modelName
          ? { ...p, status: 'skipped' as const, error: cat.desc, selected: false }
          : p
      )
      setModelPills(nextPills)
      setFormModels(nextPills.filter(isPillSelected).map((p) => p.name).join(', '))
      showToast(t('providers.toast_skip_non_chat', { model: modelName, label: cat.label, desc: cat.desc }), 'info')
      return
    }

    const probeFingerprint = currentAuthFingerprint
    setModelPills((prev) =>
      prev.map((p) => (p.name === modelName ? { ...p, status: 'testing', error: undefined } : p))
    )

    try {
      const res = await api.testModel(buildModalTestParams(modelName))
      if (res.status === 'healthy') {
        markAuthVerified(probeFingerprint, 'healthy')
      } else if (res.status === 'error') {
        if (isAuthProbeError(res.error)) {
          setVerifiedAuth((prev) =>
            prev?.fingerprint === probeFingerprint && prev.kind !== 'healthy' ? null : prev
          )
        } else if (isQuotaOrRateLimitProbeError(res.error)) {
          markAuthVerified(probeFingerprint, 'quota_limited')
        }
      }
      setModelPills((prev) =>
        prev.map((p) =>
          p.name === modelName
            ? {
              ...p,
              status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'skipped' : 'error',
              latency: res.latency_ms,
              error: res.error,
              probedInSession: res.status !== 'skipped',
              probedAuthFingerprint: res.status !== 'skipped' ? probeFingerprint : p.probedAuthFingerprint,
            }
            : p
        )
      )
    } catch (err: any) {
      const errMsg = err.message || String(err)
      if (isAuthProbeError(errMsg)) {
        setVerifiedAuth((prev) =>
          prev?.fingerprint === probeFingerprint && prev.kind !== 'healthy' ? null : prev
        )
      } else if (isQuotaOrRateLimitProbeError(errMsg)) {
        markAuthVerified(probeFingerprint, 'quota_limited')
      }
      setModelPills((prev) =>
        prev.map((p) =>
          p.name === modelName
            ? { ...p, status: 'error', error: errMsg, probedInSession: true, probedAuthFingerprint: probeFingerprint }
            : p
        )
      )
    }
  }

  const handleBatchTestAll = async (targetModelNames: string[], opts?: { isFilteredSubset?: boolean }) => {
    if (isBatchTesting || isFetchingModels) return
    let effectivePills = modelPills
    let effectiveTargetNames = targetModelNames

    const nowSec = Math.floor(Date.now() / 1000)
    const isStale = Boolean(formModelsFetchedAt && nowSec - formModelsFetchedAt >= MODELS_REFETCH_TTL_SEC)
    const canAutoFetch =
      !isVertexProviderType(formType) && !hasUnfilledCloudflareAccountID(formBaseURL)

    const wasEmptyBeforeRefresh = modelPills.length === 0
    if ((wasEmptyBeforeRefresh || (!opts?.isFilteredSubset && isStale)) && canAutoFetch) {
      const fetchRes = await handleFetchModels({ silentNonAuthError: !wasEmptyBeforeRefresh })
      if (!fetchRes.ok) {
        const allowFallback =
          !wasEmptyBeforeRefresh &&
          (isModelsEndpointUnsupported(fetchRes) || !isAuthProbeError(fetchRes.error))
        if (!allowFallback) {
          return
        }
      } else {
        effectivePills = fetchRes.pills || modelPills
        const enabledAfterRefresh = effectivePills
          .filter((p) => isPillSelected(p))
          .map((p) => p.name)
        const hasEnabledChatAfterRefresh = enabledAfterRefresh.some((m) => getModelCategoryInfo(m).isChat)
        effectiveTargetNames =
          !wasEmptyBeforeRefresh && hasEnabledChatAfterRefresh ? enabledAfterRefresh : fetchRes.models
      }
    }

    if (effectiveTargetNames.length === 0) return

    const targetNameSet = new Set(effectiveTargetNames)
    const chatModelNames = effectiveTargetNames.filter((m) => getModelCategoryInfo(m).isChat)
    const multimodalModelSet = new Set(
      effectiveTargetNames.filter((m) => {
        const cat = getModelCategoryInfo(m)
        return !cat.isChat && cat.isSupportedMultimodal
      })
    )
    const unsupportedSpecialModelSet = new Set(
      effectiveTargetNames.filter((m) => {
        const cat = getModelCategoryInfo(m)
        return !cat.isChat && !cat.isSupportedMultimodal
      })
    )
    if (chatModelNames.length === 0) {
      if (multimodalModelSet.size > 0) {
        setModelPills((prev) =>
          prev.map((p) => {
            if (!multimodalModelSet.has(p.name)) return p
            const cat = getModelCategoryInfo(p.name)
            return { ...p, status: 'skipped' as const, error: cat.desc }
          })
        )
        showToast(t('providers.toast_batch_multimodal_only_kept', { count: multimodalModelSet.size }), 'info')
      }
      return
    }

    const initialPillOrder = effectivePills.map((p) => p.name)
    const initialPillSelectedMap: Record<string, boolean> = {}
    effectivePills.forEach((p) => {
      initialPillSelectedMap[p.name] = isPillSelected(p)
    })

    const probeFingerprint = currentAuthFingerprint
    modalBatchAbortRef.current?.abort()
    const runId = ++modalBatchRunRef.current
    const controller = new AbortController()
    modalBatchAbortRef.current = controller

    setIsBatchTesting(true)

    setModalBatchProgress({
      total: chatModelNames.length,
      completed: 0,
      available: 0,
      unavailable: 0,
    })

    if (multimodalModelSet.size > 0 || unsupportedSpecialModelSet.size > 0) {
      const initialBatchPills = effectivePills.map((p) => {
        if (multimodalModelSet.has(p.name)) {
          const cat = getModelCategoryInfo(p.name)
          return { ...p, status: 'skipped' as const, error: cat.desc }
        }
        if (unsupportedSpecialModelSet.has(p.name)) {
          const cat = getModelCategoryInfo(p.name)
          return { ...p, status: 'skipped' as const, error: cat.desc, selected: false }
        }
        return p
      })
      setModelPills(initialBatchPills)
      setFormModels(initialBatchPills.filter(isPillSelected).map((p) => p.name).join(', '))
    }

    let completedCount = 0
    let testedCount = 0
    let availableCount = 0
    let unavailableCount = 0
    const probedOutcomes: Record<string, 'healthy' | 'error'> = {}
    let rateLimitStreak = 0
    let rateLimitedSlowdown = false
    let rateLimitPaused = false
    let skippedRemaining = 0

    for (let i = 0; i < chatModelNames.length; i++) {
      if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
      const modelName = chatModelNames[i]
      if (i > 0) {
        const baseDelayMs = getProbeDelayMs({ type: formType, baseURL: formBaseURL, name: formName }, modelName)
        const waitMs = rateLimitedSlowdown
          ? Math.min(8000, Math.max(baseDelayMs * 2, 3000))
          : baseDelayMs
        if (waitMs > 0) {
          await sleepWithSignal(waitMs, controller.signal)
          if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
        }
      }
      setModelPills((prev) =>
        prev.map((p) => (p.name === modelName ? { ...p, status: 'testing' as const, error: undefined } : p))
      )
      let probeOutcome: 'healthy' | 'error' | 'skipped' = 'error'
      let lastErrorText = ''
      let lastRetryAfterMs = 0
      try {
        const res = await api.testModel(buildModalTestParams(modelName), { signal: controller.signal })
        if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
        probeOutcome = res.status
        lastErrorText = res.error || ''
        lastRetryAfterMs = res.retry_after_ms || 0
        if (res.status === 'healthy') {
          markAuthVerified(probeFingerprint, 'healthy')
        } else if (res.status === 'error') {
          if (isAuthProbeError(res.error)) {
            setVerifiedAuth((prev) =>
              prev?.fingerprint === probeFingerprint && prev.kind !== 'healthy' ? null : prev
            )
          } else if (isQuotaOrRateLimitProbeError(res.error)) {
            markAuthVerified(probeFingerprint, 'quota_limited')
          }
        }
        setModelPills((prev) =>
          prev.map((p) =>
            p.name === modelName
              ? {
                ...p,
                status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'skipped' : 'error',
                latency: res.latency_ms,
                error: res.error,
                probedInSession: res.status !== 'skipped',
                probedAuthFingerprint: res.status !== 'skipped' ? probeFingerprint : p.probedAuthFingerprint,
              }
              : p
          )
        )
      } catch (err: any) {
        if (runId !== modalBatchRunRef.current || controller.signal.aborted || err?.name === 'AbortError') return
        probeOutcome = 'error'
        const errMsg = err.message || String(err)
        lastErrorText = errMsg
        if (isAuthProbeError(errMsg)) {
          setVerifiedAuth((prev) =>
            prev?.fingerprint === probeFingerprint && prev.kind !== 'healthy' ? null : prev
          )
        } else if (isQuotaOrRateLimitProbeError(errMsg)) {
          markAuthVerified(probeFingerprint, 'quota_limited')
        }
        setModelPills((prev) =>
          prev.map((p) =>
            p.name === modelName
              ? { ...p, status: 'error', error: errMsg, probedInSession: true, probedAuthFingerprint: probeFingerprint }
              : p
          )
        )
      }
      if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
      let is429 = probeOutcome === 'error' && isRateLimit429Error(lastErrorText)
      if (is429) {
        rateLimitedSlowdown = true
        const cooldownMs = parseRetryCooldownMs({ retry_after_ms: lastRetryAfterMs, error: lastErrorText }, rateLimitStreak + 1)
        await countdownWithSignal(cooldownMs, controller.signal, (remSec) => {
          if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
          setModalBatchProgress((prev) =>
            prev ? { ...prev, coolingDownSec: remSec, rateLimitedSlowdown: true } : prev
          )
        })
        if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
        setModalBatchProgress((prev) => (prev ? { ...prev, coolingDownSec: undefined } : prev))
        try {
          const retryRes = await api.testModel(buildModalTestParams(modelName), { signal: controller.signal })
          if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
          if (retryRes.status === 'healthy') {
            markAuthVerified(probeFingerprint, 'healthy')
          } else if (retryRes.status === 'error') {
            if (isAuthProbeError(retryRes.error)) {
              setVerifiedAuth((prev) =>
                prev?.fingerprint === probeFingerprint && prev.kind !== 'healthy' ? null : prev
              )
            } else if (isQuotaOrRateLimitProbeError(retryRes.error)) {
              markAuthVerified(probeFingerprint, 'quota_limited')
            }
          }
          probeOutcome = retryRes.status
          lastErrorText = retryRes.error || ''
          is429 = probeOutcome === 'error' && isRateLimit429Error(lastErrorText)
          setModelPills((prev) =>
            prev.map((p) =>
              p.name === modelName
                ? {
                  ...p,
                  status: retryRes.status === 'healthy' ? 'success' : retryRes.status === 'skipped' ? 'skipped' : 'error',
                  latency: retryRes.latency_ms,
                  error: retryRes.error,
                  probedInSession: retryRes.status !== 'skipped',
                  probedAuthFingerprint: retryRes.status !== 'skipped' ? probeFingerprint : p.probedAuthFingerprint,
                }
                : p
            )
          )
        } catch (err: any) {
          if (runId !== modalBatchRunRef.current || controller.signal.aborted || err?.name === 'AbortError') {
            return
          }
          // keep prior 429 outcome
        }
      }
      if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
      completedCount++
      if (probeOutcome === 'healthy') {
        rateLimitStreak = 0
        testedCount++
        availableCount++
        probedOutcomes[modelName] = 'healthy'
      } else if (probeOutcome === 'error') {
        testedCount++
        unavailableCount++
        if (is429) {
          rateLimitStreak++
          rateLimitedSlowdown = true
          // Do not write 429 models into probedOutcomes so existing selections stay intact.
        } else {
          rateLimitStreak = 0
          probedOutcomes[modelName] = 'error'
        }
      } else {
        rateLimitStreak = 0
      }
      setModalBatchProgress({
        total: chatModelNames.length,
        completed: completedCount,
        available: availableCount,
        unavailable: unavailableCount,
        ...(rateLimitedSlowdown ? { rateLimitedSlowdown: true } : {}),
      })
      if (rateLimitStreak >= 2 && i < chatModelNames.length - 1) {
        rateLimitPaused = true
        skippedRemaining = chatModelNames.length - 1 - i
        break
      }
    }
    if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
    modalBatchAbortRef.current = null
    setIsBatchTesting(false)
    setModalBatchProgress(null)
    let selectionChanged = false
    if (availableCount > 0 && Object.keys(probedOutcomes).length > 0) {
      const nextSelectedNames: string[] = []
      initialPillOrder.forEach((name) => {
        const outcome = probedOutcomes[name]
        const prevSel = initialPillSelectedMap[name] !== false
        const nextSel = unsupportedSpecialModelSet.has(name) ? false : outcome ? outcome === 'healthy' : prevSel
        if (nextSel !== prevSel) {
          selectionChanged = true
        }
        if (nextSel) {
          nextSelectedNames.push(name)
        }
      })
      if (selectionChanged) {
        setModelPills((prev) =>
          prev.map((p) => {
            if (unsupportedSpecialModelSet.has(p.name)) {
              return isPillSelected(p) ? { ...p, selected: false } : p
            }
            const outcome = probedOutcomes[p.name]
            if (!outcome) return p
            const nextSel = outcome === 'healthy'
            return isPillSelected(p) !== nextSel ? { ...p, selected: nextSel } : p
          })
        )
        setFormModels(nextSelectedNames.join(', '))
      }
    }
    if (rateLimitPaused) {
      showToast(
        t('providers.toast_batch_paused_ratelimit', {
          remaining: skippedRemaining,
          done: testedCount,
          avail: availableCount,
        }),
        'info'
      )
    } else if (selectionChanged) {
      showToast(
        unavailableCount > 0
          ? t('providers.toast_batch_done_auto_select', {
            avail: availableCount,
            unavail: unavailableCount,
          })
          : t('providers.toast_batch_done_auto_selected_only', {
            avail: availableCount,
          }),
        'success'
      )
    } else {
      showToast(
        t('providers.toast_batch_done', {
          total: testedCount,
          avail: availableCount,
          unavail: unavailableCount,
        }),
        availableCount > 0 ? 'success' : 'error'
      )
    }
  }

  const handleAddCustomPill = (rawOverride?: string) => {
    const names = splitModelNamesInput(rawOverride ?? newModelInput)
    if (names.length === 0) return
    const existingMap = new Map(modelPills.map((p) => [p.name, p]))
    const next: ModelPill[] = [...modelPills]
    names.forEach((name) => {
      const idx = next.findIndex((p) => p.name === name)
      if (idx >= 0) {
        next[idx] = { ...next[idx], selected: true }
      } else if (!existingMap.has(name)) {
        next.push({ name, status: 'idle', selected: true })
      }
    })
    setModelPills(next)
    setFormModels(next.filter(isPillSelected).map((p) => p.name).join(', '))
    if (rawOverride === undefined) setNewModelInput('')
  }

  const handleFetchModels = async (opts?: {
    silentNonAuthError?: boolean
  }): Promise<{
    ok: boolean
    models: string[]
    pills?: ModelPill[]
    fetchedAt?: number
    status?: number
    error?: string
  }> => {
    if (hasUnfilledCloudflareAccountID(formBaseURL)) {
      showToast(t('providers.toast_cf_account_id_required'), 'error')
      return { ok: false, models: [], error: 'cf_account_id_required' }
    }
    const isMaskedOrEmpty = !formApiKey || formApiKey.includes('•') || formApiKey.includes('*')
    if (
      modalMode === 'add' &&
      isMaskedOrEmpty &&
      !isVertexProviderType(formType) &&
      !isLocalNoAuthEndpoint(formBaseURL)
    ) {
      showToast(t('providers.toast_enter_key_before_fetch'), 'error')
      return { ok: false, models: [], error: 'missing_key' }
    }
    const apiKeyToSend = isMaskedOrEmpty ? '' : formApiKey.trim()
    setIsFetchingModels(true)
    try {
      const res = await api.fetchProviderModels({
        name: formName,
        type: formType,
        base_url: formBaseURL,
        api_key: apiKeyToSend,
      })
      const nextNames = res?.models
        ? Array.from(new Set(res.models.map((m) => m.trim()).filter(Boolean)))
        : []
      if (nextNames.length > 0) {
        setModelViewMode('pills')
        setModalSelectorResetNonce((n) => n + 1)
        setModalBatchProgress(null)
        const existingMap = new Map(modelPills.map((p) => [p.name, p]))
        const nextPills: ModelPill[] = nextNames.map((m) => {
          const existing = existingMap.get(m)
          return existing ? existing : { name: m, status: 'idle', selected: isDefaultEnabledModel(m) }
        })
        const fetchedAt =
          res.fetched_at && res.fetched_at > 0
            ? res.fetched_at
            : isVertexProviderType(formType)
              ? undefined
              : Math.floor(Date.now() / 1000)
        setFormModelsFetchedAt(fetchedAt)
        updateModalSelection(nextPills)
        showToast(t('providers.toast_fetch_pills_ok', { count: nextNames.length }), 'success')
        return { ok: true, models: nextNames, pills: nextPills, fetchedAt }
      }
      if (!opts?.silentNonAuthError) {
        showToast(t('providers.toast_fetch_empty'), 'error')
      }
      return { ok: false, models: [], error: 'empty' }
    } catch (err: any) {
      let msg = err.message || String(err)
      if (msg.includes('401') || msg.includes('Authentication Fails')) {
        msg = t('providers.err_auth_401')
      }
      if (!opts?.silentNonAuthError || isAuthProbeError(msg)) {
        showToast(t('providers.toast_fetch_err', { err: msg }), 'error')
      }
      return { ok: false, models: [], status: err?.status, error: msg }
    } finally {
      setIsFetchingModels(false)
    }
  }

  const handleOpenEdit = (targetId?: string, opts?: { focusApiKey?: boolean }) => {
    cancelModalBatchProbe()
    const seq = ++secretFetchSeqRef.current
    const id = targetId || selectedProvider?.id || ''
    if (!id) return
    const p = rawConfig?.providers?.find((item) => item.name === id)
    const isMissingKeyProvider = Boolean(
      p &&
      !isVertexProviderType(p.type) &&
      !(p.api_key || '').trim() &&
      !isLocalNoAuthEndpoint(p.base_url || '')
    )
    const isMissingCredsProvider = Boolean(
      p &&
      (isVertexProviderType(p.type)
        ? !(inferProviderAuthType(p) === 'credentials_json' ? p.credentials_json : p.api_key)?.trim()
        : isMissingKeyProvider)
    )
    inlineEditProviderRef.current = id
    originalDraft.current = ''
    setIsAddModalOpen(false)
    setSelectedId(id)
    setActiveTab('overview')
    setModalMode('edit')
    setShowEndpointConfig(true)
    setShowKey(false)
    setCopiedModalKey(false)
    setNewModelInput('')
    setFocusApiKeyOnEdit(Boolean(opts?.focusApiKey || isMissingKeyProvider))
    setSaveAuthFailure(null)
    setVerifiedAuth(null)
    setModalSelectorResetNonce((n) => n + 1)
    if (p) {
      const initialKey = p.api_key || ''
      const normalizedType = normalizeFormProviderType(p.type)
      const inferredAuthType = inferProviderAuthType(p)
      const rawTypeLower = (p.type || '').trim().toLowerCase()
      const initialBaseURL =
        (p.base_url || '').trim() ||
        (rawTypeLower === 'openrouter'
          ? 'https://openrouter.ai/api/v1'
          : rawTypeLower === 'nvidia'
            ? 'https://integrate.api.nvidia.com/v1'
            : '')
      const activeListForEdit = rawConfig?.active_providers
      const isCurrentlyActive =
        activeListForEdit == null
          ? true
          : activeListForEdit.some((n) => n.toLowerCase() === p.name.toLowerCase())
      setFormEnabled(isMissingCredsProvider ? true : isCurrentlyActive)
      initialEditAuthRef.current = {
        type: normalizedType,
        authType: inferredAuthType,
        baseUrl: initialBaseURL,
        apiKey: initialKey.trim(),
        credentialsJson: (p.credentials_json || '').trim(),
        projectId: (p.project_id || '').trim(),
        location: (p.location || '').trim(),
      }
      setFormName(p.name)
      setFormLabel(p.label || '')
      setFormType(normalizedType)
      setFormAuthType(inferredAuthType)
      setFormBaseURL(initialBaseURL)
      setFormApiKey(initialKey)
      setFormCredentialsJSON(p.credentials_json || '')
      setFormProjectID(p.project_id || '')
      setFormLocation(p.location || '')
      setIsRevealingCreds(false)
      setFormModels('')
      setModelPills([])
      setFormModelsFetchedAt(undefined)
      api
        .getProviderSecret(p.name)
        .then((res) => {
          if (seq === secretFetchSeqRef.current && res && typeof res.api_key === 'string') {
            if (initialEditAuthRef.current) {
              initialEditAuthRef.current.apiKey = res.api_key.trim()
            }
            if (originalDraft.current) {
              const baseline = JSON.parse(originalDraft.current)
              baseline[5] = res.api_key
              originalDraft.current = JSON.stringify(baseline)
            }
            setFormApiKey((cur) => (cur === initialKey ? res.api_key : cur))
          }
        })
        .catch(() => { })
    } else {
      initialEditAuthRef.current = null
      setFormEnabled(true)
      setFormName(id)
      setFormLabel('')
      setFormType('openai_chat')
      setFormAuthType('api_key')
      setFormBaseURL(selectedProvider?.apiUrl || '')
      setFormApiKey('')
      setFormCredentialsJSON('')
      setFormProjectID(selectedProvider?.projectId || '')
      setFormLocation(selectedProvider?.location || '')
      setIsRevealingCreds(false)
      setFormModels('')
      setModelPills([])
      setFormModelsFetchedAt(undefined)
    }
    setIsInlineEditing(true)
  }

  const getEffectiveActiveList = (cfg: GatewayConfig): string[] => {
    if (cfg.active_providers == null) {
      return (cfg.providers || []).map((p) => p.name)
    }
    return cfg.active_providers
  }

  const [deleteConfirmName, setDeleteConfirmName] = useState<string | null>(null)
  const [bulkDeleteConfirmIds, setBulkDeleteConfirmIds] = useState<string[] | null>(null)

  const handleDeleteProvider = (providerName: string) => {
    if (!providerName || isSaving) return
    setDeleteConfirmName(providerName)
  }

  const confirmDeleteProvider = async () => {
    const providerName = deleteConfirmName
    if (!providerName || isSaving) return
    setIsSaving(true)
    try {
      const current = (await api.getConfig()).config
      const updatedProviders = (current.providers || []).filter((p) => p.name !== providerName)
      const updatedActive = getEffectiveActiveList(current).filter((name) => name !== providerName)
      const newConfig: GatewayConfig = {
        ...current,
        providers: updatedProviders,
        active_providers: updatedActive
      }
      await api.saveConfig(newConfig)
      await loadConfigData(true)
      if (selectedId === providerName) {
        setSelectedId('')
        setTestResult('')
      }
      setDeleteConfirmName(null)
      closeInlineEdit()
      setIsAddModalOpen(false)
      showToast(t('providers.delete_success', { name: providerName }), 'success')
    } catch (err: any) {
      showToast(t('providers.delete_failed', { error: err.message || t('providers.gateway_error_hint') }), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const confirmBulkDeleteProviders = async () => {
    const ids = bulkDeleteConfirmIds
    if (!ids || ids.length === 0 || isSaving) return
    setIsSaving(true)
    try {
      const removeSet = new Set(ids)
      const current = (await api.getConfig()).config
      const updatedProviders = (current.providers || []).filter((p) => !removeSet.has(p.name))
      const updatedActive = getEffectiveActiveList(current).filter((name) => !removeSet.has(name))
      await api.saveConfig({
        ...current,
        providers: updatedProviders,
        active_providers: updatedActive,
      })
      await loadConfigData(true)
      setCheckedProviderIds((prev) => prev.filter((id) => !removeSet.has(id)))
      if (selectedId && removeSet.has(selectedId)) {
        setSelectedId('')
        setTestResult('')
      }
      setBulkDeleteConfirmIds(null)
      showToast(t('providers.bulk_delete_success', { count: ids.length }), 'success')
    } catch (err: any) {
      showToast(t('providers.delete_failed', { error: err.message || t('providers.gateway_error_hint') }), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const handleToggleProviderEnabled = async (providerName: string, nextEnabled: boolean) => {
    if (isSaving) return
    if (nextEnabled) {
      const target = providers.find((item) => item.id === providerName)
      if (target && target.hasCredentials === false) {
        showToast(t('providers.toast_need_api_key_before_enable'), 'info')
        handleOpenEdit(providerName)
        return
      }
    }
    setIsSaving(true)
    try {
      const current = (await api.getConfig()).config
      const currentActive = getEffectiveActiveList(current)
      let updatedActive: string[]
      if (nextEnabled) {
        updatedActive = currentActive.some((n) => n.toLowerCase() === providerName.toLowerCase())
          ? currentActive
          : [...currentActive, providerName]
      } else {
        updatedActive = currentActive.filter((n) => n.toLowerCase() !== providerName.toLowerCase())
      }
      await api.saveConfig({
        ...current,
        active_providers: updatedActive,
      })
      await loadConfigData(true)
      const targetProv = providers.find((item) => item.id === providerName)
      const needsChatVerify =
        targetProv &&
        (targetProv.enabledChatCount > 0
          ? targetProv.verifiedChatCount === 0
          : targetProv.verifiedModelsCount === 0)
      const shouldAutoProbe =
        nextEnabled &&
        targetProv &&
        targetProv.hasCredentials !== false &&
        needsChatVerify &&
        targetProv.modelsCount > 0
      showToast(
        nextEnabled
          ? shouldAutoProbe
            ? t('providers.toast_provider_enabled_probing', { name: providerName })
            : t('providers.toast_provider_enabled', { name: providerName })
          : t('providers.toast_provider_disabled', { name: providerName }),
        nextEnabled ? 'success' : 'info'
      )
      if (shouldAutoProbe) {
        void handleTestConnection(providerName)
      }
    } catch (err: any) {
      showToast(err.message || t('providers.toast_toggle_err'), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const loadConfigData = async (notifyParent = false) => {
    setConfigLoadError(null)
    try {
      const [res, statsRes, scoresRes] = await Promise.all([
        api.getConfig(),
        api.getStats().catch(() => null),
        api.getModelScores().catch(() => null),
      ])
      if (res && res.config) {
        setRawConfig(res.config)
      }
      if (scoresRes?.scores) {
        if (res && res.config) {
          for (const p of res.config.providers || []) {
            for (const m of p.models || []) {
              queriedScoreIdsRef.current.add(m)
            }
          }
        }
        setModelScores((prev) => ({ ...prev, ...scoresRes.scores }))
      }
      if (statsRes?.providers) {
        const nextHealth: Record<string, ProviderHealth> = {}
        statsRes.providers.forEach((hp) => {
          if (hp?.name) nextHealth[hp.name] = hp
        })
        setLiveProviderHealth(nextHealth)
      }
      if (statsRes) {
        setFrozenProviders(statsRes.frozen_providers || [])
      }
      if (notifyParent) {
        void onConfigSaved?.()
      }
    } catch (e: any) {
      console.error(e)
      setConfigLoadError(e?.message || t('common.err_read_config'))
    } finally {
      setLoadingConfig(false)
    }
  }

  useEffect(() => {
    loadConfigData()
  }, [])

  // Resolve AA scores for any newly fetched / unsaved models shown in drawer or add modal.
  useEffect(() => {
    const missing: string[] = []
    for (const item of [...cardSelectorItems, ...modalSelectorItems]) {
      const id = item.name.trim()
      if (!id || queriedScoreIdsRef.current.has(id)) continue
      if (!getModelCategoryInfo(id).isChat) {
        queriedScoreIdsRef.current.add(id)
        continue
      }
      if (missing.length >= 500) break
      queriedScoreIdsRef.current.add(id)
      missing.push(id)
    }
    if (missing.length === 0) return
    let cancelled = false
    void api
      .getModelScores(missing)
      .then((res) => {
        if (cancelled) {
          missing.forEach((id) => queriedScoreIdsRef.current.delete(id))
          return
        }
        if (res?.scores && Object.keys(res.scores).length > 0) {
          setModelScores((prev) => ({ ...prev, ...res.scores }))
        }
      })
      .catch(() => {
        // Release failed IDs so a transient network hiccup can retry later.
        missing.forEach((id) => queriedScoreIdsRef.current.delete(id))
      })
    return () => {
      cancelled = true
    }
  }, [cardSelectorItems, modalSelectorItems])

  const updateMenuPosition = useCallback((id: string) => {
    const el = menuTriggerRefs.current[id]
    if (!el) return
    const rect = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const right = Math.max(8, vw - rect.right)
    const spaceBelow = vh - rect.bottom - 12
    const spaceAbove = rect.top - 12
    if (spaceBelow < 240 && spaceAbove > spaceBelow) {
      setMenuPos({ bottom: vh - rect.top + 6, right })
    } else {
      setMenuPos({ top: rect.bottom + 6, right })
    }
  }, [])

  useEffect(() => {
    if (!openMenuId) return
    updateMenuPosition(openMenuId)
    const handleOutsideClick = (e: MouseEvent) => {
      const target = e.target as Node
      if (menuRef.current?.contains(target)) return
      const trigger = menuTriggerRefs.current[openMenuId]
      if (trigger?.contains(target)) return
      setOpenMenuId(null)
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpenMenuId(null)
    }
    const handleScrollOrResize = () => updateMenuPosition(openMenuId)
    window.addEventListener('mousedown', handleOutsideClick)
    window.addEventListener('keydown', handleKeyDown)
    window.addEventListener('resize', handleScrollOrResize)
    window.addEventListener('scroll', handleScrollOrResize, true)
    return () => {
      window.removeEventListener('mousedown', handleOutsideClick)
      window.removeEventListener('keydown', handleKeyDown)
      window.removeEventListener('resize', handleScrollOrResize)
      window.removeEventListener('scroll', handleScrollOrResize, true)
    }
  }, [openMenuId, updateMenuPosition])

  const formatLastTested = useCallback(
    (
      modelStatus?: Record<
        string,
        { available: boolean; disabled?: boolean; latency_ms?: number; error?: string; updated_at?: number }
      >
    ) => {
      if (!modelStatus) return t('providers.status_untested')
      let latestTs = 0
      Object.values(modelStatus).forEach((st) => {
        if (!st || typeof st.updated_at !== 'number') return
        if (st.disabled && !st.available && !st.error && !(st.latency_ms && st.latency_ms > 0)) return
        if (st.updated_at > latestTs) {
          latestTs = st.updated_at
        }
      })
      if (!latestTs) return t('providers.status_untested')
      const diffSec = Math.max(0, Math.floor(Date.now() / 1000) - latestTs)
      if (diffSec < 60) return t('providers.just_now')
      if (diffSec < 3600) return t('providers.minutes_ago', { n: Math.floor(diffSec / 60) })
      if (diffSec < 86400) return t('providers.hours_ago', { n: Math.floor(diffSec / 3600) })
      return new Date(latestTs * 1000).toLocaleDateString()
    },
    [t]
  )

  const providers: ProviderItem[] = useMemo(() => {
    if (!rawConfig || !rawConfig.providers) {
      return []
    }
    const activeList = rawConfig.active_providers || []
    return rawConfig.providers.map((p) => {
      let icon = <Server className="w-5 h-5 shrink-0 text-label-violet-500" />
      let typeLabel = t('providers.type_openai_compat')
      const lowerNameForIcon = p.name.toLowerCase()
      const lowerBaseForIcon = (p.base_url || '').toLowerCase()
      if (lowerNameForIcon.includes('gcp') || p.type.includes('vertex')) {
        icon = <GcpIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Google Cloud'
      } else if (lowerNameForIcon.includes('aistudio') || p.type.includes('studio') || lowerNameForIcon.includes('gemini')) {
        icon = <AiStudioIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'AI Studio'
      } else if (lowerNameForIcon.includes('openrouter') || lowerBaseForIcon.includes('openrouter.ai')) {
        icon = <OpenRouterIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'OpenRouter'
      } else if (lowerNameForIcon.includes('nvidia') || lowerBaseForIcon.includes('nvidia.com')) {
        icon = <NvidiaIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'NVIDIA'
      } else if (lowerNameForIcon.includes('cloudflare') || lowerBaseForIcon.includes('cloudflare.com')) {
        icon = <CloudflareIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Cloudflare AI'
      } else if (p.type === 'fal' || p.type === 'fal_ai' || lowerBaseForIcon.includes('fal.run')) {
        icon = <FalIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'fal.ai'
      } else if (p.type === 'kie' || p.type === 'kie_ai' || lowerBaseForIcon.includes('kie.ai')) {
        icon = <KieIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'kie.ai'
      } else if (p.type === 'replicate' || lowerBaseForIcon.includes('replicate.com')) {
        icon = <ReplicateIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Replicate'
      } else if (p.type === 'seeapi' || p.type === 'see_api' || lowerBaseForIcon.includes('seeapi.com')) {
        icon = <SeeApiIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'SeeAPI'
      } else if (lowerNameForIcon.includes('deepseek') || lowerBaseForIcon.includes('deepseek.com')) {
        icon = <DeepSeekIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'DeepSeek'
      } else if (lowerNameForIcon.includes('opencode') || lowerBaseForIcon.includes('opencode.ai')) {
        icon = <OpenCodeMark className="w-4 h-4 shrink-0 text-label-slate-800" />
        typeLabel = lowerBaseForIcon.includes('/go/') || lowerNameForIcon.includes('opencode-go') ? 'OpenCode Go' : 'OpenCode'
      } else if (lowerNameForIcon.includes('groq') || lowerBaseForIcon.includes('groq.com')) {
        icon = <GroqIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Groq'
      } else if (
        lowerBaseForIcon.includes('volces.com') ||
        lowerBaseForIcon.includes('bytepluses.com') ||
        lowerNameForIcon.includes('volcengine') ||
        lowerNameForIcon.includes('doubao') ||
        /(?:^|[-_/])ark(?:$|[-_/])/.test(lowerNameForIcon)
      ) {
        icon = <VolcengineIcon className="w-5 h-5 shrink-0" />
        typeLabel = lowerBaseForIcon.includes('bytepluses.com')
          ? 'BytePlus Ark'
          : lowerBaseForIcon.includes('/api/coding')
            ? 'Volcengine Coding'
            : 'Volcengine Ark'
      } else if (
        lowerBaseForIcon.includes('kilo.ai') ||
        lowerBaseForIcon.includes('kilocode.ai') ||
        lowerNameForIcon.includes('kilo-code') ||
        lowerNameForIcon.includes('kilocode')
      ) {
        icon = <KiloCodeIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Kilo Code'
      } else if (lowerBaseForIcon.includes('agnes-ai.com') || lowerNameForIcon.includes('agnes')) {
        icon = <AgnesAiIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Agnes AI'
      } else if (lowerNameForIcon.includes('mistral') || lowerBaseForIcon.includes('mistral.ai')) {
        icon = <MistralIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Mistral AI'
      } else if (p.type === 'anthropic' || p.type === 'anthropic_messages' || p.type === 'anthropic_compatible' || lowerNameForIcon.includes('anthropic')) {
        icon = <AnthropicIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Anthropic Messages'
      } else if (lowerNameForIcon.includes('openai') || lowerBaseForIcon.includes('api.openai.com')) {
        icon = <OpenAIIcon className="w-5 h-5 shrink-0 text-label-slate-800" />
        typeLabel = p.type === 'openai_responses' ? 'Responses API' : 'Chat Completions'
      } else if (p.type === 'openai_chat') {
        typeLabel = 'Chat Completions'
      } else if (p.type === 'openai_responses') {
        typeLabel = 'Responses API'
      }

      const isModelServingDisabled = (st?: ModelHealth, modelId?: string) => {
        if (!st) return false
        const isMultimodal = Boolean(modelId && getModelCategoryInfo(modelId).isSupportedMultimodal)
        const isLegacyDisabled = !isMultimodal && !st.available && !st.error && !st.disabled
        const isCloudDeprecated = !st.available && Boolean(st.error?.startsWith('cloud_deprecated:'))
        return Boolean(st.disabled || isLegacyDisabled || isCloudDeprecated)
      }
      const totalModelsCount = p.models?.filter((m) => {
        if (!isDefaultEnabledModel(m)) return false
        return !isModelServingDisabled(p.model_status?.[m], m)
      }).length || 0
      const availableModelsCount = p.models?.filter((m) => {
        const cat = getModelCategoryInfo(m)
        if (!cat.isChat && !cat.isSupportedMultimodal) return false
        const st = p.model_status?.[m]
        if (cat.isSupportedMultimodal) {
          return !isModelServingDisabled(st, m)
        }
        if (st !== undefined) {
          return st.available && !isModelServingDisabled(st, m)
        }
        return true
      }).length || 0
      const verifiedModelsCount = p.models?.filter((m) => {
        const cat = getModelCategoryInfo(m)
        if (cat.isSupportedMultimodal) {
          return !isModelServingDisabled(p.model_status?.[m], m)
        }
        if (!cat.isChat) return false
        const st = p.model_status?.[m]
        return Boolean(st && st.available === true && !st.disabled)
      }).length || 0
      const enabledChatCount = p.models?.filter((m) => {
        const cat = getModelCategoryInfo(m)
        if (!cat.isChat) return false
        const st = p.model_status?.[m]
        return !isModelServingDisabled(st, m)
      }).length || 0
      const verifiedChatCount = p.models?.filter((m) => {
        const cat = getModelCategoryInfo(m)
        if (!cat.isChat) return false
        const st = p.model_status?.[m]
        return Boolean(st && st.available === true && !st.disabled)
      }).length || 0

      const lowerName = p.name.toLowerCase()
      const isGcp = isVertexProviderType(p.type) || lowerName === 'gcp' || lowerName.startsWith('gcp-')
      const isAiStudio = isAiStudioProviderType(p.type)
      const effectiveAuth = isGcp ? inferProviderAuthType(p) : undefined
      const resolvedLocation = isGcp ? (p.location?.trim() || 'global') : ''
      let resolvedApiUrl = (p.base_url || '').trim()
      if (isGcp && effectiveAuth === 'credentials_json') {
        resolvedApiUrl = vertexHostForLocation(resolvedLocation)
      } else if (isGcp && (!resolvedApiUrl || (isDefaultVertexGlobalBaseURL(resolvedApiUrl) && resolvedLocation !== 'global'))) {
        resolvedApiUrl = vertexHostForLocation(resolvedLocation)
      } else if (!resolvedApiUrl) {
        resolvedApiUrl = resolveDefaultBaseURL({ type: p.type, rawType: p.type, location: resolvedLocation })
      }

      const isLocalEndpoint = !isGcp && !isAiStudioProviderType(p.type) && isLocalNoAuthEndpoint(resolvedApiUrl)
      const hasCredentials = isGcp
        ? effectiveAuth === 'credentials_json'
          ? Boolean((p.credentials_json || '').trim())
          : Boolean((p.api_key || '').trim())
        : isLocalEndpoint || Boolean((p.api_key || '').trim())

      const missingApiKey = !isGcp && !p.api_key && !isLocalEndpoint
      const providerUrlInput = {
        cloudId: p.cloud_id,
        source: p.source,
        name: p.name,
        baseUrl: resolvedApiUrl,
        type: p.type,
      }
      const getApiKeyUrl = resolveProviderKeyGuideUrl(providerUrlInput)
      const providerGuideUrl = resolveFreeLLMProviderUrl(providerUrlInput, 'provider_guide')

      const resolvedAuthMethod = isGcp
        ? effectiveAuth === 'credentials_json'
          ? hasCredentials
            ? t('providers.auth_method_service_account')
            : t('providers.missing_credentials_warning')
          : p.api_key
            ? t('providers.auth_method_api_key')
            : t('providers.missing_credentials_warning')
        : p.api_key
          ? t('providers.auth_method_api_key')
          : isLocalEndpoint
            ? t('providers.auth_method_none')
            : t('providers.auth_method_missing_key')

      const activeRank = activeList.findIndex((n) => n.toLowerCase() === lowerName)
      const isEnabled = hasCredentials && (rawConfig.active_providers == null ? true : activeRank !== -1)

      const modelSet = new Set(p.models || [])
      const statusEntries = p.model_status
        ? Object.entries(p.model_status)
          .filter(([m]) => modelSet.size === 0 || modelSet.has(m))
          .map(([, st]) => st)
        : []
      const nonDeprecatedStatusEntries = statusEntries.filter(
        (st) => !st.disabled && !(st.available === false && st.error?.startsWith('cloud_deprecated:'))
      )
      const runtimeHealth = liveProviderHealth[p.name]
      const hasUntestedChat = (p.models || []).some(
        (m) => getModelCategoryInfo(m).isChat && !p.model_status?.[m]
      )
      const hasEnabledChat = (p.models || []).some(
        (m) => getModelCategoryInfo(m).isChat && !isModelServingDisabled(p.model_status?.[m], m)
      )
      const hasEnabledMultimodal = (p.models || []).some(
        (m) => getModelCategoryInfo(m).isSupportedMultimodal && !isModelServingDisabled(p.model_status?.[m], m)
      )
      let derivedStatus: 'normal' | 'error' | 'untested' = 'untested'
      if (isGcp && !hasCredentials) {
        derivedStatus = 'error'
      } else if (runtimeHealth?.status === 'degraded') {
        derivedStatus = 'error'
      } else if (nonDeprecatedStatusEntries.length > 0) {
        const anyAvail = nonDeprecatedStatusEntries.some((st) => st.available !== false)
        derivedStatus = anyAvail ? 'normal' : hasUntestedChat ? 'untested' : (!hasEnabledChat && hasEnabledMultimodal) ? 'normal' : 'error'
      } else if (statusEntries.length > 0 && availableModelsCount === 0 && (p.models?.length ?? 0) > 0 && !hasUntestedChat) {
        derivedStatus = 'error'
      } else if (runtimeHealth?.status === 'healthy' || (!hasEnabledChat && hasEnabledMultimodal && hasCredentials)) {
        derivedStatus = 'normal'
      }

      const latestFailedError = nonDeprecatedStatusEntries
        .filter((st) => st.available === false && Boolean(st.error?.trim()))
        .sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0))[0]?.error?.trim()

      return {
        id: p.name,
        label: p.label,
        name: formatProviderLabel(p),
        type: typeLabel,
        source: p.source || 'manual',
        rawType: p.type,
        isGcp,
        isAiStudio,
        enabled: isEnabled,
        status: derivedStatus,
        modelsCount: availableModelsCount,
        totalModelsCount,
        verifiedModelsCount,
        enabledChatCount,
        verifiedChatCount,
        lastTested: formatLastTested(p.model_status),
        lastError: runtimeHealth?.last_error || latestFailedError || undefined,
        icon,
        projectId: p.project_id || '',
        authMethod: resolvedAuthMethod,
        authType: effectiveAuth,
        hasCredentials,
        missingApiKey,
        getApiKeyUrl,
        providerGuideUrl,
        location: resolvedLocation,
        apiUrl: resolvedApiUrl,
      }
    })
  }, [rawConfig, liveProviderHealth, t, formatLastTested])

  const finalizeCloseDetailDrawer = () => {
    closeInlineEdit()
    cardDirtyEnabledRef.current = { provider: '', overrides: {} }
    cardFetchedExtraModelsRef.current = { provider: '', models: [] }
    cardRemovedModelsRef.current = { provider: '', models: new Set() }
    setCardNewModelInput('')
    resetCardDirty()
    const shouldRestoreFocus = lastRowWasKeyboard.current
    lastRowWasKeyboard.current = false
    setSelectedId('')
    if (shouldRestoreFocus) {
      requestAnimationFrame(() => {
        lastRow.current?.focus({ preventScroll: true })
      })
    }
  }
  const closeDetailDrawer = () => {
    if (isSaving || isVerifyingAuth || cardSaving) return
    if (isInlineEditing && draftValues !== originalDraft.current) {
      discardActionRef.current = 'close_drawer'
      setConfirmDiscard(true)
      return
    }
    if (cardAutoSaveTimerRef.current !== null) {
      window.clearTimeout(cardAutoSaveTimerRef.current)
      cardAutoSaveTimerRef.current = null
    }
    if (cardHasUnsavedChanges && !cardBatchTesting && cardAutoSaveStatus !== 'error') {
      const enabledCount = Object.values(cardModelStatus).filter((item) => item.enabled).length
      if (enabledCount > 0) {
        void handleCardSaveStatus({ silent: true })
      }
    }
    finalizeCloseDetailDrawer()
  }
  const selectedProvider = selectedId ? providers.find((p) => p.id === selectedId) : undefined

  useEffect(() => {
    if (activeTab !== 'logs' || !selectedProvider) return
    let current = true
    const id = selectedProvider.id
    setLogResponse(null)
    api.getLogs({ provider: id, page: 1, page_size: 10 })
      .then(res => { if (current) setLogResponse({ id, items: res.items || [] }) })
      .catch(() => { if (current) setLogResponse({ id, items: [], failed: true }) })
    return () => { current = false }
  }, [activeTab, selectedProvider?.id])

  const loadingLogs = logResponse?.id !== selectedId
  const providerLogs = logResponse?.id === selectedId ? logResponse.items : []
  const testing = Boolean(connectionTests[selectedId]?.busy)
  const testResult = connectionTests[selectedId]?.message || ''
  const setTestResult = (message: string) => setConnectionTests(prev => ({
    ...prev, [selectedId]: { ...prev[selectedId], message }
  }))
  const handleQuickFetchAndTestProvider = async (targetId: string) => {
    const prov = rawConfig?.providers?.find((p) => p.name === targetId)
    if (!prov) {
      setSelectedId(targetId)
      return
    }
    setRowTestResults((prev) => ({ ...prev, [targetId]: { status: 'testing' } }))
    try {
      const res = await api.fetchProviderModels({
        name: prov.name,
        type: prov.type,
        base_url: prov.base_url,
        api_key: prov.api_key,
      })
      if (res?.models && res.models.length > 0) {
        const nextModels = Array.from(new Set(res.models.map((m) => m.trim()).filter(Boolean)))
        if (nextModels.length > 0) {
          const allowedSet = new Set(nextModels)
          const keptStatus: Record<string, ModelHealth> = {}
          if (prov.model_status) {
            Object.entries(prov.model_status).forEach(([m, st]) => {
              if (allowedSet.has(m)) keptStatus[m] = st
            })
          }
          const fetchedAt =
            res.fetched_at && res.fetched_at > 0
              ? res.fetched_at
              : isVertexProviderType(prov.type)
                ? undefined
                : Math.floor(Date.now() / 1000)
          await api.saveProviderModelsStatus({
            provider: prov.name,
            models: nextModels,
            model_status: keptStatus,
            ...(fetchedAt ? { models_fetched_at: fetchedAt } : {}),
          })
          await loadConfigData(true)
          showToast(t('providers.toast_fetch_card_ok', { count: nextModels.length }), 'success')
          await handleTestConnection(targetId)
          return
        }
      }
      setRowTestResults((prev) => {
        const next = { ...prev }
        delete next[targetId]
        return next
      })
      showToast(t('providers.toast_fetch_empty'), 'error')
      setSelectedId(targetId)
    } catch (err: any) {
      const errText = err?.message || String(err)
      setRowTestResults((prev) => ({ ...prev, [targetId]: { status: 'fail', error: errText } }))
      showToast(t('providers.toast_fetch_err', { err: errText }), 'error')
      setSelectedId(targetId)
    }
  }

  const handleTestConnection = async (targetId?: string) => {
    const target = targetId || selectedProvider?.id
    if (!target || connectionTests[target]?.busy) return
    if (!targetId) {
      setSelectedId(target)
    }
    if (!cardBatchTesting) {
      setCardBatchProgress(null)
    }
    setConnectionTests(prev => ({ ...prev, [target]: { busy: true, message: '' } }))
    setRowTestResults(prev => ({ ...prev, [target]: { status: 'testing' } }))
    let message: string
    let ok = false
    let latencyMs: number | undefined
    let failErr: string | undefined
    try {
      const res = await api.testProvider(target)
      ok = res.status === 'healthy' && !res.error
      latencyMs = res.latency_ms
      failErr = res.error || res.status || 'Error'
      const modelTag = res.model ? ` (${res.model})` : ''
      message = ok
        ? `${t('providers.test_success')}${modelTag}: ${res.latency_ms}ms`
        : `${t('providers.test_failed')}${modelTag}: ${failErr}`
      if (res.model) {
        applyLocalModelProbeStatus(target, res.model, {
          available: ok,
          latencyMs: res.latency_ms,
          error: res.error,
          updatedAt: res.updated_at,
        })
        if (selectedIdRef.current === target) {
          setCardModelStatus((prev) => {
            if (!prev[res.model!]) return prev
            return {
              ...prev,
              [res.model!]: {
                ...prev[res.model!],
                status: ok ? 'success' : 'error',
                latency: res.latency_ms,
                error: res.error,
                enabled: prev[res.model!]?.enabled ?? true,
              },
            }
          })
        }
      }
      if (res.provider_disabled) {
        applyLocalProviderDisabled(target)
        showToast(t('providers.toast_auto_disabled_zero_models', { name: target }), 'info')
      }
      setLiveProviderHealth((prev) => ({
        ...prev,
        [target]: {
          ...(prev[target] || { name: target, type: '', active: !res.provider_disabled, success_rate: ok ? 100 : 0 }),
          status: ok ? 'healthy' : 'degraded',
          last_error: ok ? '' : failErr || '',
          last_latency_ms: res.latency_ms || 0,
          ...(ok ? { frozen: false, frozen_remaining_ms: 0, frozen_until_unix_ms: 0, frozen_reason: '', frozen_level: 0 } : {}),
        },
      }))
      if (ok) {
        setFrozenProviders((prev) => prev.filter((fp) => fp.provider.toLowerCase() !== target.toLowerCase()))
      }
      void onConfigSaved?.()
      if (!ok || res.models_refreshed) {
        // Refresh full config if server marked intermediate 404 candidates unavailable or auto-refreshed models.
        void loadConfigData(true)
      }
    } catch (err: any) {
      failErr = err.message || 'Timeout'
      message = `${t('providers.test_failed')}: ${failErr}`
    }
    setConnectionTests(prev => ({ ...prev, [target]: { busy: false, message, ok } }))
    setRowTestResults(prev => ({
      ...prev,
      [target]: ok ? { status: 'ok', latencyMs } : { status: 'fail', error: failErr },
    }))
  }

  const handleBulkTestProviders = async (targetIds: string[]) => {
    if (bulkTesting || targetIds.length === 0) return
    bulkAbortRef.current = false
    setBulkTesting(true)
    setBulkProgress({ done: 0, total: targetIds.length, ok: 0, fail: 0 })

    let cursor = 0
    let done = 0
    let okCount = 0
    let failCount = 0
    const concurrency = Math.min(3, targetIds.length)

    const worker = async () => {
      while (!bulkAbortRef.current) {
        const idx = cursor++
        if (idx >= targetIds.length) break
        const id = targetIds[idx]
        setRowTestResults((prev) => ({ ...prev, [id]: { status: 'testing' } }))
        try {
          const res = await api.testProvider(id)
          if (res.status === 'healthy' && !res.error) {
            okCount++
            setRowTestResults((prev) => ({ ...prev, [id]: { status: 'ok', latencyMs: res.latency_ms } }))
          } else {
            failCount++
            if (res.provider_disabled) {
              applyLocalProviderDisabled(id)
            }
            setRowTestResults((prev) => ({
              ...prev,
              [id]: { status: 'fail', error: res.error || res.status || 'Error' },
            }))
          }
        } catch (e: any) {
          failCount++
          setRowTestResults((prev) => ({
            ...prev,
            [id]: { status: 'fail', error: e?.message || 'Timeout' },
          }))
        }
        done++
        setBulkProgress({ done, total: targetIds.length, ok: okCount, fail: failCount })
      }
    }

    await Promise.all(Array.from({ length: concurrency }, () => worker()))
    setBulkTesting(false)
    await loadConfigData()
    if (bulkAbortRef.current) {
      showToast(
        t('providers.toast_bulk_test_stopped', { done, total: targetIds.length, ok: okCount, fail: failCount }),
        'info'
      )
    } else {
      showToast(
        t('providers.toast_bulk_test_done', { ok: okCount, fail: failCount }),
        failCount > 0 ? 'info' : 'success'
      )
    }
  }

  // Apply preset and auto-allocate a unique ID (e.g. gcp, gcp-2, gcp-3).
  const applyPreset = (preset: ProviderPresetId) => {
    if (isSaving || isBatchTesting || isVerifyingAuth) return
    const hadUserInput = Boolean(
      formApiKey.trim() ||
      formCredentialsJSON.trim() ||
      formLabel.trim() ||
      formProjectID.trim() ||
      newModelInput.trim()
    )
    if (!hadUserInput) {
      originalDraft.current = ''
    }
    setSelectedPreset(preset)
    setShowEndpointConfig(preset === 'custom')
    setFormAuthType('api_key')
    setFormCredentialsJSON('')
    setFormProjectID('')
    setFormLocation('')
    setModalSelectorResetNonce((n) => n + 1)
    setModalBatchProgress(null)
    setSaveAuthFailure(null)
    setVerifiedAuth(null)
    setFormModels('')
    setFormEnabled(true)
    setModelPills([])
    setFormModelsFetchedAt(undefined)
    switch (preset) {
      case 'deepseek':
        setFormName(nextUniqueProviderName('deepseek'))
        setFormType('openai_chat')
        setFormBaseURL('https://api.deepseek.com/v1')
        break
      case 'anthropic':
        setFormName(nextUniqueProviderName('anthropic'))
        setFormType('anthropic')
        setFormBaseURL('https://api.anthropic.com')
        break
      case 'openai':
        setFormName(nextUniqueProviderName('openai'))
        setFormType('openai_chat')
        setFormBaseURL('https://api.openai.com/v1')
        break
      case 'volcengine':
        setFormName(nextUniqueProviderName('volcengine'))
        setFormType('openai_chat')
        setFormBaseURL('https://ark.cn-beijing.volces.com/api/v3')
        break
      case 'openrouter':
        setFormName(nextUniqueProviderName('openrouter'))
        setFormType('openai_chat')
        setFormBaseURL('https://openrouter.ai/api/v1')
        break
      case 'kilocode':
        setFormName(nextUniqueProviderName('kilo-code'))
        setFormType('openai_chat')
        setFormBaseURL('https://ai-gateway.kilo.ai/api/v1')
        break
      case 'groq':
        setFormName(nextUniqueProviderName('groq'))
        setFormType('openai_chat')
        setFormBaseURL('https://api.groq.com/openai/v1')
        break
      case 'mistral':
        setFormName(nextUniqueProviderName('mistral-ai'))
        setFormType('openai_chat')
        setFormBaseURL('https://api.mistral.ai/v1')
        break
      case 'agnes':
        setFormName(nextUniqueProviderName('agnes-ai'))
        setFormType('openai_chat')
        setFormBaseURL('https://apihub.agnes-ai.com/v1')
        break
      case 'opencode':
        setFormName(nextUniqueProviderName('opencode'))
        setFormType('openai_chat')
        setFormBaseURL('https://opencode.ai/zen/v1')
        break
      case 'opencode_go':
        setFormName(nextUniqueProviderName('opencode-go'))
        setFormType('openai_chat')
        setFormBaseURL('https://opencode.ai/inference/go/openai/v1')
        break
      case 'aistudio':
        setFormName(nextUniqueProviderName('aistudio'))
        setFormType('google_ai_studio')
        setFormBaseURL('https://generativelanguage.googleapis.com')
        break
      case 'vertex':
        setFormName(nextUniqueProviderName('gcp'))
        setFormType('gcp_vertex_ai')
        setFormAuthType('api_key')
        setFormCredentialsJSON('')
        setFormLocation('')
        setFormBaseURL('')
        break
      case 'nvidia':
        setFormName(nextUniqueProviderName('nvidia'))
        setFormType('openai_chat')
        setFormBaseURL('https://integrate.api.nvidia.com/v1')
        break
      case 'cloudflare':
        setFormName(nextUniqueProviderName('cloudflare'))
        setFormType('openai_chat')
        setFormBaseURL(CLOUDFLARE_AI_URL_TEMPLATE)
        break
      case 'fal':
        setFormName(nextUniqueProviderName('fal'))
        setFormType('fal')
        setFormBaseURL('https://queue.fal.run')
        break
      case 'kie':
        setFormName(nextUniqueProviderName('kie'))
        setFormType('kie')
        setFormBaseURL('https://api.kie.ai')
        break
      case 'replicate':
        setFormName(nextUniqueProviderName('replicate'))
        setFormType('replicate')
        setFormBaseURL('https://api.replicate.com/v1')
        break
      case 'seeapi':
        setFormName(nextUniqueProviderName('seeapi'))
        setFormType('seeapi')
        setFormBaseURL('https://api.seeapi.com/v1')
        break
      case 'custom':
        setFormName('')
        setFormType('openai_chat')
        setFormBaseURL('')
        break
    }
  }

  const saveUpstream = async (opts?: { forceDisabled?: boolean }) => {
    const forceDisabled = Boolean(opts?.forceDisabled)
    if (isBatchTesting) {
      showToast(t('providers.toast_wait_batch_test'), 'info')
      return
    }
    if (isVerifyingAuth || isSaving) {
      showToast(t('providers.toast_wait_auth_verify'), 'info')
      return
    }
    if (!formName.trim()) {
      showToast(t('providers.toast_name_required'), 'error')
      return
    }
    if (hasUnfilledCloudflareAccountID(formBaseURL)) {
      showToast(t('providers.toast_cf_account_id_required'), 'error')
      return
    }

    const isVertex = isVertexProviderType(formType)
    const isCredsMode = isVertex && formAuthType === 'credentials_json'
    const credsTrimmed = formCredentialsJSON.trim()
    let resolvedProjectId = formProjectID.trim()

    if (isCredsMode) {
      if (!credsTrimmed) {
        showToast(t('providers.credentials_json_invalid_empty'), 'error')
        return
      }
      if (!isMaskedSecretValue(credsTrimmed)) {
        let parsed: any
        try {
          parsed = JSON.parse(credsTrimmed)
        } catch {
          showToast(t('providers.credentials_json_invalid_format'), 'error')
          return
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          showToast(t('providers.credentials_json_invalid_format'), 'error')
          return
        }
        if (parsed.type !== 'service_account' && parsed.type !== 'authorized_user') {
          showToast(t('providers.credentials_json_invalid_type'), 'error')
          return
        }
        const jsonProjectId =
          typeof parsed.project_id === 'string' && parsed.project_id.trim()
            ? parsed.project_id.trim()
            : typeof parsed.quota_project_id === 'string' && parsed.quota_project_id.trim()
              ? parsed.quota_project_id.trim()
              : ''
        if (!resolvedProjectId && !jsonProjectId) {
          showToast(t('providers.credentials_json_project_id_required'), 'error')
          return
        }
        if (!resolvedProjectId && jsonProjectId) {
          resolvedProjectId = jsonProjectId
        }
      }
    }

    setSaveAuthFailure(null)
    setIsSaving(true)
    try {
      const current = (await api.getConfig()).config || rawConfig
      if (!current) {
        throw new Error(t('common.err_read_config'))
      }
      const pendingNewNames = splitModelNamesInput(newModelInput)
      const rawModelText = newModelInput.trim()
        ? `${formModels}, ${newModelInput.trim()}`
        : formModels
      const modelList = splitModelNamesInput(rawModelText)
      if (modalMode === 'add') {
        if (modelViewMode === 'pills') {
          if (modelPills.length === 0 && pendingNewNames.length === 0) {
            showToast(t('providers.toast_models_required_before_save'), 'error')
            return
          }
          if (modelPills.length > 0 && selectedModelPills.length === 0 && pendingNewNames.length === 0) {
            showToast(t('providers.toast_select_at_least_one_model'), 'error')
            return
          }
        } else if (modelList.length === 0) {
          showToast(t('providers.toast_models_required_before_save'), 'error')
          return
        }
      }

      const isAiStudioForm = isAiStudioProviderType(formType)
      const targetExisting = modalMode === 'edit'
        ? (current.providers || []).find((p) => p.name === formName.trim())
        : undefined
      const isLocalEndpoint = !isVertex && !isAiStudioForm && isLocalNoAuthEndpoint(formBaseURL.trim())

      if (modalMode === 'edit') {
        if (!isCredsMode && !isLocalEndpoint && !formApiKey.trim() && !(targetExisting?.api_key || '').trim()) {
          showToast(t('providers.toast_api_key_required'), 'error')
          return
        }
      } else {
        if (!isCredsMode && !isLocalEndpoint && !formApiKey.trim()) {
          showToast(t('providers.toast_api_key_required'), 'error')
          return
        }
        const exists = (current.providers || []).some((p) => p.name.toLowerCase() === formName.trim().toLowerCase())
        if (exists) {
          showToast(t('providers.toast_provider_exists', { name: formName.trim() }), 'error')
          return
        }
      }

      const targetLowerName = (targetExisting?.name || '').trim().toLowerCase()
      const targetIsVertex = targetExisting
        ? isVertexProviderType(targetExisting.type) || targetLowerName === 'gcp' || targetLowerName.startsWith('gcp-')
        : false
      const targetIsAiStudio = targetExisting ? isAiStudioProviderType(targetExisting.type) : false
      const hadCredsBefore = targetExisting
        ? targetIsVertex
          ? inferProviderAuthType(targetExisting) === 'credentials_json'
            ? Boolean((targetExisting.credentials_json || '').trim())
            : Boolean((targetExisting.api_key || '').trim())
          : (!targetIsAiStudio && isLocalNoAuthEndpoint(targetExisting.base_url || '')) || Boolean((targetExisting.api_key || '').trim())
        : false

      const initialAuth = initialEditAuthRef.current
      const editAuthChanged =
        modalMode === 'edit' &&
        Boolean(
          !initialAuth ||
          normalizeFormProviderType(formType) !== initialAuth.type ||
          formAuthType !== initialAuth.authType ||
          (!isCredsMode && formBaseURL.trim() !== initialAuth.baseUrl) ||
          (!isCredsMode && formApiKey.trim() !== '' && formApiKey.trim() !== initialAuth.apiKey) ||
          (isCredsMode && credsTrimmed !== initialAuth.credentialsJson) ||
          (isVertex && resolvedProjectId !== initialAuth.projectId) ||
          (isVertex && formLocation.trim() !== initialAuth.location)
        )
      const needsAuthVerification =
        !forceDisabled && (modalMode === 'add' || !hadCredsBefore || editAuthChanged)

      const selectedCandidateModels =
        modalMode === 'edit'
          ? (() => {
            const existingModels = targetExisting?.models || []
            const enabledExisting = existingModels.filter((m) => {
              const st = targetExisting?.model_status?.[m]
              if (!st) return true
              const isLegacyDis = !st.available && !st.error && !st.disabled
              const isCloudDep = !st.available && Boolean(st.error?.startsWith('cloud_deprecated:'))
              return !st.disabled && !isLegacyDis && !isCloudDep
            })
            return enabledExisting.length > 0 ? enabledExisting : existingModels
          })()
          : modelViewMode === 'pills'
            ? Array.from(new Set([...selectedModelPills.map((p) => p.name), ...pendingNewNames]))
            : modelList

      const freshProbes: Record<string, { status: 'success' | 'error'; latency?: number; error?: string }> = {}
      let effectiveVerifiedKind: 'healthy' | 'quota_limited' | null = currentVerifiedAuthKind
      if (needsAuthVerification && !effectiveVerifiedKind) {
        const chatCandidates = selectedCandidateModels.filter((m) => getModelCategoryInfo(m).isChat)
        const hasSupportedMultimodal = selectedCandidateModels.some(
          (m) => getModelCategoryInfo(m).isSupportedMultimodal
        )
        if (chatCandidates.length === 0 && !hasSupportedMultimodal) {
          setSaveAuthFailure({
            kind: 'transient',
            error: t('providers.auth_verify_no_chat_model'),
          })
          return
        }

        if (chatCandidates.length > 0) {
          const probeFingerprint = currentAuthFingerprint
          const pillMap = new Map(modelPills.map((p) => [p.name, p]))
          const alreadyProbedChat =
            modalMode === 'add'
              ? chatCandidates
                .map((m) => pillMap.get(m))
                .filter((p): p is ModelPill =>
                  Boolean(p && p.probedInSession && p.probedAuthFingerprint === probeFingerprint)
                )
              : []
          const priorHealthy = alreadyProbedChat.find((p) => p.status === 'success')
          const priorQuotaHit = alreadyProbedChat.find(
            (p) => p.status === 'error' && isQuotaOrRateLimitProbeError(p.error)
          )
          const priorHardAuthErr = alreadyProbedChat.find(
            (p) => p.status === 'error' && isHardAuthProbeError(p.error)
          )
          const unprobedCandidates = chatCandidates.filter((m) => {
            if (modalMode !== 'add') return true
            const p = pillMap.get(m)
            return !(p && p.probedInSession && p.probedAuthFingerprint === probeFingerprint)
          })

          if (priorHealthy) {
            markAuthVerified(probeFingerprint, 'healthy')
            effectiveVerifiedKind = 'healthy'
          } else if (priorQuotaHit) {
            markAuthVerified(probeFingerprint, 'quota_limited')
            effectiveVerifiedKind = 'quota_limited'
          } else if (priorHardAuthErr) {
            setSaveAuthFailure({
              kind: 'auth',
              error: priorHardAuthErr.error || t('providers.status_unavail'),
            })
            return
          } else if (unprobedCandidates.length === 0) {
            const allAuthErr =
              alreadyProbedChat.length > 0 &&
              alreadyProbedChat.every((p) => p.status === 'error' && isAuthProbeError(p.error))
            const lastPriorErr =
              alreadyProbedChat.find((p) => p.status === 'error' && p.error)?.error || t('providers.status_unavail')
            setSaveAuthFailure({
              kind: allAuthErr ? 'auth' : 'transient',
              error: lastPriorErr,
            })
            return
          } else {
            authVerifyAbortRef.current?.abort()
            const controller = new AbortController()
            authVerifyAbortRef.current = controller
            setIsVerifyingAuth(true)

            let hitHardAuthError = false
            let authErrorCount = 0
            let attemptErrorCount = 0
            let lastError = ''
            const maxAttempts = Math.min(unprobedCandidates.length, 3)

            try {
              for (let i = 0; i < maxAttempts; i++) {
                if (controller.signal.aborted) return
                const candidate = unprobedCandidates[i]
                if (modalMode === 'add') {
                  setModelPills((prev) =>
                    prev.map((p) => (p.name === candidate ? { ...p, status: 'testing', error: undefined } : p))
                  )
                }
                try {
                  const res = await api.testModel(buildModalTestParams(candidate), { signal: controller.signal })
                  if (controller.signal.aborted) return
                  if (res.status === 'healthy') {
                    freshProbes[candidate] = { status: 'success', latency: res.latency_ms }
                    if (modalMode === 'add') {
                      setModelPills((prev) =>
                        prev.map((p) =>
                          p.name === candidate
                            ? {
                              ...p,
                              status: 'success',
                              latency: res.latency_ms,
                              error: undefined,
                              probedInSession: true,
                              probedAuthFingerprint: probeFingerprint,
                            }
                            : p
                        )
                      )
                    }
                    markAuthVerified(probeFingerprint, 'healthy')
                    effectiveVerifiedKind = 'healthy'
                    break
                  }
                  if (res.status === 'error') {
                    lastError = res.error || t('providers.status_unavail')
                    attemptErrorCount++
                    freshProbes[candidate] = { status: 'error', latency: res.latency_ms, error: lastError }
                    if (modalMode === 'add') {
                      setModelPills((prev) =>
                        prev.map((p) =>
                          p.name === candidate
                            ? {
                              ...p,
                              status: 'error',
                              latency: res.latency_ms,
                              error: lastError,
                              probedInSession: true,
                              probedAuthFingerprint: probeFingerprint,
                            }
                            : p
                        )
                      )
                    }
                    if (isHardAuthProbeError(lastError)) {
                      hitHardAuthError = true
                      authErrorCount++
                      break
                    }
                    if (isAuthProbeError(lastError)) {
                      authErrorCount++
                      continue
                    }
                    if (isQuotaOrRateLimitProbeError(lastError)) {
                      markAuthVerified(probeFingerprint, 'quota_limited')
                      effectiveVerifiedKind = 'quota_limited'
                      break
                    }
                  } else if (modalMode === 'add') {
                    setModelPills((prev) =>
                      prev.map((p) => (p.name === candidate ? { ...p, status: 'idle', error: res.error } : p))
                    )
                  }
                } catch (err: any) {
                  if (controller.signal.aborted || err?.name === 'AbortError') return
                  lastError = err?.message || String(err)
                  attemptErrorCount++
                  freshProbes[candidate] = { status: 'error', error: lastError }
                  if (modalMode === 'add') {
                    setModelPills((prev) =>
                      prev.map((p) =>
                        p.name === candidate
                          ? {
                            ...p,
                            status: 'error',
                            error: lastError,
                            probedInSession: true,
                            probedAuthFingerprint: probeFingerprint,
                          }
                          : p
                      )
                    )
                  }
                  if (isHardAuthProbeError(lastError)) {
                    hitHardAuthError = true
                    authErrorCount++
                    break
                  }
                  if (isAuthProbeError(lastError)) {
                    authErrorCount++
                    continue
                  }
                  if (isQuotaOrRateLimitProbeError(lastError)) {
                    markAuthVerified(probeFingerprint, 'quota_limited')
                    effectiveVerifiedKind = 'quota_limited'
                    break
                  }
                }
              }
            } finally {
              if (authVerifyAbortRef.current === controller) {
                authVerifyAbortRef.current = null
              }
              setIsVerifyingAuth(false)
            }

            if (!effectiveVerifiedKind) {
              const isAuthFailure =
                hitHardAuthError || (attemptErrorCount > 0 && authErrorCount === attemptErrorCount)
              setSaveAuthFailure({
                kind: isAuthFailure ? 'auth' : 'transient',
                error: lastError || t('providers.status_unavail'),
              })
              return
            }
          }
        }
      }

      if (modalMode === 'edit') {
        const nowTs = Math.floor(Date.now() / 1000)
        const existingModels = targetExisting?.models || []
        const hasFreshProbes = Object.keys(freshProbes).length > 0
        let updatedEditModelStatus: Record<string, any> | undefined = targetExisting?.model_status

        if (editAuthChanged || hasFreshProbes) {
          const rebuilt: Record<string, any> = {}
          const existingSet = new Set(existingModels)
          if (targetExisting?.model_status) {
            Object.entries(targetExisting.model_status).forEach(([m, prev]) => {
              if (existingSet.size > 0 && !existingSet.has(m)) return
              if (editAuthChanged) {
                // Credentials or endpoint changed: keep user's deselection choice while
                // dropping stale probe errors/latencies from the previous credentials.
                if (prev.disabled) {
                  rebuilt[m] = { available: false, disabled: true }
                }
              } else {
                rebuilt[m] = prev
              }
            })
          }
          Object.entries(freshProbes).forEach(([mName, fresh]) => {
            const prevDisabled = Boolean(targetExisting?.model_status?.[mName]?.disabled)
            if (fresh.status === 'success') {
              rebuilt[mName] = {
                available: true,
                ...(prevDisabled ? { disabled: true } : {}),
                latency_ms: fresh.latency,
                updated_at: nowTs,
              }
            } else {
              rebuilt[mName] = {
                available: false,
                ...(prevDisabled ? { disabled: true } : {}),
                error: fresh.error,
                updated_at: nowTs,
              }
            }
          })
          // Always send an object ({} when cleared) so the server does not restore stale ModelStatus.
          updatedEditModelStatus = rebuilt
        }

        const updatedProviders = (current.providers || []).map((p) => {
          if (p.name === formName.trim()) {
            return {
              ...p,
              label: formLabel.trim() || undefined,
              type: formType,
              auth_type: isVertex ? formAuthType : undefined,
              base_url: isCredsMode ? undefined : (formBaseURL.trim() || undefined),
              project_id: isVertex ? (resolvedProjectId || undefined) : undefined,
              location: isVertex ? (formLocation.trim() || undefined) : undefined,
              api_key: isCredsMode ? '' : (formApiKey.trim() ? formApiKey.trim() : p.api_key),
              credentials_json: isCredsMode ? credsTrimmed : undefined,
              model_status: updatedEditModelStatus,
            }
          }
          return p
        })

        const hasCredsAfter = isCredsMode
          ? Boolean(credsTrimmed)
          : isLocalEndpoint || Boolean(formApiKey.trim() || (targetExisting?.api_key || '').trim())

        const baseActive = getEffectiveActiveList(current)
        const wasActive = baseActive.some((n) => n.toLowerCase() === formName.trim().toLowerCase())
        const wasDisabledByFailedModels =
          !wasActive && hasZeroAvailableModelsAfterTest(existingModels, targetExisting?.model_status)
        const shouldEnableAfterEdit =
          !forceDisabled &&
          hasCredsAfter &&
          (wasActive ||
            !hadCredsBefore ||
            (editAuthChanged && effectiveVerifiedKind === 'healthy' && wasDisabledByFailedModels))
        const updatedActive = shouldEnableAfterEdit
          ? wasActive
            ? current.active_providers
            : [...baseActive, formName.trim()]
          : baseActive.filter((n) => n.toLowerCase() !== formName.trim().toLowerCase())

        const newConfig: GatewayConfig = {
          ...current,
          providers: updatedProviders,
          ...(updatedActive !== undefined ? { active_providers: updatedActive } : {}),
        }

        await api.saveConfig(newConfig)
        clearRowTestResult(formName.trim())
        await loadConfigData(true)
        setNewModelInput('')
        setSaveAuthFailure(null)
        setVerifiedAuth(null)
        initialEditAuthRef.current = null
        inlineEditProviderRef.current = ''
        setIsInlineEditing(false)
        showToast(
          forceDisabled
            ? t('providers.toast_saved_as_disabled', { name: formName.trim() })
            : t('providers.toast_update_success', { name: formName.trim() }),
          forceDisabled ? 'info' : 'success'
        )
        // If the user just added credentials to a 0-model provider, immediately fetch
        // its upstream models and run a quick verification so the flow never stalls.
        if (shouldEnableAfterEdit && existingModels.length === 0) {
          const savedProv = updatedProviders.find((p) => p.name === formName.trim())
          if (savedProv) {
            void handleCardFetchModels(savedProv)
          }
        }
      } else {
        const nowTs = Math.floor(Date.now() / 1000)
        const preserveUnselectedInAdd = modelViewMode === 'pills' && modelPills.length > 0
        const finalAddModels = preserveUnselectedInAdd
          ? Array.from(new Set([...modelPills.map((pill) => pill.name), ...pendingNewNames]))
          : selectedCandidateModels
        const allowedAddSet = new Set(finalAddModels)
        const mergedAdd: Record<string, any> = {}
        const sourcePills = preserveUnselectedInAdd ? modelPills : selectedModelPills
        sourcePills.forEach((pill) => {
          if (!allowedAddSet.has(pill.name)) return
          const fresh = freshProbes[pill.name]
          const effStatus = fresh ? fresh.status : pill.status
          const effLatency = fresh ? fresh.latency : pill.latency
          const effError = fresh ? fresh.error : pill.error
          const probedNow = Boolean(fresh || pill.probedInSession)
          if (preserveUnselectedInAdd && !isPillSelected(pill)) {
            const wasHealthy = effStatus === 'success'
            mergedAdd[pill.name] = {
              available: wasHealthy,
              disabled: true,
              latency_ms: effLatency,
              error: wasHealthy ? undefined : effError,
              updated_at: probedNow ? nowTs : undefined,
            }
          } else if (effStatus === 'success') {
            mergedAdd[pill.name] = {
              available: true,
              latency_ms: effLatency,
              updated_at: nowTs,
            }
          } else if (effStatus === 'error') {
            mergedAdd[pill.name] = {
              available: false,
              error: effError,
              updated_at: nowTs,
            }
          }
        })
        Object.entries(freshProbes).forEach(([mName, fresh]) => {
          if (!allowedAddSet.has(mName) || mergedAdd[mName]) return
          if (fresh.status === 'success') {
            mergedAdd[mName] = {
              available: true,
              latency_ms: fresh.latency,
              updated_at: nowTs,
            }
          } else {
            mergedAdd[mName] = {
              available: false,
              error: fresh.error,
              updated_at: nowTs,
            }
          }
        })
        const mergedAddStatus = Object.keys(mergedAdd).length > 0 ? mergedAdd : undefined

        const selectedAddStatuses = selectedCandidateModels.map((m) => {
          if (freshProbes[m]) return freshProbes[m].status
          const st = mergedAddStatus?.[m]
          if (!st) return 'idle'
          return st.available ? 'success' : 'error'
        })
        const testedAddStatuses = selectedAddStatuses.filter((s) => s === 'success' || s === 'error')
        const allTestedAddUnavailable =
          testedAddStatuses.length > 0 && testedAddStatuses.every((s) => s === 'error')
        const zeroAvailOnAdd =
          allTestedAddUnavailable || hasZeroAvailableModelsAfterTest(finalAddModels, mergedAddStatus)
        const shouldSaveDisabled = forceDisabled || !formEnabled || zeroAvailOnAdd
        const newProvider: ProviderConfig = {
          name: formName.trim(),
          ...(formLabel.trim() ? { label: formLabel.trim() } : {}),
          type: formType,
          ...(isVertex ? { auth_type: formAuthType } : {}),
          base_url: isCredsMode ? undefined : (formBaseURL.trim() || undefined),
          project_id: isVertex ? (resolvedProjectId || undefined) : undefined,
          ...(isVertex && formLocation.trim() ? { location: formLocation.trim() } : {}),
          api_key: isCredsMode ? '' : formApiKey.trim(),
          ...(isCredsMode ? { credentials_json: credsTrimmed } : {}),
          models: finalAddModels,
          model_status: mergedAddStatus,
          ...(formModelsFetchedAt ? { models_fetched_at: formModelsFetchedAt } : {}),
        }

        const updatedProviders = [...(current.providers || []), newProvider]
        const baseActive = getEffectiveActiveList(current)
        const updatedActive = shouldSaveDisabled
          ? baseActive.filter((n) => n.toLowerCase() !== newProvider.name.toLowerCase())
          : baseActive.some((n) => n.toLowerCase() === newProvider.name.toLowerCase())
            ? baseActive
            : [...baseActive, newProvider.name]

        const newConfig: GatewayConfig = {
          ...current,
          providers: updatedProviders,
          active_providers: updatedActive
        }

        await api.saveConfig(newConfig)
        clearRowTestResult(formName.trim())
        await loadConfigData(true)
        setSelectedId('')
        setNewModelInput('')
        setSaveAuthFailure(null)
        setVerifiedAuth(null)
        setIsAddModalOpen(false)
        showToast(
          forceDisabled || (!formEnabled && !zeroAvailOnAdd)
            ? t('providers.toast_saved_as_disabled', { name: newProvider.name })
            : zeroAvailOnAdd
              ? t('providers.toast_save_status_disabled', { name: newProvider.name })
              : t('providers.toast_add_success', { name: newProvider.name }),
          shouldSaveDisabled ? 'info' : 'success'
        )
      }
      setFormName('')
      setFormAuthType('api_key')
      setFormBaseURL('')
      setFormApiKey('')
      setFormCredentialsJSON('')
      setFormProjectID('')
      setFormLocation('')
      setFormModels('')
      setModelPills([])
      setFormModelsFetchedAt(undefined)
      setModalSelectorResetNonce((n) => n + 1)
    } catch (err: any) {
      showToast(t('providers.toast_save_failed', { error: err.message || t('providers.gateway_error_hint') }), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const handleSaveUpstream = (e: React.FormEvent) => {
    e.preventDefault()
    void saveUpstream()
  }

  return (
    <div className="space-y-5 pb-8 relative">
      {toastMsg && !isAddModalOpen && !selectedProvider && (
        <div className="fixed top-4 left-1/2 -translate-x-1/2 z-[9999] max-w-lg w-auto pointer-events-none animate-in fade-in slide-in-from-top-2 duration-200">
          <div
            className={`flex items-center gap-2 px-4 py-2.5 rounded-xl shadow-2xl border text-xs font-semibold backdrop-blur-md ${toastMsg.type === 'error'
              ? 'bg-rose-50/95 text-label-rose-700 border-rose-200 shadow-rose-900/15'
              : toastMsg.type === 'info'
                ? 'bg-amber-50/95 text-label-amber-800 border-amber-200 shadow-amber-900/15'
                : 'bg-emerald-50/95 text-label-emerald-800 border-emerald-200 shadow-emerald-900/15'
              }`}
          >
            {toastMsg.type === 'error' ? (
              <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
            ) : toastMsg.type === 'info' ? (
              <Info className="w-4 h-4 text-label-amber-600 shrink-0" />
            ) : (
              <Check className="w-4 h-4 text-label-emerald-600 shrink-0" />
            )}
            <span>{toastMsg.text}</span>
          </div>
        </div>
      )}

      {(() => {
        const isCloud = (p: ProviderItem) =>
          p.source === 'freellm_vault' || p.source === 'freellm_curated'
        const isProviderEnabled = (p: ProviderItem) =>
          p.hasCredentials !== false && Boolean(p.enabled)
        const needsProviderVerification = (p: ProviderItem) =>
          p.enabledChatCount > 0 ? p.verifiedChatCount === 0 : p.verifiedModelsCount === 0
        const isProviderNeedsRetry = (p: ProviderItem) => {
          if (!isProviderEnabled(p)) return false
          const live = rowTestResults[p.id]
          if (live?.status === 'fail') return true
          if (live?.status === 'ok') return false
          return needsProviderVerification(p) && p.totalModelsCount > 0 && (p.status === 'error' || Boolean(p.lastError))
        }
        const classifyRowFailure = (errMsg?: string): 'timeout' | 'rate_limit' | 'auth' | 'other' => {
          const s = (errMsg || '').toLowerCase()
          if (
            s.includes('timed out') ||
            s.includes('timeout') ||
            s.includes('deadline exceeded') ||
            s.includes('connection reset') ||
            s.includes('eof') ||
            s.includes('network') ||
            s.includes('dial tcp') ||
            s.includes('tls handshake')
          ) {
            return 'timeout'
          }
          if (s.includes('429') || s.includes('rate limit') || s.includes('too many requests')) {
            return 'rate_limit'
          }
          if (
            s.includes('401') ||
            s.includes('402') ||
            s.includes('403') ||
            s.includes('unauthorized') ||
            s.includes('forbidden') ||
            s.includes('invalid api key') ||
            s.includes('payment required') ||
            s.includes('insufficient')
          ) {
            return 'auth'
          }
          return 'other'
        }
        const hasTimestamp = (ts?: string) =>
          Boolean(ts && ts !== '—' && ts !== '-' && ts !== t('providers.status_untested'))
        const cloudCount = providers.filter(isCloud).length
        const localCount = providers.length - cloudCount
        const sourceProviders = providers.filter((p) => {
          if (sourceFilter === 'cloud') return isCloud(p)
          if (sourceFilter === 'local') return !isCloud(p)
          return true
        })
        const availableCount = sourceProviders.filter(isProviderEnabled).length
        const unavailableCount = sourceProviders.length - availableCount
        const needsRetryIds = sourceProviders.filter(isProviderNeedsRetry).map((p) => p.id)
        const effectiveAvailabilityFilter =
          availabilityFilter === 'needs_retry' && needsRetryIds.length === 0
            ? 'available'
            : availabilityFilter
        const unavailableTestableIds = sourceProviders
          .filter((p) => !isProviderEnabled(p) && p.hasCredentials !== false)
          .map((p) => p.id)
        const visibleProviders = sourceProviders
          .filter((p) => {
            if (effectiveAvailabilityFilter === 'available') return isProviderEnabled(p)
            if (effectiveAvailabilityFilter === 'unavailable') return !isProviderEnabled(p)
            if (effectiveAvailabilityFilter === 'needs_retry') return isProviderNeedsRetry(p)
            return true
          })
          .sort((a, b) => {
            if (effectiveAvailabilityFilter === 'available') {
              const aRetry = isProviderNeedsRetry(a) ? 0 : 1
              const bRetry = isProviderNeedsRetry(b) ? 0 : 1
              if (aRetry !== bRetry) return aRetry - bRetry
            }
            const nameCmp = (a.name || a.id).localeCompare(b.name || b.id, undefined, {
              sensitivity: 'base',
              numeric: true,
            })
            return nameCmp !== 0 ? nameCmp : a.id.localeCompare(b.id)
          })
        const availabilityTabs: Array<{
          key: 'all' | 'available' | 'unavailable'
          label: string
          count: number
          dotClass?: string
        }> = [
            { key: 'all', label: t('providers.filter_all'), count: sourceProviders.length },
            {
              key: 'available',
              label: t('providers.tab_enabled'),
              count: availableCount,
              dotClass: 'bg-emerald-500',
            },
            {
              key: 'unavailable',
              label: t('providers.tab_inactive'),
              count: unavailableCount,
              dotClass: 'bg-slate-400',
            },
          ]
        const untestedEnabledIds = sourceProviders
          .filter((p) => {
            if (!p.enabled || p.hasCredentials === false) return false
            if (p.modelsCount <= 0 || !needsProviderVerification(p)) return false
            if (p.status === 'error' || Boolean(p.lastError)) return false
            const live = rowTestResults[p.id]
            if (live?.status === 'testing' || live?.status === 'ok' || live?.status === 'fail') return false
            if (autoVerifyingSet.has(p.id.toLowerCase())) return false
            return true
          })
          .map((p) => p.id)
        const visibleIds = visibleProviders.map((p) => p.id)
        const testableVisibleIds = visibleProviders
          .filter((p) => p.hasCredentials !== false)
          .map((p) => p.id)
        const testableSet = new Set(testableVisibleIds)
        const selectedVisibleIds = visibleIds.filter((id) => checkedProviderIds.includes(id))
        const selectedTestableIds = selectedVisibleIds.filter((id) => testableSet.has(id))
        const allVisibleSelected =
          visibleIds.length > 0 && selectedVisibleIds.length === visibleIds.length
        const someVisibleSelected = selectedVisibleIds.length > 0 && !allVisibleSelected
        const batchTargetIds = selectedVisibleIds.length > 0 ? selectedTestableIds : testableVisibleIds
        const tabs: Array<{ key: 'all' | 'local' | 'cloud'; label: string; count: number }> = [
          { key: 'all', label: t('providers.filter_all'), count: providers.length },
          { key: 'local', label: t('providers.filter_local'), count: localCount },
          { key: 'cloud', label: t('providers.filter_cloud'), count: cloudCount },
        ]

        return (
          <>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('providers.title')}</h2>
                <p className="text-xs text-label-slate-500 mt-0.5">{t('providers.subtitle')}</p>
              </div>

              <div className="flex items-center gap-2.5 flex-wrap">
                {selectedVisibleIds.length > 0 && !bulkTesting && (
                  <button
                    type="button"
                    disabled={isSaving}
                    onClick={() => setBulkDeleteConfirmIds(selectedVisibleIds)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-rose-200 bg-rose-50 hover:bg-rose-100 text-label-rose-700 text-xs font-semibold transition-all cursor-pointer whitespace-nowrap disabled:opacity-45 disabled:cursor-not-allowed"
                  >
                    <Trash2 className="w-3.5 h-3.5 shrink-0" />
                    <span>{t('providers.btn_delete_selected', { count: selectedVisibleIds.length })}</span>
                  </button>
                )}
                {bulkTesting ? (
                  <button
                    type="button"
                    onClick={() => {
                      bulkAbortRef.current = true
                    }}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-amber-50 hover:bg-amber-100 border border-amber-200 text-label-amber-800 text-xs font-semibold transition-all cursor-pointer whitespace-nowrap"
                    title={t('providers.btn_stop_test')}
                  >
                    <Loader2 className="w-3.5 h-3.5 animate-spin text-label-amber-600 shrink-0" />
                    <span>
                      {t('providers.btn_testing_progress', {
                        done: bulkProgress?.done ?? 0,
                        total: bulkProgress?.total ?? 0,
                      })}
                    </span>
                    <span className="text-[10px] px-1.5 py-0.2 rounded bg-amber-200/70 text-label-amber-900">
                      {t('providers.btn_stop_test')}
                    </span>
                  </button>
                ) : (
                  <div className="relative group">
                    <button
                      type="button"
                      disabled={batchTargetIds.length === 0}
                      onClick={() => void handleBulkTestProviders(batchTargetIds)}
                      className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border text-xs font-semibold transition-all cursor-pointer whitespace-nowrap disabled:opacity-45 disabled:cursor-not-allowed ${selectedTestableIds.length > 0
                        ? 'bg-violet-50 hover:bg-violet-100 border-violet-200 text-label-violet-700'
                        : 'bg-panel hover:bg-slate-50 border-slate-200 text-label-slate-700 shadow-2xs'
                        }`}
                    >
                      <Wifi className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      <span>
                        {selectedVisibleIds.length > 0
                          ? t('providers.btn_test_selected', { count: selectedTestableIds.length })
                          : t('providers.btn_test_all', { count: testableVisibleIds.length })}
                      </span>
                    </button>
                    <div
                      role="tooltip"
                      className="pointer-events-none opacity-0 translate-y-0.5 group-hover:opacity-100 group-hover:translate-y-0 transition-all duration-150 absolute top-full left-1/2 -translate-x-1/2 mt-2 w-64 rounded-xl bg-slate-900/95 text-white px-3 py-2 shadow-xl z-40 text-left"
                    >
                      <p className="text-[11px] font-semibold leading-snug text-white">
                        {t('providers.tip_bulk_test_title')}
                      </p>
                      <p className="text-[10px] leading-relaxed text-zinc-400 mt-1">
                        {t('providers.tip_bulk_test')}
                      </p>
                    </div>
                  </div>
                )}

                <div
                  role="tablist"
                  aria-label={t('providers.title')}
                  className="inline-flex items-center gap-1 p-1 rounded-full bg-slate-100/90 border border-slate-200/80"
                >
                  {tabs.map((tab) => {
                    const active = sourceFilter === tab.key
                    return (
                      <button
                        key={tab.key}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        onClick={() => setSourceFilter(tab.key)}
                        className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-xs font-medium transition-all cursor-pointer ${active
                          ? 'bg-violet-600 text-white shadow-xs'
                          : 'text-label-slate-600 hover:text-label-slate-900 hover:bg-panel/70'
                          }`}
                      >
                        <span>{tab.label}</span>
                        <span
                          className={`text-[10px] font-mono px-1.5 py-0.2 rounded-full ${active ? 'bg-white/20 text-white' : 'bg-slate-200/80 text-label-slate-500'
                            }`}
                        >
                          {tab.count}
                        </span>
                      </button>
                    )
                  })}
                </div>

                {onOpenCloudImport && (
                  <div ref={cloudImportMenuRef} className="relative">
                    <button
                      type="button"
                      onClick={() => setCloudImportMenuOpen((prev) => !prev)}
                      className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 hover:border-violet-200 text-label-slate-700 text-xs font-semibold shadow-2xs transition-all cursor-pointer whitespace-nowrap"
                    >
                      <Cloud className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      <span>{t('cloud.import_btn')}</span>
                      {cloudHintCue && (
                        <span
                          className="w-1.5 h-1.5 rounded-full bg-violet-500 shrink-0"
                          aria-hidden="true"
                        />
                      )}
                      <ChevronDown className={`w-3.5 h-3.5 text-label-slate-400 transition-transform ${cloudImportMenuOpen ? 'rotate-180' : ''}`} />
                    </button>
                    {cloudImportMenuOpen && (
                      <div
                        role="menu"
                        className="absolute right-0 mt-1.5 w-64 rounded-xl border border-slate-200 bg-panel shadow-xl py-1.5 z-40 animate-in fade-in duration-100"
                      >
                        <div role="none" className="flex items-start hover:bg-violet-50/70 transition-colors">
                          <button
                            type="button"
                            role="menuitem"
                            onClick={() => {
                              setCloudImportMenuOpen(false)
                              onOpenCloudImport('vault')
                            }}
                            className="flex-1 min-w-0 px-3.5 py-2.5 text-left cursor-pointer flex items-start gap-2.5"
                          >
                            <KeyRound className="w-4 h-4 text-label-violet-600 shrink-0 mt-0.5" />
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center gap-1.5">
                                <span className="text-xs font-semibold text-label-slate-800 truncate">{t('cloud.panel_vault')}</span>
                                {cloudHintCue?.reason === 'vault_limit' && (
                                  <span className="shrink-0 px-1.5 py-0.5 rounded-md bg-violet-100 text-label-violet-700 text-[9.5px] font-semibold leading-none">
                                    {t('cloud.hint_pill_cap')}
                                  </span>
                                )}
                              </div>
                              <div className="text-[11px] text-label-slate-400 mt-0.5">{t('cloud.import_vault_desc')}</div>
                            </div>
                          </button>
                          {cloudHintCue?.reason === 'vault_limit' && onDismissCloudHint && (
                            <button
                              type="button"
                              role="menuitem"
                              title={t('cloud.hint_dismiss')}
                              aria-label={t('cloud.hint_dismiss')}
                              onClick={(e) => {
                                e.stopPropagation()
                                onDismissCloudHint()
                              }}
                              className="mt-2 mr-2 p-1 rounded-md text-label-slate-400 hover:text-label-slate-700 hover:bg-violet-100/80 transition-colors shrink-0 cursor-pointer"
                            >
                              <X className="w-3 h-3" />
                            </button>
                          )}
                        </div>
                        <div role="none" className="flex items-start hover:bg-violet-50/70 transition-colors">
                          <button
                            type="button"
                            role="menuitem"
                            onClick={() => {
                              setCloudImportMenuOpen(false)
                              onOpenCloudImport('catalog')
                            }}
                            className="flex-1 min-w-0 px-3.5 py-2.5 text-left cursor-pointer flex items-start gap-2.5"
                          >
                            <Cloud className="w-4 h-4 text-label-sky-600 shrink-0 mt-0.5" />
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center gap-1.5">
                                <span className="text-xs font-semibold text-label-slate-800 truncate">{t('cloud.panel_update')}</span>
                                {cloudHintCue?.reason === 'catalog_update' && (
                                  <span className="shrink-0 px-1.5 py-0.5 rounded-md bg-violet-100 text-label-violet-700 text-[9.5px] font-semibold leading-none">
                                    {t('cloud.hint_pill_updates')}
                                  </span>
                                )}
                              </div>
                              <div className="text-[11px] text-label-slate-400 mt-0.5">{t('cloud.import_catalog_desc')}</div>
                            </div>
                          </button>
                          {cloudHintCue?.reason === 'catalog_update' && onDismissCloudHint && (
                            <button
                              type="button"
                              role="menuitem"
                              title={t('cloud.hint_dismiss')}
                              aria-label={t('cloud.hint_dismiss')}
                              onClick={(e) => {
                                e.stopPropagation()
                                onDismissCloudHint()
                              }}
                              className="mt-2 mr-2 p-1 rounded-md text-label-slate-400 hover:text-label-slate-700 hover:bg-violet-100/80 transition-colors shrink-0 cursor-pointer"
                            >
                              <X className="w-3 h-3" />
                            </button>
                          )}
                        </div>
                      </div>
                    )}
                  </div>
                )}

                <button
                  onClick={handleOpenAdd}
                  className="flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-95 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
                >
                  <Plus className="w-4 h-4 stroke-[2.5]" />
                  <span>{t('providers.add_upstream')}</span>
                </button>
              </div>
            </div>

            {frozenProviders.length > 0 && (
              <FrozenProvidersBanner
                frozenProviders={frozenProviders}
                activeProviderCount={providers.filter((p) => p.enabled).length}
                cloudSession={cloudSession}
                onOpenCloudImport={onOpenCloudImport}
                onUnfrozen={(next) => {
                  setFrozenProviders(next)
                  void loadConfigData(true)
                }}
                onAddProvider={handleOpenAdd}
                onNotify={showToast}
                compact
              />
            )}

            <div className="bg-panel rounded-2xl border border-slate-200/80 shadow-xs overflow-hidden">
              {providers.length > 0 && (
                <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2 border-b border-slate-100 bg-slate-50/60">
                  <div className="flex flex-wrap items-center gap-2">
                    <div
                      role="tablist"
                      aria-label={t('providers.filter_availability_label')}
                      className="inline-flex items-center gap-1"
                    >
                      {availabilityTabs.map((tab) => {
                        const active = effectiveAvailabilityFilter === tab.key
                        return (
                          <button
                            key={tab.key}
                            type="button"
                            role="tab"
                            aria-selected={active}
                            onClick={() => setAvailabilityFilter(tab.key)}
                            className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer border ${active
                              ? 'bg-panel text-label-slate-900 border-slate-200/90 shadow-2xs font-semibold'
                              : 'border-transparent text-label-slate-500 hover:text-label-slate-800 hover:bg-panel/60'
                              }`}
                          >
                            {tab.dotClass && <span className={`w-1.5 h-1.5 rounded-full ${tab.dotClass}`} />}
                            <span>{tab.label}</span>
                            <span
                              className={`text-[10px] font-mono px-1.5 py-0.2 rounded-md ${active ? 'bg-slate-100 text-label-slate-700' : 'text-label-slate-400'
                                }`}
                            >
                              {tab.count}
                            </span>
                          </button>
                        )
                      })}
                    </div>
                    {needsRetryIds.length > 0 && (
                      <>
                        <span className="h-3.5 w-px bg-slate-200" aria-hidden="true" />
                        <button
                          type="button"
                          onClick={() =>
                            setAvailabilityFilter(
                              effectiveAvailabilityFilter === 'needs_retry' ? 'available' : 'needs_retry'
                            )
                          }
                          className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11px] font-semibold border transition-all cursor-pointer whitespace-nowrap ${effectiveAvailabilityFilter === 'needs_retry'
                            ? 'bg-amber-100 text-label-amber-900 border-amber-300 shadow-2xs'
                            : 'bg-amber-50 hover:bg-amber-100/80 text-label-amber-800 border-amber-200/90'
                            }`}
                        >
                          <AlertCircle className="w-3 h-3 shrink-0" />
                          <span>{t('providers.pill_needs_retry')}</span>
                          <span className="text-[10px] font-mono px-1.5 py-0.2 rounded-full bg-amber-200/70 text-label-amber-900">
                            {needsRetryIds.length}
                          </span>
                        </button>
                      </>
                    )}
                  </div>
                  {effectiveAvailabilityFilter === 'needs_retry' && needsRetryIds.length > 0 && !bulkTesting ? (
                    <div className="inline-flex flex-wrap items-center gap-2 text-[11.5px] text-label-amber-800">
                      <span>{t('providers.needs_retry_bar_hint', { count: needsRetryIds.length })}</span>
                      <button
                        type="button"
                        onClick={() => void handleBulkTestProviders(needsRetryIds)}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-amber-100 hover:bg-amber-200/80 border border-amber-300 text-label-amber-900 text-[11px] font-semibold transition-colors cursor-pointer whitespace-nowrap"
                      >
                        <Wifi className="w-3 h-3 shrink-0" />
                        <span>{t('providers.btn_retry_all_failed', { count: needsRetryIds.length })}</span>
                      </button>
                    </div>
                  ) : (
                    untestedEnabledIds.length > 0 && !bulkTesting && (
                      <div
                        data-testid="providers-untested-nudge"
                        className="inline-flex flex-wrap items-center gap-2 text-[11.5px] text-label-slate-600"
                      >
                        <span className="inline-flex items-center gap-1.5">
                          <span className="w-1.5 h-1.5 rounded-full bg-amber-400 shrink-0" />
                          <span>{t('providers.untested_bar_hint', { count: untestedEnabledIds.length })}</span>
                        </span>
                        <button
                          type="button"
                          onClick={() => void handleBulkTestProviders(untestedEnabledIds)}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-violet-50 hover:bg-violet-100 border border-violet-200/80 text-label-violet-700 text-[11px] font-semibold transition-colors cursor-pointer whitespace-nowrap"
                        >
                          <Wifi className="w-3 h-3 shrink-0" />
                          <span>{t('providers.btn_test_untested', { count: untestedEnabledIds.length })}</span>
                        </button>
                      </div>
                    )
                  )}
                </div>
              )}
              <div className="overflow-auto max-h-[calc(100vh-168px)]">
                <table className="w-full text-left text-xs">
                  <thead className="sticky top-0 z-10 bg-slate-50 shadow-[0_1px_0_0_rgb(241,245,249)]">
                    <tr className="text-[11px] text-label-slate-400 font-medium whitespace-nowrap">
                      <th className="py-3 pl-4 pr-1 w-9">
                        <Checkbox
                          disabled={bulkTesting || visibleIds.length === 0}
                          checked={allVisibleSelected}
                          indeterminate={someVisibleSelected}
                          onChange={(checked) => {
                            if (checked) {
                              setCheckedProviderIds((prev) => Array.from(new Set([...prev, ...visibleIds])))
                            } else {
                              const removeSet = new Set(visibleIds)
                              setCheckedProviderIds((prev) => prev.filter((id) => !removeSet.has(id)))
                            }
                          }}
                          ariaLabel={t('providers.tip_select_all_testable')}
                        />
                      </th>
                      <th className="py-3 px-4">{t('providers.col_name')}</th>
                      <th className="py-3 px-4">{t('providers.col_type')}</th>
                      <th className="py-3 px-4">{t('providers.col_enabled')}</th>
                      <th className="py-3 px-4 text-center">{t('providers.col_usable_models')}</th>
                      <th className="py-3 px-4">{t('providers.col_connection')}</th>
                      <th className="py-3 px-5 text-right">{t('providers.col_actions')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100">
                    {loadingConfig ? (
                      <tr>
                        <td colSpan={7} className="py-10 text-center text-label-slate-400">
                          <div className="inline-flex items-center gap-2">
                            <Loader2 className="w-4 h-4 animate-spin text-label-violet-600" />
                            <span>{t('common.loading')}</span>
                          </div>
                        </td>
                      </tr>
                    ) : configLoadError ? (
                      <tr>
                        <td colSpan={7} className="py-10 text-center text-label-rose-600 space-y-2.5">
                          <div>{configLoadError}</div>
                          <button
                            type="button"
                            onClick={() => {
                              setLoadingConfig(true)
                              void loadConfigData()
                            }}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-rose-200 bg-rose-50 hover:bg-rose-100 text-xs font-semibold text-label-rose-700 transition-colors cursor-pointer"
                          >
                            <RefreshCw className="w-3.5 h-3.5" />
                            <span>{t('common.refresh')}</span>
                          </button>
                        </td>
                      </tr>
                    ) : providers.length === 0 ? (
                      <tr>
                        <td colSpan={7} className="py-10 px-6 text-center">
                          <div className="max-w-xl mx-auto space-y-4">
                            <div className="w-10 h-10 rounded-2xl bg-violet-50/90 dark:bg-violet-500/15 border border-violet-200/75 dark:border-violet-400/25 flex items-center justify-center mx-auto">
                              <Server className="w-5 h-5 text-label-violet-600" />
                            </div>
                            <div className="space-y-1">
                              <h3 className="text-sm font-semibold text-label-slate-900">
                                {t('providers.empty_available_title')}
                              </h3>
                              <p className="text-xs text-label-slate-500 leading-relaxed">
                                {t('providers.empty_no_providers_desc')}
                              </p>
                            </div>
                            <div className="flex items-center justify-center gap-2 flex-wrap">
                              <button
                                type="button"
                                onClick={handleOpenAdd}
                                className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                              >
                                <Plus className="w-3.5 h-3.5" />
                                <span>{t('providers.add_upstream')}</span>
                              </button>
                              {onOpenCloudImport && (
                                <button
                                  type="button"
                                  onClick={() => onOpenCloudImport('catalog')}
                                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 text-label-slate-700 text-xs font-medium transition-all cursor-pointer shadow-2xs"
                                >
                                  <Cloud className="w-3.5 h-3.5 text-label-slate-500" />
                                  <span>{t('providers.empty_cloud_import')}</span>
                                </button>
                              )}
                            </div>
                            <FreeProviderQuickBar campaign="providers_empty_guide" compact className="text-left" />
                          </div>
                        </td>
                      </tr>
                    ) : null}
                    {!loadingConfig && !configLoadError && providers.length > 0 && visibleProviders.length === 0 ? (
                      <tr>
                        <td colSpan={7} className="py-12 px-6 text-center">
                          {availabilityFilter === 'available' ? (
                            <div className="max-w-xl mx-auto space-y-3.5">
                              <div className="w-10 h-10 rounded-2xl bg-slate-100/90 dark:bg-white/10 border border-slate-200/80 dark:border-white/10 flex items-center justify-center mx-auto">
                                <Wifi className="w-4.5 h-4.5 text-label-slate-500" />
                              </div>
                              <div className="space-y-1">
                                <h3 className="text-sm font-semibold text-label-slate-900">
                                  {t('providers.empty_available_title')}
                                </h3>
                                <p className="text-xs text-label-slate-500 leading-relaxed">
                                  {unavailableTestableIds.length > 0
                                    ? t('providers.empty_available_with_testable_desc', {
                                      total: unavailableCount,
                                      testable: unavailableTestableIds.length,
                                    })
                                    : unavailableCount > 0
                                      ? t('providers.empty_available_with_unconfigured_desc', {
                                        total: unavailableCount,
                                      })
                                      : t('providers.empty_available_source_desc')}
                                </p>
                              </div>
                              <div className="flex items-center justify-center gap-2 flex-wrap pt-1">
                                {unavailableTestableIds.length > 0 ? (
                                  <>
                                    <button
                                      type="button"
                                      disabled={bulkTesting}
                                      onClick={() => {
                                        setAvailabilityFilter('unavailable')
                                        void handleBulkTestProviders(unavailableTestableIds)
                                      }}
                                      className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
                                    >
                                      <Wifi className="w-3.5 h-3.5" />
                                      <span>
                                        {t('providers.btn_test_existing_channels', {
                                          count: unavailableTestableIds.length,
                                        })}
                                      </span>
                                    </button>
                                    <button
                                      type="button"
                                      onClick={() => setAvailabilityFilter('unavailable')}
                                      className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 text-label-slate-700 text-xs font-medium transition-all cursor-pointer shadow-2xs"
                                    >
                                      <span>
                                        {t('providers.btn_view_existing_channels', {
                                          count: unavailableCount,
                                        })}
                                      </span>
                                    </button>
                                  </>
                                ) : unavailableCount > 0 ? (
                                  <button
                                    type="button"
                                    onClick={() => setAvailabilityFilter('unavailable')}
                                    className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                                  >
                                    <KeyRound className="w-3.5 h-3.5" />
                                    <span>
                                      {t('providers.btn_configure_existing_channels', {
                                        count: unavailableCount,
                                      })}
                                    </span>
                                  </button>
                                ) : (
                                  <button
                                    type="button"
                                    onClick={() => setSourceFilter('all')}
                                    className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                                  >
                                    <span>{t('providers.filter_all')}</span>
                                  </button>
                                )}
                                <button
                                  type="button"
                                  onClick={handleOpenAdd}
                                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 text-label-slate-700 text-xs font-medium transition-all cursor-pointer shadow-2xs"
                                >
                                  <Plus className="w-3.5 h-3.5 text-label-slate-500" />
                                  <span>{t('providers.add_upstream')}</span>
                                </button>
                              </div>
                              <FreeProviderQuickBar campaign="providers_empty_guide" compact className="text-left" />
                            </div>
                          ) : (
                            <div className="space-y-2.5 text-label-slate-400">
                              <div>{t('providers.empty_filtered')}</div>
                              <button
                                type="button"
                                onClick={() => {
                                  setSourceFilter('all')
                                  setAvailabilityFilter('all')
                                }}
                                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full border border-slate-200 bg-slate-50 hover:bg-slate-100 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer"
                              >
                                {t('providers.filter_all')}
                              </button>
                            </div>
                          )}
                        </td>
                      </tr>
                    ) : (
                      visibleProviders.map((p) => {
                        const isSelected = p.id === selectedId
                        const isChecked = checkedProviderIds.includes(p.id)
                        const liveRes = rowTestResults[p.id]
                        return (
                          <tr
                            key={p.id}
                            tabIndex={0}
                            onKeyDown={e => {
                              if (e.key === 'Enter' && e.target === e.currentTarget) {
                                lastRowWasKeyboard.current = true
                                lastRow.current = e.currentTarget
                                setSelectedId(p.id)
                              }
                            }}
                            onClick={event => {
                              lastRowWasKeyboard.current = false
                              lastRow.current = event.currentTarget
                              setSelectedId(p.id)
                            }}
                            className={`group cursor-pointer transition-colors outline-none focus:outline-none focus-visible:bg-violet-50/60 focus-visible:shadow-[inset_3px_0_0_0_var(--color-violet-500)] ${isSelected ? 'bg-violet-50/70 shadow-[inset_3px_0_0_0_var(--color-violet-500)]' : isChecked ? 'bg-violet-50/25 hover:bg-violet-50/40' : 'hover:bg-slate-50/70'
                              }`}
                          >
                            <td className="py-3.5 pl-4 pr-1 w-9" onClick={(e) => e.stopPropagation()}>
                              <Checkbox
                                disabled={bulkTesting}
                                checked={isChecked}
                                onChange={(checked) => {
                                  if (checked) {
                                    setCheckedProviderIds((prev) => (prev.includes(p.id) ? prev : [...prev, p.id]))
                                  } else {
                                    setCheckedProviderIds((prev) => prev.filter((id) => id !== p.id))
                                  }
                                }}
                                ariaLabel={`${t('providers.tip_select_for_test')} · ${p.name}`}
                              />
                            </td>
                            <td className="py-3.5 px-4">
                              <div className="flex items-center gap-3">
                                {p.icon}
                                <span className="font-semibold text-label-slate-800 text-xs">{p.name}</span>
                              </div>
                            </td>
                            <td className="py-3.5 px-4">
                              <div className="flex items-center gap-1.5 flex-wrap">
                                <span className="px-2.5 py-1 rounded-full text-[11px] font-medium bg-sky-50 text-label-sky-700 border border-sky-100">
                                  {p.type}
                                </span>
                                {(p.source === 'manual' || p.source === 'imported') && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-slate-50 text-label-slate-500 border border-slate-200">
                                    {t(p.source === 'imported' ? 'cloud.source_imported' : 'cloud.source_local')}
                                  </span>
                                )}
                                {p.source === 'freellm_curated' && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-emerald-50 text-label-emerald-700 border border-emerald-200/70">
                                    FreeLLM Curated
                                  </span>
                                )}
                                {p.source === 'freellm_vault' && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-indigo-50 text-label-indigo-700 border border-indigo-200/70">
                                    FreeLLM Vault
                                  </span>
                                )}
                                {p.isGcp && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-violet-50 text-label-violet-700 border border-violet-200/70">
                                    {p.authType === 'credentials_json'
                                      ? t('providers.badge_service_account')
                                      : t('providers.badge_api_key')}
                                  </span>
                                )}
                                {p.isGcp && p.location && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-mono font-medium bg-slate-100 text-label-slate-600 border border-slate-200/70">
                                    {p.location}
                                  </span>
                                )}
                              </div>
                            </td>
                            <td className="py-3.5 px-4 whitespace-nowrap" onClick={(e) => e.stopPropagation()}>
                              <div className="flex items-center gap-2 flex-nowrap">
                                <label
                                  className="relative inline-flex items-center cursor-pointer shrink-0"
                                  title={
                                    p.hasCredentials === false
                                      ? t('providers.toast_need_api_key_before_enable')
                                      : p.enabled !== false
                                        ? t('providers.tip_disable_account')
                                        : t('providers.tip_enable_account')
                                  }
                                >
                                  <input
                                    type="checkbox"
                                    checked={p.hasCredentials !== false && p.enabled !== false}
                                    disabled={isSaving}
                                    onChange={(e) => handleToggleProviderEnabled(p.id, e.target.checked)}
                                    className="sr-only peer"
                                  />
                                  <div className={`w-8 h-4.5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-3.5 after:w-3.5 after:transition-all peer-checked:bg-emerald-500 ${p.hasCredentials === false ? 'opacity-50' : ''}`}></div>
                                </label>
                                {p.hasCredentials === false && (
                                  <button
                                    type="button"
                                    onClick={() => handleOpenEdit(p.id, { focusApiKey: !p.isGcp })}
                                    className="px-1.5 py-0.5 rounded-md bg-amber-50 hover:bg-amber-100 text-label-amber-700 border border-amber-200/80 text-[10px] font-medium transition-colors cursor-pointer whitespace-nowrap"
                                  >
                                    {p.isGcp ? t('providers.badge_configure_credentials') : t('providers.badge_missing_key')}
                                  </button>
                                )}
                                {(() => {
                                  const fp = frozenProviders.find(
                                    (f) => f.provider.toLowerCase() === p.id.toLowerCase()
                                  )
                                  if (!fp || !p.enabled) return null
                                  const rem = formatFreezeRemaining(fp.remaining_ms, t)
                                  const clock = formatResumeClock(fp.until_unix_ms, t)
                                  return (
                                    <span
                                      title={
                                        clock
                                          ? t('frozen.chip_remaining_clock', { remaining: rem, time: clock })
                                          : rem
                                      }
                                      className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-amber-50 text-label-amber-800 border border-amber-200/80 text-[10px] font-medium whitespace-nowrap"
                                    >
                                      <Snowflake className="w-2.5 h-2.5 text-label-amber-600 shrink-0" />
                                      <span>{t('frozen.badge_paused_short', { remaining: rem })}</span>
                                      <button
                                        type="button"
                                        disabled={unfreezingProvider === p.id}
                                        onClick={async () => {
                                          setUnfreezingProvider(p.id)
                                          try {
                                            const res = await api.unfreezeProvider(p.id)
                                            setFrozenProviders(res?.frozen_providers || [])
                                            showToast(t('frozen.toast_unfrozen', { provider: p.name }), 'success')
                                            void loadConfigData(true)
                                          } catch (err: any) {
                                            showToast(err?.message || t('frozen.toast_unfreeze_err'), 'error')
                                          } finally {
                                            setUnfreezingProvider(null)
                                          }
                                        }}
                                        className="ml-0.5 px-1.5 py-0.2 rounded bg-amber-600 hover:bg-amber-700 text-white text-[9.5px] font-semibold transition-colors cursor-pointer disabled:opacity-50"
                                      >
                                        {t('frozen.btn_unfreeze_short')}
                                      </button>
                                    </span>
                                  )
                                })()}
                              </div>
                            </td>
                            <td className="py-3.5 px-4 text-center font-mono whitespace-nowrap">
                              <div className="inline-flex items-center justify-center gap-1.5">
                                {p.totalModelsCount === 0 ? (
                                  <span
                                    className="text-label-slate-400 font-normal"
                                    title={t('providers.tip_configure_models')}
                                  >
                                    0
                                  </span>
                                ) : p.verifiedModelsCount > 0 ? (
                                  <span
                                    className="inline-flex items-baseline gap-0.5"
                                    title={t('providers.tip_models_verified', {
                                      verified: p.verifiedModelsCount,
                                      total: p.totalModelsCount,
                                    })}
                                  >
                                    <span
                                      className={
                                        p.verifiedModelsCount < p.totalModelsCount
                                          ? 'font-semibold text-label-emerald-700'
                                          : 'font-semibold text-label-slate-800'
                                      }
                                    >
                                      {p.verifiedModelsCount}
                                    </span>
                                    {p.verifiedModelsCount < p.totalModelsCount && (
                                      <span className="text-[11px] text-label-slate-400 font-normal">
                                        /{p.totalModelsCount}
                                      </span>
                                    )}
                                  </span>
                                ) : (
                                  <span
                                    className="inline-flex items-baseline gap-0.5 text-label-slate-400"
                                    title={t('providers.tip_models_unverified', { total: p.totalModelsCount })}
                                  >
                                    <span className="font-medium">0</span>
                                    <span className="text-[11px] opacity-80">/{p.totalModelsCount}</span>
                                  </span>
                                )}
                                {p.hasCredentials !== false && p.enabled && p.totalModelsCount > 0 && !isMediaOnlyProviderType(p.rawType) && (
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation()
                                      handleOpenAndTestAllModels(p.id)
                                    }}
                                    title={
                                      p.verifiedModelsCount < p.totalModelsCount
                                        ? t('providers.tip_test_all_models_row', { count: p.totalModelsCount })
                                        : t('providers.tip_retest_all_models_row', { count: p.totalModelsCount })
                                    }
                                    aria-label={
                                      p.verifiedModelsCount < p.totalModelsCount
                                        ? t('providers.tip_test_all_models_row', { count: p.totalModelsCount })
                                        : t('providers.tip_retest_all_models_row', { count: p.totalModelsCount })
                                    }
                                    className={`inline-flex items-center justify-center w-5 h-5 rounded-md border transition-all cursor-pointer ${p.verifiedModelsCount < p.totalModelsCount
                                      ? 'bg-violet-50 hover:bg-violet-100 border-violet-200/80 text-label-violet-600'
                                      : 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100 bg-slate-50 hover:bg-violet-50 border-slate-200/80 hover:border-violet-200/80 text-label-slate-400 hover:text-label-violet-600'
                                      }`}
                                  >
                                    <Zap className="w-3 h-3" />
                                  </button>
                                )}
                              </div>
                            </td>
                            <td className="py-3.5 px-4 text-[11px] whitespace-nowrap" onClick={(e) => e.stopPropagation()}>
                              {(() => {
                                const isTesting =
                                  liveRes?.status === 'testing' ||
                                  autoVerifyingSet.has(p.id.toLowerCase())
                                if (isTesting) {
                                  return (
                                    <span className="inline-flex items-center gap-1 text-label-violet-600 font-medium">
                                      <Loader2 className="w-3 h-3 animate-spin" />
                                      <span>{t('common.testing')}</span>
                                    </span>
                                  )
                                }
                                if (liveRes?.status === 'ok') {
                                  return (
                                    <button
                                      type="button"
                                      onClick={() => void handleTestConnection(p.id)}
                                      title={t('providers.tip_retest_row')}
                                      className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-emerald-50 hover:bg-emerald-100/80 text-label-emerald-700 border border-emerald-200/70 font-mono text-[10px] font-semibold transition-colors cursor-pointer"
                                    >
                                      <Check className="w-3 h-3" />
                                      <span>
                                        {liveRes.latencyMs ? `${liveRes.latencyMs}ms` : t('providers.test_success')}
                                      </span>
                                    </button>
                                  )
                                }
                                if (
                                  liveRes?.status === 'fail' ||
                                  (p.hasCredentials !== false &&
                                    (p.status === 'error' || Boolean(p.lastError)) &&
                                    needsProviderVerification(p) &&
                                    p.totalModelsCount > 0)
                                ) {
                                  const rawErr = liveRes?.error || p.lastError || ''
                                  const kind = classifyRowFailure(rawErr)
                                  const isAmber = kind === 'timeout' || kind === 'rate_limit'
                                  const label =
                                    kind === 'timeout'
                                      ? t('providers.btn_retest_timeout')
                                      : kind === 'rate_limit'
                                        ? t('providers.btn_retest_ratelimit')
                                        : kind === 'auth'
                                          ? t('providers.btn_retest_auth')
                                          : t('providers.btn_retest_failed')
                                  const tooltip =
                                    kind === 'timeout'
                                      ? t('providers.tip_retest_timeout')
                                      : kind === 'rate_limit'
                                        ? t('providers.tip_retest_ratelimit')
                                        : kind === 'auth'
                                          ? t('providers.tip_retest_auth')
                                          : rawErr || t('providers.tip_retest_row')
                                  return (
                                    <div className="inline-flex items-center gap-1.5">
                                      <button
                                        type="button"
                                        onClick={() => void handleTestConnection(p.id)}
                                        title={rawErr ? `${tooltip}\n${rawErr}` : tooltip}
                                        className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border text-[11px] font-medium transition-colors cursor-pointer ${isAmber
                                          ? 'bg-amber-50 hover:bg-amber-100 text-label-amber-800 border-amber-200/90'
                                          : 'bg-rose-50 hover:bg-rose-100 text-label-rose-700 border-rose-200/80'
                                          }`}
                                      >
                                        {kind === 'timeout' ? (
                                          <Clock className="w-3 h-3 shrink-0" />
                                        ) : kind === 'rate_limit' ? (
                                          <AlertCircle className="w-3 h-3 shrink-0" />
                                        ) : kind === 'auth' ? (
                                          <KeyRound className="w-3 h-3 shrink-0" />
                                        ) : (
                                          <X className="w-3 h-3 shrink-0" />
                                        )}
                                        <span>{label}</span>
                                      </button>
                                      {hasTimestamp(p.lastTested) && (
                                        <span className="text-[10.5px] text-label-slate-400">{p.lastTested}</span>
                                      )}
                                    </div>
                                  )
                                }
                                if (p.hasCredentials === false) {
                                  return <span className="text-label-slate-400">—</span>
                                }
                                if (!p.enabled) {
                                  return (
                                    <span className="text-label-slate-400">
                                      {p.verifiedModelsCount > 0 ? p.lastTested : '—'}
                                    </span>
                                  )
                                }
                                if (p.totalModelsCount === 0) {
                                  return (
                                    <button
                                      type="button"
                                      onClick={() => void handleQuickFetchAndTestProvider(p.id)}
                                      title={t('providers.tip_configure_models')}
                                      className="inline-flex items-center gap-1 px-2.5 py-0.5 rounded-lg border border-violet-200/90 bg-violet-50/70 hover:bg-violet-100 text-label-violet-700 text-[11px] font-medium transition-colors cursor-pointer"
                                    >
                                      <RefreshCw className="w-3 h-3 shrink-0" />
                                      <span>{t('providers.btn_fetch_models_row')}</span>
                                    </button>
                                  )
                                }
                                if (needsProviderVerification(p)) {
                                  return (
                                    <button
                                      type="button"
                                      onClick={() => void handleTestConnection(p.id)}
                                      title={t('providers.tip_needs_verify')}
                                      className="inline-flex items-center gap-1 px-2.5 py-0.5 rounded-lg border border-violet-200/90 bg-violet-50/70 hover:bg-violet-100 text-label-violet-700 text-[11px] font-medium transition-colors cursor-pointer"
                                    >
                                      <Wifi className="w-3 h-3 shrink-0" />
                                      <span>{t('providers.btn_test_row')}</span>
                                    </button>
                                  )
                                }
                                return (
                                  <button
                                    type="button"
                                    onClick={() => void handleTestConnection(p.id)}
                                    title={t('providers.tip_retest_row')}
                                    className="inline-flex items-center gap-1 text-label-slate-500 hover:text-label-violet-600 transition-colors cursor-pointer"
                                  >
                                    <Check className="w-3 h-3 text-label-emerald-600 shrink-0" />
                                    <span>{p.lastTested}</span>
                                  </button>
                                )
                              })()}
                            </td>
                            <td className="py-3.5 px-5 text-right relative" onClick={(e) => e.stopPropagation()}>
                              <div className="relative inline-block text-left">
                                <button
                                  ref={(el) => {
                                    menuTriggerRefs.current[p.id] = el
                                  }}
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    setOpenMenuId(openMenuId === p.id ? null : p.id)
                                  }}
                                  className={`p-1.5 rounded-lg transition-all cursor-pointer ${openMenuId === p.id
                                    ? 'bg-violet-100 text-label-violet-700'
                                    : 'text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100'
                                    }`}
                                  title={t('providers.col_actions')}
                                >
                                  <MoreHorizontal className="w-4 h-4" />
                                </button>
                              </div>
                            </td>
                          </tr>
                        )
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          </>
        )
      })()}

      {/* Render row action menu in a portal so overflow-hidden table containers do not clip it. */}
      {openMenuId &&
        (() => {
          const menuProv = providers.find((p) => p.id === openMenuId)
          if (!menuProv) return null
          return createPortal(
            <div
              ref={menuRef}
              style={{
                position: 'fixed',
                top: menuPos.top,
                bottom: menuPos.bottom,
                right: menuPos.right,
              }}
              onClick={(e) => e.stopPropagation()}
              className="w-52 bg-panel rounded-xl shadow-xl border border-slate-200/80 py-1 z-[80] text-xs text-label-slate-700 animate-in fade-in duration-100 divide-y divide-slate-100"
            >
              <div className="py-1">
                {frozenProviders.some((f) => f.provider.toLowerCase() === menuProv.id.toLowerCase()) && (
                  <button
                    type="button"
                    disabled={unfreezingProvider === menuProv.id}
                    onClick={async () => {
                      setOpenMenuId(null)
                      setUnfreezingProvider(menuProv.id)
                      try {
                        const res = await api.unfreezeProvider(menuProv.id)
                        setFrozenProviders(res?.frozen_providers || [])
                        showToast(t('frozen.toast_unfrozen', { provider: menuProv.name }), 'success')
                        void loadConfigData(true)
                      } catch (err: any) {
                        showToast(err?.message || t('frozen.toast_unfreeze_err'), 'error')
                      } finally {
                        setUnfreezingProvider(null)
                      }
                    }}
                    className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left text-label-amber-800 hover:bg-amber-50 font-semibold transition-colors cursor-pointer disabled:opacity-50"
                  >
                    <RotateCcw className="w-3.5 h-3.5 text-label-amber-600" />
                    <span>{t('frozen.btn_unfreeze_now')}</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuId(null)
                    handleTestConnection(menuProv.id)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                >
                  <Wifi className="w-3.5 h-3.5 text-label-violet-500" />
                  <span>{t('providers.btn_test_conn')}</span>
                </button>
                {menuProv.hasCredentials !== false && menuProv.enabled && menuProv.totalModelsCount > 0 && !isMediaOnlyProviderType(menuProv.rawType) && (
                  <button
                    type="button"
                    onClick={() => {
                      setOpenMenuId(null)
                      handleOpenAndTestAllModels(menuProv.id)
                    }}
                    className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                  >
                    <Zap className="w-3.5 h-3.5 text-label-violet-500" />
                    <span>{t('providers.menu_test_all_models')}</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    if (menuProv.id !== selectedId) setTestResult('')
                    setSelectedId(menuProv.id)
                    setOpenMenuId(null)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
                >
                  <Server className="w-3.5 h-3.5 text-label-slate-400" />
                  <span>{t('providers.tab_overview')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuId(null)
                    onNavigateTab?.('playground', { provider: menuProv.id })
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                >
                  <Play className="w-3.5 h-3.5 text-label-violet-500" />
                  <span>{t('providers.btn_open_playground')}</span>
                </button>
              </div>
              <div className="py-1">
                {menuProv.apiUrl && (
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await copyToClipboard(menuProv.apiUrl!)
                      if (ok) {
                        setCopiedId(menuProv.id)
                        setTimeout(() => setCopiedId(null), 2000)
                        showToast(t('providers.toast_url_copied'), 'success')
                      } else {
                        showToast(t('common.copy_failed'), 'error')
                      }
                      setOpenMenuId(null)
                    }}
                    className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
                  >
                    {copiedId === menuProv.id ? (
                      <Check className="w-3.5 h-3.5 text-label-emerald-500" />
                    ) : (
                      <Copy className="w-3.5 h-3.5 text-label-slate-400" />
                    )}
                    <span>{copiedId === menuProv.id ? t('common.copied') : t('settings.copy_url')}</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuId(null)
                    handleOpenAddSameType(menuProv.id)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5 text-label-violet-500" />
                  <span>{t('providers.menu_add_same_type')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    handleOpenEdit(menuProv.id)
                    setOpenMenuId(null)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
                >
                  <Edit2 className="w-3.5 h-3.5 text-label-slate-400" />
                  <span>{t('providers.btn_edit')}</span>
                </button>
                <button
                  type="button"
                  disabled={isSaving || cardBatchTesting || isBatchTesting}
                  onClick={() => {
                    setOpenMenuId(null)
                    void handleDeleteProvider(menuProv.id)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left text-label-rose-600 hover:bg-rose-50 transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                  <span>{t('providers.btn_delete')}</span>
                </button>
              </div>
            </div>,
            document.body
          )
        })()}

      {selectedProvider && (
        <ModalSurface
          placement="end"
          maxWidthClass="max-w-2xl"
          label={selectedProvider.name}
          onDismiss={closeDetailDrawer}
        >
          <div className="relative h-full bg-panel border-l border-slate-200/80 shadow-2xl flex flex-col overflow-hidden animate-in fade-in slide-in-from-right-4 duration-200">
            {/* Fixed Sticky Drawer Header */}
            <div className="shrink-0 px-6 pt-5 pb-0 border-b border-slate-100 bg-panel space-y-3">
              <div className="flex items-start justify-between gap-4">
                <div className="min-w-0 flex-1 flex items-center gap-2.5 flex-wrap">
                  <span className="shrink-0">{selectedProvider.icon}</span>
                  <h3 className="text-base font-bold text-label-slate-900 break-words min-w-0">{selectedProvider.name}</h3>
                  {(() => {
                    const drawerLive = rowTestResults[selectedProvider.id]
                    const drawerStatus =
                      drawerLive?.status === 'ok'
                        ? 'normal'
                        : drawerLive?.status === 'fail'
                          ? 'error'
                          : selectedProvider.status
                    if (selectedProvider.enabled === false) {
                      return (
                        <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-500 text-xs font-medium">
                          <span className="w-1.5 h-1.5 rounded-full bg-slate-400"></span>
                          {t('providers.status_disabled')}
                        </span>
                      )
                    }
                    if (selectedProvider.isGcp && selectedProvider.hasCredentials === false) {
                      return (
                        <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-amber-50 text-label-amber-700 text-xs font-medium">
                          <span className="w-1.5 h-1.5 rounded-full bg-amber-500"></span>
                          {t('providers.missing_credentials_warning')}
                        </span>
                      )
                    }
                    const drawerFrozen = frozenProviders.find(
                      (f) => f.provider.toLowerCase() === selectedProvider.id.toLowerCase()
                    )
                    if (drawerFrozen) {
                      return (
                        <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-amber-50 border border-amber-200/80 text-label-amber-800 text-xs font-medium">
                          <Snowflake className="w-3 h-3 text-label-amber-600 shrink-0" />
                          <span>
                            {t('frozen.badge_paused_short', {
                              remaining: formatFreezeRemaining(drawerFrozen.remaining_ms, t),
                            })}
                          </span>
                        </span>
                      )
                    }
                    if (drawerStatus === 'error') {
                      return (
                        <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-rose-50 text-label-rose-600 text-xs font-medium">
                          <span className="w-1.5 h-1.5 rounded-full bg-rose-500"></span>
                          {t('overview.status_warning')}
                        </span>
                      )
                    }
                    if (drawerStatus === 'untested') {
                      return (
                        <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-600 text-xs font-medium">
                          <span className="w-1.5 h-1.5 rounded-full bg-slate-400"></span>
                          {t('providers.status_untested')}
                        </span>
                      )
                    }
                    return (
                      <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-50 text-label-emerald-600 text-xs font-medium">
                        <span className="w-1.5 h-1.5 rounded-full bg-emerald-500"></span>
                        {t('overview.status_normal')}
                      </span>
                    )
                  })()}
                  {selectedProvider.isGcp && (
                    <span className="px-2 py-0.5 rounded-full bg-violet-50 text-label-violet-700 border border-violet-200/70 text-[11px] font-medium">
                      {selectedProvider.authType === 'credentials_json'
                        ? t('providers.badge_service_account')
                        : t('providers.badge_api_key')}
                    </span>
                  )}
                  {selectedProvider.isGcp && selectedProvider.location && (
                    <span className="px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-600 border border-slate-200/70 text-[11px] font-mono">
                      {selectedProvider.location}
                    </span>
                  )}
                </div>

                <div className="flex items-center gap-2 shrink-0">
                  <label
                    className={`relative inline-flex items-center shrink-0 ${isInlineEditing || isSaving || isVerifyingAuth ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer'
                      }`}
                    title={
                      selectedProvider.hasCredentials === false
                        ? t('providers.toast_need_api_key_before_enable')
                        : selectedProvider.enabled !== false
                          ? t('providers.tip_disable_account')
                          : t('providers.tip_enable_account')
                    }
                  >
                    <input
                      type="checkbox"
                      checked={selectedProvider.hasCredentials !== false && selectedProvider.enabled !== false}
                      disabled={isSaving || isVerifyingAuth || isInlineEditing}
                      onChange={(e) => handleToggleProviderEnabled(selectedProvider.id, e.target.checked)}
                      className="sr-only peer"
                    />
                    <div className={`w-8 h-4.5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-3.5 after:w-3.5 after:transition-all peer-checked:bg-emerald-500 ${selectedProvider.hasCredentials === false ? 'opacity-50' : ''}`}></div>
                  </label>
                  <button
                    type="button"
                    data-initial-focus
                    disabled={isSaving || isVerifyingAuth}
                    onClick={closeDetailDrawer}
                    aria-label={t('common.close')}
                    className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer shrink-0 disabled:opacity-50"
                  >
                    <X className="w-4 h-4" />
                  </button>
                </div>
              </div>

              {toastMsg && (
                <div
                  role={toastMsg.type === 'error' ? 'alert' : 'status'}
                  className={`flex items-center gap-2 rounded-xl border px-3 py-2 text-xs font-medium animate-in fade-in duration-150 ${toastMsg.type === 'error'
                    ? 'border-rose-200 bg-rose-50/90 text-label-rose-800'
                    : toastMsg.type === 'info'
                      ? 'border-amber-200 bg-amber-50/90 text-label-amber-900'
                      : 'border-emerald-200 bg-emerald-50/90 text-label-emerald-800'
                    }`}
                >
                  {toastMsg.type === 'error' ? (
                    <AlertCircle className="w-3.5 h-3.5 shrink-0 text-label-rose-600" />
                  ) : toastMsg.type === 'info' ? (
                    <Info className="w-3.5 h-3.5 shrink-0 text-label-amber-600" />
                  ) : (
                    <Check className="w-3.5 h-3.5 shrink-0 text-label-emerald-600" />
                  )}
                  <span className="flex-1 min-w-0">{toastMsg.text}</span>
                </div>
              )}

              {testResult && (() => {
                const isErr = connectionTests[selectedId]?.ok === false
                return (
                  <div
                    className={`flex items-start gap-2 rounded-xl border px-3 py-2 text-xs leading-relaxed ${isErr
                      ? 'border-rose-200 bg-rose-50/80 text-label-rose-700'
                      : 'border-emerald-200 bg-emerald-50/80 text-label-emerald-700'
                      }`}
                  >
                    {isErr ? (
                      <AlertCircle className="w-3.5 h-3.5 shrink-0 mt-0.5 text-label-rose-500" />
                    ) : (
                      <Check className="w-3.5 h-3.5 shrink-0 mt-0.5 text-label-emerald-600" />
                    )}
                    <span className="flex-1 min-w-0 break-all select-text max-h-24 overflow-y-auto font-mono text-[11px]">
                      {testResult}
                    </span>
                    <button
                      type="button"
                      onClick={() => setTestResult('')}
                      aria-label={t('common.close')}
                      className="p-0.5 rounded hover:bg-black/5 shrink-0 cursor-pointer opacity-70 hover:opacity-100"
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  </div>
                )
              })()}

              {(() => {
                const rawProv = rawConfig?.providers?.find((pr) => pr.name === selectedProvider.id)
                const modSet = new Set<string>()
                  ; (rawProv?.models || []).forEach((m: string) => {
                    const tp = getModelCategoryInfo(m).type
                    if (tp === 'chat' || tp === 'omni') modSet.add('chat')
                    else if (tp === 'image' || tp === 'tts' || tp === 'transcribe' || tp === 'music' || tp === 'video' || tp === 'embedding' || tp === 'decision') modSet.add(tp)
                  })
                if (modSet.size === 0) return null
                const labelMap: Record<string, { label: string; cls: string }> = {
                  chat: { label: t('multimodal.mod_chat'), cls: 'bg-violet-50 text-label-violet-700 border-violet-200/70' },
                  image: { label: t('multimodal.tab_image'), cls: 'bg-emerald-50 text-label-emerald-700 border-emerald-200/70' },
                  tts: { label: t('multimodal.sub_tts'), cls: 'bg-purple-50 text-label-purple-700 border-purple-200/70' },
                  transcribe: { label: t('multimodal.sub_stt'), cls: 'bg-sky-50 text-label-sky-700 border-sky-200/70' },
                  music: { label: t('multimodal.sub_music'), cls: 'bg-pink-50 text-label-pink-700 border-pink-200/70' },
                  video: { label: t('multimodal.tab_video'), cls: 'bg-rose-50 text-label-rose-700 border-rose-200/70' },
                  embedding: { label: t('multimodal.tab_embedding'), cls: 'bg-cyan-50 text-label-cyan-700 border-cyan-200/70' },
                  decision: { label: t('multimodal.tab_decision'), cls: 'bg-amber-50 text-label-amber-700 border-amber-200/70' },
                }
                return (
                  <div className="flex flex-wrap items-center gap-1.5 mb-2.5">
                    {Array.from(modSet).map((k) => (
                      <span key={k} className={`px-2 py-0.5 rounded-full text-[10px] font-semibold border ${labelMap[k].cls}`}>
                        {labelMap[k].label}
                      </span>
                    ))}
                  </div>
                )
              })()}

              <div className="flex items-center gap-5 text-xs font-medium text-label-slate-500 -mb-px">
                <button
                  onClick={() => setActiveTab('overview')}
                  className={`pb-2.5 transition-colors cursor-pointer ${activeTab === 'overview'
                    ? 'text-label-violet-600 font-semibold border-b-2 border-violet-600'
                    : 'hover:text-label-slate-800 border-b-2 border-transparent'
                    }`}
                >
                  {t('providers.tab_overview')}
                </button>
                <button
                  onClick={() => setActiveTab('logs')}
                  className={`pb-2.5 transition-colors cursor-pointer ${activeTab === 'logs'
                    ? 'text-label-violet-600 font-semibold border-b-2 border-violet-600'
                    : 'hover:text-label-slate-800 border-b-2 border-transparent'
                    }`}
                >
                  {t('providers.tab_logs')}
                </button>
              </div>
            </div>

            {/* Scrollable Drawer Body */}
            <div className="flex-1 min-h-0 overflow-y-auto px-6 py-4">
              {activeTab === 'overview' && (
                <div className="space-y-5">
                  {(() => {
                    const drawerFrozen = frozenProviders.find(
                      (f) => f.provider.toLowerCase() === selectedProvider.id.toLowerCase()
                    )
                    if (!drawerFrozen) return null
                    const remText = formatFreezeRemaining(drawerFrozen.remaining_ms, t)
                    const clockText = formatResumeClock(drawerFrozen.until_unix_ms, t)
                    const reasonLabel = getFreezeReasonLabel(drawerFrozen.reason, t)
                    const isBusy = unfreezingProvider === selectedProvider.id
                    return (
                      <div className="rounded-xl border border-amber-200/80 bg-amber-50/75 p-3.5 space-y-2.5">
                        <div className="flex items-start gap-2.5">
                          <div className="w-7 h-7 rounded-lg bg-amber-100/90 text-label-amber-700 flex items-center justify-center shrink-0 mt-0.5">
                            <Snowflake className="w-3.5 h-3.5" />
                          </div>
                          <div className="min-w-0 flex-1 space-y-0.5">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="text-xs font-bold text-label-slate-900">
                                {t('frozen.drawer_title')}
                              </span>
                              <span className="px-1.5 py-0.5 rounded bg-panel border border-amber-200/80 text-[10px] font-semibold text-label-amber-800">
                                {reasonLabel}
                              </span>
                            </div>
                            <p className="text-[11px] text-label-slate-600 leading-relaxed">
                              {clockText
                                ? t('frozen.drawer_desc_time', { remaining: remText, time: clockText })
                                : t('frozen.drawer_desc', { remaining: remText })}
                            </p>
                          </div>
                        </div>
                        <div className="flex flex-wrap items-center gap-2 pl-9">
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={async () => {
                              setUnfreezingProvider(selectedProvider.id)
                              try {
                                const res = await api.unfreezeProvider(selectedProvider.id)
                                setFrozenProviders(res?.frozen_providers || [])
                                showToast(t('frozen.toast_unfrozen', { provider: selectedProvider.name }), 'success')
                                void loadConfigData(true)
                              } catch (err: any) {
                                showToast(err?.message || t('frozen.toast_unfreeze_err'), 'error')
                              } finally {
                                setUnfreezingProvider(null)
                              }
                            }}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-amber-600 hover:bg-amber-700 text-white text-[11px] font-semibold shadow-2xs transition-colors cursor-pointer disabled:opacity-50"
                          >
                            {isBusy ? <Loader2 className="w-3 h-3 animate-spin" /> : <RotateCcw className="w-3 h-3" />}
                            <span>{t('frozen.btn_unfreeze_now')}</span>
                          </button>
                          <button
                            type="button"
                            disabled={testing || isSaving || isVerifyingAuth}
                            onClick={() => void handleTestConnection(selectedProvider.id)}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-slate-200/90 bg-panel hover:bg-slate-50 text-label-slate-700 text-[11px] font-semibold transition-colors cursor-pointer disabled:opacity-50"
                          >
                            <Wifi className="w-3 h-3 text-label-violet-600" />
                            <span>{t('frozen.btn_test_to_unfreeze')}</span>
                          </button>
                        </div>
                      </div>
                    )
                  })()}
                  {(() => {
                    if (isInlineEditing) return null
                    const isFrozen = frozenProviders.some(
                      (f) => f.provider.toLowerCase() === selectedProvider.id.toLowerCase()
                    )
                    const liveErr = rowTestResults[selectedProvider.id]?.status === 'fail'
                      ? rowTestResults[selectedProvider.id]?.error
                      : undefined
                    const diagError = liveErr || selectedProvider.lastError
                    const hasError =
                      !isFrozen &&
                      selectedProvider.hasCredentials !== false &&
                      (selectedProvider.status === 'error' || Boolean(liveErr)) &&
                      Boolean(diagError)
                    if (!hasError) return null
                    const needsKeyUpdate =
                      isAuthProbeError(diagError) || isQuotaOrRateLimitProbeError(diagError)
                    return (
                      <div
                        role="alert"
                        data-testid="drawer-error-diagnosis"
                        className="rounded-xl border border-rose-200/80 bg-rose-50/75 px-3.5 py-2.5 flex items-start justify-between gap-3"
                      >
                        <div className="flex items-start gap-2 min-w-0 flex-1">
                          <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0 mt-0.5" />
                          <div className="min-w-0 space-y-0.5">
                            <div className="text-xs font-semibold text-label-rose-800">
                              {t('providers.drawer_error_title')}
                            </div>
                            <p
                              className="text-[11px] font-mono text-label-rose-700/90 break-words line-clamp-2 select-text"
                              title={diagError}
                            >
                              {diagError}
                            </p>
                          </div>
                        </div>
                        <div className="flex items-center gap-1.5 shrink-0">
                          {needsKeyUpdate && (
                            <button
                              type="button"
                              onClick={() =>
                                handleOpenEdit(selectedProvider.id, { focusApiKey: !selectedProvider.isGcp })
                              }
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-rose-600 hover:bg-rose-700 text-white text-[11px] font-semibold transition-colors cursor-pointer whitespace-nowrap"
                            >
                              <KeyRound className="w-3 h-3 shrink-0" />
                              <span>{t('providers.btn_replace_api_key')}</span>
                            </button>
                          )}
                          <button
                            type="button"
                            disabled={testing || isSaving || isVerifyingAuth}
                            onClick={() => void handleTestConnection(selectedProvider.id)}
                            className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap disabled:opacity-50 ${needsKeyUpdate
                              ? 'border border-rose-200 bg-panel hover:bg-rose-50 text-label-rose-700'
                              : 'bg-rose-600 hover:bg-rose-700 text-white font-semibold'
                              }`}
                          >
                            {testing ? (
                              <Loader2 className="w-3 h-3 animate-spin shrink-0" />
                            ) : (
                              <RotateCcw className="w-3 h-3 shrink-0" />
                            )}
                            <span>{testing ? t('common.testing') : t('providers.btn_retry_test')}</span>
                          </button>
                        </div>
                      </div>
                    )
                  })()}
                  {(() => {
                    const protocolOptions = [
                      { value: 'openai_chat', label: t('providers.modal_type_openai_chat') },
                      { value: 'openai_responses', label: t('providers.modal_type_openai_responses') },
                      { value: 'anthropic', label: t('providers.modal_type_anthropic') },
                      { value: 'google_ai_studio', label: t('providers.modal_type_google_ai_studio') },
                      { value: 'gcp_vertex_ai', label: t('providers.modal_type_gcp_vertex_ai') },
                      { value: 'fal', label: t('providers.modal_type_fal') },
                      { value: 'kie', label: t('providers.modal_type_kie') },
                      { value: 'replicate', label: t('providers.modal_type_replicate') },
                      { value: 'seeapi', label: t('providers.modal_type_seeapi') },
                      { value: 'openai_compatible', label: t('providers.modal_type_openai_compatible') },
                    ]
                    const activeType = isInlineEditing ? formType : normalizeFormProviderType(selectedProvider.rawType)
                    const activeIsVertex = isVertexProviderType(activeType)
                    const activeAuthType = isInlineEditing
                      ? formAuthType
                      : selectedProvider.authType || 'api_key'
                    const activeIsVertexCreds = activeIsVertex && activeAuthType === 'credentials_json'
                    const protocolDisplayLabel =
                      protocolOptions.find((opt) => opt.value === activeType)?.label ||
                      selectedProvider.rawType ||
                      'OpenAI API'
                    const editingRaw = rawConfig?.providers?.find((pr) => pr.name === selectedProvider.id)
                    const inlineInferredPreset = inferProviderPreset(
                      formType,
                      formBaseURL.trim() || editingRaw?.base_url,
                      editingRaw?.name
                    )
                    const inlineBaseURLPlaceholder = resolveDefaultBaseURL({
                      type: formType,
                      rawType: editingRaw?.type,
                      location: formLocation,
                      preset: inlineInferredPreset,
                    })
                    const inlineApiKeyPlaceholder = resolveApiKeyPlaceholder({
                      type: formType,
                      baseURL: formBaseURL.trim() || editingRaw?.base_url,
                      preset: inlineInferredPreset,
                    })
                    const keyGuideUrl = isInlineEditing
                      ? resolveProviderKeyGuideUrl({
                        cloudId: editingRaw?.cloud_id,
                        source: editingRaw?.source,
                        name: formName,
                        baseUrl: formBaseURL,
                        type: formType,
                        preset: inlineInferredPreset,
                      })
                      : selectedProvider.getApiKeyUrl

                    if (!isInlineEditing) {
                      return (
                        <div
                          data-testid="drawer-compact-meta"
                          className="rounded-xl border border-slate-200/75 bg-slate-50/50 px-3.5 py-2.5 text-xs space-y-1.5"
                        >
                          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 min-w-0">
                            <span className="px-2 py-0.5 rounded-md bg-panel border border-slate-200/80 text-[11px] font-medium text-label-slate-700 shrink-0">
                              {protocolDisplayLabel}
                            </span>
                            {selectedProvider.isAiStudio && (
                              <span className="px-1.5 py-0.5 rounded-md bg-slate-200/60 text-label-slate-600 text-[10px] font-medium shrink-0">
                                {t('providers.val_global_anycast')}
                              </span>
                            )}
                            {selectedProvider.isGcp && selectedProvider.projectId && (
                              <span className="font-mono text-[11px] text-label-slate-600 truncate">
                                {selectedProvider.projectId}
                                {selectedProvider.location ? ` · ${selectedProvider.location}` : ''}
                              </span>
                            )}
                            {selectedProvider.apiUrl && (
                              <span
                                className="font-mono text-[11px] text-label-slate-500 truncate flex-1 min-w-[120px]"
                                title={selectedProvider.apiUrl}
                              >
                                {selectedProvider.apiUrl}
                              </span>
                            )}
                            <button
                              type="button"
                              data-testid="drawer-edit-config"
                              disabled={isSaving || isVerifyingAuth}
                              onClick={() => handleOpenEdit(selectedProvider.id)}
                              className="ml-auto inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border border-slate-200/90 bg-panel text-[11px] font-medium text-label-slate-600 hover:text-label-violet-700 hover:border-violet-200 hover:bg-violet-50/40 transition-colors cursor-pointer shrink-0 disabled:opacity-50"
                            >
                              <Edit2 className="w-3 h-3 shrink-0" />
                              <span>{t('providers.btn_edit_config')}</span>
                            </button>
                          </div>
                          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                            <div className="flex items-center gap-2 min-w-0">
                              {selectedProvider.missingApiKey ? (
                                <button
                                  type="button"
                                  onClick={() => handleOpenEdit(selectedProvider.id, { focusApiKey: true })}
                                  className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full bg-amber-50 hover:bg-amber-100 text-label-amber-800 border border-amber-200/80 font-medium transition-colors cursor-pointer"
                                  title={t('providers.tip_add_api_key')}
                                >
                                  <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
                                  <span>{t('providers.btn_add_api_key')}</span>
                                </button>
                              ) : selectedProvider.isGcp && selectedProvider.hasCredentials === false ? (
                                <button
                                  type="button"
                                  onClick={() => handleOpenEdit(selectedProvider.id)}
                                  className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full bg-amber-50 hover:bg-amber-100 text-label-amber-800 border border-amber-200/80 font-medium transition-colors cursor-pointer"
                                >
                                  <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
                                  <span>{t('providers.badge_configure_credentials')}</span>
                                </button>
                              ) : (
                                <span className="inline-flex items-center gap-1.5 text-label-slate-600 font-medium">
                                  <KeyRound className="w-3 h-3 text-label-slate-400 shrink-0" />
                                  <span>{selectedProvider.authMethod}</span>
                                  {selectedProvider.authMethod !== t('providers.auth_method_none') && (
                                    <span className="inline-flex items-center gap-1 text-[10.5px] font-medium text-label-emerald-600">
                                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                                      {t('providers.badge_credentials_configured')}
                                    </span>
                                  )}
                                </span>
                              )}
                            </div>
                            <div className="flex items-center gap-3 shrink-0">
                              {keyGuideUrl && (
                                <button
                                  type="button"
                                  onClick={() => void api.openExternal(keyGuideUrl)}
                                  className="inline-flex items-center gap-0.5 font-medium text-label-violet-600 hover:text-label-violet-800 hover:underline transition-colors cursor-pointer"
                                  title={t('providers.btn_get_api_key')}
                                >
                                  <span>{t('providers.btn_get_api_key_short')}</span>
                                  <ExternalLink className="w-3 h-3 shrink-0 opacity-80" />
                                </button>
                              )}
                              {selectedProvider.providerGuideUrl && (
                                <button
                                  type="button"
                                  onClick={() => void api.openExternal(selectedProvider.providerGuideUrl!)}
                                  className="inline-flex items-center gap-0.5 font-medium text-label-slate-500 hover:text-label-violet-700 hover:underline transition-colors cursor-pointer"
                                >
                                  <span>{t('providers.btn_view_provider_guide')}</span>
                                  <ExternalLink className="w-3 h-3 shrink-0 opacity-80" />
                                </button>
                              )}
                            </div>
                          </div>
                        </div>
                      )
                    }

                    return (
                      <form
                        id="provider-inline-edit-form"
                        onSubmit={(e) => {
                          e.preventDefault()
                          if (isInlineEditing) void saveUpstream()
                        }}
                        onKeyDown={(e) => {
                          if (isInlineEditing && e.key === 'Escape') {
                            e.preventDefault()
                            e.stopPropagation()
                            requestCloseInlineEdit()
                          }
                        }}
                        noValidate
                        className={`rounded-xl border divide-y divide-slate-200/60 text-xs transition-[background-color,border-color,box-shadow] duration-200 ease-out ${isInlineEditing
                          ? 'bg-panel border-violet-300/80 shadow-xs ring-2 ring-violet-500/10'
                          : 'bg-slate-50/45 border-slate-200/75'
                          }`}
                      >
                        <button type="submit" className="hidden" aria-hidden="true" tabIndex={-1} />
                        <div className="flex items-center justify-between gap-2 px-3.5 py-2 bg-violet-50/45 rounded-t-[11px]">
                          <span className="text-xs font-semibold text-label-slate-800">
                            {t('providers.drawer_edit_config_title')}
                          </span>
                          <div className="flex items-center gap-1.5 shrink-0">
                            <button
                              type="button"
                              disabled={isSaving || isVerifyingAuth}
                              onClick={requestCloseInlineEdit}
                              className="px-2.5 py-1 rounded-lg border border-slate-200 bg-panel text-[11px] font-medium text-label-slate-600 hover:bg-slate-50 hover:text-label-slate-800 transition-colors cursor-pointer whitespace-nowrap disabled:opacity-50"
                            >
                              {t('common.cancel')}
                            </button>
                            <button
                              type="button"
                              disabled={isSaving || isVerifyingAuth}
                              onClick={() => void saveUpstream()}
                              className="inline-flex items-center gap-1 px-3 py-1 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-[11px] font-semibold shadow-2xs transition-colors cursor-pointer whitespace-nowrap disabled:opacity-50"
                            >
                              {isVerifyingAuth ? (
                                <>
                                  <Loader2 className="w-3 h-3 animate-spin shrink-0" />
                                  <span>{t('providers.modal_verifying_auth')}</span>
                                </>
                              ) : isSaving ? (
                                <>
                                  <Loader2 className="w-3 h-3 animate-spin shrink-0" />
                                  <span>{t('common.saving')}</span>
                                </>
                              ) : (
                                <>
                                  <Check className="w-3 h-3 stroke-[2.5] shrink-0" />
                                  <span>{t('providers.modal_save_edit')}</span>
                                </>
                              )}
                            </button>
                          </div>
                        </div>

                        {/* Row 1: Display Name */}
                        <div className="flex items-center gap-3 px-3.5 min-h-[40px] py-1.5">
                          <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500">
                            {t('providers.col_name')}
                          </span>
                          <div className="flex-1 min-w-0 flex items-center gap-2">
                            {isInlineEditing ? (
                              <input
                                type="text"
                                placeholder={selectedProvider.id}
                                value={formLabel}
                                onChange={(e) => setFormLabel(e.target.value)}
                                className="w-full h-7 px-2.5 rounded-lg border border-slate-200/90 bg-slate-50/50 focus:bg-panel text-xs font-medium text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-colors animate-in fade-in duration-150"
                              />
                            ) : (
                              <>
                                <span className="font-semibold text-label-slate-800 truncate">
                                  {selectedProvider.name}
                                </span>
                                {selectedProvider.label && selectedProvider.label !== selectedProvider.id && (
                                  <span className="font-mono text-[10.5px] text-label-slate-400 truncate shrink-0">
                                    {selectedProvider.id}
                                  </span>
                                )}
                              </>
                            )}
                          </div>
                        </div>

                        {/* Row 2: Protocol */}
                        <div className="flex items-center gap-3 px-3.5 min-h-[40px] py-1.5">
                          <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500">
                            {t('providers.lbl_wire_protocol')}
                          </span>
                          <div className="flex-1 min-w-0 flex items-center gap-2">
                            {isInlineEditing ? (
                              <CustomSelect
                                value={formType}
                                searchable={false}
                                className="w-full animate-in fade-in duration-150"
                                triggerClassName="h-7 !py-0 !px-2.5 !rounded-lg bg-slate-50/50 border-slate-200/90 text-xs"
                                options={protocolOptions}
                                onChange={(next) => {
                                  setFormType(next)
                                  setFormBaseURL((prev) => resolveBaseURLOnProtocolChange(next, prev, formLocation))
                                }}
                              />
                            ) : (
                              <>
                                <span className="text-label-slate-700 font-medium truncate">
                                  {protocolDisplayLabel}
                                </span>
                                {selectedProvider.isAiStudio && (
                                  <span className="px-1.5 py-0.5 rounded-md bg-slate-200/60 text-label-slate-600 text-[10px] font-medium shrink-0">
                                    {t('providers.val_global_anycast')}
                                  </span>
                                )}
                              </>
                            )}
                          </div>
                        </div>

                        {/* Vertex AI Specific Rows (Auth Mode, Project ID, Location) */}
                        {activeIsVertex && (
                          <>
                            <div className="flex items-start sm:items-center gap-3 px-3.5 min-h-[40px] py-1.5">
                              <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500 pt-1 sm:pt-0">
                                {t('providers.auth_type_label')}
                              </span>
                              <div className="flex-1 min-w-0 space-y-1.5">
                                {isInlineEditing ? (
                                  <>
                                    <div
                                      role="tablist"
                                      aria-label={t('providers.auth_type_label')}
                                      className="grid grid-cols-2 p-[2px] h-7 rounded-lg bg-slate-200/75 dark:bg-canvas/90 ring-1 ring-inset ring-black/[0.05] dark:ring-white/[0.06] select-none animate-in fade-in duration-150"
                                    >
                                      <button
                                        type="button"
                                        role="tab"
                                        aria-selected={formAuthType === 'api_key'}
                                        onClick={() => setFormAuthType('api_key')}
                                        className={`w-full h-full rounded-[6px] text-[11.5px] font-medium leading-none transition-all duration-150 cursor-pointer ${formAuthType === 'api_key'
                                          ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-2xs'
                                          : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                                          }`}
                                      >
                                        {t('providers.auth_type_api_key')}
                                      </button>
                                      <button
                                        type="button"
                                        role="tab"
                                        aria-selected={formAuthType === 'credentials_json'}
                                        onClick={() => setFormAuthType('credentials_json')}
                                        className={`w-full h-full rounded-[6px] text-[11.5px] font-medium leading-none transition-all duration-150 cursor-pointer ${formAuthType === 'credentials_json'
                                          ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-2xs'
                                          : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                                          }`}
                                      >
                                        {t('providers.auth_type_credentials_json')}
                                      </button>
                                    </div>
                                    {localGcpAdc?.found && (formAuthType !== 'credentials_json' || formCredentialsJSON.trim() === '') && (
                                      <div className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-emerald-50/70 border border-emerald-200/70 text-[11px] text-label-emerald-800">
                                        <div className="flex items-center gap-1.5 min-w-0">
                                          <Sparkles className="w-3.5 h-3.5 text-label-emerald-600 shrink-0" />
                                          <span className="truncate font-medium">
                                            {t('providers.local_adc_detected', {
                                              path: localGcpAdc.display_path || 'gcloud',
                                            })}
                                          </span>
                                        </div>
                                        <button
                                          type="button"
                                          onClick={handleImportLocalGcpAdc}
                                          disabled={isImportingLocalAdc}
                                          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-panel hover:bg-emerald-100/70 text-label-emerald-700 border border-emerald-200 text-[10.5px] font-semibold transition-all cursor-pointer shrink-0 disabled:opacity-50"
                                        >
                                          {isImportingLocalAdc && <Loader2 className="w-3 h-3 animate-spin" />}
                                          <span>{t('providers.local_adc_import_btn')}</span>
                                        </button>
                                      </div>
                                    )}
                                  </>
                                ) : (
                                  <span className="font-medium text-label-slate-800">
                                    {activeAuthType === 'credentials_json'
                                      ? t('providers.auth_type_credentials_json')
                                      : t('providers.auth_type_api_key')}
                                  </span>
                                )}
                              </div>
                            </div>

                            <div className="flex items-center gap-3 px-3.5 min-h-[40px] py-1.5">
                              <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500 inline-flex items-center gap-1">
                                <span>
                                  {t('providers.lbl_project_id')}
                                  {isInlineEditing && formAuthType === 'credentials_json' && (
                                    <span className="text-label-rose-500 ml-0.5">*</span>
                                  )}
                                </span>
                                {isInlineEditing && (
                                  <VertexFieldHelpTip text={t('providers.project_id_how_to_find')} />
                                )}
                              </span>
                              <div className="flex-1 min-w-0">
                                {isInlineEditing ? (
                                  <input
                                    id="inline-provider-project-id"
                                    type="text"
                                    placeholder={t('providers.project_id_placeholder')}
                                    value={formProjectID}
                                    onChange={(e) => setFormProjectID(e.target.value)}
                                    className="w-full h-7 px-2.5 rounded-lg border border-slate-200/90 bg-slate-50/50 focus:bg-panel font-mono text-[11.5px] text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-colors animate-in fade-in duration-150"
                                  />
                                ) : (
                                  <span className="font-mono text-[11.5px] text-label-slate-700 select-text">
                                    {selectedProvider.projectId || 'auto'}
                                  </span>
                                )}
                              </div>
                            </div>

                            <div className="flex items-center gap-3 px-3.5 min-h-[40px] py-1.5">
                              <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500 inline-flex items-center gap-1">
                                <span>{t('providers.lbl_location')}</span>
                                {isInlineEditing && (
                                  <VertexFieldHelpTip text={t('providers.location_how_to_choose')} />
                                )}
                              </span>
                              <div className="flex-1 min-w-0">
                                {isInlineEditing ? (
                                  <input
                                    id="inline-provider-location"
                                    type="text"
                                    placeholder={t('providers.location_placeholder')}
                                    value={formLocation}
                                    onChange={(e) => {
                                      const nextLoc = e.target.value
                                      setFormLocation(nextLoc)
                                      const trimmedLoc = nextLoc.trim().toLowerCase()
                                      if (isOfficialVertexHostURL(formBaseURL) && (!trimmedLoc || isValidVertexLocation(trimmedLoc))) {
                                        setFormBaseURL(vertexHostForLocation(trimmedLoc))
                                      }
                                    }}
                                    className="w-full h-7 px-2.5 rounded-lg border border-slate-200/90 bg-slate-50/50 focus:bg-panel font-mono text-[11.5px] text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-colors animate-in fade-in duration-150"
                                  />
                                ) : (
                                  <span className="font-mono text-[11.5px] text-label-slate-700 select-text">
                                    {selectedProvider.location || 'global'}
                                  </span>
                                )}
                              </div>
                            </div>
                          </>
                        )}

                        {/* Cloudflare Workers AI Account ID Row (inline edit) */}
                        {isInlineEditing && !activeIsVertex && isCloudflareWorkersAIURL(formBaseURL) && (
                          <div className="flex items-center gap-3 px-3.5 min-h-[40px] py-1.5">
                            <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500 inline-flex items-center gap-1">
                              <span>
                                {t('providers.cf_account_id_label')}
                                <span className="text-label-rose-500 ml-0.5">*</span>
                              </span>
                              <VertexFieldHelpTip
                                text={t('providers.cf_account_id_how_to_find')}
                                url={CLOUDFLARE_AI_GUIDE_URL}
                              />
                            </span>
                            <div className="flex-1 min-w-0">
                              <input
                                id="inline-provider-cf-account-id"
                                type="text"
                                placeholder={t('providers.cf_account_id_placeholder')}
                                value={extractCloudflareAccountID(formBaseURL)}
                                onChange={(e) => setFormBaseURL(cloudflareWorkersAIBaseURL(e.target.value))}
                                className="w-full h-7 px-2.5 rounded-lg border border-slate-200/90 bg-slate-50/50 focus:bg-panel font-mono text-[11.5px] text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-colors animate-in fade-in duration-150"
                              />
                            </div>
                          </div>
                        )}

                        {/* Row 3: API Endpoint (read-only derived host for Vertex Service Account) */}
                        <div className="flex items-center gap-3 px-3.5 min-h-[40px] py-1.5">
                          <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500">
                            {t('providers.lbl_api_url')}
                          </span>
                          <div className="flex-1 min-w-0">
                            {isInlineEditing && !activeIsVertexCreds ? (
                              <input
                                type="text"
                                placeholder={inlineBaseURLPlaceholder}
                                value={formBaseURL}
                                onChange={(e) => setFormBaseURL(e.target.value)}
                                className="w-full h-7 px-2.5 rounded-lg border border-slate-200/90 bg-slate-50/50 focus:bg-panel font-mono text-[11.5px] text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-colors animate-in fade-in duration-150"
                              />
                            ) : (
                              <span
                                className="block font-mono text-[11.5px] text-label-violet-700 truncate select-text"
                                title={activeIsVertexCreds ? vertexHostForLocation(isInlineEditing ? formLocation : selectedProvider.location) : selectedProvider.apiUrl}
                              >
                                {activeIsVertexCreds
                                  ? vertexHostForLocation(isInlineEditing ? formLocation : selectedProvider.location)
                                  : selectedProvider.apiUrl}
                              </span>
                            )}
                          </div>
                        </div>

                        {/* Row 4: Credentials (API Key or Vertex Service Account JSON) */}
                        <div
                          className={`flex gap-3 px-3.5 min-h-[40px] py-1.5 ${isInlineEditing && activeIsVertexCreds ? 'items-start py-2.5' : 'items-center'
                            }`}
                        >
                          <span
                            className={`w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500 ${isInlineEditing && activeIsVertexCreds ? 'pt-1' : ''
                              }`}
                          >
                            {activeIsVertexCreds
                              ? t('providers.credentials_json_label')
                              : isInlineEditing
                                ? t('providers.auth_type_api_key')
                                : t('providers.lbl_auth_method')}
                          </span>
                          <div className="flex-1 min-w-0">
                            {isInlineEditing ? (
                              activeIsVertexCreds ? (
                                <div className="space-y-1.5 animate-in fade-in duration-150">
                                  <div className="flex items-center justify-between gap-1.5 flex-wrap">
                                    <div className="flex items-center gap-1.5">
                                      {isCurrentAuthVerified && (
                                        <span
                                          className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full border text-[10px] font-medium ${currentVerifiedAuthKind === 'quota_limited'
                                            ? 'bg-sky-50 border-sky-200/80 text-label-sky-700'
                                            : 'bg-emerald-50 border-emerald-200/80 text-label-emerald-700'
                                            }`}
                                        >
                                          <span
                                            className={`w-1.5 h-1.5 rounded-full shrink-0 ${currentVerifiedAuthKind === 'quota_limited' ? 'bg-sky-500' : 'bg-emerald-500'
                                              }`}
                                          />
                                          <span>
                                            {currentVerifiedAuthKind === 'quota_limited'
                                              ? t('providers.badge_auth_verified_quota')
                                              : t('providers.badge_auth_verified')}
                                          </span>
                                        </span>
                                      )}
                                      {isMaskedSecretValue(formCredentialsJSON) && (
                                        <span className="text-[10.5px] text-label-emerald-700 font-medium">
                                          {t('providers.credentials_json_saved_hint')}
                                        </span>
                                      )}
                                    </div>
                                    <div className="flex items-center gap-1.5 ml-auto">
                                      <input
                                        ref={credentialsFileInputRef}
                                        type="file"
                                        accept=".json,application/json"
                                        className="hidden"
                                        onChange={handleCredentialsFileUpload}
                                      />
                                      {isMaskedSecretValue(formCredentialsJSON) && (
                                        <button
                                          type="button"
                                          onClick={handleRevealCredentialsJSON}
                                          disabled={isRevealingCreds}
                                          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-slate-100 hover:bg-slate-200/80 text-label-slate-700 text-[10.5px] font-medium transition-all cursor-pointer disabled:opacity-50"
                                        >
                                          {isRevealingCreds ? <Loader2 className="w-3 h-3 animate-spin" /> : <Eye className="w-3 h-3" />}
                                          <span>{t('providers.credentials_json_reveal')}</span>
                                        </button>
                                      )}
                                      {formCredentialsJSON.trim() !== '' && (
                                        <button
                                          type="button"
                                          onClick={() => setFormCredentialsJSON('')}
                                          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-slate-100 hover:bg-rose-50 hover:text-label-rose-700 text-label-slate-600 text-[10.5px] font-medium transition-all cursor-pointer"
                                        >
                                          <X className="w-3 h-3" />
                                          <span>{t('providers.credentials_json_clear')}</span>
                                        </button>
                                      )}
                                      {localGcpAdc?.found && formCredentialsJSON.trim() !== '' && (
                                        <button
                                          type="button"
                                          onClick={handleImportLocalGcpAdc}
                                          disabled={isImportingLocalAdc}
                                          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-emerald-50 hover:bg-emerald-100 text-label-emerald-700 border border-emerald-200/80 text-[10.5px] font-medium transition-all cursor-pointer disabled:opacity-50"
                                        >
                                          {isImportingLocalAdc ? <Loader2 className="w-3 h-3 animate-spin" /> : <Sparkles className="w-3 h-3" />}
                                          <span>{t('providers.local_adc_use_btn')}</span>
                                        </button>
                                      )}
                                      <button
                                        type="button"
                                        onClick={() => credentialsFileInputRef.current?.click()}
                                        className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80 text-[10.5px] font-medium transition-all cursor-pointer"
                                      >
                                        <Upload className="w-3 h-3" />
                                        <span>{t('providers.credentials_json_upload')}</span>
                                      </button>
                                    </div>
                                  </div>
                                  <textarea
                                    id="inline-provider-credentials-json"
                                    data-tour="form-auth"
                                    rows={3}
                                    readOnly={isMaskedSecretValue(formCredentialsJSON)}
                                    value={isMaskedSecretValue(formCredentialsJSON) ? '••••••••' : formCredentialsJSON}
                                    onChange={(e) => applyCredentialsJSONText(e.target.value)}
                                    placeholder={t('providers.credentials_json_placeholder')}
                                    className={`w-full px-2.5 py-1.5 rounded-lg border border-slate-200/90 font-mono text-[11px] leading-relaxed transition-colors focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 ${isMaskedSecretValue(formCredentialsJSON)
                                      ? 'bg-slate-100 text-label-slate-500 cursor-default'
                                      : 'bg-slate-50/50 focus:bg-panel text-label-slate-800 placeholder:text-label-slate-400'
                                      }`}
                                  />
                                </div>
                              ) : (
                                <div className="flex items-center gap-2 animate-in fade-in duration-150">
                                  <div className="relative flex-1 min-w-0">
                                    <input
                                      ref={inlineApiKeyInputRef}
                                      type={showKey ? 'text' : 'password'}
                                      data-tour="form-auth"
                                      placeholder={inlineApiKeyPlaceholder}
                                      value={formApiKey}
                                      onChange={(e) => setFormApiKey(e.target.value)}
                                      className="w-full h-7 pl-2.5 pr-14 rounded-lg border border-slate-200/90 bg-slate-50/50 focus:bg-panel font-mono text-[11.5px] text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-colors"
                                    />
                                    <div className="absolute right-1.5 top-1/2 -translate-y-1/2 flex items-center gap-0.5">
                                      {formApiKey && !formApiKey.includes('•') && (
                                        <button
                                          type="button"
                                          onClick={async () => {
                                            const ok = await copyToClipboard(formApiKey)
                                            if (ok) {
                                              setCopiedModalKey(true)
                                              setTimeout(() => setCopiedModalKey(false), 1800)
                                            } else {
                                              showToast(t('common.copy_failed'), 'error')
                                            }
                                          }}
                                          title={t('providers.modal_copy_key')}
                                          className="p-1 rounded text-label-slate-400 hover:text-label-violet-600 hover:bg-slate-100 transition-colors cursor-pointer"
                                        >
                                          {copiedModalKey ? <Check className="w-3 h-3 text-label-emerald-600" /> : <Copy className="w-3 h-3" />}
                                        </button>
                                      )}
                                      <button
                                        type="button"
                                        onClick={() => setShowKey(!showKey)}
                                        title={showKey ? t('providers.modal_hide_key') : t('providers.modal_show_key')}
                                        className="p-1 rounded text-label-slate-400 hover:text-label-slate-600 hover:bg-slate-100 transition-colors cursor-pointer"
                                      >
                                        {showKey ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                                      </button>
                                    </div>
                                  </div>
                                  {isCurrentAuthVerified && (
                                    <span
                                      className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full border text-[10px] font-medium shrink-0 ${currentVerifiedAuthKind === 'quota_limited'
                                        ? 'bg-sky-50 border-sky-200/80 text-label-sky-700'
                                        : 'bg-emerald-50 border-emerald-200/80 text-label-emerald-700'
                                        }`}
                                    >
                                      <span
                                        className={`w-1.5 h-1.5 rounded-full shrink-0 ${currentVerifiedAuthKind === 'quota_limited' ? 'bg-sky-500' : 'bg-emerald-500'
                                          }`}
                                      />
                                      <span>
                                        {currentVerifiedAuthKind === 'quota_limited'
                                          ? t('providers.badge_auth_verified_quota')
                                          : t('providers.badge_auth_verified')}
                                      </span>
                                    </span>
                                  )}
                                  {keyGuideUrl && (
                                    <button
                                      type="button"
                                      onClick={() => void api.openExternal(keyGuideUrl)}
                                      className="inline-flex items-center gap-0.5 text-[11px] font-medium text-label-violet-600 hover:text-label-violet-800 hover:underline transition-colors shrink-0 cursor-pointer"
                                      title={t('providers.btn_get_api_key')}
                                    >
                                      <span>{t('providers.btn_get_api_key_short')}</span>
                                      <ExternalLink className="w-3 h-3 shrink-0 opacity-80" />
                                    </button>
                                  )}
                                </div>
                              )
                            ) : selectedProvider.missingApiKey ? (
                              <div className="flex items-center gap-2.5 min-w-0">
                                <button
                                  type="button"
                                  onClick={() => handleOpenEdit(selectedProvider.id, { focusApiKey: true })}
                                  className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full bg-panel hover:bg-slate-50 active:bg-slate-100 text-label-slate-800 hover:text-label-violet-700 border border-slate-200/90 hover:border-violet-300/80 shadow-2xs text-[11px] font-medium transition-all active:scale-[0.98] shrink-0 cursor-pointer"
                                  title={t('providers.tip_add_api_key')}
                                >
                                  <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
                                  <span>{t('providers.btn_add_api_key')}</span>
                                </button>
                                {keyGuideUrl && (
                                  <button
                                    type="button"
                                    onClick={() => void api.openExternal(keyGuideUrl)}
                                    className="inline-flex items-center gap-0.5 text-[11px] font-medium text-label-violet-600 hover:text-label-violet-800 hover:underline transition-colors shrink-0 cursor-pointer"
                                    title={t('providers.btn_get_api_key')}
                                  >
                                    <span>{t('providers.btn_get_api_key_short')}</span>
                                    <ExternalLink className="w-3 h-3 shrink-0 opacity-80" />
                                  </button>
                                )}
                              </div>
                            ) : selectedProvider.isGcp && selectedProvider.hasCredentials === false ? (
                              <button
                                type="button"
                                onClick={() => handleOpenEdit(selectedProvider.id)}
                                className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full bg-panel hover:bg-slate-50 active:bg-slate-100 text-label-slate-800 hover:text-label-violet-700 border border-slate-200/90 hover:border-violet-300/80 shadow-2xs text-[11px] font-medium transition-all active:scale-[0.98] shrink-0 cursor-pointer"
                              >
                                <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
                                <span>{t('providers.badge_configure_credentials')}</span>
                              </button>
                            ) : (
                              <div className="flex items-center justify-between gap-2 min-w-0">
                                <span className="font-medium text-label-slate-800 truncate">
                                  {selectedProvider.authMethod}
                                </span>
                                {keyGuideUrl && (
                                  <button
                                    type="button"
                                    onClick={() => void api.openExternal(keyGuideUrl)}
                                    className="inline-flex items-center gap-0.5 text-[11px] font-medium text-label-violet-600 hover:text-label-violet-800 hover:underline transition-colors shrink-0 cursor-pointer"
                                    title={t('providers.btn_get_api_key')}
                                  >
                                    <span>{t('providers.btn_get_api_key_short')}</span>
                                    <ExternalLink className="w-3 h-3 shrink-0 opacity-80" />
                                  </button>
                                )}
                              </div>
                            )}
                          </div>
                        </div>

                        {/* Row 5: Provider Guide (persists across both View and Edit modes) */}
                        {selectedProvider.providerGuideUrl && (
                          <div className="flex items-center gap-3 px-3.5 min-h-[38px] py-1.5">
                            <span className="w-24 sm:w-28 shrink-0 text-[11.5px] font-medium text-label-slate-500">
                              {t('providers.lbl_provider_guide')}
                            </span>
                            <div className="flex-1 min-w-0 flex items-center justify-between gap-2">
                              <button
                                type="button"
                                onClick={() => void api.openExternal(selectedProvider.providerGuideUrl!)}
                                className="inline-flex items-center gap-1 text-xs font-medium text-label-violet-600 hover:text-label-violet-800 hover:underline transition-colors cursor-pointer truncate"
                              >
                                <span className="truncate">{t('providers.btn_view_provider_guide')}</span>
                                <ExternalLink className="w-3 h-3 shrink-0 opacity-80" />
                              </button>
                              {isInlineEditing && (
                                <button
                                  type="button"
                                  onClick={() => handleDeleteProvider(selectedProvider.id)}
                                  disabled={isSaving || isVerifyingAuth}
                                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg text-[11px] font-medium text-label-rose-600 hover:bg-rose-50 transition-colors cursor-pointer disabled:opacity-50 shrink-0 animate-in fade-in duration-150"
                                >
                                  <Trash2 className="w-3 h-3" />
                                  <span>{t('providers.btn_delete')}</span>
                                </button>
                              )}
                            </div>
                          </div>
                        )}

                        {/* Slim Delete Row when Edit mode is active and no Provider Guide row exists */}
                        {isInlineEditing && !selectedProvider.providerGuideUrl && (
                          <div className={`flex items-center justify-end px-3.5 py-1.5 bg-slate-50/60 animate-in fade-in duration-150 ${saveAuthFailure ? '' : 'rounded-b-[11px]'}`}>
                            <button
                              type="button"
                              onClick={() => handleDeleteProvider(selectedProvider.id)}
                              disabled={isSaving || isVerifyingAuth}
                              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg text-[11px] font-medium text-label-rose-600 hover:bg-rose-50 transition-colors cursor-pointer disabled:opacity-50"
                            >
                              <Trash2 className="w-3 h-3" />
                              <span>{t('providers.btn_delete')}</span>
                            </button>
                          </div>
                        )}

                        {/* Inline Auth Verification Failure Banner */}
                        {isInlineEditing && saveAuthFailure && (
                          <div
                            role="alert"
                            className={`px-3.5 py-2.5 rounded-b-[11px] flex items-start justify-between gap-2.5 text-xs ${saveAuthFailure.kind === 'auth'
                              ? 'bg-rose-50/95 text-label-rose-800'
                              : 'bg-amber-50/95 text-label-amber-900'
                              }`}
                          >
                            <div className="flex items-start gap-2 min-w-0 flex-1">
                              <AlertCircle
                                className={`w-4 h-4 shrink-0 mt-0.5 ${saveAuthFailure.kind === 'auth' ? 'text-label-rose-600' : 'text-label-amber-600'
                                  }`}
                              />
                              <div className="min-w-0 flex-1">
                                <div className="font-semibold leading-snug">
                                  {saveAuthFailure.kind === 'auth'
                                    ? t('providers.auth_verify_failed_title')
                                    : t('providers.auth_verify_transient_title')}
                                </div>
                                <p
                                  className="text-[11px] font-mono opacity-85 mt-0.5 break-words line-clamp-2 select-text"
                                  title={saveAuthFailure.error}
                                >
                                  {saveAuthFailure.error}
                                </p>
                              </div>
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {saveAuthFailure.kind === 'transient' && (
                                <button
                                  type="button"
                                  disabled={isSaving || isVerifyingAuth}
                                  onClick={() => void saveUpstream({ forceDisabled: true })}
                                  className="px-2.5 py-1 rounded-lg bg-panel border border-amber-300/80 text-label-amber-900 hover:bg-amber-100/70 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap disabled:opacity-50"
                                >
                                  {t('providers.btn_save_as_disabled')}
                                </button>
                              )}
                              <button
                                type="button"
                                aria-label={t('common.close')}
                                onClick={() => setSaveAuthFailure(null)}
                                className="p-1 rounded-lg opacity-70 hover:opacity-100 hover:bg-black/5 transition-colors cursor-pointer"
                              >
                                <X className="w-3.5 h-3.5" />
                              </button>
                            </div>
                          </div>
                        )}
                      </form>
                    )
                  })()}

                  <div className="pt-4 border-t border-slate-100">
                    {(() => {
                      const chatItems = cardSelectorItems.filter((item) => getModelCategoryInfo(item.name).isChat)
                      const multimodalItems = cardSelectorItems.filter(
                        (item) => getModelCategoryInfo(item.name).isSupportedMultimodal
                      )
                      const enabledMultimodalItems = multimodalItems.filter((item) => item.enabled)
                      const enabledMultimodalCount = enabledMultimodalItems.length
                      const verifiedChatCount = chatItems.filter(
                        (item) => item.status === 'success' && item.enabled
                      ).length
                      const totalChatCount = chatItems.length
                      const unverifiedEnabledChatItems = chatItems.filter(
                        (item) => item.enabled && item.status === 'idle'
                      )
                      const unverifiedEnabledChatCount = unverifiedEnabledChatItems.length
                      const hasUnverifiedOrFailedChat = chatItems.some(
                        (item) => item.enabled && item.status !== 'success'
                      )
                      const inPoolCount = verifiedChatCount + enabledMultimodalCount
                      const eligibleTotal = totalChatCount + multimodalItems.length
                      const imgReady = enabledMultimodalItems.filter((i) => getModelCategoryInfo(i.name).type === 'image').length
                      const audioReady = enabledMultimodalItems.filter((i) => {
                        const tp = getModelCategoryInfo(i.name).type
                        return tp === 'tts' || tp === 'transcribe' || tp === 'music'
                      }).length
                      const videoReady = enabledMultimodalItems.filter((i) => getModelCategoryInfo(i.name).type === 'video').length
                      const embReady = enabledMultimodalItems.filter((i) => getModelCategoryInfo(i.name).type === 'embedding').length
                      const decReady = enabledMultimodalItems.filter((i) => getModelCategoryInfo(i.name).type === 'decision').length
                      const tooltipParts: string[] = []
                      if (totalChatCount > 0) tooltipParts.push(`${t('multimodal.mod_chat')} ${verifiedChatCount}/${totalChatCount}`)
                      if (imgReady > 0) tooltipParts.push(`${t('multimodal.tab_image')} ${imgReady}`)
                      if (audioReady > 0) tooltipParts.push(`${t('multimodal.tab_audio')} ${audioReady}`)
                      if (videoReady > 0) tooltipParts.push(`${t('multimodal.tab_video')} ${videoReady}`)
                      if (embReady > 0) tooltipParts.push(`${t('multimodal.tab_embedding')} ${embReady}`)
                      if (decReady > 0) tooltipParts.push(`${t('multimodal.tab_decision')} ${decReady}`)
                      if (unverifiedEnabledChatCount > 0) {
                        tooltipParts.push(t('providers.badge_pending_short', { count: unverifiedEnabledChatCount }))
                      }
                      return (
                        <ProviderModelSelector
                          resetKey={selectedProvider.id}
                          items={cardSelectorItems}
                          modelScores={modelScores}
                          headerBadge={
                            <AutoPoolCounterPill
                              resetKey={selectedProvider.id}
                              inPoolCount={inPoolCount}
                              eligibleTotal={eligibleTotal}
                              pendingChatCount={unverifiedEnabledChatCount}
                              providerEnabled={selectedProvider.enabled !== false}
                              tooltip={tooltipParts.join(' · ')}
                              probing={cardBatchTesting}
                              onProbePending={
                                !isMediaOnlyProviderType(selectedProvider.rawType) && unverifiedEnabledChatCount > 0
                                  ? () =>
                                    void handleCardBatchTestAll(
                                      unverifiedEnabledChatItems.map((i) => i.name),
                                      { isFilteredSubset: true }
                                    )
                                  : undefined
                              }
                            />
                          }
                          onOpenPlayground={
                            onNavigateTab
                              ? (modelName, modality) => {
                                const apiTab =
                                  modality === 'image'
                                    ? 'image'
                                    : modality === 'video'
                                      ? 'video'
                                      : modality === 'embedding'
                                        ? 'embedding'
                                        : modality === 'decision'
                                          ? 'decision'
                                          : modality === 'tts' || modality === 'transcribe' || modality === 'music'
                                            ? 'audio'
                                            : 'chat'
                                const audioSubMode =
                                  modality === 'transcribe'
                                    ? 'stt'
                                    : modality === 'music'
                                      ? 'music'
                                      : modality === 'tts'
                                        ? 'tts'
                                        : undefined
                                onNavigateTab('playground', {
                                  provider: selectedProvider.id,
                                  model: modelName,
                                  apiTab,
                                  audioSubMode,
                                })
                              }
                              : undefined
                          }
                          hint={
                            verifiedChatCount === 0 && totalChatCount > 0 ? (
                              <p className="text-[11px] text-label-slate-400 leading-relaxed">
                                {t('providers.models_toggle_hint')}
                              </p>
                            ) : unverifiedEnabledChatCount > 0 ? (
                              <p className="text-[11px] text-label-slate-500 leading-relaxed">
                                {t('providers.models_partial_untested_hint', { count: unverifiedEnabledChatCount })}
                              </p>
                            ) : undefined
                          }
                          onFetch={() => void handleCardFetchModels()}
                          fetching={cardFetching}
                          fetchLabel={
                            cardSelectorItems.length === 0
                              ? t('providers.btn_fetch_models_now')
                              : t('providers.btn_refetch_models')
                          }
                          fetchTitle={
                            cardSelectorItems.length === 0
                              ? t('providers.btn_fetch_models_now')
                              : t('providers.btn_refetch_models')
                          }
                          canAutoFetchWhenEmpty={
                            !isVertexProviderType(selectedProvider.rawType) &&
                            selectedProvider.hasCredentials !== false &&
                            !hasUnfilledCloudflareAccountID(selectedProvider.apiUrl || '')
                          }
                          emptyHint={
                            selectedProvider.hasCredentials !== false
                              ? t('providers.drawer_models_empty_ready')
                              : undefined
                          }
                          onBatchProbe={(targets, opts) => void handleCardBatchTestAll(targets, opts)}
                          onStopBatchProbe={cancelCardBatchProbe}
                          hideBatchProbe={isMediaOnlyProviderType(selectedProvider.rawType)}
                          batchProbing={cardBatchTesting}
                          batchProbeEmphasized={chatItems.length === 0 || hasUnverifiedOrFailedChat}
                          batchProbeLabel={
                            chatItems.length === 0 || hasUnverifiedOrFailedChat
                              ? t('providers.btn_probe_models')
                              : t('providers.btn_reprobe_models')
                          }
                          batchProbeTourId="provider-test"
                          batchProgress={cardBatchProgress}
                          onTestSingle={(mName) => void handleCardTestSingleModel(mName)}
                          autoSaveStatus={cardAutoSaveStatus}
                          onRetryAutoSave={() => void handleCardSaveStatus({ silent: true })}
                          onToggleModel={handleCardToggleModelEnabled}
                          onBatchToggle={handleCardBatchToggle}
                          onDisableFailed={handleCardDisableAllFailed}
                          newModelInput={cardNewModelInput}
                          onNewModelInputChange={setCardNewModelInput}
                          onAddModels={() => handleCardAddModels()}
                          onQuickAddModel={(q) => handleCardAddModels(q)}
                          onRemoveModel={handleCardRemoveModel}
                          searchInputMarker
                          tableMaxHeightClass="max-h-[420px]"
                        />
                      )
                    })()}
                  </div>
                </div>
              )}

              {activeTab === 'logs' && (
                <div className="space-y-3 pt-1 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2.5 pb-2.5 border-b border-slate-100">
                    <div className="flex items-center gap-2 text-label-slate-700">
                      <Clock className="w-4 h-4 text-label-violet-600" />
                      <span className="font-bold text-label-slate-900 text-xs">
                        {t('providers.logs_recent_title', { name: selectedProvider.name.split(' (')[0] })}
                      </span>
                      <span className="text-[11px] text-label-slate-400">{t('providers.logs_recent_sub')}</span>
                    </div>

                    <button
                      type="button"
                      onClick={() => {
                        if (onNavigateTab) {
                          onNavigateTab('logs', { provider: selectedProvider.id })
                        }
                      }}
                      className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-violet-50 hover:bg-violet-100 text-label-violet-700 text-xs font-medium border border-violet-200/80 shadow-2xs transition-all cursor-pointer active:scale-95"
                    >
                      <span>{t('providers.btn_goto_all_logs')}</span>
                      <ExternalLink className="w-3.5 h-3.5" />
                    </button>
                  </div>

                  {loadingLogs ? (
                    <div className="flex items-center justify-center py-10 text-label-slate-400 gap-2">
                      <Loader2 className="w-4 h-4 animate-spin text-label-violet-600" />
                      <span>{t('providers.logs_loading', { name: selectedProvider.name.split(' (')[0] })}</span>
                    </div>
                  ) : logResponse?.failed ? <p role="status">{t('overview.logs_failed')}</p> : providerLogs.length === 0 ? (
                    <div className="text-center py-10 bg-slate-50/50 rounded-2xl border border-dashed border-slate-200 text-label-slate-400 space-y-1.5">
                      <p className="font-medium text-label-slate-500">{t('providers.logs_empty_title')}</p>
                      <p className="text-[11px] text-label-slate-400">
                        {t('providers.logs_empty_sub')}
                      </p>
                    </div>
                  ) : (
                    <div className="border border-slate-200/80 rounded-xl overflow-hidden shadow-2xs">
                      <table className="w-full text-left text-xs">
                        <thead>
                          <tr className="bg-slate-50/80 border-b border-slate-100 text-[11px] text-label-slate-400 font-medium whitespace-nowrap">
                            <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_time')}</th>
                            <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_client')}</th>
                            <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_model')}</th>
                            <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_tokens')}</th>
                            <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_latency')}</th>
                            <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_status')}</th>
                          </tr>
                        </thead>
                        <tbody className="divide-y divide-slate-100">
                          {providerLogs.map((log: any) => {
                            const isSuccess = log.success !== false && (log.status === 200 || log.status === 0 || !log.error_msg)
                            const timeStr = log.timestamp
                              ? new Date(log.timestamp).toLocaleTimeString()
                              : log.date || '-'
                            const modelLabel = log.requested_model || log.model || '-'
                            return (
                              <tr key={log.id} className="hover:bg-slate-50/60 transition-colors">
                                <td className="py-2.5 px-3 font-mono text-label-slate-600 text-[11px] whitespace-nowrap">{timeStr}</td>
                                <td className="py-2.5 px-3 whitespace-nowrap">
                                  <span className="px-2 py-0.5 rounded-md text-[10px] font-medium bg-slate-100 text-label-slate-700 border border-slate-200/60 font-mono">
                                    {log.client || '-'}
                                  </span>
                                </td>
                                <td
                                  className="py-2.5 px-3 font-mono text-label-slate-800 text-[11px] font-medium truncate max-w-[170px]"
                                  title={modelLabel}
                                >
                                  {modelLabel}
                                </td>
                                <td className="py-2.5 px-3 font-mono text-label-slate-600 text-[11px]">
                                  {log.total_tokens ? log.total_tokens.toLocaleString() : 0}
                                </td>
                                <td className="py-2.5 px-3 font-mono text-label-slate-600 text-[11px]">
                                  {log.duration_ms ? `${log.duration_ms}ms` : '<10ms'}
                                </td>
                                <td className="py-2.5 px-3">
                                  {isSuccess ? (
                                    <span className="inline-flex items-center gap-1 text-[11px] text-label-emerald-600 font-medium">
                                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shadow-xs shadow-emerald-500/50" />
                                      {t('overview.success')}
                                    </span>
                                  ) : (
                                    <span
                                      className="inline-flex items-center gap-1 text-[11px] text-label-rose-600 font-medium truncate max-w-[200px]"
                                      title={log.error_msg || t('common.error')}
                                    >
                                      <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
                                      {t('overview.failed')} ({log.error_msg ? log.error_msg.slice(0, 18) + '...' : t('common.error')})
                                    </span>
                                  )}
                                </td>
                              </tr>
                            )
                          })}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>
        </ModalSurface>
      )}

      {isAddModalOpen && (() => {
        const presetEntries: { id: ProviderPresetId; label: string; icon: React.ReactNode }[] = [
          { id: 'deepseek', label: 'DeepSeek', icon: <DeepSeekIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'anthropic', label: 'Anthropic', icon: <AnthropicIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'openai', label: 'OpenAI', icon: <OpenAIIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'volcengine', label: t('providers.preset_volcengine'), icon: <VolcengineIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'openrouter', label: 'OpenRouter', icon: <OpenRouterIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'groq', label: 'Groq', icon: <GroqIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'mistral', label: 'Mistral AI', icon: <MistralIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'opencode', label: 'OpenCode Zen', icon: <OpenCodeMark className="w-3 h-3.5 shrink-0" /> },
          { id: 'opencode_go', label: 'OpenCode Go', icon: <OpenCodeMark className="w-3 h-3.5 shrink-0 text-label-violet-600" /> },
          { id: 'aistudio', label: 'AI Studio', icon: <AiStudioIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'vertex', label: 'Vertex AI', icon: <GcpIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'nvidia', label: 'NVIDIA NIM', icon: <NvidiaIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'cloudflare', label: 'Cloudflare AI', icon: <CloudflareIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'fal', label: 'fal.ai', icon: <FalIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'kie', label: 'kie.ai', icon: <KieIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'replicate', label: 'Replicate', icon: <ReplicateIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'seeapi', label: 'SeeAPI', icon: <SeeApiIcon className="w-3.5 h-3.5 shrink-0" /> },
        ]
        const customPresetEntry = {
          id: 'custom' as ProviderPresetId,
          label: t('providers.modal_preset_custom'),
          icon: <SlidersHorizontal className="w-3.5 h-3.5 shrink-0 text-label-slate-500" />,
        }
        const activePresetItem = presetEntries.find((item) => item.id === selectedPreset) || null
        const isPresetSummaryCompact = !showEndpointConfig && Boolean(activePresetItem)
        const addBaseURLPlaceholder = resolveDefaultBaseURL({
          type: formType,
          location: formLocation,
          preset: selectedPreset,
        })
        const addEffectiveSummaryBaseURL =
          isVertexProviderType(formType) && formAuthType === 'credentials_json'
            ? vertexHostForLocation(formLocation)
            : formBaseURL.trim() || addBaseURLPlaceholder
        const addApiKeyPlaceholder = resolveApiKeyPlaceholder({
          type: formType,
          baseURL: formBaseURL,
          preset: selectedPreset,
        })
        const addModelsPlaceholder = resolveModelsPlaceholder({
          type: formType,
          baseURL: formBaseURL,
          preset: selectedPreset,
        })
        const shortProtocolBadge =
          formType === 'openai_chat'
            ? 'OpenAI Chat'
            : formType === 'openai_responses'
              ? 'OpenAI Responses'
              : formType === 'anthropic'
                ? 'Anthropic'
                : formType === 'google_ai_studio'
                  ? 'Gemini API'
                  : formType === 'gcp_vertex_ai'
                    ? 'Vertex AI'
                    : formType === 'fal'
                      ? 'fal Queue'
                      : formType === 'kie'
                        ? 'kie Jobs'
                        : formType === 'replicate'
                          ? 'Predictions'
                          : formType === 'seeapi'
                            ? 'SeeAPI (Chat + Media)'
                            : 'OpenAI Compatible'
        return (
          <ModalSurface
            placement="end"
            maxWidthClass="max-w-3xl"
            label={t('providers.modal_add_title')}
            onDismiss={requestCloseEditor}
          >
            <div
              onClick={(e) => e.stopPropagation()}
              className="bg-panel h-full w-full shadow-2xl border-l border-slate-200/80 flex flex-col overflow-hidden animate-in fade-in slide-in-from-right-4 duration-200"
            >
              {/* Fixed macOS Drawer Header */}
              <div className="px-6 py-4 border-b border-slate-200/80 flex items-center justify-between gap-3 bg-slate-50/50 shrink-0">
                <div className="flex items-center gap-2.5 min-w-0">
                  <div className="w-8 h-8 rounded-xl bg-violet-50 border border-violet-200/80 text-label-violet-700 flex items-center justify-center shrink-0">
                    <Plus className="w-4 h-4 stroke-[2.5]" />
                  </div>
                  <div className="min-w-0">
                    <h3 className="text-sm font-bold text-label-slate-900 leading-tight truncate">
                      {t('providers.modal_add_title')}
                    </h3>
                    <p className="text-[11px] text-label-slate-500 mt-0.5 truncate">
                      {t('providers.modal_add_subtitle')}
                    </p>
                  </div>
                </div>
                <button
                  type="button"
                  aria-label={t('common.close')}
                  disabled={isSaving || isBatchTesting || isVerifyingAuth}
                  onClick={requestCloseEditor}
                  className="p-1.5 rounded-xl text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer disabled:opacity-50 shrink-0"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>

              {toastMsg && (
                <div
                  role="status"
                  className={`px-6 py-2 text-xs font-medium border-b shrink-0 ${toastMsg.type === 'error'
                    ? 'bg-rose-50 border-rose-200/70 text-label-rose-800'
                    : 'bg-slate-50 border-slate-200/70 text-label-slate-700'
                    }`}
                >
                  {toastMsg.text}
                </div>
              )}

              {/* Split Body: Left macOS Preset Sidebar + Right Form Pane */}
              <div className="flex-1 min-h-0 flex flex-col sm:flex-row overflow-hidden">
                <aside className="sm:w-[192px] shrink-0 bg-slate-50/80 dark:bg-canvas/55 border-b sm:border-b-0 sm:border-r border-slate-200/70 flex flex-col min-h-0">
                  <div className="hidden sm:flex items-center gap-1.5 px-3 pt-3 pb-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-label-slate-400 shrink-0">
                    <Sparkles className="w-3 h-3 text-label-violet-500" />
                    <span>{t('providers.modal_sidebar_presets')}</span>
                  </div>
                  <div
                    data-tour="form-presets"
                    className="flex sm:flex-col gap-1 sm:gap-0.5 px-2.5 py-2 sm:px-2 sm:py-1 overflow-x-auto sm:overflow-x-visible sm:overflow-y-auto flex-1"
                  >
                    {presetEntries.map((item) => {
                      const isSelected = selectedPreset === item.id
                      return (
                        <button
                          key={item.id}
                          type="button"
                          aria-pressed={isSelected}
                          disabled={isSaving || isBatchTesting || isVerifyingAuth}
                          onClick={() => applyPreset(item.id)}
                          className={`inline-flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-[11.5px] whitespace-nowrap sm:w-full text-left transition-all cursor-pointer shrink-0 disabled:opacity-50 disabled:cursor-not-allowed ${isSelected
                            ? 'bg-violet-50 text-label-violet-900 font-semibold ring-1 ring-inset ring-violet-300/70 shadow-2xs'
                            : 'text-label-slate-700 hover:bg-slate-200/55 dark:hover:bg-slate-100/40 font-medium'
                            }`}
                        >
                          {item.icon}
                          <span className="truncate">{item.label}</span>
                        </button>
                      )
                    })}

                    <div className="hidden sm:block my-1.5 mx-1 border-t border-slate-200/70 shrink-0" />

                    <button
                      type="button"
                      aria-pressed={selectedPreset === 'custom'}
                      disabled={isSaving || isBatchTesting || isVerifyingAuth}
                      onClick={() => applyPreset('custom')}
                      className={`inline-flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-[11.5px] whitespace-nowrap sm:w-full text-left transition-all cursor-pointer shrink-0 disabled:opacity-50 disabled:cursor-not-allowed ${selectedPreset === 'custom'
                        ? 'bg-violet-50 text-label-violet-900 font-semibold ring-1 ring-inset ring-violet-300/70 shadow-2xs'
                        : 'text-label-slate-700 hover:bg-slate-200/55 dark:hover:bg-slate-100/40 font-medium'
                        }`}
                    >
                      {customPresetEntry.icon}
                      <span className="truncate">{customPresetEntry.label}</span>
                    </button>
                  </div>

                  {onOpenCloudImport && (
                    <div className="hidden sm:block px-2.5 py-2 border-t border-slate-200/70 shrink-0">
                      <button
                        type="button"
                        disabled={isSaving || isBatchTesting || isVerifyingAuth}
                        onClick={() => {
                          closeAddModal()
                          onOpenCloudImport('catalog')
                        }}
                        title={t('providers.modal_cloud_import_hint')}
                        className="w-full inline-flex items-center gap-1.5 px-2 py-1.5 rounded-lg text-[11px] font-medium text-label-slate-500 hover:text-label-violet-700 hover:bg-panel/80 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        <Cloud className="w-3.5 h-3.5 text-label-slate-400 shrink-0" />
                        <span className="truncate">{t('providers.modal_cloud_import_short')}</span>
                      </button>
                    </div>
                  )}
                </aside>

                <form
                  id="provider-editor-form"
                  onSubmit={handleSaveUpstream}
                  noValidate
                  className="flex-1 min-w-0 overflow-y-auto [scrollbar-gutter:stable] px-6 py-5 space-y-4 text-xs"
                >
                  {/* Compact Preset Connection Summary Bar (official presets in Add mode) */}
                  {isPresetSummaryCompact && activePresetItem && (
                    <div className="flex items-center justify-between gap-2.5 px-3 py-2 rounded-xl bg-slate-50/90 border border-slate-200/80">
                      <div className="flex items-center gap-2.5 min-w-0">
                        <div className="w-7 h-7 rounded-lg bg-panel border border-slate-200/80 flex items-center justify-center shrink-0 shadow-2xs">
                          {activePresetItem.icon}
                        </div>
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className="text-xs font-semibold text-label-slate-900 truncate">
                              {activePresetItem.label}
                            </span>
                            <span
                              data-tour="form-type"
                              className="text-[10px] px-1.5 py-0.5 rounded-md bg-panel border border-slate-200/80 text-label-slate-600 font-medium shrink-0"
                            >
                              {shortProtocolBadge}
                            </span>
                          </div>
                          <div
                            data-tour="form-base-url"
                            title={addEffectiveSummaryBaseURL}
                            className="text-[10.5px] font-mono text-label-slate-400 truncate mt-0.5"
                          >
                            {addEffectiveSummaryBaseURL}
                          </div>
                        </div>
                      </div>
                      <button
                        type="button"
                        onClick={() => setShowEndpointConfig(true)}
                        className="px-2 py-1 rounded-lg text-[11px] font-medium text-label-slate-500 hover:text-label-violet-700 hover:bg-panel border border-transparent hover:border-slate-200/80 transition-colors cursor-pointer shrink-0"
                      >
                        {t('providers.modal_edit_connection')}
                      </button>
                    </div>
                  )}

                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label className="block font-semibold text-label-slate-700 mb-1">
                        {t('providers.modal_id_label')} <span className="text-label-rose-500">*</span>
                      </label>
                      <input
                        type="text"
                        data-tour="form-name"
                        placeholder={t('providers.modal_id_multi_placeholder')}
                        value={formName}
                        onChange={(e) => setFormName(e.target.value)}
                        className="w-full px-3 py-1.5 rounded-xl border border-slate-200 font-mono text-xs transition-all text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
                      />
                      <span className="text-[10px] text-label-slate-400 mt-0.5 block">
                        {t('providers.modal_id_multi_hint')}
                      </span>
                    </div>

                    <div>
                      <label className="block font-semibold text-label-slate-700 mb-1">
                        {t('providers.modal_label_title')}
                      </label>
                      <input
                        type="text"
                        placeholder={t('providers.modal_label_placeholder')}
                        value={formLabel}
                        onChange={(e) => setFormLabel(e.target.value)}
                        className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 text-xs transition-all"
                      />
                      <span className="text-[10px] text-label-slate-400 mt-0.5 block">
                        {t('providers.modal_label_hint')}
                      </span>
                    </div>
                  </div>

                  {!isPresetSummaryCompact && (
                    <div data-tour="form-type">
                      <div className="flex items-center justify-between mb-1">
                        <label className="block font-semibold text-label-slate-700">{t('providers.modal_type_label')}</label>
                        {activePresetItem && (
                          <button
                            type="button"
                            onClick={() => setShowEndpointConfig(false)}
                            className="text-[11px] font-medium text-label-slate-400 hover:text-label-violet-700 cursor-pointer"
                          >
                            {t('providers.modal_collapse_connection')}
                          </button>
                        )}
                      </div>
                      <CustomSelect
                        value={formType}
                        searchable={false}
                        triggerClassName="py-1.5"
                        options={[
                          { value: 'openai_chat', label: t('providers.modal_type_openai_chat') },
                          { value: 'openai_responses', label: t('providers.modal_type_openai_responses') },
                          { value: 'anthropic', label: t('providers.modal_type_anthropic') },
                          { value: 'google_ai_studio', label: t('providers.modal_type_google_ai_studio') },
                          { value: 'gcp_vertex_ai', label: t('providers.modal_type_gcp_vertex_ai') },
                          { value: 'fal', label: t('providers.modal_type_fal') },
                          { value: 'kie', label: t('providers.modal_type_kie') },
                          { value: 'replicate', label: t('providers.modal_type_replicate') },
                          { value: 'seeapi', label: t('providers.modal_type_seeapi') },
                          { value: 'openai_compatible', label: t('providers.modal_type_openai_compatible') },
                        ]}
                        onChange={(next) => {
                          setFormType(next)
                          setFormBaseURL((prev) => resolveBaseURLOnProtocolChange(next, prev, formLocation))
                        }}
                      />
                    </div>
                  )}

                  {selectedPreset === 'openai' && isPresetSummaryCompact && (
                    <div>
                      <label className="block font-semibold text-label-slate-700 mb-1">
                        {t('providers.openai_api_mode_label')}
                      </label>
                      <div
                        role="tablist"
                        aria-label={t('providers.openai_api_mode_label')}
                        className="grid grid-cols-2 p-[2px] h-[30px] rounded-[9px] bg-slate-200/75 dark:bg-canvas/90 ring-1 ring-inset ring-black/[0.05] dark:ring-white/[0.06] select-none"
                      >
                        {(
                          [
                            { value: 'openai_chat', label: 'Chat Completions', baseName: 'openai' },
                            { value: 'openai_responses', label: 'Responses API', baseName: 'openai-responses' },
                          ] as const
                        ).map((opt) => {
                          const active = formType === opt.value
                          return (
                            <button
                              key={opt.value}
                              type="button"
                              role="tab"
                              aria-selected={active}
                              onClick={() => {
                                setFormType(opt.value)
                                if (/^openai(?:-(?:chat|responses))?(?:-\d+)?$/.test(formName.trim())) {
                                  setFormName(nextUniqueProviderName(opt.baseName))
                                }
                              }}
                              className={`w-full h-full rounded-[7px] text-xs font-medium leading-none transition-all duration-150 cursor-pointer ${active
                                ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                                : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                                }`}
                            >
                              {opt.label}
                            </button>
                          )
                        })}
                      </div>
                    </div>
                  )}

                  {selectedPreset === 'volcengine' && (
                    <div>
                      <label className="block font-semibold text-label-slate-700 mb-1">
                        {t('providers.ark_plan_mode_label')}
                      </label>
                      <div
                        role="tablist"
                        aria-label={t('providers.ark_plan_mode_label')}
                        className="grid grid-cols-3 p-[2px] h-[30px] rounded-[9px] bg-slate-200/75 dark:bg-canvas/90 ring-1 ring-inset ring-black/[0.05] dark:ring-white/[0.06] select-none"
                      >
                        {(
                          [
                            { id: 'payg', label: t('providers.ark_plan_payg'), baseName: 'volcengine' },
                            { id: 'coding', label: t('providers.ark_plan_coding'), baseName: 'volcengine-coding' },
                            { id: 'agent', label: t('providers.ark_plan_agent'), baseName: 'volcengine-plan' },
                          ] as const
                        ).map((opt) => {
                          const active = resolveVolcenginePlanMode(formBaseURL) === opt.id
                          return (
                            <button
                              key={opt.id}
                              type="button"
                              role="tab"
                              aria-selected={active}
                              onClick={() => {
                                setFormBaseURL((prev) => buildVolcenginePlanBaseURL(prev, opt.id, formType))
                                if (/^volcengine(?:-(?:coding|plan))?(?:-\d+)?$/.test(formName.trim())) {
                                  setFormName(nextUniqueProviderName(opt.baseName))
                                }
                              }}
                              className={`w-full h-full px-1.5 truncate rounded-[7px] text-[11px] font-medium leading-none transition-all duration-150 cursor-pointer ${active
                                ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                                : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                                }`}
                            >
                              {opt.label}
                            </button>
                          )
                        })}
                      </div>
                    </div>
                  )}

                  {isVertexProviderType(formType) && (
                    <>
                      <div>
                        <label className="block font-semibold text-label-slate-700 mb-1">
                          {t('providers.auth_type_label')}
                        </label>
                        <div
                          role="tablist"
                          aria-label={t('providers.auth_type_label')}
                          className="grid grid-cols-2 p-[2px] h-[30px] rounded-[9px] bg-slate-200/75 dark:bg-canvas/90 ring-1 ring-inset ring-black/[0.05] dark:ring-white/[0.06] select-none"
                        >
                          <button
                            type="button"
                            role="tab"
                            aria-selected={formAuthType === 'api_key'}
                            onClick={() => setFormAuthType('api_key')}
                            className={`w-full h-full rounded-[7px] text-xs font-medium leading-none transition-all duration-150 cursor-pointer ${formAuthType === 'api_key'
                              ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                              : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                              }`}
                          >
                            {t('providers.auth_type_api_key')}
                          </button>
                          <button
                            type="button"
                            role="tab"
                            aria-selected={formAuthType === 'credentials_json'}
                            onClick={() => setFormAuthType('credentials_json')}
                            className={`w-full h-full rounded-[7px] text-xs font-medium leading-none transition-all duration-150 cursor-pointer ${formAuthType === 'credentials_json'
                              ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                              : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                              }`}
                          >
                            {t('providers.auth_type_credentials_json')}
                          </button>
                        </div>

                        {localGcpAdc?.found && (formAuthType !== 'credentials_json' || formCredentialsJSON.trim() === '') && (
                          <div className="mt-2 flex items-center justify-between gap-2 px-3 py-2 rounded-xl bg-emerald-50/70 border border-emerald-200/70 text-[11px] text-label-emerald-800">
                            <div className="flex items-center gap-1.5 min-w-0">
                              <Sparkles className="w-3.5 h-3.5 text-label-emerald-600 shrink-0" />
                              <span className="truncate font-medium">
                                {t('providers.local_adc_detected', {
                                  path: localGcpAdc.display_path || 'gcloud',
                                })}
                              </span>
                            </div>
                            <button
                              type="button"
                              onClick={handleImportLocalGcpAdc}
                              disabled={isImportingLocalAdc}
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-panel hover:bg-emerald-100/70 text-label-emerald-700 border border-emerald-200 text-[11px] font-semibold shadow-2xs transition-all cursor-pointer shrink-0 disabled:opacity-50"
                            >
                              {isImportingLocalAdc && <Loader2 className="w-3 h-3 animate-spin" />}
                              <span>{t('providers.local_adc_import_btn')}</span>
                            </button>
                          </div>
                        )}
                      </div>

                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                        <div>
                          <div className="flex items-center gap-1 mb-1">
                            <label htmlFor="provider-project-id" className="font-semibold text-label-slate-700">
                              {t('providers.project_id_label')}
                              {formAuthType === 'credentials_json' && <span className="text-label-rose-500 ml-0.5">*</span>}
                            </label>
                            <VertexFieldHelpTip text={t('providers.project_id_how_to_find')} />
                          </div>
                          <input
                            id="provider-project-id"
                            type="text"
                            placeholder={t('providers.project_id_placeholder')}
                            value={formProjectID}
                            onChange={(e) => setFormProjectID(e.target.value)}
                            aria-describedby="provider-project-id-help"
                            className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                          />
                          <p id="provider-project-id-help" className="text-[10px] text-label-slate-400 mt-0.5">
                            {formAuthType === 'credentials_json'
                              ? t('providers.project_id_help_creds')
                              : t('providers.project_id_help')}
                          </p>
                        </div>

                        <div>
                          <div className="flex items-center gap-1 mb-1">
                            <label htmlFor="provider-location" className="font-semibold text-label-slate-700">
                              {t('providers.location_label')}
                            </label>
                            <VertexFieldHelpTip text={t('providers.location_how_to_choose')} align="right" />
                          </div>
                          <input
                            id="provider-location"
                            type="text"
                            placeholder={t('providers.location_placeholder')}
                            value={formLocation}
                            onChange={(e) => {
                              const nextLoc = e.target.value
                              setFormLocation(nextLoc)
                              const trimmedLoc = nextLoc.trim().toLowerCase()
                              if (isOfficialVertexHostURL(formBaseURL) && (!trimmedLoc || isValidVertexLocation(trimmedLoc))) {
                                setFormBaseURL(vertexHostForLocation(trimmedLoc))
                              }
                            }}
                            aria-describedby="provider-location-help"
                            className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                          />
                          <p id="provider-location-help" className="text-[10px] text-label-slate-400 mt-0.5">
                            {t('providers.location_help')}
                          </p>
                        </div>
                      </div>
                    </>
                  )}

                  {isVertexProviderType(formType) && formAuthType === 'credentials_json' ? (
                    <div className="space-y-1.5">
                      <div className="flex items-center justify-between gap-2">
                        <label htmlFor="provider-credentials-json" className="font-semibold text-label-slate-700 inline-flex items-center gap-1.5 flex-wrap">
                          <span>
                            {t('providers.credentials_json_label')} <span className="text-label-rose-500">*</span>
                          </span>
                          {isCurrentAuthVerified && (
                            <span
                              className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full border text-[10px] font-medium ${currentVerifiedAuthKind === 'quota_limited'
                                ? 'bg-sky-50 border-sky-200/80 text-label-sky-700'
                                : 'bg-emerald-50 border-emerald-200/80 text-label-emerald-700'
                                }`}
                            >
                              <span
                                className={`w-1.5 h-1.5 rounded-full shrink-0 ${currentVerifiedAuthKind === 'quota_limited' ? 'bg-sky-500' : 'bg-emerald-500'
                                  }`}
                              />
                              <span>
                                {currentVerifiedAuthKind === 'quota_limited'
                                  ? t('providers.badge_auth_verified_quota')
                                  : t('providers.badge_auth_verified')}
                              </span>
                            </span>
                          )}
                        </label>
                        <div className="flex items-center gap-1.5">
                          <input
                            ref={credentialsFileInputRef}
                            type="file"
                            accept=".json,application/json"
                            className="hidden"
                            onChange={handleCredentialsFileUpload}
                          />
                          {isMaskedSecretValue(formCredentialsJSON) && (
                            <button
                              type="button"
                              onClick={handleRevealCredentialsJSON}
                              disabled={isRevealingCreds}
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-slate-100 hover:bg-slate-200/80 text-label-slate-700 text-[11px] font-medium transition-all cursor-pointer disabled:opacity-50"
                            >
                              {isRevealingCreds ? (
                                <Loader2 className="w-3 h-3 animate-spin" />
                              ) : (
                                <Eye className="w-3 h-3" />
                              )}
                              <span>{t('providers.credentials_json_reveal')}</span>
                            </button>
                          )}
                          {formCredentialsJSON.trim() !== '' && (
                            <button
                              type="button"
                              onClick={() => setFormCredentialsJSON('')}
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-slate-100 hover:bg-rose-50 hover:text-label-rose-700 text-label-slate-600 text-[11px] font-medium transition-all cursor-pointer"
                            >
                              <X className="w-3 h-3" />
                              <span>{t('providers.credentials_json_clear')}</span>
                            </button>
                          )}
                          {localGcpAdc?.found && formCredentialsJSON.trim() !== '' && (
                            <button
                              type="button"
                              onClick={handleImportLocalGcpAdc}
                              disabled={isImportingLocalAdc}
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-emerald-50 hover:bg-emerald-100 text-label-emerald-700 border border-emerald-200/80 text-[11px] font-medium transition-all cursor-pointer disabled:opacity-50"
                            >
                              {isImportingLocalAdc ? (
                                <Loader2 className="w-3 h-3 animate-spin" />
                              ) : (
                                <Sparkles className="w-3 h-3" />
                              )}
                              <span>{t('providers.local_adc_use_btn')}</span>
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={() => credentialsFileInputRef.current?.click()}
                            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80 text-[11px] font-medium transition-all cursor-pointer"
                          >
                            <Upload className="w-3 h-3" />
                            <span>{t('providers.credentials_json_upload')}</span>
                          </button>
                        </div>
                      </div>
                      <textarea
                        id="provider-credentials-json"
                        data-tour="form-auth"
                        rows={4}
                        readOnly={isMaskedSecretValue(formCredentialsJSON)}
                        value={isMaskedSecretValue(formCredentialsJSON) ? '••••••••' : formCredentialsJSON}
                        onChange={(e) => applyCredentialsJSONText(e.target.value)}
                        placeholder={t('providers.credentials_json_placeholder')}
                        className={`w-full px-3 py-2 rounded-xl border border-slate-200 font-mono text-[11px] leading-relaxed transition-all focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 ${isMaskedSecretValue(formCredentialsJSON)
                          ? 'bg-slate-50 text-label-slate-500 cursor-default'
                          : 'bg-panel text-label-slate-800 placeholder-slate-400'
                          }`}
                      />
                      {isMaskedSecretValue(formCredentialsJSON) && (
                        <p className="text-[10px] text-label-emerald-700 font-medium">
                          {t('providers.credentials_json_saved_hint')}
                        </p>
                      )}
                      <div className="flex items-center justify-between gap-2 text-[10px] text-label-slate-400">
                        <span>{t('providers.credentials_json_base_url_hint')}</span>
                        <button
                          type="button"
                          onClick={() => void api.openExternal(VERTEX_AI_GUIDE_URL)}
                          className="inline-flex items-center gap-0.5 text-[11px] font-medium text-label-violet-600 hover:text-label-violet-800 hover:underline shrink-0 cursor-pointer"
                        >
                          <span>{t('providers.btn_get_api_key_short')}</span>
                          <ExternalLink className="w-3 h-3 shrink-0 opacity-80" />
                        </button>
                      </div>
                    </div>
                  ) : (
                    <>
                      {(selectedPreset === 'cloudflare' || isCloudflareWorkersAIURL(formBaseURL)) && !isVertexProviderType(formType) && (
                        <div>
                          <div className="flex items-center gap-1 mb-1">
                            <label htmlFor="provider-cf-account-id" className="font-semibold text-label-slate-700">
                              {t('providers.cf_account_id_label')}{' '}
                              <span className="text-label-rose-500">*</span>
                            </label>
                            <VertexFieldHelpTip
                              text={t('providers.cf_account_id_how_to_find')}
                              url={CLOUDFLARE_AI_GUIDE_URL}
                            />
                          </div>
                          <input
                            id="provider-cf-account-id"
                            type="text"
                            placeholder={t('providers.cf_account_id_placeholder')}
                            value={extractCloudflareAccountID(formBaseURL)}
                            onChange={(e) => setFormBaseURL(cloudflareWorkersAIBaseURL(e.target.value))}
                            className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                          />
                        </div>
                      )}

                      {!isPresetSummaryCompact && (
                        <div>
                          <label className="block font-semibold text-label-slate-700 mb-1 flex items-center justify-between">
                            <span>{t('providers.modal_base_url_label')}</span>
                            <Globe className="w-3.5 h-3.5 text-label-slate-400" />
                          </label>
                          <input
                            type="text"
                            data-tour="form-base-url"
                            placeholder={addBaseURLPlaceholder}
                            value={formBaseURL}
                            onChange={(e) => setFormBaseURL(e.target.value)}
                            className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                          />
                        </div>
                      )}

                      <div>
                        <div className="mb-1 flex items-center justify-between gap-2">
                          <span className="inline-flex items-center gap-1.5 flex-wrap">
                            <label htmlFor="provider-api-key" className="font-semibold text-label-slate-700">
                              {t('providers.modal_api_key_label')}{' '}
                              <span className="text-label-rose-500">*</span>
                            </label>
                            {isCurrentAuthVerified && (
                              <span
                                className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full border text-[10px] font-medium ${currentVerifiedAuthKind === 'quota_limited'
                                  ? 'bg-sky-50 border-sky-200/80 text-label-sky-700'
                                  : 'bg-emerald-50 border-emerald-200/80 text-label-emerald-700'
                                  }`}
                              >
                                <span
                                  className={`w-1.5 h-1.5 rounded-full shrink-0 ${currentVerifiedAuthKind === 'quota_limited' ? 'bg-sky-500' : 'bg-emerald-500'
                                    }`}
                                />
                                <span>
                                  {currentVerifiedAuthKind === 'quota_limited'
                                    ? t('providers.badge_auth_verified_quota')
                                    : t('providers.badge_auth_verified')}
                                </span>
                              </span>
                            )}
                          </span>
                          {(() => {
                            const modalKeyUrl = resolveProviderKeyGuideUrl({
                              name: formName,
                              baseUrl: formBaseURL,
                              type: formType,
                              preset: selectedPreset,
                            })
                            return modalKeyUrl ? (
                              <button
                                type="button"
                                onClick={() => void api.openExternal(modalKeyUrl)}
                                className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-800 cursor-pointer shrink-0"
                              >
                                <span>{t('providers.btn_get_api_key')}</span>
                                <ExternalLink className="w-3 h-3" />
                              </button>
                            ) : (
                              <KeyRound className="w-3.5 h-3.5 text-label-slate-400" />
                            )
                          })()}
                        </div>
                        <div className="relative">
                          <input
                            id="provider-api-key"
                            type={showKey ? 'text' : 'password'}
                            data-tour="form-auth"
                            data-initial-focus=""
                            placeholder={addApiKeyPlaceholder}
                            value={formApiKey}
                            onChange={(e) => setFormApiKey(e.target.value)}
                            className="w-full px-3 py-1.5 pr-16 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                          />
                          <div className="absolute right-2 top-1/2 -translate-y-1/2 flex items-center gap-1">
                            {formApiKey && !formApiKey.includes('•') && (
                              <button
                                type="button"
                                onClick={async () => {
                                  const ok = await copyToClipboard(formApiKey)
                                  if (ok) {
                                    setCopiedModalKey(true)
                                    setTimeout(() => setCopiedModalKey(false), 1800)
                                  } else {
                                    showToast(t('common.copy_failed'), 'error')
                                  }
                                }}
                                title={t('providers.modal_copy_key')}
                                className="p-1 rounded text-label-slate-400 hover:text-label-violet-600 hover:bg-slate-100 transition-colors cursor-pointer"
                              >
                                {copiedModalKey ? <Check className="w-3.5 h-3.5 text-label-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                              </button>
                            )}
                            <button
                              type="button"
                              onClick={() => setShowKey(!showKey)}
                              title={showKey ? t('providers.modal_hide_key') : t('providers.modal_show_key')}
                              className="p-1 rounded text-label-slate-400 hover:text-label-slate-600 hover:bg-slate-100 transition-colors cursor-pointer"
                            >
                              {showKey ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                            </button>
                          </div>
                        </div>
                      </div>
                    </>
                  )}

                  <div className="pt-2 border-t border-slate-100">
                    <ProviderModelSelector
                      resetKey={`add:${modalSelectorResetNonce}`}
                      items={modalSelectorItems}
                      modelScores={modelScores}
                      headerExtraLeft={
                        <button
                          type="button"
                          onClick={() => {
                            if (modelViewMode === 'pills') {
                              setModelViewMode('text')
                            } else {
                              const currentSelectedCsv = selectedModelPills.map((p) => p.name).join(', ')
                              if (formModels.trim() !== currentSelectedCsv.trim()) {
                                syncPillsFromString(formModels)
                                setModalSelectorResetNonce((n) => n + 1)
                              }
                              setModelViewMode('pills')
                            }
                          }}
                          className="text-[11px] text-label-violet-600 hover:text-label-violet-800 hover:underline cursor-pointer shrink-0"
                        >
                          {modelViewMode === 'pills' ? t('providers.modal_switch_text') : t('providers.modal_switch_pills')}
                        </button>
                      }
                      hint={(() => {
                        const presetMap: Record<string, string[]> = {
                          fal: ['fal-ai/flux/dev', 'fal-ai/flux-schnell', 'fal-ai/kling-video/v2.1/standard/image-to-video', 'fal-ai/kokoro/american-english', 'fal-ai/whisper'],
                          kie: ['kling-v2', 'veo-3-fast', 'suno-v4_5', 'nano-banana'],
                          replicate: ['black-forest-labs/flux-schnell', 'kwaivgi/kling-v2', 'openai/whisper', 'meta/musicgen'],
                          seeapi: ['nano-banana-3', 'happywan', 'seedance-2.5'],
                        }
                        const presets = presetMap[formType]
                        if (!presets || modelViewMode !== 'pills') return undefined
                        const missingPresets = presets.filter((pid) => !modelPills.some((p) => p.name === pid))
                        return (
                          <div className="space-y-1.5">
                            <div className="flex items-center justify-between gap-2">
                              <span className="text-[10.5px] font-semibold text-label-slate-500">
                                {t('multimodal.preset_models_hint')}
                              </span>
                              {missingPresets.length > 0 && (
                                <button
                                  type="button"
                                  onClick={() => {
                                    const next = [
                                      ...modelPills.map((p) =>
                                        presets.includes(p.name) ? { ...p, selected: true } : p
                                      ),
                                      ...missingPresets.map((pid) => ({
                                        name: pid,
                                        status: 'idle' as const,
                                        selected: true,
                                      })),
                                    ]
                                    setModelPills(next)
                                    setFormModels(next.filter(isPillSelected).map((p) => p.name).join(', '))
                                  }}
                                  className="text-[10.5px] font-semibold text-label-violet-600 hover:text-label-violet-800 hover:underline cursor-pointer"
                                >
                                  {t('multimodal.preset_fill_all')}
                                </button>
                              )}
                            </div>
                            <div className="flex flex-wrap gap-1.5">
                              {presets.map((pid) => {
                                const exists = modelPills.some((p) => p.name === pid)
                                return (
                                  <button
                                    key={pid}
                                    type="button"
                                    onClick={() => {
                                      const next = exists
                                        ? modelPills.map((p) => (p.name === pid ? { ...p, selected: true } : p))
                                        : [...modelPills, { name: pid, status: 'idle' as const, selected: true }]
                                      setModelPills(next)
                                      setFormModels(next.filter(isPillSelected).map((p) => p.name).join(', '))
                                    }}
                                    className={`px-2 py-0.5 rounded-md border text-[10.5px] font-mono cursor-pointer transition-colors ${exists
                                      ? 'border-emerald-200 bg-emerald-50/70 text-label-emerald-700'
                                      : 'border-slate-200 bg-slate-50 hover:border-violet-300 hover:bg-violet-50 text-label-slate-700'
                                      }`}
                                  >
                                    {exists ? '✓ ' : '+ '}
                                    {pid}
                                  </button>
                                )
                              })}
                            </div>
                          </div>
                        )
                      })()}
                      textMode={modelViewMode === 'text'}
                      textModeContent={
                        <div>
                          <input
                            type="text"
                            data-tour="form-models"
                            placeholder={addModelsPlaceholder}
                            value={formModels}
                            onChange={(e) => {
                              setFormModels(e.target.value)
                              parsePillsFromString(e.target.value)
                            }}
                            className="w-full px-3 py-2 rounded-xl border border-slate-200 bg-panel text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                          />
                          <span className="text-[10.5px] text-label-slate-400 mt-1 block">
                            {t('providers.modal_models_comma_hint')}
                          </span>
                          {(() => {
                            const presetMap: Record<string, string[]> = {
                              fal: ['fal-ai/flux/dev', 'fal-ai/flux-schnell', 'fal-ai/kling-video/v2.1/standard/image-to-video', 'fal-ai/kokoro/american-english', 'fal-ai/whisper'],
                              kie: ['kling-v2', 'veo-3-fast', 'suno-v4_5', 'nano-banana'],
                              replicate: ['black-forest-labs/flux-schnell', 'kwaivgi/kling-v2', 'openai/whisper', 'meta/musicgen'],
                              seeapi: ['nano-banana-3', 'happywan', 'seedance-2.5'],
                            }
                            const presets = presetMap[formType]
                            if (!presets) return null
                            return (
                              <div className="mt-2 space-y-1">
                                <span className="text-[10px] font-semibold text-label-slate-500 block">
                                  {t('multimodal.preset_models_hint')}
                                </span>
                                <div className="flex flex-wrap gap-1.5">
                                  {presets.map((pid) => (
                                    <button
                                      key={pid}
                                      type="button"
                                      onClick={() => {
                                        const parts = formModels.split(',').map((s) => s.trim()).filter(Boolean)
                                        if (!parts.includes(pid)) {
                                          const next = [...parts, pid].join(', ')
                                          setFormModels(next)
                                          parsePillsFromString(next)
                                        }
                                      }}
                                      className="px-2 py-0.5 rounded-md border border-slate-200 bg-slate-50 hover:border-violet-300 hover:bg-violet-50 text-[10.5px] font-mono text-label-slate-700 cursor-pointer transition-colors"
                                    >
                                      + {pid}
                                    </button>
                                  ))}
                                </div>
                              </div>
                            )
                          })()}
                        </div>
                      }
                      onFetch={() => void handleFetchModels()}
                      fetching={isFetchingModels}
                      fetchDisabled={isVerifyingAuth}
                      fetchLabel={
                        modelPills.length === 0
                          ? t('providers.btn_fetch_models_now')
                          : t('providers.btn_refetch_models')
                      }
                      fetchTitle={
                        modelPills.length === 0
                          ? t('providers.btn_fetch_models_now')
                          : t('providers.btn_refetch_models')
                      }
                      fetchTourId="form-fetch-models"
                      canAutoFetchWhenEmpty={
                        !isVertexProviderType(formType) &&
                        !hasUnfilledCloudflareAccountID(formBaseURL)
                      }
                      onBatchProbe={(targets, opts) => void handleBatchTestAll(targets, opts)}
                      onStopBatchProbe={cancelModalBatchProbe}
                      hideBatchProbe={isMediaOnlyProviderType(formType)}
                      emptyHint={
                        isMediaOnlyProviderType(formType)
                          ? t('multimodal.provider_empty_models_hint')
                          : undefined
                      }
                      batchProbing={isBatchTesting}
                      batchProbeDisabled={isVerifyingAuth}
                      batchProgress={modalBatchProgress}
                      onTestSingle={(mName) => void handleTestSingleModel(mName)}
                      onToggleModel={handleTogglePillSelected}
                      onBatchToggle={handleModalBatchToggle}
                      onDisableFailed={handleDisableFailedModalPills}
                      newModelInput={newModelInput}
                      onNewModelInputChange={setNewModelInput}
                      onAddModels={() => handleAddCustomPill()}
                      onQuickAddModel={(q) => handleAddCustomPill(q)}
                      onRemoveModel={handleRemoveModalPill}
                      addInputTourId="form-models"
                      tableMaxHeightClass="max-h-[min(360px,42vh)]"
                    />
                  </div>
                </form>
              </div>

              {/* Pre-save Auth Verification Failure Banner */}
              {saveAuthFailure && (
                <div
                  role="alert"
                  className={`px-6 py-3 border-t flex items-start justify-between gap-3 shrink-0 text-xs ${saveAuthFailure.kind === 'auth'
                    ? 'bg-rose-50/95 border-rose-200/80 text-label-rose-800'
                    : 'bg-amber-50/95 border-amber-200/80 text-label-amber-900'
                    }`}
                >
                  <div className="flex items-start gap-2 min-w-0 flex-1">
                    <AlertCircle
                      className={`w-4 h-4 shrink-0 mt-0.5 ${saveAuthFailure.kind === 'auth' ? 'text-label-rose-600' : 'text-label-amber-600'
                        }`}
                    />
                    <div className="min-w-0 flex-1">
                      <div className="font-semibold leading-snug">
                        {saveAuthFailure.kind === 'auth'
                          ? t('providers.auth_verify_failed_title')
                          : t('providers.auth_verify_transient_title')}
                      </div>
                      <p
                        className="text-[11px] font-mono opacity-85 mt-0.5 break-words line-clamp-2 select-text"
                        title={saveAuthFailure.error}
                      >
                        {saveAuthFailure.error}
                      </p>
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    {saveAuthFailure.kind === 'transient' && (
                      <button
                        type="button"
                        disabled={isSaving || isVerifyingAuth}
                        onClick={() => void saveUpstream({ forceDisabled: true })}
                        className="px-2.5 py-1 rounded-lg bg-panel border border-amber-300/80 text-label-amber-900 hover:bg-amber-100/70 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap disabled:opacity-50"
                      >
                        {t('providers.btn_save_as_disabled')}
                      </button>
                    )}
                    <button
                      type="button"
                      aria-label={t('common.close')}
                      onClick={() => setSaveAuthFailure(null)}
                      className="p-1 rounded-lg opacity-70 hover:opacity-100 hover:bg-black/5 transition-colors cursor-pointer"
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>
              )}

              {/* Fixed macOS Drawer Footer */}
              <div className="px-6 py-3.5 border-t border-slate-200/80 bg-slate-50/50 flex flex-wrap items-center justify-between gap-3 shrink-0 text-xs">
                <div className="flex items-center gap-3 min-w-0">
                  <label
                    className={`inline-flex items-center gap-2 select-none min-w-0 ${canEnableProvider && !(isSaving || isBatchTesting || isVerifyingAuth)
                      ? 'cursor-pointer'
                      : 'cursor-not-allowed'
                      }`}
                    title={
                      !canEnableProvider
                        ? t('providers.modal_enable_blocked_tip')
                        : effectiveFormEnabled
                          ? t('providers.modal_enable_on_tip')
                          : t('providers.modal_enable_off_tip')
                    }
                  >
                    <span className="relative inline-flex items-center shrink-0">
                      <input
                        type="checkbox"
                        className="sr-only"
                        checked={effectiveFormEnabled}
                        disabled={!canEnableProvider || isSaving || isBatchTesting || isVerifyingAuth}
                        onChange={(e) => setFormEnabled(e.target.checked)}
                      />
                      <span
                        className={`w-8 h-[18px] rounded-full transition-colors relative after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:w-[14px] after:h-[14px] after:rounded-full after:bg-white after:shadow-2xs after:transition-transform ${effectiveFormEnabled
                          ? 'bg-emerald-500 after:translate-x-[14px]'
                          : 'bg-slate-300 dark:bg-slate-600'
                          } ${!canEnableProvider ? 'opacity-50' : ''}`}
                      />
                    </span>
                    <span className="flex items-center gap-1.5 min-w-0">
                      <span
                        className={`text-xs font-medium whitespace-nowrap ${!canEnableProvider
                          ? 'text-label-slate-400'
                          : effectiveFormEnabled
                            ? 'text-label-slate-700'
                            : 'text-label-slate-500'
                          }`}
                      >
                        {!canEnableProvider
                          ? t('providers.modal_enable_blocked')
                          : effectiveFormEnabled
                            ? t('providers.modal_enable_on')
                            : t('providers.modal_enable_off')}
                      </span>
                      {!canEnableProvider && (
                        <span className="hidden sm:inline text-[11px] text-label-amber-700 truncate">
                          · {t('providers.modal_enable_blocked_reason')}
                        </span>
                      )}
                    </span>
                  </label>
                </div>

                <div className="flex items-center gap-2 shrink-0 ml-auto">
                  <button
                    type="button"
                    disabled={isSaving || isBatchTesting || isVerifyingAuth}
                    onClick={requestCloseEditor}
                    className="px-3.5 py-1.5 rounded-xl bg-panel border border-slate-200 text-label-slate-600 hover:bg-slate-50 transition-colors font-medium cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
                  >
                    {t('common.cancel')}
                  </button>
                  <button
                    type="submit"
                    form="provider-editor-form"
                    data-tour="add-provider-confirm"
                    disabled={isSaving || isBatchTesting || isVerifyingAuth}
                    className="px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold shadow-xs transition-all disabled:opacity-50 cursor-pointer active:scale-95 flex items-center gap-1.5"
                    title={
                      isVerifyingAuth
                        ? t('providers.toast_wait_auth_verify')
                        : isBatchTesting
                          ? t('providers.toast_wait_batch_test')
                          : undefined
                    }
                  >
                    {isVerifyingAuth ? (
                      <>
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        <span>{t('providers.modal_verifying_auth')}</span>
                      </>
                    ) : isSaving ? (
                      <>
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        <span>{t('common.saving')}</span>
                      </>
                    ) : isBatchTesting ? (
                      <>
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        <span>{t('providers.modal_testing_wait')}</span>
                      </>
                    ) : (
                      <>
                        <Check className="w-3.5 h-3.5 stroke-[2.5]" />
                        <span>{t('providers.modal_save_add')}</span>
                      </>
                    )}
                  </button>
                </div>
              </div>
            </div>
          </ModalSurface>
        )
      })()}

      <ConfirmModal
        isOpen={confirmDiscard}
        variant="danger"
        title={t('providers.discard_title')}
        cancelText={t('providers.keep_editing')}
        confirmText={t('providers.discard')}
        onClose={() => setConfirmDiscard(false)}
        onConfirm={() => {
          if (discardActionRef.current === 'inline_edit') {
            closeInlineEdit()
          } else if (discardActionRef.current === 'close_drawer') {
            finalizeCloseDetailDrawer()
          } else {
            closeAddModal()
          }
        }}
      />
      <ConfirmModal
        isOpen={Boolean(deleteConfirmName)}
        onClose={() => setDeleteConfirmName(null)}
        onConfirm={confirmDeleteProvider}
        loading={isSaving}
        variant="danger"
        icon={
          deleteConfirmName ? (
            getProviderIcon(deleteConfirmName, 'w-8 h-8 shrink-0')
          ) : undefined
        }
        confirmIcon={<Trash2 className="w-3.5 h-3.5" />}
        title={t('providers.delete_title')}
        description={t('providers.delete_confirm', { name: deleteConfirmName || '' })}
        confirmText={t('providers.btn_delete')}
      />

      <ConfirmModal
        isOpen={Boolean(bulkDeleteConfirmIds && bulkDeleteConfirmIds.length > 0)}
        onClose={() => setBulkDeleteConfirmIds(null)}
        onConfirm={confirmBulkDeleteProviders}
        loading={isSaving}
        variant="danger"
        confirmIcon={<Trash2 className="w-3.5 h-3.5" />}
        title={t('providers.bulk_delete_title')}
        description={t('providers.bulk_delete_confirm', { count: bulkDeleteConfirmIds?.length || 0 })}
        confirmText={t('providers.btn_delete_selected', { count: bulkDeleteConfirmIds?.length || 0 })}
      />
    </div>
  )
}
