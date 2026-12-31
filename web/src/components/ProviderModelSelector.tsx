import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowUpDown,
  ArrowUpRight,
  Check,
  ChevronDown,
  Copy,
  Loader2,
  Play,
  Plus,
  RefreshCw,
  Save,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  X,
  Zap,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import i18n from '../i18n'
import { Checkbox } from './Checkbox'
import { ModelScoreBadge, getScoreSortValue } from './ModelScoreBadge'
import type { ModelScoreEntry } from '../api'
import { copyToClipboard } from '../utils/clipboard'

export interface ModelCategoryInfo {
  type: 'chat' | 'tts' | 'transcribe' | 'image' | 'video' | 'music' | 'embedding' | 'decision' | 'robotics' | 'computer_use' | 'omni' | 'other'
  label: string
  badge: string
  isChat: boolean
  /** True for modalities actively served by Lapwing's multimodal/specialized proxy (image/TTS/STT/music/video/embedding/decision). */
  isSupportedMultimodal: boolean
  desc: string
  badgeStyle: string
}

// Matches backend containsBoundaryToken so short brand tokens like "kling"
// never match inside "inkling" or "udio" inside "audio".
function hasBoundaryToken(nl: string, tok: string): boolean {
  let start = 0
  while (true) {
    const idx = nl.indexOf(tok, start)
    if (idx === -1) return false
    if (idx === 0) return true
    const code = nl.charCodeAt(idx - 1)
    if (code < 97 || code > 122) return true
    start = idx + 1
  }
}

export function getModelCategoryInfo(name: string): ModelCategoryInfo {
  const nl = name.toLowerCase().trim()
  if (
    nl === 'tts' ||
    nl.startsWith('tts/') ||
    nl.startsWith('tts-') ||
    nl.endsWith('/tts') ||
    nl.includes('-tts') ||
    nl.endsWith('-tts') ||
    nl.includes('tts-preview') ||
    nl.includes('tts-1') ||
    nl.includes('text-to-speech') ||
    nl.includes('kokoro') ||
    nl.includes('chatterbox') ||
    nl.includes('f5-tts') ||
    nl.includes('dia-tts') ||
    nl.includes('playai-tts') ||
    nl.includes('doubao-seed-audio') ||
    nl.includes('seed-audio')
  ) {
    return {
      type: 'tts',
      label: i18n.t('providers.cat_tts_label'),
      badge: i18n.t('providers.cat_tts_badge'),
      isChat: false,
      isSupportedMultimodal: true,
      desc: i18n.t('providers.cat_tts_desc'),
      badgeStyle: 'bg-purple-50 text-label-purple-700 border-purple-200/80',
    }
  }
  if (
    nl.includes('transcribe') ||
    nl.includes('whisper') ||
    nl.includes('voxtral') ||
    nl.includes('speech-to-text') ||
    nl.includes('parakeet-') ||
    nl.endsWith('-asr') ||
    nl.includes('-asr-') ||
    nl.includes('/asr')
  ) {
    return {
      type: 'transcribe',
      label: i18n.t('providers.cat_transcribe_label'),
      badge: i18n.t('providers.cat_transcribe_badge'),
      isChat: false,
      isSupportedMultimodal: true,
      desc: i18n.t('providers.cat_transcribe_desc'),
      badgeStyle: 'bg-sky-50 text-label-sky-700 border-sky-200/80',
    }
  }
  if (
    ['lyria', 'suno', 'udio', 'musicgen'].some((tok) => hasBoundaryToken(nl, tok)) ||
    nl.includes('diffrhythm') ||
    nl.includes('stable-audio') ||
    nl.includes('yue-') ||
    nl.includes('/music') ||
    nl.includes('-music') ||
    nl.includes('music-')
  ) {
    return {
      type: 'music',
      label: i18n.t('providers.cat_music_label'),
      badge: i18n.t('providers.cat_music_badge'),
      isChat: false,
      isSupportedMultimodal: true,
      desc: i18n.t('providers.cat_music_desc'),
      badgeStyle: 'bg-pink-50 text-label-pink-700 border-pink-200/80',
    }
  }
  if (nl.includes('robotics')) {
    return {
      type: 'robotics',
      label: i18n.t('providers.cat_robotics_label'),
      badge: i18n.t('providers.cat_robotics_badge'),
      isChat: false,
      isSupportedMultimodal: false,
      desc: i18n.t('providers.cat_robotics_desc'),
      badgeStyle: 'bg-amber-50 text-label-amber-700 border-amber-200/80',
    }
  }
  if (nl.includes('computer-use')) {
    return {
      type: 'computer_use',
      label: i18n.t('providers.cat_computer_use_label'),
      badge: i18n.t('providers.cat_computer_use_badge'),
      isChat: false,
      isSupportedMultimodal: false,
      desc: i18n.t('providers.cat_computer_use_desc'),
      badgeStyle: 'bg-indigo-50 text-label-indigo-700 border-indigo-200/80',
    }
  }
  const isChatVisionOcr =
    nl.includes('deepseek-ocr') ||
    nl.endsWith('/deepseek-ocr') ||
    nl.includes('got-ocr-chat') ||
    nl.includes('olmocr') ||
    nl.includes('dots.ocr')
  const isDedicatedOcr = !isChatVisionOcr && (nl.includes('-ocr') || nl.includes('ocr-') || nl.includes('/ocr'))
  const is3dGen = hasBoundaryToken(nl, 'seed3d') || nl.includes('3d-generation') || nl.includes('-3d-gen')
  if (
    !nl.includes('rerank') &&
    (nl.includes('embedding') ||
      nl.includes('nv-embed') ||
      nl.includes('nvclip') ||
      nl.includes('-embed') ||
      nl.includes('embed-') ||
      nl.includes('/embed') ||
      nl.includes('bge-') ||
      nl.includes('/bge') ||
      nl.includes('voyage-') ||
      nl.includes('/voyage-'))
  ) {
    return {
      type: 'embedding',
      label: i18n.t('providers.cat_embedding_label'),
      badge: i18n.t('providers.cat_embedding_badge'),
      isChat: false,
      isSupportedMultimodal: true,
      desc: i18n.t('providers.cat_embedding_desc'),
      badgeStyle: 'bg-cyan-50 text-label-cyan-700 border-cyan-200/80',
    }
  }
  if (
    nl.includes('pplx-decider') ||
    nl.includes('gemini-decision') ||
    nl.includes('-decider') ||
    nl.includes('-decision') ||
    nl.includes('decision-') ||
    nl.includes('/decision')
  ) {
    return {
      type: 'decision',
      label: i18n.t('providers.cat_decision_label'),
      badge: i18n.t('providers.cat_decision_badge'),
      isChat: false,
      isSupportedMultimodal: true,
      desc: i18n.t('providers.cat_decision_desc'),
      badgeStyle: 'bg-amber-50 text-label-amber-700 border-amber-200/80',
    }
  }
  if (
    nl.includes('rerank') ||
    nl.includes('moderation') ||
    isDedicatedOcr ||
    is3dGen ||
    nl.includes('detector') ||
    nl.includes('classifier') ||
    nl.includes('gliner2-pii') ||
    nl.includes('prompt-guard') ||
    nl.includes('llama-guard') ||
    nl.includes('nemoguard') ||
    nl.includes('safety-guard') ||
    nl.includes('content-safety') ||
    nl.includes('shieldgemma') ||
    nl.endsWith('-guard') ||
    nl.endsWith('/guard') ||
    nl.includes('-guard-') ||
    nl.includes('/guard-')
  ) {
    const isRerank = nl.includes('rerank')
    const isModeration = nl.includes('moderation') || nl.includes('guard') || nl.includes('safety') || nl.includes('shieldgemma')
    const isOcr = isDedicatedOcr
    const label = isRerank
      ? 'Rerank'
      : isModeration
        ? 'Moderation'
        : isOcr
          ? 'OCR'
          : 'Classifier'
    const badge = isRerank
      ? 'Rerank'
      : isModeration
        ? 'Moderation'
        : isOcr
          ? 'OCR'
          : 'Classifier'
    return {
      type: 'other',
      label,
      badge,
      isChat: false,
      isSupportedMultimodal: false,
      desc: isRerank ? i18n.t('providers.cat_rerank_desc') : 'Non-chat classifier/utility model',
      badgeStyle: 'bg-slate-100 text-label-slate-700 border-slate-200/80',
    }
  }
  if (
    nl.includes('-video') ||
    nl.includes('video-') ||
    nl.includes('/video') ||
    nl.includes('/veo') ||
    nl.includes('/sora') ||
    nl === 'sora' ||
    nl === 'veo' ||
    nl === 'veo-2' ||
    nl === 'veo-3' ||
    nl.includes('ltx-video') ||
    nl.includes('hunyuan-video') ||
    ['veo-', 'veo3', 'veo2', 'sora-', 'kling', 'hailuo', 'seedance', 'cogvideo', 'runway', 'vidu', 'wan2', 'wan-', 'wan/', 'happywan', 'mochi-', 'pika-'].some((tok) =>
      hasBoundaryToken(nl, tok)
    )
  ) {
    return {
      type: 'video',
      label: i18n.t('providers.cat_video_label'),
      badge: i18n.t('providers.cat_video_badge'),
      isChat: false,
      isSupportedMultimodal: true,
      desc: i18n.t('providers.cat_video_desc'),
      badgeStyle: 'bg-rose-50 text-label-rose-700 border-rose-200/80',
    }
  }
  if (
    nl.includes('image') ||
    nl.includes('banana') ||
    nl.includes('imagen') ||
    nl.includes('dall-e') ||
    nl.includes('stable-diffusion') ||
    nl.includes('gpt-image') ||
    nl.includes('aura-flow') ||
    nl.includes('z-image') ||
    ['dalle', 'flux', 'sdxl', 'sd3', 'ideogram', 'recraft', 'hidream', 'seedream', 'midjourney', 'kontext'].some((tok) =>
      hasBoundaryToken(nl, tok)
    )
  ) {
    return {
      type: 'image',
      label: i18n.t('providers.cat_image_label'),
      badge: i18n.t('providers.cat_image_badge'),
      isChat: false,
      isSupportedMultimodal: true,
      desc: i18n.t('providers.cat_image_desc'),
      badgeStyle: 'bg-emerald-50 text-label-emerald-700 border-emerald-200/80',
    }
  }
  if (nl.includes('omni')) {
    return {
      type: 'omni',
      label: i18n.t('providers.cat_omni_label'),
      badge: i18n.t('providers.cat_omni_badge'),
      isChat: true,
      isSupportedMultimodal: false,
      desc: i18n.t('providers.cat_omni_desc'),
      badgeStyle: 'bg-indigo-50 text-label-indigo-700 border-indigo-200/80',
    }
  }
  if (nl.includes('fable') || nl.includes('claude')) {
    return {
      type: 'chat',
      label: i18n.t('providers.cat_claude_label'),
      badge: i18n.t('providers.cat_claude_badge'),
      isChat: true,
      isSupportedMultimodal: false,
      desc: i18n.t('providers.cat_claude_desc'),
      badgeStyle: 'bg-amber-50 text-label-amber-700 border-amber-200/80',
    }
  }
  return {
    type: 'chat',
    label: i18n.t('providers.cat_chat_label'),
    badge: 'Chat',
    isChat: true,
    isSupportedMultimodal: false,
    desc: i18n.t('providers.cat_chat_desc'),
    badgeStyle: 'bg-violet-50 text-label-violet-700 border-violet-200/80',
  }
}

