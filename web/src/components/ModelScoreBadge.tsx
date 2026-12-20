import React, { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ExternalLink } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, ModelScoreEntry } from '../api'

export const MODEL_SCORE_CATEGORIES = ['coding', 'agentic', 'reasoning', 'vision', 'fast'] as const
export type ModelScoreCategory = (typeof MODEL_SCORE_CATEGORIES)[number]

const FREELM_BASE_URL = 'https://freellm.net'

export function getTierPillClass(tier?: string): string {
  switch ((tier || '').toUpperCase()) {
    case 'S':
      return 'bg-violet-50 text-label-violet-700 border-violet-200/80'
    case 'A':
      return 'bg-emerald-50 text-label-emerald-700 border-emerald-200/80'
    case 'B':
      return 'bg-sky-50 text-label-sky-700 border-sky-200/80'
    default:
      return 'bg-slate-100 text-label-slate-600 border-slate-200/80'
  }
}

export function formatCompactContext(ctx?: number): string {
  if (!ctx || ctx <= 0) return ''
  if (ctx >= 1_000_000) {
    const m = ctx / 1_000_000
    return Number.isInteger(m) || Math.abs(m - Math.round(m)) < 0.06
      ? `${Math.round(m)}M`
      : `${m.toFixed(1)}M`
  }
  if (ctx >= 1_000) {
    return `${Math.round(ctx / 1_000)}K`
  }
  return `${ctx}`
}

export function buildFreeLLMModelDetailURL(freellmPath?: string): string | null {
  const path = (freellmPath || '').trim()
  if (!path.startsWith('/')) return null
  return `${FREELM_BASE_URL}${path}?utm_source=lapwing&utm_campaign=model_score`
}

export function getScoreSortValue(entry?: ModelScoreEntry): number {
  if (!entry || typeof entry.aa_intelligence !== 'number') return -1
  return entry.aa_intelligence
}

/**
 * Pure non-interactive AA score pill safe for use inside buttons/options (e.g. CustomSelect).
 */
export const ModelScorePill: React.FC<{
  entry?: ModelScoreEntry
  size?: 'xs' | 'sm'
  className?: string
}> = ({ entry, size = 'xs', className = '' }) => {
  if (!entry || typeof entry.aa_intelligence !== 'number') return null
  const tierClass = getTierPillClass(entry.tier)
  const sizeClass =
    size === 'xs'
      ? 'px-1.5 py-[1px] text-[10px] leading-tight'
      : 'px-2 py-0.5 text-[11px] leading-tight'
  return (
    <span
      className={`inline-flex items-center font-mono font-semibold tabular-nums rounded-md border whitespace-nowrap shrink-0 ${tierClass} ${sizeClass} ${className}`}
    >
      AA {entry.aa_intelligence}
    </span>
  )
}

/**
 * Restrained macOS-style scene category micro-chips (coding / agentic / reasoning / vision / fast)
 * with a clean bordered +N disclosure pill that reveals all capabilities on hover/click.
 */
