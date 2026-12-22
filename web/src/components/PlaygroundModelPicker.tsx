import React, { useEffect, useMemo, useRef, useState } from 'react'
import { Check, ChevronDown, Cpu, Search, Sparkles, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { getProviderIcon } from './ProviderIcons'
import { getProviderDisplayName, matchesProviderQuery } from '../utils/providerDisplay'

export interface PlaygroundModelOption {
  id: string
  providers: string[]
  status?: 'available' | 'offline'
  latency_ms?: number
  modality?: string
  modalities?: string[]
  isRoute?: boolean
  isAuto?: boolean
}

interface PlaygroundModelPickerProps {
  modelsList: PlaygroundModelOption[]
  providerOptions: string[]
  providerLabels: Record<string, string>
  catalogLoaded?: boolean
  model: string
  selectedProvider: string
  onChangeModel: (modelId: string) => void
  onChangeProvider: (provider: string) => void
  /** Initial provider filter chip (e.g. when navigated from Providers page). */
  initialFilterProvider?: string
  /** Optional key that resets local filter/search state when changed (e.g. switching modality). */
  resetKey?: string
  /** Optional message when the list has zero matching models. */
  emptyMessage?: string
  /** Optional content rendered right below the model list (e.g. supported providers hint). */
  extraAfterList?: React.ReactNode
}

export const PlaygroundModelPicker: React.FC<PlaygroundModelPickerProps> = ({
  modelsList,
  providerOptions,
  providerLabels,
  catalogLoaded = true,
  model,
  selectedProvider,
  onChangeModel,
  onChangeProvider,
  initialFilterProvider = 'all',
  resetKey,
  emptyMessage,
  extraAfterList,
}) => {
  const { t } = useTranslation()
  const [filterProvider, setFilterProvider] = useState<string>(initialFilterProvider || 'all')
  const [filterStatus, setFilterStatus] = useState<'available' | 'all' | 'offline'>('available')
  const [modelSearch, setModelSearch] = useState<string>('')
  const [providerPickerOpen, setProviderPickerOpen] = useState(false)
  const [providerPickerQuery, setProviderPickerQuery] = useState('')
  const providerPickerRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    setFilterProvider(initialFilterProvider || 'all')
  }, [initialFilterProvider])

  useEffect(() => {
    if (resetKey === undefined) return
    setFilterProvider(initialFilterProvider || 'all')
    setModelSearch('')
    setProviderPickerOpen(false)
    setProviderPickerQuery('')
    // Stay on 'available' until catalog actually loads; only switch to 'all' when loaded & zero available.
    if (!catalogLoaded || modelsList.length === 0) {
      setFilterStatus('available')
      return
    }
    const hasAvail = modelsList.some((m) => (m.status || 'available') === 'available')
    const targetObj = modelsList.find((m) => m.id === model)
    setFilterStatus(hasAvail && targetObj?.status !== 'offline' ? 'available' : 'all')
  }, [resetKey])

  // Once the catalog finishes loading on a fresh mount, keep 'available' whenever available models exist
  // (unless the pre-selected model is explicitly offline).
  const settledLoadRef = useRef(false)
  useEffect(() => {
    if (!catalogLoaded || modelsList.length === 0) {
      settledLoadRef.current = false
      return
    }
    if (settledLoadRef.current) return
    settledLoadRef.current = true
    const hasAvail = modelsList.some((m) => (m.status || 'available') === 'available')
    const targetObj = modelsList.find((m) => m.id === model)
    if (hasAvail && targetObj?.status !== 'offline') {
      setFilterStatus('available')
    } else {
      setFilterStatus('all')
    }
  }, [catalogLoaded, modelsList, model])

  useEffect(() => {
    if (!providerPickerOpen) return
    const handlePointerDown = (e: MouseEvent) => {
      if (providerPickerRef.current && !providerPickerRef.current.contains(e.target as Node)) {
        setProviderPickerOpen(false)
      }
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setProviderPickerOpen(false)
    }
    document.addEventListener('mousedown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('mousedown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [providerPickerOpen])

  const statusCounts = useMemo(() => {
    const available = modelsList.filter((m) => (m.status || 'available') === 'available').length
    const offline = modelsList.filter((m) => m.status === 'offline').length
    return { available, all: modelsList.length, offline }
  }, [modelsList])

  const statusFilteredModels = useMemo(() => {
    return modelsList.filter((m) => filterStatus === 'all' || (m.status || 'available') === filterStatus)
  }, [modelsList, filterStatus])

  const providerCounts = useMemo(() => {
    const map: Record<string, number> = {}
    statusFilteredModels.forEach((m) => {
      if (m.isRoute) return
      m.providers.forEach((p) => {
        if (p && p !== 'auto') {
          map[p] = (map[p] || 0) + 1
        }
      })
    })
    return map
  }, [statusFilteredModels])

  const allProviderNames = useMemo(() => {
    return Array.from(new Set([...providerOptions, ...Object.keys(providerCounts)]))
  }, [providerOptions, providerCounts])

  const currentModelObj = useMemo(() => {
    return modelsList.find((m) => m.id === model)
  }, [modelsList, model])

  const currentProviders = useMemo(() => {
    return currentModelObj?.providers?.length ? currentModelObj.providers : ['auto']
  }, [currentModelObj])

  useEffect(() => {
    if (selectedProvider !== 'auto' && (currentModelObj?.isRoute || !currentProviders.includes(selectedProvider))) {
      if (model && model !== 'auto' && currentModelObj) {
        onChangeProvider(
          filterProvider !== 'all' && !currentModelObj.isRoute && currentProviders.includes(filterProvider)
            ? filterProvider
            : 'auto'
        )
      }
    }
  }, [model, currentModelObj, currentProviders, selectedProvider, filterProvider, onChangeProvider])

  const formatProv = (provName: string) => getProviderDisplayName(providerLabels, provName)

  const matchesQuery = (provName: string, q: string): boolean =>
    matchesProviderQuery(providerLabels, provName, q)

  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase()
    const scopedToChannel = filterProvider !== 'all'
    return statusFilteredModels.filter((m) => {
      if (scopedToChannel && m.isRoute) return false
      const matchProv = !scopedToChannel || m.providers.includes(filterProvider)
      if (!matchProv) return false
      if (!q) return true
      const matchModelName = m.id.toLowerCase().includes(q)
      const matchChannelName = !m.isRoute && m.providers.some((p) => matchesQuery(p, q))
      return matchModelName || matchChannelName
    })
  }, [statusFilteredModels, modelSearch, filterProvider, providerLabels])

  const handleSelectFilterProvider = (nextProvider: string) => {
    setFilterProvider(nextProvider)
    setProviderPickerOpen(false)
    if (nextProvider === 'all') {
      onChangeProvider('auto')
      return
    }
    onChangeProvider(nextProvider)
    const curValid = currentModelObj && !currentModelObj.isRoute && currentModelObj.providers.includes(nextProvider)
    if (!curValid) {
      const nextModel =
        statusFilteredModels.find((m) => !m.isRoute && m.providers.includes(nextProvider)) ||
        modelsList.find((m) => !m.isRoute && m.providers.includes(nextProvider))
      if (nextModel) {
        onChangeModel(nextModel.id)
      }
    }
  }

  const handleSelectModelItem = (m: PlaygroundModelOption) => {
    onChangeModel(m.id)
    if (m.isRoute) {
      onChangeProvider('auto')
      return
    }
    if (filterProvider !== 'all') {
      onChangeProvider(filterProvider)
      return
    }
    const q = modelSearch.trim().toLowerCase()
    if (q && !m.id.toLowerCase().includes(q)) {
      const matchedProvs = m.providers.filter((p) => matchesQuery(p, q))
      if (matchedProvs.length > 0) {
        if (!matchedProvs.includes(selectedProvider)) {
          onChangeProvider(matchedProvs[0])
        }
        return
      }
    }
    if (selectedProvider !== 'auto' && !m.providers.includes(selectedProvider)) {
      onChangeProvider('auto')
    }
  }

  const routeLabel =
    model === 'auto' || currentModelObj?.isAuto
      ? t('playground.auto_routing')
      : currentModelObj?.isRoute
        ? `${t('playground.route_prefix')}: ${model}`
        : currentProviders.length > 1
          ? selectedProvider === 'auto'
            ? t('playground.auto_routing')
            : `${t('playground.direct')}: ${formatProv(selectedProvider)}`
          : `${t('playground.provider')}: ${formatProv(selectedProvider === 'auto' ? currentProviders[0] : selectedProvider)}`

  const MAX_INLINE_PROVIDERS = 4
  const activeProviderList = allProviderNames.filter(
    (p) => (providerCounts[p] || 0) > 0 || filterProvider === p
  )
  const hasOverflow = activeProviderList.length > MAX_INLINE_PROVIDERS + 1
  const visibleLimit = hasOverflow ? MAX_INLINE_PROVIDERS : activeProviderList.length
  const topProviders = activeProviderList.slice(0, visibleLimit)
  const selectedExtra =
    filterProvider !== 'all' && !topProviders.includes(filterProvider)
      ? activeProviderList.find((p) => p === filterProvider) || null
      : null
  const inlineProviders = selectedExtra
    ? [selectedExtra, ...topProviders.slice(0, Math.max(0, visibleLimit - 1))]
    : topProviders
  const overflowCount = activeProviderList.filter((p) => !inlineProviders.includes(p)).length
  const pq = providerPickerQuery.trim().toLowerCase()
  const matchedProviders = activeProviderList.filter((p) => !pq || matchesQuery(p, pq))
  const allCountableCount = statusFilteredModels.length

  const showTargetChannelBar = (() => {
    if (filterProvider !== 'all' || currentModelObj?.isRoute || currentProviders.length <= 1) {
      return null
    }
    const q = modelSearch.trim().toLowerCase()
    const isChannelSearchMatch =
      q !== '' &&
      Boolean(currentModelObj) &&
      !currentModelObj!.id.toLowerCase().includes(q)
    const matchedSearchProviders = isChannelSearchMatch
      ? currentProviders.filter((p) => matchesQuery(p, q))
      : []
    const channelScoped = isChannelSearchMatch && matchedSearchProviders.length > 0
    const displayProviders = channelScoped ? matchedSearchProviders : currentProviders
    if (channelScoped && displayProviders.length <= 1) {
      return null
    }
    return (
      <div className="flex flex-col gap-1.5 text-[11px] bg-slate-50/80 p-2.5 rounded-xl border border-slate-200/60 mt-2">
        <span className="text-label-slate-500 font-medium">{t('playground.lbl_target_channel')}</span>
        <div className="flex flex-wrap items-center gap-1 font-mono">
          {!channelScoped && (
            <button
              type="button"
              onClick={() => onChangeProvider('auto')}
              className={`px-2 py-1 rounded-lg transition-all cursor-pointer text-[11px] whitespace-nowrap ${
                selectedProvider === 'auto'
                  ? 'bg-violet-600 text-white font-semibold shadow-2xs'
                  : 'bg-panel text-label-slate-600 hover:text-label-slate-900 border border-slate-200/80'
              }`}
              title={t('playground.tip_auto_failover')}
            >
              {t('playground.auto_routing')}
            </button>
          )}
          {displayProviders.map((p) => {
            const label = formatProv(p)
            return (
              <button
                key={p}
                type="button"
                onClick={() => onChangeProvider(p)}
                className={`px-2 py-1 rounded-lg transition-all cursor-pointer text-[11px] whitespace-nowrap max-w-[170px] truncate ${
                  selectedProvider === p
                    ? 'bg-violet-600 text-white font-semibold shadow-2xs'
                    : 'bg-panel text-label-slate-600 hover:text-label-slate-900 border border-slate-200/80'
                }`}
                title={t('playground.tip_force_provider', { name: label })}
              >
                {label}
              </button>
            )
          })}
        </div>
      </div>
    )
  })()

  return (
    <div>
      <div className="flex items-center justify-between gap-2 text-xs mb-1.5">
        <span className="font-bold text-label-slate-800 text-xs flex items-center gap-1.5 whitespace-nowrap shrink-0">
          <Cpu className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
          <span>{t('playground.select_model_title')}</span>
        </span>
        <span
          title={routeLabel}
          className="text-[11px] text-label-violet-700 bg-violet-50 border border-violet-100 px-2 py-0.5 rounded-md font-mono font-medium truncate min-w-0"
        >
          {routeLabel}
        </span>
      </div>

      <div className="flex items-center gap-1 bg-slate-100/90 p-0.5 rounded-xl border border-slate-200/60 mb-2">
        <button
          type="button"
          onClick={() => setFilterStatus('available')}
          className={`flex-1 flex items-center justify-center gap-1.5 py-1 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
            filterStatus === 'available'
              ? 'bg-panel text-label-emerald-700 shadow-2xs font-semibold'
              : 'text-label-slate-500 hover:text-label-slate-700'
          }`}
        >
          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
          <span>{t('models.tab_available')} ({statusCounts.available})</span>
        </button>
        <button
          type="button"
          onClick={() => setFilterStatus('all')}
          className={`flex-1 py-1 rounded-lg text-[11px] font-medium transition-all cursor-pointer text-center ${
            filterStatus === 'all'
              ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
              : 'text-label-slate-500 hover:text-label-slate-700'
          }`}
        >
          <span>{t('models.tab_all')} ({statusCounts.all})</span>
        </button>
        <button
          type="button"
          onClick={() => setFilterStatus('offline')}
          className={`flex-1 flex items-center justify-center gap-1.5 py-1 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
            filterStatus === 'offline'
              ? 'bg-panel text-label-rose-700 shadow-2xs font-semibold'
              : 'text-label-slate-500 hover:text-label-slate-700'
          }`}
        >
          <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
          <span>{t('models.tab_disabled')} ({statusCounts.offline})</span>
        </button>
      </div>

      <div ref={providerPickerRef} className="relative mb-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => handleSelectFilterProvider('all')}
            className={`inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap transition-all cursor-pointer ${
              filterProvider === 'all'
                ? 'bg-violet-600 text-white shadow-2xs font-semibold'
                : 'bg-slate-100/90 text-label-slate-600 hover:bg-slate-200/75 hover:text-label-slate-800 border border-slate-200/70'
            }`}
          >
            <span>{t('models.tab_all_providers')}</span>
            <span
              className={`text-[10px] font-mono px-1 rounded-full ${
                filterProvider === 'all' ? 'bg-white/20 text-white' : 'bg-panel/80 text-label-slate-500'
              }`}
            >
              {allCountableCount}
            </span>
          </button>

          {inlineProviders.map((p) => {
            const isSel = filterProvider === p
            const count = providerCounts[p] || 0
            const label = formatProv(p)
            return (
              <button
                key={p}
                type="button"
                onClick={() => handleSelectFilterProvider(isSel ? 'all' : p)}
                title={t('models.tip_status_count', { name: label, count })}
                className={`inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap transition-all cursor-pointer ${
                  isSel
                    ? 'bg-violet-600 text-white shadow-2xs font-semibold'
                    : 'bg-slate-100/90 text-label-slate-600 hover:bg-slate-200/75 hover:text-label-slate-800 border border-slate-200/70'
                }`}
              >
                <span className="shrink-0">{getProviderIcon(p, 'w-3.5 h-3.5')}</span>
                <span className="max-w-[160px] truncate">{label}</span>
                <span
                  className={`text-[10px] font-mono px-1 rounded-full shrink-0 ${
                    isSel ? 'bg-white/20 text-white' : 'bg-panel/80 text-label-slate-500'
                  }`}
                >
                  {count}
                </span>
                {isSel && selectedExtra === p && <X className="w-3 h-3 shrink-0 opacity-85" />}
              </button>
            )
          })}

          {overflowCount > 0 && (
            <button
              type="button"
              onClick={() => {
                setProviderPickerOpen((v) => !v)
                setProviderPickerQuery('')
              }}
              className={`inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap transition-all cursor-pointer border ${
                providerPickerOpen
                  ? 'bg-violet-50 text-label-violet-700 border-violet-200'
                  : 'bg-panel text-label-slate-600 hover:bg-slate-100 hover:text-label-slate-800 border-slate-200/80'
              }`}
            >
              <span>
                {t('playground.more_providers')} (+{overflowCount})
              </span>
              <ChevronDown
                className={`w-3 h-3 text-label-slate-400 transition-transform ${
                  providerPickerOpen ? 'rotate-180' : ''
                }`}
              />
            </button>
          )}
        </div>

        {providerPickerOpen && overflowCount > 0 && (
          <div className="absolute left-0 right-0 mt-1.5 bg-panel rounded-xl shadow-xl border border-slate-200/80 p-2 z-30 animate-in fade-in duration-100">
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
            <div className="max-h-56 overflow-y-auto divide-y divide-slate-50">
              {!pq && (
                <button
                  type="button"
                  onClick={() => handleSelectFilterProvider('all')}
                  className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg text-xs text-left transition-colors cursor-pointer ${
                    filterProvider === 'all'
                      ? 'bg-violet-50 text-label-violet-700 font-semibold'
                      : 'text-label-slate-700 hover:bg-slate-50'
                  }`}
                >
                  <span>{t('models.tab_all_providers')}</span>
                  <span className="flex items-center gap-1.5 shrink-0">
                    <span className="text-[10px] font-mono px-1.5 py-0.2 rounded-full bg-slate-100 text-label-slate-500">
                      {allCountableCount}
                    </span>
                    {filterProvider === 'all' && <Check className="w-3.5 h-3.5 text-label-violet-600" />}
                  </span>
                </button>
              )}
              {matchedProviders.length === 0 ? (
                <div className="py-4 text-center text-[11px] text-label-slate-400">
                  {t('models.no_matching_providers')}
                </div>
              ) : (
                matchedProviders.map((p) => {
                  const isSel = filterProvider === p
                  const count = providerCounts[p] || 0
                  const label = formatProv(p)
                  return (
                    <button
                      key={p}
                      type="button"
                      onClick={() => handleSelectFilterProvider(p)}
                      title={label}
                      className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg text-xs text-left transition-colors cursor-pointer ${
                        isSel
                          ? 'bg-violet-50 text-label-violet-700 font-semibold'
                          : 'text-label-slate-700 hover:bg-slate-50'
                      }`}
                    >
                      <span className="flex items-center gap-2 min-w-0">
                        <span className="shrink-0">{getProviderIcon(p)}</span>
                        <span className="truncate">{label}</span>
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

      <div className="space-y-2">
        <div className="relative">
          <Search className="w-3.5 h-3.5 absolute left-3 top-1/2 -translate-y-1/2 text-label-slate-400" />
          <input
            type="text"
            data-search-input="true"
            placeholder={t('playground.search_model_placeholder')}
            value={modelSearch}
            onChange={(e) => setModelSearch(e.target.value)}
            className="w-full pl-8 pr-8 py-1.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-1 focus:ring-violet-500 focus:bg-panel transition-all shadow-2xs"
          />
          {modelSearch && (
            <button
              type="button"
              onClick={() => setModelSearch('')}
              className="absolute right-2.5 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-600 p-0.5 rounded cursor-pointer"
              title={t('common.clear_search')}
            >
              <X className="w-3.5 h-3.5" />
            </button>
          )}
        </div>

        <div className="border border-slate-200/80 rounded-xl overflow-hidden bg-slate-50/30">
          <div className="max-h-56 overflow-y-auto divide-y divide-slate-100 p-1 space-y-1 font-mono">
            {filteredModels.length === 0 ? (
              <div className="py-6 px-3 text-center text-xs text-label-slate-400 font-sans">
                {!catalogLoaded
                  ? t('common.loading')
                  : emptyMessage
                  ? emptyMessage
                  : providerOptions.length === 0 && modelsList.length === 0
                  ? t('models.empty_no_providers')
                  : modelsList.length === 0
                  ? t('models.empty_no_models')
                  : t('playground.no_matching_models')}
              </div>
            ) : (
              filteredModels.map((m) => {
                const isSelected = model === m.id
                return (
                  <button
                    key={m.id}
                    type="button"
                    onClick={() => handleSelectModelItem(m)}
                    className={`w-full flex items-center justify-between p-2 rounded-lg text-left transition-all cursor-pointer ${
                      isSelected
                        ? 'bg-violet-100/90 border border-violet-300 text-label-violet-950 font-bold shadow-2xs'
                        : 'bg-panel hover:bg-slate-100/80 text-label-slate-800 border border-transparent'
                    }`}
                  >
                    <div className="flex items-center gap-2 min-w-0 flex-1 pr-2">
                      {m.isRoute ? (
                        <Sparkles className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      ) : (
                        <div className="flex items-center gap-1 shrink-0">
                          {m.providers.slice(0, 2).map((p) => (
                            <span key={p} title={formatProv(p)}>
                              {getProviderIcon(p)}
                            </span>
                          ))}
                          {m.providers.length > 2 && (
                            <span className="text-[10px] font-mono text-label-slate-400">
                              +{m.providers.length - 2}
                            </span>
                          )}
                        </div>
                      )}
                      <span className="text-xs truncate min-w-0">{m.id}</span>
                    </div>

                    <div className="flex items-center gap-2 shrink-0 font-sans">
                      {m.isRoute && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-violet-50 text-label-violet-700 border border-violet-200/70 font-medium">
                          {t('nav.short_routes')}
                        </span>
                      )}
                      {m.latency_ms && m.latency_ms > 0 ? (
                        <span
                          className={`text-[10px] font-mono px-1.5 py-0.2 rounded-md ${
                            m.latency_ms < 1000
                              ? 'bg-emerald-50 text-label-emerald-700'
                              : 'bg-amber-50 text-label-amber-700'
                          }`}
                        >
                          {m.latency_ms >= 1000 ? `${(m.latency_ms / 1000).toFixed(1)}s` : `${m.latency_ms}ms`}
                        </span>
                      ) : null}
                      {isSelected && <Check className="w-3.5 h-3.5 text-label-violet-600" />}
                    </div>
                  </button>
                )
              })
            )}
          </div>
        </div>
      </div>

      {showTargetChannelBar}
      {extraAfterList}
    </div>
  )
}
