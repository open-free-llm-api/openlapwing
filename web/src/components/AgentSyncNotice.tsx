import React, { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { RefreshCw, Terminal, X, Loader2, ArrowUpRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, SyncedRunningAgent } from '../api'

interface AgentSyncNoticeProps {
  onOpenAgents?: () => void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

const AUTO_DISMISS_MS = 10000

export const AgentSyncNotice: React.FC<AgentSyncNoticeProps> = ({
  onOpenAgents,
  onNotify,
}) => {
  const { t } = useTranslation()
  const [agents, setAgents] = useState<SyncedRunningAgent[]>([])
  const [launchingId, setLaunchingId] = useState<string | null>(null)
  const [hovered, setHovered] = useState(false)
  const timerRef = useRef<number | null>(null)

  useEffect(() => {
    const handler = (e: Event) => {
      const detail = (e as CustomEvent<SyncedRunningAgent[]>).detail
      if (!Array.isArray(detail) || detail.length === 0) return
      setAgents(detail)
    }
    window.addEventListener('lapwing:agent-sync-notice', handler)
    return () => window.removeEventListener('lapwing:agent-sync-notice', handler)
  }, [])

  useEffect(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current)
      timerRef.current = null
    }
    if (agents.length === 0 || hovered || launchingId) return
    timerRef.current = window.setTimeout(() => {
      setAgents([])
      timerRef.current = null
    }, AUTO_DISMISS_MS)
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current)
        timerRef.current = null
      }
    }
  }, [agents, hovered, launchingId])

  if (agents.length === 0) return null

  const agentNames = agents.map((a) => a.name).join(' · ')

  const handleLaunch = async (ag: SyncedRunningAgent) => {
    if (launchingId) return
    setLaunchingId(ag.id)
    try {
      await api.launchTerminal(ag.id)
      onNotify?.(t('agents.toast_terminal_opened', { name: ag.name }), 'success')
      setAgents((prev) => prev.filter((item) => item.id !== ag.id))
    } catch (err: any) {
      onNotify?.(err?.message || t('common.error'), 'error')
    } finally {
      setLaunchingId(null)
    }
  }

  const host = Array.from(document.querySelectorAll('dialog[open]')).pop() || document.body

  return createPortal(
    <div
      role="status"
      aria-live="polite"
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      className="fixed bottom-5 right-5 z-[9990] w-[368px] max-w-[calc(100vw-2rem)] rounded-2xl bg-panel/92 backdrop-blur-xl border border-slate-200/85 dark:border-white/10 shadow-[0_12px_32px_rgba(15,23,42,0.12),0_2px_6px_rgba(15,23,42,0.06)] p-3.5 animate-in fade-in slide-in-from-bottom-3 duration-200"
    >
      <div className="flex items-start gap-2.5">
        <div className="w-7 h-7 rounded-xl bg-amber-50/90 dark:bg-amber-500/15 border border-amber-200/75 dark:border-amber-400/25 flex items-center justify-center shrink-0 mt-0.5">
          <RefreshCw className="w-3.5 h-3.5 text-label-amber-700" />
        </div>

        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex items-start justify-between gap-2">
            <p className="text-xs font-semibold text-label-slate-900 leading-snug">
              {t('agents.sync_notice_title', { agents: agentNames })}
            </p>
            <button
              type="button"
              onClick={() => setAgents([])}
              aria-label={t('common.close')}
              className="p-0.5 -mr-1 -mt-0.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100/90 transition-colors cursor-pointer shrink-0"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>

          <p className="text-[11px] text-label-slate-500 leading-relaxed">
            {t('agents.sync_notice_desc')}
          </p>

          <div className="flex flex-wrap items-center gap-1.5 pt-1.5">
            {agents.slice(0, 2).map((ag) => {
              const busy = launchingId === ag.id
              return (
                <button
                  key={ag.id}
                  type="button"
                  disabled={Boolean(launchingId)}
                  onClick={() => void handleLaunch(ag)}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-slate-900/5 hover:bg-slate-900/10 dark:bg-white/10 dark:hover:bg-white/15 border border-slate-200/80 dark:border-white/10 text-[11px] font-medium text-label-slate-800 transition-colors cursor-pointer disabled:opacity-50"
                >
                  {busy ? (
                    <Loader2 className="w-3 h-3 animate-spin" />
                  ) : (
                    <Terminal className="w-3 h-3 text-label-slate-500" />
                  )}
                  <span>{t('agents.sync_notice_reopen_btn', { name: ag.name })}</span>
                </button>
              )
            })}
            {agents.length > 2 && onOpenAgents && (
              <button
                type="button"
                onClick={() => {
                  setAgents([])
                  onOpenAgents()
                }}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-slate-900/5 hover:bg-slate-900/10 dark:bg-white/10 dark:hover:bg-white/15 border border-slate-200/80 dark:border-white/10 text-[11px] font-medium text-label-slate-800 transition-colors cursor-pointer"
              >
                <span>{t('agents.sync_notice_manage_btn')}</span>
                <ArrowUpRight className="w-3 h-3 text-label-slate-500" />
              </button>
            )}
          </div>
        </div>
      </div>
    </div>,
    host
  )
}
