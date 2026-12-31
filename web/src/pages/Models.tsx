import React, { useEffect, useRef, useState, useCallback } from 'react'
import { createPortal } from 'react-dom'
import { api, GatewayConfig, ModelScoreEntry } from '../api'
import {
  Search,
  Play,
  MoreHorizontal,
  Copy,
  Check,
  Terminal,
  SlidersHorizontal,
  ArrowUpDown,
  ArrowUp,
  ArrowDown,
  Sparkles,
  X,
  AlertCircle,
  Info,
  Plus,
  ChevronDown,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { getProviderIcon } from '../components/ProviderIcons'
import { getModelCategoryInfo } from '../components/ProviderModelSelector'
import {
  MODEL_SCORE_CATEGORIES,
  ModelCategoryChips,
  ModelScoreBadge,
  ModelScoreCategory,
  getScoreSortValue,
} from '../components/ModelScoreBadge'
import { FreeProviderQuickBar } from '../components/FreeProviderQuickBar'
import { copyToClipboard } from '../utils/clipboard'
import { buildMultimodalCurl } from '../utils/multimodalCurl'
import { formatLatencyMs } from '../utils/latency'
import { buildProviderDisplayMap, getProviderDisplayName, matchesProviderQuery } from '../utils/providerDisplay'

interface ModelRowData {
  id: string
  providers: { id: string; name: string }[]
  capabilities: string[]
  modality: 'chat' | 'image' | 'tts' | 'transcribe' | 'music' | 'video' | 'embedding' | 'decision' | 'other'
  status: 'available' | 'offline'
  isChat: boolean
  isRoute?: boolean
  isVerified?: boolean
  offlineReason?: 'provider_disabled' | 'model_disabled' | 'probe_failed'
  offlineError?: string
  latency_ms?: number
}

interface ModelsPageProps {
  onNavigateTab?: (tab: string, extra?: any) => void
  onNavigateToPlayground?: (modelId: string) => void
  onNavigateToProvider?: (providerId: string) => void
  defaultModel?: string
  onSetDefaultModel?: (modelId: string) => Promise<void> | void
  refreshNonce?: number
}

export const ModelsPage: React.FC<ModelsPageProps> = ({
  onNavigateTab,
  onNavigateToPlayground,
  onNavigateToProvider,
  defaultModel: propDefaultModel,
  onSetDefaultModel,
  refreshNonce,
}) => {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [selectedProvider, setSelectedProvider] = useState('all')
  const [selectedStatus, setSelectedStatus] = useState('available')
  const [selectedModality, setSelectedModality] = useState<'all' | 'chat' | 'image' | 'tts' | 'transcribe' | 'music' | 'video' | 'embedding' | 'decision'>('all')
  const [selectedCategory, setSelectedCategory] = useState<'all' | ModelScoreCategory>('all')
  const [sortLatency, setSortLatency] = useState<'asc' | 'desc' | 'none'>('none')
  const [sortScore, setSortScore] = useState<'desc' | 'asc' | 'none'>('none')
  const [modelScores, setModelScores] = useState<Record<string, ModelScoreEntry>>({})
  const [openMenuId, setOpenMenuId] = useState<string | null>(null)
  const [menuPos, setMenuPos] = useState<{ top?: number; bottom?: number; right: number }>({ right: 16 })
  const menuTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const menuRef = useRef<HTMLDivElement | null>(null)
  const [copiedId, setCopiedId] = useState<string | null>(null)

  const [modelList, setModelList] = useState<ModelRowData[]>([])
  const [providerOptions, setProviderOptions] = useState<{ id: string; name: string }[]>([])
  const [providerLabels, setProviderLabels] = useState<Record<string, string>>({})
  const [moreProvidersOpen, setMoreProvidersOpen] = useState(false)
  const [providerPickerQuery, setProviderPickerQuery] = useState('')
  const [expandedRowProviders, setExpandedRowProviders] = useState<Record<string, boolean>>({})
  const moreProvidersRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!moreProvidersOpen) return
    const handlePointerDown = (e: MouseEvent) => {
      if (moreProvidersRef.current && !moreProvidersRef.current.contains(e.target as Node)) {
        setMoreProvidersOpen(false)
      }
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMoreProvidersOpen(false)
    }
    document.addEventListener('mousedown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('mousedown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [moreProvidersOpen])
  const [loading, setLoading] = useState(false)
  const [gatewayConfig, setGatewayConfig] = useState<GatewayConfig | null>(null)
  const [defaultModel, setDefaultModel] = useState<string>(propDefaultModel || '')
  const [autoRouteAvailable, setAutoRouteAvailable] = useState<boolean>(true)
  const [toastMsg, setToastMsg] = useState<{ text: string; type: 'success' | 'info' | 'error' } | null>(null)
  const toastTimerRef = useRef<number | null>(null)

  useEffect(() => {
    if (propDefaultModel) {
      setDefaultModel(propDefaultModel)
    }
  }, [propDefaultModel])

  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current)
      }
    }
  }, [])

  const showToast = useCallback((text: string, type: 'success' | 'info' | 'error' = 'success') => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
    }
    setToastMsg({ text, type })
    toastTimerRef.current = window.setTimeout(() => {
      setToastMsg(null)
      toastTimerRef.current = null
    }, 3000)
  }, [])

  const handleSetDefaultModel = async (modelId: string) => {
    try {
      if (onSetDefaultModel) {
        await onSetDefaultModel(modelId)
        setDefaultModel(modelId)
      } else {
        const cfgRes = await api.getConfig()
        const latestCfg = cfgRes?.config || gatewayConfig
        if (latestCfg) {
          const updated = { ...latestCfg, default_model: modelId }
          await api.saveConfig(updated)
          setGatewayConfig(updated)
        }
        setDefaultModel(modelId)
        showToast(t('models.set_default_success', { model: modelId }), 'success')
      }
    } catch (err: any) {
      if (!onSetDefaultModel) {
        showToast(err.message || t('models.err_set_default'), 'error')
      }
    }
  }

  const loadModels = async () => {
    setLoading(true)
    try {
      const [modelsRes, cfgRes, scoresRes] = await Promise.all([
        api.getModels(true),
        api.getConfig(),
        api.getModelScores().catch(() => null),
      ])

      if (scoresRes?.scores) {
        setModelScores(scoresRes.scores)
      }

      if (cfgRes?.config) {
        setGatewayConfig(cfgRes.config)
        if (cfgRes.config.default_model) {
          setDefaultModel(cfgRes.config.default_model)
        }
      }

      const nextProviderLabels = buildProviderDisplayMap(cfgRes?.config?.providers)
      setProviderLabels(nextProviderLabels)
      if (cfgRes?.config?.providers) {
        setProviderOptions(
          cfgRes.config.providers.map((p) => ({
            id: p.name,
            name: getProviderDisplayName(nextProviderLabels, p.name),
          }))
        )
      }

      if (modelsRes && modelsRes.data) {
        const autoEntry = modelsRes.data.find((item) => item.is_auto || item.id === 'auto')
        setAutoRouteAvailable(autoEntry ? autoEntry.available !== false : false)
        const rows: ModelRowData[] = modelsRes.data
          .filter((item) => !item.is_auto)
          .map((item) => {
            const lower = item.id.toLowerCase()
            const caps: string[] = []

            const catInfo = getModelCategoryInfo(item.id)
            const isRoute = Boolean(item.is_route)
            const serverMod = (item.modality || '').toLowerCase()
            const mappedServerMod: ModelRowData['modality'] | '' =
              serverMod === 'image'
                ? 'image'
                : serverMod === 'audio_tts'
                  ? 'tts'
                  : serverMod === 'audio_stt'
                    ? 'transcribe'
                    : serverMod === 'music'
                      ? 'music'
                      : serverMod === 'video'
                        ? 'video'
                        : serverMod === 'embedding'
                          ? 'embedding'
                          : serverMod === 'decision'
                            ? 'decision'
                            : serverMod === 'chat'
                              ? 'chat'
                              : ''
            const normModality: ModelRowData['modality'] = mappedServerMod
              ? mappedServerMod
              : isRoute || catInfo.type === 'omni' || catInfo.type === 'chat'
                ? 'chat'
                : catInfo.type === 'image' || catInfo.type === 'tts' || catInfo.type === 'transcribe' || catInfo.type === 'music' || catInfo.type === 'video' || catInfo.type === 'embedding' || catInfo.type === 'decision'
                  ? catInfo.type
                  : 'other'
            const isChat = normModality === 'chat'

            if (normModality === 'transcribe') {
              caps.push(t('models.cap_audio_input'))
            } else if (normModality === 'tts') {
              caps.push(t('models.cap_tts'))
            } else if (normModality === 'music') {
              caps.push(t('models.cap_music'))
            } else if (normModality === 'video') {
              caps.push(t('providers.cat_video_label'))
            } else if (normModality === 'image') {
              caps.push(t('models.cap_image_gen'))
            } else if (normModality === 'embedding') {
              caps.push(t('models.cap_embedding'))
            } else if (normModality === 'decision') {
              caps.push(t('providers.cat_decision_label'))
            } else if (lower.includes('robotics')) {
              caps.push(t('models.cap_robotics'))
            } else if (lower.includes('computer-use')) {
              caps.push(t('models.cap_os_control'))
            } else {
              caps.push('Chat')
              if (
                lower.includes('code') ||
                lower.includes('codex') ||
                lower.includes('flash') ||
                lower.includes('pro') ||
                lower.includes('carbon')
              ) {
                caps.push('Code')
              }
              if (
                lower.includes('reason') ||
                lower.includes('r1') ||
                lower.includes('o1') ||
                lower.includes('o3') ||
                lower.includes('argon')
              ) {
                caps.push('Reasoning')
              }
              if (lower.includes('vision') || lower.includes('vl')) {
                caps.push('Vision')
              }
            }

            const provs = (item.providers && item.providers.length > 0
              ? item.providers
              : [item.owned_by || 'custom']
            ).map((pId) => ({
              id: pId,
              name: getProviderDisplayName(nextProviderLabels, pId),
            }))

            const isAvailable = item.available !== false
            let minLatency: number | undefined = item.latency_ms && item.latency_ms > 0 ? item.latency_ms : undefined
            let isVerified = isRoute
            let hasActiveProvider = false
            let hasProbeFailed = false
            let hasModelDisabled = false
            let offlineError = ''
            if (cfgRes?.config?.providers) {
              const activeList = cfgRes.config.active_providers
              const activeLowerSet = activeList ? new Set(activeList.map((n) => n.toLowerCase())) : null
              for (const p of cfgRes.config.providers) {
                if (!provs.some((pr) => pr.id === p.name)) continue
                const provActive = activeLowerSet === null ? true : activeLowerSet.has(p.name.toLowerCase())
                const st = p.model_status?.[item.id]
                if (provActive) {
                  hasActiveProvider = true
                  if (st !== undefined) {
                    if (st.disabled) {
                      hasModelDisabled = true
                    } else if (st.available === false) {
                      hasProbeFailed = true
                      if (!offlineError && st.error) offlineError = st.error
                    } else if (st.available) {
                      isVerified = true
                      const hasMeasuredLatency =
                        (typeof st.latency_ms === 'number' && st.latency_ms > 0) ||
                        (typeof st.updated_at === 'number' && st.updated_at > 0)
                      if (hasMeasuredLatency) {
                        const latVal = typeof st.latency_ms === 'number' && st.latency_ms > 0 ? st.latency_ms : 0
                        if (minLatency === undefined || latVal < minLatency) {
                          minLatency = latVal
                        }
                      }
                    }
                  }
                }
              }
            }

            let offlineReason: 'provider_disabled' | 'model_disabled' | 'probe_failed' | undefined
            if (!isAvailable) {
              if (!hasActiveProvider) {
                offlineReason = 'provider_disabled'
              } else if (hasProbeFailed && !hasModelDisabled) {
                offlineReason = 'probe_failed'
              } else {
                offlineReason = 'model_disabled'
              }
            }

            return {
              id: item.id,
              providers: provs,
              capabilities: caps,
              modality: normModality,
              status: isAvailable ? 'available' : 'offline',
              isChat,
              isRoute,
              isVerified,
              offlineReason,
              offlineError: offlineError || undefined,
              latency_ms: minLatency,
            }
          })
        setModelList(rows)
      }
    } catch (e) {
      console.error('Failed to load models:', e)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    loadModels()
  }, [refreshNonce])

  const updateMenuPosition = useCallback((id: string) => {
    const el = menuTriggerRefs.current[id]
    if (!el) return
    const rect = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const right = Math.max(8, vw - rect.right)
    const spaceBelow = vh - rect.bottom - 12
    const spaceAbove = rect.top - 12
    if (spaceBelow < 220 && spaceAbove > spaceBelow) {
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

  const availableCount = React.useMemo(
    () => modelList.filter((m) => m.status === 'available').length,
    [modelList]
  )
  const offlineCount = React.useMemo(
    () => modelList.filter((m) => m.status === 'offline').length,
    [modelList]
  )

  const statusFilteredModels = React.useMemo(
    () => modelList.filter((m) => selectedStatus === 'all' || m.status === selectedStatus),
    [modelList, selectedStatus]
  )

  const providerCounts = React.useMemo(() => {
    const map: Record<string, number> = {}
    statusFilteredModels.forEach((m) => {
      if (m.isRoute) return
      m.providers.forEach((p) => {
        map[p.id] = (map[p.id] || 0) + 1
      })
    })
    return map
  }, [statusFilteredModels])

  const modalityCounts = React.useMemo(() => {
    const counts: Record<string, number> = { all: statusFilteredModels.length, chat: 0, image: 0, tts: 0, transcribe: 0, music: 0, video: 0, embedding: 0, decision: 0 }
    statusFilteredModels.forEach((m) => {
      if (counts[m.modality] !== undefined) counts[m.modality] += 1
    })
    return counts
  }, [statusFilteredModels])

  const categoryCounts = React.useMemo(() => {
    const counts: Record<ModelScoreCategory, number> = { coding: 0, agentic: 0, reasoning: 0, vision: 0, fast: 0 }
    statusFilteredModels.forEach((m) => {
      if (!m.isChat) return
      if (selectedProvider !== 'all' && !m.providers.some((p) => p.id === selectedProvider)) return
      const cats = modelScores[m.id]?.categories
      if (!cats) return
      for (const c of MODEL_SCORE_CATEGORIES) {
        if (cats.includes(c)) counts[c] += 1
      }
    })
    return counts
  }, [statusFilteredModels, selectedProvider, modelScores])

  const hasAnyCategory =
    categoryCounts.coding > 0 ||
    categoryCounts.agentic > 0 ||
    categoryCounts.reasoning > 0 ||
    categoryCounts.vision > 0 ||
    categoryCounts.fast > 0

  const showCategoryChips =
    hasAnyCategory && (selectedModality === 'all' || selectedModality === 'chat')

  const showAutoRow =
    modelList.length > 0 &&
    (selectedStatus !== 'available' || autoRouteAvailable) &&
    selectedProvider === 'all' &&
    selectedStatus !== 'offline' &&
    (selectedModality === 'all' || selectedModality === 'chat') &&
    selectedCategory === 'all' &&
    (!search || 'auto'.includes(search.toLowerCase()))

  const filtered = React.useMemo(() => {
    const q = search.trim().toLowerCase()
    let list = statusFilteredModels.filter((m) => {
      const matchModality = selectedModality === 'all' || m.modality === selectedModality
      const matchSearch =
        !q ||
        m.id.toLowerCase().includes(q) ||
        (!m.isRoute && m.providers.some((p) => matchesProviderQuery(providerLabels, p.id, q)))
      const matchProv = selectedProvider === 'all' || m.providers.some((p) => p.id === selectedProvider)
      const matchCategory =
        selectedCategory === 'all' ||
        (m.isChat && Boolean(modelScores[m.id]?.categories?.includes(selectedCategory)))
      return matchModality && matchSearch && matchProv && matchCategory
    })

    if (sortScore !== 'none') {
      list = [...list].sort((a, b) => {
        const sA = a.isChat && !a.isRoute ? getScoreSortValue(modelScores[a.id]) : -1
        const sB = b.isChat && !b.isRoute ? getScoreSortValue(modelScores[b.id]) : -1
        // Always keep unscored models at the bottom regardless of sort direction.
        if (sA < 0 && sB < 0) return 0
        if (sA < 0) return 1
        if (sB < 0) return -1
        return sortScore === 'desc' ? sB - sA : sA - sB
      })
    } else if (sortLatency === 'asc') {
      list = [...list].sort((a, b) => {
        const valA = a.latency_ms ?? 99999999
        const valB = b.latency_ms ?? 99999999
        return valA - valB
      })
    } else if (sortLatency === 'desc') {
      list = [...list].sort((a, b) => {
        const valA = a.latency_ms ?? -1
        const valB = b.latency_ms ?? -1
        return valB - valA
      })
    }

    return list
  }, [statusFilteredModels, selectedModality, selectedCategory, search, selectedProvider, sortLatency, sortScore, modelScores, providerLabels])

  const activeMenuModel = openMenuId ? filtered.find((m) => m.id === openMenuId) || modelList.find((m) => m.id === openMenuId) : null

  return (
    <div className="space-y-4 pb-8">
      {toastMsg && (
        <div
          className={`fixed top-4 left-1/2 -translate-x-1/2 z-[9999] max-w-lg w-auto pointer-events-none flex items-center gap-2 px-4 py-2.5 rounded-xl shadow-lg border text-xs font-semibold backdrop-blur-md animate-in fade-in slide-in-from-top-2 duration-200 ${toastMsg.type === 'error'
            ? 'bg-rose-50/95 border-rose-200 text-label-rose-800'
            : toastMsg.type === 'info'
              ? 'bg-amber-50/95 border-amber-200 text-label-amber-800'
              : 'bg-emerald-50/95 border-emerald-200 text-label-emerald-800'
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
      )}

      <div className="sticky -top-4 md:-top-5 z-20 bg-canvas/95 backdrop-blur-sm pt-4 md:pt-5 -mt-4 md:-mt-5 pb-2 space-y-3">
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div>
            <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('models.title')}</h2>
            <p className="text-xs text-label-slate-500 mt-0.5">{t('models.subtitle')}</p>
          </div>

          <div className="flex items-center gap-2 flex-wrap justify-end">
            <div className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-panel border border-slate-200 shadow-xs text-xs">
              <span className="text-label-slate-500 font-medium whitespace-nowrap">
                {t('models.lbl_current_default')}:
              </span>
              <span className="font-mono font-semibold text-label-violet-700 whitespace-nowrap">
                {!defaultModel
                  ? '-'
                  : defaultModel === 'auto'
                    ? t('models.lbl_auto_mode')
                    : defaultModel}
              </span>
              {defaultModel === 'auto' && (
                <span className="w-2 h-2 rounded-full bg-violet-600 animate-pulse shrink-0" title={t('settings.auto_mode_active')} />
              )}
            </div>

            <div className="relative">
              <Search className="w-3.5 h-3.5 absolute left-3 top-1/2 -translate-y-1/2 text-label-slate-400" />
              <input
                type="text"
                data-search-input="true"
                placeholder={t('models.search_placeholder')}
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                className="pl-8 pr-8 py-1.5 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-all w-52 shadow-xs"
              />
              {search && (
                <button
                  type="button"
                  onClick={() => setSearch('')}
                  className="absolute right-2.5 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-600 p-0.5 rounded cursor-pointer"
                  title={t('common.clear_search')}
                >
                  <X className="w-3.5 h-3.5" />
                </button>
              )}
            </div>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3 p-2 bg-panel rounded-2xl border border-slate-200/80 shadow-2xs">
          <div className="flex items-center gap-1 bg-slate-100/80 p-0.5 rounded-xl border border-slate-200/60">
            <button
              type="button"
              onClick={() => setSelectedStatus('available')}
              className={`flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${selectedStatus === 'available'
                ? 'bg-panel text-label-emerald-700 shadow-2xs font-semibold'
                : 'text-label-slate-500 hover:text-label-slate-700'
                }`}
            >
              <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shadow-xs shadow-emerald-500/50" />
              <span>{t('models.tab_available')} ({availableCount})</span>
            </button>
            <button
              type="button"
              onClick={() => setSelectedStatus('all')}
              className={`px-3 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${selectedStatus === 'all'
                ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                : 'text-label-slate-500 hover:text-label-slate-700'
                }`}
            >
              {t('models.tab_all')} ({modelList.length})
            </button>
            <button
              type="button"
              onClick={() => setSelectedStatus('offline')}
              className={`flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${selectedStatus === 'offline'
                ? 'bg-panel text-label-rose-700 shadow-2xs font-semibold'
                : 'text-label-slate-500 hover:text-label-slate-700'
                }`}
            >
              <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
              <span>{t('models.tab_disabled')} ({offlineCount})</span>
            </button>
          </div>

          {(() => {
            const MAX_INLINE_PROVIDERS = 4
            const activeProviders = providerOptions.filter(
              (p) => (providerCounts[p.id] || 0) > 0 || selectedProvider === p.id
            )
            const topProviders = activeProviders.slice(0, MAX_INLINE_PROVIDERS)
            const selectedExtra =
              selectedProvider !== 'all' && !topProviders.some((p) => p.id === selectedProvider)
                ? activeProviders.find((p) => p.id === selectedProvider) || null
                : null
            const inlineProviders = selectedExtra ? [selectedExtra, ...topProviders] : topProviders
            const overflowCount = activeProviders.filter(
              (p) => !inlineProviders.some((ip) => ip.id === p.id)
            ).length
            const q = providerPickerQuery.trim().toLowerCase()
            const pickerItems = activeProviders.filter(
              (p) => !q || p.name.toLowerCase().includes(q) || matchesProviderQuery(providerLabels, p.id, q)
            )

            return (
              <div className="flex flex-wrap items-center gap-1.5 py-0.5">
                <button
                  type="button"
                  onClick={() => setSelectedProvider('all')}
                  className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-xl text-xs font-medium whitespace-nowrap transition-all cursor-pointer ${selectedProvider === 'all'
                    ? 'bg-violet-600 text-white shadow-xs font-semibold'
                    : 'bg-slate-100/90 text-label-slate-600 hover:bg-slate-200/80 border border-slate-200/60'
                    }`}
                >
                  <span>{t('models.tab_all_providers')}</span>
                  <span
                    className={`text-[10px] font-mono px-1.5 rounded-full ${selectedProvider === 'all' ? 'bg-violet-500/80 text-white' : 'bg-slate-200/80 text-label-slate-500'
                      }`}
                  >
                    {statusFilteredModels.length}
                  </span>
                </button>

                {inlineProviders.map((p) => {
                  const isSel = selectedProvider === p.id
                  const count = providerCounts[p.id] || 0
                  return (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => setSelectedProvider(isSel ? 'all' : p.id)}
                      title={p.name}
                      className={`flex items-center gap-1.5 px-3 py-1 rounded-xl text-xs font-medium whitespace-nowrap transition-all cursor-pointer ${isSel
                        ? 'bg-violet-600 text-white shadow-xs font-semibold'
                        : 'bg-slate-100/90 text-label-slate-600 hover:bg-slate-200/80 border border-slate-200/60'
                        }`}
                    >
                      <span className="shrink-0">{getProviderIcon(p.id)}</span>
                      <span className="max-w-[160px] truncate">{p.name}</span>
                      <span
                        className={`text-[10px] font-mono px-1.5 py-0.2 rounded-full shrink-0 ${isSel ? 'bg-violet-500/80 text-white' : 'bg-slate-200/80 text-label-slate-600'
                          }`}
                        title={t('models.tip_status_count', { name: p.name, count })}
                      >
                        {count}
                      </span>
                      {isSel && selectedExtra?.id === p.id && <X className="w-3 h-3 shrink-0 opacity-80" />}
                    </button>
                  )
                })}

                {overflowCount > 0 && (
                  <div ref={moreProvidersRef} className="relative">
                    <button
                      type="button"
                      onClick={() => {
                        setMoreProvidersOpen((v) => !v)
                        setProviderPickerQuery('')
                      }}
                      className={`inline-flex items-center gap-1 px-3 py-1 rounded-xl text-xs font-medium whitespace-nowrap transition-all cursor-pointer border ${moreProvidersOpen
                        ? 'bg-violet-50 text-label-violet-700 border-violet-200'
                        : 'bg-panel text-label-slate-600 hover:bg-slate-100 border-slate-200/80'
                        }`}
                    >
                      <span>
                        {t('models.more_providers')} (+{overflowCount})
                      </span>
                      <ChevronDown
                        className={`w-3.5 h-3.5 transition-transform ${moreProvidersOpen ? 'rotate-180' : ''}`}
                      />
                    </button>

                    {moreProvidersOpen && (
                      <div className="absolute left-0 mt-1.5 w-72 bg-panel rounded-xl shadow-xl border border-slate-200/80 p-2 z-30 animate-in fade-in duration-100">
                        <div className="relative mb-1.5">
                          <Search className="w-3.5 h-3.5 absolute left-2.5 top-1/2 -translate-y-1/2 text-label-slate-400" />
                          <input
                            type="text"
                            autoFocus
                            value={providerPickerQuery}
                            onChange={(e) => setProviderPickerQuery(e.target.value)}
                            placeholder={t('models.search_provider_placeholder')}
                            className="w-full pl-8 pr-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/70 text-xs text-label-slate-700 focus:outline-none focus:bg-panel focus:border-violet-400"
                          />
                        </div>
                        <div className="max-h-64 overflow-y-auto divide-y divide-slate-50">
                          {pickerItems.length === 0 ? (
                            <div className="py-5 text-center text-[11px] text-label-slate-400">
                              {t('models.no_matching_providers')}
                            </div>
                          ) : (
                            pickerItems.map((p) => {
                              const isSel = selectedProvider === p.id
                              const count = providerCounts[p.id] || 0
                              return (
                                <button
                                  key={p.id}
                                  type="button"
                                  onClick={() => {
                                    setSelectedProvider(p.id)
                                    setMoreProvidersOpen(false)
                                  }}
                                  title={p.name}
                                  className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg text-xs text-left transition-colors cursor-pointer ${isSel
                                    ? 'bg-violet-50 text-label-violet-700 font-semibold'
                                    : 'text-label-slate-700 hover:bg-slate-50'
                                    }`}
                                >
                                  <span className="flex items-center gap-2 min-w-0">
                                    <span className="shrink-0">{getProviderIcon(p.id)}</span>
                                    <span className="truncate">{p.name}</span>
                                  </span>
                                  <span className="flex items-center gap-1.5 shrink-0">
                                    <span className="text-[10px] font-mono px-1.5 py-0.2 rounded-full bg-slate-100 text-label-slate-500">
                                      {count}
                                    </span>
                                    {isSel && <Check className="w-3.5 h-3.5 text-label-violet-600" />}
                                  </span>
                                </button>
                              )
                            })
                          )}
                        </div>
                      </div>
                    )}
                  </div>
                )}
              </div>
            )
          })()}
        </div>
      </div>

      {/* Modality filter bar for instant discovery of chat, image, audio, and video models */}
      <div className="flex flex-wrap items-center gap-1.5 px-1">
        {(
          [
            { key: 'all', label: t('multimodal.mod_all') },
            { key: 'chat', label: t('multimodal.mod_chat') },
            { key: 'image', label: t('multimodal.tab_image') },
            { key: 'tts', label: t('multimodal.sub_tts') },
            { key: 'transcribe', label: t('multimodal.sub_stt') },
            { key: 'music', label: t('multimodal.sub_music') },
            { key: 'video', label: t('multimodal.tab_video') },
            { key: 'embedding', label: t('multimodal.tab_embedding') },
            { key: 'decision', label: t('multimodal.tab_decision') },
          ] as const
        ).map((item) => {
          const cnt = modalityCounts[item.key] || 0
          const active = selectedModality === item.key
          if (item.key !== 'all' && cnt === 0 && !active) return null
          return (
            <button
              key={item.key}
              type="button"
              onClick={() => {
                setSelectedModality(item.key)
                if (item.key !== 'all' && item.key !== 'chat') {
                  setSelectedCategory('all')
                }
              }}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11px] font-medium border transition-all cursor-pointer ${active
                ? 'bg-violet-600 text-white border-violet-600 shadow-2xs font-semibold'
                : 'bg-panel text-label-slate-600 border-slate-200/80 hover:border-violet-300 hover:text-label-violet-700'
                }`}
            >
              <span>{item.label}</span>
              <span className={`font-mono text-[10px] px-1 rounded-full tabular-nums ${active ? 'bg-white/20 text-white' : 'bg-slate-100 text-label-slate-500'}`}>
                {cnt}
              </span>
            </button>
          )
        })}

        {showCategoryChips && (
          <>
            <span className="h-3.5 w-px bg-slate-200 mx-1" aria-hidden="true" />
            {MODEL_SCORE_CATEGORIES.map((cat) => {
              const cnt = categoryCounts[cat]
              const active = selectedCategory === cat
              if (cnt === 0 && !active) return null
              return (
                <button
                  key={cat}
                  type="button"
                  onClick={() => setSelectedCategory((prev) => (prev === cat ? 'all' : cat))}
                  className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11px] font-medium border transition-all cursor-pointer ${active
                    ? 'bg-zinc-900 text-white border-zinc-900 dark:bg-zinc-100 dark:text-zinc-900 dark:border-zinc-100 shadow-2xs font-semibold'
                    : 'bg-panel text-label-slate-600 border-slate-200/80 hover:border-slate-300 hover:text-label-slate-900'
                    }`}
                >
                  <span>{t(`models.score_cat_${cat}`)}</span>
                  <span className={`font-mono text-[10px] px-1 rounded-full tabular-nums ${active ? 'bg-white/20 text-white dark:bg-black/15 dark:text-zinc-900' : 'bg-slate-100 text-label-slate-500'}`}>
                    {cnt}
                  </span>
                </button>
              )
            })}
          </>
        )}
      </div>

      <div className="bg-panel rounded-2xl border border-slate-200/80 shadow-xs overflow-hidden">
        <div className="overflow-x-hidden">
          <table className="w-full table-fixed text-left text-xs">
            <colgroup>
              <col className="w-[22%]" />
              <col className="w-[80px]" />
              <col className="w-[74px]" />
              <col className="w-[22%]" />
              <col className="w-[140px] xl:w-[156px]" />
              <col className="w-[76px]" />
              <col className="w-[146px]" />
            </colgroup>
            <thead>
              <tr className="border-b border-slate-100 bg-slate-50/50 text-[11px] text-label-slate-400 font-medium select-none whitespace-nowrap">
                <th className="py-3 px-4">{t('models.th_model_name')}</th>
                <th className="py-3 px-2">
                  <button
                    type="button"
                    onClick={() => {
                      setSortLatency('none')
                      setSortScore((prev) => (prev === 'none' ? 'desc' : prev === 'desc' ? 'asc' : 'none'))
                    }}
                    className={`flex items-center gap-1 hover:text-label-slate-700 transition-colors cursor-pointer group ${sortScore !== 'none' ? 'text-label-violet-700 font-semibold' : ''
                      }`}
                    title={t('models.tip_sort_aa_score')}
                  >
                    <span>{t('models.th_aa_score')}</span>
                    {sortScore === 'desc' ? (
                      <ArrowDown className="w-3.5 h-3.5 text-label-violet-600 font-bold" />
                    ) : sortScore === 'asc' ? (
                      <ArrowUp className="w-3.5 h-3.5 text-label-violet-600 font-bold" />
                    ) : (
                      <ArrowUpDown className="w-3.5 h-3.5 text-slate-300 group-hover:text-label-slate-500 transition-colors" />
                    )}
                  </button>
                </th>
                <th className="py-3 px-2.5">
                  <button
                    type="button"
                    onClick={() => {
                      setSortScore('none')
                      setSortLatency((prev) => (prev === 'none' ? 'asc' : prev === 'asc' ? 'desc' : 'none'))
                    }}
                    className={`flex items-center gap-1 hover:text-label-slate-700 transition-colors cursor-pointer group ${sortLatency !== 'none' ? 'text-label-violet-700 font-semibold' : ''
                      }`}
                    title={t('models.tip_sort_latency')}
                  >
                    <span>{t('models.th_latency')}</span>
                    {sortLatency === 'asc' ? (
                      <ArrowUp className="w-3.5 h-3.5 text-label-violet-600 font-bold" />
                    ) : sortLatency === 'desc' ? (
                      <ArrowDown className="w-3.5 h-3.5 text-label-violet-600 font-bold" />
                    ) : (
                      <ArrowUpDown className="w-3.5 h-3.5 text-slate-300 group-hover:text-label-slate-500 transition-colors" />
                    )}
                  </button>
                </th>
                <th className="py-3 px-2.5">{t('models.th_source_provider')}</th>
                <th className="py-3 px-2.5">{t('models.th_capability')}</th>
                <th className="py-3 px-2.5">{t('models.th_status')}</th>
                <th className="py-3 px-4 text-right">{t('models.th_actions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {showAutoRow && (
                <tr className="bg-violet-50/35 hover:bg-violet-50/60 transition-colors">
                  <td className="py-2.5 px-4">
                    <div className="flex items-center gap-2 min-w-0">
                      <Sparkles className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      <span className="font-mono font-semibold text-label-slate-900 text-xs">auto</span>
                      {(defaultModel === 'auto' || !defaultModel) && (
                        <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-purple-100 text-label-purple-700 text-[10px] font-bold border border-purple-200 shadow-2xs whitespace-nowrap shrink-0">
                          <span className="w-1.5 h-1.5 rounded-full bg-purple-600 animate-pulse"></span>
                          <span>{t('models.badge_default')}</span>
                        </span>
                      )}
                    </div>
                  </td>
                  <td className="py-2.5 px-2 text-[11px] text-label-slate-400 whitespace-nowrap">-</td>
                  <td className="py-2.5 px-2.5 text-[11px] text-label-slate-500 whitespace-nowrap">-</td>
                  <td className="py-2.5 px-2.5 text-[11px] text-label-slate-500 truncate" colSpan={2} title={t('models.auto_row_desc')}>
                    {t('models.auto_row_desc')}
                  </td>
                  <td className="py-2.5 px-2.5 whitespace-nowrap">
                    {autoRouteAvailable ? (
                      <span className="inline-flex items-center gap-1.5 text-[11px] text-label-emerald-600 font-medium whitespace-nowrap">
                        <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0"></span>
                        {t('models.status_available')}
                      </span>
                    ) : (
                      <button
                        type="button"
                        onClick={() => onNavigateTab?.('providers')}
                        className="inline-flex items-center gap-1.5 text-[11px] text-label-amber-700 hover:text-label-amber-900 font-medium whitespace-nowrap hover:underline cursor-pointer"
                      >
                        <span className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0"></span>
                        {t('models.status_auto_needs_probe')}
                      </button>
                    )}
                  </td>
                  <td className="py-2.5 px-4 text-right whitespace-nowrap">
                    <div className="flex items-center justify-end gap-1.5 whitespace-nowrap">
                      {defaultModel === 'auto' || !defaultModel ? (
                        <span className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-purple-50 text-label-purple-700 text-[11px] font-semibold border border-purple-200/80 shadow-2xs whitespace-nowrap">
                          <Check className="w-3 h-3 text-label-purple-600 shrink-0" />
                          <span>{t('models.is_default')}</span>
                        </span>
                      ) : (
                        <button
                          type="button"
                          onClick={() => handleSetDefaultModel('auto')}
                          title={t('models.tip_set_auto')}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 hover:border-purple-300 bg-panel hover:bg-purple-50 text-label-slate-700 hover:text-label-purple-700 text-[11px] font-medium transition-all shadow-2xs active:scale-95 cursor-pointer whitespace-nowrap"
                        >
                          <Sparkles className="w-3 h-3 text-label-purple-500 shrink-0" />
                          <span>{t('models.set_default')}</span>
                        </button>
                      )}
                    </div>
                  </td>
                </tr>
              )}
              {filtered.length === 0 && !showAutoRow ? (
                <tr>
                  <td colSpan={7} className="py-12 px-4 text-center text-label-slate-400">
                    {loading && modelList.length === 0 ? (
                      <span>{t('common.loading')}</span>
                    ) : providerOptions.length === 0 && modelList.length === 0 ? (
                      <div className="max-w-xl mx-auto space-y-4">
                        <p className="text-xs text-label-slate-500">{t('models.empty_no_providers')}</p>
                        {onNavigateTab && (
                          <button
                            type="button"
                            onClick={() => onNavigateTab('providers', { action: 'add' })}
                            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                          >
                            <Plus className="w-3.5 h-3.5" />
                            <span>{t('overview.add_upstream')}</span>
                          </button>
                        )}
                        <FreeProviderQuickBar campaign="models_empty_guide" compact className="text-left" />
                      </div>
                    ) : modelList.length === 0 ? (
                      <span>{t('models.empty_no_models')}</span>
                    ) : (
                      <div className="space-y-2.5">
                        <p>{t('playground.no_matching_models')}</p>
                        {(search || selectedProvider !== 'all' || selectedStatus !== 'all' || selectedModality !== 'all' || selectedCategory !== 'all') && (
                          <button
                            type="button"
                            onClick={() => {
                              setSearch('')
                              setSelectedProvider('all')
                              setSelectedStatus('all')
                              setSelectedModality('all')
                              setSelectedCategory('all')
                            }}
                            className="px-3.5 py-1.5 rounded-xl bg-panel border border-slate-200 text-label-violet-600 text-xs font-medium hover:bg-violet-50 transition-all cursor-pointer shadow-2xs"
                          >
                            {t('providers.btn_reset_filters')}
                          </button>
                        )}
                      </div>
                    )}
                  </td>
                </tr>
              ) : (
                filtered.map((m) => {
                  const isRowExpanded = !!expandedRowProviders[m.id]
                  const maxInlineProviders =
                    m.providers.length >= 2 && m.providers[0].name.length + m.providers[1].name.length > 14 ? 1 : 2
                  const visibleRowProviders = isRowExpanded ? m.providers : m.providers.slice(0, maxInlineProviders)
                  const hiddenRowCount = m.providers.length - visibleRowProviders.length
                  const scoreEntry = m.isChat && !m.isRoute ? modelScores[m.id] : undefined
                  return (
                    <tr key={m.id} className="hover:bg-slate-50/70 transition-colors">
                      <td className="py-2.5 px-4">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span className="font-mono font-semibold text-label-slate-900 text-xs truncate min-w-0" title={m.id}>{m.id}</span>
                          {m.id === defaultModel && (
                            <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-purple-100 text-label-purple-700 text-[10px] font-bold border border-purple-200 shadow-2xs whitespace-nowrap shrink-0">
                              <span className="w-1.5 h-1.5 rounded-full bg-purple-600 animate-pulse shrink-0"></span>
                              <span>{t('models.badge_default')}</span>
                            </span>
                          )}
                        </div>
                      </td>

                      <td className="py-2.5 px-2 whitespace-nowrap">
                        {scoreEntry && (typeof scoreEntry.aa_intelligence === 'number' || typeof scoreEntry.aa_speed === 'number') ? (
                          <ModelScoreBadge modelId={m.id} entry={scoreEntry} size="sm" />
                        ) : (
                          <span className="text-slate-300 font-mono text-xs pl-2">-</span>
                        )}
                      </td>

                      <td className="py-2.5 px-2.5 whitespace-nowrap">
                        {m.latency_ms !== undefined && m.latency_ms >= 0 ? (
                          <span
                            className={`inline-flex items-center gap-1 font-mono text-[11px] font-semibold px-2 py-0.5 rounded-md border ${m.latency_ms < 1000
                              ? 'text-label-emerald-700 bg-emerald-50 border-emerald-200/70'
                              : m.latency_ms < 5000
                                ? 'text-label-amber-700 bg-amber-50 border-amber-200/70'
                                : 'text-label-slate-600 bg-slate-100 border-slate-200/70'
                              }`}
                            title={t('models.tip_latency_ms', { ms: m.latency_ms })}
                          >
                            <span>{formatLatencyMs(m.latency_ms)}</span>
                          </span>
                        ) : (
                          <span className="text-slate-300 font-mono text-xs pl-2">-</span>
                        )}
                      </td>

                      <td className="py-2.5 px-2.5">
                        <div className={`flex items-center gap-1 min-w-0 ${isRowExpanded ? 'flex-wrap' : 'flex-nowrap overflow-hidden'}`}>
                          {visibleRowProviders.map((p) => (
                            <button
                              key={p.id}
                              type="button"
                              onClick={() => {
                                if (onNavigateToProvider) {
                                  onNavigateToProvider(p.id)
                                } else if (onNavigateTab) {
                                  onNavigateTab('providers', { selectedId: p.id })
                                }
                              }}
                              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg bg-slate-100/90 hover:bg-violet-50 text-label-slate-700 hover:text-label-violet-700 border border-slate-200/80 hover:border-violet-300 text-[11px] font-medium transition-all shadow-2xs cursor-pointer active:scale-95 group whitespace-nowrap min-w-0 max-w-[148px]"
                              title={t('models.tip_manage_provider', { name: p.name })}
                            >
                              <span className="shrink-0">{getProviderIcon(p.id)}</span>
                              <span className="truncate group-hover:underline underline-offset-2">{p.name}</span>
                            </button>
                          ))}
                          {hiddenRowCount > 0 && (
                            <button
                              type="button"
                              onClick={() =>
                                setExpandedRowProviders((prev) => ({ ...prev, [m.id]: true }))
                              }
                              title={m.providers.slice(visibleRowProviders.length).map((p) => p.name).join(', ')}
                              className="inline-flex items-center px-1.5 py-0.5 rounded-lg bg-slate-100 hover:bg-violet-50 text-label-slate-500 hover:text-label-violet-700 border border-slate-200/80 text-[11px] font-mono font-medium transition-colors cursor-pointer whitespace-nowrap shrink-0"
                            >
                              +{hiddenRowCount}
                            </button>
                          )}
                        </div>
                      </td>

                      <td className="py-2.5 px-2.5">
                        {scoreEntry?.categories && scoreEntry.categories.length > 0 ? (
                          <ModelCategoryChips
                            categories={scoreEntry.categories}
                            activeCategory={selectedCategory}
                            max={2}
                            size="sm"
                          />
                        ) : (
                          <div
                            className="flex items-center gap-1 flex-nowrap overflow-hidden"
                            title={m.capabilities.map((cap) => t(`models.cap_${cap.toLowerCase()}`, cap)).join(' · ')}
                          >
                            {m.capabilities.slice(0, 2).map((cap) => (
                              <span
                                key={cap}
                                className={`px-1.5 py-0.5 rounded-md text-[10px] font-medium bg-slate-100 text-label-slate-600 border border-slate-200/60 whitespace-nowrap truncate ${m.capabilities.length === 1 ? 'max-w-full' : 'max-w-[92px]'
                                  }`}
                              >
                                {t(`models.cap_${cap.toLowerCase()}`, cap)}
                              </span>
                            ))}
                            {m.capabilities.length > 2 && (
                              <span className="px-1.5 py-0.5 rounded-md text-[10px] font-mono font-medium bg-slate-100 text-label-slate-500 border border-slate-200/80 shrink-0 tabular-nums">
                                +{m.capabilities.length - 2}
                              </span>
                            )}
                          </div>
                        )}
                      </td>

                      <td className="py-2.5 px-2.5 whitespace-nowrap">
                        {m.status === 'available' ? (
                          m.isVerified || !m.isChat ? (
                            <span className="inline-flex items-center gap-1.5 text-[11px] text-label-emerald-600 font-medium whitespace-nowrap">
                              <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shadow-xs shadow-emerald-500/50 shrink-0"></span>
                              {t('models.status_available')}
                            </span>
                          ) : (
                            <span
                              title={t('models.tip_untested_status')}
                              className="inline-flex items-center gap-1.5 text-[11px] text-label-slate-500 font-medium whitespace-nowrap"
                            >
                              <span className="w-1.5 h-1.5 rounded-full bg-sky-400 shrink-0"></span>
                              {t('providers.status_untested')}
                            </span>
                          )
                        ) : m.offlineReason === 'probe_failed' ? (
                          <span
                            title={m.offlineError || t('models.status_probe_failed')}
                            className="inline-flex items-center gap-1.5 text-[11px] text-label-rose-600 font-medium whitespace-nowrap"
                          >
                            <span className="w-1.5 h-1.5 rounded-full bg-rose-500 shrink-0"></span>
                            {t('models.status_probe_failed')}
                          </span>
                        ) : m.offlineReason === 'provider_disabled' ? (
                          <span className="inline-flex items-center gap-1.5 text-[11px] text-label-slate-400 font-medium whitespace-nowrap">
                            <span className="w-1.5 h-1.5 rounded-full bg-slate-300 shrink-0"></span>
                            {t('models.status_provider_disabled')}
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1.5 text-[11px] text-label-slate-400 font-medium whitespace-nowrap">
                            <span className="w-1.5 h-1.5 rounded-full bg-slate-300 shrink-0"></span>
                            {t('models.status_offline')}
                          </span>
                        )}
                      </td>

                      <td className="py-2.5 px-4 text-right relative whitespace-nowrap">
                        {(() => {
                          const isMediaModality = m.modality === 'image' || m.modality === 'tts' || m.modality === 'transcribe' || m.modality === 'music' || m.modality === 'video'
                          const actionsDisabled = m.status !== 'available' || !m.isChat
                          const playDisabled = m.status !== 'available' || (!m.isChat && !isMediaModality)
                          const playApiTab = m.modality === 'image' ? 'image' : m.modality === 'video' ? 'video' : (m.modality === 'tts' || m.modality === 'transcribe' || m.modality === 'music') ? 'audio' : 'chat'
                          const disabledTip =
                            m.status !== 'available'
                              ? t('models.tip_action_unavailable')
                              : t('models.tip_action_non_chat')
                          return (
                            <div className="flex items-center justify-end gap-1.5 whitespace-nowrap">
                              {m.id === defaultModel ? (
                                <span className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-purple-50 text-label-purple-700 text-[11px] font-semibold border border-purple-200/80 shadow-2xs whitespace-nowrap">
                                  <Check className="w-3 h-3 text-label-purple-600 shrink-0" />
                                  <span>{t('models.is_default')}</span>
                                </span>
                              ) : (
                                <button
                                  type="button"
                                  disabled={actionsDisabled}
                                  onClick={() => !actionsDisabled && handleSetDefaultModel(m.id)}
                                  title={actionsDisabled ? disabledTip : t('models.set_as_default_tooltip')}
                                  className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border text-[11px] font-medium transition-all shadow-2xs whitespace-nowrap ${actionsDisabled
                                    ? 'border-slate-200/70 bg-slate-50 text-label-slate-400 opacity-50 cursor-not-allowed'
                                    : 'border-slate-200 hover:border-purple-300 bg-panel hover:bg-purple-50 text-label-slate-700 hover:text-label-purple-700 active:scale-95 cursor-pointer'
                                    }`}
                                >
                                  <Sparkles className={`w-3 h-3 shrink-0 ${actionsDisabled ? 'text-label-slate-400' : 'text-label-purple-500'}`} />
                                  <span>{t('models.set_default')}</span>
                                </button>
                              )}

                              <button
                                type="button"
                                disabled={playDisabled}
                                onClick={() => {
                                  if (playDisabled) return
                                  if (isMediaModality && onNavigateTab) {
                                    onNavigateTab('playground', { model: m.id, apiTab: playApiTab })
                                  } else {
                                    onNavigateToPlayground?.(m.id)
                                  }
                                }}
                                title={playDisabled ? disabledTip : t('models.test_in_playground')}
                                aria-label={t('models.test_in_playground')}
                                className={`p-1.5 rounded-lg border transition-all shadow-xs group ${playDisabled
                                  ? 'border-slate-200/70 bg-slate-50 text-label-slate-300 opacity-50 cursor-not-allowed'
                                  : 'border-slate-200 hover:bg-violet-50 hover:border-violet-300 text-label-slate-600 hover:text-label-violet-600 cursor-pointer'
                                  }`}
                              >
                                <Play className={`w-3.5 h-3.5 ${playDisabled ? 'text-label-slate-400 fill-slate-400' : 'text-label-slate-500 fill-slate-500 group-hover:text-label-violet-600 group-hover:fill-violet-600'}`} />
                              </button>

                              <button
                                ref={(el) => {
                                  menuTriggerRefs.current[m.id] = el
                                }}
                                type="button"
                                aria-label={t('models.th_actions')}
                                onClick={(e) => {
                                  e.stopPropagation()
                                  setOpenMenuId(openMenuId === m.id ? null : m.id)
                                }}
                                className={`p-1.5 rounded-lg transition-all cursor-pointer ${openMenuId === m.id
                                  ? 'bg-violet-100 text-label-violet-700'
                                  : 'text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100'
                                  }`}
                              >
                                <MoreHorizontal className="w-4 h-4" />
                              </button>
                            </div>
                          )
                        })()}
                      </td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Render action menu in a portal so overflow-hidden table containers do not clip it. */}
      {openMenuId &&
        activeMenuModel &&
        createPortal(
          <div
            ref={menuRef}
            style={{
              position: 'fixed',
              top: menuPos.top,
              bottom: menuPos.bottom,
              right: menuPos.right,
            }}
            onClick={(e) => e.stopPropagation()}
            className="w-48 bg-panel rounded-xl shadow-xl border border-slate-200/80 py-1 z-[80] text-xs text-label-slate-700 animate-in fade-in duration-100 divide-y divide-slate-100"
          >
            <div className="py-1">
              {activeMenuModel.id !== defaultModel && activeMenuModel.status === 'available' && activeMenuModel.isChat && (
                <button
                  type="button"
                  onClick={() => {
                    handleSetDefaultModel(activeMenuModel.id)
                    setOpenMenuId(null)
                  }}
                  className="w-full flex items-center gap-2 px-3 py-2 text-left hover:bg-purple-50 hover:text-label-purple-700 font-medium transition-colors cursor-pointer"
                >
                  <Sparkles className="w-3.5 h-3.5 text-label-purple-500" />
                  <span>{t('models.set_default')}</span>
                </button>
              )}
              {activeMenuModel.status === 'available' &&
                (activeMenuModel.isChat ||
                  activeMenuModel.modality === 'image' ||
                  activeMenuModel.modality === 'tts' ||
                  activeMenuModel.modality === 'transcribe' ||
                  activeMenuModel.modality === 'music' ||
                  activeMenuModel.modality === 'video' ||
                  activeMenuModel.modality === 'embedding' ||
                  activeMenuModel.modality === 'decision') && (
                  <button
                    type="button"
                    onClick={() => {
                      const target = activeMenuModel
                      setOpenMenuId(null)
                      if (!target.isChat && onNavigateTab) {
                        const apiTab =
                          target.modality === 'image'
                            ? 'image'
                            : target.modality === 'video'
                              ? 'video'
                              : target.modality === 'embedding'
                                ? 'embedding'
                                : target.modality === 'decision'
                                  ? 'decision'
                                  : 'audio'
                        onNavigateTab('playground', { model: target.id, apiTab })
                      } else {
                        onNavigateToPlayground?.(target.id)
                      }
                    }}
                    className="w-full flex items-center gap-2 px-3 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                  >
                    <Play className="w-3.5 h-3.5 text-label-violet-500 fill-violet-500" />
                    <span>{t('models.test_in_playground')}</span>
                  </button>
                )}
              <button
                type="button"
                onClick={async () => {
                  const ok = await copyToClipboard(activeMenuModel.id)
                  if (ok) {
                    setCopiedId(activeMenuModel.id)
                    setTimeout(() => setCopiedId(null), 2000)
                    showToast(t('models.copied_name', { name: activeMenuModel.id }), 'success')
                  } else {
                    showToast(t('common.copy_failed'), 'error')
                  }
                  setOpenMenuId(null)
                }}
                className="w-full flex items-center gap-2 px-3 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
              >
                {copiedId === activeMenuModel.id ? (
                  <Check className="w-3.5 h-3.5 text-label-emerald-500" />
                ) : (
                  <Copy className="w-3.5 h-3.5 text-label-slate-400" />
                )}
                <span>{copiedId === activeMenuModel.id ? t('common.copied') : t('models.copy_name')}</span>
              </button>
            </div>
            <div className="py-1">
              <button
                type="button"
                onClick={async () => {
                  const baseOrigin =
                    window.location?.origin && window.location.origin.startsWith('http')
                      ? window.location.origin
                      : `http://127.0.0.1:${gatewayConfig?.port || '8399'}`
                  const curlCmd = buildMultimodalCurl({
                    baseOrigin,
                    model: activeMenuModel.id,
                    modality: activeMenuModel.modality,
                    hasApiKey: Boolean(gatewayConfig?.api_key),
                  })
                  const ok = await copyToClipboard(curlCmd)
                  showToast(ok ? t('models.copied_curl') : t('common.copy_failed'), ok ? 'info' : 'error')
                  setOpenMenuId(null)
                }}
                className="w-full flex items-center gap-2 px-3 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
              >
                <Terminal className="w-3.5 h-3.5 text-label-slate-400" />
                <span>{t('models.copy_curl')}</span>
              </button>
              {activeMenuModel.providers[0] && (
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuId(null)
                    if (onNavigateToProvider) {
                      onNavigateToProvider(activeMenuModel.providers[0].id)
                    } else if (onNavigateTab) {
                      onNavigateTab('providers', { selectedId: activeMenuModel.providers[0].id })
                    }
                  }}
                  className="w-full flex items-center gap-2 px-3 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
                >
                  <SlidersHorizontal className="w-3.5 h-3.5 text-label-slate-400" />
                  <span>{t('models.manage_upstream')} ({activeMenuModel.providers[0].name})</span>
                </button>
              )}
            </div>
          </div>,
          document.body
        )}
    </div>
  )
}
