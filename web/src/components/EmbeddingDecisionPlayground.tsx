import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  Check,
  ChevronDown,
  Code2,
  Copy,
  Loader2,
  Plus,
  Send,
  Sparkles,
  Trash2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { getModelCategoryInfo } from './ProviderModelSelector'
import { PlaygroundModelOption, PlaygroundModelPicker } from './PlaygroundModelPicker'
import { copyToClipboard } from '../utils/clipboard'
import { formatElapsedMs } from '../utils/latency'
import { buildMultimodalCurl } from '../utils/multimodalCurl'
import { getProviderDisplayName } from '../utils/providerDisplay'

export type StructuredTabMode = 'embedding' | 'decision'

interface EmbeddingDecisionPlaygroundProps {
  mode: StructuredTabMode
  modelsList: PlaygroundModelOption[]
  providerOptions: string[]
  providerLabels: Record<string, string>
  catalogLoaded?: boolean
  initialModel?: string
  initialFilterProvider?: string
  hasApiKey?: boolean
  onNavigateTab?: (tab: string, extra?: any) => void
}

interface DraftDecisionQuestion {
  uid: string
  name: string
  type: 'noul' | 'choice' | 'score'
  instructions: string
  choicesText: string
  rubricText: string
}

let qUidSeq = 1
const nextQUid = () => `dq_${Date.now()}_${qUidSeq++}`

function isDualDecisionChatModel(id: string): boolean {
  const lm = id.toLowerCase().trim()
  return lm === 'gpt-6-luna' || lm.endsWith('/gpt-6-luna') || lm.startsWith('gpt-6-luna-20')
}

function computeCosineSimilarity(a: number[], b: number[]): number | null {
  if (!a.length || a.length !== b.length) return null
  let dot = 0
  let normA = 0
  let normB = 0
  for (let i = 0; i < a.length; i++) {
    dot += a[i] * b[i]
    normA += a[i] * a[i]
    normB += b[i] * b[i]
  }
  const denom = Math.sqrt(normA) * Math.sqrt(normB)
  if (denom === 0) return null
  return Math.max(-1, Math.min(1, dot / denom))
}

function computeL2Norm(a: number[]): number {
  let sum = 0
  for (let i = 0; i < a.length; i++) sum += a[i] * a[i]
  return Math.sqrt(sum)
}

