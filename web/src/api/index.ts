import i18n from '../i18n'

export interface ProviderHealth {
  name: string
  type?: string
  active?: boolean
  status: string
  total_calls?: number
  success_calls?: number
  success_rate?: number
  avg_latency_ms?: number
  last_latency_ms?: number
  last_check?: string
  last_error?: string
  frozen?: boolean
  frozen_remaining_ms?: number
  frozen_until_unix_ms?: number
  frozen_reason?: string
  frozen_level?: number
}

export interface StatsData {
  gateway_requests?: number
  setup_activity?: { playground_succeeded: boolean; client_succeeded: boolean }
  total_requests: number
  total_tokens: number
  avg_duration_ms?: number
  avg_latency_ms?: number
  cached_tokens?: number
  reasoning_tokens?: number
  requests_today?: number
  daily_stats?: { date: string; input_tokens: number }[]
  prompt_tokens_today?: number
  tokens_today?: number
  cached_tokens_today?: number
  cache_hit_rate?: number
  paused?: boolean
  success_rate?: number
  upstream_count?: number
  available_models?: number
  providers?: ProviderHealth[]
  frozen_providers?: FrozenProviderStatus[]
}

export interface ChartPoint {
  prompt_tokens?: number
  failed_calls?: number
  timed_calls?: number
  duration_sum_ms?: number
  label?: string
  time?: string
  requests?: number
  tokens?: number
  total_calls?: number
  total_tokens?: number
  cached_tokens?: number
  avg_latency_ms?: number
}

export type HealthStatus = Record<string, string>

export interface AttemptRecord {
  ordinal: number
  provider: string
  model: string
  outcome: string
  status_code?: number
  duration_ms: number
  error_summary?: string
}

export interface LogItem {
  id: number | string
  timestamp?: string
  created_at?: string
  date?: string
  hour?: string
  client?: string
  client_name?: string
  provider: string
  model: string
  requested_model?: string
  actual_model?: string
  prompt_tokens?: number
  completion_tokens?: number
  input_tokens?: number
  output_tokens?: number
  cached_tokens?: number
  reasoning_tokens?: number
  total_tokens?: number
  uncached_input_tokens?: number
  duration_ms: number
  ttft_ms?: number
  output_tps?: number
  status_code?: number
  status?: number
  source?: 'gateway' | 'session_log' | string
  success?: boolean
  error_msg?: string
  error_message?: string
  attempts?: AttemptRecord[]
  modality?: string
  media_count?: number
  task_id?: string
}

export interface MediaTask {
  id: string
  object?: string
  modality: string
  provider: string
  model: string
  upstream_task_id?: string
  status: 'queued' | 'in_progress' | 'completed' | 'failed' | string
  progress: number
  prompt_summary?: string
  output_url?: string
  video_url?: string
  audio_url?: string
  image_url?: string
  content_url?: string
  local_media_id?: string
  mime_type?: string
  error?: string
  created_at: number
  updated_at: number
  completed_at?: number
  expires_at?: number
}

export interface ImageGenResult {
  created: number
  data: { url?: string; b64_json?: string; mime_type?: string; revised_prompt?: string }[]
  model?: string
  provider_used?: string
  executed_model?: string
  task?: MediaTask
}

export interface MusicGenResult {
  b64_json?: string
  audio_url?: string
  content_type?: string
  format?: string
  provider_used?: string
  executed_model?: string
  task?: MediaTask
}

export interface MCPToolDefinition {
  name: string
  description: string
  inputSchema: Record<string, any>
}

export interface MCPAgentStatus {
  id: string
  name: string
  config_path: string
  supported: boolean
  configured: boolean
  url?: string
}

export interface MCPAgentStatusResponse {
  endpoint: string
  has_api_key: boolean
  tools: MCPToolDefinition[]
  agents: MCPAgentStatus[]
}

export interface LogsResponse {
  items: LogItem[]
  total: number
  page: number
  page_size: number
  clients: string[]
}

export interface UsageSummary {
  total_requests: number
  success_requests: number
  success_rate: number
  total_tokens: number
  prompt_tokens: number
  uncached_input_tokens: number
  completion_tokens: number
  cached_tokens: number
  reasoning_tokens: number
  cache_hit_rate: number
  avg_tps: number
  avg_ttft_ms: number
}

export interface UsageSeriesPoint {
  label: string
  requests: number
  success_requests: number
  success_rate: number
  tokens: number
  prompt_tokens: number
  cached_tokens: number
  cache_hit_rate: number
}

export interface ProviderUsageStat {
  provider: string
  requests: number
  success_requests: number
  success_rate: number
  total_tokens: number
  prompt_tokens: number
  cached_tokens: number
  cache_hit_rate: number
  avg_tps: number
  avg_ttft_ms: number
}

export interface ModelUsageStat {
  model: string
  requests: number
  success_requests: number
  success_rate: number
  total_tokens: number
  prompt_tokens: number
  cached_tokens: number
  cache_hit_rate: number
  avg_tps: number
  avg_ttft_ms: number
}

export interface ClientUsageStat {
  client: string
  requests: number
  success_requests: number
  success_rate: number
  total_tokens: number
  prompt_tokens: number
  cached_tokens: number
  cache_hit_rate: number
  avg_tps: number
  avg_ttft_ms: number
}

export interface LogsAnalyticsResponse {
  summary: UsageSummary
  series: UsageSeriesPoint[]
  clients?: ClientUsageStat[]
  providers: ProviderUsageStat[]
  models: ModelUsageStat[]
  filters: {
    clients: string[]
    providers: string[]
    models: string[]
    status_codes: number[]
  }
  last_sync_at: number
}

export interface SessionSyncResponse {
  imported: number
  skipped: number
  scanned_files: number
  last_sync_at: number
  by_client?: Record<string, number>
}

export interface ModelHealth {
  available: boolean
  disabled?: boolean
  latency_ms?: number
  error?: string
  updated_at?: number
}

export interface QuotaSpec {
  quota_type?: string
  scope?: string
  pool_key?: string
  rpm?: number
  rpd?: number
}

