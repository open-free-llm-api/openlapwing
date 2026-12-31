export type CurlModality = 'chat' | 'image' | 'tts' | 'transcribe' | 'music' | 'video' | 'embedding' | 'decision' | 'other'

export interface MultimodalCurlOptions {
  baseOrigin: string
  model: string
  modality: CurlModality
  hasApiKey?: boolean
  targetProvider?: string
  prompt?: string
  secondText?: string
  dimensions?: number
  encodingFormat?: string
  decisionPayload?: Record<string, unknown>
  size?: string
  aspectRatio?: string
  n?: number
  voice?: string
  responseFormat?: string
  speed?: number
  durationSeconds?: number
  videoDuration?: number
  videoAspect?: string
  videoResolution?: string
  instrumental?: boolean
}

function shellSingleQuote(str: string): string {
  return `'${str.replace(/'/g, `'\\''`)}'`
}

function safeFileExt(raw: string, fallback: string): string {
  const cleaned = (raw || '').toLowerCase().replace(/[^a-z0-9]/g, '')
  return cleaned || fallback
}

export function multimodalEndpointPath(modality: CurlModality): string {
  switch (modality) {
    case 'image':
      return '/v1/images/generations'
    case 'tts':
      return '/v1/audio/speech'
    case 'transcribe':
      return '/v1/audio/transcriptions'
    case 'music':
      return '/v1/audio/music'
    case 'video':
      return '/v1/videos'
    case 'embedding':
      return '/v1/embeddings'
    case 'decision':
      return '/v1/decisions'
    default:
      return '/v1/chat/completions'
  }
}

export function buildMultimodalCurl(opts: MultimodalCurlOptions): string {
  const base = (opts.baseOrigin || 'http://127.0.0.1:8399').trim().replace(/\/+$/, '')
  const modelId = (opts.model || 'auto').trim() || 'auto'
  const authHeader = opts.hasApiKey
    ? ` \\\n  -H 'Authorization: Bearer <YOUR_LAPWING_API_KEY>'`
    : ''
  const provHeader =
    opts.targetProvider && opts.targetProvider !== 'auto'
      ? ` \\\n  -H ${shellSingleQuote(`X-Target-Provider: ${opts.targetProvider}`)}`
      : ''

  switch (opts.modality) {
    case 'image': {
      const payload: Record<string, unknown> = {
        model: modelId,
        prompt: (opts.prompt || '').trim() || 'A minimalist purple lapwing icon on white background',
        size: opts.size || '1024x1024',
      }
      if (opts.aspectRatio) payload.aspect_ratio = opts.aspectRatio
      if (opts.n && opts.n > 1) payload.n = opts.n
      return `curl ${shellSingleQuote(`${base}/v1/images/generations`)} \\\n  -H 'Content-Type: application/json'${authHeader}${provHeader} \\\n  -d ${shellSingleQuote(JSON.stringify(payload))}`
    }
    case 'tts': {
      const fmt = safeFileExt(opts.responseFormat || 'mp3', 'mp3')
      const payload: Record<string, unknown> = {
        model: modelId,
        input: (opts.prompt || '').trim() || 'Hello from OpenLapwing',
        voice: (opts.voice || '').trim() || 'alloy',
        response_format: fmt,
      }
      if (opts.speed && opts.speed !== 1) payload.speed = opts.speed
      return `curl ${shellSingleQuote(`${base}/v1/audio/speech`)} \\\n  -H 'Content-Type: application/json'${authHeader}${provHeader} \\\n  -d ${shellSingleQuote(JSON.stringify(payload))} \\\n  --output ${shellSingleQuote(`speech.${fmt}`)}`
    }
    case 'transcribe': {
      const fmtFlag =
        opts.responseFormat && opts.responseFormat !== 'json'
          ? ` \\\n  --form-string ${shellSingleQuote(`response_format=${opts.responseFormat}`)}`
          : ''
      return `curl ${shellSingleQuote(`${base}/v1/audio/transcriptions`)}${authHeader}${provHeader} \\\n  --form-string ${shellSingleQuote(`model=${modelId}`)} \\\n  -F 'file=@sample.wav'${fmtFlag}`
    }
    case 'music': {
      const payload: Record<string, unknown> = {
        model: modelId,
        prompt: (opts.prompt || '').trim() || 'Warm lo-fi synth coding beat',
        duration: opts.durationSeconds || 30,
      }
      if (opts.instrumental) payload.instrumental = true
      return `curl ${shellSingleQuote(`${base}/v1/audio/music`)} \\\n  -H 'Content-Type: application/json'${authHeader}${provHeader} \\\n  -d ${shellSingleQuote(JSON.stringify(payload))}`
    }
    case 'video': {
      const payload: Record<string, unknown> = {
        model: modelId,
        prompt: (opts.prompt || '').trim() || 'A sleek purple bird soaring over misty mountains',
        duration: opts.videoDuration || 5,
        aspect_ratio: opts.videoAspect || '16:9',
      }
      if (opts.videoResolution) payload.resolution = opts.videoResolution
      const inlineAuth = authHeader ? ` -H 'Authorization: Bearer <YOUR_LAPWING_API_KEY>'` : ''
      return (
        `curl ${shellSingleQuote(`${base}/v1/videos`)} \\\n  -H 'Content-Type: application/json'${authHeader}${provHeader} \\\n  -d ${shellSingleQuote(JSON.stringify(payload))}\n` +
        `# Poll status: curl ${shellSingleQuote(`${base}/v1/tasks/<TASK_ID>`)}${inlineAuth}\n` +
        `# Download:    curl -L ${shellSingleQuote(`${base}/v1/tasks/<TASK_ID>/content`)}${inlineAuth} --output video.mp4`
      )
    }
    case 'embedding': {
      const textA = (opts.prompt || '').trim() || 'OpenLapwing unifies local coding agent gateways.'
      const textB = (opts.secondText || '').trim()
      const payload: Record<string, unknown> = {
        model: modelId,
        input: textB ? [textA, textB] : textA,
      }
      if (opts.dimensions && opts.dimensions > 0) payload.dimensions = opts.dimensions
      if (opts.encodingFormat && opts.encodingFormat !== 'float') payload.encoding_format = opts.encodingFormat
      return `curl ${shellSingleQuote(`${base}/v1/embeddings`)} \\\n  -H 'Content-Type: application/json'${authHeader}${provHeader} \\\n  -d ${shellSingleQuote(JSON.stringify(payload))}`
    }
    case 'decision': {
      const payload: Record<string, unknown> = opts.decisionPayload || {
        model: modelId,
        input: (opts.prompt || '').trim() || 'The customer received a cracked screen and wants an immediate replacement.',
        questions: {
          is_damaged: {
            type: 'noul',
            instructions: 'Did the item arrive physically damaged?',
          },
        },
      }
      return `curl ${shellSingleQuote(`${base}/v1/decisions`)} \\\n  -H 'Content-Type: application/json'${authHeader}${provHeader} \\\n  -d ${shellSingleQuote(JSON.stringify(payload))}`
    }
    default: {
      const payload = {
        model: modelId,
        messages: [{ role: 'user', content: 'Hi' }],
      }
      return `curl ${shellSingleQuote(`${base}/v1/chat/completions`)} \\\n  -H 'Content-Type: application/json'${authHeader}${provHeader} \\\n  -d ${shellSingleQuote(JSON.stringify(payload))}`
    }
  }
}
