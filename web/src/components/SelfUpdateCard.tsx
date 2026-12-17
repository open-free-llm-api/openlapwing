import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  AlertCircle,
  Check,
  CheckCircle2,
  Copy,
  Download,
  ExternalLink,
  Info,
  Loader2,
  RotateCw,
  Sparkles,
  Terminal,
  X,
} from 'lucide-react'
import { api, type SelfUpdateStatus, type UpdateCheckResult } from '../api'
import { getDateLocale } from '../i18n'
import { copyToClipboard } from '../utils/clipboard'

function formatBytes(n?: number): string {
  if (!n || n <= 0) return '0 B'
  if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`
  if (n >= 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${n} B`
}

interface SelfUpdateCardProps {
  info: UpdateCheckResult
  onNotify?: (msg: string, type?: 'success' | 'info' | 'error') => void
}

export function SelfUpdateCard({ info, onNotify }: SelfUpdateCardProps) {
  const { t, i18n } = useTranslation()
  const [updateStatus, setUpdateStatus] = useState<SelfUpdateStatus | null>(null)
  const [starting, setStarting] = useState(false)
  const [applying, setApplying] = useState(false)
  const [restartTimedOut, setRestartTimedOut] = useState(false)
  const [copiedCmd, setCopiedCmd] = useState(false)
  const restartTimerRef = useRef<number | null>(null)

  const latestLabel = `v${(info.latest_version || '').replace(/^v/, '')}`
  const isCLIMode = info.app_mode === 'cli' || info.self_update_reason === 'cli_mode'
  const canSelfUpdate = Boolean(info.self_update_supported) && !isCLIMode

  // Sync current backend updater state on mount (e.g., if user switched tabs while downloading).
  useEffect(() => {
    if (info.status !== 'update_available' || !canSelfUpdate) return
    let cancelled = false
    api
      .getUpdateStatus()
      .then((st) => {
        if (!cancelled) setUpdateStatus(st)
      })
      .catch(() => {})
    return () => {
      cancelled = true
    }
  }, [info.status, info.latest_version, canSelfUpdate])

  const latestClean = (info.latest_version || '').replace(/^v/, '')
  const stagedVerClean = (updateStatus?.target_version || '').replace(/^v/, '')
  const statusMatchesLatest = !stagedVerClean || !latestClean || stagedVerClean === latestClean
  const phase = statusMatchesLatest ? (updateStatus?.phase ?? 'idle') : 'idle'
  const isActiveProgress = phase === 'downloading' || phase === 'verifying' || phase === 'preparing'
  const isRestarting = phase === 'applying' || phase === 'restarting' || applying

  // Poll /api/update/status every 250ms while download/verify/prepare is active.
  useEffect(() => {
    if (!isActiveProgress) return
    let stopped = false
    const poll = async () => {
      try {
        const st = await api.getUpdateStatus()
        if (!stopped) setUpdateStatus(st)
      } catch {
        // ignore transient poll errors
      }
    }
    const timer = window.setInterval(() => void poll(), 250)
    return () => {
      stopped = true
      window.clearInterval(timer)
    }
  }, [isActiveProgress])

  // Poll /api/health during restart until the upgraded version responds, then reload.
  useEffect(() => {
    if (phase !== 'restarting') return
    let stopped = false
    let sawDisconnect = false
    const startedAt = Date.now()
    const targetClean = (info.latest_version || '').replace(/^v/, '')

    const checkReborn = async () => {
      if (stopped) return
      if (Date.now() - startedAt > 45_000) {
        setRestartTimedOut(true)
        return
      }
      try {
        const health = await api.getGatewayHealth()
        const runningVer = (health.version || '').replace(/^v/, '')
        if ((targetClean && runningVer === targetClean) || (sawDisconnect && health.status === 'ok')) {
          window.location.reload()
          return
        }
      } catch {
        sawDisconnect = true
      }
      if (!stopped) {
        restartTimerRef.current = window.setTimeout(() => void checkReborn(), 800)
      }
    }

    restartTimerRef.current = window.setTimeout(() => void checkReborn(), 1200)
    return () => {
      stopped = true
      if (restartTimerRef.current !== null) {
        window.clearTimeout(restartTimerRef.current)
        restartTimerRef.current = null
      }
    }
  }, [phase, info.latest_version])

  const handleStartDownload = async () => {
    setStarting(true)
    setRestartTimedOut(false)
    try {
      const st = await api.startUpdateDownload()
      setUpdateStatus(st)
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err)
      setUpdateStatus({
        phase: 'error',
        percent: 0,
        supported: true,
        error: msg,
      })
      onNotify?.(msg, 'error')
    } finally {
      setStarting(false)
    }
  }

  const handleCancelDownload = async () => {
    try {
      const st = await api.cancelUpdateDownload()
      setUpdateStatus(st)
    } catch {
      // ignore
    }
  }

  const handleApplyUpdate = async () => {
    setApplying(true)
    setRestartTimedOut(false)
    try {
      const st = await api.applyUpdate()
      setUpdateStatus(st)
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err)
      setApplying(false)
      setUpdateStatus({
        phase: 'error',
        percent: 0,
        supported: true,
        error: msg,
      })
      onNotify?.(msg, 'error')
    }
  }

  const handleCopyCLICommand = async () => {
    const ok = await copyToClipboard('lapwing upgrade')
    if (ok) {
      setCopiedCmd(true)
      window.setTimeout(() => setCopiedCmd(false), 2000)
    }
  }

  const renderUnsupportedHint = () => {
    if (info.status !== 'update_available' || canSelfUpdate || isCLIMode) return null
    const reason = info.self_update_reason
    if (!reason) return null
    let text = ''
    switch (reason) {
      case 'read_only_volume':
        text = t('settings.about_update_hint_readonly')
        break
      case 'package_manager':
        text =
          info.self_update_detail === 'deb' || info.self_update_detail === 'dpkg'
            ? t('settings.about_update_hint_deb')
            : t('settings.about_update_hint_pkg', { manager: info.self_update_detail || 'package manager' })
        break
      case 'permission':
        text = t('settings.about_update_hint_permission')
        break
      case 'dev':
        text = t('settings.about_update_hint_dev')
        break
      case 'asset_unavailable':
        text = t('settings.about_update_hint_asset_unavailable')
        break
      default:
        return null
    }
    return <p className="text-xs text-label-slate-600">{text}</p>
  }

  const progressPhaseLabel = () => {
    switch (phase) {
      case 'downloading':
        return t('settings.about_update_phase_downloading', { version: latestLabel })
      case 'verifying':
        return t('settings.about_update_phase_verifying')
      case 'preparing':
        return t('settings.about_update_phase_preparing')
      default:
        return ''
    }
  }

  const cardTone =
    info.status === 'update_available'
      ? phase === 'ready'
        ? 'bg-emerald-50/70 border-emerald-200/90'
        : phase === 'error'
        ? 'bg-rose-50/70 border-rose-200/90'
        : 'bg-violet-50/70 border-violet-200/90'
      : info.status === 'up_to_date'
      ? 'bg-emerald-50/60 border-emerald-200/80'
      : info.status === 'error'
      ? 'bg-rose-50/60 border-rose-200/80'
      : 'bg-slate-50/80 border-slate-200/80'

  const percent = Math.max(0, Math.min(100, updateStatus?.percent ?? 0))

  return (
    <div className={`p-3.5 rounded-2xl border space-y-2.5 ${cardTone}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          {info.status === 'update_available' ? (
            phase === 'ready' ? (
              <CheckCircle2 className="w-4 h-4 text-label-emerald-600 shrink-0" />
            ) : phase === 'error' ? (
              <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
            ) : (
              <Sparkles className="w-4 h-4 text-label-violet-600 shrink-0" />
            )
          ) : info.status === 'up_to_date' ? (
            <CheckCircle2 className="w-4 h-4 text-label-emerald-600 shrink-0" />
          ) : info.status === 'error' ? (
            <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
          ) : (
            <Info className="w-4 h-4 text-label-slate-500 shrink-0" />
          )}
          <span className="font-semibold text-label-slate-900">
            {info.status === 'update_available'
              ? t('settings.about_update_available_title', { version: latestLabel })
              : info.status === 'up_to_date'
              ? t('settings.about_up_to_date')
              : info.status === 'no_releases'
              ? t('settings.about_no_releases')
              : t('settings.about_update_failed')}
          </span>
          {info.status === 'update_available' && info.published_at && (
            <span className="text-xs text-label-slate-500">
              {t('settings.about_published_on', {
                date: new Date(info.published_at).toLocaleDateString(getDateLocale(i18n.language)),
              })}
            </span>
          )}
        </div>

        {info.status === 'error' && (
          <button
            type="button"
            onClick={() =>
              void api.openExternal(info.release_url || 'https://github.com/open-free-llm-api/openlapwing/releases')
            }
            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-rose-200 bg-white/80 hover:bg-white text-label-rose-700 text-xs font-medium transition-colors cursor-pointer"
          >
            <span>{t('settings.about_view_releases')}</span>
            <ExternalLink className="w-3 h-3" />
          </button>
        )}

        {info.status === 'update_available' && (
          <div className="flex flex-wrap items-center gap-2">
            {info.release_url && (
              <button
                type="button"
                onClick={() => void api.openExternal(info.release_url!)}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-violet-200 bg-white/80 hover:bg-white text-label-violet-700 text-xs font-medium transition-colors cursor-pointer"
              >
                <span>{t('settings.about_release_notes')}</span>
                <ExternalLink className="w-3 h-3" />
              </button>
            )}

            {/* Desktop one-click update button (idle or error retry) */}
            {canSelfUpdate && (phase === 'idle' || phase === 'error') && (
              <button
                type="button"
                disabled={starting}
                onClick={() => void handleStartDownload()}
                className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg bg-violet-600 hover:bg-violet-700 disabled:opacity-60 text-white text-xs font-semibold shadow-xs transition-colors cursor-pointer"
              >
                {starting ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Download className="w-3.5 h-3.5" />}
                <span>
                  {phase === 'error'
                    ? t('settings.about_update_retry')
                    : t('settings.about_download_update')}
                </span>
              </button>
            )}

            {/* Manual download fallback when self-update is unsupported or errored */}
            {(!canSelfUpdate || phase === 'error') && !isCLIMode && (info.download_url || info.release_url) && (
              <button
                type="button"
                onClick={() => void api.openExternal(info.download_url || info.release_url!)}
                className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-semibold transition-colors cursor-pointer ${
                  canSelfUpdate
                    ? 'border border-slate-200 bg-white/90 hover:bg-white text-label-slate-700'
                    : 'bg-violet-600 hover:bg-violet-700 text-white shadow-xs'
                }`}
              >
                <Download className="w-3.5 h-3.5" />
                <span>
                  {canSelfUpdate ? t('settings.about_update_manual_download') : t('settings.about_download_update')}
                </span>
              </button>
            )}
          </div>
        )}
      </div>

      {/* Live download / verify / prepare progress bar with percentage */}
      {info.status === 'update_available' && canSelfUpdate && isActiveProgress && (
        <div className="space-y-1.5 pt-1">
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="inline-flex items-center gap-1.5 font-medium text-label-violet-700">
              <Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
              <span>{progressPhaseLabel()}</span>
            </span>
            <span className="font-mono font-semibold tabular-nums text-label-violet-700">{percent}%</span>
          </div>
          <div
            className="h-2 w-full overflow-hidden rounded-full bg-violet-200/70"
            role="progressbar"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={percent}
          >
            <div
              className="h-full rounded-full bg-violet-600 transition-[width] duration-150"
              style={{ width: `${percent}%` }}
            />
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-label-slate-600">
            <span className="font-mono tabular-nums">
              {phase === 'downloading' && (updateStatus?.bytes_total || 0) > 0
                ? `${formatBytes(updateStatus?.bytes_downloaded)} / ${formatBytes(updateStatus?.bytes_total)}${
                    (updateStatus?.speed_bytes_per_sec || 0) > 0
                      ? ` · ${formatBytes(updateStatus?.speed_bytes_per_sec)}/s`
                      : ''
                  }`
                : phase === 'downloading' && (updateStatus?.bytes_downloaded || 0) > 0
                ? formatBytes(updateStatus?.bytes_downloaded)
                : info.asset_name || ''}
            </span>
            {phase === 'downloading' && (
              <button
                type="button"
                onClick={() => void handleCancelDownload()}
                className="inline-flex items-center gap-1 text-label-slate-500 hover:text-label-slate-800 font-medium cursor-pointer"
              >
                <X className="w-3 h-3" />
                <span>{t('common.cancel')}</span>
              </button>
            )}
          </div>
        </div>
      )}

      {/* Ready to restart & install */}
      {info.status === 'update_available' && canSelfUpdate && phase === 'ready' && !isRestarting && (
        <div className="space-y-2 pt-1">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs font-medium text-label-emerald-700">
              {t('settings.about_update_ready_desc', { version: latestLabel })}
            </p>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => void handleCancelDownload()}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-emerald-200 bg-white/80 hover:bg-white text-label-slate-600 text-xs font-medium transition-colors cursor-pointer"
              >
                <span>{t('common.cancel')}</span>
              </button>
              <button
                type="button"
                onClick={() => void handleApplyUpdate()}
                className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg bg-emerald-600 hover:bg-emerald-700 text-white text-xs font-semibold shadow-xs transition-colors cursor-pointer"
              >
                <RotateCw className="w-3.5 h-3.5" />
                <span>{t('settings.about_update_restart_now')}</span>
              </button>
            </div>
          </div>
          <p className="text-[11px] text-label-slate-500">{t('settings.about_update_restart_note')}</p>
        </div>
      )}

      {/* Applying / restarting state */}
      {info.status === 'update_available' && canSelfUpdate && isRestarting && (
        <div className="space-y-1.5 pt-1">
          <div className="flex items-center gap-2 text-xs font-medium text-label-violet-700">
            <Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
            <span>{t('settings.about_update_restarting', { version: latestLabel })}</span>
          </div>
          {restartTimedOut && (
            <p className="text-[11px] text-label-amber-700">{t('settings.about_update_restart_timeout')}</p>
          )}
        </div>
      )}

      {/* Error detail from self-update download/verify/apply */}
      {info.status === 'update_available' && phase === 'error' && updateStatus?.error && (
        <p className="text-[11px] text-label-rose-600 font-mono break-all">{updateStatus.error}</p>
      )}

      {/* CLI / server mode guidance — web UI self-update disabled by design */}
      {info.status === 'update_available' && isCLIMode && (
        <div className="rounded-xl border border-violet-200/80 bg-white/80 p-2.5 space-y-2">
          <div className="flex items-start gap-2 text-xs text-label-slate-700">
            <Terminal className="w-4 h-4 text-label-violet-600 shrink-0 mt-0.5" />
            <span>{t('settings.about_update_cli_hint')}</span>
          </div>
          <div className="flex items-center justify-between gap-2 rounded-lg bg-slate-900 px-3 py-1.5 text-xs text-slate-100 font-mono">
            <code className="truncate">lapwing upgrade</code>
            <button
              type="button"
              onClick={() => void handleCopyCLICommand()}
              className="inline-flex items-center gap-1 rounded-md bg-slate-800 hover:bg-slate-700 px-2 py-0.5 text-[11px] text-slate-200 transition-colors cursor-pointer shrink-0"
            >
              {copiedCmd ? (
                <>
                  <Check className="w-3 h-3 text-emerald-400" />
                  <span className="text-emerald-300">{t('common.copied')}</span>
                </>
              ) : (
                <>
                  <Copy className="w-3 h-3" />
                  <span>{t('common.copy')}</span>
                </>
              )}
            </button>
          </div>
        </div>
      )}

      {/* Unsupported desktop environment explanation (read-only DMG, Linux .deb, permissions, dev) */}
      {renderUnsupportedHint()}

      {/* Check-for-update error message */}
      {info.status === 'error' && info.error && (
        <p className="text-[11px] text-label-rose-600 font-mono break-all">{info.error}</p>
      )}
    </div>
  )
}
