import React, { useEffect, useRef, useState } from 'react'
import {
  X,
  Search,
  GitBranch,
  FolderUp,
  Loader2,
  Download,
  ExternalLink,
  Check,
  FileArchive,
  Folder,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, DiscoveredSkill, SkillInstallResult, SkillSearchHit } from '../api'
import { ModalSurface } from './ModalSurface'

interface SkillsInstallModalProps {
  agents: { id: string; name: string; detected: boolean }[]
  onClose: () => void
  onInstalled: () => void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

type InstallTab = 'registry' | 'github' | 'local'

const CURATED_REPOS = [
  'anthropics/skills',
  'vercel-labs/agent-skills',
  'cloudflare/skills',
]

const formatInstalls = (n: number) => {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`
  return String(n)
}

export const SkillsInstallModal: React.FC<SkillsInstallModalProps> = ({
  agents,
  onClose,
  onInstalled,
  onNotify,
}) => {
  const { t } = useTranslation()
  const [tab, setTab] = useState<InstallTab>('registry')
  const [selectedAgents, setSelectedAgents] = useState<Record<string, boolean>>(() => {
    const m: Record<string, boolean> = {}
    agents.forEach((a) => {
      if (a.detected) m[a.id] = true
    })
    return m
  })
  const [overwrite, setOverwrite] = useState(false)

  // Registry (skills.sh) state
  const [regQuery, setRegQuery] = useState('')
  const [regLoading, setRegLoading] = useState(false)
  const [regError, setRegError] = useState('')
  const [regHits, setRegHits] = useState<SkillSearchHit[]>([])
  const [installingKey, setInstallingKey] = useState('')

  // GitHub state
  const [ghInput, setGhInput] = useState('')
  const [ghScanning, setGhScanning] = useState(false)
  const [ghError, setGhError] = useState('')
  const [ghSkills, setGhSkills] = useState<DiscoveredSkill[]>([])
  const [ghSelected, setGhSelected] = useState<Record<string, boolean>>({})
  const [ghInstalling, setGhInstalling] = useState(false)

  // Local / ZIP state
  const [localMode, setLocalMode] = useState<'zip' | 'folder'>('zip')
  const [zipFile, setZipFile] = useState<File | null>(null)
  const [folderPath, setFolderPath] = useState('')
  const [localScanning, setLocalScanning] = useState(false)
  const [localError, setLocalError] = useState('')
  const [localSkills, setLocalSkills] = useState<DiscoveredSkill[]>([])
  const [localSelected, setLocalSelected] = useState<Record<string, boolean>>({})
  const [localInstalling, setLocalInstalling] = useState(false)
  const [showAllTargetAgents, setShowAllTargetAgents] = useState(false)
  const [ghScannedInput, setGhScannedInput] = useState('')
  const [localScannedPath, setLocalScannedPath] = useState('')
  const fileInputRef = useRef<HTMLInputElement | null>(null)
  const localScanSeqRef = useRef(0)
  const regSearchSeqRef = useRef(0)
  const ghScanSeqRef = useRef(0)

  const detectedAgents = agents.filter((a) => a.detected)
  const undetectedAgentCount = agents.length - detectedAgents.length
  const visibleTargetAgents = showAllTargetAgents || detectedAgents.length === 0 ? agents : detectedAgents

  const targetAgentIDs = Object.entries(selectedAgents)
    .filter(([, on]) => on)
    .map(([id]) => id)

  const runRegistrySearch = async (query: string) => {
    const seq = ++regSearchSeqRef.current
    setRegLoading(true)
    setRegError('')
    try {
      const res = await api.searchSkillsRegistry(query.trim() || 'skill')
      if (seq !== regSearchSeqRef.current) return
      setRegHits(res.skills || [])
    } catch (e: any) {
      if (seq !== regSearchSeqRef.current) return
      setRegError(e?.message || 'Search failed')
    } finally {
      if (seq === regSearchSeqRef.current) setRegLoading(false)
    }
  }

  useEffect(() => {
    void runRegistrySearch('')
  }, [])

  const reportInstallResult = (res: SkillInstallResult) => {
    const installedCount = res.installed?.length || 0
    const skippedCount = res.skipped?.length || 0
    const errEntries = Object.entries(res.agent_errors || {})
    if (installedCount > 0) {
      onNotify?.(
        skippedCount > 0
          ? t('skills.toast_installed_partial', { installed: installedCount, skipped: skippedCount })
          : t('skills.toast_installed', { count: installedCount }),
        'success'
      )
      onInstalled()
    } else if (skippedCount > 0) {
      onNotify?.(t('skills.toast_installed_skipped', { count: skippedCount }), 'info')
    }
    if (errEntries.length > 0) {
      onNotify?.(errEntries.map(([k, v]) => `${k}: ${v}`).join('; '), 'error')
    }
  }

  const handleInstallRegistryHit = async (hit: SkillSearchHit) => {
    if (installingKey) return
    setInstallingKey(hit.id)
    try {
      const res = await api.installSkills({
        source_type: 'github',
        input: hit.source,
        selected: [hit.skill_id || hit.name],
        agents: targetAgentIDs,
        overwrite,
      })
      reportInstallResult(res)
    } catch (e: any) {
      onNotify?.(e?.message || 'Install failed', 'error')
    } finally {
      setInstallingKey('')
    }
  }

  const handleScanGitHub = async (override?: string) => {
    const inp = (override ?? ghInput).trim()
    if (!inp) return
    if (override) setGhInput(override)
    const seq = ++ghScanSeqRef.current
    setGhScanning(true)
    setGhError('')
    setGhSkills([])
    setGhScannedInput('')
    try {
      const res = await api.previewSkills({ source_type: 'github', input: inp })
      if (seq !== ghScanSeqRef.current) return
      const list = res.skills || []
      setGhSkills(list)
      setGhScannedInput(inp)
      const sel: Record<string, boolean> = {}
      // Auto-select only for small repos (<=3 skills); for large multi-skill repos let users pick cleanly.
      const autoCheck = list.length <= 3
      list.forEach((s) => {
        sel[s.subpath || s.name] = autoCheck && !s.already_installed
      })
      setGhSelected(sel)
    } catch (e: any) {
      if (seq !== ghScanSeqRef.current) return
      setGhError(e?.message || 'Scan failed')
    } finally {
      if (seq === ghScanSeqRef.current) setGhScanning(false)
    }
  }

  const handleInstallGitHub = async () => {
    const chosen = ghSkills
      .filter((s) => ghSelected[s.subpath || s.name])
      .map((s) => s.subpath || s.name)
    if (chosen.length === 0) return
    setGhInstalling(true)
    try {
      const res = await api.installSkills({
        source_type: 'github',
        input: (ghScannedInput || ghInput).trim(),
        selected: chosen,
        agents: targetAgentIDs,
        overwrite,
      })
      reportInstallResult(res)
      if ((res.installed?.length || 0) > 0) onClose()
    } catch (e: any) {
      onNotify?.(e?.message || 'Install failed', 'error')
    } finally {
      setGhInstalling(false)
    }
  }

  const handlePickZip = async (file: File) => {
    const seq = ++localScanSeqRef.current
    setZipFile(file)
    setLocalMode('zip')
    setLocalScanning(true)
    setLocalError('')
    setLocalSkills([])
    try {
      const res = await api.previewSkillsZip(file)
      if (seq !== localScanSeqRef.current) return
      const list = res.skills || []
      setLocalSkills(list)
      const sel: Record<string, boolean> = {}
      const autoCheck = list.length <= 3
      list.forEach((s) => {
        sel[s.subpath || s.name] = autoCheck && !s.already_installed
      })
      setLocalSelected(sel)
    } catch (e: any) {
      if (seq !== localScanSeqRef.current) return
      setLocalError(e?.message || 'Failed to read ZIP')
    } finally {
      if (seq === localScanSeqRef.current) setLocalScanning(false)
    }
  }

  const handleScanFolder = async () => {
    const scannedPath = folderPath.trim()
    if (!scannedPath) return
    const seq = ++localScanSeqRef.current
    setLocalScanning(true)
    setLocalError('')
    setLocalSkills([])
    setLocalScannedPath('')
    try {
      const res = await api.previewSkills({ source_type: 'local', input: scannedPath })
      if (seq !== localScanSeqRef.current) return
      const list = res.skills || []
      setLocalSkills(list)
      setLocalScannedPath(scannedPath)
      const sel: Record<string, boolean> = {}
      const autoCheck = list.length <= 3
      list.forEach((s) => {
        sel[s.subpath || s.name] = autoCheck && !s.already_installed
      })
      setLocalSelected(sel)
    } catch (e: any) {
      if (seq !== localScanSeqRef.current) return
      setLocalError(e?.message || 'Folder scan failed')
    } finally {
      if (seq === localScanSeqRef.current) setLocalScanning(false)
    }
  }

  const handleInstallLocal = async () => {
    const chosen = localSkills
      .filter((s) => localSelected[s.subpath || s.name])
      .map((s) => s.subpath || s.name)
    if (chosen.length === 0) return
    setLocalInstalling(true)
    try {
      const res =
        localMode === 'zip' && zipFile
          ? await api.installSkillsZip(zipFile, chosen, targetAgentIDs, overwrite)
          : await api.installSkills({
            source_type: 'local',
            input: (localScannedPath || folderPath).trim(),
            selected: chosen,
            agents: targetAgentIDs,
            overwrite,
          })
      reportInstallResult(res)
      if ((res.installed?.length || 0) > 0) onClose()
    } catch (e: any) {
      onNotify?.(e?.message || 'Install failed', 'error')
    } finally {
      setLocalInstalling(false)
    }
  }

  const renderChecklist = (
    list: DiscoveredSkill[],
    selected: Record<string, boolean>,
    setSelected: React.Dispatch<React.SetStateAction<Record<string, boolean>>>
  ) => {
    const selectedCount = list.filter((s) => !!selected[s.subpath || s.name]).length
    const allSelected = list.length > 0 && selectedCount === list.length
    const setAll = (val: boolean) => {
      const next: Record<string, boolean> = {}
      list.forEach((s) => {
        next[s.subpath || s.name] = val
      })
      setSelected(next)
    }
    return (
      <div className="border border-slate-200 rounded-xl overflow-hidden">
        {list.length > 1 && (
          <div className="px-3 py-1.5 bg-slate-50/90 border-b border-slate-100 flex items-center justify-between gap-2 text-[11px]">
            <span className="text-label-slate-500 font-mono tabular-nums">
              {t('skills.checklist_selected_summary', { selected: selectedCount, total: list.length })}
            </span>
            <div className="flex items-center gap-2">
              {!allSelected && (
                <button
                  type="button"
                  onClick={() => setAll(true)}
                  className="text-label-violet-700 hover:underline font-medium cursor-pointer"
                >
                  {t('skills.btn_select_all')}
                </button>
              )}
              {selectedCount > 0 && (
                <button
                  type="button"
                  onClick={() => setAll(false)}
                  className="text-label-slate-500 hover:text-label-slate-800 hover:underline font-medium cursor-pointer"
                >
                  {t('skills.btn_clear_selection')}
                </button>
              )}
            </div>
          </div>
        )}
        <div className="divide-y divide-slate-100 max-h-60 overflow-y-auto">
          {list.map((s) => {
            const key = s.subpath || s.name
            return (
              <label key={key} className="px-3 py-2.5 flex items-start gap-2.5 hover:bg-slate-50/70 cursor-pointer">
                <input
                  type="checkbox"
                  className="mt-0.5"
                  checked={!!selected[key]}
                  onChange={(e) => setSelected((prev) => ({ ...prev, [key]: e.target.checked }))}
                />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2 flex-wrap">
                    <span className="font-mono font-semibold text-xs text-label-slate-900">{s.name}</span>
                    <span className="text-[10px] text-label-slate-400">
                      {t('skills.install_files', { count: s.file_count })}
                    </span>
                    {s.already_installed && (
                      <span className="text-[10px] px-1.5 py-0.5 rounded bg-amber-50 border border-amber-200 text-amber-700">
                        {t('skills.install_already')}
                      </span>
                    )}
                  </div>
                  {s.description && <p className="text-[11px] text-label-slate-500 mt-0.5 line-clamp-2">{s.description}</p>}
                </div>
              </label>
            )
          })}
        </div>
      </div>
    )
  }

  const inputCls =
    'flex-1 px-3 py-1.5 rounded-xl border border-slate-200 text-xs text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500'

  const ghChosenCount = ghSkills.filter((s) => ghSelected[s.subpath || s.name]).length
  const localChosenCount = localSkills.filter((s) => localSelected[s.subpath || s.name]).length

  return (
    <ModalSurface placement="end" maxWidthClass="max-w-2xl" label={t('skills.install_title')} onDismiss={onClose}>
      <div
        onClick={(e) => e.stopPropagation()}
        className="bg-panel h-full w-full shadow-2xl border-l border-slate-200/80 flex flex-col overflow-hidden"
      >
        {/* Header */}
        <div className="px-6 py-4 border-b border-slate-200/80 flex items-center justify-between bg-slate-50/50 shrink-0">
          <div>
            <h3 className="text-sm font-bold text-label-slate-900">{t('skills.install_title')}</h3>
            <p className="text-[11px] text-label-slate-500 mt-0.5">{t('skills.install_subtitle')}</p>
          </div>
          <button type="button" aria-label={t('common.close')} onClick={onClose} className="p-1.5 rounded-xl text-label-slate-400 hover:bg-slate-100 cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Tabs */}
        <div className="px-6 pt-3 pb-2 border-b border-slate-100 flex items-center gap-1.5 shrink-0">
          {(
            [
              ['registry', Search, t('skills.tab_registry')],
              ['github', GitBranch, t('skills.tab_github')],
              ['local', FolderUp, t('skills.tab_local')],
            ] as const
          ).map(([id, Icon, label]) => (
            <button
              key={id}
              type="button"
              onClick={() => setTab(id)}
              className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-semibold cursor-pointer transition-colors ${tab === id
                ? 'bg-violet-600 text-white shadow-2xs'
                : 'text-label-slate-600 hover:bg-slate-100'
                }`}
            >
              <Icon className="w-3.5 h-3.5" />
              {label}
            </button>
          ))}
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-6 py-4 space-y-4 text-xs">
          {tab === 'registry' && (
            <>
              <form
                onSubmit={(e) => {
                  e.preventDefault()
                  void runRegistrySearch(regQuery)
                }}
                className="flex gap-2"
              >
                <input
                  value={regQuery}
                  onChange={(e) => setRegQuery(e.target.value)}
                  placeholder={t('skills.registry_placeholder')}
                  className={inputCls}
                />
                <button
                  type="submit"
                  disabled={regLoading}
                  className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold cursor-pointer disabled:opacity-50"
                >
                  {regLoading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Search className="w-3.5 h-3.5" />}
                  {t('skills.search_btn')}
                </button>
              </form>
              {regError && <div className="p-3 rounded-xl bg-rose-50 border border-rose-200 text-rose-700">{regError}</div>}
              {regLoading && regHits.length === 0 ? (
                <div className="py-10 text-center text-label-slate-400">{t('common.loading')}</div>
              ) : (
                <div className="border border-slate-200 rounded-xl divide-y divide-slate-100">
                  {regHits.map((hit) => (
                    <div key={hit.id} className="px-3.5 py-2.5 flex items-center justify-between gap-3 hover:bg-slate-50/60">
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <span className="font-mono font-semibold text-label-slate-900 truncate">{hit.name}</span>
                          {hit.installs > 0 && (
                            <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-100 text-label-slate-500 shrink-0">
                              {formatInstalls(hit.installs)}
                            </span>
                          )}
                        </div>
                        <div className="text-[11px] text-label-slate-400 font-mono truncate mt-0.5">{hit.source}</div>
                      </div>
                      {hit.installable ? (
                        <button
                          type="button"
                          disabled={Boolean(installingKey)}
                          onClick={() => void handleInstallRegistryHit(hit)}
                          className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg bg-violet-50 hover:bg-violet-100 border border-violet-200 text-label-violet-700 text-[11px] font-semibold cursor-pointer shrink-0 disabled:opacity-50"
                        >
                          {installingKey === hit.id ? (
                            <Loader2 className="w-3 h-3 animate-spin" />
                          ) : (
                            <Download className="w-3 h-3" />
                          )}
                          {t('skills.install_btn')}
                        </button>
                      ) : (
                        <button
                          type="button"
                          onClick={() => void api.openExternal(`https://skills.sh/${hit.id}`).catch(() => {})}
                          className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-slate-200 text-label-slate-600 hover:bg-slate-50 text-[11px] shrink-0 cursor-pointer"
                        >
                          <ExternalLink className="w-3 h-3" />
                          skills.sh
                        </button>
                      )}
                    </div>
                  ))}
                  {!regLoading && regHits.length === 0 && (
                    <div className="py-8 text-center text-label-slate-400">{t('skills.registry_empty')}</div>
                  )}
                </div>
              )}
            </>
          )}

          {tab === 'github' && (
            <>
              <form
                onSubmit={(e) => {
                  e.preventDefault()
                  void handleScanGitHub()
                }}
                className="flex gap-2"
              >
                <input
                  value={ghInput}
                  onChange={(e) => setGhInput(e.target.value)}
                  placeholder={t('skills.github_placeholder')}
                  className={`${inputCls} font-mono`}
                />
                <button
                  type="submit"
                  disabled={ghScanning || !ghInput.trim()}
                  className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold cursor-pointer disabled:opacity-50"
                >
                  {ghScanning && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                  {t('skills.scan_btn')}
                </button>
              </form>
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="text-[11px] text-label-slate-400">{t('skills.curated_repos')}</span>
                {CURATED_REPOS.map((repo) => (
                  <button
                    key={repo}
                    type="button"
                    onClick={() => void handleScanGitHub(repo)}
                    className="px-2.5 py-1 rounded-lg bg-slate-100 hover:bg-violet-50 hover:text-label-violet-700 border border-slate-200/80 font-mono text-[11px] text-label-slate-700 cursor-pointer"
                  >
                    {repo}
                  </button>
                ))}
              </div>
              {ghError && <div className="p-3 rounded-xl bg-rose-50 border border-rose-200 text-rose-700">{ghError}</div>}
              {ghSkills.length > 0 && (
                <div className="space-y-2.5">
                  {renderChecklist(ghSkills, ghSelected, setGhSelected)}
                  <div className="flex justify-end">
                    <button
                      type="button"
                      disabled={ghInstalling || ghChosenCount === 0}
                      onClick={() => void handleInstallGitHub()}
                      className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold cursor-pointer disabled:opacity-50"
                    >
                      {ghInstalling ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Check className="w-3.5 h-3.5" />}
                      {t('skills.install_selected', { count: ghChosenCount })}
                    </button>
                  </div>
                </div>
              )}
            </>
          )}

          {tab === 'local' && (
            <>
              <div className="inline-flex p-0.5 rounded-xl bg-slate-100 border border-slate-200/70">
                <button
                  type="button"
                  onClick={() => {
                    setLocalMode('zip')
                    setLocalSkills([])
                    setLocalError('')
                  }}
                  className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-semibold cursor-pointer ${localMode === 'zip' ? 'bg-panel text-label-slate-900 shadow-2xs' : 'text-label-slate-500'
                    }`}
                >
                  <FileArchive className="w-3.5 h-3.5" />
                  {t('skills.local_zip')}
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setLocalMode('folder')
                    setLocalSkills([])
                    setLocalError('')
                  }}
                  className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-semibold cursor-pointer ${localMode === 'folder' ? 'bg-panel text-label-slate-900 shadow-2xs' : 'text-label-slate-500'
                    }`}
                >
                  <Folder className="w-3.5 h-3.5" />
                  {t('skills.local_folder')}
                </button>
              </div>

              {localMode === 'zip' ? (
                <div
                  onDragOver={(e) => e.preventDefault()}
                  onDrop={(e) => {
                    e.preventDefault()
                    const f = e.dataTransfer.files?.[0]
                    if (f) void handlePickZip(f)
                  }}
                  onClick={() => fileInputRef.current?.click()}
                  className="border-2 border-dashed border-slate-200 hover:border-violet-300 rounded-2xl p-6 text-center cursor-pointer bg-slate-50/50 transition-colors"
                >
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept=".zip"
                    className="hidden"
                    onChange={(e) => {
                      const f = e.target.files?.[0]
                      e.target.value = ''
                      if (f) void handlePickZip(f)
                    }}
                  />
                  <FileArchive className="w-7 h-7 text-violet-500 mx-auto mb-2" />
                  <div className="font-semibold text-label-slate-800">
                    {zipFile ? zipFile.name : t('skills.zip_drop')}
                  </div>
                  <p className="text-[11px] text-label-slate-400 mt-1">{t('skills.zip_hint')}</p>
                </div>
              ) : (
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    void handleScanFolder()
                  }}
                  className="flex gap-2"
                >
                  <input
                    value={folderPath}
                    onChange={(e) => setFolderPath(e.target.value)}
                    placeholder="~/my-skills"
                    className={`${inputCls} font-mono`}
                  />
                  <button
                    type="submit"
                    disabled={localScanning || !folderPath.trim()}
                    className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold cursor-pointer disabled:opacity-50"
                  >
                    {localScanning && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                    {t('skills.scan_btn')}
                  </button>
                </form>
              )}

              {localError && <div className="p-3 rounded-xl bg-rose-50 border border-rose-200 text-rose-700">{localError}</div>}
              {localSkills.length > 0 && (
                <div className="space-y-2.5">
                  {renderChecklist(localSkills, localSelected, setLocalSelected)}
                  <div className="flex justify-end">
                    <button
                      type="button"
                      disabled={localInstalling || localChosenCount === 0}
                      onClick={() => void handleInstallLocal()}
                      className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold cursor-pointer disabled:opacity-50"
                    >
                      {localInstalling ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Check className="w-3.5 h-3.5" />}
                      {t('skills.install_selected', { count: localChosenCount })}
                    </button>
                  </div>
                </div>
              )}
            </>
          )}
        </div>

        {/* Shared Footer: Target Agents + Overwrite */}
        <div className="px-6 py-3.5 border-t border-slate-200/80 bg-slate-50/50 space-y-2.5 shrink-0 text-xs">
          <div className="flex items-center justify-between gap-2">
            <span className="font-semibold text-label-slate-700">{t('skills.install_to_agents')}</span>
            <label className="inline-flex items-center gap-1.5 text-[11px] text-label-slate-500 cursor-pointer">
              <input type="checkbox" checked={overwrite} onChange={(e) => setOverwrite(e.target.checked)} />
              {t('skills.install_overwrite')}
            </label>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {visibleTargetAgents.map((a) => (
              <label
                key={a.id}
                className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border cursor-pointer text-[11px] ${selectedAgents[a.id]
                  ? 'border-violet-300 bg-violet-50 text-label-violet-800 font-medium'
                  : 'border-slate-200 bg-panel text-label-slate-600'
                  }`}
              >
                <input
                  type="checkbox"
                  checked={!!selectedAgents[a.id]}
                  onChange={(e) => setSelectedAgents((prev) => ({ ...prev, [a.id]: e.target.checked }))}
                />
                <span>{a.name}</span>
              </label>
            ))}
            {undetectedAgentCount > 0 && detectedAgents.length > 0 && (
              <button
                type="button"
                onClick={() => setShowAllTargetAgents((v) => !v)}
                className="text-[11px] text-label-slate-500 hover:text-label-violet-700 hover:underline px-1.5 py-1 cursor-pointer"
              >
                {showAllTargetAgents
                  ? t('skills.hide_undetected')
                  : t('skills.show_undetected', { count: undetectedAgentCount })}
              </button>
            )}
          </div>
        </div>
      </div>
    </ModalSurface>
  )
}
