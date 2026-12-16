import React, { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Clock, Loader2, Plus, RotateCcw, Snowflake } from 'lucide-react'
import { api, FrozenProviderStatus } from '../api'
import { getProviderIcon } from './ProviderIcons'
import { formatFreezeRemaining, formatResumeClock, getFreezeReasonLabel } from '../utils/freezeFormat'

interface FrozenProvidersBannerProps {
  frozenProviders: FrozenProviderStatus[]
  activeProviderCount?: number
  onUnfrozen?: (nextFrozen: FrozenProviderStatus[], target: string | 'all') => void
  onAddProvider?: () => void
  onNotify?: (message: string, type?: 'success' | 'error' | 'info') => void
  compact?: boolean
}

export const FrozenProvidersBanner: React.FC<FrozenProvidersBannerProps> = ({
  frozenProviders,
  activeProviderCount,
  onUnfrozen,
  onAddProvider,
  onNotify,
  compact = false,
}) => {
  const { t } = useTranslation()
  const [busyProvider, setBusyProvider] = useState<string | null>(null)

  const sorted = useMemo(
    () => [...frozenProviders].sort((a, b) => a.remaining_ms - b.remaining_ms),
    [frozenProviders]
  )

  if (sorted.length === 0) return null

  const allActiveFrozen =
    typeof activeProviderCount === 'number' &&
    activeProviderCount > 0 &&
    sorted.length >= activeProviderCount
  const lowProviderCount =
    typeof activeProviderCount === 'number' && activeProviderCount > 0 && activeProviderCount <= 2

  const soonest = sorted[0]
  const soonestClock = formatResumeClock(soonest.until_unix_ms, t)
  const soonestRem = formatFreezeRemaining(soonest.remaining_ms, t)

  const providerDisplay = (fp: FrozenProviderStatus) =>
    fp.label && fp.label.trim() && fp.label.trim().toLowerCase() !== fp.provider.toLowerCase()
      ? `${fp.label.trim()} (${fp.provider})`
      : fp.provider

  const title = allActiveFrozen
    ? t('frozen.banner_title_all')
    : sorted.length === 1
      ? t('frozen.banner_title_single', { provider: providerDisplay(sorted[0]) })
      : t('frozen.banner_title_multi', { count: sorted.length })

  const desc = allActiveFrozen
    ? soonestClock
      ? t('frozen.banner_desc_all_time', { time: soonestClock, remaining: soonestRem })
      : t('frozen.banner_desc_all', { remaining: soonestRem })
    : sorted.length === 1
      ? soonestClock
        ? t('frozen.banner_desc_single_time', { time: soonestClock, remaining: soonestRem })
        : t('frozen.banner_desc_single', { remaining: soonestRem })
      : soonestClock
        ? t('frozen.banner_desc_multi_time', { time: soonestClock, remaining: soonestRem })
        : t('frozen.banner_desc_multi', { remaining: soonestRem })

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

  return (
    <div
      role="status"
      data-testid="frozen-providers-banner"
      className={`rounded-2xl border shadow-2xs space-y-3 ${
        allActiveFrozen
          ? 'border-rose-200/80 bg-rose-50/75'
          : 'border-amber-200/80 bg-amber-50/75'
      } ${compact ? 'p-3.5' : 'p-4'}`}
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex items-start gap-2.5 min-w-0 flex-1">
          <div
            className={`w-8 h-8 rounded-xl flex items-center justify-center shrink-0 mt-0.5 ${
              allActiveFrozen
                ? 'bg-rose-100/90 text-label-rose-700'
                : 'bg-amber-100/90 text-label-amber-700'
            }`}
          >
            <Snowflake className="w-4 h-4" />
          </div>
          <div className="min-w-0 space-y-0.5">
            <h3 className="text-xs sm:text-sm font-bold text-label-slate-900 leading-snug">
              {title}
            </h3>
            <p className="text-[11.5px] text-label-slate-600 leading-relaxed">{desc}</p>
          </div>
        </div>

        <div className="flex items-center gap-2 flex-wrap shrink-0">
          {sorted.length > 1 && (
            <button
              type="button"
              disabled={busyProvider !== null}
              onClick={() => void handleUnfreezeAll()}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-amber-600 hover:bg-amber-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
            >
              {busyProvider === '__all__' ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <RotateCcw className="w-3.5 h-3.5" />
              )}
              <span>{t('frozen.btn_unfreeze_all')}</span>
            </button>
          )}
          {lowProviderCount && onAddProvider && (
            <button
              type="button"
              onClick={onAddProvider}
              className="inline-flex items-center gap-1 px-3 py-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-slate-50 text-xs font-semibold text-label-slate-700 transition-colors cursor-pointer"
            >
              <Plus className="w-3.5 h-3.5 text-label-violet-600" />
              <span>{t('frozen.btn_add_more_providers')}</span>
            </button>
          )}
        </div>
      </div>

      <div className="flex flex-wrap gap-2">
        {sorted.map((fp) => {
          const isBusy = busyProvider === fp.provider || busyProvider === '__all__'
          const remText = formatFreezeRemaining(fp.remaining_ms, t)
          const clockText = formatResumeClock(fp.until_unix_ms, t)
          const reasonLabel = getFreezeReasonLabel(fp.reason, t)
          return (
            <div
              key={fp.provider}
              className="inline-flex flex-wrap items-center gap-2 px-3 py-1.5 rounded-xl bg-panel border border-amber-200/80 shadow-2xs text-xs"
            >
              <span className="inline-flex items-center gap-1.5 font-semibold text-label-slate-900">
                {getProviderIcon(fp.provider, 'w-3.5 h-3.5 shrink-0')}
                <span>{providerDisplay(fp)}</span>
              </span>
              <span className="px-1.5 py-0.5 rounded-md bg-amber-50 border border-amber-200/70 text-[10.5px] font-medium text-label-amber-800">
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
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-amber-600 hover:bg-amber-700 text-white text-[11px] font-semibold transition-colors cursor-pointer active:scale-95 disabled:opacity-50"
              >
                {isBusy && <Loader2 className="w-3 h-3 animate-spin" />}
                <span>{t('frozen.btn_unfreeze_now')}</span>
              </button>
            </div>
          )
        })}
      </div>

      <p className="text-[11px] text-label-slate-500 leading-relaxed">
        {t('frozen.banner_tip_auto_recover')}
      </p>
    </div>
  )
}