export interface ProviderConfig {
  name: string
  label?: string
  type: string
  source?: 'manual' | 'freellm_vault' | 'freellm_curated' | string
  cloud_id?: string
  auth_type?: 'api_key' | 'credentials_json' | string
  base_url?: string
  project_id?: string
  location?: string
  api_key: string
  credentials_json?: string
  models: string[]
  model_status?: Record<string, ModelHealth>
  models_fetched_at?: number
  quota_spec?: QuotaSpec
  model_quotas?: Record<string, QuotaSpec>
}

export interface SyncedRunningAgent {
  id: string
  name: string
  running_sessions: number
}

export interface RouteTarget {
  provider?: string
  model: string
  enabled?: boolean
}

export interface RouteConfig {
  id: string
  description?: string
  strategy?: 'priority' | 'round_robin' | 'auto_pool' | string
  enabled?: boolean
  targets?: RouteTarget[]
}

export interface RouteTargetStatus {
  provider?: string
  model: string
  enabled: boolean
  available: boolean
  matched_providers?: string[]
  reason?: string
  latency_ms?: number
  frozen?: boolean
  frozen_remaining_ms?: number
  frozen_until_unix_ms?: number
  frozen_reason?: string
}

export interface FrozenProviderStatus {
  provider: string
  label?: string
  remaining_ms: number
  until_unix_ms?: number
  reason?: string
  level?: number
}

export interface RouteStatusItem {
  id: string
  description?: string
  strategy: 'priority' | 'round_robin' | 'auto_pool' | string
  enabled: boolean
  builtin: boolean
  overrides_model: boolean
  available: boolean
  all_frozen?: boolean
  frozen_remaining_ms?: number
  available_targets: number
  enabled_targets: number
  total_targets: number
  pool_providers?: number
  pool_models?: number
  modality?: string
  modalities?: string[]
  targets: RouteTargetStatus[]
}

export interface MediaPoolStatus {
  modality: string
  endpoint: string
  available_models: number
  pool_providers: number
  targets: RouteTargetStatus[]
}

export interface GatewayConfig {
  host: string
  port: string
  proxy_url: string
  db_path: string
  api_key: string
  default_model: string
  fallback_model?: string
  active_providers: string[]
  affinity_policy: string
  auto_fallback?: boolean
  log_retention_days?: number
  verbose_logging?: boolean
  launch_at_login?: boolean
  minimize_to_tray?: boolean
  telemetry_enabled?: boolean
  setup_completed?: boolean
  allow_lan: boolean
  providers: ProviderConfig[]
  routes?: RouteConfig[]
}

export interface ConfigResponse {
  config: GatewayConfig
  lan: {
    allow_lan: boolean
    local_ip: string
    port: string
    lan_url: string
  }
  listen_port?: string
  listen_allow_lan?: boolean
  pending_restart?: boolean
  host_os?: string
  host_arch?: string
  version?: string
  upgraded_from?: string
}

export interface GatewayHealthResponse {
  status: string
  port?: string
  listen_port?: string
  listen_allow_lan?: boolean
  pending_restart?: boolean
  paused?: boolean
  host_os?: string
  host_arch?: string
  version?: string
  upgraded_from?: string
  channel?: string
  commit?: string
  build_time?: string
  go_version?: string
}

export interface UpdateCheckResult {
  current_version: string
  channel: string
  app_mode?: 'desktop' | 'cli' | string
  latest_version?: string
  update_available: boolean
  status: 'up_to_date' | 'update_available' | 'no_releases' | 'error'
  release_url?: string
  download_url?: string
  release_notes?: string
  published_at?: string
  checked_at: string
  cached?: boolean
  error?: string
  self_update_supported?: boolean
  self_update_reason?: string
  self_update_detail?: string
  asset_name?: string
  asset_size?: number
}

export type SelfUpdatePhase =
  | 'idle'
  | 'downloading'
  | 'verifying'
  | 'preparing'
  | 'ready'
  | 'applying'
  | 'restarting'
  | 'error'

export interface SelfUpdateStatus {
  phase: SelfUpdatePhase
  target_version?: string
  asset_name?: string
  bytes_downloaded?: number
  bytes_total?: number
  percent: number
  speed_bytes_per_sec?: number
  error?: string
  supported: boolean
  unsupported_reason?: string
  unsupported_detail?: string
}

export interface AgentInfo {
  id: string
  name: string
  config_path: string
  status: 'configured' | 'unconfigured'
  integration_mode?: 'proxy' | 'config_only'
  supports_proxy?: boolean
  active_mode?: 'gateway' | 'direct_provider' | 'config_only' | 'none'
  active_provider?: string
  active_base_url?: string
  auth_configured?: boolean
  auth_mode?: string
  masked_api_key?: string
  active_model?: string
  backup_exists: boolean
  cli_installed?: boolean
  cli_path?: string
  running_sessions?: number
  host_os?: 'darwin' | 'windows' | 'linux' | string
  install_command?: string
  install_alt?: string
  install_url?: string
}

export interface ConfigOnlyInspection {
  agent_id: string
  auth_mode: string
  has_api_key: boolean
  has_oauth_creds?: boolean
  masked_api_key?: string
  model?: string
  google_project?: string
  google_region?: string
  vertex_project?: string
  vertex_region?: string
  config_path?: string
  settings_path?: string
  env_path: string
  backup_exists?: boolean
}

export interface ModelScoreEntry {
  name?: string
  aa_intelligence?: number
  aa_coding?: number
  aa_agentic?: number
  aa_engineering?: number
  aa_speed?: number
  aa_ttft?: number
  tier?: 'S' | 'A' | 'B' | 'C' | string
  categories?: string[]
  context?: number
  free?: boolean
  freellm_path?: string
}

export interface ModelScoresResponse {
  version: string
  source: string
  model_count: number
  scores: Record<string, ModelScoreEntry>
}

export interface ModelItem {
  id: string
  object: string
  created: number
  owned_by: string
  providers?: string[]
  available_providers?: string[]
  unavailable_providers?: string[]
  all_providers?: string[]
  description?: string
  latency_ms?: number
  available?: boolean
  is_auto?: boolean
  is_route?: boolean
  route_strategy?: string
  overrides_model?: boolean
  modality?: string
  modalities?: string[]
}

