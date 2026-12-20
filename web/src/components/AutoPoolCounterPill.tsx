import React, { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

interface AutoPoolCounterPillProps {
  /** Reset key (e.g. provider id) so switching providers doesn't animate a count jump. */
  resetKey: string
  /** Number of checked models currently active in any auto pool (verified chat + enabled multimodal). */
  inPoolCount: number
  /** Total eligible models (chat + supported multimodal) on this provider. */
  eligibleTotal: number
  /** Checked chat models that haven't been probed yet. */
  pendingChatCount: number
  /** Whether the parent provider itself is enabled. */
  providerEnabled: boolean
  /** Detailed tooltip breakdown (e.g., chat vs image/audio/video counts). */
  tooltip?: string
  /** Optional click handler on the pending-test suffix to probe untested chat models. */
  onProbePending?: () => void
  /** Disables the pending probe button while a batch probe is already running. */
  probing?: boolean
}

/**
 * macOS HIG-aligned hero counter for the Provider drawer Models header.
 * Uses tabular-nums and a restrained 220ms vertical numeric tick (SwiftUI
 * `.contentTransition(.numericText())` feel) plus a hairline border tint settle.
 */
export const AutoPoolCounterPill: React.FC<AutoPoolCounterPillProps> = ({
  resetKey,
  inPoolCount,
  eligibleTotal,
  pendingChatCount,
  providerEnabled,
  tooltip,
  onProbePending,
  probing = false,
}) => {
  const { t } = useTranslation()
  const prevKeyRef = useRef(resetKey)
  const prevCountRef = useRef(inPoolCount)
  const [tickDir, setTickDir] = useState<'up' | 'down' | null>(null)
  const [tickSeq, setTickSeq] = useState(0)

  useEffect(() => {
    if (prevKeyRef.current !== resetKey) {
      prevKeyRef.current = resetKey
      prevCountRef.current = inPoolCount
      setTickDir(null)
      return
    }
    if (prevCountRef.current === inPoolCount) return
    const dir = inPoolCount > prevCountRef.current ? 'up' : 'down'
    prevCountRef.current = inPoolCount
    setTickDir(dir)
    setTickSeq((n) => n + 1)
    const timer = window.setTimeout(() => setTickDir(null), 420)
    return () => window.clearTimeout(timer)
  }, [resetKey, inPoolCount])

  const active = inPoolCount > 0 && providerEnabled
  const settleClass =
    tickDir === 'up'
      ? 'lapwing-pill-settle-up'
      : tickDir === 'down'
        ? 'lapwing-pill-settle-down'
        : ''
  const numAnimClass =
    tickDir === 'up'
      ? 'lapwing-num-tick-up'
      : tickDir === 'down'
        ? 'lapwing-num-tick-down'
        : ''

  return (
    <div
      title={tooltip}
      className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border text-xs font-medium transition-colors duration-200 ${settleClass} ${
        active
          ? 'bg-emerald-50/90 text-label-emerald-800 border-emerald-200/90'
          : 'bg-amber-50/90 text-label-amber-800 border-amber-200/90'
      }`}
    >
      <span
        className={`w-1.5 h-1.5 rounded-full shrink-0 ${
          active ? 'bg-emerald-500' : 'bg-amber-500'
        }`}
      />
      <span className="whitespace-nowrap">
        {providerEnabled
          ? t('providers.badge_auto_pool_label')
          : t('providers.badge_auto_pool_paused_label')}
      </span>
      <span className="inline-flex items-baseline gap-0.5 font-mono tabular-nums">
        <span className="inline-flex overflow-hidden leading-none">
          <span
            key={tickSeq}
            className={`inline-block text-sm font-bold leading-none ${numAnimClass} ${
              active ? 'text-label-emerald-900' : 'text-label-amber-900'
            }`}
          >
            {inPoolCount}
          </span>
        </span>
        {eligibleTotal > 0 && (
          <span className="text-[11px] font-medium opacity-65 leading-none">
            /{eligibleTotal}
          </span>
        )}
      </span>
      {pendingChatCount > 0 && providerEnabled && (
        onProbePending ? (
          <button
            type="button"
            disabled={probing}
            onClick={onProbePending}
            title={t('providers.tip_probe_pending_chat', { count: pendingChatCount })}
            className="ml-0.5 pl-1.5 border-l border-current/15 text-[11px] font-medium text-label-amber-700 hover:text-label-amber-900 underline-offset-2 hover:underline cursor-pointer disabled:opacity-50 whitespace-nowrap"
          >
            {t('providers.badge_pending_short', { count: pendingChatCount })}
          </button>
        ) : (
          <span className="ml-0.5 pl-1.5 border-l border-current/15 text-[11px] font-medium text-label-amber-700 whitespace-nowrap">
            {t('providers.badge_pending_short', { count: pendingChatCount })}
          </span>
        )
      )}
    </div>
  )
}
