import React, { useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  Image as ImageIcon,
  Volume2,
  Mic,
  Music,
  Video,
  Plug,
  Play,
  Loader2,
  Download,
  Copy,
  Check,
  RefreshCw,
  Upload,
  AlertCircle,
  Clock,
  Sparkles,
  ChevronDown,
  ChevronUp,
  Code2,
  ZoomIn,
  ZoomOut,
  X,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, MediaTask, MCPAgentStatusResponse, MCPToolDefinition } from '../api'
import { getModelCategoryInfo } from './ProviderModelSelector'
import { getProviderIcon } from './ProviderIcons'
import { PlaygroundModelPicker, PlaygroundModelOption } from './PlaygroundModelPicker'
import { copyToClipboard } from '../utils/clipboard'
import { formatElapsedMs } from '../utils/latency'
import { buildMultimodalCurl, CurlModality, multimodalEndpointPath } from '../utils/multimodalCurl'
import { getProviderDisplayName } from '../utils/providerDisplay'

export type MultimodalTabMode = 'image' | 'audio' | 'video' | 'mcp'

interface MultimodalPlaygroundProps {
  mode: MultimodalTabMode
  modelsList: PlaygroundModelOption[]
  providerOptions: string[]
  providerLabels: Record<string, string>
  catalogLoaded?: boolean
  initialModel?: string
  initialFilterProvider?: string
  initialAudioSubMode?: 'tts' | 'stt' | 'music'
  onNavigateTab?: (tab: string, extra?: any) => void
}

const formatTaskTime = (unixSec?: number) => {
  if (!unixSec) return ''
  try {
    return new Date(unixSec * 1000).toLocaleString()
  } catch {
    return ''
  }
}

const safeMediaHref = (raw?: string): string => {
  const s = (raw || '').trim()
  if (!s) return ''
  if (s.startsWith('/') && !s.startsWith('//')) return s
  const lower = s.toLowerCase()
  if (lower.startsWith('data:image/svg')) return ''
  if (
    lower.startsWith('http://') ||
    lower.startsWith('https://') ||
    lower.startsWith('blob:') ||
    lower.startsWith('data:image/') ||
    lower.startsWith('data:audio/') ||
    lower.startsWith('data:video/')
  ) {
    return s
  }
  return ''
}

const extFromMime = (mime?: string, fallback = 'png'): string => {
  const clean = (mime || '').split(';')[0].trim().toLowerCase()
  switch (clean) {
    case 'image/jpeg':
    case 'image/jpg':
      return 'jpg'
    case 'image/png':
      return 'png'
    case 'image/webp':
      return 'webp'
    case 'image/gif':
      return 'gif'
    case 'image/svg+xml':
      return 'svg'
    case 'audio/mpeg':
    case 'audio/mp3':
      return 'mp3'
    case 'audio/wav':
    case 'audio/x-wav':
      return 'wav'
    case 'audio/ogg':
      return 'ogg'
    case 'audio/flac':
      return 'flac'
    case 'video/mp4':
      return 'mp4'
    case 'video/webm':
      return 'webm'
    default: {
      const sub = clean.split('/')[1]?.replace(/[^a-z0-9]/g, '')
      return sub || fallback
    }
  }
}

