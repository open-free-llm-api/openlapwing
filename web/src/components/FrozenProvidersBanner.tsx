import React, { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowRight, ChevronDown, ChevronUp, Clock, Loader2, Plus, RotateCcw, Snowflake, Sparkles, X } from 'lucide-react'
import { api, CloudSession, FrozenProviderStatus } from '../api'
import type { OpenCloudImportOptions } from './CloudImportModal'
import { getProviderIcon } from './ProviderIcons'
import { formatFreezeRemaining, formatResumeClock, getFreezeReasonLabel } from '../utils/freezeFormat'
import { formatProviderLabel } from '../utils/providerDisplay'

const DISMISS_STORAGE_KEY = 'frozen.dismissedState'
const DISMISS_EVENT_NAME = 'lapwing:frozen-banner-dismissed'

interface DismissedFreezeState {
  all: boolean
  entries: string[]
}

function getFreezeEntryKey(fp: FrozenProviderStatus): string {
  const id = fp.provider.trim().toLowerCase()
  if (fp.until_unix_ms && fp.until_unix_ms > 0) {
    return `${id}:${fp.until_unix_ms}`
  }
  return `${id}:${fp.reason || ''}:${fp.level || 0}`
}

function readDismissedState(): DismissedFreezeState | null {
  try {
    const raw = localStorage.getItem(DISMISS_STORAGE_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || !Array.isArray(parsed.entries)) return null
    return {
      all: Boolean(parsed.all),
      entries: parsed.entries.filter((x: unknown): x is string => typeof x === 'string'),
    }
  } catch {
    return null
  }
}

function writeDismissedState(state: DismissedFreezeState): void {
  try {
    localStorage.setItem(DISMISS_STORAGE_KEY, JSON.stringify(state))
  } catch {
    // storage unavailable: in-memory state still applies
  }
  try {
    window.dispatchEvent(new Event(DISMISS_EVENT_NAME))
  } catch {
    // ignore
  }
}

interface FrozenProvidersBannerProps {
  frozenProviders: FrozenProviderStatus[]
  activeProviderCount?: number
  cloudSession?: CloudSession | null
  onOpenCloudImport?: (mode: 'vault' | 'catalog', options?: OpenCloudImportOptions) => void
  onUnfrozen?: (nextFrozen: FrozenProviderStatus[], target: string | 'all') => void
  onAddProvider?: () => void
  onNotify?: (message: string, type?: 'success' | 'error' | 'info') => void
  compact?: boolean
}