export const ModelCategoryChips: React.FC<{
  categories?: string[]
  activeCategory?: ModelScoreCategory | 'all'
  max?: number
  size?: 'xs' | 'sm'
  interactive?: boolean
}> = ({ categories, activeCategory = 'all', max = 2, size = 'sm', interactive = true }) => {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [pinned, setPinned] = useState(false)
  const [pos, setPos] = useState<{ top?: number; bottom?: number; left: number }>({ left: 0 })
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  const popoverRef = useRef<HTMLDivElement | null>(null)
  const closeTimerRef = useRef<number | null>(null)
  const suppressNextFocusRef = useRef(false)

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current)
      closeTimerRef.current = null
    }
  }, [])

  const closePopover = useCallback(() => {
    clearCloseTimer()
    setOpen(false)
    setPinned(false)
  }, [clearCloseTimer])

  const scheduleClose = useCallback(() => {
    if (pinned) return
    clearCloseTimer()
    closeTimerRef.current = window.setTimeout(() => {
      setOpen(false)
      closeTimerRef.current = null
    }, 120)
  }, [clearCloseTimer, pinned])

  const updatePosition = useCallback(() => {
    const el = triggerRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const width = 216
    const left = Math.max(10, Math.min(rect.left - 48, vw - width - 10))
    const spaceBelow = vh - rect.bottom - 12
    const spaceAbove = rect.top - 12
    if (spaceBelow < 125 && spaceAbove > spaceBelow) {
      setPos({ bottom: vh - rect.top + 6, left })
    } else {
      setPos({ top: rect.bottom + 6, left })
    }
  }, [])

  const openPopover = useCallback(() => {
    clearCloseTimer()
    updatePosition()
    setOpen(true)
  }, [clearCloseTimer, updatePosition])

  useEffect(() => {
    return () => clearCloseTimer()
  }, [clearCloseTimer])

  useEffect(() => {
    if (!open) return
    updatePosition()
    const dialog = triggerRef.current?.closest('dialog') || null
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (triggerRef.current?.contains(target) || popoverRef.current?.contains(target)) return
      closePopover()
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        e.stopImmediatePropagation()
        const hadFocusInside = Boolean(popoverRef.current?.contains(document.activeElement))
        closePopover()
        if (hadFocusInside) {
          suppressNextFocusRef.current = true
          triggerRef.current?.focus({ preventScroll: true })
        }
      }
    }
    const onDialogCancel = (e: Event) => {
      e.preventDefault()
      e.stopPropagation()
      const hadFocusInside = Boolean(popoverRef.current?.contains(document.activeElement))
      closePopover()
      if (hadFocusInside) {
        suppressNextFocusRef.current = true
        triggerRef.current?.focus({ preventScroll: true })
      }
    }
    const onReposition = () => updatePosition()
    window.addEventListener('mousedown', onPointerDown)
    window.addEventListener('keydown', onKeyDown, true)
    dialog?.addEventListener('cancel', onDialogCancel, true)
    window.addEventListener('resize', onReposition)
    window.addEventListener('scroll', onReposition, true)
    return () => {
      window.removeEventListener('mousedown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown, true)
      dialog?.removeEventListener('cancel', onDialogCancel, true)
      window.removeEventListener('resize', onReposition)
      window.removeEventListener('scroll', onReposition, true)
    }
  }, [open, updatePosition, closePopover])

  if (!categories || categories.length === 0) return null
  const validRaw = categories.filter((c): c is ModelScoreCategory =>
    (MODEL_SCORE_CATEGORIES as readonly string[]).includes(c)
  )
  if (validRaw.length === 0) return null

  // Prioritize the currently active filter chip first so users immediately see why the row matched.
  const valid =
    activeCategory !== 'all' && validRaw.includes(activeCategory)
      ? [activeCategory, ...validRaw.filter((c) => c !== activeCategory)]
      : validRaw

  const shown = valid.slice(0, max)
  const hidden = valid.slice(max)
  const sizeClass =
    size === 'xs'
      ? 'px-1.5 py-[1px] text-[9.5px]'
      : 'px-1.5 py-0.5 text-[10px]'

  return (
    <span className="inline-flex items-center gap-1 flex-nowrap min-w-0">
      {shown.map((c) => {
        const isActive = activeCategory !== 'all' && c === activeCategory
        return (
          <span
            key={c}
            className={`rounded-md font-medium border whitespace-nowrap shrink-0 ${sizeClass} ${isActive
              ? 'bg-violet-50 text-label-violet-700 border-violet-300/90 font-semibold'
              : 'bg-slate-100 text-label-slate-600 border-slate-200/70'
              }`}
          >
            {t(`models.score_cat_${c}`, c)}
          </span>
        )
      })}
      {hidden.length > 0 &&
        (interactive ? (
          <>
            <button
              ref={triggerRef}
              type="button"
              onMouseEnter={openPopover}
              onMouseLeave={scheduleClose}
              onFocus={() => {
                if (suppressNextFocusRef.current) {
                  suppressNextFocusRef.current = false
                  return
                }
                openPopover()
              }}
              onBlur={(e) => {
                if (popoverRef.current?.contains(e.relatedTarget as Node)) return
                scheduleClose()
              }}
              onClick={(e) => {
                e.stopPropagation()
                clearCloseTimer()
                if (open && pinned) {
                  closePopover()
                } else {
                  updatePosition()
                  setOpen(true)
                  setPinned(true)
                }
              }}
              aria-label={`${t('models.score_all_capabilities')}: ${valid.map((c) => t(`models.score_cat_${c}`, c)).join(', ')}`}
              aria-expanded={open}
              className={`inline-flex items-center rounded-md font-mono font-medium tabular-nums bg-slate-100/90 hover:bg-violet-50 text-label-slate-500 hover:text-label-violet-700 border border-slate-200/80 hover:border-violet-200 transition-colors cursor-pointer shrink-0 ${sizeClass}`}
            >
              +{hidden.length}
            </button>
            {open &&
              createPortal(
                <div
                  ref={popoverRef}
                  role="tooltip"
                  onMouseEnter={clearCloseTimer}
                  onMouseLeave={scheduleClose}
                  onBlur={(e) => {
                    const next = e.relatedTarget as Node | null
                    if (triggerRef.current?.contains(next) || popoverRef.current?.contains(next)) return
                    scheduleClose()
                  }}
                  onClick={(e) => e.stopPropagation()}
                  style={{
                    position: 'fixed',
                    top: pos.top,
                    bottom: pos.bottom,
                    left: pos.left,
                    width: 216,
                  }}
                  className="z-[95] rounded-xl bg-panel/95 backdrop-blur-md border border-slate-200/90 shadow-lg px-2.5 py-2 space-y-1.5 animate-in fade-in zoom-in-95 duration-100"
                >
                  <div className="text-[10px] font-medium text-label-slate-400">
                    {t('models.score_all_capabilities')} ({valid.length})
                  </div>
                  <div className="flex flex-wrap items-center gap-1">
                    {valid.map((c) => {
                      const isActive = activeCategory !== 'all' && c === activeCategory
                      return (
                        <span
                          key={c}
                          className={`px-1.5 py-0.5 rounded-md text-[10.5px] font-medium border whitespace-nowrap ${isActive
                            ? 'bg-violet-50 text-label-violet-700 border-violet-300/90 font-semibold'
                            : 'bg-slate-100 text-label-slate-700 border-slate-200/70'
                            }`}
                        >
                          {t(`models.score_cat_${c}`, c)}
                        </span>
                      )
                    })}
                  </div>
                </div>,
                triggerRef.current?.closest('dialog') || document.body
              )}
          </>
        ) : (
          <span
            title={valid.map((c) => t(`models.score_cat_${c}`, c)).join(' · ')}
            className={`inline-flex items-center rounded-md font-mono font-medium tabular-nums bg-slate-100 text-label-slate-500 border border-slate-200/80 shrink-0 ${sizeClass}`}
          >
            +{hidden.length}
          </span>
        ))}
    </span>
  )
}