export interface BackupExportResponse {
  filename: string
  content: string
  encrypted: boolean
  include_secrets: boolean
  provider_count: number
}

export interface BackupPreviewProvider {
  name: string
  label?: string
  type: string
  models_count: number
  has_secret: boolean
}

export interface BackupPreviewResponse {
  valid: boolean
  encrypted: boolean
  include_secrets: boolean
  created_at: string
  provider_count: number
  default_model: string
  fallback_model?: string
  active_providers: string[]
  providers: BackupPreviewProvider[]
}

export interface CloudSession {
  auto_sync?: boolean
  catalog_claimed?: boolean
  catalog_version?: string
  logged_in: boolean
  user_id?: string
  email?: string
  name?: string
  avatar_url?: string
  is_pro: boolean
  plan?: string
  plan_expires_at?: string
  last_sync_at?: number
}

export interface CloudCatalogSyncMeta {
  catalog_version?: string
  last_catalog_sync_at?: string
  can_free_sync?: boolean
  has_catalog_changes?: boolean
  added_providers_count?: number
  added_models_count?: number
  deprecated_models_count?: number
  deprecated_providers_count?: number
  free_catalog_slugs?: string[]
  free_provider_count?: number
  plus_provider_count?: number
  total_provider_count?: number
  total_model_count?: number
  vault_free_limit?: number
  vault_imported_ids?: string[]
  vault_requires_plus?: boolean
}

export interface CloudAccountState extends CloudCatalogSyncMeta {
  catalog_claimed: boolean
  catalog_version: string
  claimed_at: string
  vault_imported_count?: number
}

export interface CloudResourcePreviewItem {
  id: string
  slug?: string
  name: string
  base_url?: string
  model_count?: number
  free_eligible?: boolean
  models?: string[]
  added_models?: string[]
  deprecated_models?: string[]
  provider_deprecated?: boolean
  diff_status?: 'new' | 'existing' | 'custom'
  local_name?: string
  local_base_url?: string
}

export interface CloudResourcePreview extends CloudCatalogSyncMeta {
  kind: 'catalog' | 'vault'
  local_catalog_version?: string
  catalog_claimed?: boolean
  local_only_count?: number
  providers: CloudResourcePreviewItem[]
}

export interface CloudImportError extends Error, CloudCatalogSyncMeta {
  code?: string
  reason?: string
}

export interface CloudSyncResult {
  success: boolean
  not_modified?: boolean
  added_count: number
  updated_count: number
  curated_count: number
  vault_count: number
  added_models_count?: number
  deprecated_models_count?: number
  deprecated_providers_count?: number
  synced_at: number
  message?: string
}

export interface CloudClearResult {
  success: boolean
  cleared_curated: number
  cleared_vault: number
  retained_manual: number
  message: string
}

export interface DeepLinkPending {
  id: string
  has_api_key: boolean
  action: string
  name: string
  label?: string
  provider_type: string
  base_url?: string
  models?: string[]
  source: string
}

export interface TelemetryPreview {
  enabled: boolean
  config_enabled: boolean
  effective_active: boolean
  disabled_reason: '' | 'user_disabled' | 'env_disabled' | 'dev_build' | 'no_endpoint'
  endpoint_configured: boolean
  endpoint_host: string
  env_disabled: boolean
  debug_mode: boolean
  install_id: string
  sample_payload: {
    event: string
    distinct_id: string
    uuid?: string
    timestamp: string
    properties: Record<string, unknown>
  }
}

export interface BackupImportResponse {
  success: boolean
  provider_count: number
  restart_required?: boolean
  message: string
}

export type CloudFunnelEventType = 'paywall_impression' | 'paywall_cta_click'
export type CloudFunnelTriggerSurface =
  | 'vault_limit'
  | 'catalog_update'
  | 'plus_provider'
  | 'auto_sync'
  | 'settings_upgrade'
  | 'account_menu'

const FUNNEL_KEY_PREFIX = 'lapwing_funnel:'
const funnelMemorySent = new Set<string>()
let funnelStoragePruned = false

function pruneStaleFunnelKeys(todayUtc: string): void {
  if (funnelStoragePruned) return
  funnelStoragePruned = true
  try {
    const cutoffMs = Date.parse(`${todayUtc}T00:00:00Z`) - 7 * 86400 * 1000
    const toRemove: string[] = []
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i)
      if (!key || !key.startsWith(FUNNEL_KEY_PREFIX)) continue
      const datePart = key.slice(FUNNEL_KEY_PREFIX.length, FUNNEL_KEY_PREFIX.length + 10)
      const ts = Date.parse(`${datePart}T00:00:00Z`)
      if (Number.isNaN(ts) || ts < cutoffMs) {
        toRemove.push(key)
      }
    }
    for (const k of toRemove) {
      localStorage.removeItem(k)
    }
  } catch {
    // ignore storage errors
  }
}

function sendCloudFunnelEvent(
  eventType: CloudFunnelEventType,
  triggerSurface: CloudFunnelTriggerSurface,
  userId?: string
): void {
  const todayUtc = new Date().toISOString().slice(0, 10)
  const actor = (userId || '').trim() || 'current'
  const dedupeKey = `${FUNNEL_KEY_PREFIX}${todayUtc}:${actor}:${eventType}:${triggerSurface}`

  // Synchronous check-and-set BEFORE fetch() guarantees React 19 StrictMode
  // double-invoked effects emit at most 1 request.
  if (funnelMemorySent.has(dedupeKey)) return
  try {
    pruneStaleFunnelKeys(todayUtc)
    if (localStorage.getItem(dedupeKey) === '1') {
      funnelMemorySent.add(dedupeKey)
      return
    }
    localStorage.setItem(dedupeKey, '1')
  } catch {
    // Private/restricted storage: in-memory Set still dedupes for session
  }
  funnelMemorySent.add(dedupeKey)

  try {
    void fetch('/api/cloud/funnel-event', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        event_type: eventType,
        trigger_surface: triggerSurface,
      }),
      keepalive: true,
    }).catch(() => {})
  } catch {
    // strictly fire-and-forget, never throw
  }
}