export const EmbeddingDecisionPlayground: React.FC<EmbeddingDecisionPlaygroundProps> = ({
  mode,
  modelsList,
  providerOptions,
  providerLabels,
  catalogLoaded = true,
  initialModel,
  initialFilterProvider,
  hasApiKey = false,
  onNavigateTab,
}) => {
  const { t } = useTranslation()
  const formatProv = (name?: string) => getProviderDisplayName(providerLabels, name)

  const filteredModels = useMemo(() => {
    const realMatches = modelsList.filter((m) => {
      if (m.isAuto) return false
      if (m.isRoute) {
        if (m.modalities && m.modalities.length > 0) return m.modalities.includes(mode)
        if (m.modality) return m.modality === mode
        return false
      }
      const mod = m.modality || getModelCategoryInfo(m.id).type
      if (mod === mode) return true
      if (mode === 'decision' && isDualDecisionChatModel(m.id)) return true
      return false
    })

    const availProvs = Array.from(
      new Set(
        realMatches
          .filter((m) => m.status === 'available')
          .flatMap((m) => m.providers)
          .filter((p) => p && p !== 'auto')
      )
    )
    const autoOption: PlaygroundModelOption = {
      id: 'auto',
      providers: availProvs.length > 0 ? availProvs : ['auto'],
      status: availProvs.length > 0 ? 'available' : 'offline',
      modality: mode,
      isRoute: true,
      isAuto: true,
    }
    return [autoOption, ...realMatches]
  }, [modelsList, mode])

  const [selectedModel, setSelectedModel] = useState<string>(initialModel || 'auto')
  const [selectedProvider, setSelectedProvider] = useState<string>('auto')
  const [paramsExpanded, setParamsExpanded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copiedKey, setCopiedKey] = useState('')
  const [showRawJSON, setShowRawJSON] = useState(false)
  const [rawJSON, setRawJSON] = useState('')
  const [metaInfo, setMetaInfo] = useState<{ provider: string; latency: string; tokens: string }>({
    provider: 'auto',
    latency: '-',
    tokens: '-',
  })
  const abortRef = useRef<AbortController | null>(null)

  // Embedding state
  const [embTextA, setEmbTextA] = useState('task: search result | query: How does OpenLapwing route local coding agents?')
  const [embCompareEnabled, setEmbCompareEnabled] = useState(true)
  const [embTextB, setEmbTextB] = useState('title: OpenLapwing Architecture | text: OpenLapwing proxies and load-balances local AI coding agents across multiple upstream providers.')
  const [embDimensions, setEmbDimensions] = useState<string>('')
  const [embEncodingFormat, setEmbEncodingFormat] = useState<'float' | 'base64'>('float')
  const [embResults, setEmbResults] = useState<Array<{ index: number; values?: number[]; base64?: string }>>([])

  // Decision state
  const [decInput, setDecInput] = useState(
    'Order #8821 ($240 Gold Tier): Audio cuts out on the left earcup of my new headphones. Fix it today or I will cancel my membership.'
  )
  const [decQuestions, setDecQuestions] = useState<DraftDecisionQuestion[]>([
    {
      uid: 'dq_default_1',
      name: 'is_hardware_defect',
      type: 'noul',
      instructions: 'Does the customer message describe a physical or hardware product defect?',
      choicesText: '',
      rubricText: '',
    },
    {
      uid: 'dq_default_2',
      name: 'next_action',
      type: 'choice',
      instructions: 'Select the best support resolution path for this order.',
      choicesText: 'replacement_shipment, instant_refund, troubleshooting, human_escalation',
      rubricText: '',
    },
    {
      uid: 'dq_default_3',
      name: 'churn_risk',
      type: 'score',
      instructions: 'How high is the customer churn risk if unresolved immediately?',
      choicesText: '',
      rubricText: 'No churn signal\nMild frustration\nThreatens to cancel',
    },
  ])
  const [decAnswers, setDecAnswers] = useState<Record<string, any> | null>(null)

  const appliedInitialRef = useRef<string>('')

  useEffect(() => {
    return () => {
      abortRef.current?.abort()
    }
  }, [])

  useEffect(() => {
    abortRef.current?.abort()
    setLoading(false)
    setError('')
    setShowRawJSON(false)
    setRawJSON('')
    appliedInitialRef.current = ''
  }, [mode, initialModel, initialFilterProvider])

  useEffect(() => {
    const initKey = `${mode}::${initialModel || ''}::${initialFilterProvider || ''}`
    if (appliedInitialRef.current === initKey) return
    if (!initialModel || initialModel === 'auto') {
      setSelectedModel('auto')
      setSelectedProvider('auto')
      appliedInitialRef.current = initKey
      return
    }
    const matched = filteredModels.find((m) => m.id === initialModel)
    if (!matched && !catalogLoaded) {
      // Wait until async model catalog finishes loading before falling back to auto.
      return
    }
    const nextModel = matched ? initialModel : 'auto'
    setSelectedModel(nextModel)
    if (
      initialFilterProvider &&
      initialFilterProvider !== 'all' &&
      nextModel !== 'auto' &&
      !matched?.isRoute &&
      (!matched || matched.providers.includes(initialFilterProvider))
    ) {
      setSelectedProvider(initialFilterProvider)
    } else {
      setSelectedProvider('auto')
    }
    appliedInitialRef.current = initKey
  }, [mode, initialModel, initialFilterProvider, filteredModels, catalogLoaded])

  const currentModelObj = useMemo(
    () => filteredModels.find((m) => m.id === selectedModel),
    [filteredModels, selectedModel]
  )

  useEffect(() => {
    const provs = currentModelObj?.providers || ['auto']
    setMetaInfo((prev) => ({
      ...prev,
      provider:
        selectedProvider === 'auto'
          ? provs.filter((p) => p !== 'auto').length > 0
            ? provs.map((p) => formatProv(p)).join(' / ')
            : 'auto'
          : formatProv(selectedProvider),
    }))
  }, [selectedModel, selectedProvider, currentModelObj, providerLabels])

  const triggerCopy = async (key: string, text: string) => {
    const ok = await copyToClipboard(text)
    if (ok) {
      setCopiedKey(key)
      setTimeout(() => setCopiedKey((cur) => (cur === key ? '' : cur)), 1800)
    }
  }

  const buildDecisionPayload = (): { payload: Record<string, unknown>; err?: string } => {
    if (!decInput.trim()) {
      return { payload: {}, err: t('multimodal.dec_err_input_required') }
    }
    if (decQuestions.length === 0) {
      return { payload: {}, err: t('multimodal.dec_err_question_required') }
    }
    const questionsObj: Record<string, unknown> = {}
    const seen = new Set<string>()
    for (let i = 0; i < decQuestions.length; i++) {
      const q = decQuestions[i]
      const key = q.name.trim() || `q_${i + 1}`
      if (seen.has(key)) {
        return { payload: {}, err: `${t('multimodal.dec_err_duplicate_key')}: ${key}` }
      }
      seen.add(key)
      if (!q.instructions.trim()) {
        return { payload: {}, err: `${key}: ${t('multimodal.dec_err_instructions_required')}` }
      }
      if (q.type === 'choice') {
        const opts = q.choicesText
          .split(/[,\n]/)
          .map((s) => s.trim())
          .filter(Boolean)
        if (opts.length < 2) {
          return { payload: {}, err: `${key}: ${t('multimodal.dec_err_min_choices')}` }
        }
        const criteria: Record<string, string> = {}
        opts.forEach((opt) => {
          const colonIdx = opt.indexOf(':')
          if (colonIdx > 0) {
            criteria[opt.slice(0, colonIdx).trim()] = opt.slice(colonIdx + 1).trim()
          } else {
            criteria[opt] = ''
          }
        })
        questionsObj[key] = {
          type: 'choice',
          instructions: q.instructions.trim(),
          criteria,
        }
      } else if (q.type === 'score') {
        const levels = q.rubricText
          .split('\n')
          .map((s) => s.trim())
          .filter(Boolean)
        if (levels.length < 2) {
          return { payload: {}, err: `${key}: ${t('multimodal.dec_err_min_levels')}` }
        }
        questionsObj[key] = {
          type: 'score',
          instructions: q.instructions.trim(),
          criteria: levels,
        }
      } else {
        questionsObj[key] = {
          type: 'noul',
          instructions: q.instructions.trim(),
        }
      }
    }
    return {
      payload: {
        model: selectedModel || 'auto',
        input: decInput.trim(),
        questions: questionsObj,
      },
    }
  }

  const handleCopyCurl = () => {
    const baseOrigin =
      window.location?.origin && window.location.origin.startsWith('http')
        ? window.location.origin
        : 'http://127.0.0.1:8399'
    const dimNum = embDimensions ? parseInt(embDimensions, 10) : 0
    const curl =
      mode === 'embedding'
        ? buildMultimodalCurl({
            baseOrigin,
            model: selectedModel || 'auto',
            modality: 'embedding',
            hasApiKey,
            targetProvider: selectedProvider,
            prompt: embTextA,
            secondText: embCompareEnabled ? embTextB : undefined,
            dimensions: dimNum > 0 ? dimNum : undefined,
            encodingFormat: embEncodingFormat,
          })
        : buildMultimodalCurl({
            baseOrigin,
            model: selectedModel || 'auto',
            modality: 'decision',
            hasApiKey,
            targetProvider: selectedProvider,
            decisionPayload: buildDecisionPayload().payload,
          })
    void triggerCopy('curl', curl)
  }

  const handleRunEmbedding = async () => {
    if (loading || !embTextA.trim()) return
    setLoading(true)
    setError('')
    setEmbResults([])
    setRawJSON('')
    const startTime = Date.now()
    const controller = new AbortController()
    abortRef.current = controller

    try {
      const inputs =
        embCompareEnabled && embTextB.trim()
          ? [embTextA.trim(), embTextB.trim()]
          : embTextA.trim()
      const body: Record<string, unknown> = {
        model: selectedModel || 'auto',
        input: inputs,
      }
      const dimNum = embDimensions ? parseInt(embDimensions, 10) : 0
      if (dimNum > 0) body.dimensions = dimNum
      if (embEncodingFormat === 'base64') body.encoding_format = 'base64'

      const headers: Record<string, string> = { 'Content-Type': 'application/json' }
      if (selectedProvider !== 'auto' && !currentModelObj?.isRoute) {
        headers['X-Target-Provider'] = selectedProvider
      }

      const res = await fetch('/api/playground/embeddings', {
        method: 'POST',
        headers,
        body: JSON.stringify(body),
        signal: controller.signal,
      })
      const text = await res.text()
      const dur = formatElapsedMs(Date.now() - startTime)
      const upProv = res.headers.get('X-Gateway-Upstream') || res.headers.get('X-Provider') || ''
      const upModel = res.headers.get('X-Gateway-Model') || ''

      if (!res.ok) {
        let msg = text
        try {
          const parsedErr = JSON.parse(text)
          msg = parsedErr?.error?.message || text
        } catch {
          // keep plain text
        }
        setError(`HTTP ${res.status}: ${msg}`)
        setMetaInfo({
          provider: upProv ? formatProv(upProv) : metaInfo.provider,
          latency: dur,
          tokens: '0',
        })
        return
      }

      const data = JSON.parse(text)
      setRawJSON(JSON.stringify(data, null, 2))
      const items: Array<{ index: number; values?: number[]; base64?: string }> = (data.data || []).map(
        (d: any, idx: number) => ({
          index: typeof d.index === 'number' ? d.index : idx,
          values: Array.isArray(d.embedding) ? d.embedding : undefined,
          base64: typeof d.embedding === 'string' ? d.embedding : undefined,
        })
      )
      setEmbResults(items)
      const provLabel = formatProv(data.provider_used || upProv || selectedProvider)
      const execMdl = data.executed_model || upModel || data.model || selectedModel
      setMetaInfo({
        provider: execMdl ? `${provLabel} / ${execMdl}` : provLabel,
        latency: dur,
        tokens: String(data.usage?.total_tokens ?? data.usage?.prompt_tokens ?? '-'),
      })
    } catch (e: any) {
      if (e?.name === 'AbortError') return
      setError(e?.message || 'Request failed')
    } finally {
      setLoading(false)
    }
  }

  const handleRunDecision = async () => {
    if (loading) return
    const { payload, err } = buildDecisionPayload()
    if (err) {
      setError(err)
      return
    }
    setLoading(true)
    setError('')
    setDecAnswers(null)
    setRawJSON('')
    const startTime = Date.now()
    const controller = new AbortController()
    abortRef.current = controller

    try {
      const headers: Record<string, string> = { 'Content-Type': 'application/json' }
      if (selectedProvider !== 'auto' && !currentModelObj?.isRoute) {
        headers['X-Target-Provider'] = selectedProvider
      }

      const res = await fetch('/api/playground/decisions', {
        method: 'POST',
        headers,
        body: JSON.stringify(payload),
        signal: controller.signal,
      })
      const text = await res.text()
      const dur = formatElapsedMs(Date.now() - startTime)
      const upProv = res.headers.get('X-Gateway-Upstream') || res.headers.get('X-Provider') || ''
      const upModel = res.headers.get('X-Gateway-Model') || ''

      if (!res.ok) {
        let msg = text
        try {
          const parsedErr = JSON.parse(text)
          msg = parsedErr?.error?.message || text
        } catch {
          // keep plain text
        }
        setError(`HTTP ${res.status}: ${msg}`)
        setMetaInfo({
          provider: upProv ? formatProv(upProv) : metaInfo.provider,
          latency: dur,
          tokens: '0',
        })
        return
      }

      const data = JSON.parse(text)
      setRawJSON(JSON.stringify(data, null, 2))
      setDecAnswers(data.answers || {})
      const provLabel = formatProv(data.provider_used || upProv || selectedProvider)
      const execMdl = data.executed_model || upModel || data.model || selectedModel
      setMetaInfo({
        provider: execMdl ? `${provLabel} / ${execMdl}` : provLabel,
        latency: dur,
        tokens: String(data.usage?.total_input_tokens ?? data.usage?.input_tokens ?? data.usage?.total_tokens ?? '-'),
      })
    } catch (e: any) {
      if (e?.name === 'AbortError') return
      setError(e?.message || 'Request failed')
    } finally {
      setLoading(false)
    }
  }

  const cosineSim = useMemo(() => {
    if (embResults.length >= 2 && embResults[0].values && embResults[1].values) {
      return computeCosineSimilarity(embResults[0].values, embResults[1].values)
    }
    return null
  }, [embResults])

  const hasAvailableModalityModels = filteredModels.some((m) => !m.isAuto && m.status === 'available')

  return (
    <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
      <div className="lg:col-span-5 bg-panel rounded-2xl border border-slate-200/80 p-4 shadow-xs space-y-4">
        <PlaygroundModelPicker
          modelsList={filteredModels}
          providerOptions={providerOptions}
          providerLabels={providerLabels}
          catalogLoaded={catalogLoaded}
          model={selectedModel}
          selectedProvider={selectedProvider}
          onChangeModel={setSelectedModel}
          onChangeProvider={setSelectedProvider}
          initialFilterProvider={initialFilterProvider || 'all'}
        />

        {mode === 'embedding' && (
          <div className="pt-2.5 border-t border-slate-100">
            <button
              type="button"
              onClick={() => setParamsExpanded((v) => !v)}
              className="w-full flex items-center justify-between gap-2 text-xs text-label-slate-700 hover:text-label-slate-900 cursor-pointer"
            >
              <span className="font-semibold shrink-0">{t('playground.lbl_parameters')}</span>
              <span className="flex items-center gap-1.5 text-[11px] font-mono text-label-slate-400 truncate">
                <span>{embDimensions ? `${embDimensions}d` : t('multimodal.emb_dim_default')}</span>
                <span>·</span>
                <span>{embEncodingFormat}</span>
                <ChevronDown className={`w-3.5 h-3.5 text-label-slate-400 shrink-0 transition-transform ${paramsExpanded ? 'rotate-180' : ''}`} />
              </span>
            </button>

            {paramsExpanded && (
              <div className="mt-3 space-y-3 text-xs">
                <div>
                  <label className="block text-label-slate-500 mb-1.5">{t('multimodal.emb_dimensions')}</label>
                  <div className="flex flex-wrap items-center gap-1.5">
                    {['', '768', '1024', '1536', '3072'].map((d) => (
                      <button
                        key={d || 'default'}
                        type="button"
                        onClick={() => setEmbDimensions(d)}
                        className={`px-2.5 py-1 rounded-lg border text-[11px] font-mono cursor-pointer transition-colors ${
                          embDimensions === d
                            ? 'bg-violet-600 text-white border-violet-600 font-semibold'
                            : 'bg-slate-50 text-label-slate-600 border-slate-200 hover:bg-slate-100'
                        }`}
                      >
                        {d || t('multimodal.emb_dim_default')}
                      </button>
                    ))}
                  </div>
                </div>

                <div>
                  <label className="block text-label-slate-500 mb-1.5">{t('multimodal.emb_encoding')}</label>
                  <div className="inline-flex p-0.5 rounded-lg bg-slate-100 border border-slate-200/70">
                    {(['float', 'base64'] as const).map((fmt) => (
                      <button
                        key={fmt}
                        type="button"
                        onClick={() => setEmbEncodingFormat(fmt)}
                        className={`px-3 py-1 rounded-md text-[11px] font-mono cursor-pointer transition-colors ${
                          embEncodingFormat === fmt
                            ? 'bg-panel text-label-violet-700 font-semibold shadow-2xs'
                            : 'text-label-slate-500 hover:text-label-slate-800'
                        }`}
                      >
                        {fmt}
                      </button>
                    ))}
                  </div>
                </div>
              </div>
            )}
          </div>
        )}

        {!hasAvailableModalityModels && catalogLoaded && (
          <div className="p-3 rounded-xl bg-amber-50/70 border border-amber-200/70 text-xs text-label-amber-800 space-y-2">
            <p className="leading-relaxed">
              {mode === 'embedding'
                ? t('multimodal.no_embedding_models')
                : t('multimodal.no_decision_models')}
            </p>
            {onNavigateTab && (
              <button
                type="button"
                onClick={() => onNavigateTab('providers', { action: 'add' })}
                className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-violet-700 hover:underline cursor-pointer"
              >
                <Plus className="w-3 h-3" />
                <span>{t('providers.add_upstream')}</span>
              </button>
            )}
          </div>
        )}
      </div>

      <div className="lg:col-span-7 bg-panel rounded-2xl border border-slate-200/80 p-5 shadow-xs flex flex-col justify-between space-y-4 min-h-[460px]">
        <div className="flex flex-col flex-1 space-y-3.5">
          {/* Action header */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <span className="px-2 py-0.5 rounded-md bg-slate-100 border border-slate-200/80 font-mono text-[11px] text-label-slate-600">
                {mode === 'embedding' ? 'POST /v1/embeddings' : 'POST /v1/decisions'}
              </span>
              <span className="hidden sm:inline text-[11px] text-label-slate-400">
                {t('playground.shortcut_send_hint')}
              </span>
            </div>

            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={handleCopyCurl}
                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border border-slate-200 hover:bg-slate-50 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer"
              >
                {copiedKey === 'curl' ? (
                  <>
                    <Check className="w-3.5 h-3.5 text-label-emerald-600" />
                    <span className="text-label-emerald-600">{t('multimodal.copied_curl_btn')}</span>
                  </>
                ) : (
                  <>
                    <Code2 className="w-3.5 h-3.5 text-label-slate-400" />
                    <span>{t('multimodal.copy_curl_btn')}</span>
                  </>
                )}
              </button>

              <button
                type="button"
                disabled={loading || (mode === 'embedding' && !embTextA.trim())}
                onClick={() => void (mode === 'embedding' ? handleRunEmbedding() : handleRunDecision())}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
              >
                {loading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Send className="w-3.5 h-3.5" />}
                <span>
                  {loading
                    ? t('common.sending')
                    : mode === 'embedding'
                      ? t('multimodal.emb_run_btn')
                      : t('multimodal.dec_run_btn')}
                </span>
              </button>
            </div>
          </div>

          {mode === 'embedding' ? (
            <div className="space-y-2.5">
              <div>
                <div className="flex items-center justify-between text-[11px] text-label-slate-500 mb-1">
                  <span className="font-medium">{t('multimodal.emb_input_a')}</span>
                  <button
                    type="button"
                    onClick={() => setEmbCompareEnabled((v) => !v)}
                    className="text-label-violet-600 hover:underline font-medium cursor-pointer"
                  >
                    {embCompareEnabled ? t('multimodal.emb_hide_compare') : t('multimodal.emb_add_compare')}
                  </button>
                </div>
                <textarea
                  value={embTextA}
                  onChange={(e) => setEmbTextA(e.target.value)}
                  onKeyDown={(e) => {
                    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                      e.preventDefault()
                      void handleRunEmbedding()
                    }
                  }}
                  rows={2}
                  placeholder={t('multimodal.emb_placeholder_a')}
                  className="w-full p-3 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none"
                />
              </div>

              {embCompareEnabled && (
                <div>
                  <div className="text-[11px] font-medium text-label-slate-500 mb-1">
                    {t('multimodal.emb_input_b')}
                  </div>
                  <textarea
                    value={embTextB}
                    onChange={(e) => setEmbTextB(e.target.value)}
                    onKeyDown={(e) => {
                      if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                        e.preventDefault()
                        void handleRunEmbedding()
                      }
                    }}
                    rows={2}
                    placeholder={t('multimodal.emb_placeholder_b')}
                    className="w-full p-3 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none"
                  />
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-3">
              <div>
                <label className="block text-[11px] font-medium text-label-slate-500 mb-1">
                  {t('multimodal.dec_shared_input')}
                </label>
                <textarea
                  value={decInput}
                  onChange={(e) => setDecInput(e.target.value)}
                  onKeyDown={(e) => {
                    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                      e.preventDefault()
                      void handleRunDecision()
                    }
                  }}
                  rows={2}
                  placeholder={t('multimodal.dec_input_placeholder')}
                  className="w-full p-3 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none"
                />
              </div>

              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <span className="text-[11px] font-semibold text-label-slate-600">
                    {t('multimodal.dec_questions_title')} ({decQuestions.length})
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      setDecQuestions((prev) => [
                        ...prev,
                        {
                          uid: nextQUid(),
                          name: `question_${prev.length + 1}`,
                          type: 'noul',
                          instructions: '',
                          choicesText: 'option_a, option_b',
                          rubricText: 'Low\nMedium\nHigh',
                        },
                      ])
                    }
                    className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-700 cursor-pointer"
                  >
                    <Plus className="w-3.5 h-3.5" />
                    <span>{t('multimodal.dec_add_question')}</span>
                  </button>
                </div>

                <div className="space-y-2 max-h-56 overflow-y-auto pr-1">
                  {decQuestions.map((q) => (
                    <div
                      key={q.uid}
                      className="p-2.5 rounded-xl border border-slate-200/80 bg-slate-50/60 space-y-2 text-xs"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <input
                          type="text"
                          value={q.name}
                          onChange={(e) =>
                            setDecQuestions((prev) =>
                              prev.map((item) => (item.uid === q.uid ? { ...item, name: e.target.value } : item))
                            )
                          }
                          placeholder="question_key"
                          className="w-36 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel font-mono text-[11px] text-label-slate-800 focus:outline-none focus:border-violet-400"
                        />

                        <div className="inline-flex p-0.5 rounded-lg bg-slate-200/70 text-[11px]">
                          {(
                            [
                              { id: 'noul', label: t('multimodal.dec_type_noul') },
                              { id: 'choice', label: t('multimodal.dec_type_choice') },
                              { id: 'score', label: t('multimodal.dec_type_score') },
                            ] as const
                          ).map((tp) => (
                            <button
                              key={tp.id}
                              type="button"
                              onClick={() =>
                                setDecQuestions((prev) =>
                                  prev.map((item) => (item.uid === q.uid ? { ...item, type: tp.id } : item))
                                )
                              }
                              className={`px-2 py-0.5 rounded-md cursor-pointer transition-colors ${
                                q.type === tp.id
                                  ? 'bg-panel text-label-violet-700 font-semibold shadow-2xs'
                                  : 'text-label-slate-600 hover:text-label-slate-900'
                              }`}
                            >
                              {tp.label}
                            </button>
                          ))}
                        </div>

                        {decQuestions.length > 1 && (
                          <button
                            type="button"
                            onClick={() =>
                              setDecQuestions((prev) => prev.filter((item) => item.uid !== q.uid))
                            }
                            className="ml-auto p-1 rounded-lg text-label-slate-400 hover:text-label-rose-600 hover:bg-rose-50 cursor-pointer"
                            title={t('common.delete')}
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        )}
                      </div>

                      <input
                        type="text"
                        value={q.instructions}
                        onChange={(e) =>
                          setDecQuestions((prev) =>
                            prev.map((item) =>
                              item.uid === q.uid ? { ...item, instructions: e.target.value } : item
                            )
                          )
                        }
                        placeholder={t('multimodal.dec_instructions_placeholder')}
                        className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-panel text-xs text-label-slate-800 focus:outline-none focus:border-violet-400"
                      />

                      {q.type === 'choice' && (
                        <input
                          type="text"
                          value={q.choicesText}
                          onChange={(e) =>
                            setDecQuestions((prev) =>
                              prev.map((item) =>
                                item.uid === q.uid ? { ...item, choicesText: e.target.value } : item
                              )
                            )
                          }
                          placeholder={t('multimodal.dec_choices_placeholder')}
                          className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-panel font-mono text-[11px] text-label-slate-700 focus:outline-none focus:border-violet-400"
                        />
                      )}

                      {q.type === 'score' && (
                        <textarea
                          value={q.rubricText}
                          onChange={(e) =>
                            setDecQuestions((prev) =>
                              prev.map((item) =>
                                item.uid === q.uid ? { ...item, rubricText: e.target.value } : item
                              )
                            )
                          }
                          rows={2}
                          placeholder={t('multimodal.dec_rubric_placeholder')}
                          className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-panel text-[11px] text-label-slate-700 focus:outline-none focus:border-violet-400 resize-none"
                        />
                      )}
                    </div>
                  ))}
                </div>
              </div>
            </div>
          )}

          {/* Output Panel */}
          <div className="p-4 rounded-xl bg-violet-50/30 border border-violet-100 space-y-3 min-h-[180px] flex-1">
            {error ? (
              <div className="p-3 rounded-xl bg-rose-50 border border-rose-200 text-xs text-label-rose-700 whitespace-pre-wrap font-mono">
                {error}
              </div>
            ) : mode === 'embedding' && embResults.length > 0 ? (
              <div className="space-y-3">
                {cosineSim !== null && (
                  <div className="p-3 rounded-xl bg-panel border border-violet-200/80 shadow-2xs space-y-1.5">
                    <div className="flex items-center justify-between text-xs">
                      <span className="font-semibold text-label-slate-800">
                        {t('multimodal.emb_cosine_similarity')}
                      </span>
                      <span className="font-mono font-bold text-label-violet-700">
                        {cosineSim.toFixed(4)} ({(cosineSim * 100).toFixed(1)}%)
                      </span>
                    </div>
                    <progress
                      value={Math.max(0, cosineSim)}
                      max={1}
                      aria-label={t('multimodal.emb_cosine_similarity')}
                      className="w-full h-2 rounded-full overflow-clip appearance-none [&::-webkit-progress-bar]:bg-slate-100 [&::-webkit-progress-value]:bg-violet-600 [&::-webkit-progress-value]:rounded-full [&::-moz-progress-bar]:bg-violet-600"
                    />
                  </div>
                )}

                {embResults.map((item) => {
                  const vals = item.values || []
                  const preview = vals.slice(0, 12).map((v) => v.toFixed(5)).join(', ')
                  const copyVal = item.base64 ? item.base64 : JSON.stringify(vals)
                  const cKey = `emb_${item.index}`
                  return (
                    <div
                      key={item.index}
                      className="p-3 rounded-xl bg-panel border border-slate-200/80 space-y-1.5 text-xs"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <span className="font-semibold text-label-slate-800">
                            #{item.index + 1}
                          </span>
                          {vals.length > 0 ? (
                            <>
                              <span className="px-2 py-0.5 rounded-md bg-cyan-50 text-label-cyan-700 border border-cyan-200/70 font-mono text-[10px] font-semibold">
                                {vals.length} dims
                              </span>
                              <span className="text-[11px] font-mono text-label-slate-400">
                                L2={computeL2Norm(vals).toFixed(4)}
                              </span>
                            </>
                          ) : (
                            <span className="px-2 py-0.5 rounded-md bg-cyan-50 text-label-cyan-700 border border-cyan-200/70 font-mono text-[10px] font-semibold">
                              base64 ({item.base64?.length || 0} chars)
                            </span>
                          )}
                        </div>
                        <button
                          type="button"
                          onClick={() => void triggerCopy(cKey, copyVal)}
                          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border border-slate-200 hover:bg-slate-50 text-[11px] text-label-slate-600 cursor-pointer"
                        >
                          {copiedKey === cKey ? (
                            <>
                              <Check className="w-3 h-3 text-label-emerald-600" />
                              <span className="text-label-emerald-600">{t('common.copied')}</span>
                            </>
                          ) : (
                            <>
                              <Copy className="w-3 h-3 text-label-slate-400" />
                              <span>{t('playground.btn_copy_output')}</span>
                            </>
                          )}
                        </button>
                      </div>
                      <div className="font-mono text-[11px] text-label-slate-600 break-all bg-slate-50/80 p-2 rounded-lg border border-slate-100">
                        {vals.length > 0
                          ? `[${preview}${vals.length > 12 ? `, ... +${vals.length - 12}` : ''}]`
                          : `${(item.base64 || '').slice(0, 96)}...`}
                      </div>
                    </div>
                  )
                })}
              </div>
            ) : mode === 'decision' && decAnswers ? (
              <div className="space-y-2.5">
                {Object.entries(decAnswers).map(([qKey, ans]: [string, any]) => {
                  const ansType = String(ans?.type || 'noul').toLowerCase()
                  const probVal =
                    typeof ans?.noul === 'number'
                      ? ans.noul
                      : typeof ans?.probability === 'number'
                        ? ans.probability
                        : 0
                  const conf = typeof ans?.confidence === 'number' ? ans.confidence : 0
                  const probsMap: Record<string, number> = ans?.probabilities || {}
                  const legendMap: Record<string, string> = ans?.legend || {}
                  return (
                    <div
                      key={qKey}
                      className="p-3 rounded-xl bg-panel border border-slate-200/80 space-y-2 text-xs"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <span className="font-mono font-bold text-label-slate-900">{qKey}</span>
                          <span className="px-1.5 py-0.5 rounded bg-amber-50 text-label-amber-700 border border-amber-200/70 text-[10px] font-mono uppercase">
                            {ansType}
                          </span>
                        </div>
                        <span className="text-[11px] font-mono text-label-slate-500">
                          {t('multimodal.dec_confidence')}: {(conf * 100).toFixed(1)}%
                        </span>
                      </div>

                      {(ansType === 'noul' || ansType === 'predicate') && (
                        <div className="space-y-1">
                          <div className="flex items-center justify-between text-[11px]">
                            <span className="font-medium text-label-slate-700">
                              P(Yes) = {(probVal * 100).toFixed(1)}%
                            </span>
                            <span
                              className={`font-semibold ${
                                probVal >= 0.5 ? 'text-label-emerald-700' : 'text-label-slate-600'
                              }`}
                            >
                              {probVal >= 0.5 ? 'YES / TRUE' : 'NO / FALSE'}
                            </span>
                          </div>
                          <progress
                            value={Math.max(0, Math.min(1, probVal))}
                            max={1}
                            aria-label={`${qKey} P(Yes)`}
                            className="w-full h-2 rounded-full overflow-clip appearance-none [&::-webkit-progress-bar]:bg-slate-100 [&::-webkit-progress-value]:bg-emerald-600 [&::-webkit-progress-value]:rounded-full [&::-moz-progress-bar]:bg-emerald-600"
                          />
                        </div>
                      )}

                      {ansType === 'choice' && (
                        <div className="space-y-1.5">
                          <div className="text-[11px]">
                            <span className="text-label-slate-500">{t('multimodal.dec_selected')}: </span>
                            <span className="font-mono font-bold text-label-violet-700 bg-violet-50 px-2 py-0.5 rounded border border-violet-200/70">
                              {ans?.choice}
                            </span>
                          </div>
                          {Object.entries(probsMap).map(([optKey, p]) => (
                            <div key={optKey} className="space-y-0.5">
                              <div className="flex items-center justify-between text-[11px] font-mono">
                                <span className={optKey === ans?.choice ? 'font-bold text-label-slate-900' : 'text-label-slate-600'}>
                                  {optKey}
                                </span>
                                <span className="text-label-slate-500">{(Number(p) * 100).toFixed(1)}%</span>
                              </div>
                              <progress
                                value={Math.max(0, Math.min(1, Number(p) || 0))}
                                max={1}
                                aria-label={`${qKey} ${optKey}`}
                                className="w-full h-1.5 rounded-full overflow-clip appearance-none [&::-webkit-progress-bar]:bg-slate-100 [&::-webkit-progress-value]:bg-violet-600 [&::-webkit-progress-value]:rounded-full [&::-moz-progress-bar]:bg-violet-600"
                              />
                            </div>
                          ))}
                        </div>
                      )}

                      {ansType === 'score' && (
                        <div className="space-y-1.5">
                          <div className="text-[11px]">
                            <span className="text-label-slate-500">{t('multimodal.dec_expected_score')}: </span>
                            <span className="font-mono font-bold text-label-amber-700">
                              {typeof ans?.score === 'number' ? ans.score.toFixed(2) : '-'}
                            </span>
                          </div>
                          {Object.entries(probsMap).map(([lvlIdx, p]) => (
                            <div key={lvlIdx} className="space-y-0.5">
                              <div className="flex items-center justify-between text-[11px]">
                                <span className="text-label-slate-700 truncate pr-2">
                                  <span className="font-mono text-label-slate-500">[{lvlIdx}]</span>{' '}
                                  {legendMap[lvlIdx] || ''}
                                </span>
                                <span className="font-mono text-label-slate-500 shrink-0">
                                  {(Number(p) * 100).toFixed(1)}%
                                </span>
                              </div>
                              <progress
                                value={Math.max(0, Math.min(1, Number(p) || 0))}
                                max={1}
                                aria-label={`${qKey} level ${lvlIdx}`}
                                className="w-full h-1.5 rounded-full overflow-clip appearance-none [&::-webkit-progress-bar]:bg-slate-100 [&::-webkit-progress-value]:bg-amber-500 [&::-webkit-progress-value]:rounded-full [&::-moz-progress-bar]:bg-amber-500"
                              />
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            ) : (
              <div className="flex items-center gap-3 text-xs text-label-slate-400 italic py-6">
                <div className="w-7 h-7 rounded-lg bg-violet-600 text-white flex items-center justify-center shrink-0 shadow-xs not-italic">
                  <Sparkles className="w-3.5 h-3.5" />
                </div>
                <span>{loading ? t('playground.requesting') : t('multimodal.empty_output')}</span>
              </div>
            )}

            {rawJSON && (
              <div className="pt-1">
                <button
                  type="button"
                  onClick={() => setShowRawJSON((v) => !v)}
                  className="text-[11px] font-medium text-label-violet-600 hover:underline cursor-pointer"
                >
                  {showRawJSON ? t('multimodal.raw_json_hide') : t('multimodal.raw_json_show')}
                </button>
                {showRawJSON && (
                  <pre className="mt-2 p-3 rounded-xl bg-slate-900 text-slate-100 text-[11px] font-mono overflow-x-auto max-h-60">
                    {rawJSON}
                  </pre>
                )}
              </div>
            )}
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 pt-3 border-t border-slate-100 text-[11px] text-label-slate-400 font-mono">
          <div className="flex items-center gap-1.5 min-w-0 flex-1">
            <span className="shrink-0 whitespace-nowrap">{t('playground.meta_provider')}:</span>
            <span
              className="font-semibold text-label-violet-700 bg-violet-50 px-2 py-0.5 rounded-md border border-violet-100 truncate min-w-0"
              title={metaInfo.provider}
            >
              {metaInfo.provider}
            </span>
          </div>
          <div className="flex items-center gap-4">
            <div>
              <span>{t('playground.meta_latency')}: </span>
              <span className="font-semibold text-label-slate-700">{metaInfo.latency}</span>
            </div>
            <div>
              <span>{t('playground.meta_tokens')}: </span>
              <span className="font-semibold text-label-slate-700">{metaInfo.tokens}</span>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