export function isDefaultEnabledModel(name: string): boolean {
  const cat = getModelCategoryInfo(name)
  return cat.isChat || cat.isSupportedMultimodal
}

export const isFreeModelId = (name: string): boolean => name.toLowerCase().includes('free')

export const splitModelNamesInput = (raw: string): string[] =>
  Array.from(
    new Set(
      raw
        .split(/[,\uFF0C\s]+/)
        .map((s) => s.trim())
        .filter(Boolean)
    )
  )

const extractReadableJsonError = (raw: string): string | null => {
  const start = raw.indexOf('{')
  const end = raw.lastIndexOf('}')
  if (start === -1 || end <= start) return null
  try {
    const parsed = JSON.parse(raw.slice(start, end + 1))
    const candidate =
      (typeof parsed?.error?.message === 'string' && parsed.error.message) ||
      (typeof parsed?.error === 'string' && parsed.error) ||
      (typeof parsed?.detail === 'string' && parsed.detail) ||
      (typeof parsed?.message === 'string' && parsed.message) ||
      (typeof parsed?.title === 'string' && parsed.title) ||
      (typeof parsed?.error_description === 'string' && parsed.error_description) ||
      ''
    const trimmed = candidate.trim()
    return trimmed || null
  } catch {
    return null
  }
}

export const parseProbeErrorDisplay = (raw?: string): { statusCode: string | null; preview: string } => {
  const text = (raw || '').trim()
  if (!text) return { statusCode: null, preview: '' }
  const codeMatch = text.match(/\bHTTP\s+(\d{3})\b/i) || text.match(/\bstatus(?:\s+code)?[:\s]+(\d{3})\b/i)
  const parsedCode = codeMatch ? Number(codeMatch[1]) : 0
  const statusCode = codeMatch && parsedCode >= 400 ? codeMatch[1] : null
  const withoutWrapper = text
    .replace(/^\[[^\]]+\]\s*returned\s+HTTP\s+\d{3}\s*:?\s*/i, '')
    .replace(/^\[[^\]]+\]\s*returned\s+/i, '')
    .trim()
  const jsonMsg = extractReadableJsonError(withoutWrapper || text)
  return { statusCode, preview: jsonMsg || withoutWrapper || text }
}

const shouldIgnoreTableRowToggle = (e: React.MouseEvent<HTMLTableRowElement>): boolean => {
  const target = e.target as Element | null
  if (target?.closest('button, input, a, [role="checkbox"]')) return true
  const sel = window.getSelection()
  if (sel && !sel.isCollapsed && e.currentTarget.contains(sel.anchorNode)) return true
  return false
}

export interface ModelSelectorItem {
  name: string
  status: 'idle' | 'testing' | 'success' | 'error' | 'skipped'
  enabled: boolean
  latency?: number
  error?: string
}

export interface ModelBatchProgress {
  total: number
  completed: number
  available: number
  unavailable: number
  rateLimitedSlowdown?: boolean
  coolingDownSec?: number
}

export type ModelBatchToggleMode =
  | 'only_filtered'
  | 'only_free'
  | 'only_paid'
  | 'enable_filtered'
  | 'disable_filtered'
  | 'enable_all'
  | 'disable_all'

export interface ProviderModelSelectorProps {
  resetKey: string
  items: ModelSelectorItem[]
  modelScores?: Record<string, ModelScoreEntry>

  headerExtraLeft?: React.ReactNode
  headerBadge?: React.ReactNode
  hint?: React.ReactNode
  emptyHint?: string

  textMode?: boolean
  textModeContent?: React.ReactNode

  onFetch: () => void
  fetching: boolean
  fetchDisabled?: boolean
  fetchLabel: string
  fetchTitle?: string
  fetchTourId?: string

  onBatchProbe: (targetModelNames: string[], opts?: { isFilteredSubset?: boolean }) => void
  onStopBatchProbe?: () => void
  hideFetch?: boolean
  hideBatchProbe?: boolean
  batchProbing: boolean
  batchProbeDisabled?: boolean
  batchProbeEmphasized?: boolean
  batchProbeLabel?: string
  batchProbeTourId?: string
  canAutoFetchWhenEmpty?: boolean
  batchProgress: ModelBatchProgress | null
  onTestSingle: (modelName: string) => void
  onOpenPlayground?: (modelName: string, modality: ModelCategoryInfo['type']) => void