async function request<T>(url: string, options?: RequestInit): Promise<T> {
  try {
    const langHeader = (i18n.language || 'zh').replace(/[^\x20-\x7E]/g, '').trim() || 'zh'
    const res = await fetch(url, {
      ...options,
      headers: {
        'Content-Type': 'application/json',
        'Accept-Language': langHeader,
        ...options?.headers,
      },
    })
    const rawText = await res.text()
    if (!res.ok) {
      let errMsg = rawText.trim()
      let errCode: string | undefined
      let parsedObj: Record<string, unknown> | null = null
      if (errMsg.startsWith('{')) {
        try {
          const parsed = JSON.parse(errMsg)
          if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
            parsedObj = parsed as Record<string, unknown>
          }
          if (typeof parsed?.code === 'string' && parsed.code) {
            errCode = parsed.code
          }
          if (typeof parsed?.error === 'string' && parsed.error) {
            errMsg = parsed.error
          } else if (typeof parsed?.error?.message === 'string' && parsed.error.message) {
            errMsg = parsed.error.message
          } else if (typeof parsed?.message === 'string' && parsed.message) {
            errMsg = parsed.message
          }
        } catch {
          // keep original rawText
        }
      }
      const error = new Error(errMsg || i18n.t('common.err_request_failed', { status: res.status })) as CloudImportError & {
        status?: number
      }
      error.status = res.status
      if (errCode) {
        error.code = errCode
      }
      if (parsedObj) {
        if (typeof parsedObj.catalog_version === 'string') error.catalog_version = parsedObj.catalog_version
        if (typeof parsedObj.last_catalog_sync_at === 'string') error.last_catalog_sync_at = parsedObj.last_catalog_sync_at
        if (typeof parsedObj.can_free_sync === 'boolean') error.can_free_sync = parsedObj.can_free_sync
        if (typeof parsedObj.has_catalog_changes === 'boolean') {
          error.has_catalog_changes = parsedObj.has_catalog_changes
        }
        if (typeof parsedObj.added_providers_count === 'number') {
          error.added_providers_count = parsedObj.added_providers_count
        }
        if (typeof parsedObj.added_models_count === 'number') {
          error.added_models_count = parsedObj.added_models_count
        }
        if (typeof parsedObj.deprecated_models_count === 'number') {
          error.deprecated_models_count = parsedObj.deprecated_models_count
        }
        if (typeof parsedObj.deprecated_providers_count === 'number') {
          error.deprecated_providers_count = parsedObj.deprecated_providers_count
        }
        if (Array.isArray(parsedObj.free_catalog_slugs)) {
          error.free_catalog_slugs = parsedObj.free_catalog_slugs.filter(
            (s): s is string => typeof s === 'string'
          )
        }
        if (typeof parsedObj.free_provider_count === 'number') {
          error.free_provider_count = parsedObj.free_provider_count
        }
        if (typeof parsedObj.plus_provider_count === 'number') {
          error.plus_provider_count = parsedObj.plus_provider_count
        }
        if (typeof parsedObj.total_provider_count === 'number') {
          error.total_provider_count = parsedObj.total_provider_count
        }
        if (typeof parsedObj.total_model_count === 'number') {
          error.total_model_count = parsedObj.total_model_count
        }
        if (typeof parsedObj.vault_free_limit === 'number') {
          error.vault_free_limit = parsedObj.vault_free_limit
        }
        if (Array.isArray(parsedObj.vault_imported_ids)) {
          error.vault_imported_ids = parsedObj.vault_imported_ids.filter(
            (s): s is string => typeof s === 'string'
          )
        }
        if (typeof parsedObj.vault_requires_plus === 'boolean') {
          error.vault_requires_plus = parsedObj.vault_requires_plus
        }
        if (typeof parsedObj.reason === 'string') {
          error.reason = parsedObj.reason
        }
      }
      throw error
    }
    if (!rawText.trim()) {
      return {} as T
    }
    try {
      const parsed = JSON.parse(rawText)
      if (
        parsed &&
        typeof parsed === 'object' &&
        Array.isArray((parsed as any).synced_running_agents) &&
        (parsed as any).synced_running_agents.length > 0 &&
        typeof window !== 'undefined'
      ) {
        window.dispatchEvent(
          new CustomEvent<SyncedRunningAgent[]>('lapwing:agent-sync-notice', {
            detail: (parsed as any).synced_running_agents,
          })
        )
      }
      return parsed as T
    } catch {
      throw new Error(
        `Unexpected non-JSON response (HTTP ${res.status}): ${rawText.slice(0, 120)}`
      )
    }
  } catch (err: any) {
    const msg = String(err?.message || err || '')
    if (
      msg.includes('Load failed') ||
      msg.includes('Failed to fetch') ||
      msg.includes('NetworkError') ||
      msg.includes('The network connection was lost')
    ) {
      throw new Error(i18n.t('common.err_network_restarting'))
    }
    throw err
  }
}

export interface ProtocolCheckItem {
  protocol: 'openai_chat' | 'openai_responses' | 'anthropic_messages' | 'gemini_native' | string
  label: string
  endpoint: string
  ok: boolean
  status_code: number
  latency_ms: number
  provider?: string
  resolved_model?: string
  input_tokens?: number
  output_tokens?: number
  error?: string
}

export interface ProtocolCheckResponse {
  ok: boolean
  passed: number
  total: number
  model: string
  paused: boolean
  auth_enabled: boolean
  total_tokens: number
  duration_ms: number
  results: ProtocolCheckItem[]
}