interface ModelScoreBadgeProps {
  modelId: string
  entry?: ModelScoreEntry
  size?: 'xs' | 'sm'
  className?: string
}

/**
 * Interactive AA score badge with a restrained portal popover displaying
 * AA Intelligence / Coding / Engineering / Speed / Context and a direct
 * link to freellm.net for full benchmark details & free quota limits.
 */
export const ModelScoreBadge: React.FC<ModelScoreBadgeProps> = ({
  modelId,
  entry,
  size = 'sm',
  className = '',
}) => {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [pinned, setPinned] = useState(false)
  const [pos, setPos] = useState<{ top?: number; bottom?: number; left: number }>({ left: 0 })
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  const popoverRef = useRef<HTMLDivElement | null>(null)
  const closeTimerRef = useRef<number | null>(null)
  const suppressNextFocusRef = useRef(false)

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current)
      closeTimerRef.current = null
    }
  }, [])

  const closePopover = useCallback(() => {
    clearCloseTimer()
    setOpen(false)
    setPinned(false)
  }, [clearCloseTimer])

  const scheduleClose = useCallback(() => {
    if (pinned) return
    clearCloseTimer()
    closeTimerRef.current = window.setTimeout(() => {
      setOpen(false)
      closeTimerRef.current = null
    }, 140)
  }, [clearCloseTimer, pinned])

  const updatePosition = useCallback(() => {
    const el = triggerRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const cardWidth = 264
    const left = Math.max(10, Math.min(rect.left, vw - cardWidth - 10))
    const spaceBelow = vh - rect.bottom - 12
    const spaceAbove = rect.top - 12
    if (spaceBelow < 310 && spaceAbove > spaceBelow) {
      setPos({ bottom: vh - rect.top + 6, left })
    } else {
      setPos({ top: rect.bottom + 6, left })
    }
  }, [])

  const openPopover = useCallback(() => {
    clearCloseTimer()
    updatePosition()
    setOpen(true)
  }, [clearCloseTimer, updatePosition])

  useEffect(() => {
    return () => clearCloseTimer()
  }, [clearCloseTimer])

  useEffect(() => {
    if (!open) return
    updatePosition()
    const dialog = triggerRef.current?.closest('dialog') || null
    const handlePointerDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (triggerRef.current?.contains(target) || popoverRef.current?.contains(target)) return
      closePopover()
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        e.stopImmediatePropagation()
        const hadFocusInside = Boolean(popoverRef.current?.contains(document.activeElement))
        closePopover()
        if (hadFocusInside) {
          suppressNextFocusRef.current = true
          triggerRef.current?.focus({ preventScroll: true })
        }
      }
    }
    const handleDialogCancel = (e: Event) => {
      e.preventDefault()
      e.stopPropagation()
      const hadFocusInside = Boolean(popoverRef.current?.contains(document.activeElement))
      closePopover()
      if (hadFocusInside) {
        suppressNextFocusRef.current = true
        triggerRef.current?.focus({ preventScroll: true })
      }
    }
    const handleReposition = () => updatePosition()
    window.addEventListener('mousedown', handlePointerDown)
    window.addEventListener('keydown', handleKeyDown, true)
    dialog?.addEventListener('cancel', handleDialogCancel, true)
    window.addEventListener('resize', handleReposition)
    window.addEventListener('scroll', handleReposition, true)
    return () => {
      window.removeEventListener('mousedown', handlePointerDown)
      window.removeEventListener('keydown', handleKeyDown, true)
      dialog?.removeEventListener('cancel', handleDialogCancel, true)
      window.removeEventListener('resize', handleReposition)
      window.removeEventListener('scroll', handleReposition, true)
    }
  }, [open, updatePosition, closePopover])

  const hasIntelligence = Boolean(entry && typeof entry.aa_intelligence === 'number')
  const hasSpeed = Boolean(entry && typeof entry.aa_speed === 'number')
  if (!entry || (!hasIntelligence && !hasSpeed)) return null

  const tier = (entry.tier || '').toUpperCase()
  const tierClass = hasIntelligence
    ? getTierPillClass(tier)
    : 'bg-slate-50 text-label-slate-600 border-slate-200/80'
  const detailUrl = buildFreeLLMModelDetailURL(entry.freellm_path)
  const compactCtx = formatCompactContext(entry.context)
  const validCategories = (entry.categories || []).filter((c): c is ModelScoreCategory =>
    (MODEL_SCORE_CATEGORIES as readonly string[]).includes(c)
  )

  const handleOpenDetail = async (e: React.MouseEvent) => {
    e.stopPropagation()
    if (!detailUrl) return
    closePopover()
    try {
      await api.openExternal(detailUrl)
    } catch {
      window.open(detailUrl, '_blank', 'noopener,noreferrer')
    }
  }

  const metricTileCount =
    (hasIntelligence ? 1 : 0) +
    (typeof entry.aa_coding === 'number' || typeof entry.aa_engineering === 'number' ? 1 : 0) +
    (typeof entry.aa_agentic === 'number' ? 1 : 0) +
    (hasSpeed ? 1 : 0) +
    (compactCtx ? 1 : 0)
  const contextFullWidth = Boolean(compactCtx) && metricTileCount % 2 === 1

  const sizeClass =
    size === 'xs'
      ? 'px-1.5 py-[1px] text-[10px] leading-tight'
      : 'px-2 py-0.5 text-[11px] leading-tight'

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        onMouseEnter={openPopover}
        onMouseLeave={scheduleClose}
        onFocus={() => {
          if (suppressNextFocusRef.current) {
            suppressNextFocusRef.current = false
            return
          }
          openPopover()
        }}
        onBlur={(e) => {
          if (popoverRef.current?.contains(e.relatedTarget as Node)) return
          scheduleClose()
        }}
        onClick={(e) => {
          e.stopPropagation()
          clearCloseTimer()
          if (open && pinned) {
            closePopover()
          } else {
            updatePosition()
            setOpen(true)
            setPinned(true)
          }
        }}
        aria-label={
          hasIntelligence
            ? `${t('models.score_aa_index')}: ${entry.aa_intelligence}`
            : `${t('models.score_aa_speed')}: ${Math.round(entry.aa_speed!)} tok/s`
        }
        aria-expanded={open}
        className={`inline-flex items-center font-mono font-semibold tabular-nums rounded-md border whitespace-nowrap shrink-0 transition-colors cursor-pointer hover:brightness-95 dark:hover:brightness-110 ${tierClass} ${sizeClass} ${className}`}
      >
        {hasIntelligence ? `AA ${entry.aa_intelligence}` : `${Math.round(entry.aa_speed!)} t/s`}
      </button>

      {open &&
        createPortal(
          <div
            ref={popoverRef}
            role="dialog"
            aria-label={entry.name || modelId}
            onMouseEnter={clearCloseTimer}
            onMouseLeave={scheduleClose}
            onClick={(e) => e.stopPropagation()}
            style={{
              position: 'fixed',
              top: pos.top,
              bottom: pos.bottom,
              left: pos.left,
              width: 264,
            }}
            className="z-[95] rounded-xl bg-panel/95 backdrop-blur-md border border-slate-200/90 shadow-xl p-3 text-xs text-label-slate-700 space-y-2.5 animate-in fade-in zoom-in-95 duration-100"
          >
            {/* Header */}
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <div className="font-semibold text-label-slate-900 truncate" title={entry.name || modelId}>
                  {entry.name || modelId}
                </div>
                <div className="text-[10.5px] text-label-slate-400">
                  Artificial Analysis v3
                </div>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {entry.free && (
                  <span className="px-1.5 py-[1px] rounded-md bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 text-[10px] font-medium">
                    {t('models.score_free_badge')}
                  </span>
                )}
                {tier && (
                  <span className={`px-1.5 py-[1px] rounded-md border text-[10px] font-semibold font-mono ${tierClass}`}>
                    {t('models.score_tier_label', { tier })}
                  </span>
                )}
              </div>
            </div>

            {/* Key benchmark metrics */}
            <div className="grid grid-cols-2 gap-1.5 pt-1 border-t border-slate-100">
              {hasIntelligence && (
                <div className="px-2 py-1.5 rounded-lg bg-slate-50/80 border border-slate-100">
                  <div className="text-[10px] text-label-slate-400">{t('models.score_aa_index')}</div>
                  <div className="font-mono font-bold text-label-slate-900 tabular-nums mt-0.5">
                    {entry.aa_intelligence}
                    <span className="text-[10px] font-normal text-label-slate-400"> / 100</span>
                  </div>
                </div>
              )}

              {typeof entry.aa_coding === 'number' ? (
                <div className="px-2 py-1.5 rounded-lg bg-slate-50/80 border border-slate-100">
                  <div className="text-[10px] text-label-slate-400">{t('models.score_aa_coding')}</div>
                  <div className="font-mono font-semibold text-label-slate-800 tabular-nums mt-0.5">
                    {entry.aa_coding}
                  </div>
                </div>
              ) : typeof entry.aa_engineering === 'number' ? (
                <div className="px-2 py-1.5 rounded-lg bg-slate-50/80 border border-slate-100">
                  <div className="text-[10px] text-label-slate-400">{t('models.score_aa_engineering')}</div>
                  <div className="font-mono font-semibold text-label-slate-800 tabular-nums mt-0.5">
                    {entry.aa_engineering}
                  </div>
                </div>
              ) : null}

              {typeof entry.aa_agentic === 'number' && (
                <div className="px-2 py-1.5 rounded-lg bg-slate-50/80 border border-slate-100">
                  <div className="text-[10px] text-label-slate-400">{t('models.score_aa_agentic')}</div>
                  <div className="font-mono font-semibold text-label-slate-800 tabular-nums mt-0.5">
                    {entry.aa_agentic}
                  </div>
                </div>
              )}

              {typeof entry.aa_speed === 'number' && (
                <div className="px-2 py-1.5 rounded-lg bg-slate-50/80 border border-slate-100">
                  <div className="text-[10px] text-label-slate-400">{t('models.score_aa_speed')}</div>
                  <div className="font-mono font-semibold text-label-slate-800 tabular-nums mt-0.5">
                    {entry.aa_speed} <span className="text-[10px] font-normal text-label-slate-400">tok/s</span>
                  </div>
                </div>
              )}

              {compactCtx && (
                <div
                  className={`px-2 py-1.5 rounded-lg bg-slate-50/80 border border-slate-100 ${contextFullWidth ? 'col-span-2 flex items-center justify-between gap-2' : ''
                    }`}
                >
                  <div className="text-[10px] text-label-slate-400">{t('models.score_context')}</div>
                  <div className={`font-mono font-semibold text-label-slate-800 tabular-nums ${contextFullWidth ? '' : 'mt-0.5'}`}>
                    {compactCtx}
                  </div>
                </div>
              )}
            </div>

            {/* Objective scene categories */}
            {validCategories.length > 0 && (
              <div className="flex flex-wrap items-center gap-1">
                {validCategories.map((c) => (
                  <span
                    key={c}
                    className="px-1.5 py-0.5 rounded-md text-[10px] font-medium bg-slate-100 text-label-slate-600 border border-slate-200/70"
                  >
                    {t(`models.score_cat_${c}`, c)}
                  </span>
                ))}
              </div>
            )}

            {/* Deep link to freellm.net */}
            {detailUrl && (
              <div className="pt-1.5 border-t border-slate-100">
                <button
                  type="button"
                  onClick={handleOpenDetail}
                  className="w-full inline-flex items-center justify-between gap-1.5 px-2.5 py-1.5 rounded-lg bg-violet-50/80 hover:bg-violet-100/80 text-label-violet-700 font-medium text-[11px] transition-colors cursor-pointer"
                >
                  <span>{t('models.score_view_freellm')}</span>
                  <ExternalLink className="w-3 h-3 shrink-0" />
                </button>
              </div>
            )}
          </div>,
          triggerRef.current?.closest('dialog') || document.body
        )}
    </>
  )
}