  onSave?: () => void
  saving?: boolean
  hasUnsavedChanges?: boolean
  autoSaveStatus?: 'idle' | 'saving' | 'saved' | 'blocked_empty' | 'error'
  onRetryAutoSave?: () => void

  onToggleModel: (modelName: string) => void
  onBatchToggle: (mode: ModelBatchToggleMode, visibleModelNames: string[]) => void
  onDisableFailed: () => void

  newModelInput: string
  onNewModelInputChange: (value: string) => void
  onAddModels: () => void
  onQuickAddModel?: (modelName: string) => void
  onRemoveModel?: (modelName: string) => void
  canRemoveLastModel?: boolean
  addInputTourId?: string

  searchInputMarker?: boolean
  tableMaxHeightClass?: string
}

export const ProviderModelSelector: React.FC<ProviderModelSelectorProps> = ({
  resetKey,
  items,
  modelScores,
  headerExtraLeft,
  headerBadge,
  hint,
  emptyHint,
  textMode = false,
  textModeContent,
  onFetch,
  fetching,
  fetchDisabled = false,
  fetchLabel,
  fetchTitle,
  fetchTourId,
  onBatchProbe,
  onStopBatchProbe,
  hideFetch = false,
  hideBatchProbe = false,
  batchProbing,
  batchProbeDisabled = false,
  batchProbeEmphasized = true,
  batchProbeLabel,
  batchProbeTourId,
  canAutoFetchWhenEmpty = false,
  batchProgress,
  onTestSingle,
  onOpenPlayground,
  onSave,
  saving = false,
  hasUnsavedChanges = false,
  autoSaveStatus = 'idle',
  onRetryAutoSave,
  onToggleModel,
  onBatchToggle,
  onDisableFailed,
  newModelInput,
  onNewModelInputChange,
  onAddModels,
  onQuickAddModel,
  onRemoveModel,
  canRemoveLastModel = false,
  addInputTourId,
  searchInputMarker = false,
  tableMaxHeightClass = 'max-h-[420px]',
}) => {
  const { t } = useTranslation()

  const [viewFilter, setViewFilter] = useState<'all' | 'selected' | 'unselected' | 'free' | 'paid' | 'multimodal' | 'special'>('all')
  const [healthSort, setHealthSort] = useState<'default' | 'avail_first' | 'unavail_first'>('default')
  const [scoreSort, setScoreSort] = useState<'none' | 'desc'>('none')
  const [searchKeyword, setSearchKeyword] = useState('')
  const [quickMenuOpen, setQuickMenuOpen] = useState(false)
  const [expandedErrorModel, setExpandedErrorModel] = useState<string | null>(null)
  const [copiedErrorModel, setCopiedErrorModel] = useState<string | null>(null)
  const quickMenuRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    setViewFilter('all')
    setHealthSort('default')
    setScoreSort('none')
    setSearchKeyword('')
    setQuickMenuOpen(false)
    setExpandedErrorModel(null)
    setCopiedErrorModel(null)
  }, [resetKey])

  useEffect(() => {
    if (!quickMenuOpen) return
    const onMouseDown = (e: MouseEvent) => {
      if (quickMenuRef.current && !quickMenuRef.current.contains(e.target as Node)) {
        setQuickMenuOpen(false)
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        setQuickMenuOpen(false)
      }
    }
    document.addEventListener('mousedown', onMouseDown)
    document.addEventListener('keydown', onKeyDown, true)
    return () => {
      document.removeEventListener('mousedown', onMouseDown)
      document.removeEventListener('keydown', onKeyDown, true)
    }
  }, [quickMenuOpen])

  const derived = useMemo(() => {
    const multimodal = items.filter((item) => getModelCategoryInfo(item.name).isSupportedMultimodal)
    const special = items.filter((item) => {
      const c = getModelCategoryInfo(item.name)
      return !c.isChat && !c.isSupportedMultimodal
    })
    const free = items.filter((item) => isFreeModelId(item.name))
    const paid = items.filter((item) => !isFreeModelId(item.name))
    const hasBothTiers = free.length > 0 && paid.length > 0

    const selected = items.filter((item) => item.enabled)
    const unselected = items.filter((item) => !item.enabled)
    const inPoolCount = items.filter((item) => {
      if (!item.enabled) return false
      const c = getModelCategoryInfo(item.name)
      if (c.isSupportedMultimodal) return true
      return c.isChat && item.status === 'success'
    }).length

    const probedHealthyCount = items.filter(
      (item) => getModelCategoryInfo(item.name).isChat && item.status === 'success'
    ).length
    const probedErrorCount = items.filter(
      (item) => getModelCategoryInfo(item.name).isChat && item.status === 'error'
    ).length
    const enabledFailedCount = items.filter(
      (item) => getModelCategoryInfo(item.name).isChat && item.status === 'error' && item.enabled
    ).length

    const effectiveFilter: 'all' | 'selected' | 'unselected' | 'free' | 'paid' | 'multimodal' | 'special' =
      (viewFilter === 'free' || viewFilter === 'paid') && !hasBothTiers
        ? 'all'
        : viewFilter === 'unselected' && hasBothTiers
          ? 'all'
          : viewFilter === 'multimodal' && multimodal.length === 0
            ? 'all'
            : viewFilter === 'special' && special.length === 0
              ? 'all'
              : viewFilter

    const kw = searchKeyword.trim().toLowerCase()
    let filtered = items.filter((item) => {
      if (effectiveFilter === 'selected' && !item.enabled) return false
      if (effectiveFilter === 'unselected' && item.enabled) return false
      if (effectiveFilter === 'free' && !isFreeModelId(item.name)) return false
      if (effectiveFilter === 'paid' && isFreeModelId(item.name)) return false
      if (effectiveFilter === 'multimodal' && !getModelCategoryInfo(item.name).isSupportedMultimodal) return false
      if (effectiveFilter === 'special') {
        const c = getModelCategoryInfo(item.name)
        if (c.isChat || c.isSupportedMultimodal) return false
      }
      if (kw && !item.name.toLowerCase().includes(kw)) return false
      return true
    })

    const hasAnyScore = Boolean(
      modelScores &&
      items.some((item) => getModelCategoryInfo(item.name).isChat && getScoreSortValue(modelScores[item.name]) >= 0)
    )

    if (scoreSort === 'desc' && modelScores) {
      filtered = [...filtered].sort((a, b) => {
        const sA = getModelCategoryInfo(a.name).isChat ? getScoreSortValue(modelScores[a.name]) : -1
        const sB = getModelCategoryInfo(b.name).isChat ? getScoreSortValue(modelScores[b.name]) : -1
        if (sA < 0 && sB < 0) return 0
        if (sA < 0) return 1
        if (sB < 0) return -1
        return sB - sA
      })
    } else if (healthSort !== 'default') {
      const rank = (item: ModelSelectorItem) => {
        const isChat = getModelCategoryInfo(item.name).isChat
        if (!isChat) return 1
        if (healthSort === 'avail_first') {
          return item.status === 'success' ? 0 : item.status === 'error' ? 2 : 1
        }
        return item.status === 'error' ? 0 : item.status === 'success' ? 2 : 1
      }
      filtered = [...filtered].sort((a, b) => rank(a) - rank(b))
    }

    const batchTargets =
      effectiveFilter === 'unselected'
        ? filtered
        : (() => {
          const selectedInView = filtered.filter((item) => item.enabled)
          const hasSelectedChat = selectedInView.some((item) => getModelCategoryInfo(item.name).isChat)
          return hasSelectedChat ? selectedInView : filtered
        })()
    const batchTargetChatCount = batchTargets.filter((item) => getModelCategoryInfo(item.name).isChat).length
    const isBatchSubset = batchTargets.length < items.length

    return {
      multimodal,
      special,
      free,
      paid,
      hasBothTiers,
      hasAnyScore,
      selected,
      unselected,
      inPoolCount,
      probedHealthyCount,
      probedErrorCount,
      enabledFailedCount,
      effectiveFilter,
      filtered,
      batchTargets,
      batchTargetChatCount,
      isBatchSubset,
    }
  }, [items, viewFilter, healthSort, scoreSort, searchKeyword, modelScores])

  const hasProbedSummary = derived.probedHealthyCount > 0 || derived.probedErrorCount > 0
  const hasSearchFilter = searchKeyword.trim().length > 0
  const showQuickSearchOnly =
    hasSearchFilter && derived.filtered.length > 0 && derived.filtered.length < items.length
  const showEnableAll = derived.selected.length < items.length
  const showDisableAll = derived.selected.length > 0
  // Table header already has a select-all checkbox; only show Quick Select when
  // free/paid tier filtering or search-scoped selection adds real value.
  const hasAnyQuickSelectItem = derived.hasBothTiers || showQuickSearchOnly

  const viewTabs: Array<{
    key: 'all' | 'selected' | 'unselected' | 'free' | 'paid' | 'multimodal' | 'special'
    label: string
    count: number
    dotClass?: string
  }> = [
      { key: 'all', label: t('providers.modal_model_tier_all'), count: items.length },
      { key: 'selected', label: t('providers.filter_selected'), count: derived.selected.length },
      ...(derived.hasBothTiers
        ? [
          {
            key: 'free' as const,
            label: t('providers.modal_model_tier_free'),
            count: derived.free.length,
            dotClass: 'bg-emerald-500',
          },
          {
            key: 'paid' as const,
            label: t('providers.modal_model_tier_paid'),
            count: derived.paid.length,
          },
        ]
        : [
          {
            key: 'unselected' as const,
            label: t('providers.filter_unselected'),
            count: derived.unselected.length,
          },
        ]),
      ...(derived.multimodal.length > 0
        ? [
          {
            key: 'multimodal' as const,
            label: t('providers.filter_multimodal_short'),
            count: derived.multimodal.length,
          },
        ]
        : []),
      ...(derived.special.length > 0
        ? [
          {
            key: 'special' as const,
            label: t('providers.filter_special_short'),
            count: derived.special.length,
          },
        ]
        : []),
    ]

  const handleBatchToggle = (mode: ModelBatchToggleMode) => {
    if (batchProbing) return
    onBatchToggle(
      mode,
      derived.filtered.map((item) => item.name)
    )
    if (mode === 'only_free' && derived.hasBothTiers) {
      setViewFilter('free')
    } else if (mode === 'only_paid' && derived.hasBothTiers) {
      setViewFilter('paid')
    } else if (
      (mode === 'disable_all' ||
        (mode === 'disable_filtered' && derived.filtered.length >= derived.selected.length)) &&
      derived.effectiveFilter === 'selected'
    ) {
      setViewFilter('all')
    } else if (
      (mode === 'only_filtered' ||
        mode === 'only_free' ||
        mode === 'only_paid' ||
        mode === 'enable_filtered' ||
        mode === 'enable_all') &&
      derived.effectiveFilter === 'unselected'
    ) {
      setViewFilter('all')
    }
    setQuickMenuOpen(false)
  }

  const handleAddClick = () => {
    const names = splitModelNamesInput(newModelInput)
    if (names.length === 0) return
    onAddModels()
    if (viewFilter !== 'all' || searchKeyword.trim() !== '') {
      setViewFilter('all')
      setSearchKeyword('')
    }
  }

  const handleRemoveClick = (modelName: string) => {
    if (!onRemoveModel) return
    if (expandedErrorModel === modelName) {
      setExpandedErrorModel(null)
    }
    onRemoveModel(modelName)
  }

  const visibleSelectedCount = derived.filtered.filter((item) => item.enabled).length
  const allVisibleSelected = derived.filtered.length > 0 && visibleSelectedCount === derived.filtered.length
  const someVisibleSelected = visibleSelectedCount > 0 && !allVisibleSelected
  const allowRowRemove = Boolean(onRemoveModel && (canRemoveLastModel || items.length > 1))

  return (
    <div className="space-y-3 text-xs">
      {/* Header: Title + Count + Read-only Health Summary + Optional Extra/Badge */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 flex-wrap min-w-0">
          <h4 className="text-xs font-bold text-label-slate-900">{t('providers.tab_models')}</h4>
          <span className="px-1.5 py-0.5 rounded-md bg-slate-100 text-label-slate-600 font-mono text-[10px] font-semibold">
            {derived.selected.length < items.length ? `${derived.selected.length}/${items.length}` : items.length}
          </span>
          {hasProbedSummary && (
            <div className="inline-flex items-center gap-2 pl-1 text-[11px] font-mono">
              {derived.probedHealthyCount > 0 && (
                <span className="inline-flex items-center gap-1 text-label-emerald-700 font-medium">
                  <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                  <span>
                    {t('providers.filter_available')} {derived.probedHealthyCount}
                  </span>
                </span>
              )}
              {derived.probedErrorCount > 0 && (
                <span className="inline-flex items-center gap-1 text-label-rose-600 font-medium">
                  <span className="w-1.5 h-1.5 rounded-full bg-rose-500 shrink-0" />
                  <span>
                    {t('providers.status_unavail')} {derived.probedErrorCount}
                  </span>
                </span>
              )}
            </div>
          )}
          {headerExtraLeft}
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          {textMode && (
            <button
              type="button"
              data-tour={fetchTourId}
              onClick={onFetch}
              disabled={fetching || fetchDisabled}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border border-slate-200 bg-panel text-label-slate-700 hover:bg-slate-50 text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50"
              title={fetchTitle}
            >
              <RefreshCw className={`w-3.5 h-3.5 ${fetching ? 'animate-spin text-label-violet-600' : 'text-label-slate-500'}`} />
              <span>{fetching ? t('providers.modal_fetching') : fetchLabel}</span>
            </button>
          )}
          {headerBadge}
        </div>
      </div>

      {hint}

      {textMode ? (
        textModeContent
      ) : (
        <>
          {/* Row 1: Search + Primary Actions (unified across add, edit, and drawer views) */}
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative flex-1 min-w-[130px] max-w-[220px]">
              <Search className="w-3.5 h-3.5 absolute left-2.5 top-1/2 -translate-y-1/2 text-label-slate-400 pointer-events-none" />
              <input
                type="text"
                {...(searchInputMarker ? { 'data-search-input': 'true' } : {})}
                placeholder={t('providers.search_model_short')}
                value={searchKeyword}
                onChange={(e) => setSearchKeyword(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                  }
                }}
                className="w-full pl-7 pr-7 py-1.5 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-1 focus:ring-violet-500 focus:border-violet-500 transition-all shadow-2xs"
              />
              {searchKeyword && (
                <button
                  type="button"
                  onClick={() => setSearchKeyword('')}
                  className="absolute right-2 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-600 p-0.5 rounded cursor-pointer"
                  title={t('common.clear_search')}
                >
                  <X className="w-3 h-3" />
                </button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-1.5 ml-auto">
              {!hideFetch && (
                <button
                  type="button"
                  data-tour={fetchTourId}
                  onClick={onFetch}
                  disabled={fetching || fetchDisabled}
                  className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border border-slate-200 bg-panel text-label-slate-700 hover:bg-slate-50 text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50"
                  title={fetchTitle}
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${fetching ? 'animate-spin text-label-violet-600' : 'text-label-slate-500'}`} />
                  <span>{fetching ? t('providers.modal_fetching') : fetchLabel}</span>
                </button>
              )}

              {!hideBatchProbe && (
                <button
                  type="button"
                  data-tour={batchProbeTourId}
                  onClick={() =>
                    onBatchProbe(
                      items.length === 0 ? [] : derived.batchTargets.map((item) => item.name),
                      { isFilteredSubset: searchKeyword.trim() !== '' || derived.effectiveFilter !== 'all' }
                    )
                  }
                  disabled={
                    batchProbing ||
                    fetching ||
                    batchProbeDisabled ||
                    (items.length === 0 ? !canAutoFetchWhenEmpty : derived.batchTargetChatCount === 0)
                  }
                  className={`inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50 ${batchProbeEmphasized
                    ? 'bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80'
                    : 'bg-panel hover:bg-slate-50 text-label-slate-700 border border-slate-200'
                    }`}
                  title={t('providers.tip_batch_probe')}
                >
                  {batchProbing ? (
                    <Loader2 className="w-3.5 h-3.5 animate-spin text-label-violet-600" />
                  ) : (
                    <Zap
                      className={`w-3.5 h-3.5 ${batchProbeEmphasized
                        ? 'text-label-violet-600 fill-violet-600'
                        : 'text-label-slate-500'
                        }`}
                    />
                  )}
                  <span>
                    {batchProbing && batchProgress
                      ? `${t('providers.btn_batch_probing')} ${batchProgress.completed}/${batchProgress.total}`
                      : derived.isBatchSubset
                        ? t('providers.btn_batch_probe_filtered', { count: derived.batchTargetChatCount })
                        : batchProbeLabel || t('providers.btn_batch_probe')}
                  </span>
                </button>
              )}

              {derived.enabledFailedCount > 0 && (
                <button
                  type="button"
                  disabled={batchProbing}
                  onClick={onDisableFailed}
                  className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl bg-rose-50 hover:bg-rose-100 text-label-rose-700 border border-rose-200 text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50"
                  title={t('providers.tip_disable_failed')}
                >
                  <ShieldCheck className="w-3.5 h-3.5 text-label-rose-600" />
                  <span>{t('providers.btn_disable_failed_count', { count: derived.enabledFailedCount })}</span>
                </button>
              )}

              {onSave && (
                <button
                  type="button"
                  onClick={onSave}
                  disabled={saving || batchProbing}
                  className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-semibold transition-all cursor-pointer active:scale-95 disabled:opacity-50 ${hasUnsavedChanges
                    ? 'bg-violet-600 hover:bg-violet-700 text-white shadow-xs ring-2 ring-violet-500/25'
                    : 'bg-panel hover:bg-slate-50 text-label-slate-700 border border-slate-200 shadow-2xs'
                    }`}
                  title={batchProbing ? t('providers.tip_save_status_busy') : t('providers.tip_save_status')}
                >
                  {saving || batchProbing ? (
                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  ) : (
                    <Save className="w-3.5 h-3.5" />
                  )}
                  <span>
                    {saving
                      ? t('common.saving')
                      : batchProbing
                        ? t('providers.modal_testing_wait')
                        : t('providers.btn_save_status')}
                  </span>
                  {hasUnsavedChanges && !saving && !batchProbing && (
                    <span className="w-1.5 h-1.5 rounded-full bg-amber-300 shrink-0" />
                  )}
                </button>
              )}
            </div>
          </div>

          {/* Row 2: Single Mutually-Exclusive View Filter (Neutral) + Minimal Quick Select */}
          {items.length > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div
                role="radiogroup"
                aria-label={t('providers.tip_filter_all')}
                className="inline-flex flex-wrap items-center gap-0.5 bg-slate-100/90 p-0.5 rounded-xl border border-slate-200/75"
              >
                {viewTabs.map((tab) => {
                  const active = derived.effectiveFilter === tab.key
                  return (
                    <button
                      key={tab.key}
                      type="button"
                      role="radio"
                      aria-checked={active}
                      onClick={() => setViewFilter(tab.key)}
                      className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs transition-all whitespace-nowrap cursor-pointer ${active
                        ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                        : 'text-label-slate-500 hover:text-label-slate-800 font-medium'
                        }`}
                    >
                      {tab.dotClass && <span className={`w-1.5 h-1.5 rounded-full shrink-0 ${tab.dotClass}`} />}
                      <span>{tab.label}</span>
                      <span className="text-[10px] font-mono opacity-70">{tab.count}</span>
                    </button>
                  )
                })}
              </div>

              {hasAnyQuickSelectItem && (
                <div ref={quickMenuRef} className="relative shrink-0 ml-auto">
                  <button
                    type="button"
                    disabled={batchProbing}
                    aria-haspopup="menu"
                    aria-expanded={quickMenuOpen}
                    onClick={() => setQuickMenuOpen((prev) => !prev)}
                    className={`inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-[0.98] disabled:opacity-50 disabled:cursor-not-allowed whitespace-nowrap ${quickMenuOpen
                      ? 'bg-slate-100 border-slate-300 text-label-slate-900'
                      : 'bg-panel border-slate-200/90 hover:border-slate-300 hover:bg-slate-50 text-label-slate-700'
                      }`}
                  >
                    <SlidersHorizontal className="w-3.5 h-3.5 text-label-slate-500 shrink-0" />
                    <span>{t('providers.modal_model_quick_select')}</span>
                    <ChevronDown
                      className={`w-3.5 h-3.5 text-label-slate-400 transition-transform duration-150 ${quickMenuOpen ? 'rotate-180' : ''
                        }`}
                    />
                  </button>

                  {quickMenuOpen && (
                    <div
                      role="menu"
                      className="absolute right-0 top-full mt-1.5 w-52 rounded-xl bg-panel/95 backdrop-blur-md border border-slate-200/90 shadow-xl py-1 z-30 animate-in fade-in zoom-in-95 duration-100"
                    >
                      {derived.hasBothTiers && (
                        <>
                          <button
                            type="button"
                            role="menuitem"
                            onClick={() => handleBatchToggle('only_free')}
                            className="w-full px-3 py-1.5 text-left text-xs font-medium text-label-emerald-700 hover:bg-emerald-50/80 transition-colors cursor-pointer flex items-center justify-between gap-2"
                          >
                            <span>{t('providers.menu_only_free', { count: derived.free.length })}</span>
                            <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                          </button>
                          <button
                            type="button"
                            role="menuitem"
                            onClick={() => handleBatchToggle('only_paid')}
                            className="w-full px-3 py-1.5 text-left text-xs font-medium text-label-slate-700 hover:bg-slate-100/80 transition-colors cursor-pointer flex items-center justify-between gap-2"
                          >
                            <span>{t('providers.menu_only_paid', { count: derived.paid.length })}</span>
                          </button>
                          {(showQuickSearchOnly || showEnableAll || showDisableAll) && (
                            <div className="my-1 border-t border-slate-100" />
                          )}
                        </>
                      )}

                      {showQuickSearchOnly && (
                        <>
                          <button
                            type="button"
                            role="menuitem"
                            onClick={() => handleBatchToggle('only_filtered')}
                            className="w-full px-3 py-1.5 text-left hover:bg-violet-50/80 transition-colors cursor-pointer flex items-center justify-between gap-2"
                          >
                            <div className="min-w-0">
                              <div className="text-xs font-semibold text-label-violet-700 truncate">
                                {t('providers.menu_only_enable_filtered', { count: derived.filtered.length })}
                              </div>
                            </div>
                            <Check className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                          </button>
                          {(showEnableAll || showDisableAll) && <div className="my-1 border-t border-slate-100" />}
                        </>
                      )}

                      {showEnableAll && (
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => handleBatchToggle('enable_all')}
                          className="w-full px-3 py-1.5 text-left text-xs text-label-slate-700 hover:bg-slate-100/80 transition-colors cursor-pointer flex items-center justify-between gap-2"
                        >
                          <span>{t('providers.menu_enable_all', { count: items.length })}</span>
                        </button>
                      )}

                      {showDisableAll && (
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => handleBatchToggle('disable_all')}
                          className="w-full px-3 py-1.5 text-left text-xs text-label-rose-600 hover:bg-rose-50/80 transition-colors cursor-pointer flex items-center justify-between gap-2"
                        >
                          <span>{t('providers.menu_disable_all', { count: items.length })}</span>
                        </button>
                      )}
                    </div>
                  )}
                </div>
              )}
            </div>
          )}

          {/* Live Progress Strip (only visible while batch probing is active) */}
          {batchProbing && batchProgress && (
            <div className="space-y-1 animate-in fade-in duration-150">
              <div className="flex items-center gap-2.5 px-3 py-1.5 rounded-xl bg-slate-50/90 border border-slate-200/80 text-[11px] font-mono">
                <div className="flex-1 h-1.5 rounded-full bg-slate-200/80 overflow-hidden">
                  <div
                    className={`h-full transition-all duration-200 rounded-full ${batchProgress.rateLimitedSlowdown
                      ? 'bg-gradient-to-r from-amber-400 via-amber-500 to-violet-500'
                      : 'bg-gradient-to-r from-violet-500 via-indigo-500 to-emerald-500'
                      }`}
                    style={{
                      width: `${batchProgress.total > 0
                        ? Math.min(100, Math.round((batchProgress.completed / batchProgress.total) * 100))
                        : 0
                        }%`,
                    }}
                  />
                </div>
                <span className="font-bold text-label-violet-700 shrink-0">
                  {batchProgress.total > 0
                    ? `${Math.round((batchProgress.completed / batchProgress.total) * 100)}%`
                    : '0%'}
                </span>
                <span className="text-label-slate-500 shrink-0">
                  {batchProgress.completed}/{batchProgress.total}
                </span>
                <span className="text-label-emerald-600 font-semibold shrink-0">✓{batchProgress.available}</span>
                <span className="text-label-rose-600 font-semibold shrink-0">✗{batchProgress.unavailable}</span>
                {onStopBatchProbe && (
                  <button
                    type="button"
                    onClick={onStopBatchProbe}
                    className="ml-1 px-2 py-0.5 rounded-md border border-slate-200 bg-panel hover:bg-rose-50 hover:text-label-rose-600 hover:border-rose-200 text-[10.5px] font-sans font-medium text-label-slate-600 transition-colors cursor-pointer shrink-0"
                  >
                    {t('providers.btn_stop_probe')}
                  </button>
                )}
              </div>
              {(batchProgress.coolingDownSec ?? 0) > 0 ? (
                <p className="px-2.5 text-[11px] text-label-amber-700 leading-snug flex items-center gap-1.5 animate-pulse">
                  <span>⏳</span>
                  <span>{t('providers.batch_ratelimit_cooling_down', { sec: batchProgress.coolingDownSec })}</span>
                </p>
              ) : batchProgress.rateLimitedSlowdown ? (
                <p className="px-2.5 text-[11px] text-label-amber-700 leading-snug">
                  {t('providers.batch_ratelimit_slowdown_hint')}
                </p>
              ) : null}
            </div>
          )}

          {/* Table or Empty State */}
          {derived.filtered.length === 0 ? (
            <div className="text-center py-8 bg-slate-50/60 rounded-2xl border border-dashed border-slate-200 text-xs text-label-slate-500 space-y-2.5">
              {items.length === 0 ? (
                <>
                  <p>{emptyHint || t('providers.modal_models_empty')}</p>
                  <div className="inline-flex items-center gap-1.5">
                    <input
                      type="text"
                      data-tour={addInputTourId}
                      disabled={batchProbing}
                      placeholder={t('providers.modal_add_model_placeholder')}
                      value={newModelInput}
                      onChange={(e) => onNewModelInputChange(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                          e.preventDefault()
                          handleAddClick()
                        }
                      }}
                      className="w-48 px-2.5 py-1 rounded-lg border border-dashed border-slate-300 bg-panel text-label-slate-700 placeholder-slate-400 text-xs font-mono focus:outline-none focus:border-violet-500 disabled:opacity-50"
                    />
                    {newModelInput.trim() && (
                      <button
                        type="button"
                        disabled={batchProbing}
                        onClick={handleAddClick}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-xs font-medium cursor-pointer disabled:opacity-50"
                      >
                        <Plus className="w-3.5 h-3.5" />
                        <span>{t('providers.btn_add_model')}</span>
                      </button>
                    )}
                  </div>
                </>
              ) : (
                <>
                  <p>{t('providers.empty_filtered_models')}</p>
                  <div className="inline-flex flex-wrap items-center justify-center gap-2">
                    {onQuickAddModel && searchKeyword.trim() && (
                      <button
                        type="button"
                        disabled={batchProbing}
                        onClick={() => {
                          const toAdd = searchKeyword.trim()
                          onQuickAddModel(toAdd)
                          setViewFilter('all')
                          setSearchKeyword('')
                        }}
                        className="inline-flex items-center gap-1 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold transition-all cursor-pointer shadow-2xs disabled:opacity-50"
                      >
                        <Plus className="w-3.5 h-3.5" />
                        <span>{t('providers.btn_quick_add_query', { query: searchKeyword.trim() })}</span>
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => {
                        setViewFilter('all')
                        setSearchKeyword('')
                      }}
                      className="px-3.5 py-1.5 rounded-xl bg-panel border border-slate-200 text-label-violet-600 font-medium hover:bg-violet-50 transition-all cursor-pointer shadow-2xs"
                    >
                      {t('providers.btn_reset_filters')}
                    </button>
                  </div>
                </>
              )}
            </div>
          ) : (
            <div className="rounded-xl border border-slate-200/80 bg-panel overflow-hidden shadow-2xs">
              <div className={`${tableMaxHeightClass} overflow-y-auto`}>
                <table className="w-full table-fixed border-collapse text-xs">
                  <thead className="sticky top-0 z-10 bg-slate-50/95 backdrop-blur-sm border-b border-slate-200/80 text-[11px] font-medium text-label-slate-500">
                    <tr>
                      <th className="w-10 px-3 py-2 text-center">
                        <Checkbox
                          checked={allVisibleSelected}
                          indeterminate={someVisibleSelected}
                          disabled={batchProbing}
                          onChange={(nextChecked) =>
                            handleBatchToggle(nextChecked ? 'enable_filtered' : 'disable_filtered')
                          }
                          title={t('providers.tip_select_all_visible_models')}
                          ariaLabel={t('providers.tip_select_all_visible_models')}
                        />
                      </th>
                      <th className="py-2 pr-3 text-left font-medium">
                        <div className="flex items-center justify-between gap-2">
                          <span>{t('providers.col_model_id')}</span>
                          {derived.hasAnyScore && (
                            <button
                              type="button"
                              onClick={() => {
                                setHealthSort('default')
                                setScoreSort((prev) => (prev === 'none' ? 'desc' : 'none'))
                              }}
                              title={t('models.tip_sort_aa_score')}
                              className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md text-[10.5px] transition-colors cursor-pointer whitespace-nowrap ${
                                scoreSort === 'desc'
                                  ? 'bg-violet-100 text-label-violet-700 font-semibold'
                                  : 'text-label-slate-500 hover:text-label-slate-800 hover:bg-slate-200/60'
                              }`}
                            >
                              <span>{t('models.th_aa_score')}</span>
                              <ArrowUpDown className="w-3 h-3 opacity-75" />
                            </button>
                          )}
                        </div>
                      </th>
                      <th className="w-36 sm:w-40 px-2 py-2 text-left font-medium whitespace-nowrap">
                        <button
                          type="button"
                          onClick={() => {
                            setScoreSort('none')
                            setHealthSort((prev) =>
                              prev === 'default'
                                ? 'avail_first'
                                : prev === 'avail_first'
                                  ? 'unavail_first'
                                  : 'default'
                            )
                          }}
                          title={t('providers.tip_sort_availability')}
                          className={`inline-flex items-center gap-1 hover:text-label-slate-800 transition-colors cursor-pointer ${healthSort !== 'default' ? 'text-label-violet-700 font-semibold' : ''
                            }`}
                        >
                          <span>{t('providers.col_model_availability')}</span>
                          {healthSort !== 'default' && (
                            <span
                              className={`w-1.5 h-1.5 rounded-full shrink-0 ${healthSort === 'avail_first' ? 'bg-emerald-500' : 'bg-rose-500'
                                }`}
                            />
                          )}
                          <ArrowUpDown className="w-3 h-3 opacity-70" />
                        </button>
                      </th>
                      <th className="w-16 px-3 py-2 text-right font-medium whitespace-nowrap">
                        {t('providers.col_model_probe')}
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100">
                    {derived.filtered.map((item) => {
                      const mName = item.name
                      const cat = getModelCategoryInfo(mName)
                      const isFree = derived.hasBothTiers && isFreeModelId(mName)
                      // Hide stale historical chat-probe errors on models now recognized as non-chat/special.
                      const effectiveStatus = !cat.isChat && item.status === 'error' ? 'idle' : item.status
                      const hasErrorDetail = effectiveStatus === 'error' && Boolean(item.error?.trim())
                      const isErrorExpanded = hasErrorDetail && expandedErrorModel === mName
                      return (
                        <React.Fragment key={mName}>
                          <tr
                            onClick={(e) => {
                              if (batchProbing || shouldIgnoreTableRowToggle(e)) return
                              onToggleModel(mName)
                            }}
                            className={`group/row transition-colors cursor-pointer ${item.enabled
                              ? effectiveStatus === 'error'
                                ? 'bg-rose-50/20 hover:bg-rose-50/40'
                                : 'bg-panel hover:bg-slate-50/90'
                              : 'bg-slate-50/35 hover:bg-slate-100/60'
                              }`}
                          >
                            <td className="px-3 py-2 text-center align-middle">
                              <Checkbox
                                checked={item.enabled}
                                disabled={batchProbing}
                                onChange={() => onToggleModel(mName)}
                                title={item.enabled ? t('providers.tip_toggle_off') : t('providers.tip_toggle_on')}
                                ariaLabel={mName}
                              />
                            </td>
                            <td className="py-2 pr-3 align-middle">
                              <div className="flex items-center gap-1.5 min-w-0">
                                <span
                                  className={`font-mono text-xs truncate select-text ${item.enabled ? 'font-medium text-label-slate-800' : 'text-label-slate-400'
                                    }`}
                                  title={mName}
                                >
                                  {mName}
                                </span>
                                {isFree && (
                                  <span className="px-1.5 py-0.2 rounded-full bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 text-[10px] font-medium shrink-0">
                                    {t('providers.modal_model_tier_free')}
                                  </span>
                                )}
                                {cat.isChat && modelScores?.[mName] && (
                                  <ModelScoreBadge modelId={mName} entry={modelScores[mName]} size="xs" />
                                )}
                                {!cat.isChat && (
                                  <span
                                    onClick={(e) => e.stopPropagation()}
                                    className={`px-1.5 py-0.2 rounded text-[9px] font-medium border shrink-0 cursor-default ${cat.badgeStyle}`}
                                    title={cat.desc}
                                  >
                                    {cat.badge}
                                  </span>
                                )}
                              </div>
                            </td>
                            <td className="px-2 py-2 align-middle">
                              <div className="text-[11px] flex items-center gap-1.5 min-w-0">
                                {item.status === 'testing' ? (
                                  <span className="text-label-violet-600 font-medium inline-flex items-center gap-1 whitespace-nowrap">
                                    <Loader2 className="w-3 h-3 animate-spin shrink-0" />
                                    <span>{t('providers.status_probing')}</span>
                                  </span>
                                ) : item.error?.startsWith('cloud_deprecated:') ? (
                                  <span
                                    className="inline-flex items-center gap-1.5 text-label-amber-700 font-medium truncate"
                                    title={t('cloud.model_deprecated_tooltip')}
                                  >
                                    <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
                                    <span className="truncate">{t('cloud.model_deprecated_badge')}</span>
                                  </span>
                                ) : cat.isSupportedMultimodal ? (
                                  item.enabled ? (
                                    <span
                                      className="inline-flex items-center gap-1.5 text-label-emerald-700 font-medium truncate"
                                      title={t('providers.tip_multimodal_skip', { desc: cat.desc })}
                                    >
                                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                                      <span className="truncate">
                                        {cat.type === 'image'
                                          ? t('providers.status_pool_image')
                                          : cat.type === 'tts'
                                            ? t('providers.status_pool_tts')
                                            : cat.type === 'transcribe'
                                              ? t('providers.status_pool_stt')
                                              : cat.type === 'music'
                                                ? t('providers.status_pool_music')
                                                : cat.type === 'video'
                                                  ? t('providers.status_pool_video')
                                                  : t('providers.status_multimodal_ready')}
                                      </span>
                                    </span>
                                  ) : (
                                    <span
                                      className="inline-flex items-center gap-1.5 text-label-slate-400 truncate"
                                      title={t('providers.tip_multimodal_enable')}
                                    >
                                      <span className="w-1.5 h-1.5 rounded-full bg-slate-300 shrink-0" />
                                      <span className="truncate">{t('providers.status_multimodal_off')}</span>
                                    </span>
                                  )
                                ) : item.status === 'success' ? (
                                  <span className="inline-flex items-center gap-1.5 text-label-emerald-600 font-medium font-mono whitespace-nowrap">
                                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                                    <span>
                                      {item.latency !== undefined
                                        ? `${item.latency}ms`
                                        : t('providers.filter_available')}
                                    </span>
                                  </span>
                                ) : item.status === 'skipped' ? (
                                  <span
                                    className="inline-flex items-center gap-1.5 text-label-sky-600 font-medium truncate"
                                    title={item.error || cat.desc}
                                  >
                                    <span className="w-1.5 h-1.5 rounded-full bg-sky-400 shrink-0" />
                                    <span className="truncate">{item.error || t('providers.status_special_skip')}</span>
                                  </span>
                                ) : effectiveStatus === 'error' ? (
                                  hasErrorDetail ? (
                                    (() => {
                                      const errDisplay = parseProbeErrorDisplay(item.error)
                                      return (
                                        <button
                                          type="button"
                                          onClick={(e) => {
                                            e.stopPropagation()
                                            setExpandedErrorModel((prev) => (prev === mName ? null : mName))
                                          }}
                                          aria-expanded={isErrorExpanded}
                                          title={`${item.error}\n\n${t('providers.tip_toggle_error_detail')}`}
                                          className="inline-flex items-center gap-1 text-label-rose-600 hover:text-label-rose-800 font-medium min-w-0 max-w-full cursor-pointer group"
                                        >
                                          <span className="w-1.5 h-1.5 rounded-full bg-rose-500 shrink-0" />
                                          {errDisplay.statusCode && (
                                            <span className="px-1 py-0.2 rounded bg-rose-100/90 border border-rose-200/80 text-label-rose-700 font-mono text-[10px] font-semibold shrink-0">
                                              {errDisplay.statusCode}
                                            </span>
                                          )}
                                          <span className="truncate font-mono group-hover:underline">
                                            {errDisplay.preview}
                                          </span>
                                          <ChevronDown
                                            className={`w-3 h-3 shrink-0 opacity-65 transition-transform ${isErrorExpanded ? 'rotate-180' : ''
                                              }`}
                                          />
                                        </button>
                                      )
                                    })()
                                  ) : (
                                    <span className="inline-flex items-center gap-1.5 text-label-rose-600 font-medium truncate">
                                      <span className="w-1.5 h-1.5 rounded-full bg-rose-500 shrink-0" />
                                      <span className="truncate">{t('providers.status_unavail')}</span>
                                    </span>
                                  )
                                ) : (
                                  <span className="inline-flex items-center gap-1.5 text-label-slate-400 truncate">
                                    <span className="w-1.5 h-1.5 rounded-full bg-slate-300 shrink-0" />
                                    <span className="truncate">
                                      {!cat.isChat ? t('providers.status_special_skip') : t('providers.status_untested')}
                                    </span>
                                  </span>
                                )}
                              </div>
                            </td>
                            <td className="px-3 py-2 text-right align-middle">
                              <div className="inline-flex items-center justify-end gap-0.5">
                                {cat.isSupportedMultimodal && onOpenPlayground ? (
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation()
                                      onOpenPlayground(mName, cat.type)
                                    }}
                                    className="p-1 rounded-lg text-label-slate-400 hover:text-label-violet-600 hover:bg-violet-50 transition-colors cursor-pointer"
                                    aria-label={t('providers.tip_open_playground_media')}
                                    title={t('providers.tip_open_playground_media')}
                                  >
                                    <ArrowUpRight className="w-3.5 h-3.5" />
                                  </button>
                                ) : (
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation()
                                      onTestSingle(mName)
                                    }}
                                    disabled={item.status === 'testing'}
                                    className="p-1 rounded-lg text-label-slate-400 hover:text-label-violet-600 hover:bg-violet-50 transition-colors cursor-pointer disabled:opacity-50"
                                    title={
                                      cat.isChat
                                        ? t('providers.tip_test_single')
                                        : cat.isSupportedMultimodal
                                          ? t('providers.tip_multimodal_skip', { desc: cat.desc })
                                          : t('providers.tip_non_text', { desc: cat.desc })
                                    }
                                  >
                                    {item.status === 'testing' ? (
                                      <Loader2 className="w-3.5 h-3.5 animate-spin text-label-violet-600" />
                                    ) : (
                                      <Play className="w-3.5 h-3.5" />
                                    )}
                                  </button>
                                )}
                                {allowRowRemove && (
                                  <button
                                    type="button"
                                    disabled={batchProbing || item.status === 'testing'}
                                    onClick={(e) => {
                                      e.stopPropagation()
                                      handleRemoveClick(mName)
                                    }}
                                    aria-label={t('providers.tip_remove_model', { model: mName })}
                                    title={t('providers.tip_remove_model', { model: mName })}
                                    className="p-1 rounded-lg text-label-slate-300 opacity-0 group-hover/row:opacity-100 focus-visible:opacity-100 hover:text-label-rose-600 hover:bg-rose-50 transition-all cursor-pointer disabled:opacity-0"
                                  >
                                    <X className="w-3 h-3" />
                                  </button>
                                )}
                              </div>
                            </td>
                          </tr>
                          {isErrorExpanded && (
                            <tr className="bg-rose-50/45">
                              <td colSpan={4} className="px-4 py-2">
                                <div className="flex items-start gap-2 rounded-lg bg-panel/90 border border-rose-200/80 px-2.5 py-2">
                                  <p className="flex-1 min-w-0 font-mono text-[11px] leading-relaxed text-label-rose-800 break-all whitespace-pre-wrap select-text max-h-28 overflow-y-auto">
                                    {item.error}
                                  </p>
                                  <div className="flex items-center gap-1 shrink-0">
                                    <button
                                      type="button"
                                      onClick={async (e) => {
                                        e.stopPropagation()
                                        if (await copyToClipboard(item.error || '')) {
                                          setCopiedErrorModel(mName)
                                          setTimeout(
                                            () => setCopiedErrorModel((cur) => (cur === mName ? null : cur)),
                                            1500
                                          )
                                        }
                                      }}
                                      title={t('providers.btn_copy_error')}
                                      className="p-1 rounded-md text-label-slate-400 hover:text-label-rose-700 hover:bg-rose-50 transition-colors cursor-pointer"
                                    >
                                      {copiedErrorModel === mName ? (
                                        <Check className="w-3.5 h-3.5 text-label-emerald-600" />
                                      ) : (
                                        <Copy className="w-3.5 h-3.5" />
                                      )}
                                    </button>
                                    <button
                                      type="button"
                                      onClick={(e) => {
                                        e.stopPropagation()
                                        setExpandedErrorModel(null)
                                      }}
                                      aria-label={t('common.close')}
                                      className="p-1 rounded-md text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer"
                                    >
                                      <X className="w-3.5 h-3.5" />
                                    </button>
                                  </div>
                                </div>
                              </td>
                            </tr>
                          )}
                        </React.Fragment>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              <div className="px-3 py-1.5 bg-slate-50/70 border-t border-slate-100 flex flex-wrap items-center justify-between gap-2 text-[11px]">
                <div className="inline-flex items-center gap-1.5">
                  <input
                    type="text"
                    data-tour={addInputTourId}
                    disabled={batchProbing}
                    placeholder={t('providers.modal_add_model_placeholder')}
                    value={newModelInput}
                    onChange={(e) => onNewModelInputChange(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault()
                        handleAddClick()
                      }
                    }}
                    className="w-36 focus:w-48 px-2 py-0.5 rounded-lg border border-dashed border-slate-300 bg-panel text-label-slate-700 placeholder-slate-400 text-[11px] font-mono focus:outline-none focus:border-violet-500 transition-all disabled:opacity-50"
                  />
                  {newModelInput.trim() && (
                    <button
                      type="button"
                      disabled={batchProbing}
                      onClick={handleAddClick}
                      className="inline-flex items-center gap-0.5 px-2 py-0.5 rounded-lg bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80 text-[11px] font-medium transition-colors cursor-pointer disabled:opacity-50"
                    >
                      <Plus className="w-3 h-3" />
                      <span>{t('providers.btn_add_model')}</span>
                    </button>
                  )}
                </div>
                <div className="flex items-center gap-2 ml-auto text-[11px] font-mono tabular-nums text-label-slate-500">
                  <span className="text-label-slate-400">
                    {t('providers.table_models_showing', {
                      shown: derived.filtered.length,
                      total: items.length,
                    })}
                  </span>
                  <span className="text-slate-300">·</span>
                  {derived.selected.length === 0 ? (
                    <span className="font-sans text-label-amber-700 font-medium">
                      {t('providers.table_models_footer_none')}
                    </span>
                  ) : derived.inPoolCount === derived.selected.length ? (
                    <span className="font-sans text-label-slate-600">
                      {t('providers.table_models_footer_all_pooled', {
                        selected: derived.selected.length,
                      })}
                    </span>
                  ) : (
                    <span className="font-sans text-label-slate-600">
                      {t('providers.table_models_footer_partial_pooled', {
                        selected: derived.selected.length,
                        inPool: derived.inPoolCount,
                      })}
                    </span>
                  )}
                  {autoSaveStatus === 'saving' && (
                    <span className="inline-flex items-center gap-1 text-label-slate-400">
                      <Loader2 className="w-3 h-3 animate-spin" />
                      <span>{t('providers.autosave_saving')}</span>
                    </span>
                  )}
                  {autoSaveStatus === 'saved' && (
                    <span className="inline-flex items-center gap-1 text-label-emerald-600 font-medium">
                      <Check className="w-3 h-3" />
                      <span>{t('providers.autosave_saved')}</span>
                    </span>
                  )}
                  {autoSaveStatus === 'blocked_empty' && (
                    <span className="text-label-amber-700 font-medium">
                      {t('providers.autosave_need_one')}
                    </span>
                  )}
                  {autoSaveStatus === 'error' && (
                    <button
                      type="button"
                      onClick={onRetryAutoSave}
                      className="text-label-rose-600 hover:text-label-rose-800 font-medium underline underline-offset-2 cursor-pointer"
                    >
                      {t('providers.autosave_failed_retry')}
                    </button>
                  )}
                </div>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  )
}
