import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Plus,
  Trash2,
  Edit2,
  RefreshCw,
  Loader2,
  Check,
  AlertTriangle,
  ClipboardPaste,
  Download,
  Layers,
  X,
  Network,
  Terminal,
  Globe,
  Lock,
  Info,
  Search,
  ExternalLink,
  Sparkles,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import {
  api,
  MCPAgentSpecPreview,
  MCPLibraryCell,
  MCPLibraryRow,
  MCPLibraryServer,
  MCPLibraryView,
  MCPRegistryHit,
  MCPTemplate,
} from '../api'
import { ModalSurface } from './ModalSurface'
import { ConfirmModal } from './ConfirmModal'
import { McpAgentsPanel } from './McpAgentsPanel'

interface McpLibraryPanelProps {
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
  onOpenPlaygroundMCP?: () => void
  onOpenProviders?: () => void
}

interface FormState {
  isEdit: boolean
  name: string
  transport: 'stdio' | 'http'
  command: string
  argsText: string
  envText: string
  url: string
  headersText: string
  description: string
  hubEnabled: boolean
  agents: Record<string, boolean>
}

const emptyForm = (): FormState => ({
  isEdit: false,
  name: '',
  transport: 'stdio',
  command: '',
  argsText: '',
  envText: '',
  url: '',
  headersText: '',
  description: '',
  hubEnabled: false,
  agents: {},
})

