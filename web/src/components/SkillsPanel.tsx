import React, { useCallback, useEffect, useMemo, useState } from 'react'
import { RefreshCw, Search, Info, Link2, Folder, Copy, Check, AlertTriangle, Sparkles, Plus, Trash2, Loader2, Eye, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, SkillInfo, SkillsView } from '../api'
import { Switch } from './McpLibraryPanel'
import { ConfirmModal } from './ConfirmModal'
import { ModalSurface } from './ModalSurface'
import { SkillsInstallModal } from './SkillsInstallModal'
import { copyToClipboard } from '../utils/clipboard'

interface SkillsPanelProps {
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

const shortenHomePath = (p?: string) => {
  if (!p) return ''
  return p.replace(/^(\/Users\/[^/]+|\/home\/[^/]+|[A-Za-z]:\\Users\\[^\\]+)/, '~')
}

export const SkillsPanel: React.FC<SkillsPanelProps> = ({ onNotify }) => {
  const { t } = useTranslation()
  const [view, setView] = useState<SkillsView | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [query, setQuery] = useState('')
  const [showUndetected, setShowUndetected] = useState(false)
  const [confirmTarget, setConfirmTarget] = useState<{
    name: string
    agentId: string
    dependents: string[]
    isCopy: boolean
  } | null>(null)
  const [relinkTarget, setRelinkTarget] = useState<{
    name: string
    agentId: string
    source: string
  } | null>(null)
  const [installOpen, setInstallOpen] = useState(false)
  const [updatingSkill, setUpdatingSkill] = useState('')
  const [uninstallTarget, setUninstallTarget] = useState('')
  const [builtinPreviewOpen, setBuiltinPreviewOpen] = useState(false)
  const [copiedBuiltin, setCopiedBuiltin] = useState(false)

  const notify = useCallback(
    (text: string, type: 'success' | 'info' | 'error' = 'success') => onNotify?.(text, type),
    [onNotify]
  )

  const [loadError, setLoadError] = useState('')

  const load = useCallback(async () => {
    setLoadError('')
    try {
      setView(await api.getSkills())
    } catch (e: any) {
      const msg = e?.message || 'Failed to load skills'
      setLoadError(msg)
      notify(msg, 'error')
    } finally {
      setLoading(false)
    }
  }, [notify])

  useEffect(() => {
    void load()
  }, [load])

  const allAgents = view?.agents || []
  const undetectedCount = allAgents.filter((a) => !a.detected).length
  const agents = useMemo(() => {
    const filtered = allAgents.filter((a) => showUndetected || a.detected)
    return filtered.length > 0 ? filtered : allAgents
  }, [allAgents, showUndetected])
  const agentName = (id: string) => allAgents.find((a) => a.id === id)?.name || id

  const skills = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = view?.skills || []
    if (!q) return list
    return list.filter(
      (s) =>
        s.name.toLowerCase().includes(q) ||
        (s.description || '').toLowerCase().includes(q) ||
        (s.source || '').toLowerCase().includes(q)
    )
  }, [view, query])

  const toggle = async (name: string, agentId: string, enabled: boolean, confirm = false, adopt = false) => {
    setBusy(`${name}:${agentId}`)
    try {
      await api.toggleSkill(name, agentId, enabled, confirm, adopt)
      notify(
        enabled
          ? t('skills.toast_enabled', { name, agent: agentName(agentId) })
          : adopt
          ? t('skills.toast_adopted', { name, agent: agentName(agentId) })
          : t('skills.toast_disabled', { name, agent: agentName(agentId) })
      )
      await load()
    } catch (e: any) {
      if (!enabled && !confirm && !adopt && /real folder/i.test(e?.message || '')) {
        let latest = view
        try {
          latest = await api.getSkills()
          setView(latest)
        } catch {
          // fall back to current view
        }
        const cell = latest?.skills.find((x) => x.name === name)?.cells[agentId]
        setConfirmTarget({
          name,
          agentId,
          dependents: cell?.dependents || [],
          isCopy: !!cell?.is_copy,
        })
      } else {
        notify(e?.message || 'Failed', 'error')
      }
    } finally {
      setBusy('')
    }
  }

  const relink = async (name: string, agentId: string) => {
    setBusy(`${name}:${agentId}`)
    try {
      await api.relinkSkill(name, agentId)
      notify(t('skills.toast_relinked', { name, agent: agentName(agentId) }))
      await load()
    } catch (e: any) {
      notify(e?.message || 'Relink failed', 'error')
    } finally {
      setBusy('')
    }
  }

  const handleUpdateSkill = async (name: string) => {
    setUpdatingSkill(name)
    try {
      await api.updateLapwingSkill(name)
      notify(t('skills.toast_updated', { name }))
      await load()
    } catch (e: any) {
      notify(e?.message || 'Update failed', 'error')
    } finally {
      setUpdatingSkill('')
    }
  }

  const handleUninstallSkill = async () => {
    const name = uninstallTarget
    setUninstallTarget('')
    if (!name) return
    try {
      await api.uninstallLapwingSkill(name)
      notify(t('skills.toast_uninstalled', { name }))
      await load()
    } catch (e: any) {
      notify(e?.message || 'Uninstall failed', 'error')
    }
  }

  const renderCell = (s: SkillInfo, agentId: string) => {
    const cell = s.cells[agentId]
    const on = !!cell?.present
    const depNames = (cell?.dependents || []).map(agentName).join(', ')
    return (
      <div className="flex flex-col items-center gap-0.5">
        <Switch
          on={on}
          busy={busy === `${s.name}:${agentId}`}
          ariaLabel={`${s.name} — ${agentName(agentId)}`}
          onClick={() => void toggle(s.name, agentId, !on)}
        />
        {on && cell?.broken && (
          s.source ? (
            <button
              type="button"
              onClick={() => void relink(s.name, agentId)}
              className="mt-0.5 px-1.5 py-0.5 rounded-md border border-rose-200 bg-rose-50 hover:bg-rose-100 text-[10px] font-medium text-rose-700 cursor-pointer inline-flex items-center gap-0.5 whitespace-nowrap"
              title={cell.target || cell.path}
            >
              <AlertTriangle className="w-2.5 h-2.5 shrink-0" />
              {t('skills.kind_broken_fix')}
            </button>
          ) : (
            <span
              className="text-[10px] text-rose-500 inline-flex items-center gap-0.5 whitespace-nowrap"
              title={cell.target || cell.path}
            >
              <AlertTriangle className="w-3 h-3 shrink-0" />
              {t('skills.kind_broken')}
            </span>
          )
        )}
        {on && !cell?.broken && cell?.kind === 'symlink' && (
          <span
            className="text-[10px] text-label-slate-400 inline-flex items-center gap-0.5 whitespace-nowrap"
            title={t('skills.tooltip_link', { target: cell.target || s.source || '' })}
          >
            <Link2 className="w-3 h-3 shrink-0" />
            {t('skills.kind_link')}
          </span>
        )}
        {on && !cell?.broken && cell?.kind === 'dir' && cell?.is_copy && (
          <button
            type="button"
            onClick={() => setRelinkTarget({ name: s.name, agentId, source: s.source || '' })}
            className="mt-0.5 px-1.5 py-0.5 rounded-md border border-amber-200 bg-amber-50 hover:bg-amber-100 text-[10px] font-medium text-amber-700 cursor-pointer inline-flex items-center gap-0.5 whitespace-nowrap"
            title={t('skills.tooltip_copy', { path: cell.path || '' })}
          >
            <Copy className="w-2.5 h-2.5 shrink-0" />
            {t('skills.kind_copy_fix')}
          </button>
        )}
        {on && !cell?.broken && cell?.kind === 'dir' && !cell?.is_copy && cell?.is_source && depNames && (
          <span
            className="text-[10px] text-label-violet-600 inline-flex items-center gap-0.5 whitespace-nowrap"
            title={t('skills.tooltip_source', { agents: depNames })}
          >
            <Folder className="w-3 h-3 shrink-0" />
            {t('skills.kind_source')}
          </span>
        )}
        {on && !cell?.broken && cell?.kind === 'dir' && !cell?.is_copy && !(cell?.is_source && depNames) && (
          <span
            className="text-[10px] text-label-slate-400 inline-flex items-center gap-0.5 whitespace-nowrap"
            title={cell.path}
          >
            <Folder className="w-3 h-3 shrink-0" />
            {t('skills.kind_dir')}
          </span>
        )}
      </div>
    )
  }

  return (
    <div className="bg-panel rounded-2xl border border-slate-200/80 shadow-xs overflow-hidden">
      <div className="px-5 py-4 flex flex-wrap items-center justify-between gap-3 border-b border-slate-100">
        <div>
          <h3 className="text-sm font-bold text-label-slate-900 flex items-center gap-2">
            <Sparkles className="w-4 h-4 text-label-violet-600" />
            {t('skills.title')}
          </h3>
          <p className="text-xs text-label-slate-500 mt-0.5">{t('skills.subtitle', { count: view?.skills?.length || 0 })}</p>
        </div>
        <div className="flex items-center gap-2">
          <div className="relative">
            <Search className="w-3.5 h-3.5 text-label-slate-400 absolute left-2.5 top-1/2 -translate-y-1/2" />
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t('skills.search')}
              className="pl-8 pr-3 py-1.5 rounded-xl border border-slate-200 text-xs w-52 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
            />
          </div>
          <button
            type="button"
            onClick={() => void load()}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel text-label-slate-700 text-xs font-medium hover:bg-slate-50 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5" />
            {t('skills.refresh')}
          </button>
          <button
            type="button"
            onClick={() => setInstallOpen(true)}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" />
            {t('skills.install_open')}
          </button>
        </div>
      </div>

      <div className="px-5 py-2.5 bg-violet-50/60 border-b border-violet-100 text-[11px] text-label-slate-600 flex items-start gap-2">
        <Info className="w-3.5 h-3.5 text-violet-500 mt-0.5 shrink-0" />
        <div>
          <span>{t('skills.explain')}</span>
          <details className="mt-1">
            <summary className="cursor-pointer text-label-violet-700 font-semibold">{t('skills.where')}</summary>
            <ul className="mt-1 space-y-0.5 font-mono text-[10px] text-label-slate-500">
              {allAgents.map((a) => (
                <li key={a.id}>
                  <span className="font-sans font-semibold text-label-slate-700">{a.name}</span> — {a.dir}
                </li>
              ))}
            </ul>
          </details>
        </div>
      </div>

      {loading ? (
        <div className="p-10 text-center text-xs text-label-slate-400">{t('common.loading')}</div>
      ) : loadError && !view ? (
        <div className="p-10 text-center space-y-3">
          <div className="text-xs text-label-rose-700">{loadError}</div>
          <button
            type="button"
            onClick={() => {
              setLoading(true)
              void load()
            }}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl border border-slate-200 text-label-slate-700 text-xs font-medium hover:bg-slate-50 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5" />
            {t('common.refresh')}
          </button>
        </div>
      ) : skills.length === 0 ? (
        <div className="p-10 text-center space-y-3">
          <div className="text-sm font-semibold text-label-slate-900">{t('skills.empty_title')}</div>
          <p className="text-xs text-label-slate-500 max-w-md mx-auto leading-relaxed">{t('skills.empty_desc')}</p>
          <button
            type="button"
            onClick={() => setInstallOpen(true)}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" />
            {t('skills.install_open')}
          </button>
        </div>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead>
              <tr className="bg-slate-50/70 text-label-slate-500 text-[11px]">
                <th className="text-left font-semibold px-5 py-2.5">{t('skills.col_skill')}</th>
                {agents.map((a) => (
                  <th key={a.id} className="font-semibold px-3 py-2.5 text-center whitespace-nowrap" title={a.dir}>
                    {a.name}
                    {!a.detected && <span className="block text-[9px] font-normal text-label-slate-400">{t('skills.undetected')}</span>}
                  </th>
                ))}
                <th className="px-3 py-2.5 w-16" />
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {skills.map((s) => (
                <tr key={s.name} className={s.builtin ? 'bg-violet-50/30 hover:bg-violet-50/50' : 'hover:bg-slate-50/50'}>
                  <td className="px-5 py-3 max-w-[420px]">
                    <div className="flex items-center gap-2">
                      <span className="font-semibold text-label-slate-900 font-mono truncate">{s.name}</span>
                      {s.builtin && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-violet-100 border border-violet-200 text-label-violet-700 font-semibold shrink-0">
                          {t('skills.badge_builtin')}
                        </span>
                      )}
                      {!s.builtin && s.managed_by === 'cc-switch' && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-slate-100 border border-slate-200/80 text-label-slate-600 shrink-0">
                          {t('skills.managed_ccswitch')}
                        </span>
                      )}
                      {!s.builtin && s.managed_by === 'lapwing' && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-violet-50 border border-violet-200 text-label-violet-700 shrink-0">
                          {t('skills.managed_lapwing')}
                        </span>
                      )}
                    </div>
                    {s.description && (
                      <div className="text-[11px] text-label-slate-500 truncate mt-0.5" title={s.description}>
                        {s.description}
                      </div>
                    )}
                    {s.source && (
                      <div className="text-[10px] text-label-slate-400 font-mono truncate mt-0.5" title={s.source}>
                        {t('skills.source_label', { path: shortenHomePath(s.source) })}
                      </div>
                    )}
                  </td>
                  {agents.map((a) => (
                    <td key={a.id} className="px-3 py-3">
                      {renderCell(s, a.id)}
                    </td>
                  ))}
                  <td className="px-3 py-3">
                    {s.builtin ? (
                      <div className="flex items-center justify-end">
                        <button
                          type="button"
                          onClick={() => setBuiltinPreviewOpen(true)}
                          className="inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11px] font-medium text-label-violet-700 hover:bg-violet-100/70 cursor-pointer whitespace-nowrap"
                        >
                          <Eye className="w-3 h-3 shrink-0" />
                          {t('skills.view_builtin')}
                        </button>
                      </div>
                    ) : s.managed_by === 'lapwing' && (
                      <div className="flex items-center justify-end gap-1">
                        {s.origin?.type === 'github' && (
                          <button
                            type="button"
                            title={t('skills.update_btn')}
                            disabled={updatingSkill === s.name}
                            onClick={() => void handleUpdateSkill(s.name)}
                            className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-violet-700 hover:bg-violet-50 cursor-pointer disabled:opacity-50"
                          >
                            {updatingSkill === s.name ? (
                              <Loader2 className="w-3.5 h-3.5 animate-spin" />
                            ) : (
                              <RefreshCw className="w-3.5 h-3.5" />
                            )}
                          </button>
                        )}
                        <button
                          type="button"
                          title={t('skills.uninstall_btn')}
                          onClick={() => setUninstallTarget(s.name)}
                          className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-rose-600 hover:bg-rose-50 cursor-pointer"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <div className="px-5 py-2.5 border-t border-slate-100 bg-slate-50/50 flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-label-slate-500">
        {undetectedCount > 0 && undetectedCount < allAgents.length && (
          <button
            type="button"
            onClick={() => setShowUndetected((v) => !v)}
            className="text-label-violet-700 font-semibold hover:underline cursor-pointer"
          >
            {showUndetected ? t('skills.hide_undetected') : t('skills.show_undetected', { count: undetectedCount })}
          </button>
        )}
        <span className="inline-flex items-center gap-1">
          <Link2 className="w-3 h-3 text-label-slate-400" />
          {t('skills.kind_link')}
        </span>
        <span className="inline-flex items-center gap-1">
          <Folder className="w-3 h-3 text-label-violet-600" />
          {t('skills.kind_source')}
        </span>
        <span className="inline-flex items-center gap-1">
          <Copy className="w-3 h-3 text-amber-600" />
          {t('skills.kind_copy')}
        </span>
        <span className="inline-flex items-center gap-1">
          <AlertTriangle className="w-3 h-3 text-rose-500" />
          {t('skills.kind_broken')}
        </span>
      </div>

      {builtinPreviewOpen && (
        <ModalSurface
          maxWidthClass="max-w-2xl"
          label={t('skills.builtin_modal_title')}
          onDismiss={() => setBuiltinPreviewOpen(false)}
        >
          <div
            className="bg-panel rounded-2xl border border-slate-200 shadow-xl w-full max-h-[82vh] flex flex-col overflow-hidden"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="px-5 py-3.5 border-b border-slate-100 flex items-center justify-between gap-3">
              <div>
                <h4 className="text-sm font-bold text-label-slate-900 flex items-center gap-2">
                  <Sparkles className="w-4 h-4 text-label-violet-600" />
                  {t('skills.builtin_modal_title')}
                </h4>
                <p className="text-[11px] text-label-slate-500 mt-0.5">{t('skills.builtin_modal_desc')}</p>
              </div>
              <button
                type="button"
                aria-label={t('common.close')}
                onClick={() => setBuiltinPreviewOpen(false)}
                className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-4 overflow-y-auto flex-1">
              <pre className="p-3.5 rounded-xl bg-slate-950 text-slate-100 text-[11px] font-mono leading-relaxed overflow-x-auto whitespace-pre-wrap">
                {view?.builtin_skill_content || ''}
              </pre>
            </div>
            <div className="px-5 py-3 border-t border-slate-100 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={async () => {
                  const ok = await copyToClipboard(view?.builtin_skill_content || '')
                  if (ok) {
                    setCopiedBuiltin(true)
                    setTimeout(() => setCopiedBuiltin(false), 1500)
                    notify(t('skills.copied_skill_md'), 'info')
                  }
                }}
                className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold cursor-pointer"
              >
                {copiedBuiltin ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                {copiedBuiltin ? t('skills.copied_skill_md') : t('skills.copy_skill_md')}
              </button>
              <button
                type="button"
                onClick={() => setBuiltinPreviewOpen(false)}
                className="px-3.5 py-1.5 rounded-xl border border-slate-200 text-xs font-medium text-label-slate-700 hover:bg-slate-50 cursor-pointer"
              >
                {t('common.close')}
              </button>
            </div>
          </div>
        </ModalSurface>
      )}

      {installOpen && (
        <SkillsInstallModal
          agents={allAgents}
          onClose={() => setInstallOpen(false)}
          onInstalled={() => void load()}
          onNotify={onNotify}
        />
      )}

      <ConfirmModal
        isOpen={!!uninstallTarget}
        onClose={() => setUninstallTarget('')}
        onConfirm={() => void handleUninstallSkill()}
        title={t('skills.uninstall_title')}
        description={t('skills.uninstall_desc', { name: uninstallTarget })}
        variant="danger"
        confirmText={t('skills.uninstall_btn')}
        cancelText={t('mcplib.cancel')}
      />

      <ConfirmModal
        isOpen={!!relinkTarget}
        onClose={() => setRelinkTarget(null)}
        onConfirm={() => {
          const r = relinkTarget
          setRelinkTarget(null)
          if (r) void relink(r.name, r.agentId)
        }}
        title={t('skills.relink_title')}
        description={t('skills.relink_desc', {
          name: relinkTarget?.name || '',
          agent: relinkTarget ? agentName(relinkTarget.agentId) : '',
          source: shortenHomePath(relinkTarget?.source),
        })}
        confirmText={t('skills.relink_btn')}
        cancelText={t('mcplib.cancel')}
      />

      <ConfirmModal
        isOpen={!!confirmTarget && confirmTarget.isCopy}
        onClose={() => setConfirmTarget(null)}
        onConfirm={() => {
          const c = confirmTarget
          setConfirmTarget(null)
          if (c) void toggle(c.name, c.agentId, false, true, false)
        }}
        title={t('skills.confirm_title')}
        description={t('skills.confirm_desc_copy', {
          name: confirmTarget?.name || '',
          agent: confirmTarget ? agentName(confirmTarget.agentId) : '',
        })}
        variant="danger"
        confirmText={t('skills.confirm_btn')}
        cancelText={t('mcplib.cancel')}
      />

      {confirmTarget && !confirmTarget.isCopy && (
        <ModalSurface
          maxWidthClass="max-w-lg"
          label={t('skills.adopt_title')}
          onDismiss={() => setConfirmTarget(null)}
        >
          <div
            className="bg-panel rounded-2xl border border-slate-200 shadow-2xl w-[calc(100vw-2rem)] max-w-lg overflow-hidden animate-in zoom-in-95 duration-150"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="px-6 py-4 border-b border-slate-100 flex items-center justify-between gap-3">
              <div className="flex items-center gap-2.5 min-w-0">
                <Folder className="w-4 h-4 text-label-violet-600 shrink-0" />
                <h3 className="text-sm font-bold text-label-slate-900 truncate">{t('skills.adopt_title')}</h3>
              </div>
              <button
                type="button"
                aria-label={t('common.close')}
                onClick={() => setConfirmTarget(null)}
                className="p-1.5 rounded-lg hover:bg-slate-100 text-label-slate-400 hover:text-label-slate-700 transition-colors cursor-pointer shrink-0"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="px-6 py-5 space-y-2">
              <p className="text-xs text-label-slate-600 leading-relaxed">
                {confirmTarget.dependents.length > 0
                  ? t('skills.adopt_desc_dependents', {
                      name: confirmTarget.name,
                      agent: agentName(confirmTarget.agentId),
                      dependents: confirmTarget.dependents.map(agentName).join(', '),
                    })
                  : t('skills.adopt_desc', {
                      name: confirmTarget.name,
                      agent: agentName(confirmTarget.agentId),
                    })}
              </p>
            </div>
            <div className="px-6 py-3.5 bg-slate-50/70 border-t border-slate-100 flex flex-wrap items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setConfirmTarget(null)}
                className="px-3.5 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-700 transition-colors cursor-pointer"
              >
                {t('mcplib.cancel')}
              </button>
              <button
                type="button"
                onClick={() => {
                  const c = confirmTarget
                  setConfirmTarget(null)
                  if (c) void toggle(c.name, c.agentId, false, true, false)
                }}
                className="px-3.5 py-1.5 rounded-xl border border-rose-200 bg-rose-50 hover:bg-rose-100 text-xs font-semibold text-rose-700 transition-colors cursor-pointer"
              >
                {t('skills.adopt_backup_only_btn')}
              </button>
              <button
                type="button"
                data-initial-focus
                onClick={() => {
                  const c = confirmTarget
                  setConfirmTarget(null)
                  if (c) void toggle(c.name, c.agentId, false, false, true)
                }}
                className="px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-colors cursor-pointer"
              >
                {t('skills.adopt_btn')}
              </button>
            </div>
          </div>
        </ModalSurface>
      )}
    </div>
  )
}