export const MultimodalPlayground: React.FC<MultimodalPlaygroundProps> = ({
  mode,
  modelsList,
  providerOptions,
  providerLabels,
  catalogLoaded = true,
  initialModel,
  initialFilterProvider,
  initialAudioSubMode,
  onNavigateTab,
}) => {
  const { t } = useTranslation()
  const formatProv = (name?: string) => getProviderDisplayName(providerLabels, name)
  const formatProvModel = (prov?: string, mdl?: string, fallback?: string) => {
    const p = prov ? formatProv(prov) : ''
    if (mdl) return `${p || 'auto'} / ${mdl}`
    return p || fallback || 'auto'
  }
  const [selectedModel, setSelectedModel] = useState<string>(initialModel || 'auto')
  const [selectedProvider, setSelectedProvider] = useState<string>('auto')
  const [paramsExpanded, setParamsExpanded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [metaInfo, setMetaInfo] = useState<{ provider: string; latency: string; detail: string }>({
    provider: 'auto',
    latency: '-',
    detail: '',
  })
  const [copied, setCopied] = useState<string>('')
  const [rawOutputJSON, setRawOutputJSON] = useState<string>('')
  const [showRawJSON, setShowRawJSON] = useState<boolean>(false)
  const [elapsedSec, setElapsedSec] = useState(0)
  const [lightboxImage, setLightboxImage] = useState<{ src: string; alt: string; downloadName: string } | null>(null)
  const [lightboxZoomed, setLightboxZoomed] = useState(false)
  const [videoPlaybackError, setVideoPlaybackError] = useState<string>('')

  // Image state
  const [imgPrompt, setImgPrompt] = useState('A minimalist ceramic coffee cup on a sunlit oak desk, studio photography')
  const [imgNegative, setImgNegative] = useState('')
  const [imgSize, setImgSize] = useState('1024x1024')
  const [imgAspect, setImgAspect] = useState('1:1')
  const [imgCount, setImgCount] = useState(1)
  const [imgQuality, setImgQuality] = useState('')
  const [imgStyle, setImgStyle] = useState('')
  const [imgBackground, setImgBackground] = useState('')
  const [imgOutputFormat, setImgOutputFormat] = useState('')
  const [imgSeed, setImgSeed] = useState('')
  const [imgRefUrl, setImgRefUrl] = useState('')
  const [imgResults, setImgResults] = useState<{ url?: string; b64_json?: string; mime_type?: string; revised_prompt?: string }[]>([])

  // Audio state
  const [audioSubMode, setAudioSubMode] = useState<'tts' | 'stt' | 'music'>(initialAudioSubMode || 'tts')
  const [ttsText, setTtsText] = useState('Hello from OpenLapwing local multimodal gateway.')
  const [ttsVoice, setTtsVoice] = useState('')
  const [ttsFormat, setTtsFormat] = useState('mp3')
  const [ttsSpeed, setTtsSpeed] = useState(1)
  const [ttsLanguage, setTtsLanguage] = useState('')
  const [ttsInstructions, setTtsInstructions] = useState('')
  const [audioBlobUrl, setAudioBlobUrl] = useState<string>('')
  const [audioDownloadName, setAudioDownloadName] = useState<string>('speech.mp3')
  const prevBlobUrlRef = useRef<string>('')
  const requestSeqRef = useRef<number>(0)
  const mountedRef = useRef<boolean>(true)

  // STT state
  const [sttFile, setSttFile] = useState<File | null>(null)
  const [sttUrl, setSttUrl] = useState('')
  const [sttLang, setSttLang] = useState('')
  const [sttFormat, setSttFormat] = useState('json')
  const [sttTemp, setSttTemp] = useState('')
  const [sttPrompt, setSttPrompt] = useState('')
  const [sttResult, setSttResult] = useState('')

  // Music state
  const [musicPrompt, setMusicPrompt] = useState('Warm lo-fi piano and soft vinyl crackle for late night coding')
  const [musicNegative, setMusicNegative] = useState('')
  const [musicTitle, setMusicTitle] = useState('')
  const [musicStyle, setMusicStyle] = useState('')
  const [musicDuration, setMusicDuration] = useState('')
  const [musicSampleCount, setMusicSampleCount] = useState(1)
  const [musicSeed, setMusicSeed] = useState('')
  const [musicLyrics, setMusicLyrics] = useState('')
  const [musicInstrumental, setMusicInstrumental] = useState(true)

  // Video & async tasks state
  const [videoPrompt, setVideoPrompt] = useState('Slow drone shot over misty pine mountains at sunrise, cinematic 4k')
  const [videoNegative, setVideoNegative] = useState('')
  const [videoAspect, setVideoAspect] = useState('16:9')
  const [videoDuration, setVideoDuration] = useState(5)
  const [videoResolution, setVideoResolution] = useState('720p')
  const [videoSize, setVideoSize] = useState('')
  const [videoSeed, setVideoSeed] = useState('')
  const [videoImageUrl, setVideoImageUrl] = useState('')
  const [videoLastFrameUrl, setVideoLastFrameUrl] = useState('')
  const [extraJson, setExtraJson] = useState('')
  const [activeTask, setActiveTask] = useState<MediaTask | null>(null)
  const [recentTasks, setRecentTasks] = useState<MediaTask[]>([])
  const [refreshingTask, setRefreshingTask] = useState(false)

  // MCP debugger state
  const [mcpStatus, setMcpStatus] = useState<MCPAgentStatusResponse | null>(null)
  const [mcpTool, setMcpTool] = useState<string>('list_models')
  const [mcpArgsText, setMcpArgsText] = useState<string>('{\n  "modality": "image"\n}')
  const [mcpResult, setMcpResult] = useState<string>('')
  const [mcpParsed, setMcpParsed] = useState<any>(null)
  const [mcpShowRawJSON, setMcpShowRawJSON] = useState<boolean>(false)
  const [mcpSnippetTab, setMcpSnippetTab] = useState<'claude' | 'codex' | 'opencode' | 'cursor' | 'stdio'>('claude')

  const revokeAudioUrl = () => {
    if (prevBlobUrlRef.current) {
      URL.revokeObjectURL(prevBlobUrlRef.current)
      prevBlobUrlRef.current = ''
    }
  }

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      requestSeqRef.current++
      revokeAudioUrl()
    }
  }, [])

  const targetModality = useMemo(() => {
    if (mode === 'image') return 'image'
    if (mode === 'video') return 'video'
    if (mode === 'audio') {
      if (audioSubMode === 'stt') return 'audio_stt'
      if (audioSubMode === 'music') return 'music'
      return 'audio_tts'
    }
    return ''
  }, [mode, audioSubMode, initialModel])

  const filteredModels = useMemo(() => {
    if (!targetModality) return []
    return modelsList.filter((m) => {
      if (m.isAuto) return true
      if (m.isRoute) {
        if (m.modalities && m.modalities.length > 0) return m.modalities.includes(targetModality)
        if (m.modality) return m.modality === targetModality
        return true
      }
      const mod = m.modality || (() => {
        const t = getModelCategoryInfo(m.id).type
        if (t === 'tts') return 'audio_tts'
        if (t === 'transcribe') return 'audio_stt'
        return t
      })()
      return mod === targetModality
    })
  }, [modelsList, targetModality])

  useEffect(() => {
    if (initialAudioSubMode && mode === 'audio') {
      setAudioSubMode(initialAudioSubMode)
    }
  }, [initialAudioSubMode, mode])

  useEffect(() => {
    let cancelled = false
    void api.getMCPStatus().then((res) => {
      if (!cancelled && res) {
        setMcpStatus(res)
        if (res.tools?.length) {
          setMcpTool((cur) => (res.tools.some((tool) => tool.name === cur) ? cur : res.tools[0].name))
        }
      }
    }).catch(() => { })
    return () => {
      cancelled = true
    }
  }, [])

  useEffect(() => {
    let cancelled = false
    requestSeqRef.current++
    setLoading(false)
    setError('')
    setVideoPlaybackError('')
    setActiveTask(null)
    setRecentTasks([])
    revokeAudioUrl()
    setAudioBlobUrl('')
    const matchedInitial = initialModel
      ? filteredModels.find((m) => m.id === initialModel)
      : undefined
    const nextModel = matchedInitial && initialModel ? initialModel : 'auto'
    setSelectedModel(nextModel)
    if (
      initialFilterProvider &&
      initialFilterProvider !== 'all' &&
      nextModel !== 'auto' &&
      !matchedInitial?.isRoute &&
      (!matchedInitial || matchedInitial.providers.includes(initialFilterProvider))
    ) {
      setSelectedProvider(initialFilterProvider)
    } else {
      setSelectedProvider('auto')
    }
    setParamsExpanded(false)
    setExtraJson('')
    setRawOutputJSON('')
    setShowRawJSON(false)
    setMetaInfo({
      provider: mode === 'mcp' ? 'mcp' : 'auto',
      latency: '-',
      detail: '',
    })
    if (mode === 'video') {
      void api.listMediaTasks('video', 15).then((res) => {
        if (!cancelled && res?.items) setRecentTasks(res.items)
      }).catch(() => { })
    }
    if (mode === 'audio' && audioSubMode === 'music') {
      void api.listMediaTasks('music', 10).then((res) => {
        if (!cancelled && res?.items) setRecentTasks(res.items)
      }).catch(() => { })
    }
    if (mode === 'mcp') {
      void api.getMCPStatus().then((res) => {
        if (!cancelled && res) {
          setMcpStatus(res)
          if (res.tools?.length && !res.tools.some((tool) => tool.name === mcpTool)) {
            setMcpTool(res.tools[0].name)
          }
        }
      }).catch(() => { })
    }
    return () => {
      cancelled = true
    }
  }, [mode, audioSubMode, initialModel, initialFilterProvider])

  // Visibility-aware polling strictly while an async task on screen is non-terminal.
  useEffect(() => {
    if (!activeTask || activeTask.status === 'completed' || activeTask.status === 'failed') return
    if (activeTask.modality && targetModality && activeTask.modality !== targetModality) return
    if (mode !== 'video' && !(mode === 'audio' && (audioSubMode === 'music' || audioSubMode === 'tts')) && mode !== 'image') return
    let cancelled = false
    const taskId = activeTask.id
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return
      void api.getPlaygroundTask(taskId).then((updated) => {
        if (cancelled || !updated) return
        setActiveTask((cur) => (cur && cur.id === taskId ? updated : cur))
        setMetaInfo((prev) => ({
          ...prev,
          provider: updated.model
            ? formatProvModel(updated.provider, updated.model)
            : updated.provider
              ? formatProv(updated.provider)
              : prev.provider,
          detail: updated.status || prev.detail,
        }))
        setRawOutputJSON(summarizeForJSONView(updated))
        setRecentTasks((prev) => [updated, ...prev.filter((t) => t.id !== updated.id)].slice(0, 15))
      }).catch(() => { })
    }, 3000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [activeTask, mode, audioSubMode, targetModality])

  useEffect(() => {
    if (!loading) {
      setElapsedSec(0)
      return
    }
    const startedAt = Date.now()
    setElapsedSec(0)
    const timer = window.setInterval(() => {
      setElapsedSec((Date.now() - startedAt) / 1000)
    }, 100)
    return () => window.clearInterval(timer)
  }, [loading])

  useEffect(() => {
    if (!lightboxImage) return
    setLightboxZoomed(false)
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setLightboxImage(null)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [lightboxImage])

  const markCopied = async (key: string, text: string) => {
    if (await copyToClipboard(text)) {
      setCopied(key)
      setTimeout(() => setCopied(''), 1800)
    }
  }

  const summarizeForJSONView = (obj: any): string => {
    return JSON.stringify(
      obj,
      (k, v) => {
        if (k === 'b64_json' && typeof v === 'string' && v.length > 160) {
          return `<base64: ${v.length} chars>`
        }
        return v
      },
      2
    )
  }

  const refreshTaskNow = async (taskId: string) => {
    setRefreshingTask(true)
    try {
      const updated = await api.getPlaygroundTask(taskId)
      setActiveTask(updated)
      setVideoPlaybackError('')
      setMetaInfo((prev) => ({
        ...prev,
        provider: updated.model
          ? formatProvModel(updated.provider, updated.model)
          : updated.provider
            ? formatProv(updated.provider)
            : prev.provider,
        detail: updated.status || prev.detail,
      }))
      setRawOutputJSON(summarizeForJSONView(updated))
      setRecentTasks((prev) => [updated, ...prev.filter((it) => it.id !== updated.id)].slice(0, 15))
    } catch (e: any) {
      setError(e?.message || 'Failed to refresh task')
    } finally {
      setRefreshingTask(false)
    }
  }

  const parseOptionalInt = (raw: string): number | undefined => {
    const trimmed = raw.trim()
    if (!trimmed) return undefined
    const n = Number(trimmed)
    return Number.isFinite(n) ? Math.trunc(n) : undefined
  }

  const parseOptionalFloat = (raw: string): number | undefined => {
    const trimmed = raw.trim()
    if (!trimmed) return undefined
    const n = Number(trimmed)
    return Number.isFinite(n) ? n : undefined
  }

  const parseExtraJSON = (): { value?: Record<string, any>; error?: string } => {
    const trimmed = extraJson.trim()
    if (!trimmed) return {}
    try {
      const parsed = JSON.parse(trimmed)
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        return { error: t('multimodal.extra_json_invalid') }
      }
      return { value: parsed }
    } catch {
      return { error: t('multimodal.extra_json_invalid') }
    }
  }

  const resolvePendingFooterProvider = (): string => {
    if (selectedProvider !== 'auto') {
      return selectedModel !== 'auto' ? `${formatProv(selectedProvider)} / ${selectedModel}` : formatProv(selectedProvider)
    }
    if (selectedModel !== 'auto') {
      const matched = filteredModels.find((m) => m.id === selectedModel)
      if (matched && !matched.isRoute && matched.providers.length === 1 && matched.providers[0] !== 'auto') {
        return `${formatProv(matched.providers[0])} / ${selectedModel}`
      }
      return selectedModel
    }
    return 'auto'
  }

  const handleGenerateImage = async () => {
    if (!imgPrompt.trim() || loading) return
    const extraRes = parseExtraJSON()
    if (extraRes.error) {
      setError(extraRes.error)
      return
    }
    const reqSeq = ++requestSeqRef.current
    setLoading(true)
    setError('')
    setImgResults([])
    setActiveTask(null)
    setRawOutputJSON('')
    setShowRawJSON(false)
    setMetaInfo({ provider: resolvePendingFooterProvider(), latency: t('playground.requesting'), detail: '' })
    const start = Date.now()
    try {
      const res = await api.playgroundGenerateImages({
        prompt: imgPrompt.trim(),
        model: selectedModel === 'auto' ? undefined : selectedModel,
        target_provider: selectedProvider === 'auto' ? undefined : selectedProvider,
        n: imgCount,
        size: imgSize || undefined,
        aspect_ratio: imgAspect || undefined,
        quality: imgQuality || undefined,
        style: imgStyle || undefined,
        background: imgBackground || undefined,
        output_format: imgOutputFormat || undefined,
        seed: parseOptionalInt(imgSeed),
        negative_prompt: imgNegative.trim() || undefined,
        image_url: imgRefUrl.trim() || undefined,
        extra: extraRes.value,
      })
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      const dur = formatElapsedMs(Date.now() - start)
      const provLabel = formatProvModel(res.provider_used, res.executed_model, 'auto')
      setMetaInfo({
        provider: provLabel,
        latency: dur,
        detail: res.task ? res.task.status : `${(res.data || []).length} img`,
      })
      setRawOutputJSON(summarizeForJSONView(res))
      if (res.task) {
        setActiveTask(res.task)
      } else {
        setImgResults(res.data || [])
      }
    } catch (e: any) {
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      setError(e?.message || 'Image generation failed')
      setMetaInfo((prev) => ({ ...prev, latency: formatElapsedMs(Date.now() - start), detail: 'error' }))
    } finally {
      if (mountedRef.current && requestSeqRef.current === reqSeq) setLoading(false)
    }
  }

  const handleGenerateSpeech = async () => {
    if (!ttsText.trim() || loading) return
    const extraRes = parseExtraJSON()
    if (extraRes.error) {
      setError(extraRes.error)
      return
    }
    const reqSeq = ++requestSeqRef.current
    setLoading(true)
    setError('')
    setActiveTask(null)
    revokeAudioUrl()
    setAudioBlobUrl('')
    setRawOutputJSON('')
    setShowRawJSON(false)
    setMetaInfo({ provider: resolvePendingFooterProvider(), latency: t('playground.requesting'), detail: '' })
    const start = Date.now()
    try {
      const res = await api.playgroundGenerateSpeech({
        input: ttsText.trim(),
        model: selectedModel === 'auto' ? undefined : selectedModel,
        target_provider: selectedProvider === 'auto' ? undefined : selectedProvider,
        voice: ttsVoice.trim() || undefined,
        response_format: ttsFormat || 'mp3',
        speed: ttsSpeed > 0 ? ttsSpeed : undefined,
        language: ttsLanguage.trim() || undefined,
        instructions: ttsInstructions.trim() || undefined,
        extra: extraRes.value,
      })
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      const dur = formatElapsedMs(Date.now() - start)
      const provLabel = formatProvModel(res.provider, res.model, 'auto')
      if (res.task) {
        setActiveTask(res.task)
        setRawOutputJSON(summarizeForJSONView(res.task))
        setMetaInfo({ provider: provLabel, latency: dur, detail: res.task.status })
      } else if (res.blob) {
        const url = URL.createObjectURL(res.blob)
        if (!mountedRef.current || requestSeqRef.current !== reqSeq) {
          URL.revokeObjectURL(url)
          return
        }
        prevBlobUrlRef.current = url
        setAudioBlobUrl(url)
        const bt = (res.blob.type || '').toLowerCase()
        const actualExt = bt.includes('wav')
          ? 'wav'
          : bt.includes('mpeg') || bt.includes('mp3')
            ? 'mp3'
            : bt.includes('ogg')
              ? 'ogg'
              : bt.includes('flac')
                ? 'flac'
                : bt.includes('aac')
                  ? 'aac'
                  : bt.includes('webm')
                    ? 'webm'
                    : ttsFormat || 'mp3'
        setAudioDownloadName(`speech.${actualExt}`)
        setMetaInfo({ provider: provLabel, latency: dur, detail: `${actualExt} · ${formatBytes(res.blob.size)}` })
        setRawOutputJSON(summarizeForJSONView({
          provider: res.provider,
          model: res.model,
          content_type: res.blob.type,
          bytes: res.blob.size,
          format: actualExt,
        }))
      } else if (res.audio_url) {
        const safeAudio = safeMediaHref(res.audio_url)
        if (safeAudio) {
          setAudioBlobUrl(safeAudio)
          setAudioDownloadName(`speech.${ttsFormat || 'mp3'}`)
        }
        setMetaInfo({ provider: provLabel, latency: dur, detail: ttsFormat || 'audio' })
        setRawOutputJSON(summarizeForJSONView({
          provider: res.provider,
          model: res.model,
          audio_url: res.audio_url,
        }))
      }
    } catch (e: any) {
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      setError(e?.message || 'Speech synthesis failed')
      setMetaInfo((prev) => ({ ...prev, latency: formatElapsedMs(Date.now() - start), detail: 'error' }))
    } finally {
      if (mountedRef.current && requestSeqRef.current === reqSeq) setLoading(false)
    }
  }

  const handleTranscribe = async () => {
    if ((!sttFile && !sttUrl.trim()) || loading) return
    const reqSeq = ++requestSeqRef.current
    setLoading(true)
    setError('')
    setSttResult('')
    setRawOutputJSON('')
    setShowRawJSON(false)
    setMetaInfo({ provider: resolvePendingFooterProvider(), latency: t('playground.requesting'), detail: '' })
    const start = Date.now()
    try {
      const fd = new FormData()
      if (sttFile) fd.append('file', sttFile)
      if (sttUrl.trim()) fd.append('audio_url', sttUrl.trim())
      if (selectedModel !== 'auto') fd.append('model', selectedModel)
      if (selectedProvider !== 'auto') fd.append('target_provider', selectedProvider)
      if (sttLang.trim()) fd.append('language', sttLang.trim())
      if (sttFormat && sttFormat !== 'json') fd.append('response_format', sttFormat)
      const parsedTemp = parseOptionalFloat(sttTemp)
      if (parsedTemp !== undefined) fd.append('temperature', String(parsedTemp))
      if (sttPrompt.trim()) fd.append('prompt', sttPrompt.trim())
      const res = await api.playgroundTranscribeAudio(fd)
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      const dur = formatElapsedMs(Date.now() - start)
      const provLabel = formatProvModel(res.provider_used, res.executed_model, 'auto')
      setMetaInfo({ provider: provLabel, latency: dur, detail: `${(res.text || '').length} chars` })
      setSttResult(res.text || '')
      setRawOutputJSON(summarizeForJSONView(res))
    } catch (e: any) {
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      setError(e?.message || 'Audio transcription failed')
      setMetaInfo((prev) => ({ ...prev, latency: formatElapsedMs(Date.now() - start), detail: 'error' }))
    } finally {
      if (mountedRef.current && requestSeqRef.current === reqSeq) setLoading(false)
    }
  }

  const handleGenerateMusic = async () => {
    if (!musicPrompt.trim() || loading) return
    const extraRes = parseExtraJSON()
    if (extraRes.error) {
      setError(extraRes.error)
      return
    }
    const reqSeq = ++requestSeqRef.current
    setLoading(true)
    setError('')
    setActiveTask(null)
    revokeAudioUrl()
    setAudioBlobUrl('')
    setRawOutputJSON('')
    setShowRawJSON(false)
    setMetaInfo({
      provider: resolvePendingFooterProvider(),
      latency: t('playground.requesting'),
      detail: '',
    })
    const start = Date.now()
    try {
      const res = await api.playgroundGenerateMusic({
        prompt: musicPrompt.trim(),
        negative_prompt: musicNegative.trim() || undefined,
        title: musicTitle.trim() || undefined,
        style: musicStyle.trim() || undefined,
        lyrics: musicLyrics.trim() || undefined,
        instrumental: musicInstrumental,
        duration: parseOptionalInt(musicDuration),
        sample_count: musicSampleCount > 1 ? musicSampleCount : undefined,
        seed: parseOptionalInt(musicSeed),
        model: selectedModel === 'auto' ? undefined : selectedModel,
        target_provider: selectedProvider === 'auto' ? undefined : selectedProvider,
        extra: extraRes.value,
      })
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      const dur = formatElapsedMs(Date.now() - start)
      const provLabel = formatProvModel(res.provider_used, res.executed_model, 'auto')
      setMetaInfo({
        provider: provLabel,
        latency: dur,
        detail: res.task ? res.task.status : res.format || 'audio',
      })
      setRawOutputJSON(summarizeForJSONView(res))
      if (res.task) {
        setActiveTask(res.task)
        setRecentTasks((prev) => [res.task!, ...prev.filter((it) => it.id !== res.task!.id)].slice(0, 10))
      } else if (res.b64_json) {
        const ct = res.content_type || 'audio/wav'
        const bin = atob(res.b64_json)
        const bytes = new Uint8Array(bin.length)
        for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
        const url = URL.createObjectURL(new Blob([bytes], { type: ct }))
        if (!mountedRef.current || requestSeqRef.current !== reqSeq) {
          URL.revokeObjectURL(url)
          return
        }
        prevBlobUrlRef.current = url
        setAudioBlobUrl(url)
        setAudioDownloadName(`music.${res.format || extFromMime(ct, 'wav')}`)
        setMetaInfo({ provider: provLabel, latency: dur, detail: `${res.format || extFromMime(ct, 'wav')} · ${formatBytes(bytes.byteLength)}` })
      } else if (res.audio_url) {
        const safeAudio = safeMediaHref(res.audio_url)
        if (safeAudio) {
          setAudioBlobUrl(safeAudio)
          setAudioDownloadName(`music.${extFromMime(res.content_type, 'mp3')}`)
        }
      }
    } catch (e: any) {
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      setError(e?.message || 'Music generation failed')
      setMetaInfo((prev) => ({ ...prev, latency: formatElapsedMs(Date.now() - start), detail: 'error' }))
    } finally {
      if (mountedRef.current && requestSeqRef.current === reqSeq) setLoading(false)
    }
  }

  const handleGenerateVideo = async () => {
    if (!videoPrompt.trim() || loading) return
    const extraRes = parseExtraJSON()
    if (extraRes.error) {
      setError(extraRes.error)
      return
    }
    const reqSeq = ++requestSeqRef.current
    setLoading(true)
    setError('')
    setRawOutputJSON('')
    setShowRawJSON(false)
    setVideoPlaybackError('')
    setMetaInfo({
      provider: resolvePendingFooterProvider(),
      latency: t('playground.requesting'),
      detail: '',
    })
    const start = Date.now()
    try {
      const task = await api.playgroundCreateVideo({
        modality: 'video',
        prompt: videoPrompt.trim(),
        negative_prompt: videoNegative.trim() || undefined,
        aspect_ratio: videoAspect || undefined,
        size: videoSize.trim() || undefined,
        duration: videoDuration > 0 ? videoDuration : undefined,
        resolution: videoResolution || undefined,
        seed: parseOptionalInt(videoSeed),
        image_url: videoImageUrl.trim() || undefined,
        last_frame_url: videoLastFrameUrl.trim() || undefined,
        model: selectedModel === 'auto' ? undefined : selectedModel,
        target_provider: selectedProvider === 'auto' ? undefined : selectedProvider,
        extra: extraRes.value,
      })
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      const dur = formatElapsedMs(Date.now() - start)
      setMetaInfo({
        provider: formatProvModel(task.provider, task.model),
        latency: dur,
        detail: task.status,
      })
      setActiveTask(task)
      setRawOutputJSON(summarizeForJSONView(task))
      setRecentTasks((prev) => [task, ...prev.filter((it) => it.id !== task.id)].slice(0, 15))
    } catch (e: any) {
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      setError(e?.message || 'Video task creation failed')
      setMetaInfo((prev) => ({ ...prev, latency: formatElapsedMs(Date.now() - start), detail: 'error' }))
    } finally {
      if (mountedRef.current && requestSeqRef.current === reqSeq) setLoading(false)
    }
  }

  const applyDefaultArgsForTool = (tool: MCPToolDefinition) => {
    setMcpTool(tool.name)
    switch (tool.name) {
      case 'list_models':
        setMcpArgsText(JSON.stringify({ modality: 'image' }, null, 2))
        break
      case 'generate_image':
        setMcpArgsText(JSON.stringify({ prompt: 'A cozy wooden desk with soft morning light', aspect_ratio: '1:1' }, null, 2))
        break
      case 'generate_speech':
        setMcpArgsText(JSON.stringify({ text: 'Hello from OpenLapwing MCP.', format: 'mp3' }, null, 2))
        break
      case 'transcribe_audio':
        setMcpArgsText(JSON.stringify({ file_path: '/path/to/audio.mp3', language: 'en' }, null, 2))
        break
      case 'generate_music':
        setMcpArgsText(JSON.stringify({ prompt: 'Warm lo-fi piano beat for focused coding', instrumental: true, duration: 30 }, null, 2))
        break
      case 'generate_video':
        setMcpArgsText(JSON.stringify({ prompt: 'Waves gently rolling onto a quiet beach at sunset', aspect_ratio: '16:9', duration: 5 }, null, 2))
        break
      case 'get_media_task':
        setMcpArgsText(JSON.stringify({ task_id: activeTask?.id || 'task_...' }, null, 2))
        break
      case 'create_embeddings':
        setMcpArgsText(
          JSON.stringify(
            {
              inputs: [
                'How does OpenLapwing route local coding agents?',
                'OpenLapwing proxies and load-balances local AI coding agents across upstream providers.',
              ],
            },
            null,
            2
          )
        )
        break
      case 'evaluate_decisions':
        setMcpArgsText(
          JSON.stringify(
            {
              input: 'Order #8821 ($240): Audio cuts out on left earcup. Fix it today or I cancel.',
              questions: {
                is_hardware_defect: {
                  type: 'noul',
                  instructions: 'Does the message describe a hardware product defect?',
                },
                next_action: {
                  type: 'choice',
                  instructions: 'Best support resolution path?',
                  criteria: { replacement: '', refund: '', troubleshooting: '' },
                },
              },
            },
            null,
            2
          )
        )
        break
      default:
        setMcpArgsText('{}')
    }
  }

  const handleCallMCPTool = async (overrideTool?: string, overrideArgs?: Record<string, any>) => {
    if (loading) return
    const targetTool = overrideTool || mcpTool
    const reqSeq = ++requestSeqRef.current
    setLoading(true)
    setError('')
    setMcpResult('')
    setMcpParsed(null)
    setMcpShowRawJSON(false)
    setMetaInfo({ provider: `mcp / ${targetTool}`, latency: t('playground.requesting'), detail: '' })
    const start = Date.now()
    try {
      const parsedArgs = overrideArgs !== undefined ? overrideArgs : (mcpArgsText.trim() ? JSON.parse(mcpArgsText) : {})
      if (overrideTool) setMcpTool(overrideTool)
      if (overrideArgs !== undefined) setMcpArgsText(JSON.stringify(overrideArgs, null, 2))
      const rpcResp = await api.callMCPRPC('tools/call', {
        name: targetTool,
        arguments: parsedArgs,
      })
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      const dur = formatElapsedMs(Date.now() - start)
      const sc = rpcResp?.result?.structuredContent
      const detail = rpcResp?.error || rpcResp?.result?.isError
        ? 'error'
        : sc?.status
          ? String(sc.status)
          : Array.isArray(sc?.images)
            ? `${sc.images.length} img`
            : sc?.bytes
              ? formatBytes(sc.bytes)
              : Array.isArray(sc?.models)
                ? `${sc.models.length} models`
                : typeof sc?.dimensions === 'number'
                  ? `${sc.dimensions}d`
                  : sc?.answers && typeof sc.answers === 'object'
                    ? `${Object.keys(sc.answers).length} answers`
                    : 'ok'
      setMetaInfo({
        provider: sc?.provider ? `${formatProv(sc.provider)}${sc.model ? ` / ${sc.model}` : ''}` : `mcp / ${targetTool}`,
        latency: dur,
        detail,
      })
      setMcpParsed(rpcResp)
      setMcpResult(JSON.stringify(rpcResp, null, 2))
    } catch (e: any) {
      if (!mountedRef.current || requestSeqRef.current !== reqSeq) return
      setError(e?.message || 'MCP call failed')
      setMetaInfo((prev) => ({ ...prev, latency: formatElapsedMs(Date.now() - start), detail: 'error' }))
    } finally {
      if (mountedRef.current && requestSeqRef.current === reqSeq) setLoading(false)
    }
  }

  const handleClear = () => {
    setError('')
    setRawOutputJSON('')
    setShowRawJSON(false)
    setActiveTask(null)
    if (mode === 'image') {
      setImgPrompt('')
      setImgResults([])
    } else if (mode === 'audio') {
      if (audioSubMode === 'tts') {
        setTtsText('')
        revokeAudioUrl()
        setAudioBlobUrl('')
      } else if (audioSubMode === 'stt') {
        setSttFile(null)
        setSttUrl('')
        setSttResult('')
      } else {
        setMusicPrompt('')
        revokeAudioUrl()
        setAudioBlobUrl('')
      }
    } else if (mode === 'video') {
      setVideoPrompt('')
    } else if (mode === 'mcp') {
      setMcpResult('')
      setMcpParsed(null)
      setMcpShowRawJSON(false)
    }
    setMetaInfo({ provider: mode === 'mcp' ? `mcp / ${mcpTool}` : selectedProvider, latency: '-', detail: '' })
  }

  const handlePrimarySubmit = () => {
    if (mode === 'image') void handleGenerateImage()
    else if (mode === 'audio') {
      if (audioSubMode === 'tts') void handleGenerateSpeech()
      else if (audioSubMode === 'stt') void handleTranscribe()
      else void handleGenerateMusic()
    } else if (mode === 'video') void handleGenerateVideo()
    else void handleCallMCPTool()
  }

  const formatBytes = (n?: number) => {
    if (!n || n <= 0) return ''
    if (n < 1024) return `${n} B`
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
    return `${(n / (1024 * 1024)).toFixed(2)} MB`
  }

  const renderMCPVisualOutput = () => {
    if (!mcpParsed) return null
    if (mcpParsed.error) {
      return (
        <div className="flex items-start gap-2 p-3 rounded-xl bg-rose-50 border border-rose-200/70 text-xs text-label-rose-700">
          <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
          <span>{mcpParsed.error.message || JSON.stringify(mcpParsed.error)}</span>
        </div>
      )
    }
    const result = mcpParsed.result || {}
    const contentBlocks: any[] = Array.isArray(result.content) ? result.content : []
    if (result.isError) {
      const errText = contentBlocks.find((b) => b.type === 'text')?.text || 'MCP tool returned an error'
      return (
        <div className="flex items-start gap-2 p-3 rounded-xl bg-rose-50 border border-rose-200/70 text-xs text-label-rose-700">
          <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
          <span className="break-words">{errText}</span>
        </div>
      )
    }

    const sc = result.structuredContent || {}
    const inlineImgBlocks = contentBlocks.filter((b) => b.type === 'image' && b.data)

    // 1. Images (generate_image)
    if (Array.isArray(sc.images) && sc.images.length > 0) {
      return (
        <div className="space-y-3">
          <div className="flex items-center gap-2 flex-wrap text-[11px]">
            {sc.provider && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-slate-100 border border-slate-200/70 text-label-slate-700 font-medium">
                {getProviderIcon(sc.provider, 'w-3 h-3')}
                <span>{formatProv(sc.provider)}</span>
              </span>
            )}
            {sc.model && (
              <span className="px-2 py-0.5 rounded-md bg-violet-50 border border-violet-100 font-mono text-label-violet-700">
                {sc.model}
              </span>
            )}
            <span className="text-label-slate-400">{sc.images.length} {t('multimodal.tab_image')}</span>
          </div>
          <div className={`grid gap-3 ${sc.images.length > 1 ? 'grid-cols-1 sm:grid-cols-2' : 'grid-cols-1'}`}>
            {sc.images.map((img: any, idx: number) => {
              const matchedInline = inlineImgBlocks[idx]
              const rawPreviewSrc = img.media_id
                ? `/api/media/${img.media_id}`
                : matchedInline
                  ? `data:${matchedInline.mimeType || 'image/png'};base64,${matchedInline.data}`
                  : img.resource_url || img.url || ''
              const previewSrc = safeMediaHref(rawPreviewSrc)
              const downloadName = `${img.media_id || `lapwing-image-${idx + 1}`}.${extFromMime(img.mime_type, 'png')}`
              const altText = img.revised_prompt || `mcp-image-${idx + 1}`
              return (
                <div key={idx} className="rounded-xl border border-slate-200/80 bg-slate-50/70 overflow-hidden p-2.5 space-y-2.5">
                  {previewSrc && (
                    <div className="group relative overflow-hidden rounded-lg bg-white border border-slate-100">
                      <img
                        src={previewSrc}
                        alt={altText}
                        title={t('multimodal.dblclick_zoom_hint')}
                        onDoubleClick={() => setLightboxImage({ src: previewSrc, alt: altText, downloadName })}
                        className={`w-full object-contain cursor-zoom-in ${sc.images.length > 1 ? 'max-h-72' : 'max-h-[460px]'}`}
                      />
                      <button
                        type="button"
                        onClick={() => setLightboxImage({ src: previewSrc, alt: altText, downloadName })}
                        title={t('multimodal.dblclick_zoom_hint')}
                        className="absolute top-2 right-2 p-1.5 rounded-lg bg-black/55 hover:bg-black/75 text-white opacity-0 group-hover:opacity-100 transition-opacity cursor-pointer"
                      >
                        <ZoomIn className="w-3.5 h-3.5" />
                      </button>
                      <span className="pointer-events-none absolute bottom-2 right-2 px-2 py-0.5 rounded-md bg-black/55 text-[10px] text-white opacity-0 group-hover:opacity-100 transition-opacity">
                        {t('multimodal.dblclick_zoom_hint')}
                      </span>
                    </div>
                  )}
                  <div className="flex items-center justify-between gap-2 flex-wrap text-[11px]">
                    <div className="flex items-center gap-2 text-label-slate-500 min-w-0 flex-wrap">
                      {img.mime_type && <span className="font-mono">{img.mime_type}</span>}
                      {img.bytes > 0 && <span>· {formatBytes(img.bytes)}</span>}
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0">
                      {previewSrc && (
                        <a
                          href={previewSrc}
                          download={downloadName}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-[11px] font-medium"
                        >
                          <Download className="w-3 h-3" />
                          <span>{t('multimodal.download')}</span>
                        </a>
                      )}
                      {img.local_path && (
                        <button
                          type="button"
                          onClick={() => void markCopied(`mcp-path-${idx}`, img.local_path)}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel text-[11px] text-label-slate-700 cursor-pointer"
                        >
                          {copied === `mcp-path-${idx}` ? <Check className="w-3 h-3 text-emerald-600" /> : <Copy className="w-3 h-3" />}
                          <span>Path</span>
                        </button>
                      )}
                    </div>
                  </div>
                  {img.local_path && (
                    <div className="text-[10px] font-mono text-label-slate-400 truncate" title={img.local_path}>
                      {img.local_path}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        </div>
      )
    }

    // 2. Audio (generate_speech / sync generate_music)
    if (!sc.task_id && (sc.media_id || sc.audio_url)) {
      const audioSrc = safeMediaHref(sc.media_id ? `/api/media/${sc.media_id}` : sc.audio_url)
      return (
        <div className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 space-y-3">
          <div className="flex items-center gap-2 flex-wrap text-[11px]">
            {sc.provider && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-panel border border-slate-200/70 font-medium text-label-slate-700">
                {getProviderIcon(sc.provider, 'w-3 h-3')}
                <span>{formatProv(sc.provider)}</span>
              </span>
            )}
            {sc.model && <span className="font-mono text-label-violet-700 bg-violet-50 border border-violet-100 px-2 py-0.5 rounded-md">{sc.model}</span>}
            {sc.mime_type && <span className="font-mono text-label-slate-500">{sc.mime_type}</span>}
            {sc.bytes > 0 && <span className="text-label-slate-500">· {formatBytes(sc.bytes)}</span>}
          </div>
          {audioSrc && <audio src={audioSrc} controls className="w-full" />}
          <div className="flex items-center justify-between gap-2 flex-wrap">
            {sc.local_path && <span className="text-[10px] font-mono text-label-slate-400 truncate max-w-[300px]">{sc.local_path}</span>}
            {audioSrc && (
              <a
                href={audioSrc}
                download={`${sc.media_id || 'audio'}.mp3`}
                className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg bg-violet-600 text-white text-[11px] font-medium"
              >
                <Download className="w-3 h-3" />
                <span>{t('multimodal.download')}</span>
              </a>
            )}
          </div>
        </div>
      )
    }

    // 3. Async Task (generate_video / get_media_task / async image / async music)
    if (sc.task_id) {
      const done = sc.status === 'completed'
      const fail = sc.status === 'failed'
      const contentSrc = sc.status === 'completed'
        ? (sc.resource_url && String(sc.resource_url).includes('/v1/media/')
          ? `/api/media/${String(sc.resource_url).split('/v1/media/')[1]}`
          : `/api/playground/tasks/${sc.task_id}/content`)
        : ''
      return (
        <div className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 space-y-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="flex items-center gap-2 min-w-0">
              <span
                className={`px-2 py-0.5 rounded-full text-[10px] font-semibold border ${done
                  ? 'bg-emerald-50 text-label-emerald-700 border-emerald-200'
                  : fail
                    ? 'bg-rose-50 text-label-rose-700 border-rose-200'
                    : 'bg-sky-50 text-label-sky-700 border-sky-200'
                  }`}
              >
                {sc.status || 'queued'}
              </span>
              <code className="text-xs font-mono text-label-slate-800 truncate">{sc.task_id}</code>
            </div>
            <button
              type="button"
              disabled={loading}
              onClick={() => void handleCallMCPTool('get_media_task', { task_id: sc.task_id })}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel hover:bg-slate-100 text-[11px] font-medium text-label-slate-700 cursor-pointer disabled:opacity-50"
            >
              <RefreshCw className={`w-3 h-3 ${loading ? 'animate-spin' : ''}`} />
              <span>{t('multimodal.mcp_query_task')}</span>
            </button>
          </div>
          <div className="text-[11px] text-label-slate-500 flex items-center gap-2 flex-wrap">
            {sc.provider && <span>{formatProv(sc.provider)}</span>}
            {sc.model && <span className="font-mono">{sc.model}</span>}
            {sc.progress > 0 && <span>{sc.progress}%</span>}
            {sc.expires_at && <span>exp: {sc.expires_at}</span>}
          </div>
          {fail && sc.error && (
            <div className="text-xs text-label-rose-700 bg-rose-50 border border-rose-200/70 rounded-lg px-3 py-2">{sc.error}</div>
          )}
          {done && contentSrc && sc.modality === 'video' && (
            <video src={contentSrc} controls className="w-full rounded-lg bg-black max-h-80" />
          )}
          {done && contentSrc && (sc.modality === 'music' || sc.modality === 'audio_tts') && (
            <audio src={contentSrc} controls className="w-full" />
          )}
          {done && contentSrc && sc.modality === 'image' && (
            <div className="group relative overflow-hidden rounded-lg bg-white border border-slate-200">
              <img
                src={contentSrc}
                alt={sc.task_id}
                title={t('multimodal.dblclick_zoom_hint')}
                onDoubleClick={() => setLightboxImage({ src: contentSrc, alt: sc.task_id, downloadName: `${sc.task_id}.png` })}
                className="w-full max-h-[460px] object-contain cursor-zoom-in"
              />
              <button
                type="button"
                onClick={() => setLightboxImage({ src: contentSrc, alt: sc.task_id, downloadName: `${sc.task_id}.png` })}
                title={t('multimodal.dblclick_zoom_hint')}
                className="absolute top-2 right-2 p-1.5 rounded-lg bg-black/55 hover:bg-black/75 text-white opacity-0 group-hover:opacity-100 transition-opacity cursor-pointer"
              >
                <ZoomIn className="w-3.5 h-3.5" />
              </button>
              <span className="pointer-events-none absolute bottom-2 right-2 px-2 py-0.5 rounded-md bg-black/55 text-[10px] text-white opacity-0 group-hover:opacity-100 transition-opacity">
                {t('multimodal.dblclick_zoom_hint')}
              </span>
            </div>
          )}
          {sc.note && <p className="text-[11px] text-label-slate-500">{sc.note}</p>}
        </div>
      )
    }

    // 4. Transcript (transcribe_audio)
    if (typeof sc.text === 'string' && sc.text !== '') {
      return (
        <div className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 space-y-2">
          <div className="flex items-center justify-between gap-2 text-[11px]">
            <div className="flex items-center gap-2 text-label-slate-500">
              {sc.provider && <span className="font-medium text-label-slate-700">{formatProv(sc.provider)}</span>}
              {sc.model && <span className="font-mono">{sc.model}</span>}
              {sc.language && <span>({sc.language})</span>}
            </div>
            <button
              type="button"
              onClick={() => void markCopied('mcp-text', sc.text)}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border border-slate-200 bg-panel text-[11px] cursor-pointer"
            >
              {copied === 'mcp-text' ? <Check className="w-3 h-3 text-emerald-600" /> : <Copy className="w-3 h-3" />}
              <span>{t('common.copy')}</span>
            </button>
          </div>
          <p className="text-xs text-label-slate-800 whitespace-pre-wrap leading-relaxed">{sc.text}</p>
        </div>
      )
    }

    // 5. Models list (list_models)
    if (Array.isArray(sc.models)) {
      return (
        <div className="rounded-xl border border-slate-200/80 bg-slate-50/60 overflow-hidden">
          <div className="px-3 py-2 border-b border-slate-200/70 text-[11px] font-semibold text-label-slate-700 flex items-center justify-between">
            <span>{sc.modality ? `${sc.modality}` : 'all'}</span>
            <span className="font-mono text-label-slate-500">{sc.count ?? sc.models.length}</span>
          </div>
          <div className="max-h-60 overflow-y-auto divide-y divide-slate-200/50">
            {sc.models.length === 0 ? (
              <div className="p-4 text-center text-xs text-label-slate-400">{t('multimodal.no_modality_models')}</div>
            ) : (
              sc.models.map((m: any) => (
                <div key={m.id} className="px-3 py-2 flex items-center justify-between gap-2 text-[11px]">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className={`w-1.5 h-1.5 rounded-full shrink-0 ${m.available ? 'bg-emerald-500' : 'bg-slate-300'}`} />
                    <span className="font-mono font-semibold text-label-slate-800 truncate">{m.id}</span>
                    {m.modality && (
                      <span className="px-1.5 py-0.2 rounded text-[9.5px] uppercase font-semibold bg-violet-50 text-label-violet-700 border border-violet-200/60 shrink-0">
                        {String(m.modality).replace('audio_', '')}
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-1 shrink-0">
                    {(m.providers || []).slice(0, 2).map((p: string) => (
                      <span key={p} className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-panel border border-slate-200/70 text-[10px] text-label-slate-600">
                        {getProviderIcon(p, 'w-3 h-3')}
                        <span className="max-w-[80px] truncate">{p}</span>
                      </span>
                    ))}
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )
    }

    // 6. Embeddings (create_embeddings)
    if (typeof sc.dimensions === 'number' && Array.isArray(sc.preview_values)) {
      return (
        <div className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 space-y-2.5 text-xs">
          <div className="flex items-center gap-2 flex-wrap text-[11px]">
            {sc.provider && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-panel border border-slate-200/70 font-medium text-label-slate-700">
                {getProviderIcon(sc.provider, 'w-3 h-3')}
                <span>{formatProv(sc.provider)}</span>
              </span>
            )}
            {sc.model && (
              <span className="px-2 py-0.5 rounded-md bg-violet-50 border border-violet-100 font-mono text-label-violet-700">
                {sc.model}
              </span>
            )}
            <span className="px-2 py-0.5 rounded-md bg-cyan-50 border border-cyan-200/70 font-mono text-label-cyan-700 font-semibold">
              {sc.dimensions} dims{typeof sc.count === 'number' && sc.count > 1 ? ` × ${sc.count}` : ''}
            </span>
            {typeof sc.cosine_similarity === 'number' && (
              <span className="px-2 py-0.5 rounded-md bg-emerald-50 border border-emerald-200/70 font-mono text-label-emerald-700 font-semibold">
                cos={sc.cosine_similarity.toFixed(4)}
              </span>
            )}
          </div>
          <div className="font-mono text-[11px] text-label-slate-600 break-all bg-panel p-2.5 rounded-lg border border-slate-200/70">
            [{sc.preview_values.map((v: number) => Number(v).toFixed(5)).join(', ')}
            {sc.dimensions > sc.preview_values.length ? `, ... +${sc.dimensions - sc.preview_values.length}` : ''}]
          </div>
        </div>
      )
    }

    // 7. Calibrated Decisions (evaluate_decisions)
    if (sc.answers && typeof sc.answers === 'object') {
      return (
        <div className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-3.5 space-y-2.5 text-xs">
          <div className="flex items-center gap-2 flex-wrap text-[11px]">
            {sc.provider && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-panel border border-slate-200/70 font-medium text-label-slate-700">
                {getProviderIcon(sc.provider, 'w-3 h-3')}
                <span>{formatProv(sc.provider)}</span>
              </span>
            )}
            {sc.model && (
              <span className="px-2 py-0.5 rounded-md bg-violet-50 border border-violet-100 font-mono text-label-violet-700">
                {sc.model}
              </span>
            )}
          </div>
          <div className="space-y-1.5">
            {Object.entries(sc.answers).map(([qKey, ans]: [string, any]) => (
              <div
                key={qKey}
                className="flex items-center justify-between gap-2 px-3 py-2 rounded-lg bg-panel border border-slate-200/70 font-mono text-[11px]"
              >
                <span className="font-bold text-label-slate-800">{qKey}</span>
                <span className="text-label-violet-700 font-semibold">
                  {ans?.choice
                    ? ans.choice
                    : typeof ans?.score === 'number'
                      ? `score=${ans.score.toFixed(2)}`
                      : typeof ans?.noul === 'number'
                        ? `P(Yes)=${(ans.noul * 100).toFixed(1)}%`
                        : '-'}
                </span>
              </div>
            ))}
          </div>
        </div>
      )
    }

    return null
  }

  const fallbackGatewayOrigin =
    typeof window !== 'undefined' && /^https?:/i.test(window.location.protocol)
      ? window.location.origin
      : 'http://127.0.0.1:8399'
  const mcpEndpoint = mcpStatus?.endpoint || `${fallbackGatewayOrigin}/mcp`
  const mcpHasKey = Boolean(mcpStatus?.has_api_key)
  const mcpAuthHeaders = mcpHasKey ? { headers: { Authorization: 'Bearer <YOUR_LAPWING_API_KEY>' } } : {}
  const mcpSnippets: Record<string, string> = {
    claude: JSON.stringify(
      { mcpServers: { lapwing: { type: 'http', url: mcpEndpoint, ...mcpAuthHeaders } } },
      null,
      2
    ),
    codex: mcpHasKey
      ? `[mcp_servers.lapwing]\nurl = "${mcpEndpoint}"\n\n[mcp_servers.lapwing.http_headers]\nAuthorization = "Bearer <YOUR_LAPWING_API_KEY>"`
      : `[mcp_servers.lapwing]\nurl = "${mcpEndpoint}"`,
    opencode: JSON.stringify(
      { mcp: { lapwing: { type: 'remote', url: mcpEndpoint, enabled: true, ...mcpAuthHeaders } } },
      null,
      2
    ),
    cursor: JSON.stringify(
      { mcpServers: { lapwing: { url: mcpEndpoint, ...mcpAuthHeaders } } },
      null,
      2
    ),
    stdio: JSON.stringify(
      {
        mcpServers: {
          lapwing: {
            command: 'lapwing',
            args: mcpHasKey
              ? ['mcp', '--url', mcpEndpoint, '--api-key', '<YOUR_LAPWING_API_KEY>']
              : ['mcp', '--url', mcpEndpoint],
          },
        },
      },
      null,
      2
    ),
  }

  const renderRoutingRow = () => {
    const concreteModels = filteredModels.filter((m) => !m.isAuto)
    const supportedChipDefs =
      mode === 'image'
        ? ['openai', 'aistudio', 'gcp', 'fal', 'kie', 'replicate', 'seeapi']
        : mode === 'video'
          ? ['openai', 'aistudio', 'gcp', 'fal', 'kie', 'replicate', 'seeapi']
          : audioSubMode === 'stt'
            ? ['openai', 'aistudio', 'gcp', 'fal', 'replicate']
            : ['openai', 'aistudio', 'gcp', 'fal', 'kie', 'replicate', 'seeapi']

    return (
      <PlaygroundModelPicker
        modelsList={filteredModels}
        providerOptions={providerOptions}
        providerLabels={providerLabels}
        catalogLoaded={catalogLoaded}
        model={selectedModel}
        selectedProvider={selectedProvider}
        onChangeModel={setSelectedModel}
        onChangeProvider={setSelectedProvider}
        initialFilterProvider={initialFilterProvider}
        resetKey={targetModality}
        extraAfterList={
          concreteModels.length === 0 ? (
            <div className="mt-2.5 rounded-xl border border-amber-200/80 bg-amber-50/70 p-3 space-y-2">
              <div className="flex items-center justify-between gap-2 text-[11px] text-label-amber-800">
                <span>{t('multimodal.no_modality_models')}</span>
                {onNavigateTab && (
                  <button
                    type="button"
                    onClick={() => onNavigateTab('providers', { action: 'add' })}
                    className="font-semibold underline shrink-0 cursor-pointer"
                  >
                    {t('nav.providers')} →
                  </button>
                )}
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {supportedChipDefs.map((id) => (
                  <span
                    key={id}
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-panel border border-amber-200/70 text-[10px] font-medium text-label-slate-700"
                  >
                    {getProviderIcon(id, 'w-3 h-3')}
                    <span>
                      {id === 'openai'
                        ? 'OpenAI'
                        : id === 'aistudio'
                          ? 'AI Studio'
                          : id === 'gcp'
                            ? 'Vertex AI'
                            : id === 'fal'
                              ? 'fal.ai'
                              : id === 'kie'
                                ? 'kie.ai'
                                : id === 'seeapi'
                                  ? 'SeeAPI'
                                  : 'Replicate'}
                    </span>
                  </span>
                ))}
              </div>
            </div>
          ) : null
        }
      />
    )
  }

  const renderTaskCard = (task: MediaTask) => {
    const isDone = task.status === 'completed'
    const isFail = task.status === 'failed'
    const mediaSrc = task.content_url || task.video_url || task.audio_url || task.image_url || task.output_url || ''
    return (
      <div className="rounded-xl border border-slate-200/80 bg-slate-50/60 p-3.5 space-y-3">
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="flex items-center gap-2 min-w-0">
            <span
              className={`px-2 py-0.5 rounded-full text-[10px] font-semibold border ${isDone
                ? 'bg-emerald-50 text-label-emerald-700 border-emerald-200'
                : isFail
                  ? 'bg-rose-50 text-label-rose-700 border-rose-200'
                  : 'bg-sky-50 text-label-sky-700 border-sky-200'
                }`}
            >
              {task.status}
            </span>
            <span className="text-xs font-mono text-label-slate-700 truncate">{task.id}</span>
          </div>
          <button
            type="button"
            onClick={() => void refreshTaskNow(task.id)}
            disabled={refreshingTask}
            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel text-[11px] font-medium text-label-slate-700 hover:bg-slate-100 cursor-pointer disabled:opacity-50"
          >
            <RefreshCw className={`w-3 h-3 ${refreshingTask ? 'animate-spin' : ''}`} />
            {t('multimodal.refresh_task')}
          </button>
        </div>

        <div className="text-[11px] text-label-slate-500 flex items-center gap-3 flex-wrap">
          <span>{formatProv(task.provider)}</span>
          <span className="font-mono">{task.model}</span>
          {task.progress > 0 && <span>{task.progress}%</span>}
          {task.created_at > 0 && <span>{formatTaskTime(task.created_at)}</span>}
        </div>

        {!isDone && !isFail && (
          <div className="w-full h-1.5 rounded-full bg-slate-200 overflow-hidden">
            <div
              className="h-full bg-violet-500 transition-all duration-500"
              style={{ width: `${Math.max(12, task.progress || 25)}%` }}
            />
          </div>
        )}

        {isFail && task.error && (
          <div className="text-xs text-label-rose-700 bg-rose-50 border border-rose-200/70 rounded-lg px-3 py-2 break-words">
            {task.error}
          </div>
        )}

        {isDone && safeMediaHref(mediaSrc) && task.modality === 'video' && (
          <div className="space-y-2">
            {videoPlaybackError === task.id ? (
              <div className="rounded-lg border border-amber-200/80 bg-amber-50/70 px-3.5 py-3 text-xs text-label-amber-800 space-y-1">
                <p className="font-medium">{t('multimodal.video_playback_fallback')}</p>
              </div>
            ) : (
              <video
                src={safeMediaHref(mediaSrc)}
                controls
                onError={() => setVideoPlaybackError(task.id)}
                className="w-full rounded-lg bg-black max-h-96"
              />
            )}
            <a
              href={safeMediaHref(mediaSrc)}
              download={`${task.id}.mp4`}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-violet-600 text-white text-xs font-medium hover:bg-violet-700"
            >
              <Download className="w-3.5 h-3.5" />
              {t('multimodal.download')}
            </a>
          </div>
        )}

        {isDone && safeMediaHref(mediaSrc) && (task.modality === 'music' || task.modality === 'audio_tts') && (
          <div className="space-y-2">
            <audio src={safeMediaHref(mediaSrc)} controls className="w-full" />
            <a
              href={safeMediaHref(mediaSrc)}
              download={`${task.id}.${extFromMime(task.mime_type, 'mp3')}`}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-violet-600 text-white text-xs font-medium hover:bg-violet-700"
            >
              <Download className="w-3.5 h-3.5" />
              {t('multimodal.download')}
            </a>
          </div>
        )}

        {isDone && safeMediaHref(mediaSrc) && task.modality === 'image' && (() => {
          const safeImg = safeMediaHref(mediaSrc)
          const imgDownload = `${task.id}.${extFromMime(task.mime_type, 'png')}`
          return (
            <div className="group relative overflow-hidden rounded-lg bg-white border border-slate-200">
              <img
                src={safeImg}
                alt={task.prompt_summary || 'Generated image'}
                title={t('multimodal.dblclick_zoom_hint')}
                onDoubleClick={() =>
                  setLightboxImage({
                    src: safeImg,
                    alt: task.prompt_summary || 'Generated image',
                    downloadName: imgDownload,
                  })
                }
                className="w-full max-h-[460px] object-contain cursor-zoom-in"
              />
              <button
                type="button"
                onClick={() =>
                  setLightboxImage({
                    src: safeImg,
                    alt: task.prompt_summary || 'Generated image',
                    downloadName: imgDownload,
                  })
                }
                title={t('multimodal.dblclick_zoom_hint')}
                className="absolute top-2 right-2 p-1.5 rounded-lg bg-black/55 hover:bg-black/75 text-white opacity-0 group-hover:opacity-100 transition-opacity cursor-pointer"
              >
                <ZoomIn className="w-3.5 h-3.5" />
              </button>
              <span className="pointer-events-none absolute bottom-2 right-2 px-2 py-0.5 rounded-md bg-black/55 text-[10px] text-white opacity-0 group-hover:opacity-100 transition-opacity">
                {t('multimodal.dblclick_zoom_hint')}
              </span>
            </div>
          )
        })()}
      </div>
    )
  }

  const activeTargetBadge =
    mode === 'mcp'
      ? mcpTool
      : selectedModel === 'auto'
        ? selectedProvider === 'auto'
          ? 'auto'
          : `${formatProv(selectedProvider)} / auto`
        : selectedProvider === 'auto'
          ? selectedModel
          : `${formatProv(selectedProvider)} / ${selectedModel}`

  const renderEmptyStage = (icon: React.ReactNode, message: string) => (
    <div className="min-h-[260px] flex-1 flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-violet-200/80 bg-violet-50/25 px-6 text-center">
      <div className="w-11 h-11 rounded-2xl bg-panel border border-slate-200/80 flex items-center justify-center text-label-slate-400 shadow-2xs">
        {icon}
      </div>
      <p className="text-xs text-label-slate-500 max-w-xs leading-relaxed">{message}</p>
    </div>
  )

  const renderLoadingStage = () => (
    <div className="relative min-h-[260px] flex-1 flex flex-col items-center justify-center gap-3.5 rounded-xl border border-violet-200/70 bg-slate-50/60 overflow-hidden px-6 text-center">
      <div className="pointer-events-none absolute inset-0 bg-gradient-to-br from-violet-100/40 via-transparent to-sky-100/30 animate-pulse" />
      <div className="relative flex flex-col items-center gap-3">
        <div className="w-11 h-11 rounded-2xl bg-panel border border-violet-200/80 flex items-center justify-center shadow-xs">
          <Loader2 className="w-5 h-5 animate-spin text-violet-600" />
        </div>
        <div className="space-y-1">
          <div className="text-xs font-semibold text-label-slate-800">{t('multimodal.generating_status')}</div>
          <div className="text-[11px] font-mono text-label-violet-700">{elapsedSec.toFixed(1)}s</div>
        </div>
        <span className="inline-flex items-center px-2.5 py-0.5 rounded-full bg-panel border border-violet-200/70 text-[10.5px] font-mono text-label-slate-600 max-w-[280px] truncate">
          {activeTargetBadge}
        </span>
      </div>
    </div>
  )

  const concreteTTSModels = filteredModels.filter((m) => !m.isAuto)
  const isGeminiTTS =
    selectedModel.toLowerCase().includes('gemini') ||
    (selectedProvider !== 'auto' && /(gemini|aistudio|vertex|gcp)/i.test(selectedProvider)) ||
    (selectedModel === 'auto' &&
      selectedProvider === 'auto' &&
      concreteTTSModels.length > 0 &&
      concreteTTSModels.every((m) => m.id.toLowerCase().includes('gemini')))
  const geminiVoices = [
    'Kore', 'Puck', 'Zephyr', 'Aoede', 'Charon', 'Fenrir', 'Leda', 'Orus',
    'Despina', 'Sulafat', 'Enceladus', 'Callirrhoe', 'Alnilam', 'Achernar',
    'Achird', 'Algenib', 'Algieba', 'Autonoe', 'Erinome', 'Gacrux',
    'Iapetus', 'Laomedeia', 'Pulcherrima', 'Rasalgethi', 'Sadachbia',
    'Sadaltager', 'Schedar', 'Umbriel', 'Vindemiatrix', 'Zubenelgenubi',
  ]
  const openAIVoices = [
    'alloy', 'nova', 'echo', 'fable', 'onyx', 'shimmer',
    'ash', 'ballad', 'coral', 'sage', 'verse', 'marin', 'cedar',
  ]
  const voicePresets = isGeminiTTS ? geminiVoices : openAIVoices
  const defaultVoicePlaceholder = isGeminiTTS ? 'Kore' : 'alloy'
  const quickVoices = voicePresets.slice(0, 6)

  const advancedSetCount =
    mode === 'image'
      ? [imgQuality, imgStyle, imgBackground, imgOutputFormat, imgSeed, imgNegative, imgRefUrl, extraJson].filter((v) => v.trim() !== '').length
      : mode === 'video'
        ? [videoSize, videoSeed, videoNegative, videoImageUrl, videoLastFrameUrl, extraJson].filter((v) => v.trim() !== '').length
        : audioSubMode === 'tts'
          ? [ttsLanguage, ttsInstructions, extraJson].filter((v) => v.trim() !== '').length
          : audioSubMode === 'stt'
            ? [sttPrompt].filter((v) => v.trim() !== '').length
            : [musicTitle, musicSampleCount > 1 ? String(musicSampleCount) : '', musicSeed, musicNegative, musicLyrics, extraJson].filter((v) => v.trim() !== '').length

  const primaryDisabled =
    loading ||
    (mode === 'image'
      ? !imgPrompt.trim()
      : mode === 'video'
        ? !videoPrompt.trim()
        : mode === 'audio'
          ? audioSubMode === 'tts'
            ? !ttsText.trim()
            : audioSubMode === 'stt'
              ? !sttFile && !sttUrl.trim()
              : !musicPrompt.trim()
          : false)

  const primaryButtonLabel =
    mode === 'image'
      ? t('multimodal.generate_btn')
      : mode === 'video'
        ? t('multimodal.submit_video_btn')
        : mode === 'audio'
          ? audioSubMode === 'stt'
            ? t('multimodal.transcribe_btn')
            : t('multimodal.generate_btn')
          : t('multimodal.mcp_call_btn')

  const displayedFooterProvider =
    metaInfo.latency !== '-' && metaInfo.provider
      ? metaInfo.provider
      : mode === 'mcp'
        ? `mcp / ${mcpTool}`
        : activeTargetBadge

  return (
    <>
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
        <div className="lg:col-span-5 bg-panel rounded-2xl border border-slate-200/80 p-4 shadow-xs space-y-4">
          {mode === 'audio' && (
            <div className="flex items-center gap-1 bg-slate-100/90 p-0.5 rounded-xl border border-slate-200/60 text-xs">
              {(['tts', 'stt', 'music'] as const).map((sub) => (
                <button
                  key={sub}
                  type="button"
                  onClick={() => {
                    setAudioSubMode(sub)
                    setSelectedModel('auto')
                    setError('')
                  }}
                  className={`flex-1 inline-flex items-center justify-center gap-1.5 py-1.5 rounded-lg font-medium cursor-pointer transition-all ${audioSubMode === sub ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold' : 'text-label-slate-500 hover:text-label-slate-700'
                    }`}
                >
                  {sub === 'tts' && <Volume2 className="w-3.5 h-3.5 text-purple-600" />}
                  {sub === 'stt' && <Mic className="w-3.5 h-3.5 text-sky-600" />}
                  {sub === 'music' && <Music className="w-3.5 h-3.5 text-pink-600" />}
                  <span>{sub === 'tts' ? t('multimodal.sub_tts') : sub === 'stt' ? t('multimodal.sub_stt') : t('multimodal.sub_music')}</span>
                </button>
              ))}
            </div>
          )}

          {mode !== 'mcp' && (
            <>
              {renderRoutingRow()}

              {/* Everyday Quick Params (always visible in 1 compact row) */}
              <div className="pt-2.5 border-t border-slate-100 space-y-2.5">
                {mode === 'image' && (
                  <div className="grid grid-cols-3 gap-2">
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.size')}</label>
                      <select value={imgSize} onChange={(e) => setImgSize(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                        <option value="1024x1024">1024x1024</option>
                        <option value="1536x1024">1536x1024</option>
                        <option value="1024x1536">1024x1536</option>
                        <option value="512x512">512x512</option>
                      </select>
                    </div>
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.aspect_ratio')}</label>
                      <select value={imgAspect} onChange={(e) => setImgAspect(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                        <option value="1:1">1:1</option>
                        <option value="16:9">16:9</option>
                        <option value="9:16">9:16</option>
                        <option value="4:3">4:3</option>
                        <option value="3:4">3:4</option>
                      </select>
                    </div>
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.count')}</label>
                      <select value={imgCount} onChange={(e) => setImgCount(Number(e.target.value) || 1)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                        <option value={1}>1</option>
                        <option value={2}>2</option>
                        <option value={3}>3</option>
                        <option value={4}>4</option>
                      </select>
                    </div>
                  </div>
                )}

                {mode === 'audio' && audioSubMode === 'tts' && (
                  <div className="space-y-2">
                    <div className="grid grid-cols-3 gap-2">
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.voice')}</label>
                        <input
                          type="text"
                          list="lapwing-tts-voices"
                          value={ttsVoice}
                          placeholder={defaultVoicePlaceholder}
                          onChange={(e) => setTtsVoice(e.target.value)}
                          className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]"
                        />
                        <datalist id="lapwing-tts-voices">
                          {voicePresets.map((v) => (
                            <option key={v} value={v} />
                          ))}
                        </datalist>
                      </div>
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.format')}</label>
                        <select value={ttsFormat} onChange={(e) => setTtsFormat(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                          <option value="mp3">mp3</option>
                          <option value="wav">wav</option>
                          <option value="opus">opus</option>
                          <option value="flac">flac</option>
                          <option value="aac">aac</option>
                          <option value="pcm">pcm</option>
                        </select>
                      </div>
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.speed')}</label>
                        <input type="number" step="0.05" min={0.25} max={4} value={ttsSpeed} onChange={(e) => setTtsSpeed(Number(e.target.value) || 1)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                      </div>
                    </div>
                    <div className="flex flex-wrap items-center gap-1">
                      {quickVoices.map((v) => {
                        const active = ttsVoice.trim() === v || (ttsVoice.trim() === '' && v === defaultVoicePlaceholder)
                        return (
                          <button
                            key={v}
                            type="button"
                            onClick={() => setTtsVoice(v)}
                            className={`px-2 py-0.5 rounded-md border text-[10.5px] font-mono cursor-pointer transition-colors ${active
                              ? 'bg-violet-50 border-violet-300 text-label-violet-700 font-semibold'
                              : 'bg-slate-50 border-slate-200/80 text-label-slate-600 hover:border-violet-300'
                              }`}
                          >
                            {v}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )}

                {mode === 'audio' && audioSubMode === 'stt' && (
                  <div className="grid grid-cols-3 gap-2">
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.language_placeholder')}</label>
                      <input type="text" placeholder="auto" value={sttLang} onChange={(e) => setSttLang(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    </div>
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.output_format')}</label>
                      <select value={sttFormat} onChange={(e) => setSttFormat(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                        <option value="json">json</option>
                        <option value="text">text</option>
                        <option value="verbose_json">verbose_json</option>
                        <option value="srt">srt</option>
                        <option value="vtt">vtt</option>
                      </select>
                    </div>
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.temperature')}</label>
                      <input type="number" step="0.1" min={0} max={1} placeholder="0" value={sttTemp} onChange={(e) => setSttTemp(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    </div>
                  </div>
                )}

                {mode === 'audio' && audioSubMode === 'music' && (
                  <div className="space-y-2">
                    <div className="grid grid-cols-2 gap-2">
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.music_style_placeholder')}</label>
                        <input type="text" placeholder="lo-fi, piano" value={musicStyle} onChange={(e) => setMusicStyle(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                      </div>
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.duration_sec')}</label>
                        <input type="number" min={5} max={300} placeholder="auto" value={musicDuration} onChange={(e) => setMusicDuration(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                      </div>
                    </div>
                    <label className="inline-flex items-center gap-2 text-xs text-label-slate-700 cursor-pointer">
                      <input type="checkbox" checked={musicInstrumental} onChange={(e) => setMusicInstrumental(e.target.checked)} />
                      <span>{t('multimodal.instrumental')}</span>
                    </label>
                  </div>
                )}

                {mode === 'video' && (
                  <div className="grid grid-cols-3 gap-2">
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.aspect_ratio')}</label>
                      <select value={videoAspect} onChange={(e) => setVideoAspect(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                        <option value="16:9">16:9</option>
                        <option value="9:16">9:16</option>
                        <option value="1:1">1:1</option>
                      </select>
                    </div>
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.duration_sec')}</label>
                      <input type="number" min={2} max={60} value={videoDuration} onChange={(e) => setVideoDuration(Number(e.target.value) || 5)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    </div>
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.resolution')}</label>
                      <select value={videoResolution} onChange={(e) => setVideoResolution(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                        <option value="720p">720p</option>
                        <option value="1080p">1080p</option>
                        <option value="480p">480p</option>
                      </select>
                    </div>
                  </div>
                )}
              </div>

              {/* Collapsible Advanced Parameters */}
              <div className="pt-2.5 border-t border-slate-100">
                <button
                  type="button"
                  onClick={() => setParamsExpanded((v) => !v)}
                  className="w-full flex items-center justify-between gap-2 text-xs text-label-slate-700 hover:text-label-slate-900 cursor-pointer"
                >
                  <span className="font-semibold shrink-0">{t('multimodal.advanced_params')}</span>
                  <span className="flex items-center gap-1.5 text-[11px] font-mono text-label-slate-400">
                    {advancedSetCount > 0 && (
                      <span className="px-1.5 py-0.5 rounded-md bg-violet-50 border border-violet-200/70 text-label-violet-700 font-sans text-[10px] font-semibold">
                        {t('multimodal.adv_count', { count: advancedSetCount })}
                      </span>
                    )}
                    <ChevronDown className={`w-3.5 h-3.5 text-label-slate-400 shrink-0 transition-transform ${paramsExpanded ? 'rotate-180' : ''}`} />
                  </span>
                </button>

                {paramsExpanded && mode === 'image' && (
                  <div className="mt-3 space-y-2.5">
                    <div className="grid grid-cols-2 gap-2">
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.quality')}</label>
                        <select value={imgQuality} onChange={(e) => setImgQuality(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                          <option value="">auto</option>
                          <option value="standard">standard</option>
                          <option value="hd">hd</option>
                          <option value="high">high</option>
                        </select>
                      </div>
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.style')}</label>
                        <select value={imgStyle} onChange={(e) => setImgStyle(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                          <option value="">auto</option>
                          <option value="vivid">vivid</option>
                          <option value="natural">natural</option>
                        </select>
                      </div>
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.background')}</label>
                        <select value={imgBackground} onChange={(e) => setImgBackground(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                          <option value="">auto</option>
                          <option value="transparent">transparent</option>
                          <option value="opaque">opaque</option>
                        </select>
                      </div>
                      <div>
                        <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.output_format')}</label>
                        <select value={imgOutputFormat} onChange={(e) => setImgOutputFormat(e.target.value)} className="w-full px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]">
                          <option value="">auto</option>
                          <option value="png">png</option>
                          <option value="jpeg">jpeg</option>
                          <option value="webp">webp</option>
                        </select>
                      </div>
                    </div>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                      <input type="number" placeholder={`${t('multimodal.seed')} (${t('multimodal.seed_placeholder')})`} value={imgSeed} onChange={(e) => setImgSeed(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                      <input type="text" placeholder={t('multimodal.negative_prompt')} value={imgNegative} onChange={(e) => setImgNegative(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    </div>
                    <input type="text" placeholder={t('multimodal.ref_image_url')} value={imgRefUrl} onChange={(e) => setImgRefUrl(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.extra_json')}</label>
                      <textarea rows={2} placeholder='{"guidance_scale": 3.5}' value={extraJson} onChange={(e) => setExtraJson(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px] font-mono" />
                    </div>
                  </div>
                )}

                {paramsExpanded && mode === 'audio' && audioSubMode === 'tts' && (
                  <div className="mt-3 space-y-2.5">
                    <input type="text" placeholder={t('multimodal.language_placeholder')} value={ttsLanguage} onChange={(e) => setTtsLanguage(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <input type="text" placeholder={t('multimodal.instructions')} value={ttsInstructions} onChange={(e) => setTtsInstructions(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.extra_json')}</label>
                      <textarea rows={2} placeholder='{}' value={extraJson} onChange={(e) => setExtraJson(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px] font-mono" />
                    </div>
                  </div>
                )}

                {paramsExpanded && mode === 'audio' && audioSubMode === 'stt' && (
                  <div className="mt-3">
                    <input type="text" placeholder={t('multimodal.prompt')} value={sttPrompt} onChange={(e) => setSttPrompt(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                  </div>
                )}

                {paramsExpanded && mode === 'audio' && audioSubMode === 'music' && (
                  <div className="mt-3 space-y-2.5">
                    <div className="grid grid-cols-3 gap-2">
                      <input type="text" placeholder={t('multimodal.music_title_placeholder')} value={musicTitle} onChange={(e) => setMusicTitle(e.target.value)} className="col-span-1 px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                      <input type="number" min={1} max={4} placeholder={t('multimodal.sample_count')} value={musicSampleCount} onChange={(e) => setMusicSampleCount(Math.max(1, Math.min(4, Number(e.target.value) || 1)))} className="px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                      <input type="number" placeholder={t('multimodal.seed')} value={musicSeed} onChange={(e) => setMusicSeed(e.target.value)} className="px-2 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    </div>
                    <input type="text" placeholder={t('multimodal.negative_prompt')} value={musicNegative} onChange={(e) => setMusicNegative(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <textarea rows={2} placeholder={t('multimodal.music_lyrics_placeholder')} value={musicLyrics} onChange={(e) => setMusicLyrics(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.extra_json')}</label>
                      <textarea rows={2} placeholder='{}' value={extraJson} onChange={(e) => setExtraJson(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px] font-mono" />
                    </div>
                  </div>
                )}

                {paramsExpanded && mode === 'video' && (
                  <div className="mt-3 space-y-2.5">
                    <div className="grid grid-cols-2 gap-2">
                      <input type="text" placeholder={`${t('multimodal.size')} (e.g. 1280x720)`} value={videoSize} onChange={(e) => setVideoSize(e.target.value)} className="px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                      <input type="number" placeholder={`${t('multimodal.seed')} (${t('multimodal.seed_placeholder')})`} value={videoSeed} onChange={(e) => setVideoSeed(e.target.value)} className="px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    </div>
                    <input type="text" placeholder={t('multimodal.negative_prompt')} value={videoNegative} onChange={(e) => setVideoNegative(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <input type="text" placeholder={t('multimodal.ref_image_url')} value={videoImageUrl} onChange={(e) => setVideoImageUrl(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <input type="text" placeholder={t('multimodal.last_frame_url')} value={videoLastFrameUrl} onChange={(e) => setVideoLastFrameUrl(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px]" />
                    <div>
                      <label className="block text-[10px] font-semibold text-label-slate-500 mb-1">{t('multimodal.extra_json')}</label>
                      <textarea rows={2} placeholder='{}' value={extraJson} onChange={(e) => setExtraJson(e.target.value)} className="w-full px-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/60 text-[11px] font-mono" />
                    </div>
                  </div>
                )}
              </div>

              {/* API Endpoint, Copy cURL & Agent MCP/Skill quick access */}
              {(() => {
                const curlModality: CurlModality =
                  mode === 'image'
                    ? 'image'
                    : mode === 'video'
                      ? 'video'
                      : audioSubMode === 'stt'
                        ? 'transcribe'
                        : audioSubMode === 'music'
                          ? 'music'
                          : 'tts'
                const baseOrigin = mcpEndpoint.replace(/\/mcp\/?$/, '')
                const epPath = multimodalEndpointPath(curlModality)
                const curlCmd = buildMultimodalCurl({
                  baseOrigin,
                  model: selectedModel,
                  modality: curlModality,
                  hasApiKey: Boolean(mcpStatus?.has_api_key),
                  targetProvider: selectedProvider,
                  prompt:
                    mode === 'image'
                      ? imgPrompt
                      : mode === 'video'
                        ? videoPrompt
                        : audioSubMode === 'music'
                          ? musicPrompt
                          : ttsText,
                  size: imgSize,
                  aspectRatio: imgAspect,
                  n: imgCount,
                  voice: ttsVoice || defaultVoicePlaceholder,
                  responseFormat: audioSubMode === 'stt' ? sttFormat : ttsFormat,
                  speed: ttsSpeed,
                  durationSeconds: Number(musicDuration) || 30,
                  instrumental: musicInstrumental,
                  videoDuration,
                  videoAspect,
                  videoResolution,
                })
                return (
                  <div className="pt-2.5 border-t border-slate-100 space-y-2">
                    <div className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-xl bg-slate-50/90 border border-slate-200/70">
                      <div className="min-w-0 flex items-center gap-1.5">
                        <span className="text-[10px] font-bold px-1.5 py-0.5 rounded bg-violet-100 text-label-violet-700 shrink-0">
                          POST
                        </span>
                        <code className="text-[10.5px] font-mono text-label-slate-700 truncate" title={`${baseOrigin}${epPath}`}>
                          {epPath}
                        </code>
                      </div>
                      <button
                        type="button"
                        onClick={() => void markCopied('curl', curlCmd)}
                        className="inline-flex items-center gap-1 px-2 py-1 rounded-lg bg-panel border border-slate-200 hover:border-violet-300 hover:text-label-violet-700 text-[10.5px] font-medium text-label-slate-700 cursor-pointer shrink-0 transition-colors"
                      >
                        {copied === 'curl' ? (
                          <Check className="w-3 h-3 text-emerald-600" />
                        ) : (
                          <Copy className="w-3 h-3" />
                        )}
                        <span>{copied === 'curl' ? t('multimodal.copied_curl_btn') : t('multimodal.copy_curl_btn')}</span>
                      </button>
                    </div>
                    {onNavigateTab && (
                      <div className="flex flex-wrap items-center justify-between gap-1.5 text-[10.5px] text-label-slate-500">
                        <span>{t('multimodal.use_in_agent_hint')}</span>
                        <div className="flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => onNavigateTab('mcp')}
                            className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-violet-50 border border-violet-200/80 text-label-violet-700 hover:bg-violet-100 font-medium cursor-pointer"
                          >
                            <Plug className="w-3 h-3" />
                            {t('multimodal.open_mcp_btn')}
                          </button>
                          <button
                            type="button"
                            onClick={() => onNavigateTab('skills')}
                            className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-slate-100 border border-slate-200/80 text-label-slate-700 hover:border-violet-300 hover:text-label-violet-700 font-medium cursor-pointer"
                          >
                            <Sparkles className="w-3 h-3" />
                            {t('multimodal.open_skills_btn')}
                          </button>
                        </div>
                      </div>
                    )}
                  </div>
                )
              })()}
            </>
          )}

          {mode === 'mcp' && (
            <>
              <div className="flex items-center justify-between gap-2 text-xs">
                <span className="font-bold text-label-slate-800 flex items-center gap-1.5">
                  <Plug className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                  <span>{t('multimodal.mcp_title')}</span>
                </span>
                <span className="text-[11px] text-label-violet-700 bg-violet-50 border border-violet-100 px-2 py-0.5 rounded-md font-mono font-medium truncate max-w-[180px]">
                  {mcpTool}
                </span>
              </div>
              <div className="flex items-center justify-between gap-2 px-3 py-2 rounded-xl bg-slate-50 border border-slate-200/80">
                <code className="text-[11px] font-mono text-label-slate-800 truncate">{mcpEndpoint}</code>
                <button type="button" onClick={() => void markCopied('url', mcpEndpoint)} className="p-1 text-label-slate-500 hover:text-violet-600 cursor-pointer shrink-0">
                  {copied === 'url' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                </button>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {(mcpStatus?.tools || []).map((tool) => (
                  <button
                    key={tool.name}
                    type="button"
                    onClick={() => applyDefaultArgsForTool(tool)}
                    className={`px-2.5 py-1 rounded-lg text-[11px] font-mono border cursor-pointer transition-colors ${mcpTool === tool.name
                      ? 'bg-violet-600 text-white border-violet-600 font-semibold shadow-2xs'
                      : 'bg-slate-50 text-label-slate-700 border-slate-200 hover:border-violet-300'
                      }`}
                  >
                    {tool.name}
                  </button>
                ))}
              </div>
              <div className="pt-2.5 border-t border-slate-100 space-y-2">
                <div className="flex items-center justify-between gap-2 flex-wrap">
                  <span className="text-[11px] font-semibold text-label-slate-700">{t('multimodal.mcp_snippets')}</span>
                  <div className="flex items-center gap-1 flex-wrap">
                    {(
                      [
                        { id: 'claude', label: 'Claude Code' },
                        { id: 'codex', label: 'Codex' },
                        { id: 'opencode', label: 'OpenCode' },
                        { id: 'cursor', label: 'Cursor' },
                        { id: 'stdio', label: 'stdio' },
                      ] as const
                    ).map((tab) => (
                      <button key={tab.id} type="button" onClick={() => setMcpSnippetTab(tab.id)} className={`px-2 py-0.5 rounded-md text-[10px] font-medium cursor-pointer ${mcpSnippetTab === tab.id ? 'bg-violet-600 text-white' : 'bg-slate-100 text-label-slate-600'}`}>
                        {tab.label}
                      </button>
                    ))}
                  </div>
                </div>
                <div className="relative">
                  <pre className="p-3 rounded-xl bg-slate-950 text-slate-100 text-[11px] font-mono overflow-x-auto max-h-48">{mcpSnippets[mcpSnippetTab]}</pre>
                  <button type="button" onClick={() => void markCopied('snippet', mcpSnippets[mcpSnippetTab])} className="absolute top-2 right-2 p-1.5 rounded-lg bg-slate-800 hover:bg-slate-700 text-slate-200 cursor-pointer">
                    {copied === 'snippet' ? <Check className="w-3.5 h-3.5 text-emerald-400" /> : <Copy className="w-3.5 h-3.5" />}
                  </button>
                </div>
              </div>
            </>
          )}
        </div>

        <div className="lg:col-span-7 bg-panel rounded-2xl border border-slate-200/80 p-5 shadow-xs flex flex-col justify-between gap-4 min-h-[460px]">
          <div className="flex flex-col flex-1 gap-3">
            {/* Unified Top Action Bar matching Chat / Responses */}
            <div className="flex items-center justify-between gap-2.5">
              <span className="text-[11px] text-label-slate-400">
                {t('playground.shortcut_send_hint')}
              </span>
              <div className="flex items-center gap-2.5 shrink-0">
                <button
                  type="button"
                  onClick={handleClear}
                  className="px-3.5 py-1.5 rounded-xl border border-slate-200 hover:bg-slate-50 text-xs font-medium text-label-slate-700 transition-colors shadow-xs cursor-pointer"
                >
                  {t('playground.btn_clear')}
                </button>
                <button
                  type="button"
                  onClick={handlePrimarySubmit}
                  disabled={primaryDisabled}
                  className="flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
                >
                  {loading ? (
                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  ) : mode === 'image' ? (
                    <Sparkles className="w-3.5 h-3.5" />
                  ) : mode === 'audio' ? (
                    audioSubMode === 'stt' ? <Mic className="w-3.5 h-3.5" /> : audioSubMode === 'music' ? <Music className="w-3.5 h-3.5" /> : <Volume2 className="w-3.5 h-3.5" />
                  ) : (
                    <Play className="w-3.5 h-3.5" />
                  )}
                  <span>{primaryButtonLabel}</span>
                </button>
              </div>
            </div>

            {/* Unified Input Area matching Chat / Responses */}
            {mode === 'image' && (
              <textarea
                rows={3}
                value={imgPrompt}
                onChange={(e) => setImgPrompt(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                    e.preventDefault()
                    handlePrimarySubmit()
                  }
                }}
                placeholder={t('multimodal.prompt')}
                className="w-full p-3.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none font-sans"
              />
            )}

            {mode === 'audio' && audioSubMode === 'tts' && (
              <textarea
                rows={3}
                value={ttsText}
                onChange={(e) => setTtsText(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                    e.preventDefault()
                    handlePrimarySubmit()
                  }
                }}
                placeholder={t('multimodal.prompt')}
                className="w-full p-3.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none font-sans"
              />
            )}

            {mode === 'audio' && audioSubMode === 'stt' && (
              <div className="space-y-2">
                <label className="flex items-center justify-center gap-2 border border-dashed border-slate-300 rounded-xl px-4 py-3.5 bg-slate-50/60 cursor-pointer hover:border-violet-400 transition-colors">
                  <Upload className="w-4 h-4 text-label-slate-400 shrink-0" />
                  <span className="text-xs font-medium text-label-slate-700 truncate">{sttFile ? sttFile.name : t('multimodal.upload_audio')}</span>
                  <input type="file" accept="audio/*,.mp3,.wav,.m4a,.ogg,.flac,.webm" className="hidden" onChange={(e) => { setSttFile(e.target.files?.[0] || null); e.target.value = '' }} />
                </label>
                <input
                  type="text"
                  placeholder={t('multimodal.audio_url_placeholder')}
                  value={sttUrl}
                  onChange={(e) => setSttUrl(e.target.value)}
                  onKeyDown={(e) => {
                    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                      e.preventDefault()
                      handlePrimarySubmit()
                    }
                  }}
                  className="w-full px-3 py-2 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
                />
              </div>
            )}

            {mode === 'audio' && audioSubMode === 'music' && (
              <textarea
                rows={3}
                value={musicPrompt}
                onChange={(e) => setMusicPrompt(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                    e.preventDefault()
                    handlePrimarySubmit()
                  }
                }}
                placeholder={t('multimodal.prompt')}
                className="w-full p-3.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none font-sans"
              />
            )}

            {mode === 'video' && (
              <textarea
                rows={3}
                value={videoPrompt}
                onChange={(e) => setVideoPrompt(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                    e.preventDefault()
                    handlePrimarySubmit()
                  }
                }}
                placeholder={t('multimodal.prompt')}
                className="w-full p-3.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none font-sans"
              />
            )}

            {mode === 'mcp' && (
              <textarea
                rows={4}
                value={mcpArgsText}
                onChange={(e) => setMcpArgsText(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                    e.preventDefault()
                    handlePrimarySubmit()
                  }
                }}
                placeholder="{ }"
                className="w-full p-3.5 rounded-xl border border-slate-200 bg-slate-950 text-slate-100 text-[11px] font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-400 resize-none"
              />
            )}

            {error && (
              <div className="flex items-start gap-2 p-3 rounded-xl bg-rose-50 border border-rose-200/70 text-xs text-label-rose-700">
                <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
                <span className="break-words">{error}</span>
              </div>
            )}

            {mode === 'image' && (
              <div className="flex-1 flex flex-col gap-3">
                {loading ? (
                  renderLoadingStage()
                ) : (
                  <>
                    {activeTask && (!activeTask.modality || activeTask.modality === 'image') && renderTaskCard(activeTask)}
                    {imgResults.length > 0 ? (
                      <div className={`grid gap-3 ${imgResults.length > 1 ? 'grid-cols-1 sm:grid-cols-2' : 'grid-cols-1'}`}>
                        {imgResults.map((img, i) => {
                          const src = safeMediaHref(img.url || (img.b64_json ? `data:${img.mime_type || 'image/png'};base64,${img.b64_json}` : ''))
                          const imgExt = extFromMime(img.mime_type, 'png')
                          const downloadName = `lapwing-image-${i + 1}.${imgExt}`
                          const altText = img.revised_prompt || `image-${i + 1}`
                          return (
                            <div key={i} className="rounded-xl border border-slate-200/80 overflow-hidden bg-slate-50 space-y-2 p-2.5">
                              {src && (
                                <div className="group relative overflow-hidden rounded-lg bg-white border border-slate-100">
                                  <img
                                    src={src}
                                    alt={altText}
                                    title={t('multimodal.dblclick_zoom_hint')}
                                    onDoubleClick={() => setLightboxImage({ src, alt: altText, downloadName })}
                                    className={`w-full object-contain cursor-zoom-in ${imgResults.length > 1 ? 'max-h-80' : 'max-h-[460px]'}`}
                                  />
                                  <button
                                    type="button"
                                    onClick={() => setLightboxImage({ src, alt: altText, downloadName })}
                                    title={t('multimodal.dblclick_zoom_hint')}
                                    className="absolute top-2 right-2 p-1.5 rounded-lg bg-black/55 hover:bg-black/75 text-white opacity-0 group-hover:opacity-100 transition-opacity cursor-pointer"
                                  >
                                    <ZoomIn className="w-3.5 h-3.5" />
                                  </button>
                                  <span className="pointer-events-none absolute bottom-2 right-2 px-2 py-0.5 rounded-md bg-black/55 text-[10px] text-white opacity-0 group-hover:opacity-100 transition-opacity">
                                    {t('multimodal.dblclick_zoom_hint')}
                                  </span>
                                </div>
                              )}
                              {img.revised_prompt && <p className="text-[11px] text-label-slate-600 line-clamp-2">{img.revised_prompt}</p>}
                              {src && (
                                <div className="flex items-center gap-2">
                                  <a href={src} download={downloadName} className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-[11px] font-medium">
                                    <Download className="w-3 h-3" />
                                    {t('multimodal.download')}
                                  </a>
                                  <button type="button" onClick={() => void markCopied(`img-${i}`, img.url || src)} className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel text-[11px] text-label-slate-700 cursor-pointer">
                                    {copied === `img-${i}` ? <Check className="w-3 h-3 text-emerald-600" /> : <Copy className="w-3 h-3" />}
                                    {t('common.copy')}
                                  </button>
                                </div>
                              )}
                            </div>
                          )
                        })}
                      </div>
                    ) : !activeTask ? (
                      renderEmptyStage(<ImageIcon className="w-5 h-5" />, t('multimodal.empty_output'))
                    ) : null}
                  </>
                )}
              </div>
            )}

            {mode === 'audio' && (
              <div className="flex-1 flex flex-col gap-3">
                {loading ? (
                  renderLoadingStage()
                ) : (
                  <>
                    {activeTask && (!activeTask.modality || activeTask.modality === targetModality) && renderTaskCard(activeTask)}
                    {audioSubMode !== 'stt' && safeMediaHref(audioBlobUrl) && (
                      <div className="space-y-3 p-3.5 rounded-xl bg-slate-50 border border-slate-200/80">
                        <audio src={safeMediaHref(audioBlobUrl)} controls className="w-full" />
                        <a href={safeMediaHref(audioBlobUrl)} download={audioDownloadName} className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-xs font-medium">
                          <Download className="w-3.5 h-3.5" />
                          {t('multimodal.download')}
                        </a>
                      </div>
                    )}
                    {audioSubMode === 'stt' && sttResult && (
                      <div className="space-y-2">
                        <div className="p-3.5 rounded-xl bg-slate-50 border border-slate-200/80 text-xs text-label-slate-800 whitespace-pre-wrap leading-relaxed">{sttResult}</div>
                        <button type="button" onClick={() => void markCopied('stt', sttResult)} className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel text-[11px] cursor-pointer">
                          {copied === 'stt' ? <Check className="w-3 h-3 text-emerald-600" /> : <Copy className="w-3 h-3" />}
                          {t('common.copy')}
                        </button>
                      </div>
                    )}
                    {!activeTask && !(audioSubMode !== 'stt' && audioBlobUrl) && !(audioSubMode === 'stt' && sttResult) &&
                      renderEmptyStage(
                        audioSubMode === 'stt' ? (
                          <Mic className="w-5 h-5" />
                        ) : audioSubMode === 'music' ? (
                          <Music className="w-5 h-5" />
                        ) : (
                          <Volume2 className="w-5 h-5" />
                        ),
                        t('multimodal.empty_output')
                      )}
                    {audioSubMode === 'music' && recentTasks.length > 0 && (
                      <div className="space-y-2 pt-2 border-t border-slate-100">
                        <div className="text-[11px] font-semibold text-label-slate-600 flex items-center gap-1.5">
                          <Clock className="w-3.5 h-3.5" />
                          <span>{t('multimodal.recent_tasks')}</span>
                        </div>
                        <div className="space-y-1.5 max-h-56 overflow-y-auto">
                          {recentTasks.map((tk) => (
                            <button
                              key={tk.id}
                              type="button"
                              onClick={() => {
                                revokeAudioUrl()
                                setAudioBlobUrl('')
                                setActiveTask(tk)
                                setRawOutputJSON(summarizeForJSONView(tk))
                                setMetaInfo({
                                  provider: formatProvModel(tk.provider, tk.model, 'auto'),
                                  latency: '-',
                                  detail: tk.status,
                                })
                              }}
                              className="w-full flex items-center justify-between gap-2 px-3 py-2 rounded-lg border border-slate-200/70 bg-slate-50/50 hover:bg-slate-100 text-left text-[11px] cursor-pointer"
                            >
                              <span className="truncate font-mono text-label-slate-700">{tk.prompt_summary || tk.id}</span>
                              <span className="shrink-0 font-semibold text-label-slate-500">{tk.status}</span>
                            </button>
                          ))}
                        </div>
                      </div>
                    )}
                  </>
                )}
              </div>
            )}

            {mode === 'video' && (
              <div className="flex-1 flex flex-col gap-3">
                {loading ? (
                  renderLoadingStage()
                ) : activeTask ? (
                  renderTaskCard(activeTask)
                ) : (
                  renderEmptyStage(<Video className="w-5 h-5" />, t('multimodal.empty_output'))
                )}
                {recentTasks.length > 0 && (
                  <div className="space-y-2 pt-2 border-t border-slate-100">
                    <div className="text-[11px] font-semibold text-label-slate-600 flex items-center gap-1.5">
                      <Clock className="w-3.5 h-3.5" />
                      <span>{t('multimodal.recent_tasks')}</span>
                    </div>
                    <div className="space-y-1.5 max-h-60 overflow-y-auto">
                      {recentTasks.map((tk) => (
                        <button key={tk.id} type="button" onClick={() => { setActiveTask(tk); setRawOutputJSON(summarizeForJSONView(tk)) }} className={`w-full flex items-center justify-between gap-2 px-3 py-2 rounded-lg border text-left text-[11px] cursor-pointer transition-colors ${activeTask?.id === tk.id ? 'border-violet-300 bg-violet-50/50' : 'border-slate-200/70 bg-slate-50/50 hover:bg-slate-100'}`}>
                          <span className="truncate font-medium text-label-slate-700">{tk.prompt_summary || tk.id}</span>
                          <span className="shrink-0 font-mono text-label-slate-500">{tk.status}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            )}

            {mode !== 'mcp' && !loading && rawOutputJSON && (
              <div className="rounded-xl border border-slate-200/80 overflow-hidden">
                <div className="flex items-center justify-between px-3 py-2 bg-slate-50/80">
                  <button
                    type="button"
                    onClick={() => setShowRawJSON((v) => !v)}
                    className="inline-flex items-center gap-1.5 text-[11px] font-semibold text-label-slate-600 hover:text-label-violet-700 cursor-pointer"
                  >
                    <Code2 className="w-3.5 h-3.5" />
                    <span>{showRawJSON ? t('multimodal.raw_json_hide') : t('multimodal.raw_json_show')}</span>
                    {showRawJSON ? <ChevronUp className="w-3.5 h-3.5" /> : <ChevronDown className="w-3.5 h-3.5" />}
                  </button>
                  <button
                    type="button"
                    onClick={() => void markCopied('media-raw', rawOutputJSON)}
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-slate-200 bg-panel text-[10.5px] text-label-slate-600 hover:text-label-violet-700 cursor-pointer"
                  >
                    {copied === 'media-raw' ? <Check className="w-3 h-3 text-emerald-600" /> : <Copy className="w-3 h-3" />}
                    <span>{t('common.copy')}</span>
                  </button>
                </div>
                {showRawJSON && (
                  <pre className="p-3 bg-slate-950 text-slate-100 text-[11px] font-mono overflow-x-auto max-h-72 border-t border-slate-200/60">
                    {rawOutputJSON}
                  </pre>
                )}
              </div>
            )}

            {mode === 'mcp' && (
              <div className="flex-1 flex flex-col gap-3">
                {loading ? (
                  renderLoadingStage()
                ) : mcpResult ? (
                  <div className="space-y-2.5">
                    {renderMCPVisualOutput()}
                    <div className="rounded-xl border border-slate-200/80 overflow-hidden">
                      <div className="flex items-center justify-between px-3 py-2 bg-slate-50/80">
                        <button
                          type="button"
                          onClick={() => setMcpShowRawJSON((v) => !v)}
                          className="inline-flex items-center gap-1.5 text-[11px] font-semibold text-label-slate-600 hover:text-label-violet-700 cursor-pointer"
                        >
                          <Code2 className="w-3.5 h-3.5" />
                          <span>{mcpShowRawJSON ? t('multimodal.mcp_raw_json_hide') : t('multimodal.mcp_raw_json_show')}</span>
                          {mcpShowRawJSON ? <ChevronUp className="w-3.5 h-3.5" /> : <ChevronDown className="w-3.5 h-3.5" />}
                        </button>
                        <button
                          type="button"
                          onClick={() => void markCopied('mcp-raw', mcpResult)}
                          className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-slate-200 bg-panel text-[10.5px] text-label-slate-600 hover:text-label-violet-700 cursor-pointer"
                        >
                          {copied === 'mcp-raw' ? <Check className="w-3 h-3 text-emerald-600" /> : <Copy className="w-3 h-3" />}
                          <span>{t('common.copy')}</span>
                        </button>
                      </div>
                      {mcpShowRawJSON && (
                        <pre className="p-3 bg-slate-950 text-slate-100 text-[11px] font-mono overflow-x-auto max-h-72 border-t border-slate-200/60">
                          {mcpResult}
                        </pre>
                      )}
                    </div>
                  </div>
                ) : (
                  renderEmptyStage(<Plug className="w-5 h-5" />, t('multimodal.mcp_hint'))
                )}
              </div>
            )}
          </div>

          {/* Unified Bottom Metadata Footer matching Chat / Responses */}
          <div className="flex flex-wrap items-center justify-between gap-2 pt-3 border-t border-slate-100 text-[11px] text-label-slate-400 font-mono">
            <div className="flex items-center gap-1.5 min-w-0 flex-1">
              <span className="shrink-0 whitespace-nowrap">{t('playground.meta_provider')}:</span>
              <span
                className="font-semibold text-label-violet-700 bg-violet-50 px-2 py-0.5 rounded-md border border-violet-100 truncate min-w-0"
                title={displayedFooterProvider}
              >
                {displayedFooterProvider}
              </span>
            </div>
            <div className="flex items-center gap-4 shrink-0">
              <div>
                <span>{t('playground.meta_latency')}: </span>
                <span className="font-semibold text-label-slate-700">{metaInfo.latency}</span>
              </div>
              {metaInfo.detail && (
                <span className="px-1.5 py-0.5 rounded bg-slate-100 text-label-slate-600 text-[10.5px]">
                  {metaInfo.detail}
                </span>
              )}
            </div>
          </div>
        </div>
      </div>

      {lightboxImage &&
        createPortal(
          <div
            className="fixed inset-0 z-[9999] bg-black/85 backdrop-blur-sm flex flex-col p-4 sm:p-6"
            onClick={() => setLightboxImage(null)}
            role="dialog"
            aria-modal="true"
          >
            <div
              className="flex items-center justify-between gap-3 mb-3 shrink-0"
              onClick={(e) => e.stopPropagation()}
            >
              <span className="text-xs text-white/80 truncate max-w-[50vw]">
                {lightboxImage.alt}
              </span>
              <div className="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={() => setLightboxZoomed((v) => !v)}
                  className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg bg-white/10 hover:bg-white/20 text-white text-xs font-medium cursor-pointer transition-colors"
                >
                  {lightboxZoomed ? <ZoomOut className="w-3.5 h-3.5" /> : <ZoomIn className="w-3.5 h-3.5" />}
                  <span>{lightboxZoomed ? t('multimodal.zoom_reset') : t('multimodal.zoom_in')}</span>
                </button>
                {safeMediaHref(lightboxImage.src) && (
                  <a
                    href={safeMediaHref(lightboxImage.src)}
                    download={lightboxImage.downloadName}
                    className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg bg-violet-600 hover:bg-violet-500 text-white text-xs font-medium transition-colors"
                  >
                    <Download className="w-3.5 h-3.5" />
                    <span>{t('multimodal.download')}</span>
                  </a>
                )}
                <button
                  type="button"
                  onClick={() => setLightboxImage(null)}
                  aria-label="Close"
                  className="p-1.5 rounded-lg bg-white/10 hover:bg-white/20 text-white cursor-pointer transition-colors"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>
            </div>
            <div className="flex-1 min-h-0 flex overflow-auto">
              {safeMediaHref(lightboxImage.src) && (
                <img
                  src={safeMediaHref(lightboxImage.src)}
                  alt={lightboxImage.alt}
                  onClick={(e) => e.stopPropagation()}
                  onDoubleClick={(e) => {
                    e.stopPropagation()
                    setLightboxZoomed((v) => !v)
                  }}
                  className={`m-auto rounded-lg shadow-2xl select-none ${lightboxZoomed
                    ? 'max-w-none max-h-none cursor-zoom-out'
                    : 'max-w-[92vw] max-h-[84vh] object-contain cursor-zoom-in'
                    }`}
                />
              )}
            </div>
          </div>,
          document.body
        )}
    </>
  )
}