const formatUnixTime = (ts?: number) => {
  if (!ts || ts <= 0) return ''
  const d = new Date(ts * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const mapToLines = (m: Record<string, string> | undefined, sep: string) =>
  Object.entries(m || {})
    .map(([k, v]) => `${k}${sep}${v}`)
    .join('\n')

const linesToMap = (text: string, sep: string): Record<string, string> => {
  const out: Record<string, string> = {}
  text.split('\n').forEach((line) => {
    const idx = line.indexOf(sep)
    if (idx <= 0) return
    const k = line.slice(0, idx).trim()
    const v = line.slice(idx + sep.length).trim()
    if (k) out[k] = v
  })
  return out
}

export const Switch: React.FC<{ on: boolean; busy?: boolean; disabled?: boolean; onClick: () => void; title?: string; ariaLabel?: string }> = ({
  on,
  busy,
  disabled,
  onClick,
  title,
  ariaLabel,
}) => (
  <button
    type="button"
    role="switch"
    aria-checked={on}
    aria-label={ariaLabel || title}
    title={title}
    disabled={disabled || busy}
    onClick={onClick}
    className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors cursor-pointer disabled:cursor-not-allowed disabled:opacity-50 ${
      on ? 'bg-violet-600' : 'bg-slate-300'
    }`}
  >
    <span
      className={`inline-flex h-4 w-4 items-center justify-center rounded-full bg-white shadow transition-transform ${
        on ? 'translate-x-[18px]' : 'translate-x-0.5'
      }`}
    >
      {busy && <Loader2 className="w-2.5 h-2.5 animate-spin text-violet-600" />}
    </span>
  </button>
)

export const McpLibraryPanel: React.FC<McpLibraryPanelProps> = ({ onNotify, onOpenPlaygroundMCP, onOpenProviders }) => {
  const { t } = useTranslation()
  const [view, setView] = useState<MCPLibraryView | null>(null)
  const [loading, setLoading] = useState(true)
  const [busyCell, setBusyCell] = useState('')
  const [syncing, setSyncing] = useState(false)
  const [form, setForm] = useState<FormState | null>(null)
  const [saving, setSaving] = useState(false)
  const [importing, setImporting] = useState(false)
  const [pasteOpen, setPasteOpen] = useState(false)
  const [pasteText, setPasteText] = useState('')
  const [pastePreview, setPastePreview] = useState<MCPLibraryServer[]>([])
  const [pasteSkipped, setPasteSkipped] = useState<string[]>([])
  const [pastePreviewError, setPastePreviewError] = useState('')
  const [pastePreviewLoading, setPastePreviewLoading] = useState(false)
  const [pasteAgents, setPasteAgents] = useState<Record<string, boolean>>({})
  const [deleteTarget, setDeleteTarget] = useState<string>('')
  const [showUndetected, setShowUndetected] = useState(false)
  const [detailOpen, setDetailOpen] = useState(false)
  const [importPreviewOpen, setImportPreviewOpen] = useState(false)
  const [resolveTarget, setResolveTarget] = useState<{ name: string; agentId: string } | null>(null)
  const [templates, setTemplates] = useState<MCPTemplate[]>([])
  const [runtimes, setRuntimes] = useState<Record<string, boolean>>({})
  const [drawerTab, setDrawerTab] = useState<'form' | 'registry'>('form')
  const [regQuery, setRegQuery] = useState('')
  const [regLoading, setRegLoading] = useState(false)
  const [regError, setRegError] = useState('')
  const [regHits, setRegHits] = useState<MCPRegistryHit[]>([])
  const [selectedDocsURL, setSelectedDocsURL] = useState('')
  const [loadError, setLoadError] = useState('')
  const regSearchSeqRef = useRef(0)

  const notify = useCallback(
    (text: string, type: 'success' | 'info' | 'error' = 'success') => onNotify?.(text, type),
    [onNotify]
  )

  const load = useCallback(async () => {
    setLoadError('')
    try {
      setView(await api.getMCPLibrary())
    } catch (e: any) {
      const msg = e?.message || 'Failed to load MCP library'
      setLoadError(msg)
      notify(msg, 'error')
    } finally {
      setLoading(false)
    }
  }, [notify])

  useEffect(() => {
    void load()
    api
      .getMCPTemplates()
      .then((res) => {
        setTemplates(res.templates || [])
        setRuntimes(res.runtimes || {})
      })
      .catch(() => {})
  }, [load])

  const allAgents = view?.agents || []
  const undetectedCount = allAgents.filter((a) => a.detected === false).length
  const agents = useMemo(() => {
    const filtered = allAgents.filter((a) => showUndetected || a.detected !== false)
    return filtered.length > 0 ? filtered : allAgents
  }, [allAgents, showUndetected])
  const rows = view?.servers || []
  const allRows = rows
  const unmanagedCount = view?.unmanaged?.length || 0

  const openAdd = () => {
    const f = emptyForm()
    allAgents.forEach((a) => (f.agents[a.id] = false))
    setDrawerTab('form')
    setSelectedDocsURL('')
    setForm(f)
  }

  const applyTemplateToForm = (tpl: MCPTemplate) => {
    setForm((prev) => {
      const base = prev || emptyForm()
      return {
        ...base,
        isEdit: false,
        name: tpl.name,
        transport: tpl.transport,
        command: tpl.command || '',
        argsText: (tpl.args || []).join('\n'),
        envText: mapToLines(tpl.env, '='),
        url: tpl.url || '',
        headersText: mapToLines(tpl.headers, ': '),
        description: tpl.description || '',
      }
    })
    setSelectedDocsURL(tpl.docs_url || '')
    setDrawerTab('form')
  }

  const applyRegistryHitToForm = (hit: MCPRegistryHit) => {
    setForm((prev) => {
      const base = prev || emptyForm()
      return {
        ...base,
        isEdit: false,
        name: hit.suggested_name,
        transport: hit.transport,
        command: hit.command || '',
        argsText: (hit.args || []).join('\n'),
        envText: mapToLines(hit.env, '='),
        url: hit.url || '',
        headersText: mapToLines(hit.headers, ': '),
        description: hit.description || '',
      }
    })
    setSelectedDocsURL(hit.repository_url || hit.website_url || '')
    setDrawerTab('form')
  }

  const runRegistrySearch = async (q: string) => {
    const trimmed = q.trim()
    if (trimmed.length > 0 && trimmed.length < 3) {
      setRegError(t('mcplib.registry_min_chars'))
      return
    }
    const seq = ++regSearchSeqRef.current
    setRegLoading(true)
    setRegError('')
    try {
      const res = await api.searchMCPRegistry(trimmed)
      if (seq !== regSearchSeqRef.current) return
      setRegHits(res.servers || [])
    } catch (e: any) {
      if (seq !== regSearchSeqRef.current) return
      setRegError(e?.message || 'Registry search failed')
    } finally {
      if (seq === regSearchSeqRef.current) setRegLoading(false)
    }
  }

  const openEdit = (row: MCPLibraryRow) => {
    const s = row.server
    setDrawerTab('form')
    setSelectedDocsURL('')
    setForm({
      isEdit: true,
      name: s.name,
      transport: s.transport,
      command: s.command || '',
      argsText: (s.args || []).join('\n'),
      envText: mapToLines(s.env, '='),
      url: s.url || '',
      headersText: mapToLines(s.headers, ': '),
      description: s.description || '',
      hubEnabled: Boolean(s.hub_enabled),
      agents: { ...(s.agents || {}) },
    })
  }

  const handleSave = async () => {
    if (!form) return
    setSaving(true)
    try {
      const payload: MCPLibraryServer = {
        name: form.name.trim(),
        transport: form.transport,
        description: form.description.trim(),
        hub_enabled: form.hubEnabled,
        agents: form.agents,
      }
      if (form.transport === 'stdio') {
        payload.command = form.command.trim()
        payload.args = form.argsText.split('\n').map((s) => s.trim()).filter(Boolean)
        payload.env = linesToMap(form.envText, '=')
      } else {
        payload.url = form.url.trim()
        payload.headers = linesToMap(form.headersText, ':')
      }
      const res = await api.saveMCPLibraryServer(payload)
      const conflicts = (res.results || []).filter((r) => r.conflict)
      const failed = (res.results || []).filter((r) => !r.ok && !r.conflict)
      if (failed.length > 0) {
        notify(failed.map((f) => `${agentName(f.agent_id)}: ${f.error}`).join('; '), 'error')
      } else if (conflicts.length > 0) {
        notify(t('mcplib.toast_sync_conflicts', { count: conflicts.length }), 'info')
      } else {
        notify(t('mcplib.toast_saved', { name: payload.name }))
      }
      setForm(null)
      await load()
    } catch (e: any) {
      notify(e?.message || 'Save failed', 'error')
    } finally {
      setSaving(false)
    }
  }

  const agentName = (id: string) => allAgents.find((a) => a.id === id)?.name || id

  const toggleByName = async (name: string, agentId: string, enabled: boolean, force = false) => {
    const key = `${name}:${agentId}`
    setBusyCell(key)
    try {
      await api.toggleMCPLibraryServer(name, agentId, enabled, force)
      notify(
        enabled
          ? t('mcplib.toast_written', { agent: agentName(agentId) })
          : t('mcplib.toast_removed', { agent: agentName(agentId) })
      )
      await load()
    } catch (e: any) {
      if (/resolve the conflict|409/i.test(e?.message || '') || e?.status === 409) {
        setResolveTarget({ name, agentId })
      } else {
        notify(e?.message || 'Toggle failed', 'error')
      }
    } finally {
      setBusyCell('')
    }
  }

  const handleToggle = (row: MCPLibraryRow, agentId: string) => {
    const cell = row.cells[agentId]
    if (cell?.actual && !cell?.in_sync) {
      setResolveTarget({ name: row.server.name, agentId })
      return
    }
    const isOn = !!(cell?.desired || (cell?.actual && cell?.in_sync))
    void toggleByName(row.server.name, agentId, !isOn)
  }

  const handleResolve = async (prefer: 'library' | 'agent') => {
    if (!resolveTarget) return
    const { name, agentId } = resolveTarget
    setResolveTarget(null)
    try {
      await api.resolveMCPLibrary(name, agentId, prefer)
      notify(t('mcplib.toast_resolved', { agent: agentName(agentId) }))
      await load()
    } catch (e: any) {
      notify(e?.message || 'Resolve failed', 'error')
    }
  }

  const handleSyncAll = async () => {
    setSyncing(true)
    try {
      const res = await api.syncMCPLibrary()
      if (res.failed > 0) {
        notify(t('mcplib.toast_sync_failed', { count: res.failed }), 'error')
      } else if ((res.conflicts || 0) > 0) {
        notify(t('mcplib.toast_sync_conflicts', { count: res.conflicts }), 'info')
      } else {
        notify(t('mcplib.toast_synced', { count: res.results.length }))
      }
      await load()
    } catch (e: any) {
      notify(e?.message || 'Sync failed', 'error')
    } finally {
      setSyncing(false)
    }
  }

  useEffect(() => {
    if (!pasteOpen) {
      setPastePreview([])
      setPasteSkipped([])
      setPastePreviewError('')
      setPastePreviewLoading(false)
      return
    }
    const text = pasteText.trim()
    if (!text) {
      setPastePreview([])
      setPasteSkipped([])
      setPastePreviewError('')
      setPastePreviewLoading(false)
      return
    }
    let cancelled = false
    setPastePreviewLoading(true)
    const timer = window.setTimeout(() => {
      void api
        .importMCPLibrary({ text, dry_run: true })
        .then((res) => {
          if (cancelled) return
          setPastePreview(res.preview || [])
          setPasteSkipped(res.skipped || [])
          setPastePreviewError('')
        })
        .catch((e: any) => {
          if (cancelled) return
          setPastePreview([])
          setPasteSkipped([])
          setPastePreviewError(e?.message || 'Unable to parse')
        })
        .finally(() => {
          if (!cancelled) setPastePreviewLoading(false)
        })
    }, 220)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [pasteOpen, pasteText])

  const handleImportAgents = async () => {
    if (importing) return
    setImporting(true)
    try {
      const res = await api.importMCPLibrary({})
      const importedCount = res.imported?.length || 0
      notify(
        importedCount > 0
          ? t('mcplib.toast_imported', { count: importedCount })
          : t('mcplib.toast_nothing_imported'),
        importedCount > 0 ? 'success' : 'info'
      )
      setImportPreviewOpen(false)
      await load()
    } catch (e: any) {
      notify(e?.message || 'Import failed', 'error')
    } finally {
      setImporting(false)
    }
  }

  const handlePasteImport = async () => {
    if (importing) return
    setImporting(true)
    try {
      const selectedAgentIDs = Object.entries(pasteAgents)
        .filter(([, on]) => on)
        .map(([id]) => id)
      const res = await api.importMCPLibrary({ text: pasteText, agents: selectedAgentIDs })
      const importedCount = res.imported?.length || 0
      notify(
        importedCount > 0
          ? t('mcplib.toast_imported', { count: importedCount })
          : t('mcplib.toast_nothing_imported'),
        importedCount > 0 ? 'success' : 'info'
      )
      setPasteOpen(false)
      setPasteText('')
      setPasteAgents({})
      await load()
    } catch (e: any) {
      notify(e?.message || 'Import failed', 'error')
    } finally {
      setImporting(false)
    }
  }

  const handleDelete = async () => {
    const name = deleteTarget
    setDeleteTarget('')
    try {
      await api.deleteMCPLibraryServer(name)
      notify(t('mcplib.toast_deleted', { name }))
      await load()
    } catch (e: any) {
      notify(e?.message || 'Delete failed', 'error')
    }
  }

  const summaryOf = (s: MCPLibraryServer) =>
    s.transport === 'http' ? s.url || '' : [s.command, ...(s.args || [])].filter(Boolean).join(' ')

  const formatSpecPreview = (s?: MCPAgentSpecPreview) => {
    if (!s) return ''
    const main = s.transport === 'http' ? s.url || '' : [s.command, ...(s.args || [])].filter(Boolean).join(' ')
    const extraPairs =
      s.transport === 'http'
        ? Object.entries(s.headers || {}).map(([k, v]) => `${k}: ${v}`)
        : Object.entries(s.env || {}).map(([k, v]) => `${k}=${v}`)
    return extraPairs.length > 0 ? `${main}\n${extraPairs.join(' · ')}` : main
  }

  const resolveDiff = useMemo(() => {
    if (!resolveTarget || !view) return null
    const isBuiltin = resolveTarget.name.toLowerCase() === 'lapwing'
    const agentMeta = allAgents.find((a) => a.id === resolveTarget.agentId)
    const agentMtime = agentMeta?.config_mtime || 0
    if (isBuiltin) {
      const cell = view.builtin?.cells[resolveTarget.agentId]
      const expected: MCPAgentSpecPreview = {
        transport: 'http',
        url: view.builtin?.endpoint || view.builtin_endpoint,
        headers: view.has_api_key ? { Authorization: 'Bearer ••••' } : undefined,
      }
      return { expected, actual: cell?.actual_spec, libraryUpdatedAt: 0, agentMtime }
    }
    const row = rows.find((r) => r.server.name.toLowerCase() === resolveTarget.name.toLowerCase())
    if (!row) return null
    const cell = row.cells[resolveTarget.agentId]
    const libraryUpdatedAt = row.server.updated_at || row.server.created_at || 0
    return { expected: row.server as MCPAgentSpecPreview, actual: cell?.actual_spec, libraryUpdatedAt, agentMtime }
  }, [resolveTarget, view, rows, allAgents])

  const renderCellWith = (cell: MCPLibraryCell | undefined, name: string, agentId: string, onToggle: () => void) => {
    const busy = busyCell === `${name}:${agentId}`
    let state: 'off' | 'ok' | 'missing' | 'conflict' | 'error' = 'off'
    if (cell?.error) state = 'error'
    else if (cell?.actual && !cell?.in_sync) state = 'conflict'
    else if (cell?.desired && !cell?.actual) state = 'missing'
    else if (cell?.actual && cell?.in_sync) state = 'ok'
    const isOn = state === 'ok' || state === 'missing' || state === 'conflict'
    const handleClick = () => {
      if (state === 'conflict') {
        setResolveTarget({ name, agentId })
        return
      }
      onToggle()
    }
    return (
      <div className="flex flex-col items-center gap-0.5" title={cell?.error || undefined}>
        <Switch
          on={isOn}
          busy={busy}
          disabled={state === 'error'}
          ariaLabel={`${name} — ${agentName(agentId)}`}
          onClick={handleClick}
        />
        {state === 'ok' && (
          <span className="text-[10px] text-emerald-600 inline-flex items-center gap-0.5">
            <Check className="w-3 h-3" />
            {t('mcplib.state_ok')}
          </span>
        )}
        {state === 'missing' && (
          <button
            type="button"
            onClick={() => void toggleByName(name, agentId, true)}
            className="mt-0.5 px-1.5 py-0.5 rounded-md border border-amber-200 bg-amber-50 hover:bg-amber-100 text-[10px] font-medium text-amber-700 cursor-pointer inline-flex items-center gap-0.5 whitespace-nowrap"
          >
            <RefreshCw className="w-2.5 h-2.5 shrink-0" />
            {t('mcplib.state_missing')}
          </button>
        )}
        {state === 'conflict' && (
          <button
            type="button"
            onClick={() => setResolveTarget({ name, agentId })}
            className="mt-0.5 px-1.5 py-0.5 rounded-md border border-rose-200 bg-rose-50 hover:bg-rose-100 text-[10px] font-medium text-rose-700 cursor-pointer inline-flex items-center gap-0.5 whitespace-nowrap"
          >
            <AlertTriangle className="w-2.5 h-2.5 shrink-0" />
            {t('mcplib.state_conflict_fix')}
          </button>
        )}
        {state === 'error' && (
          <span className="text-[10px] text-rose-500 inline-flex items-center gap-0.5">
            <AlertTriangle className="w-3 h-3" />
            {t('mcplib.cell_error')}
          </span>
        )}
      </div>
    )
  }

  const renderCell = (row: MCPLibraryRow, agentId: string) =>
    renderCellWith(row.cells[agentId], row.server.name, agentId, () => void handleToggle(row, agentId))

  const inputCls =
    'w-full px-3 py-1.5 rounded-xl border border-slate-200 text-xs text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500'

  return (
    <div className="space-y-4">
      <div className="bg-panel rounded-2xl border border-slate-200/80 shadow-xs overflow-hidden">
        <div className="px-5 py-4 flex flex-wrap items-center justify-between gap-3 border-b border-slate-100">
          <div>
            <h3 className="text-sm font-bold text-label-slate-900 flex items-center gap-2">
              <Layers className="w-4 h-4 text-label-violet-600" />
              {t('mcplib.title')}
            </h3>
            <p className="text-xs text-label-slate-500 mt-0.5">{t('mcplib.subtitle')}</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {unmanagedCount > 0 && (
              <button
                type="button"
                onClick={() => setImportPreviewOpen(true)}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-amber-200 bg-amber-50 text-label-amber-800 text-xs font-semibold hover:bg-amber-100 cursor-pointer"
              >
                <Download className="w-3.5 h-3.5" />
                {t('mcplib.import_agents', { count: unmanagedCount })}
              </button>
            )}
            <button
              type="button"
              onClick={() => setPasteOpen(true)}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel text-label-slate-700 text-xs font-medium hover:bg-slate-50 cursor-pointer"
            >
              <ClipboardPaste className="w-3.5 h-3.5" />
              {t('mcplib.paste')}
            </button>
            <button
              type="button"
              disabled={syncing || allRows.length === 0}
              onClick={() => void handleSyncAll()}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel text-label-slate-700 text-xs font-medium hover:bg-slate-50 cursor-pointer disabled:opacity-50"
            >
              {syncing ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <RefreshCw className="w-3.5 h-3.5" />}
              {t('mcplib.sync_all')}
            </button>
            <button
              type="button"
              onClick={openAdd}
              className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs cursor-pointer"
            >
              <Plus className="w-3.5 h-3.5" />
              {t('mcplib.add')}
            </button>
          </div>
        </div>

        <div className="px-5 py-2.5 bg-violet-50/60 border-b border-violet-100 text-[11px] text-label-slate-600 flex items-start gap-2">
          <Info className="w-3.5 h-3.5 text-violet-500 mt-0.5 shrink-0" />
          <div>
            <span>{t('mcplib.explain')}</span>
            <details className="mt-1">
              <summary className="cursor-pointer text-label-violet-700 font-semibold">{t('mcplib.where')}</summary>
              <ul className="mt-1 space-y-0.5 font-mono text-[10px] text-label-slate-500">
                {allAgents.map((a) => (
                  <li key={a.id}>
                    <span className="font-sans font-semibold text-label-slate-700">{a.name}</span> — {a.config_path}
                  </li>
                ))}
              </ul>
              <p className="mt-1 text-label-slate-400">{t('mcplib.where_note')}</p>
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
        ) : (
          <>
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead>
                <tr className="bg-slate-50/70 text-label-slate-500 text-[11px]">
                  <th className="text-left font-semibold px-5 py-2.5">{t('mcplib.col_server')}</th>
                  {agents.map((a) => (
                    <th key={a.id} className="font-semibold px-3 py-2.5 text-center whitespace-nowrap" title={a.config_path}>
                      {a.name}
                      {a.detected === false && <span className="block text-[9px] font-normal text-label-slate-400">{t('mcplib.undetected')}</span>}
                    </th>
                  ))}
                  <th className="px-3 py-2.5 w-20" />
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {view?.builtin && (
                  <tr className="bg-violet-50/40">
                    <td className="px-5 py-3 max-w-[340px]">
                      <div className="flex items-center gap-2">
                        <Lock className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                        <span className="font-semibold text-label-slate-900 font-mono">{view.builtin.name}</span>
                        <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-violet-100 border border-violet-200 text-label-violet-700 shrink-0">
                          {t('mcplib.builtin_badge')}
                        </span>
                      </div>
                      <div className="text-[11px] text-label-slate-500 mt-0.5 truncate">{t('mcplib.builtin_desc')}</div>
                    </td>
                    {agents.map((a) => (
                      <td key={a.id} className="px-3 py-3">
                        {renderCellWith(view.builtin!.cells[a.id], view.builtin!.name, a.id, () =>
                          void toggleByName(view.builtin!.name, a.id, !view.builtin!.cells[a.id]?.desired)
                        )}
                      </td>
                    ))}
                    <td className="px-3 py-3 text-right">
                      <button
                        type="button"
                        onClick={() => setDetailOpen(true)}
                        className="text-[11px] font-semibold text-label-violet-700 hover:underline cursor-pointer whitespace-nowrap"
                      >
                        {t('mcplib.details')}
                      </button>
                    </td>
                  </tr>
                )}
                {rows.map((row) => (
                  <tr key={row.server.name} className="hover:bg-slate-50/50">
                    <td className="px-5 py-3 max-w-[340px]">
                      <div className="flex items-center gap-2">
                        {row.server.transport === 'http' ? (
                          <Globe className="w-3.5 h-3.5 text-sky-600 shrink-0" />
                        ) : (
                          <Terminal className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                        )}
                        <span className="font-semibold text-label-slate-900 font-mono truncate">{row.server.name}</span>
                        <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-slate-100 border border-slate-200/80 text-label-slate-600 shrink-0">
                          {row.server.transport === 'http' ? t('mcplib.transport_http') : t('mcplib.transport_stdio')}
                        </span>
                      </div>
                      <div className="text-[11px] text-label-slate-400 font-mono truncate mt-0.5" title={summaryOf(row.server)}>
                        {row.server.description || summaryOf(row.server)}
                      </div>
                    </td>
                    {agents.map((a) => (
                      <td key={a.id} className="px-3 py-3">
                        {renderCell(row, a.id)}
                      </td>
                    ))}
                    <td className="px-3 py-3">
                      <div className="flex items-center justify-end gap-1">
                        <button
                          type="button"
                          title={t('mcplib.edit')}
                          onClick={() => openEdit(row)}
                          className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-violet-700 hover:bg-violet-50 cursor-pointer"
                        >
                          <Edit2 className="w-3.5 h-3.5" />
                        </button>
                        <button
                          type="button"
                          title={t('mcplib.delete')}
                          onClick={() => setDeleteTarget(row.server.name)}
                          className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-rose-600 hover:bg-rose-50 cursor-pointer"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {rows.length === 0 && !view?.builtin && (
          <div className="p-10 text-center space-y-3">
            <div className="w-11 h-11 rounded-2xl bg-violet-50 border border-violet-200/80 flex items-center justify-center mx-auto">
              <Network className="w-5 h-5 text-label-violet-600" />
            </div>
            <div className="text-sm font-semibold text-label-slate-900">{t('mcplib.empty_title')}</div>
            <p className="text-xs text-label-slate-500 max-w-md mx-auto leading-relaxed">{t('mcplib.empty_desc')}</p>
            <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
              <button
                type="button"
                disabled={importing}
                onClick={() => (unmanagedCount > 0 ? setImportPreviewOpen(true) : void handleImportAgents())}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold cursor-pointer disabled:opacity-50"
              >
                <Download className="w-3.5 h-3.5" />
                {t('mcplib.empty_import')}
              </button>
              <button type="button" onClick={() => setPasteOpen(true)} className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-slate-200 text-label-slate-700 text-xs font-medium hover:bg-slate-50 cursor-pointer">
                <ClipboardPaste className="w-3.5 h-3.5" />
                {t('mcplib.paste')}
              </button>
              <button type="button" onClick={openAdd} className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl border border-slate-200 text-label-slate-700 text-xs font-medium hover:bg-slate-50 cursor-pointer">
                <Plus className="w-3.5 h-3.5" />
                {t('mcplib.add')}
              </button>
            </div>
          </div>
          )}
          {rows.length === 0 && view?.builtin && (
          <div className="px-5 py-3 border-t border-slate-100 bg-slate-50/40 flex flex-wrap items-center justify-between gap-2 text-xs text-label-slate-500">
            <span>{t('mcplib.empty_desc')}</span>
            <div className="flex items-center gap-2 shrink-0">
              {unmanagedCount > 0 && (
                <button
                  type="button"
                  disabled={importing}
                  onClick={() => setImportPreviewOpen(true)}
                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-amber-200 bg-amber-50 hover:bg-amber-100 text-label-amber-800 text-[11px] font-medium cursor-pointer disabled:opacity-50"
                >
                  <Download className="w-3 h-3" />
                  {t('mcplib.import_agents', { count: unmanagedCount })}
                </button>
              )}
              <button
                type="button"
                onClick={openAdd}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-violet-50 hover:bg-violet-100 border border-violet-200 text-label-violet-700 text-[11px] font-semibold cursor-pointer"
              >
                <Plus className="w-3 h-3" />
                {t('mcplib.add')}
              </button>
            </div>
          </div>
          )}
          </>
        )}
        <div className="px-5 py-2.5 border-t border-slate-100 bg-slate-50/50 flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-label-slate-500">
          {undetectedCount > 0 && undetectedCount < allAgents.length && (
            <button type="button" onClick={() => setShowUndetected((v) => !v)} className="text-label-violet-700 font-semibold hover:underline cursor-pointer">
              {showUndetected ? t('mcplib.hide_undetected') : t('mcplib.show_undetected', { count: undetectedCount })}
            </button>
          )}
          <span className="inline-flex items-center gap-1"><Check className="w-3 h-3 text-emerald-600" />{t('mcplib.cell_synced')}</span>
          <span className="inline-flex items-center gap-1"><RefreshCw className="w-3 h-3 text-amber-500" />{t('mcplib.state_missing')}</span>
          <span className="inline-flex items-center gap-1"><AlertTriangle className="w-3 h-3 text-rose-500" />{t('mcplib.state_conflict')}</span>
        </div>
      </div>

      {/* Add / Edit drawer */}
      {form && (
        <ModalSurface
          placement="end"
          maxWidthClass="max-w-xl"
          label={form.isEdit ? t('mcplib.form_edit_title') : t('mcplib.form_add_title')}
          onDismiss={() => !saving && setForm(null)}
        >
          <div
            onClick={(e) => e.stopPropagation()}
            className="bg-panel h-full w-full shadow-2xl border-l border-slate-200/80 flex flex-col overflow-hidden"
          >
            <div className="px-6 py-4 border-b border-slate-200/80 flex items-center justify-between bg-slate-50/50 shrink-0">
              <h3 className="text-sm font-bold text-label-slate-900">
                {form.isEdit ? t('mcplib.form_edit_title') : t('mcplib.form_add_title')}
              </h3>
              <button type="button" aria-label={t('common.close')} onClick={() => setForm(null)} className="p-1.5 rounded-xl text-label-slate-400 hover:bg-slate-100 cursor-pointer">
                <X className="w-4 h-4" />
              </button>
            </div>
            {!form.isEdit && (
              <div className="px-6 pt-3 pb-2 border-b border-slate-100 flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  onClick={() => setDrawerTab('form')}
                  className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-semibold cursor-pointer ${
                    drawerTab === 'form' ? 'bg-violet-600 text-white' : 'text-label-slate-600 hover:bg-slate-100'
                  }`}
                >
                  <Sparkles className="w-3.5 h-3.5" />
                  {t('mcplib.tab_templates')}
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setDrawerTab('registry')
                    if (regHits.length === 0 && !regLoading) void runRegistrySearch('')
                  }}
                  className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-semibold cursor-pointer ${
                    drawerTab === 'registry' ? 'bg-violet-600 text-white' : 'text-label-slate-600 hover:bg-slate-100'
                  }`}
                >
                  <Search className="w-3.5 h-3.5" />
                  {t('mcplib.tab_registry')}
                </button>
              </div>
            )}
            {!form.isEdit && drawerTab === 'registry' ? (
              <div className="flex-1 overflow-y-auto px-6 py-4 space-y-3 text-xs">
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    void runRegistrySearch(regQuery)
                  }}
                  className="flex gap-2"
                >
                  <input
                    className={inputCls}
                    value={regQuery}
                    onChange={(e) => setRegQuery(e.target.value)}
                    placeholder={t('mcplib.registry_placeholder')}
                  />
                  <button
                    type="submit"
                    disabled={regLoading}
                    className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold cursor-pointer shrink-0 disabled:opacity-50"
                  >
                    {regLoading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Search className="w-3.5 h-3.5" />}
                    {t('mcplib.registry_search_btn')}
                  </button>
                </form>
                <p className="text-[11px] text-label-slate-400">{t('mcplib.registry_hint')}</p>
                {regError && <div className="p-3 rounded-xl bg-rose-50 border border-rose-200 text-rose-700">{regError}</div>}
                {regLoading && regHits.length === 0 ? (
                  <div className="py-10 text-center text-label-slate-400">{t('common.loading')}</div>
                ) : (
                  <div className="border border-slate-200 rounded-xl divide-y divide-slate-100">
                    {regHits.map((hit) => (
                      <div key={hit.registry_name} className="p-3 flex items-start justify-between gap-3 hover:bg-slate-50/60">
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5 flex-wrap">
                            <span className="font-semibold text-label-slate-900">{hit.title || hit.suggested_name}</span>
                            {hit.runtime && (
                              <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-100 border border-slate-200/80 font-mono text-label-slate-600">
                                {hit.runtime}
                              </span>
                            )}
                            {hit.version && <span className="text-[10px] text-label-slate-400 font-mono">v{hit.version}</span>}
                          </div>
                          <div className="text-[10px] font-mono text-label-slate-400 truncate mt-0.5">{hit.registry_name}</div>
                          {hit.description && <p className="text-[11px] text-label-slate-600 mt-1 line-clamp-2">{hit.description}</p>}
                        </div>
                        <div className="flex flex-col items-end gap-1.5 shrink-0">
                          <button
                            type="button"
                            onClick={() => applyRegistryHitToForm(hit)}
                            className="px-3 py-1.5 rounded-lg bg-violet-50 hover:bg-violet-100 border border-violet-200 text-label-violet-700 text-[11px] font-semibold cursor-pointer"
                          >
                            {t('mcplib.registry_use')}
                          </button>
                          {(hit.repository_url || hit.website_url) && (
                            <button
                              type="button"
                              onClick={() => void api.openExternal(hit.repository_url || hit.website_url || '').catch(() => {})}
                              className="inline-flex items-center gap-0.5 text-[10px] text-label-slate-400 hover:text-violet-600 cursor-pointer"
                            >
                              <ExternalLink className="w-3 h-3" />
                              {t('mcplib.docs')}
                            </button>
                          )}
                        </div>
                      </div>
                    ))}
                    {!regLoading && regHits.length === 0 && (
                      <div className="py-8 text-center text-label-slate-400">{t('mcplib.registry_empty')}</div>
                    )}
                  </div>
                )}
              </div>
            ) : (
            <div className="flex-1 overflow-y-auto px-6 py-5 space-y-4 text-xs">
              {!form.isEdit && templates.length > 0 && (
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between">
                    <span className="font-semibold text-label-slate-700">{t('mcplib.templates_label')}</span>
                    {selectedDocsURL && (
                      <button
                        type="button"
                        onClick={() => void api.openExternal(selectedDocsURL).catch(() => {})}
                        className="inline-flex items-center gap-1 text-[11px] text-label-violet-700 hover:underline cursor-pointer"
                      >
                        <ExternalLink className="w-3 h-3" />
                        {t('mcplib.docs')}
                      </button>
                    )}
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {templates.map((tpl) => (
                      <button
                        key={tpl.id}
                        type="button"
                        onClick={() => applyTemplateToForm(tpl)}
                        title={tpl.description}
                        className={`px-2.5 py-1 rounded-lg border text-[11px] font-medium cursor-pointer transition-colors ${
                          form.name === tpl.name
                            ? 'border-violet-300 bg-violet-50 text-label-violet-800'
                            : 'border-slate-200 bg-slate-50/70 text-label-slate-700 hover:border-violet-200 hover:bg-violet-50/40'
                        }`}
                      >
                        {tpl.title}
                      </button>
                    ))}
                  </div>
                </div>
              )}
              <div>
                <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_name')} *</label>
                <input
                  className={`${inputCls} font-mono`}
                  value={form.name}
                  disabled={form.isEdit}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder="filesystem"
                />
                <span className="text-[10px] text-label-slate-400 mt-0.5 block">{t('mcplib.f_name_hint')}</span>
              </div>

              <div>
                <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_transport')}</label>
                <div className="inline-flex p-0.5 rounded-xl bg-slate-100 border border-slate-200/70">
                  {(['stdio', 'http'] as const).map((tr) => (
                    <button
                      key={tr}
                      type="button"
                      onClick={() => setForm({ ...form, transport: tr })}
                      className={`px-3.5 py-1 rounded-lg text-xs font-semibold cursor-pointer ${
                        form.transport === tr ? 'bg-panel text-label-slate-900 shadow-2xs' : 'text-label-slate-500'
                      }`}
                    >
                      {tr === 'http' ? t('mcplib.transport_http') : t('mcplib.transport_stdio')}
                    </button>
                  ))}
                </div>
              </div>

              {form.transport === 'stdio' ? (
                <>
                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_command')} *</label>
                    <input className={`${inputCls} font-mono`} value={form.command} onChange={(e) => setForm({ ...form, command: e.target.value })} placeholder="npx" />
                    {(() => {
                      const cmd = form.command.trim().split(/[/\\]/).pop() || ''
                      if (cmd && cmd in runtimes && runtimes[cmd] === false) {
                        return (
                          <div className="mt-1.5 px-2.5 py-1.5 rounded-lg bg-amber-50 border border-amber-200 text-[11px] text-amber-800 flex items-center gap-1.5">
                            <AlertTriangle className="w-3.5 h-3.5 shrink-0" />
                            <span>{t('mcplib.runtime_missing', { cmd })}</span>
                          </div>
                        )
                      }
                      return null
                    })()}
                  </div>
                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_args')}</label>
                    <textarea
                      rows={3}
                      className={`${inputCls} font-mono`}
                      value={form.argsText}
                      onChange={(e) => setForm({ ...form, argsText: e.target.value })}
                      placeholder={'-y\n@modelcontextprotocol/server-filesystem\n/path/to/dir'}
                    />
                    <span className="text-[10px] text-label-slate-400 mt-0.5 block">{t('mcplib.f_args_hint')}</span>
                  </div>
                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_env')}</label>
                    <textarea
                      rows={3}
                      className={`${inputCls} font-mono`}
                      value={form.envText}
                      onChange={(e) => setForm({ ...form, envText: e.target.value })}
                      placeholder="API_KEY=sk-..."
                    />
                    <span className="text-[10px] text-label-slate-400 mt-0.5 block">{t('mcplib.f_env_hint')}</span>
                  </div>
                </>
              ) : (
                <>
                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_url')} *</label>
                    <input className={`${inputCls} font-mono`} value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} placeholder="https://mcp.example.com/mcp" />
                  </div>
                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_headers')}</label>
                    <textarea
                      rows={3}
                      className={`${inputCls} font-mono`}
                      value={form.headersText}
                      onChange={(e) => setForm({ ...form, headersText: e.target.value })}
                      placeholder="Authorization: Bearer ..."
                    />
                    <span className="text-[10px] text-label-slate-400 mt-0.5 block">{t('mcplib.f_headers_hint')}</span>
                  </div>
                </>
              )}

              <div>
                <label className="block font-semibold text-label-slate-700 mb-1">{t('mcplib.f_desc')}</label>
                <input className={inputCls} value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
              </div>

              <div>
                <label className="block font-semibold text-label-slate-700 mb-1.5">{t('mcplib.f_agents')}</label>
                <div className="flex flex-wrap gap-2">
                  {agents.map((a) => (
                    <label
                      key={a.id}
                      className={`inline-flex items-center gap-2 px-3 py-1.5 rounded-xl border cursor-pointer ${
                        form.agents[a.id] ? 'border-violet-300 bg-violet-50 text-label-violet-800' : 'border-slate-200 text-label-slate-600'
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={!!form.agents[a.id]}
                        onChange={(e) => setForm({ ...form, agents: { ...form.agents, [a.id]: e.target.checked } })}
                      />
                      <span className="font-medium">{a.name}</span>
                    </label>
                  ))}
                </div>
              </div>
            </div>
            )}
            <div className="px-6 py-3.5 border-t border-slate-200/80 flex items-center justify-end gap-2 shrink-0">
              <button
                type="button"
                onClick={() => setForm(null)}
                disabled={saving}
                className="px-4 py-1.5 rounded-xl border border-slate-200 text-xs font-medium text-label-slate-700 hover:bg-slate-50 cursor-pointer"
              >
                {t('mcplib.cancel')}
              </button>
              {drawerTab === 'form' && (
              <button
                type="button"
                onClick={() => void handleSave()}
                disabled={saving || !form.name.trim() || (form.transport === 'stdio' ? !form.command.trim() : !form.url.trim())}
                className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold cursor-pointer disabled:opacity-50"
              >
                {saving && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                {t('mcplib.save')}
              </button>
              )}
            </div>
          </div>
        </ModalSurface>
      )}

      {/* Paste config with live dry-run preview & target agent selection */}
      {pasteOpen && (
        <ModalSurface maxWidthClass="max-w-xl" label={t('mcplib.paste_title')} onDismiss={() => setPasteOpen(false)}>
          <div className="bg-panel rounded-2xl shadow-2xl border border-slate-200/80 w-[38rem] max-w-full p-5 space-y-3">
            <h3 className="text-sm font-bold text-label-slate-900">{t('mcplib.paste_title')}</h3>
            <p className="text-xs text-label-slate-500 leading-relaxed">{t('mcplib.paste_hint')}</p>
            <textarea
              rows={8}
              value={pasteText}
              onChange={(e) => setPasteText(e.target.value)}
              className={`${inputCls} font-mono`}
              placeholder={t('mcplib.paste_placeholder')}
            />

            {/* Live parsed preview */}
            {pasteText.trim() && (
              <div className="rounded-xl border border-slate-200/80 bg-slate-50/75 p-3 space-y-2 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-semibold text-label-slate-700 text-[11px]">
                    {t('mcplib.paste_preview_title')}
                  </span>
                  {pastePreviewLoading && <Loader2 className="w-3.5 h-3.5 animate-spin text-label-violet-600" />}
                </div>
                {pastePreviewError ? (
                  <p className="text-[11px] text-label-rose-600">{pastePreviewError}</p>
                ) : pastePreview.length > 0 ? (
                  <ul className="space-y-1.5 max-h-36 overflow-y-auto">
                    {pastePreview.map((srv) => (
                      <li key={srv.name} className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-panel border border-slate-200/70">
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className="font-mono font-semibold text-label-slate-900">{srv.name}</span>
                            <span className="text-[10px] px-1.5 py-0.2 rounded bg-slate-100 text-label-slate-600 uppercase font-mono">
                              {srv.transport}
                            </span>
                          </div>
                          <div className="text-[10.5px] font-mono text-label-slate-500 truncate">
                            {srv.transport === 'http'
                              ? srv.url
                              : [srv.command, ...(srv.args || [])].filter(Boolean).join(' ')}
                          </div>
                        </div>
                        <Check className="w-3.5 h-3.5 text-label-emerald-600 shrink-0" />
                      </li>
                    ))}
                  </ul>
                ) : !pastePreviewLoading && pasteSkipped.length === 0 ? (
                  <p className="text-[11px] text-label-slate-400">{t('mcplib.paste_preview_empty')}</p>
                ) : null}
                {pasteSkipped.length > 0 && (
                  <p className="text-[11px] text-label-amber-700">
                    {t('mcplib.paste_preview_skipped', { names: pasteSkipped.join(', ') })}
                  </p>
                )}
              </div>
            )}

            {/* Optional target agents to enable right on import */}
            {allAgents.some((a) => a.detected !== false) && (
              <div className="space-y-1.5">
                <span className="block text-[11px] font-semibold text-label-slate-600">
                  {t('mcplib.paste_enable_agents')}
                </span>
                <div className="flex flex-wrap gap-1.5">
                  {allAgents
                    .filter((a) => a.detected !== false)
                    .map((a) => (
                      <label
                        key={a.id}
                        className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border cursor-pointer text-[11px] transition-colors ${
                          pasteAgents[a.id]
                            ? 'border-violet-300 bg-violet-50 text-label-violet-800 font-medium'
                            : 'border-slate-200 bg-panel text-label-slate-600 hover:bg-slate-50'
                        }`}
                      >
                        <input
                          type="checkbox"
                          checked={!!pasteAgents[a.id]}
                          onChange={(e) => setPasteAgents((prev) => ({ ...prev, [a.id]: e.target.checked }))}
                        />
                        <span>{a.name}</span>
                      </label>
                    ))}
                </div>
              </div>
            )}

            <div className="flex justify-end gap-2 pt-1">
              <button type="button" onClick={() => setPasteOpen(false)} className="px-4 py-1.5 rounded-xl border border-slate-200 text-xs font-medium text-label-slate-700 hover:bg-slate-50 cursor-pointer">
                {t('mcplib.cancel')}
              </button>
              <button
                type="button"
                disabled={importing || !pasteText.trim() || pastePreviewLoading || (Boolean(pastePreviewError) && pastePreview.length === 0)}
                onClick={() => void handlePasteImport()}
                className="px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold cursor-pointer disabled:opacity-50"
              >
                {pastePreview.length > 0
                  ? t('mcplib.paste_btn_count', { count: pastePreview.length })
                  : t('mcplib.paste_btn')}
              </button>
            </div>
          </div>
        </ModalSurface>
      )}

      {detailOpen && (
        <ModalSurface
          placement="end"
          maxWidthClass="max-w-3xl"
          label={t('mcplib.builtin_title')}
          onDismiss={() => {
            setDetailOpen(false)
            void load()
          }}
        >
          <div onClick={(e) => e.stopPropagation()} className="bg-panel h-full w-full shadow-2xl border-l border-slate-200/80 flex flex-col overflow-hidden">
            <div className="px-6 py-4 border-b border-slate-200/80 flex items-center justify-between bg-slate-50/50 shrink-0">
              <h3 className="text-sm font-bold text-label-slate-900">{t('mcplib.builtin_title')}</h3>
              <button
                type="button"
                aria-label={t('common.close')}
                onClick={() => {
                  setDetailOpen(false)
                  void load()
                }}
                className="p-1.5 rounded-xl text-label-slate-400 hover:bg-slate-100 cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="flex-1 overflow-y-auto p-5">
              <McpAgentsPanel
                hideAgentCards
                onChanged={() => void load()}
                onNotify={onNotify}
                onOpenPlaygroundMCP={() => {
                  setDetailOpen(false)
                  onOpenPlaygroundMCP?.()
                }}
                onOpenProviders={() => {
                  setDetailOpen(false)
                  onOpenProviders?.()
                }}
              />
            </div>
          </div>
        </ModalSurface>
      )}

      {importPreviewOpen && (
        <ModalSurface maxWidthClass="max-w-lg" label={t('mcplib.import_preview_title')} onDismiss={() => setImportPreviewOpen(false)}>
          <div className="bg-panel rounded-2xl shadow-2xl border border-slate-200/80 w-[32rem] max-w-full p-5 space-y-3">
            <h3 className="text-sm font-bold text-label-slate-900">{t('mcplib.import_preview_title')}</h3>
            <p className="text-xs text-label-slate-500 leading-relaxed">{t('mcplib.import_preview_desc')}</p>
            <ul className="max-h-60 overflow-y-auto divide-y divide-slate-100 border border-slate-200 rounded-xl text-xs">
              {(view?.unmanaged || []).map((u, i) => (
                <li key={`${u.agent_id}:${u.server.name}:${i}`} className="px-3 py-2 flex items-center justify-between gap-2">
                  <span className="font-mono font-semibold text-label-slate-800 truncate">{u.server.name}</span>
                  <span className="text-[10px] text-label-slate-500 shrink-0">{t('mcplib.import_from', { agent: agentName(u.agent_id) })}</span>
                </li>
              ))}
              {unmanagedCount === 0 && <li className="px-3 py-3 text-label-slate-400">{t('mcplib.toast_nothing_imported')}</li>}
            </ul>
            <div className="flex justify-end gap-2">
              <button type="button" onClick={() => setImportPreviewOpen(false)} className="px-4 py-1.5 rounded-xl border border-slate-200 text-xs font-medium text-label-slate-700 hover:bg-slate-50 cursor-pointer">
                {t('mcplib.cancel')}
              </button>
              <button
                type="button"
                disabled={unmanagedCount === 0}
                onClick={() => void handleImportAgents()}
                className="px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold cursor-pointer disabled:opacity-50"
              >
                {t('mcplib.import_confirm', { count: unmanagedCount })}
              </button>
            </div>
          </div>
        </ModalSurface>
      )}

      {resolveTarget && (
        <ModalSurface maxWidthClass="max-w-lg" label={t('mcplib.resolve_title')} onDismiss={() => setResolveTarget(null)}>
          <div className="bg-panel rounded-2xl shadow-2xl border border-slate-200/80 w-[32rem] max-w-full p-5 space-y-3">
            <h3 className="text-sm font-bold text-label-slate-900 flex items-center gap-2">
              <AlertTriangle className="w-4 h-4 text-amber-500" />
              {t('mcplib.resolve_title')}
            </h3>
            {resolveTarget.name.toLowerCase() === 'lapwing' ? (
              <>
                <p className="text-xs text-label-slate-500 leading-relaxed">
                  {t('mcplib.resolve_builtin_desc', { agent: agentName(resolveTarget.agentId) })}
                </p>
                {resolveDiff?.actual && (
                  <div className="rounded-xl bg-slate-50 border border-slate-200/80 p-3 space-y-2 text-[11px]">
                    <div>
                      <div className="font-semibold text-label-slate-600">{t('mcplib.diff_gateway')}</div>
                      <pre className="mt-0.5 font-mono text-[10px] text-label-slate-800 whitespace-pre-wrap break-all">{formatSpecPreview(resolveDiff.expected)}</pre>
                    </div>
                    <div className="border-t border-slate-200/70 pt-2">
                      <div className="font-semibold text-label-rose-700">{t('mcplib.diff_agent', { agent: agentName(resolveTarget.agentId) })}</div>
                      <pre className="mt-0.5 font-mono text-[10px] text-label-slate-800 whitespace-pre-wrap break-all">{formatSpecPreview(resolveDiff.actual)}</pre>
                    </div>
                  </div>
                )}
                <div className="space-y-2">
                  <button type="button" onClick={() => void handleResolve('library')} className="w-full text-left px-3.5 py-2.5 rounded-xl border border-slate-200 hover:border-violet-300 hover:bg-violet-50/50 cursor-pointer">
                    <div className="text-xs font-semibold text-label-slate-900">{t('mcplib.resolve_builtin_overwrite')}</div>
                    <div className="text-[11px] text-label-slate-500">{t('mcplib.resolve_builtin_overwrite_hint')}</div>
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      const target = resolveTarget
                      setResolveTarget(null)
                      void toggleByName(target.name, target.agentId, false, true)
                    }}
                    className="w-full text-left px-3.5 py-2.5 rounded-xl border border-slate-200 hover:border-rose-300 hover:bg-rose-50/50 cursor-pointer"
                  >
                    <div className="text-xs font-semibold text-label-rose-700">{t('mcplib.resolve_builtin_remove')}</div>
                    <div className="text-[11px] text-label-slate-500">{t('mcplib.resolve_builtin_remove_hint')}</div>
                  </button>
                </div>
              </>
            ) : (
              <>
                <p className="text-xs text-label-slate-500 leading-relaxed">
                  {t('mcplib.resolve_desc', { name: resolveTarget.name, agent: agentName(resolveTarget.agentId) })}
                </p>
                {resolveDiff?.actual && (
                  <div className="rounded-xl bg-slate-50 border border-slate-200/80 p-3 space-y-2 text-[11px]">
                    <div>
                      <div className="font-semibold text-label-slate-600">{t('mcplib.diff_library')}</div>
                      <pre className="mt-0.5 font-mono text-[10px] text-label-slate-800 whitespace-pre-wrap break-all">{formatSpecPreview(resolveDiff.expected)}</pre>
                    </div>
                    <div className="border-t border-slate-200/70 pt-2">
                      <div className="font-semibold text-label-rose-700">{t('mcplib.diff_agent', { agent: agentName(resolveTarget.agentId) })}</div>
                      <pre className="mt-0.5 font-mono text-[10px] text-label-slate-800 whitespace-pre-wrap break-all">{formatSpecPreview(resolveDiff.actual)}</pre>
                    </div>
                  </div>
                )}
                <div className="space-y-2">
                  <button type="button" onClick={() => void handleResolve('library')} className="w-full text-left px-3.5 py-2.5 rounded-xl border border-slate-200 hover:border-violet-300 hover:bg-violet-50/50 cursor-pointer flex items-center justify-between gap-3">
                    <div className="min-w-0">
                      <div className="text-xs font-semibold text-label-slate-900">{t('mcplib.resolve_library')}</div>
                      <div className="text-[11px] text-label-slate-500">{t('mcplib.resolve_library_hint')}</div>
                    </div>
                    {resolveDiff && resolveDiff.libraryUpdatedAt > 0 && (
                      <div className="text-right shrink-0 space-y-0.5">
                        <div className="inline-flex items-center gap-1 text-[10px] font-mono text-label-slate-500">
                          {resolveDiff.agentMtime > 0 && resolveDiff.libraryUpdatedAt > resolveDiff.agentMtime && (
                            <span className="px-1.5 py-0.2 rounded bg-emerald-50 border border-emerald-200 text-emerald-700 font-sans font-semibold">{t('mcplib.time_newer')}</span>
                          )}
                          <span>{formatUnixTime(resolveDiff.libraryUpdatedAt)}</span>
                        </div>
                        <div className="text-[9.5px] text-label-slate-400">{t('mcplib.time_library_updated')}</div>
                      </div>
                    )}
                  </button>
                  <button type="button" onClick={() => void handleResolve('agent')} className="w-full text-left px-3.5 py-2.5 rounded-xl border border-slate-200 hover:border-violet-300 hover:bg-violet-50/50 cursor-pointer flex items-center justify-between gap-3">
                    <div className="min-w-0">
                      <div className="text-xs font-semibold text-label-slate-900">{t('mcplib.resolve_agent')}</div>
                      <div className="text-[11px] text-label-slate-500">{t('mcplib.resolve_agent_hint')}</div>
                    </div>
                    {resolveDiff && resolveDiff.agentMtime > 0 && (
                      <div className="text-right shrink-0 space-y-0.5" title={t('mcplib.time_file_modified_hint')}>
                        <div className="inline-flex items-center gap-1 text-[10px] font-mono text-label-slate-500">
                          {resolveDiff.libraryUpdatedAt > 0 && resolveDiff.agentMtime > resolveDiff.libraryUpdatedAt && (
                            <span className="px-1.5 py-0.2 rounded bg-emerald-50 border border-emerald-200 text-emerald-700 font-sans font-semibold">{t('mcplib.time_newer')}</span>
                          )}
                          <span>{formatUnixTime(resolveDiff.agentMtime)}</span>
                        </div>
                        <div className="text-[9.5px] text-label-slate-400">{t('mcplib.time_file_modified')}</div>
                      </div>
                    )}
                  </button>
                </div>
              </>
            )}
            <div className="flex justify-end">
              <button type="button" onClick={() => setResolveTarget(null)} className="px-4 py-1.5 rounded-xl border border-slate-200 text-xs font-medium text-label-slate-700 hover:bg-slate-50 cursor-pointer">
                {t('mcplib.cancel')}
              </button>
            </div>
          </div>
        </ModalSurface>
      )}

      <ConfirmModal
        isOpen={!!deleteTarget}
        onClose={() => setDeleteTarget('')}
        onConfirm={handleDelete}
        title={t('mcplib.delete')}
        description={t('mcplib.delete_confirm', { name: deleteTarget })}
        variant="danger"
        confirmText={t('mcplib.delete')}
        cancelText={t('mcplib.cancel')}
      />
    </div>
  )
}
