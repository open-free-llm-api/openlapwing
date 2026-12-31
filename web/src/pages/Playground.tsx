import React, { useState, useEffect, useMemo, useRef } from 'react'
import { api } from '../api'
import { Send, Sparkles, Check, Square, Copy, ChevronDown, Plus, Cloud, Wifi, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { getModelCategoryInfo } from '../components/ProviderModelSelector'
import { FreeProviderQuickBar } from '../components/FreeProviderQuickBar'
import { MultimodalPlayground, MultimodalTabMode } from '../components/MultimodalPlayground'
import { EmbeddingDecisionPlayground } from '../components/EmbeddingDecisionPlayground'
import { PlaygroundModelPicker } from '../components/PlaygroundModelPicker'
import { copyToClipboard } from '../utils/clipboard'
import { formatElapsedMs } from '../utils/latency'
import { buildProviderDisplayMap, getProviderDisplayName } from '../utils/providerDisplay'

export type PlaygroundApiTab = 'chat' | 'responses' | 'image' | 'audio' | 'video' | 'embedding' | 'decision' | 'mcp' | 'models'
type ActiveTopTab = 'chat' | 'image' | 'audio' | 'video' | 'embedding' | 'decision' | 'mcp' | 'models'

interface PlaygroundPageProps {
  initialModel?: string
  initialProvider?: string
  initialApiTab?: PlaygroundApiTab
  initialAudioSubMode?: 'tts' | 'stt' | 'music'
  onInitialModelConsumed?: () => void
  refreshNonce?: number
  onNavigateTab?: (tab: string, extra?: any) => void
  onOpenCloudImport?: (mode: 'vault' | 'catalog') => void
  onConfigChanged?: () => Promise<void> | void
}

interface ModelOption {
  id: string
  providers: string[]
  status?: 'available' | 'offline'
  latency_ms?: number
  modality?: string
  modalities?: string[]
  isRoute?: boolean
  isAuto?: boolean
}

export const PlaygroundPage: React.FC<PlaygroundPageProps> = ({
  initialModel,
  initialProvider,
  initialApiTab,
  initialAudioSubMode,
  onInitialModelConsumed,
  refreshNonce,
  onNavigateTab,
  onOpenCloudImport,
  onConfigChanged,
}) => {
  const { t } = useTranslation()
  const onConsumedRef = useRef(onInitialModelConsumed)
  onConsumedRef.current = onInitialModelConsumed
  const [activeApiTab, setActiveApiTab] = useState<ActiveTopTab>(
    initialApiTab === 'responses' ? 'chat' : (initialApiTab || 'chat')
  )
  const [chatProtocol, setChatProtocol] = useState<'chat' | 'responses'>(
    initialApiTab === 'responses' ? 'responses' : 'chat'
  )
  const [hasGatewayApiKey, setHasGatewayApiKey] = useState<boolean>(false)

  useEffect(() => {
    if (initialApiTab) {
      if (initialApiTab === 'responses') {
        setActiveApiTab('chat')
        setChatProtocol('responses')
      } else {
        setActiveApiTab(initialApiTab)
        if (initialApiTab === 'chat') {
          setChatProtocol('chat')
        }
      }
      if (!initialModel && !initialProvider) {
        onConsumedRef.current?.()
      }
    }
  }, [initialApiTab, initialModel, initialProvider])
  const [model, setModel] = useState(initialModel || '')
  const [multimodalInitialModel, setMultimodalInitialModel] = useState<string | undefined>(undefined)
  const [multimodalInitialAudioSubMode, setMultimodalInitialAudioSubMode] = useState<'tts' | 'stt' | 'music' | undefined>(initialAudioSubMode)

  useEffect(() => {
    if (initialAudioSubMode) {
      setMultimodalInitialAudioSubMode(initialAudioSubMode)
      if (!initialModel && !initialProvider) {
        onConsumedRef.current?.()
      }
    }
  }, [initialAudioSubMode, initialModel, initialProvider])
  const [modelsList, setModelsList] = useState<ModelOption[]>([])
  const [allMediaModels, setAllMediaModels] = useState<ModelOption[]>([])
  const [selectedProvider, setSelectedProvider] = useState<string>(initialProvider || 'auto')
  const [temperature, setTemperature] = useState(0.7)
  const [maxTokens, setMaxTokens] = useState(4096)
  const [streaming, setStreaming] = useState(true)
  const [copiedOutput, setCopiedOutput] = useState(false)
  const abortControllerRef = useRef<AbortController | null>(null)
  const userAbortedRef = useRef<boolean>(false)
  const requestStartRef = useRef<number>(0)

  useEffect(() => {
    return () => {
      userAbortedRef.current = true
      abortControllerRef.current?.abort()
    }
  }, [])

  const [pickerInitialProvider, setPickerInitialProvider] = useState<string>(initialProvider || 'all')
  const [paramsExpanded, setParamsExpanded] = useState(false)
  const [providerOptions, setProviderOptions] = useState<string[]>([])
  const [providerLabels, setProviderLabels] = useState<Record<string, string>>({})
  const [activeUnverifiedProviders, setActiveUnverifiedProviders] = useState<string[]>([])
  const [hasDisabledProviders, setHasDisabledProviders] = useState(false)
  const [quickVerifying, setQuickVerifying] = useState(false)
  const [verifyNotice, setVerifyNotice] = useState<string>('')
  const [localRefreshNonce, setLocalRefreshNonce] = useState(0)
  const [catalogLoaded, setCatalogLoaded] = useState(false)

  useEffect(() => {
    let active = true
    Promise.all([api.getModels(true).catch(() => null), api.getConfig().catch(() => null)])
      .then(([mRes, cRes]) => {
        if (!active) return
        const provMap: Record<string, boolean> = {}
        const cfgProviders = cRes?.config?.providers || []
        setHasGatewayApiKey(Boolean((cRes?.config?.api_key || '').trim()))
        const activeList = cRes?.config?.active_providers
        const activeLowerSet = activeList ? new Set(activeList.map((n: string) => n.toLowerCase())) : null
        if (cRes?.config?.providers) {
          const unverifiedActive: string[] = []
          let disabledCount = 0
          cfgProviders.forEach((p: any) => {
            provMap[p.name] = true
            const isAct = activeLowerSet === null ? true : activeLowerSet.has(String(p.name || '').toLowerCase())
            const hasKey = Boolean((p.api_key || '').trim() || (p.credentials_json || '').trim()) ||
              /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])/i.test(String(p.base_url || '').trim())
            if (isAct && hasKey) {
              const chatModels = (p.models || []).filter((m: string) => getModelCategoryInfo(m).isChat)
              const hasVerified = chatModels.some((m: string) => {
                const st = p.model_status?.[m]
                return Boolean(st && st.available === true && !st.disabled)
              })
              if (!hasVerified && chatModels.length > 0) {
                unverifiedActive.push(p.name)
              }
            } else {
              disabledCount++
            }
          })
          setActiveUnverifiedProviders(unverifiedActive)
          setHasDisabledProviders(disabledCount > 0)
          setProviderOptions(cfgProviders.map((p: any) => p.name))
          setProviderLabels(buildProviderDisplayMap(cfgProviders))
        }

        if (mRes && Array.isArray(mRes.data)) {
          const calcMinLatency = (m: any, provs: string[]) => {
            let minLatency = m.latency_ms && m.latency_ms > 0 ? m.latency_ms : undefined
            for (const p of cfgProviders) {
              const provActive =
                activeLowerSet === null ? true : activeLowerSet.has(String(p.name || '').toLowerCase())
              if (!provActive) continue
              if (provs.includes(p.name) && p.model_status?.[m.id] !== undefined) {
                const st = p.model_status[m.id]
                if (st.available !== false && !st.disabled && st.latency_ms && st.latency_ms > 0) {
                  if (minLatency === undefined || st.latency_ms < minLatency) {
                    minLatency = st.latency_ms
                  }
                }
              }
            }
            return minLatency
          }

          const allNormalized: ModelOption[] = mRes.data.map((m: any) => {
            const isAuto = Boolean(m.is_auto || m.id === 'auto')
            const isRoute = Boolean(m.is_route || isAuto)
            const provs = m.providers && m.providers.length > 0 ? m.providers : isAuto ? ['auto'] : [m.owned_by || 'auto']
            if (!isAuto) {
              provs.forEach((p: string) => {
                if (p && p !== 'auto') provMap[p] = true
              })
            }
            const isAvail = m.available !== false
            return {
              id: m.id,
              providers: provs,
              status: isAvail ? 'available' : 'offline',
              latency_ms: calcMinLatency(m, provs),
              modality: m.modality || undefined,
              modalities: Array.isArray(m.modalities) ? m.modalities : undefined,
              isRoute,
              isAuto,
            }
          })
          setAllMediaModels(allNormalized)

          const list: ModelOption[] = allNormalized.filter((m) => {
            if (m.isAuto) return true
            if (m.isRoute) {
              if (m.modalities && m.modalities.length > 0) return m.modalities.includes('chat')
              if (m.modality) return m.modality === 'chat'
              return true
            }
            return getModelCategoryInfo(String(m.id || '')).isChat
          })

          setModelsList(list)
          if (!cRes?.config?.providers?.length) {
            setProviderOptions(Object.keys(provMap))
          }

          const cfgDefault = cRes?.config?.default_model
          const resolveInitialModality = (targetId: string): string => {
            const match = allNormalized.find((m) => m.id === targetId)
            if (match?.modality) return match.modality
            const t = getModelCategoryInfo(targetId).type
            if (t === 'tts') return 'audio_tts'
            if (t === 'transcribe') return 'audio_stt'
            return t
          }
          if (initialProvider) {
            setSelectedProvider(initialProvider)
            setPickerInitialProvider(initialProvider)
            if (
              initialApiTab &&
              (initialApiTab === 'image' ||
                initialApiTab === 'audio' ||
                initialApiTab === 'video' ||
                initialApiTab === 'embedding' ||
                initialApiTab === 'decision')
            ) {
              setActiveApiTab(initialApiTab)
              if (initialModel) setMultimodalInitialModel(initialModel)
            } else if (initialModel && initialModel !== 'auto') {
              const targetMod = resolveInitialModality(initialModel)
              if (targetMod === 'image') {
                setActiveApiTab('image')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'video') {
                setActiveApiTab('video')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'embedding') {
                setActiveApiTab('embedding')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'decision') {
                setActiveApiTab('decision')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'audio_tts' || targetMod === 'audio_stt' || targetMod === 'music') {
                setActiveApiTab('audio')
                setMultimodalInitialAudioSubMode(
                  targetMod === 'audio_stt' ? 'stt' : targetMod === 'music' ? 'music' : 'tts'
                )
                setMultimodalInitialModel(initialModel)
              } else {
                setActiveApiTab('chat')
                setModel(initialModel)
              }
            } else {
              const provChatModel =
                list.find((m) => !m.isRoute && m.providers.includes(initialProvider) && m.status === 'available') ||
                list.find((m) => !m.isRoute && m.providers.includes(initialProvider))
              if (provChatModel) {
                setModel(provChatModel.id)
              } else {
                // Multimodal-only provider (e.g. fal/kie/replicate/seeapi): switch directly to its first media tab.
                const provMedia =
                  allNormalized.find((m) => !m.isRoute && m.providers.includes(initialProvider) && m.status === 'available') ||
                  allNormalized.find((m) => !m.isRoute && m.providers.includes(initialProvider))
                if (provMedia) {
                  const targetMod = resolveInitialModality(provMedia.id)
                  if (targetMod === 'image') {
                    setActiveApiTab('image')
                    setMultimodalInitialModel(provMedia.id)
                  } else if (targetMod === 'video') {
                    setActiveApiTab('video')
                    setMultimodalInitialModel(provMedia.id)
                  } else if (targetMod === 'embedding') {
                    setActiveApiTab('embedding')
                    setMultimodalInitialModel(provMedia.id)
                  } else if (targetMod === 'decision') {
                    setActiveApiTab('decision')
                    setMultimodalInitialModel(provMedia.id)
                  } else if (targetMod === 'audio_tts' || targetMod === 'audio_stt' || targetMod === 'music') {
                    setActiveApiTab('audio')
                    setMultimodalInitialAudioSubMode(
                      targetMod === 'audio_stt' ? 'stt' : targetMod === 'music' ? 'music' : 'tts'
                    )
                    setMultimodalInitialModel(provMedia.id)
                  }
                }
              }
            }
            onConsumedRef.current?.()
          } else if (initialModel) {
            if (
              initialApiTab &&
              (initialApiTab === 'image' ||
                initialApiTab === 'audio' ||
                initialApiTab === 'video' ||
                initialApiTab === 'embedding' ||
                initialApiTab === 'decision')
            ) {
              setActiveApiTab(initialApiTab)
              setMultimodalInitialModel(initialModel)
            } else {
              const targetMod = resolveInitialModality(initialModel)
              if (targetMod === 'image') {
                setActiveApiTab('image')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'video') {
                setActiveApiTab('video')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'embedding') {
                setActiveApiTab('embedding')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'decision') {
                setActiveApiTab('decision')
                setMultimodalInitialModel(initialModel)
              } else if (targetMod === 'audio_tts' || targetMod === 'audio_stt' || targetMod === 'music') {
                setActiveApiTab('audio')
                setMultimodalInitialAudioSubMode(
                  targetMod === 'audio_stt' ? 'stt' : targetMod === 'music' ? 'music' : 'tts'
                )
                setMultimodalInitialModel(initialModel)
              } else {
                setActiveApiTab('chat')
                setModel(initialModel)
                setSelectedProvider('auto')
              }
            }
            onConsumedRef.current?.()
          } else if (cfgDefault && list.some((m) => m.id === cfgDefault && m.status === 'available')) {
            // Keep an explicitly navigated-to model (e.g. from the setup
            // guide): this effect re-runs after the initial props are
            // consumed, and the config default must not clobber that pick.
            setModel((prev) => (prev && list.some((m) => m.id === prev) ? prev : cfgDefault))
          } else {
            setModel((prev) => {
              if (prev && list.some((m) => m.id === prev && m.status === 'available')) {
                return prev
              }
              const firstAvail =
                list.find((m) => m.isAuto && m.status === 'available') ||
                list.find((m) => !m.isAuto && m.status === 'available') ||
                list.find((m) => m.status === 'available')
              return firstAvail ? firstAvail.id : ''
            })
          }
        }
      })
      .finally(() => {
        if (active) setCatalogLoaded(true)
      })
    return () => {
      active = false
    }
  }, [initialModel, initialProvider, refreshNonce, localRefreshNonce])

  const statusCounts = useMemo(() => {
    const available = modelsList.filter((m) => m.status === 'available').length
    const offline = modelsList.filter((m) => m.status === 'offline').length
    return { available, all: modelsList.length, offline }
  }, [modelsList])

  const currentModelObj = useMemo(() => {
    return modelsList.find((m) => m.id === model)
  }, [modelsList, model])

  const currentProviders = useMemo(() => {
    return currentModelObj?.providers || ['auto']
  }, [currentModelObj])

  const [prompt, setPrompt] = useState('hi')
  const [output, setOutput] = useState('')
  const [loading, setLoading] = useState(false)
  const formatProv = (name?: string) => getProviderDisplayName(providerLabels, name)

  const [metaInfo, setMetaInfo] = useState<{
    provider: string
    latency: string
    tokens: string
  }>({
    provider:
      selectedProvider === 'auto'
        ? currentProviders.map((p) => formatProv(p)).join(' / ')
        : formatProv(selectedProvider),
    latency: '-',
    tokens: '-',
  })

  // Reset displayed provider hint only when the user changes target model/provider or API tab
  // (never when a request transitions loading true -> false, which would clobber the resolved upstream).
  useEffect(() => {
    setMetaInfo((prev) => ({
      ...prev,
      provider:
        activeApiTab === 'models'
          ? 'gateway (/v1/models)'
          : selectedProvider === 'auto'
            ? currentProviders.length > 1
              ? t('playground.auto_routing_with', {
                  providers: currentProviders.map((p) => formatProv(p)).join(' / '),
                })
              : formatProv(currentProviders[0])
            : formatProv(selectedProvider),
    }))
  }, [model, selectedProvider, currentProviders, activeApiTab, providerLabels, t])

  const handleStop = () => {
    if (!abortControllerRef.current) return
    userAbortedRef.current = true
    abortControllerRef.current.abort()
    abortControllerRef.current = null
    setLoading(false)
    const elapsed = requestStartRef.current
      ? formatElapsedMs(Date.now() - requestStartRef.current)
      : '—'
    setMetaInfo((prev) => ({
      ...prev,
      latency: elapsed,
    }))
  }

  const handleQuickVerify = async () => {
    if (quickVerifying || activeUnverifiedProviders.length === 0) return
    setQuickVerifying(true)
    setVerifyNotice('')
    try {
      let okCount = 0
      for (const provId of activeUnverifiedProviders.slice(0, 3)) {
        const res = await api.testProvider(provId).catch(() => null)
        if (res?.status === 'healthy' && !res.error) okCount++
      }
      setLocalRefreshNonce((n) => n + 1)
      await onConfigChanged?.()
      if (okCount === 0) {
        setVerifyNotice(t('setup.toast_verify_none_ok'))
      }
    } finally {
      setQuickVerifying(false)
    }
  }

  const handleSend = async () => {
    if (loading) return
    if (activeApiTab !== 'models' && (statusCounts.available === 0 || !prompt.trim())) return

    setLoading(true)
    setOutput('')
    const startTime = Date.now()
    requestStartRef.current = startTime

    if (activeApiTab === 'models') {
      setMetaInfo({
        provider: 'gateway (/v1/models)',
        latency: t('playground.requesting'),
        tokens: '-',
      })
      try {
        const res = await api.getModels(false)
        const dur = formatElapsedMs(Date.now() - startTime)
        setOutput(JSON.stringify(res, null, 2))
        setMetaInfo({
          provider: 'gateway (/v1/models)',
          latency: dur,
          tokens: `${res?.data?.length || 0} ${t('playground.models_unit')}`,
        })
      } catch (err: any) {
        const dur = formatElapsedMs(Date.now() - startTime)
        setOutput(t('playground.err_request', { msg: err.message || t('playground.err_fetch_models') }))
        setMetaInfo({
          provider: 'gateway (/v1/models)',
          latency: dur,
          tokens: '0',
        })
      } finally {
        setLoading(false)
      }
      return
    }

    let effectiveProvider =
      selectedProvider === 'auto'
        ? currentProviders[0]
          ? formatProv(currentProviders[0])
          : 'gateway'
        : formatProv(selectedProvider)

    setMetaInfo({
      provider: effectiveProvider,
      latency: t('playground.requesting'),
      tokens: '...',
    })

    const controller = new AbortController()
    abortControllerRef.current = controller
    userAbortedRef.current = false
    const timer = setTimeout(() => controller.abort(), 120000)

    try {
      const targetUrl = chatProtocol === 'responses' ? '/api/playground/responses' : '/api/playground/chat'

      const reqBody: any = {
        model: model || 'auto',
        stream: streaming,
        temperature: temperature,
        max_tokens: maxTokens,
      }

      if (chatProtocol === 'responses') {
        reqBody.input = prompt
      } else {
        reqBody.messages = [{ role: 'user', content: prompt }]
      }

      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
      }
      if (selectedProvider !== 'auto' && !currentModelObj?.isRoute) {
        headers['X-Gateway-Provider'] = selectedProvider
      }

      const res = await fetch(targetUrl, {
        method: 'POST',
        headers,
        body: JSON.stringify(reqBody),
        signal: controller.signal,
      })

      const upstreamHdr = res.headers.get('X-Gateway-Upstream') || res.headers.get('X-Provider')
      const resolvedModelHdr = res.headers.get('X-Gateway-Model') || ''
      if (upstreamHdr) {
        const displayUpstream = formatProv(upstreamHdr)
        effectiveProvider =
          resolvedModelHdr && resolvedModelHdr !== (model || 'auto')
            ? `${displayUpstream} / ${resolvedModelHdr}`
            : displayUpstream
      }

      if (!res.ok) {
        const text = await res.text()
        setOutput(`${t('playground.err_upstream_http', { status: res.status })}\n${text}`)
        const dur = formatElapsedMs(Date.now() - startTime)
        setMetaInfo({
          provider: effectiveProvider,
          latency: dur,
          tokens: '0',
        })
        return
      }

      if (streaming && res.body) {
        const reader = res.body.getReader()
        const decoder = new TextDecoder()
        let fullReasoning = ''
        let fullContent = ''
        let totalTokensEstimate = 0
        let actualTotalTokens = 0
        let sseBuffer = ''

        const renderCombined = () => {
          if (fullReasoning && fullContent) {
            return `${t('playground.lbl_reasoning')}\n${fullReasoning}\n\n${fullContent}`
          }
          if (fullReasoning) {
            return `${t('playground.lbl_reasoning_stream')}\n${fullReasoning}`
          }
          return fullContent
        }

        const processLine = (rawLine: string) => {
          const trimmed = rawLine.trim()
          if (!trimmed.startsWith('data:')) return
          const dataStr = trimmed.slice(5).trim()
          if (!dataStr || dataStr === '[DONE]') return

          try {
            const parsed = JSON.parse(dataStr)
            const sseUsage = parsed.usage || parsed.response?.usage
            if (sseUsage && typeof sseUsage.total_tokens === 'number' && sseUsage.total_tokens > 0) {
              actualTotalTokens = sseUsage.total_tokens
            }

            let deltaReasoning = ''
            let deltaText = ''
            if (parsed.choices && parsed.choices[0]?.delta) {
              const d = parsed.choices[0].delta
              if (d.reasoning_content) deltaReasoning = d.reasoning_content
              if (d.content) deltaText = d.content
            } else if (
              (parsed.type === 'response.reasoning_summary_text.delta' ||
                parsed.type === 'response.reasoning_text.delta') &&
              parsed.delta
            ) {
              deltaReasoning = parsed.delta
            } else if (parsed.type === 'response.output_text.delta' && parsed.delta) {
              deltaText = parsed.delta
            } else if (parsed.output?.text) {
              deltaText = parsed.output.text
            } else if (parsed.error?.message) {
              deltaText = t('playground.err_upstream', { msg: parsed.error.message })
            } else if (parsed.type === 'response.failed' && parsed.response?.error?.message) {
              deltaText = t('playground.err_upstream', { msg: parsed.response.error.message })
            }

            if (deltaReasoning || deltaText) {
              fullReasoning += deltaReasoning
              fullContent += deltaText
              setOutput(renderCombined())
              totalTokensEstimate += Math.ceil((deltaReasoning.length + deltaText.length) / 3)
            }
          } catch {
            // ignore incomplete JSON line
          }
        }

        while (true) {
          const { done, value } = await reader.read()
          if (done) {
            sseBuffer += decoder.decode()
            if (sseBuffer.trim()) {
              for (const line of sseBuffer.split('\n')) {
                processLine(line)
              }
            }
            break
          }

          sseBuffer += decoder.decode(value, { stream: true })
          const lines = sseBuffer.split('\n')
          sseBuffer = lines.pop() || ''

          for (const line of lines) {
            processLine(line)
          }
        }

        const dur = formatElapsedMs(Date.now() - startTime)
        setMetaInfo({
          provider: effectiveProvider,
          latency: dur,
          tokens:
            actualTotalTokens > 0
              ? actualTotalTokens.toLocaleString()
              : `~${totalTokensEstimate + Math.ceil(prompt.length / 3)}`,
        })
      } else {
        const data = await res.json()
        let resultText = ''
        const msg = data.choices?.[0]?.message
        if (msg && (msg.content || msg.reasoning_content)) {
          if (msg.reasoning_content && msg.content) {
            resultText = `${t('playground.lbl_reasoning')}\n${msg.reasoning_content}\n\n${msg.content}`
          } else {
            resultText = msg.content || `${t('playground.lbl_reasoning')}\n${msg.reasoning_content}`
          }
        } else if (Array.isArray(data.output)) {
          const texts: string[] = []
          for (const item of data.output) {
            if (Array.isArray(item.content)) {
              for (const part of item.content) {
                if (part.text) texts.push(part.text)
              }
            }
          }
          resultText = texts.length > 0 ? texts.join('\n') : JSON.stringify(data, null, 2)
        } else if (data.output?.text) {
          resultText = data.output.text
        } else {
          resultText = JSON.stringify(data, null, 2)
        }
        setOutput(resultText)

        const dur = formatElapsedMs(Date.now() - startTime)
        const totalTok = data.usage?.total_tokens || Math.ceil((prompt.length + resultText.length) / 3)
        setMetaInfo({
          provider: effectiveProvider,
          latency: dur,
          tokens: totalTok.toLocaleString(),
        })
      }
    } catch (err: any) {
      if (err.name === 'AbortError' && userAbortedRef.current) {
        return
      }
      const dur = formatElapsedMs(Date.now() - startTime)
      if (err.name === 'AbortError') {
        setOutput(t('playground.err_timeout'))
      } else {
        setOutput(t('playground.err_request', { msg: err.message || t('playground.err_network_lost') }))
      }
      setMetaInfo({
        provider: effectiveProvider,
        latency: dur,
        tokens: '0',
      })
    } finally {
      clearTimeout(timer)
      if (abortControllerRef.current === controller) {
        abortControllerRef.current = null
      }
      setLoading(false)
    }
  }

  const handleClear = () => {
    if (abortControllerRef.current) {
      userAbortedRef.current = true
      abortControllerRef.current.abort()
      abortControllerRef.current = null
      setLoading(false)
    }
    setPrompt('')
    setOutput('')
  }

  const handleCopyOutput = async () => {
    if (!output) return
    const ok = await copyToClipboard(output)
    if (ok) {
      setCopiedOutput(true)
      setTimeout(() => setCopiedOutput(false), 2000)
    }
  }

  const handleSwitchApiTab = (nextTab: ActiveTopTab) => {
    if (abortControllerRef.current) {
      userAbortedRef.current = true
      abortControllerRef.current.abort()
      abortControllerRef.current = null
      setLoading(false)
    }
    if (activeApiTab === 'models' || nextTab === 'models') {
      setOutput('')
    }
    setActiveApiTab(nextTab)
    setPickerInitialProvider('all')
    setMultimodalInitialModel(undefined)
    setMultimodalInitialAudioSubMode(undefined)
    if (nextTab === 'chat' && selectedProvider !== 'auto') {
      const hasChatOnProv = modelsList.some((m) => !m.isRoute && m.providers.includes(selectedProvider))
      if (!hasChatOnProv) {
        setSelectedProvider('auto')
      }
    }
  }

  return (
    <div className="space-y-4 pb-8">
      <div className="flex flex-col md:flex-row md:items-center justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('playground.title')}</h2>
          <p className="text-xs text-label-slate-500 mt-0.5 truncate">{t('playground.subtitle')}</p>
        </div>

        <div
          role="tablist"
          aria-label={t('playground.title')}
          className="flex items-center p-0.5 rounded-xl bg-slate-100 border border-slate-200/60 text-xs gap-0.5 overflow-x-auto max-w-full whitespace-nowrap"
        >
          {(
            [
              { id: 'chat', label: 'Chat' },
              { id: 'image', label: t('multimodal.tab_image') },
              { id: 'audio', label: t('multimodal.tab_audio') },
              { id: 'video', label: t('multimodal.tab_video') },
              { id: 'embedding', label: t('multimodal.tab_embedding') },
              { id: 'decision', label: t('multimodal.tab_decision') },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={activeApiTab === tab.id}
              onClick={(e) => {
                handleSwitchApiTab(tab.id)
                e.currentTarget.scrollIntoView({ block: 'nearest', inline: 'nearest' })
              }}
              className={`shrink-0 px-2.5 py-1.5 rounded-lg font-medium transition-all cursor-pointer ${
                activeApiTab === tab.id
                  ? 'bg-violet-600 text-white shadow-xs font-semibold'
                  : 'text-label-slate-500 hover:text-label-slate-800'
              }`}
            >
              {tab.label}
            </button>
          ))}

          <span aria-hidden="true" className="h-4 w-px bg-slate-200/90 mx-0.5 shrink-0" />

          {(
            [
              { id: 'mcp', label: 'MCP' },
              { id: 'models', label: 'Models' },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={activeApiTab === tab.id}
              onClick={(e) => {
                handleSwitchApiTab(tab.id)
                e.currentTarget.scrollIntoView({ block: 'nearest', inline: 'nearest' })
              }}
              className={`shrink-0 px-2.5 py-1.5 rounded-lg font-medium transition-all cursor-pointer ${
                activeApiTab === tab.id
                  ? 'bg-violet-600 text-white shadow-xs font-semibold'
                  : 'text-label-slate-500 hover:text-label-slate-800'
              }`}
            >
              {tab.label}
            </button>
          ))}
        </div>
      </div>

      {activeApiTab === 'embedding' || activeApiTab === 'decision' ? (
        <EmbeddingDecisionPlayground
          key={activeApiTab}
          mode={activeApiTab}
          modelsList={allMediaModels}
          providerOptions={providerOptions}
          providerLabels={providerLabels}
          catalogLoaded={catalogLoaded}
          initialModel={multimodalInitialModel}
          initialFilterProvider={pickerInitialProvider}
          hasApiKey={hasGatewayApiKey}
          onNavigateTab={onNavigateTab}
        />
      ) : activeApiTab === 'image' || activeApiTab === 'audio' || activeApiTab === 'video' || activeApiTab === 'mcp' ? (
        <MultimodalPlayground
          mode={activeApiTab as MultimodalTabMode}
          modelsList={allMediaModels}
          providerOptions={providerOptions}
          providerLabels={providerLabels}
          catalogLoaded={catalogLoaded}
          initialModel={multimodalInitialModel}
          initialFilterProvider={pickerInitialProvider}
          initialAudioSubMode={multimodalInitialAudioSubMode}
          onNavigateTab={onNavigateTab}
        />
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
          {activeApiTab !== 'models' && (
            <div className="lg:col-span-5 bg-panel rounded-2xl border border-slate-200/80 p-4 shadow-xs space-y-4">
              <PlaygroundModelPicker
                modelsList={modelsList}
                providerOptions={providerOptions}
                providerLabels={providerLabels}
                catalogLoaded={catalogLoaded}
                model={model}
                selectedProvider={selectedProvider}
                onChangeModel={setModel}
                onChangeProvider={setSelectedProvider}
                initialFilterProvider={pickerInitialProvider}
              />

              <div className="pt-2.5 border-t border-slate-100">
                <button
                  type="button"
                  onClick={() => setParamsExpanded((v) => !v)}
                  className="w-full flex items-center justify-between gap-2 text-xs text-label-slate-700 hover:text-label-slate-900 cursor-pointer"
                >
                  <span className="font-semibold shrink-0">{t('playground.lbl_parameters')}</span>
                  <span className="flex items-center gap-1.5 text-[11px] font-mono text-label-slate-400 truncate">
                    <span>Temp {temperature}</span>
                    <span>·</span>
                    <span>Max {maxTokens}</span>
                    <span>·</span>
                    <span>{streaming ? 'Stream' : 'Sync'}</span>
                    <ChevronDown className={`w-3.5 h-3.5 text-label-slate-400 shrink-0 transition-transform ${paramsExpanded ? 'rotate-180' : ''}`} />
                  </span>
                </button>

                {paramsExpanded && (
                  <div className="mt-3 space-y-3">
                    <div>
                      <div className="flex items-center justify-between text-xs mb-1">
                        <span className="text-label-slate-500">{t('playground.param_temperature')}</span>
                        <span className="font-mono font-semibold text-label-slate-800">{temperature}</span>
                      </div>
                      <input
                        type="range"
                        min="0"
                        max="1"
                        step="0.1"
                        value={temperature}
                        onChange={(e) => setTemperature(parseFloat(e.target.value))}
                        className="w-full accent-violet-600 cursor-pointer"
                      />
                    </div>

                    <div>
                      <div className="flex items-center justify-between text-xs mb-1">
                        <span className="text-label-slate-500">{t('playground.param_max_tokens')}</span>
                        <span className="font-mono font-semibold text-label-slate-800">{maxTokens}</span>
                      </div>
                      <input
                        type="range"
                        min="256"
                        max="32768"
                        step="256"
                        value={maxTokens}
                        onChange={(e) => setMaxTokens(parseInt(e.target.value, 10))}
                        className="w-full accent-violet-600 cursor-pointer"
                      />
                    </div>

                    <div className="flex items-center justify-between text-xs pt-1">
                      <span className="text-label-slate-500">{t('playground.param_streaming')}</span>
                      <label className="relative inline-flex items-center cursor-pointer">
                        <input
                          type="checkbox"
                          checked={streaming}
                          onChange={(e) => setStreaming(e.target.checked)}
                          className="sr-only peer"
                        />
                        <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600"></div>
                      </label>
                    </div>
                  </div>
                )}
              </div>
            </div>
          )}

          <div
            className={`${activeApiTab === 'models' ? 'lg:col-span-12' : 'lg:col-span-7'
              } bg-panel rounded-2xl border border-slate-200/80 p-5 shadow-xs flex flex-col justify-between space-y-4 min-h-[460px]`}
          >
            {catalogLoaded && activeApiTab !== 'models' && statusCounts.available === 0 ? (
              <div className="my-auto py-8 px-4 text-center">
                <div className="max-w-lg mx-auto space-y-4">
                  <div className="w-11 h-11 rounded-2xl bg-violet-50/90 dark:bg-violet-500/15 border border-violet-200/75 dark:border-violet-400/25 flex items-center justify-center mx-auto">
                    {activeUnverifiedProviders.length > 0 ? (
                      <Wifi className="w-5 h-5 text-label-violet-600" />
                    ) : (
                      <Sparkles className="w-5 h-5 text-label-violet-600" />
                    )}
                  </div>
                  <div className="space-y-1.5">
                    <h3 className="text-sm font-semibold text-label-slate-900">
                      {activeUnverifiedProviders.length > 0
                        ? t('playground.empty_need_verify_title')
                        : t('playground.empty_no_ready_title')}
                    </h3>
                    <p className="text-xs text-label-slate-500 leading-relaxed">
                      {activeUnverifiedProviders.length > 0
                        ? t('playground.empty_need_verify_desc', { count: activeUnverifiedProviders.length })
                        : t('playground.empty_no_ready_desc')}
                    </p>
                    {verifyNotice && (
                      <p className="text-xs text-label-amber-700 font-medium pt-1">{verifyNotice}</p>
                    )}
                  </div>
                  <div className="flex items-center justify-center gap-2 flex-wrap">
                    {activeUnverifiedProviders.length > 0 ? (
                      <>
                        <button
                          type="button"
                          disabled={quickVerifying}
                          onClick={() => void handleQuickVerify()}
                          className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-60"
                        >
                          {quickVerifying ? (
                            <Loader2 className="w-3.5 h-3.5 animate-spin" />
                          ) : (
                            <Wifi className="w-3.5 h-3.5" />
                          )}
                          <span>{quickVerifying ? t('common.testing') : t('setup.action_verify_now')}</span>
                        </button>
                        {onNavigateTab && (
                          <button
                            type="button"
                            onClick={() => onNavigateTab('providers', { selectedId: activeUnverifiedProviders[0] })}
                            className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 text-label-slate-700 text-xs font-medium transition-all cursor-pointer shadow-2xs"
                          >
                            <span>{t('setup.action_models')}</span>
                          </button>
                        )}
                      </>
                    ) : (
                      <>
                        {onNavigateTab && (
                          <button
                            type="button"
                            onClick={() => onNavigateTab('providers', { action: 'add' })}
                            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                          >
                            <Plus className="w-3.5 h-3.5" />
                            <span>{t('providers.add_upstream')}</span>
                          </button>
                        )}
                        {onOpenCloudImport && (
                          <button
                            type="button"
                            onClick={() => onOpenCloudImport('catalog')}
                            className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 text-label-slate-700 text-xs font-medium transition-all cursor-pointer shadow-2xs"
                          >
                            <Cloud className="w-3.5 h-3.5 text-label-slate-500" />
                            <span>{t('providers.empty_cloud_import')}</span>
                          </button>
                        )}
                        {hasDisabledProviders && onNavigateTab && (
                          <button
                            type="button"
                            onClick={() => onNavigateTab('providers')}
                            className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 text-label-slate-700 text-xs font-medium transition-all cursor-pointer shadow-2xs"
                          >
                            <span>{t('setup.action_existing_channels')}</span>
                          </button>
                        )}
                      </>
                    )}
                  </div>
                  {activeUnverifiedProviders.length === 0 && (
                    <FreeProviderQuickBar campaign="playground_empty_guide" compact className="text-left" />
                  )}
                </div>
              </div>
            ) : (
              <>
                <div className="flex flex-col flex-1">
                  <div className="flex flex-wrap items-center justify-between gap-2.5 pb-3">
                    {activeApiTab !== 'models' ? (
                      <div className="flex items-center gap-2.5">
                        <div
                          role="group"
                          aria-label="Chat API protocol"
                          className="inline-flex items-center p-0.5 rounded-lg bg-slate-100 border border-slate-200/70 text-[11px]"
                        >
                          <button
                            type="button"
                            onClick={() => setChatProtocol('chat')}
                            title="POST /v1/chat/completions"
                            className={`px-2.5 py-1 rounded-md font-medium transition-all cursor-pointer ${
                              chatProtocol === 'chat'
                                ? 'bg-panel text-label-violet-700 font-semibold shadow-2xs'
                                : 'text-label-slate-500 hover:text-label-slate-800'
                            }`}
                          >
                            Chat
                          </button>
                          <button
                            type="button"
                            onClick={() => setChatProtocol('responses')}
                            title="POST /v1/responses"
                            className={`px-2.5 py-1 rounded-md font-medium transition-all cursor-pointer ${
                              chatProtocol === 'responses'
                                ? 'bg-panel text-label-violet-700 font-semibold shadow-2xs'
                                : 'text-label-slate-500 hover:text-label-slate-800'
                            }`}
                          >
                            Responses
                          </button>
                        </div>
                        <span className="hidden sm:inline text-[11px] text-label-slate-400">
                          {t('playground.shortcut_send_hint')}
                        </span>
                      </div>
                    ) : (
                      <span />
                    )}

                    <div className="flex items-center gap-2.5">
                      <button
                        type="button"
                        onClick={handleClear}
                        className="px-3.5 py-1.5 rounded-xl border border-slate-200 hover:bg-slate-50 text-xs font-medium text-label-slate-700 transition-colors shadow-xs cursor-pointer"
                      >
                        {t('playground.btn_clear')}
                      </button>
                      {loading && activeApiTab !== 'models' ? (
                        <button
                          type="button"
                          onClick={handleStop}
                          className="flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-rose-600 hover:bg-rose-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                        >
                          <Square className="w-3 h-3 fill-current" />
                          <span>{t('playground.btn_stop')}</span>
                        </button>
                      ) : (
                        <button
                          data-tour="playground-hint"
                          type="button"
                          onClick={handleSend}
                          disabled={loading}
                          className="flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
                        >
                          <Send className="w-3.5 h-3.5" />
                          <span>{loading ? t('common.sending') : t('playground.btn_send')}</span>
                        </button>
                      )}
                    </div>
                  </div>

                  {activeApiTab === 'models' ? (
                    <div className="mb-4 p-3.5 rounded-xl border border-slate-200 bg-slate-50/70 text-xs text-label-slate-600 font-mono flex items-center justify-between gap-3 flex-wrap">
                      <span>GET /v1/models</span>
                      <span className="text-[11px] text-label-slate-400 font-sans">{t('playground.models_endpoint_hint')}</span>
                    </div>
                  ) : (
                    <div className="mb-4">
                      <textarea
                        value={prompt}
                        onChange={(e) => setPrompt(e.target.value)}
                        onKeyDown={(e) => {
                          if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                            e.preventDefault()
                            void handleSend()
                          }
                        }}
                        placeholder={t('playground.input_placeholder')}
                        rows={3}
                        className="w-full p-3.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none font-sans"
                      />
                    </div>
                  )}

                  <div className="p-4 rounded-xl bg-violet-50/30 border border-violet-100 space-y-3 min-h-[260px] flex-1">
                    <div className="flex items-start gap-3">
                      <div className="w-7 h-7 rounded-lg bg-violet-600 text-white flex items-center justify-center shrink-0 shadow-xs">
                        <Sparkles className="w-3.5 h-3.5" />
                      </div>
                      <div className="space-y-1.5 flex-1 overflow-hidden">
                        <div className="flex items-center justify-between gap-2">
                          <div className="flex items-center gap-2 min-w-0">
                            <span className="font-bold text-label-slate-800 text-xs font-mono truncate">
                              {activeApiTab === 'models' ? '/v1/models' : model || 'auto'}
                            </span>
                            <span className="text-[10px] text-label-slate-400 font-sans font-medium">
                              {t('playground.role_assistant')}
                            </span>
                          </div>
                          {output && (
                            <button
                              type="button"
                              onClick={handleCopyOutput}
                              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border border-slate-200 bg-panel hover:bg-slate-50 text-[11px] font-medium text-label-slate-600 transition-colors cursor-pointer shrink-0"
                              title={t('playground.btn_copy_output')}
                            >
                              {copiedOutput ? (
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
                          )}
                        </div>
                        <div className="text-xs text-label-slate-700 leading-relaxed font-sans whitespace-pre-wrap select-text max-h-72 overflow-y-auto pr-2">
                          {output || (
                            <span className="text-label-slate-400 italic">
                              {loading ? t('playground.thinking') : t('playground.empty_output')}
                            </span>
                          )}
                        </div>
                      </div>
                    </div>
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
              </>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
