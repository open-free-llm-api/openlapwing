import { useState } from 'react'
import {
  Check,
  ChevronRight,
  Cloud,
  ExternalLink,
  Import as ImportIcon,
  KeyRound,
  Loader2,
  Plus,
  Sparkles,
  Wifi,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, type AgentInfo, type GatewayConfig, type StatsData } from '../api'
import { buildFreeLLMFreeKeysUrl } from '../utils/freellm'
import { FreeProviderQuickBar } from './FreeProviderQuickBar'
import { getModelCategoryInfo } from '../components/ProviderModelSelector'
import { formatProviderLabel } from '../utils/providerDisplay'

const SETUP_FREE_KEYS_URL = buildFreeLLMFreeKeysUrl('setup_guide')

interface Props {
  config: GatewayConfig
  agents: AgentInfo[]
  activity: NonNullable<StatsData['setup_activity']>
  paused: boolean
  onNavigate: (tab: string, extra?: Record<string, string>) => void
  onOpenCloudImport?: (mode: 'vault' | 'catalog') => void
  onResume: () => void
  onSkip: () => void
  onVerified?: () => Promise<void> | void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

export function OverviewSetup({
  config,
  agents,
  activity,
  paused,
  onNavigate,
  onOpenCloudImport,
  onResume,
  onSkip,
  onVerified,
  onNotify,
}: Props) {
  const { t } = useTranslation()
  const [verifying, setVerifying] = useState(false)

  const providers = config.providers || []
  const active = providers.filter(
    (p) => config.active_providers == null || config.active_providers.includes(p.name)
  )
  const hasCredentials = (p: (typeof providers)[number]) => {
    const tLower = (p.type || '').toLowerCase()
    const isGcp = tLower === 'gcp_vertex_ai' || tLower === 'vertex_ai' || tLower === 'gcp'
    if (isGcp) {
      return Boolean((p.api_key || '').trim() || (p.credentials_json || '').trim())
    }
    const base = (p.base_url || '').trim().toLowerCase()
    const isLocal =
      base.startsWith('http://127.0.0.1') ||
      base.startsWith('http://localhost') ||
      base.startsWith('http://[::1]')
    return isLocal || Boolean((p.api_key || '').trim())
  }
  const isKeylessCurated = (p: (typeof providers)[number]) =>
    p.source === 'freellm_curated' && !hasCredentials(p)
  const testable = active.filter(hasCredentials)
  const verifiedProvider = testable.find((p) =>
    p.models?.some(
      (m) =>
        getModelCategoryInfo(m).isChat &&
        p.model_status?.[m]?.available === true &&
        !p.model_status?.[m]?.disabled
    )
  )
  const verified = Boolean(verifiedProvider)
  const provider =
    verifiedProvider ||
    testable.find((p) =>
      p.models?.some((m) => p.model_status?.[m]?.available !== false && !p.model_status?.[m]?.disabled)
    ) ||
    testable[0]
  const proxyAgents = agents.filter((a) => a.supports_proxy !== false && a.integration_mode !== 'config_only')
  const connected = proxyAgents.find(
    (a) =>
      a.active_mode === 'gateway' ||
      a.active_mode === 'direct_provider' ||
      (!a.active_mode && a.status === 'configured')
  )
  const installed = proxyAgents.find((a) => a.cli_installed)

  // Streamlined 3-step onboarding:
  // 1. Connect a ready channel (adding / verifying merged into one milestone)
  // 2. Send a quick test message in Playground
  // 3. Connect your Coding Agent
  const steps = ['channel', 'request', 'agent']
  const keylessCurated = providers.find(isKeylessCurated)
  const disabledTestable = providers.find(
    (p) => !active.some((a) => a.name === p.name) && hasCredentials(p)
  )
  const doneRequest = activity.playground_succeeded || activity.client_succeeded
  const needsKey = !verified && !activity.playground_succeeded && !!keylessCurated && testable.length === 0
  const needsQuickVerify = !verified && !activity.playground_succeeded && Boolean(provider)

  let current = 0
  if (verified || activity.playground_succeeded) {
    current = doneRequest ? 2 : 1
  }

  let action = steps[current]
  if (current === 0) {
    if (needsQuickVerify) action = 'models'
    else if (needsKey) action = 'key'
    else action = 'channel'
  }
  if (paused) action = 'resume'

  const agent = connected?.name || installed?.name

  const handleQuickVerify = async () => {
    if (!provider || verifying) return
    setVerifying(true)
    try {
      const res = await api.testProvider(provider.name)
      await onVerified?.()
      if (res.status === 'healthy' && !res.error) {
        onNotify?.(
          t('setup.toast_verify_ok', {
            provider: formatProviderLabel(provider),
            model: res.model || '',
          }),
          'success'
        )
      } else {
        onNotify?.(
          t('setup.toast_verify_failed', {
            provider: formatProviderLabel(provider),
            error: res.error || res.status || 'Error',
          }),
          'error'
        )
        onNavigate('providers', { selectedId: provider.name })
      }
    } catch (err: any) {
      onNotify?.(
        t('setup.toast_verify_failed', {
          provider: formatProviderLabel(provider),
          error: err?.message || 'Error',
        }),
        'error'
      )
      onNavigate('providers', { selectedId: provider.name })
    } finally {
      setVerifying(false)
    }
  }

  const act = () => {
    if (paused) return onResume()
    if (current === 0) {
      if (needsQuickVerify) {
        void handleQuickVerify()
        return
      }
      if (needsKey && keylessCurated) {
        onNavigate('providers', { selectedId: keylessCurated.name, action: 'edit' })
        return
      }
      onNavigate('providers', { action: 'add' })
      return
    }
    if (current === 1) {
      const verifiedModel =
        verifiedProvider?.models?.find(
          (m) =>
            getModelCategoryInfo(m).isChat &&
            verifiedProvider.model_status?.[m]?.available === true &&
            !verifiedProvider.model_status?.[m]?.disabled
        ) || 'auto'
      onNavigate('playground', { provider: verifiedProvider?.name || '', model: verifiedModel })
      return
    }
    onNavigate('agents')
  }

  const showThreePaths = !paused && current === 0 && !needsQuickVerify && !needsKey

  return (
    <section
      className="rounded-2xl border border-slate-200/90 bg-panel p-5 shadow-xs sm:p-7"
      aria-labelledby="setup-title"
    >
      <div className="flex flex-wrap items-baseline justify-between gap-3">
        <div>
          <h3 id="setup-title" className="text-lg font-bold text-label-slate-900 tracking-tight">
            {t('setup.title')}
          </h3>
          {showThreePaths && (
            <p className="text-xs text-label-slate-500 mt-1">{t('setup.channel_paths_subtitle')}</p>
          )}
        </div>
        {current > 0 && (
          <button
            type="button"
            onClick={onSkip}
            className="cursor-pointer text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors"
          >
            {t('setup.dashboard')}
          </button>
        )}
      </div>

      <ol className="my-5 grid grid-cols-3 gap-3">
        {steps.map((id, i) => (
          <li key={id} aria-current={i === current ? 'step' : undefined} className="flex items-center gap-2 text-xs sm:text-sm">
            <span
              className={`grid h-6 w-6 sm:h-7 sm:w-7 shrink-0 place-items-center rounded-full text-xs font-semibold ${
                i === current
                  ? 'bg-violet-600 text-white shadow-xs'
                  : i < current
                    ? 'bg-emerald-50 text-label-emerald-700 border border-emerald-200/70'
                    : 'bg-slate-100 text-label-slate-500'
              }`}
            >
              {i < current ? <Check size={14} /> : i + 1}
            </span>
            <span
              className={
                i === current
                  ? 'font-semibold text-label-slate-900'
                  : i < current
                    ? 'text-label-emerald-700 font-medium'
                    : 'text-label-slate-500'
              }
            >
              {t(`setup.step_${id}`)}
            </span>
          </li>
        ))}
      </ol>

      {showThreePaths ? (
        <div className="space-y-4">
          <div className={`grid grid-cols-1 gap-3 ${onOpenCloudImport ? 'md:grid-cols-2' : 'md:grid-cols-1'}`}>
            {/* Path 1: Own API Key */}
            <button
              type="button"
              onClick={() => onNavigate('providers', { action: 'add' })}
              className="group text-left rounded-2xl border border-violet-200/90 bg-violet-50/45 hover:bg-violet-50/80 hover:border-violet-300 p-4 transition-all cursor-pointer flex flex-col justify-between gap-3 shadow-2xs"
            >
              <div className="space-y-2">
                <div className="w-8 h-8 rounded-xl bg-violet-600 text-white flex items-center justify-center shadow-xs">
                  <Plus className="w-4 h-4" />
                </div>
                <div>
                  <div className="text-sm font-semibold text-label-slate-900">
                    {t('setup.path_own_key_title')}
                  </div>
                  <p className="text-xs text-label-slate-600 leading-relaxed mt-1">
                    {t('setup.path_own_key_desc')}
                  </p>
                </div>
              </div>
              <div className="inline-flex items-center gap-1 text-xs font-semibold text-label-violet-700 group-hover:translate-x-0.5 transition-transform">
                <span>{t('setup.action_channel')}</span>
                <ChevronRight className="w-3.5 h-3.5" />
              </div>
            </button>

            {/* Path 2: Cloud Import */}
            {onOpenCloudImport && (
              <button
                type="button"
                onClick={() => onOpenCloudImport('catalog')}
                className="group text-left rounded-2xl border border-slate-200/90 bg-panel hover:bg-slate-50/90 hover:border-violet-200 p-4 transition-all cursor-pointer flex flex-col justify-between gap-3 shadow-2xs"
              >
                <div className="space-y-2">
                  <div className="w-8 h-8 rounded-xl bg-sky-50 border border-sky-200/80 text-label-sky-600 flex items-center justify-center">
                    <Cloud className="w-4 h-4" />
                  </div>
                  <div>
                    <div className="text-sm font-semibold text-label-slate-900">
                      {t('setup.path_cloud_title')}
                    </div>
                    <p className="text-xs text-label-slate-500 leading-relaxed mt-1">
                      {t('setup.path_cloud_desc')}
                    </p>
                  </div>
                </div>
                <div className="inline-flex items-center gap-1 text-xs font-semibold text-label-slate-700 group-hover:text-label-violet-700 transition-colors">
                  <span>{t('providers.empty_cloud_import')}</span>
                  <ChevronRight className="w-3.5 h-3.5" />
                </div>
              </button>
            )}
          </div>

          <FreeProviderQuickBar campaign="setup_guide" />

          <div className="flex flex-wrap items-center justify-between gap-3 pt-0.5 text-xs text-label-slate-500">
            <div className="flex flex-wrap items-center gap-4">
              {disabledTestable && (
                <button
                  type="button"
                  onClick={() => onNavigate('providers')}
                  className="inline-flex items-center gap-1.5 font-medium text-label-violet-700 hover:underline cursor-pointer"
                >
                  <Wifi className="w-3.5 h-3.5" />
                  <span>{t('setup.action_existing_channels')}</span>
                </button>
              )}
              <button
                type="button"
                onClick={() => onNavigate('settings', { section: 'storage' })}
                className="inline-flex cursor-pointer items-center gap-1.5 font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors"
              >
                <ImportIcon className="w-3.5 h-3.5 shrink-0" />
                <span>{t('setup.action_backup_import')}</span>
              </button>
            </div>
          </div>
        </div>
      ) : (
        <div className="rounded-xl bg-violet-50/60 border border-violet-100/90 p-4 sm:p-5">
          <p className="mb-4 text-sm leading-6 text-label-slate-700">
            {t(`setup.hint_${action}${action === 'agent' && agent ? '_detected' : ''}`, {
              agent,
              provider:
                action === 'key'
                  ? keylessCurated?.label || keylessCurated?.name
                  : provider?.label || provider?.name,
            })}
          </p>
          <div className="flex flex-wrap items-center gap-2.5">
            <button
              type="button"
              disabled={verifying}
              onClick={act}
              className="inline-flex cursor-pointer items-center gap-2 rounded-xl bg-violet-600 px-4 py-2 text-xs sm:text-sm font-semibold text-white hover:bg-violet-700 active:scale-95 transition-all shadow-xs disabled:opacity-60"
            >
              {verifying ? (
                <Loader2 className="w-4 h-4 animate-spin" />
              ) : needsQuickVerify && !paused ? (
                <Wifi className="w-4 h-4" />
              ) : needsKey && !paused ? (
                <KeyRound className="w-4 h-4" />
              ) : null}
              <span>
                {verifying
                  ? t('common.testing')
                  : needsQuickVerify && !paused
                    ? t('setup.action_verify_now')
                    : t(`setup.action_${action}`)}
              </span>
              {!verifying && <ChevronRight size={15} />}
            </button>

            {needsQuickVerify && !paused && provider && (
              <button
                type="button"
                onClick={() => onNavigate('providers', { selectedId: provider.name })}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 px-3.5 py-2 text-xs font-medium text-label-slate-700 transition-colors"
              >
                <span>{t('setup.action_models')}</span>
              </button>
            )}

            {needsKey && !paused && onOpenCloudImport && (
              <button
                type="button"
                onClick={() => onOpenCloudImport('vault')}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-xl border border-violet-200/90 bg-panel hover:bg-violet-50/70 px-3.5 py-2 text-xs font-semibold text-label-violet-700 transition-colors"
              >
                <Cloud className="w-3.5 h-3.5" />
                <span>{t('setup.action_sync_vault')}</span>
              </button>
            )}

            {needsKey && !paused && (
              <button
                type="button"
                onClick={() => void api.openExternal(SETUP_FREE_KEYS_URL)}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-violet-50/60 px-3.5 py-2 text-xs font-medium text-label-slate-700 hover:text-label-violet-700 transition-colors"
              >
                <Sparkles className="w-3.5 h-3.5 text-label-violet-500" />
                <span>{t('providers.btn_find_free_keys')}</span>
                <ExternalLink className="w-3 h-3 opacity-60" />
              </button>
            )}

            {current === 1 && !paused && (
              <button
                type="button"
                onClick={() => onNavigate('agents')}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 px-3.5 py-2 text-xs font-medium text-label-slate-700 transition-colors"
              >
                <span>{t('setup.action_agent')}</span>
                <ChevronRight className="w-3.5 h-3.5" />
              </button>
            )}
          </div>
          {needsKey && !paused && (
            <div className="mt-4 pt-3.5 border-t border-violet-200/60">
              <FreeProviderQuickBar campaign="setup_guide" />
            </div>
          )}
        </div>
      )}
    </section>
  )
}

// After the gateway is live, invite the user — once, by name — to hand
// their detected local agent over to it. No agent installed, no card.
export function SetupAgentNudge({
  agents,
  onNavigate,
  onDismiss,
}: {
  agents: AgentInfo[]
  onNavigate: (tab: string, extra?: Record<string, string>) => void
  onDismiss: () => void
}) {
  const { t } = useTranslation()
  const proxyAgents = agents.filter((a) => a.supports_proxy !== false && a.integration_mode !== 'config_only')
  const connected = proxyAgents.some(
    (a) =>
      a.active_mode === 'gateway' ||
      a.active_mode === 'direct_provider' ||
      (!a.active_mode && a.status === 'configured')
  )
  const installed = proxyAgents.find((a) => a.cli_installed)
  if (connected || !installed) return null
  return (
    <section
      className="rounded-2xl border border-emerald-200 bg-emerald-50/60 p-5 shadow-xs sm:p-6"
      aria-labelledby="agent-nudge-title"
    >
      <h3 id="agent-nudge-title" className="text-base font-bold text-label-slate-900">
        {t('setup.nudge_title')}
      </h3>
      <p className="mt-2 text-sm leading-6 text-label-slate-700">
        {t('setup.nudge_body', { agent: installed.name })}
      </p>
      <div className="mt-4 flex flex-wrap items-center gap-3">
        <button
          type="button"
          onClick={() => onNavigate('agents')}
          className="inline-flex cursor-pointer items-center gap-2 rounded-lg bg-violet-600 px-4 py-2 text-sm font-semibold text-white hover:bg-violet-700"
        >
          {t('setup.nudge_action', { agent: installed.name })} <ChevronRight size={15} />
        </button>
        <button
          type="button"
          onClick={onDismiss}
          className="cursor-pointer text-xs font-medium text-label-slate-500 hover:text-label-slate-700"
        >
          {t('setup.nudge_dismiss')}
        </button>
      </div>
    </section>
  )
}