export const FrozenProvidersBanner: React.FC<FrozenProvidersBannerProps> = ({
  frozenProviders,
  activeProviderCount,
  cloudSession,
  onOpenCloudImport,
  onUnfrozen,
  onAddProvider,
  onNotify,
  compact = false,
}) => {
  const { t } = useTranslation()
  const [busyProvider, setBusyProvider] = useState<string | null>(null)
  const [userExpanded, setUserExpanded] = useState<boolean | null>(null)
  const [dismissedState, setDismissedState] = useState<DismissedFreezeState | null>(() =>
    readDismissedState()
  )

  useEffect(() => {
    const syncDismissed = () => setDismissedState(readDismissedState())
    window.addEventListener(DISMISS_EVENT_NAME, syncDismissed)
    return () => window.removeEventListener(DISMISS_EVENT_NAME, syncDismissed)
  }, [])

  const sorted = useMemo(
    () => [...frozenProviders].sort((a, b) => a.remaining_ms - b.remaining_ms),
    [frozenProviders]
  )

  const currentEntries = useMemo(
    () => sorted.map(getFreezeEntryKey).sort(),
    [sorted]
  )

  const allActiveFrozen =
    typeof activeProviderCount === 'number' &&
    activeProviderCount > 0 &&
    sorted.length >= activeProviderCount

  const isDismissed = useMemo(() => {
    if (!dismissedState || currentEntries.length === 0) return false
    if (allActiveFrozen && !dismissedState.all) return false
    const dismissedSet = new Set(dismissedState.entries)
    return currentEntries.every((entry) => dismissedSet.has(entry))
  }, [dismissedState, currentEntries, allActiveFrozen])

  if (sorted.length === 0 || isDismissed) return null

  const lowProviderCount =
    typeof activeProviderCount === 'number' && activeProviderCount > 0 && activeProviderCount <= 2
  const expanded = userExpanded ?? allActiveFrozen
  const showFreePlusBackupNudge =
    Boolean(cloudSession?.logged_in) &&
    !Boolean(cloudSession?.is_pro) &&
    Boolean(onOpenCloudImport)

  const handleOpenPlusBackup = () => {
    if (!onOpenCloudImport) return
    if (cloudSession?.catalog_claimed) {
      onOpenCloudImport('catalog', { upgrade: true, upgradeSurface: 'plus_provider' })
    } else {
      onOpenCloudImport('catalog')
    }
  }

  const plusBackupNudge = showFreePlusBackupNudge ? (
    <div
      data-testid="frozen-plus-backup-nudge"
      className={`flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] leading-snug ${
        sorted.length > 1 && expanded
          ? 'pt-0.5'
          : `mt-1.5 pt-1.5 border-t ${allActiveFrozen ? 'border-rose-200/55' : 'border-slate-100'}`
      }`}
    >
      <Sparkles className="w-3 h-3 text-label-violet-500 shrink-0" aria-hidden="true" />
      <span className="text-label-slate-500">{t('frozen.plus_backup_hint')}</span>
      <button
        type="button"
        onClick={handleOpenPlusBackup}
        className="inline-flex items-center gap-0.5 font-medium text-label-violet-600 hover:text-label-violet-700 hover:underline transition-colors cursor-pointer"
      >
        <span>{t('frozen.plus_backup_cta')}</span>
        <ArrowRight className="w-3 h-3 shrink-0" aria-hidden="true" />
      </button>
    </div>
  ) : null

  const soonest = sorted[0]
  const soonestClock = formatResumeClock(soonest.until_unix_ms, t)
  const soonestRem = formatFreezeRemaining(soonest.remaining_ms, t)
  const soonestTimeText = soonestClock
    ? t('frozen.chip_remaining_clock', { remaining: soonestRem, time: soonestClock })
    : soonestRem

  const providerDisplay = (fp: FrozenProviderStatus) =>
    formatProviderLabel({ name: fp.provider, label: fp.label })

  const handleDismiss = () => {
    const nextState: DismissedFreezeState = {
      all: allActiveFrozen,
      entries: currentEntries,
    }
    setDismissedState(nextState)
    writeDismissedState(nextState)
  }

  const handleUnfreezeOne = async (fp: FrozenProviderStatus) => {
    setBusyProvider(fp.provider)
    try {
      const res = await api.unfreezeProvider(fp.provider)
      const next = res?.frozen_providers || []
      onUnfrozen?.(next, fp.provider)
      onNotify?.(t('frozen.toast_unfrozen', { provider: providerDisplay(fp) }), 'success')
    } catch (e: any) {
      onNotify?.(e?.message || t('frozen.toast_unfreeze_err'), 'error')
    } finally {
      setBusyProvider(null)
    }
  }

  const handleUnfreezeAll = async () => {
    setBusyProvider('__all__')
    try {
      const res = await api.unfreezeAllProviders()
      const next = res?.frozen_providers || []
      onUnfrozen?.(next, 'all')
      onNotify?.(t('frozen.toast_unfrozen_all'), 'success')
    } catch (e: any) {
      onNotify?.(e?.message || t('frozen.toast_unfreeze_err'), 'error')
    } finally {
      setBusyProvider(null)
    }
  }

  const single = sorted.length === 1 ? sorted[0] : null
  const singleBusy = single !== null && (busyProvider === single.provider || busyProvider === '__all__')

  return (
    <div
      role="status"
      data-testid="frozen-providers-banner"
      className={`rounded-xl border transition-colors ${
        allActiveFrozen
          ? 'border-rose-200/80 bg-rose-50/55'
          : 'border-slate-200/90 bg-panel'
      } ${compact ? 'px-3 py-2' : 'px-3.5 py-2.5'}`}
    >
      <div className="flex items-center justify-between gap-2.5">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 min-w-0 flex-1 text-xs">
          <Snowflake
            className={`w-3.5 h-3.5 shrink-0 ${
              allActiveFrozen ? 'text-label-rose-600' : 'text-label-amber-600'
            }`}
          />

          {allActiveFrozen ? (
            <>
              <span className="font-semibold text-label-slate-900">
                {t('frozen.banner_title_all')}
              </span>
              {single ? (
                <span className="inline-flex items-center gap-1.5 min-w-0 text-label-slate-700">
                  <span className="text-label-slate-400">·</span>
                  {getProviderIcon(single.provider, 'w-3.5 h-3.5 shrink-0')}
                  <span
                    className="font-medium truncate max-w-[180px] sm:max-w-[260px]"
                    title={providerDisplay(single)}
                  >
                    {providerDisplay(single)}
                  </span>
                  <span className="px-1.5 py-0.5 rounded-md bg-rose-100/80 text-[10.5px] font-medium text-label-rose-800 shrink-0">
                    {getFreezeReasonLabel(single.reason, t)}
                  </span>
                </span>
              ) : null}
              <span className="inline-flex items-center gap-1 text-[11.5px] text-label-slate-500 shrink-0">
                <Clock className="w-3 h-3 shrink-0" />
                <span>{soonestTimeText}</span>
              </span>
            </>
          ) : single ? (
            <>
              <span className="inline-flex items-center gap-1.5 min-w-0 font-medium text-label-slate-800">
                {getProviderIcon(single.provider, 'w-3.5 h-3.5 shrink-0')}
                <span
                  className="truncate max-w-[180px] sm:max-w-[280px]"
                  title={providerDisplay(single)}
                >
                  {providerDisplay(single)}
                </span>
              </span>
              <span className="px-1.5 py-0.5 rounded-md bg-amber-50 border border-amber-200/70 text-[10.5px] font-medium text-label-amber-800 shrink-0">
                {getFreezeReasonLabel(single.reason, t)}
              </span>
              <span className="inline-flex items-center gap-1 text-[11.5px] text-label-slate-500 shrink-0">
                <Clock className="w-3 h-3 shrink-0" />
                <span>{soonestTimeText}</span>
              </span>
            </>
          ) : (
            <>
              <span className="font-medium text-label-slate-800">
                {t('frozen.banner_title_multi', { count: sorted.length })}
              </span>
              <span className="inline-flex items-center gap-1 text-[11.5px] text-label-slate-500 shrink-0">
                <Clock className="w-3 h-3 shrink-0" />
                <span>{soonestTimeText}</span>
              </span>
            </>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {sorted.length > 1 && (
            <button
              type="button"
              onClick={() => setUserExpanded(!expanded)}
              aria-expanded={expanded}
              className="inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11.5px] font-medium text-label-slate-600 hover:bg-slate-100 hover:text-label-slate-800 transition-colors cursor-pointer"
            >
              <span>{expanded ? t('frozen.btn_collapse') : t('frozen.btn_details')}</span>
              {expanded ? (
                <ChevronUp className="w-3.5 h-3.5" />
              ) : (
                <ChevronDown className="w-3.5 h-3.5" />
              )}
            </button>
          )}

          {lowProviderCount && onAddProvider && (
            <button
              type="button"
              onClick={onAddProvider}
              className="hidden sm:inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200/90 bg-panel hover:bg-slate-50 text-[11.5px] font-medium text-label-slate-700 transition-colors cursor-pointer"
            >
              <Plus className="w-3 h-3 text-label-violet-600" />
              <span>{t('frozen.btn_add_more_providers')}</span>
            </button>
          )}

          {single ? (
            <button
              type="button"
              disabled={busyProvider !== null}
              title={t('frozen.banner_tip_auto_recover')}
              onClick={() => void handleUnfreezeOne(single)}
              className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-[11.5px] font-medium transition-colors cursor-pointer active:scale-95 disabled:opacity-50 ${
                allActiveFrozen
                  ? 'bg-rose-600 hover:bg-rose-700 text-white font-semibold'
                  : 'border border-slate-200/90 bg-panel hover:border-amber-300 hover:bg-amber-50/70 text-label-slate-700 hover:text-label-amber-800'
              }`}
            >
              {singleBusy && <Loader2 className="w-3 h-3 animate-spin" />}
              <span>{t('frozen.btn_unfreeze_now')}</span>
            </button>
          ) : (
            <button
              type="button"
              disabled={busyProvider !== null}
              title={t('frozen.banner_tip_auto_recover')}
              onClick={() => void handleUnfreezeAll()}
              className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-[11.5px] font-medium transition-colors cursor-pointer active:scale-95 disabled:opacity-50 ${
                allActiveFrozen
                  ? 'bg-rose-600 hover:bg-rose-700 text-white font-semibold'
                  : 'border border-slate-200/90 bg-panel hover:border-amber-300 hover:bg-amber-50/70 text-label-slate-700 hover:text-label-amber-800'
              }`}
            >
              {busyProvider === '__all__' ? (
                <Loader2 className="w-3 h-3 animate-spin" />
              ) : (
                <RotateCcw className="w-3 h-3" />
              )}
              <span>{t('frozen.btn_unfreeze_all')}</span>
            </button>
          )}

          <button
            type="button"
            onClick={handleDismiss}
            data-testid="frozen-providers-dismiss"
            aria-label={t('frozen.btn_dismiss')}
            title={t('frozen.btn_dismiss')}
            className={`inline-flex items-center justify-center rounded-lg p-1 text-label-slate-400 transition-colors cursor-pointer ${
              allActiveFrozen
                ? 'hover:bg-rose-100/80 hover:text-label-slate-700'
                : 'hover:bg-slate-100 hover:text-label-slate-600'
            }`}
          >
            <X className="w-4 h-4" />
          </button>
        </div>
      </div>

      {!(sorted.length > 1 && expanded) && plusBackupNudge}

      {sorted.length > 1 && expanded && (
        <div
          className={`mt-2.5 pt-2.5 border-t space-y-2 ${
            allActiveFrozen ? 'border-rose-200/70' : 'border-slate-100'
          }`}
        >
          <div className="flex flex-wrap gap-1.5">
            {sorted.map((fp) => {
              const isBusy = busyProvider === fp.provider || busyProvider === '__all__'
              const remText = formatFreezeRemaining(fp.remaining_ms, t)
              const clockText = formatResumeClock(fp.until_unix_ms, t)
              const reasonLabel = getFreezeReasonLabel(fp.reason, t)
              return (
                <div
                  key={fp.provider}
                  className="inline-flex flex-wrap items-center gap-1.5 px-2.5 py-1 rounded-lg bg-panel border border-slate-200/80 text-xs"
                >
                  <span className="inline-flex items-center gap-1.5 font-medium text-label-slate-800">
                    {getProviderIcon(fp.provider, 'w-3.5 h-3.5 shrink-0')}
                    <span
                      className="truncate max-w-[160px] sm:max-w-[220px]"
                      title={providerDisplay(fp)}
                    >
                      {providerDisplay(fp)}
                    </span>
                  </span>
                  <span className="px-1.5 py-0.5 rounded bg-amber-50 text-[10.5px] font-medium text-label-amber-800">
                    {reasonLabel}
                  </span>
                  <span className="inline-flex items-center gap-1 text-[11px] text-label-slate-500">
                    <Clock className="w-3 h-3 shrink-0" />
                    <span>
                      {clockText
                        ? t('frozen.chip_remaining_clock', { remaining: remText, time: clockText })
                        : remText}
                    </span>
                  </span>
                  <button
                    type="button"
                    disabled={busyProvider !== null}
                    onClick={() => void handleUnfreezeOne(fp)}
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-slate-200/90 bg-panel hover:border-amber-300 hover:bg-amber-50/70 text-label-slate-700 hover:text-label-amber-800 text-[11px] font-medium transition-colors cursor-pointer disabled:opacity-50"
                  >
                    {isBusy && <Loader2 className="w-3 h-3 animate-spin" />}
                    <span>{t('frozen.btn_unfreeze_short')}</span>
                  </button>
                </div>
              )
            })}
          </div>
          <p className="text-[11px] text-label-slate-500 leading-relaxed">
            {t('frozen.banner_tip_auto_recover')}
          </p>
          {plusBackupNudge}
        </div>
      )}
    </div>
  )
}