export const api = {
  // 01 Overview
  getStats: () => request<StatsData>('/api/stats'),
  getChart: (range = '24h', source?: 'gateway') =>
    request<{ points: ChartPoint[] }>(
      `/api/chart?range=${encodeURIComponent(range)}${source ? `&source=${encodeURIComponent(source)}` : ''}`
    ),
  getHealth: () => request<HealthStatus>('/api/check-health'),
  getGatewayHealth: () => request<GatewayHealthResponse>('/api/health'),
  checkForUpdates: (force = false) =>
    request<UpdateCheckResult>(`/api/update/check${force ? '?force=1' : ''}`),
  getUpdateStatus: () => request<SelfUpdateStatus>('/api/update/status'),
  startUpdateDownload: () => request<SelfUpdateStatus>('/api/update/download', { method: 'POST' }),
  cancelUpdateDownload: () => request<SelfUpdateStatus>('/api/update/cancel', { method: 'POST' }),
  applyUpdate: () => request<SelfUpdateStatus>('/api/update/apply', { method: 'POST' }),
  reloadGateway: () => request<{ success: boolean; message: string; restart_required?: boolean }>('/api/gateway/reload', { method: 'POST' }),
  toggleGateway: () => request<{ success: boolean; paused: boolean }>('/api/gateway/toggle', { method: 'POST' }),
  stopGateway: () => request<{ success: boolean; message: string }>('/api/gateway/stop', { method: 'POST' }),
  checkGatewayProtocols: (model?: string, protocol?: string) =>
    request<ProtocolCheckResponse>('/api/gateway/protocol-check', {
      method: 'POST',
      body: JSON.stringify({ model: model || 'auto', ...(protocol ? { protocol } : {}) }),
    }),
  openExternal: (url: string) =>
    request<{ success?: boolean }>('/api/open-external', {
      method: 'POST',
      body: JSON.stringify({ url }),
    }),

  // 02 Providers & Settings
  getConfig: () => request<ConfigResponse>('/api/config'),
  saveConfig: (cfg: GatewayConfig) => request<{ success: boolean; restart_required?: boolean; message: string }>('/api/config', {
    method: 'POST',
    body: JSON.stringify(cfg),
  }),
  testProxy: (proxy_url: string) =>
    request<{ success: boolean; mode: string; latency_ms?: number; message: string }>('/api/proxy/test', {
      method: 'POST',
      body: JSON.stringify({ proxy_url }),
    }),
  clearLogs: () => request<{ success: boolean; message: string }>('/api/logs/clear', { method: 'POST' }),
  getTelemetryPreview: () => request<TelemetryPreview>('/api/telemetry/preview'),
  resetTelemetryId: () => request<TelemetryPreview>('/api/telemetry/reset-id', { method: 'POST' }),
  saveUISettings: (settings: { language: string }) =>
    request<{ success: boolean }>('/api/ui/settings', {
      method: 'POST',
      body: JSON.stringify(settings),
    }),
  testProvider: (provider: string) =>
    request<{
      provider?: string
      model?: string
      status: string
      latency_ms: number
      error?: string
      updated_at?: number
      provider_disabled?: boolean
      models_refreshed?: boolean
      added_models_count?: number
    }>('/api/providers/test', {
      method: 'POST',
      body: JSON.stringify({ provider }),
    }),
  getProviderSecret: (provider: string) => request<{ api_key: string; credentials_json?: string }>('/api/providers/secret', {
    method: 'POST',
    body: JSON.stringify({ provider }),
  }),
  discoverLocalGcpAdc: () =>
    request<{
      found: boolean
      type?: string
      project_id?: string
      client_email?: string
      display_path?: string
    }>('/api/providers/gcp-local-adc'),
  importLocalGcpAdc: () =>
    request<{
      credentials_json: string
      project_id?: string
      type?: string
      display_path?: string
    }>('/api/providers/gcp-local-adc', { method: 'POST' }),
  testModel: (
    params: {
      project_id?: string
      location?: string
      provider?: string
      type?: string
      auth_type?: string
      base_url?: string
      api_key?: string
      credentials_json?: string
      model: string
      persist?: boolean
      defer_auto_disable?: boolean
    },
    options?: { signal?: AbortSignal }
  ) =>
    request<{ model: string; status: 'healthy' | 'error' | 'skipped'; latency_ms: number; error?: string; retry_after_ms?: number; updated_at?: number; provider_disabled?: boolean }>('/api/models/test', {
      method: 'POST',
      body: JSON.stringify(params),
      signal: options?.signal,
    }),
  fetchProviderModels: (params: { name?: string; type: string; base_url?: string; api_key?: string }) =>
    request<{ models: string[]; count: number; fetched_at?: number }>('/api/providers/fetch-models', {
      method: 'POST',
      body: JSON.stringify(params),
    }),
  saveProviderModelsStatus: (params: {
    provider: string
    models?: string[]
    model_status: Record<string, ModelHealth>
    models_fetched_at?: number
  }) =>
    request<{ success: boolean; message: string; provider_disabled?: boolean }>('/api/providers/models/status', {
      method: 'POST',
      body: JSON.stringify(params),
    }),

  // Config Backup & Migration
  exportBackup: (params: { passphrase: string; include_secrets: boolean }) =>
    request<BackupExportResponse>('/api/backup/export', {
      method: 'POST',
      body: JSON.stringify(params),
    }),
  previewBackup: (params: { content: string; passphrase?: string }) =>
    request<BackupPreviewResponse>('/api/backup/preview', {
      method: 'POST',
      body: JSON.stringify(params),
    }),
  importBackup: (params: {
    content: string
    passphrase?: string
    mode: 'merge' | 'replace'
    apply_device_settings: boolean
  }) =>
    request<BackupImportResponse>('/api/backup/import', {
      method: 'POST',
      body: JSON.stringify(params),
    }),

  // 03 Models & Routes
  getModels: (all = false) => request<{ data: ModelItem[] }>(`/api/models${all ? '?all=true' : ''}`),
  getModelScores: (models?: string[]) => {
    if (models && models.length > 0) {
      const params = new URLSearchParams()
      params.set('models', models.slice(0, 500).join(','))
      return request<ModelScoresResponse>(`/api/models/scores?${params.toString()}`)
    }
    return request<ModelScoresResponse>('/api/models/scores')
  },
  getRoutes: () =>
    request<{
      routes: RouteStatusItem[]
      media_pools?: Record<string, MediaPoolStatus>
      frozen_providers?: FrozenProviderStatus[]
    }>('/api/routes'),
  unfreezeProvider: (provider: string) =>
    request<{ status: string; was_frozen: boolean; unfrozen_count?: number; frozen_providers?: FrozenProviderStatus[] }>(
      '/api/providers/unfreeze',
      { method: 'POST', body: JSON.stringify({ provider }) }
    ),
  unfreezeAllProviders: () =>
    request<{ status: string; was_frozen: boolean; unfrozen_count?: number; frozen_providers?: FrozenProviderStatus[] }>(
      '/api/providers/unfreeze',
      { method: 'POST', body: JSON.stringify({ all: true }) }
    ),
  createRoute: (route: RouteConfig) =>
    request<{ status: string; routes: RouteStatusItem[] }>('/api/routes', {
      method: 'POST',
      body: JSON.stringify(route),
    }),
  updateRoute: (originalId: string, route: RouteConfig) =>
    request<{ status: string; routes: RouteStatusItem[] }>('/api/routes', {
      method: 'PUT',
      body: JSON.stringify({ original_id: originalId, route }),
    }),
  deleteRoute: (id: string) =>
    request<{ status: string; routes: RouteStatusItem[] }>(`/api/routes?id=${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  // 04 Agents
  getAgents: () => request<{ agents: AgentInfo[] }>('/api/agents'),
  applyAgent: (agentId: string, model?: string) => request<{ success: boolean; message: string }>('/api/agents/apply', {
    method: 'POST',
    body: JSON.stringify({ agent: agentId, model }),
  }),
  restoreAgent: (agentId: string) => request<{ success: boolean; message: string }>('/api/agents/restore', {
    method: 'POST',
    body: JSON.stringify({ agent: agentId }),
  }),
  testAgent: (agentId: string) => request<{ success: boolean; message: string }>('/api/agents/test', {
    method: 'POST',
    body: JSON.stringify({ agent: agentId }),
  }),
  launchTerminal: (agentId: string) => request<{ success: boolean }>('/api/agents/launch-terminal', {
    method: 'POST',
    body: JSON.stringify({ agent: agentId }),
  }),
  getAgentConfigOnly: (agentId: string) =>
    request<ConfigOnlyInspection>(`/api/agents/config-only?agent=${encodeURIComponent(agentId)}`),
  saveAgentConfigOnly: (params: {
    agent: string
    auth_mode?: string
    api_key?: string
    clear_api_key?: boolean
    model?: string
    vertex_project?: string
    vertex_region?: string
  }) =>
    request<{ success: boolean; message: string }>('/api/agents/config-only', {
      method: 'POST',
      body: JSON.stringify(params),
    }),
  applyProviderToAgent: (params: {
    agent: string
    provider: string
    model?: string
    base_url?: string
    clear_base_url?: boolean
  }) =>
    request<{
      success: boolean
      active_provider: string
      active_model?: string
      active_base_url?: string
      message: string
    }>('/api/agents/apply-provider', {
      method: 'POST',
      body: JSON.stringify(params),
    }),

  // 05 Logs
  getLogs: (params: Record<string, string | number>) => {
    const search = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== '') search.set(k, String(v))
    })
    return request<LogsResponse>(`/api/logs?${search.toString()}`)
  },
  getLogsAnalytics: (params: Record<string, string | number>) => {
    const search = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== '') search.set(k, String(v))
    })
    return request<LogsAnalyticsResponse>(`/api/logs/analytics?${search.toString()}`)
  },
  syncLogs: () => request<SessionSyncResponse>('/api/logs/sync', { method: 'POST' }),

  // 06 Cloud Sync & Deep Link (FreeLLM.net)
  getCloudStatus: () => request<CloudSession>('/api/cloud/status'),
  cloudLogin: (openBrowser = true) =>
    request<{ success: boolean; auth_url: string }>('/api/cloud/login', {
      method: 'POST',
      body: JSON.stringify({ open_browser: openBrowser }),
    }),
  cloudSync: () => request<CloudSyncResult>('/api/cloud/sync', { method: 'POST' }),
  cloudLogout: () => request<{ success: boolean; message?: string }>('/api/cloud/logout', { method: 'POST' }),
  cloudAccount: () => request<{ session: CloudSession; account_state: CloudAccountState }>('/api/cloud/account'),
  cloudPreview: (kind: 'catalog' | 'vault', options?: { restore?: boolean }) =>
    request<CloudResourcePreview>(
      `/api/cloud/resources?kind=${encodeURIComponent(kind)}${options?.restore ? '&restore=1' : ''}`
    ),
  cloudPreviewResources: (kind: 'catalog' | 'vault', options?: { restore?: boolean }) =>
    request<CloudResourcePreview>(
      `/api/cloud/resources?kind=${encodeURIComponent(kind)}${options?.restore ? '&restore=1' : ''}`
    ),
  cloudImport: (kind: 'catalog' | 'vault', mode: 'claim' | 'update' | 'restore' | '', ids: string[]) =>
    request<CloudSyncResult>('/api/cloud/resources', {
      method: 'POST',
      body: JSON.stringify({ kind, mode, ids }),
    }),
  cloudImportResources: (kind: 'catalog' | 'vault', mode: 'claim' | 'update' | 'restore' | '', ids: string[]) =>
    request<CloudSyncResult>('/api/cloud/resources', {
      method: 'POST',
      body: JSON.stringify({ kind, mode, ids }),
    }),
  cloudPreferences: (auto_sync: boolean) => request<CloudSession>('/api/cloud/preferences', { method: 'POST', body: JSON.stringify({ auto_sync }) }),
  cloudFunnelEvent: (
    event_type: CloudFunnelEventType,
    trigger_surface: CloudFunnelTriggerSurface,
    user_id?: string
  ): void => {
    sendCloudFunnelEvent(event_type, trigger_surface, user_id)
  },
  getPendingDeepLink: () => request<{ pending: DeepLinkPending | null }>('/api/cloud/deeplink/pending'),
  confirmDeepLink: (id: string, apiKey?: string, accountId?: string) =>
    request<{ success: boolean; name: string }>('/api/cloud/deeplink/confirm', {
      method: 'POST',
      body: JSON.stringify({ id, api_key: apiKey || '', ...(accountId ? { account_id: accountId } : {}) }),
    }),
  dismissDeepLink: () => request<{ success: boolean }>('/api/cloud/deeplink/dismiss', { method: 'POST' }),

  // 07 Multimodal Generation & Async Tasks
  playgroundGenerateImages: (payload: Record<string, any>) =>
    request<ImageGenResult>('/api/playground/images', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  playgroundGenerateSpeech: async (payload: Record<string, any>) => {
    const resp = await fetch('/api/playground/audio/speech', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    })
    if (!resp.ok) {
      let msg = `HTTP ${resp.status}`
      try {
        const j = await resp.json()
        msg = j?.error?.message || j?.error || msg
      } catch {
        // ignore
      }
      throw new Error(msg)
    }
    const provider = resp.headers.get('X-Provider') || ''
    const model = resp.headers.get('X-Gateway-Model') || ''
    const ct = resp.headers.get('Content-Type') || ''
    if (ct.includes('application/json')) {
      const json = await resp.json()
      return { provider, model, task: json.task as MediaTask | undefined, audio_url: json.audio_url as string | undefined }
    }
    const blob = await resp.blob()
    return { provider, model, blob }
  },
  playgroundTranscribeAudio: async (formData: FormData) => {
    const resp = await fetch('/api/playground/audio/transcriptions', {
      method: 'POST',
      body: formData,
    })
    const ct = (resp.headers.get('Content-Type') || '').toLowerCase()
    if (!ct.includes('application/json')) {
      const text = await resp.text()
      if (!resp.ok) {
        throw new Error(text.trim() || `HTTP ${resp.status}`)
      }
      return {
        text,
        provider_used: resp.headers.get('X-Provider') || '',
        executed_model: resp.headers.get('X-Gateway-Model') || '',
      }
    }
    const json = await resp.json().catch(() => ({}))
    if (!resp.ok) {
      throw new Error(json?.error?.message || json?.error || `HTTP ${resp.status}`)
    }
    return json as { text: string; language?: string; provider_used?: string; executed_model?: string }
  },
  playgroundGenerateMusic: (payload: Record<string, any>) =>
    request<MusicGenResult>('/api/playground/audio/music', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  playgroundCreateVideo: (payload: Record<string, any>) =>
    request<MediaTask>('/api/playground/videos', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getPlaygroundTask: (taskId: string) =>
    request<MediaTask>(`/api/playground/tasks/${encodeURIComponent(taskId)}`),
  listMediaTasks: (modality?: string, limit = 20) =>
    request<{ items: MediaTask[]; total: number }>(
      `/api/media-tasks?limit=${encodeURIComponent(String(limit))}${modality ? `&modality=${encodeURIComponent(modality)}` : ''}`
    ),

  // 08 Built-in MCP Server & Agent Integration
  getMCPStatus: () => request<MCPAgentStatusResponse>('/api/agents/mcp/status'),
  applyAgentMCP: (agent_id: string) =>
    request<{ ok: boolean; agent_id: string; endpoint: string; agents: MCPAgentStatus[] }>('/api/agents/mcp/apply', {
      method: 'POST',
      body: JSON.stringify({ agent_id }),
    }),
  removeAgentMCP: (agent_id: string) =>
    request<{ ok: boolean; agent_id: string; agents: MCPAgentStatus[] }>('/api/agents/mcp/remove', {
      method: 'POST',
      body: JSON.stringify({ agent_id }),
    }),
  callMCPRPC: (method: string, params?: Record<string, any>) =>
    request<any>('/api/mcp/rpc', {
      method: 'POST',
      body: JSON.stringify({ jsonrpc: '2.0', id: Date.now(), method, params }),
    }),

  // 09 Local MCP library (CC Switch / Magpie style matrix)
  getMCPLibrary: () => request<MCPLibraryView>('/api/mcp/library'),
  saveMCPLibraryServer: (server: MCPLibraryServer) =>
    request<{ ok: boolean; name: string; results: MCPApplyResult[] }>('/api/mcp/library', {
      method: 'POST',
      body: JSON.stringify(server),
    }),
  deleteMCPLibraryServer: (name: string) =>
    request<{ ok: boolean; results: MCPApplyResult[] }>('/api/mcp/library/delete', {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),
  toggleMCPLibraryServer: (name: string, agent_id: string, enabled: boolean, force = false) =>
    request<{ ok: boolean }>('/api/mcp/library/toggle', {
      method: 'POST',
      body: JSON.stringify({ name, agent_id, enabled, force }),
    }),
  syncMCPLibrary: () =>
    request<{ ok: boolean; failed: number; conflicts?: number; results: MCPApplyResult[] }>('/api/mcp/library/sync', {
      method: 'POST',
      body: '{}',
    }),
  importMCPLibrary: (payload: { agent_id?: string; text?: string; dry_run?: boolean; agents?: string[] }) =>
    request<{ ok: boolean; imported?: string[]; skipped: string[]; preview?: MCPLibraryServer[] }>('/api/mcp/library/import', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  resolveMCPLibrary: (name: string, agent_id: string, prefer: 'library' | 'agent') =>
    request<{ ok: boolean }>('/api/mcp/library/resolve', {
      method: 'POST',
      body: JSON.stringify({ name, agent_id, prefer }),
    }),
  getSkills: () => request<SkillsView>('/api/skills'),
  toggleSkill: (name: string, agent_id: string, enabled: boolean, confirm = false, adopt = false) =>
    request<{ ok: boolean }>('/api/skills/toggle', {
      method: 'POST',
      body: JSON.stringify({ name, agent_id, enabled, confirm, adopt }),
    }),
  relinkSkill: (name: string, agent_id: string) =>
    request<{ ok: boolean }>('/api/skills/relink', {
      method: 'POST',
      body: JSON.stringify({ name, agent_id }),
    }),
  searchSkillsRegistry: (q: string) =>
    request<{ skills: SkillSearchHit[] }>(`/api/skills/search?q=${encodeURIComponent(q)}&limit=20`),
  previewSkills: (payload: { source_type: 'github' | 'local'; input: string }) =>
    request<SkillsPreviewResponse>('/api/skills/preview', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  previewSkillsZip: async (file: File): Promise<SkillsPreviewResponse> => {
    const fd = new FormData()
    fd.append('file', file)
    const res = await fetch('/api/skills/preview', { method: 'POST', body: fd })
    const data = await res.json().catch(() => ({}))
    if (!res.ok) throw new Error(data?.error || `HTTP ${res.status}`)
    return data as SkillsPreviewResponse
  },
  installSkills: (payload: {
    source_type: 'github' | 'local'
    input: string
    selected?: string[]
    agents: string[]
    overwrite?: boolean
  }) =>
    request<SkillInstallResult>('/api/skills/install', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  installSkillsZip: async (
    file: File,
    selected: string[],
    agents: string[],
    overwrite = false
  ): Promise<SkillInstallResult> => {
    const fd = new FormData()
    fd.append('file', file)
    fd.append('selected', JSON.stringify(selected))
    fd.append('agents', JSON.stringify(agents))
    fd.append('overwrite', String(overwrite))
    const res = await fetch('/api/skills/install', { method: 'POST', body: fd })
    const data = await res.json().catch(() => ({}))
    if (!res.ok) throw new Error(data?.error || `HTTP ${res.status}`)
    return data as SkillInstallResult
  },
  updateLapwingSkill: (name: string) =>
    request<{ ok: boolean; name: string }>('/api/skills/update', {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),
  uninstallLapwingSkill: (name: string) =>
    request<{ ok: boolean; name: string }>('/api/skills/uninstall', {
      method: 'POST',
      body: JSON.stringify({ name }),
    }),
  getMCPTemplates: () => request<MCPTemplatesResponse>('/api/mcp/templates'),
  searchMCPRegistry: (q: string) =>
    request<{ servers: MCPRegistryHit[] }>(`/api/mcp/registry/search?q=${encodeURIComponent(q)}&limit=20`),
  addMCPHubToLibrary: () =>
    request<{ ok: boolean; name: string; existed?: boolean }>('/api/mcp/library/add-hub', {
      method: 'POST',
      body: '{}',
    }),
}

export interface MCPLibraryServer {
  name: string
  transport: 'stdio' | 'http'
  command?: string
  args?: string[]
  env?: Record<string, string>
  url?: string
  headers?: Record<string, string>
  description?: string
  agents?: Record<string, boolean>
  hub_enabled: boolean
  created_at?: number
  updated_at?: number
}

export interface MCPAgentSpecPreview {
  name?: string
  transport?: 'stdio' | 'http' | string
  command?: string
  args?: string[]
  env?: Record<string, string>
  url?: string
  headers?: Record<string, string>
}

export interface MCPLibraryCell {
  desired: boolean
  actual: boolean
  in_sync: boolean
  error?: string
  conflict?: boolean
  actual_spec?: MCPAgentSpecPreview
}

export interface MCPLibraryRow {
  server: MCPLibraryServer
  cells: Record<string, MCPLibraryCell>
  hub_supported: boolean
}

export interface MCPLibraryView {
  agents: { id: string; name: string; config_path: string; detected?: boolean; config_mtime?: number }[]
  builtin?: { name: string; endpoint: string; cells: Record<string, MCPLibraryCell> }
  servers: MCPLibraryRow[]
  unmanaged: { agent_id: string; server: MCPLibraryServer }[]
  read_errors: Record<string, string>
  hub_endpoint: string
  builtin_endpoint: string
  has_api_key: boolean
}

export interface MCPApplyResult {
  name: string
  agent_id: string
  ok: boolean
  error?: string
  conflict?: boolean
}


export interface SkillCell {
  present: boolean
  kind?: 'symlink' | 'dir'
  target?: string
  broken?: boolean
  path?: string
  is_source?: boolean
  is_copy?: boolean
  dependents?: string[]
}

export interface SkillOrigin {
  type: 'github' | 'zip' | 'local' | string
  repo?: string
  ref?: string
  subpath?: string
  local_path?: string
  installed_at?: number
  updated_at?: number
}

export interface SkillInfo {
  name: string
  description?: string
  source?: string
  managed_by?: 'cc-switch' | 'lapwing' | ''
  builtin?: boolean
  origin?: SkillOrigin
  cells: Record<string, SkillCell>
}

export interface SkillsView {
  agents: { id: string; name: string; dir: string; detected: boolean }[]
  skills: SkillInfo[]
  builtin_skill_name?: string
  builtin_skill_content?: string
}

export interface DiscoveredSkill {
  name: string
  description?: string
  subpath: string
  file_count: number
  already_installed: boolean
}

export interface SkillsPreviewResponse {
  source_type: 'github' | 'local' | 'zip'
  repo?: string
  ref?: string
  skills: DiscoveredSkill[]
}

export interface SkillSearchHit {
  id: string
  name: string
  source: string
  skill_id: string
  installs: number
  installable: boolean
}

export interface SkillInstallResult {
  ok: boolean
  installed: string[]
  skipped: string[]
  agent_errors?: Record<string, string>
}

export interface MCPTemplateFieldHint {
  key: string
  placeholder?: string
  description?: string
  required?: boolean
  secret?: boolean
}

export interface MCPTemplate {
  id: string
  name: string
  title: string
  description: string
  docs_url?: string
  transport: 'stdio' | 'http'
  command?: string
  args?: string[]
  env?: Record<string, string>
  url?: string
  headers?: Record<string, string>
  runtime?: string
  env_hints?: MCPTemplateFieldHint[]
}

export interface MCPTemplatesResponse {
  templates: MCPTemplate[]
  runtimes: Record<string, boolean>
}

export interface MCPRegistryHit {
  registry_name: string
  suggested_name: string
  title?: string
  description?: string
  version?: string
  repository_url?: string
  website_url?: string
  runtime?: string
  transport: 'stdio' | 'http'
  command?: string
  args?: string[]
  env?: Record<string, string>
  url?: string
  headers?: Record<string, string>
  env_hints?: MCPTemplateFieldHint[]
  header_hints?: MCPTemplateFieldHint[]
}
