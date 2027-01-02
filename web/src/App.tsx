import React, { useState, useEffect, useRef, useCallback, useMemo } from 'react'
import { createPortal } from 'react-dom'
import { Sidebar, TabType } from './components/Sidebar'
import { DeepLinkModal } from './components/DeepLinkModal'
import { SetupTour } from './components/SetupTour'
import { AgentSyncNotice } from './components/AgentSyncNotice'
import {
  CloudImportModal,
  type CloudImportUpgradeSurface,
  type OpenCloudImportOptions,
} from './components/CloudImportModal'
import { OverviewPage } from './pages/Overview'
import { ProvidersPage } from './pages/Providers'
import { ModelsPage } from './pages/Models'
import { RoutesPage } from './pages/Routes'
import { AgentsPage } from './pages/Agents'
import { McpLibraryPanel } from './components/McpLibraryPanel'
import { SkillsPanel } from './components/SkillsPanel'
import { LogsPage } from './pages/Logs'
import { PlaygroundPage, PlaygroundApiTab } from './pages/Playground'
import { SettingsPage } from './pages/Settings'
import { api, GatewayConfig, CloudSession, DeepLinkPending, UpdateCheckResult } from './api'
import {
  buildCatalogHintFingerprint,
  buildVaultHintFingerprint,
  clearCloudHintDismissed,
  deriveCloudHintCue,
  dismissCloudHint,
  getCloudHintActor,
  readCloudHintDismissed,
  readCloudHintState,
  runScheduledCloudHintAccountCheck,
  type CloudHintReason,
} from './utils/cloudHint'
import { useTranslation } from 'react-i18next'
import { Check, AlertCircle, Info } from 'lucide-react'

export const App: React.FC = () => {
  const { t } = useTranslation()
  const [currentTab, setCurrentTab] = useState<TabType>('overview')
  const [playgroundModel, setPlaygroundModel] = useState<string>('')
  const [playgroundProvider, setPlaygroundProvider] = useState<string>('')
  const [playgroundApiTab, setPlaygroundApiTab] = useState<PlaygroundApiTab | ''>('')
  const [playgroundAudioSubMode, setPlaygroundAudioSubMode] = useState<'tts' | 'stt' | 'music' | ''>('')
  const [selectedProviderId, setSelectedProviderId] = useState<string>('')
  const handleInitialSelectionConsumed = useCallback(() => setSelectedProviderId(''), [])
  const [providerOpenAddNonce, setProviderOpenAddNonce] = useState<number>(0)
  const [providerOpenEditNonce, setProviderOpenEditNonce] = useState<number>(0)
  const [logsProviderId, setLogsProviderId] = useState<string>('all')
  const [defaultModel, setDefaultModel] = useState<string>('auto')
  const [gatewayConfig, setGatewayConfig] = useState<GatewayConfig | null>(null)
  const [appVersion, setAppVersion] = useState<string>('')
  const [updateInfo, setUpdateInfo] = useState<UpdateCheckResult | null>(null)
  const [gatewayPaused, setGatewayPaused] = useState<boolean>(false)
  const [cloudSession, setCloudSession] = useState<CloudSession | null>(null)
  const [cloudImportModal, setCloudImportModal] = useState<{
    open: boolean
    mode: 'vault' | 'catalog'
    upgrade?: boolean
    upgradeSurface?: CloudImportUpgradeSurface
  }>({
    open: false,
    mode: 'vault',
    upgrade: false,
    upgradeSurface: undefined,
  })
  const [cloudRefreshNonce, setCloudRefreshNonce] = useState<number>(0)
  const [cloudHintNonce, setCloudHintNonce] = useState<number>(0)
  const bumpCloudHint = useCallback(() => setCloudHintNonce((n) => n + 1), [])
  const prevCloudActorRef = useRef<string>('')
  const lastCloudScopeKeyRef = useRef<string | null>(null)
  const [autoVerifyingIds, setAutoVerifyingIds] = useState<string[]>([])
  const autoVerifyingSetRef = useRef<Set<string>>(new Set())
  const pendingCloudLoginRef = useRef<{ mode: 'vault' | 'catalog'; startedAt: number } | null>(null)
  const prevCloudLoggedInRef = useRef<boolean | null>(null)
  const [waitingForCloudLogin, setWaitingForCloudLogin] = useState(false)
  const [settingsSection, setSettingsSection] = useState<string>('')
  const [pendingDeepLink, setPendingDeepLink] = useState<DeepLinkPending | null>(null)
  const [toastMsg, setToastMsg] = useState<{ text: string; type: 'success' | 'info' | 'error' } | null>(null)
  const toastTimerRef = useRef<number | null>(null)
  const upgradedToastShownRef = useRef<string>('')

  const showToast = useCallback((text: string, type: 'success' | 'info' | 'error' = 'success') => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
    }
    setToastMsg({ text, type })
    toastTimerRef.current = window.setTimeout(() => {
      setToastMsg(null)
      toastTimerRef.current = null
    }, 3000)
  }, [])

  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current)
      }
    }
  }, [])

  const openCloudImport = useCallback((mode: 'vault' | 'catalog', options?: OpenCloudImportOptions) => {
    setCloudImportModal({
      open: true,
      mode,
      upgrade: Boolean(options?.upgrade),
      upgradeSurface: options?.upgradeSurface,
    })
  }, [])

  const handleCloudLoginStarted = useCallback((mode: 'vault' | 'catalog') => {
    if (prevCloudLoggedInRef.current === null) {
      prevCloudLoggedInRef.current = false
    }
    pendingCloudLoginRef.current = { mode, startedAt: Date.now() }
    setWaitingForCloudLogin(true)
  }, [])

  // Smoothly open CloudImportModal once ONLY after an explicit user-initiated login transitions false -> true.
  useEffect(() => {
    if (!cloudSession) return
    const isNowLoggedIn = Boolean(cloudSession.logged_in)
    const wasLoggedIn = prevCloudLoggedInRef.current
    prevCloudLoggedInRef.current = isNowLoggedIn

    if (wasLoggedIn === false && isNowLoggedIn && pendingCloudLoginRef.current) {
      const pending = pendingCloudLoginRef.current
      pendingCloudLoginRef.current = null
      setWaitingForCloudLogin(false)
      if (Date.now() - pending.startedAt < 15 * 60 * 1000) {
        setCloudImportModal((prev) => (prev.open ? prev : { open: true, mode: pending.mode, upgrade: false }))
      }
    } else if (isNowLoggedIn && pendingCloudLoginRef.current) {
      pendingCloudLoginRef.current = null
      setWaitingForCloudLogin(false)
    }
  }, [cloudSession])

  // Check local /api/cloud/status while an explicit user-initiated OAuth login is in flight.
  useEffect(() => {
    if (!waitingForCloudLogin) return
    let stopped = false
    const checkLocalStatus = async () => {
      if (stopped || !pendingCloudLoginRef.current) return
      if (Date.now() - pendingCloudLoginRef.current.startedAt > 3 * 60 * 1000) {
        setWaitingForCloudLogin(false)
        return
      }
      const res = await api.getCloudStatus().catch(() => null)
      if (!stopped && res) {
        setCloudSession(res)
      }
    }
    const timer = window.setInterval(() => void checkLocalStatus(), 2500)
    const onVisibility = () => {
      if (document.visibilityState === 'visible') {
        void checkLocalStatus()
      }
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      stopped = true
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [waitingForCloudLogin])

  // Clear hint dismissal immediately on logout or upgrade to Plus.
  useEffect(() => {
    const loggedIn = Boolean(cloudSession?.logged_in)
    const isPro = Boolean(cloudSession?.is_pro)
    const actor = getCloudHintActor(cloudSession)
    if (!loggedIn) {
      if (prevCloudActorRef.current) {
        const hadDismissed = clearCloudHintDismissed(prevCloudActorRef.current)
        prevCloudActorRef.current = ''
        if (hadDismissed) bumpCloudHint()
      }
      return
    }
    if (actor) {
      prevCloudActorRef.current = actor
      if (isPro) {
        const hadDismissed = clearCloudHintDismissed(actor)
        if (hadDismissed) bumpCloudHint()
      }
    }
  }, [cloudSession?.logged_in, cloudSession?.is_pro, cloudSession?.user_id, cloudSession?.email, bumpCloudHint])

  // Quiet 24h-cached /api/cloud/account check for logged-in Free users while window is visible.
  useEffect(() => {
    if (!cloudSession?.logged_in || cloudSession.is_pro) return
    const actor = getCloudHintActor(cloudSession)
    if (!actor) return
    let cancelled = false
    const currentIsPro = Boolean(cloudSession.is_pro)
    const currentClaimed = Boolean(cloudSession.catalog_claimed)

    const runCheck = () => {
      if (cancelled || document.visibilityState !== 'visible') return
      const pending = runScheduledCloudHintAccountCheck(actor, () => api.cloudAccount())
      if (!pending) return
      void pending
        .then((res) => {
          if (cancelled || !res?.session) return
          if (
            res.session.is_pro !== currentIsPro ||
            Boolean(res.session.catalog_claimed) !== currentClaimed
          ) {
            setCloudSession(res.session)
          }
          if (res.session.logged_in && !res.session.is_pro) {
            bumpCloudHint()
          }
        })
        .catch(() => {
          // Silent failure with 10m retry backoff (max 3 retries/UTC day, persisted per actor); never disturb auth state.
        })
    }

    if (document.visibilityState === 'visible') {
      runCheck()
    }
    const onResume = () => {
      if (document.visibilityState === 'visible') {
        runCheck()
      }
    }
    document.addEventListener('visibilitychange', onResume)
    window.addEventListener('focus', onResume)
    return () => {
      cancelled = true
      document.removeEventListener('visibilitychange', onResume)
      window.removeEventListener('focus', onResume)
    }
  }, [cloudSession?.logged_in, cloudSession?.is_pro, cloudSession?.catalog_claimed, cloudSession?.user_id, cloudSession?.email, bumpCloudHint])

  const localVaultCount = useMemo(() => {
    const uid = (cloudSession?.user_id || '').trim()
    if (!uid) return 0
    const prefix = `${uid}:`
    return (gatewayConfig?.providers || []).filter(
      (p) => p.source === 'freellm_vault' && (p.cloud_id || '').trim().startsWith(prefix)
    ).length
  }, [gatewayConfig?.providers, cloudSession?.user_id])

  const cloudHintCue = useMemo(() => {
    if (!cloudSession?.logged_in || cloudSession.is_pro) return null
    const actor = getCloudHintActor(cloudSession)
    return deriveCloudHintCue({
      session: cloudSession,
      state: readCloudHintState(actor),
      dismissed: readCloudHintDismissed(actor),
      localVaultCount,
    })
  }, [cloudSession, localVaultCount, cloudHintNonce])

  const handleDismissCloudHint = useCallback(
    (explicitReason?: CloudHintReason, explicitFingerprint?: string) => {
      if (!cloudSession?.logged_in || cloudSession.is_pro) return
      const actor = getCloudHintActor(cloudSession)
      if (!actor) return
      const reason = explicitReason ?? cloudHintCue?.reason
      if (!reason) return
      const state = readCloudHintState(actor)
      const effectiveVaultUsed = state?.hasServerVaultState
        ? state.vaultImportedCount
        : Math.max(state?.vaultImportedCount ?? 0, localVaultCount)
      const fingerprint =
        explicitFingerprint !== undefined
          ? explicitFingerprint
          : cloudHintCue && cloudHintCue.reason === reason
          ? cloudHintCue.fingerprint
          : reason === 'vault_limit'
          ? buildVaultHintFingerprint(state?.vaultLockedCount ?? 0, effectiveVaultUsed)
          : buildCatalogHintFingerprint(
              state?.catalogVersion || '',
              state?.addedModelsCount ?? 0,
              state?.deprecatedModelsCount ?? 0
            )
      dismissCloudHint(actor, reason, fingerprint)
      bumpCloudHint()
    },
    [cloudSession, cloudHintCue, localVaultCount, bumpCloudHint]
  )

  const loadGlobalData = useCallback(async () => {
    try {
      const [cfgRes, statsRes, cloudRes, dlRes] = await Promise.all([
        api.getConfig().catch(() => null),
        api.getStats().catch(() => null),
        api.getCloudStatus().catch(() => null),
        api.getPendingDeepLink().catch(() => null),
      ])

      if (cfgRes?.config) {
        setGatewayConfig(cfgRes.config)
        if (cfgRes.config.default_model) {
          setDefaultModel(cfgRes.config.default_model)
        }
      }
      if (cfgRes?.version) {
        setAppVersion(cfgRes.version)
      }
      if (cfgRes?.upgraded_from && cfgRes?.version) {
        const upgradeKey = `${cfgRes.upgraded_from}->${cfgRes.version}`
        let alreadyShown = upgradedToastShownRef.current === upgradeKey
        if (!alreadyShown) {
          try {
            alreadyShown = sessionStorage.getItem('lapwing.upgradedToastKey') === upgradeKey
          } catch {
            // sessionStorage unavailable: fall back to ref guard
          }
        }
        if (!alreadyShown) {
          upgradedToastShownRef.current = upgradeKey
          try {
            sessionStorage.setItem('lapwing.upgradedToastKey', upgradeKey)
          } catch {
            // ignore storage errors
          }
          const fmtVer = (v: string) => `v${v.replace(/^v/i, '')}`
          showToast(
            t('update_banner.upgraded_toast', {
              from: fmtVer(cfgRes.upgraded_from),
              to: fmtVer(cfgRes.version),
            }),
            'success'
          )
        }
      }

      if (statsRes && typeof statsRes.paused === 'boolean') {
        setGatewayPaused(statsRes.paused)
      }
      if (cloudRes) {
        setCloudSession(cloudRes)
      }
      if (dlRes?.pending) {
        setPendingDeepLink(dlRes.pending)
      }
    } catch (e) {
      console.error('Failed to load gateway config:', e)
    }
  }, [showToast, t])

  useEffect(() => {
    let active = true
    void api.checkForUpdates(false).then((res) => {
      if (active && res) setUpdateInfo(res)
    }).catch(() => {})
    return () => {
      active = false
    }
  }, [])

  const lastFocusRefreshRef = useRef<number>(0)

  useEffect(() => {
    void loadGlobalData()
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') {
        void loadGlobalData()
      }
    }, 30000)
    const onFocus = () => {
      void api.getPendingDeepLink().then((res) => {
        if (res?.pending) setPendingDeepLink(res.pending)
      }).catch(() => {})
      void api.getCloudStatus().then((res) => {
        if (res) setCloudSession(res)
      }).catch(() => {})
      const now = Date.now()
      if (now - lastFocusRefreshRef.current >= 3000) {
        lastFocusRefreshRef.current = now
        void loadGlobalData()
        setCloudRefreshNonce((n) => n + 1)
      }
    }
    window.addEventListener('focus', onFocus)
    return () => {
      clearInterval(timer)
      window.removeEventListener('focus', onFocus)
    }
  }, [loadGlobalData])

  const currentCloudScopeKey = cloudSession
    ? cloudSession.logged_in
      ? `in:${(cloudSession.user_id || '').trim()}`
      : 'out:'
    : ''

  useEffect(() => {
    if (!cloudSession) return
    const scopeKey = currentCloudScopeKey
    if (lastCloudScopeKeyRef.current === null) {
      lastCloudScopeKeyRef.current = scopeKey
      return
    }
    if (lastCloudScopeKeyRef.current === scopeKey) return
    lastCloudScopeKeyRef.current = scopeKey
    setSelectedProviderId('')
    setPlaygroundProvider('')
    void loadGlobalData()
    setCloudRefreshNonce((n) => n + 1)
  }, [cloudSession, currentCloudScopeKey, loadGlobalData])

  // Global shortcuts: Cmd/Ctrl+, opens Settings; Cmd/Ctrl+1-7 switches tabs; Cmd/Ctrl+K focuses search.
  useEffect(() => {
    const openSettings = () => {
      if (!document.querySelector('dialog[open], [aria-modal="true"]')) setCurrentTab('settings')
    }
    const tabOrder: TabType[] = ['overview', 'providers', 'models', 'routes', 'agents', 'mcp', 'skills', 'logs', 'playground', 'settings']
    const onKeyDown = (e: KeyboardEvent) => {
      const mod = e.metaKey || e.ctrlKey
      if (!mod || e.altKey || e.shiftKey) return

      if (document.querySelector('dialog[open], [aria-modal="true"]')) {
        if (e.key === ',' || e.key.toLowerCase() === 'k' || /^[1-9]$/.test(e.key)) e.preventDefault()
        return
      }

      if (e.key === ',') {
        e.preventDefault()
        openSettings()
        return
      }

      if (e.key.toLowerCase() === 'k') {
        const searchEl = document.querySelector<HTMLInputElement>(
          'input[data-search-input="true"], input[type="search"]'
        )
        if (searchEl) {
          e.preventDefault()
          searchEl.focus()
          searchEl.select()
        }
        return
      }

      const idx = Number(e.key) - 1
      if (idx >= 0 && idx < tabOrder.length) {
        const activeTag = (document.activeElement?.tagName || '').toLowerCase()
        if (activeTag === 'input' || activeTag === 'textarea') return
        e.preventDefault()
        const nextTab = tabOrder[idx]
        if (nextTab === 'logs') {
          setLogsProviderId('all')
        }
        if (nextTab === 'playground') {
          setPlaygroundModel('')
          setPlaygroundProvider('')
          setPlaygroundApiTab('')
          setPlaygroundAudioSubMode('')
        }
        setCurrentTab(nextTab)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('lapwing:settings', openSettings)
    return () => {
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('lapwing:settings', openSettings)
    }
  }, [])

  // Fetch latest config before saving default_model to avoid overwriting newly added providers.
  const handleSetDefaultModel = async (modelId: string) => {
    try {
      const cfgRes = await api.getConfig()
      const latestCfg = cfgRes?.config || gatewayConfig
      if (!latestCfg) {
        throw new Error(t('common.err_read_config'))
      }
      const updated = { ...latestCfg, default_model: modelId }
      await api.saveConfig(updated)
      setGatewayConfig(updated)
      setDefaultModel(modelId)
      showToast(
        t('models.set_default_success', { model: modelId }),
        'success'
      )
    } catch (err: any) {
      showToast(err.message || t('models.err_set_default'), 'error')
      throw err
    }
  }

  const autoVerifyImportedProviders = useCallback(async (preferredNames?: string[]) => {
    try {
      const cfgRes = await api.getConfig().catch(() => null)
      const cfg = cfgRes?.config
      if (!cfg?.providers?.length) return
      const activeSet =
        cfg.active_providers == null
          ? null
          : new Set(cfg.active_providers.map((n) => n.toLowerCase()))
      const preferredSet = preferredNames?.length
        ? new Set(preferredNames.map((n) => n.toLowerCase()))
        : null
      const candidates = cfg.providers
        .filter((p) => {
          const lower = p.name.toLowerCase()
          if (autoVerifyingSetRef.current.has(lower)) return false
          if (activeSet && !activeSet.has(lower)) return false
          if (preferredSet && !preferredSet.has(lower)) return false
          const hasCreds = Boolean((p.api_key || '').trim() || (p.credentials_json || '').trim())
          if (!hasCreds) return false
          const pType = (p.type || '').toLowerCase()
          if (pType === 'fal' || pType === 'fal_ai' || pType === 'kie' || pType === 'kie_ai' || pType === 'replicate') {
            return false
          }
          if (!p.models?.length) return true
          const hasVerified = p.models.some((m) => {
            const st = p.model_status?.[m]
            return Boolean(st && st.available === true && !st.disabled)
          })
          return !hasVerified
        })
      if (candidates.length === 0) return

      for (const p of candidates) {
        autoVerifyingSetRef.current.add(p.name.toLowerCase())
      }
      setAutoVerifyingIds(Array.from(autoVerifyingSetRef.current))

      const CONCURRENCY = 3
      let cursor = 0
      const runWorker = async () => {
        while (cursor < candidates.length) {
          const prov = candidates[cursor++]
          try {
            let hasModels = Boolean(prov.models?.length)
            if (!hasModels) {
              const fetched = await api
                .fetchProviderModels({
                  name: prov.name,
                  type: prov.type,
                  base_url: prov.base_url,
                  api_key: prov.api_key,
                })
                .catch(() => null)
              if (fetched?.models?.length) {
                const dedupedModels = Array.from(new Set(fetched.models.map((m) => m.trim()).filter(Boolean)))
                if (dedupedModels.length > 0) {
                  const allowedSet = new Set(dedupedModels)
                  const keptStatus: NonNullable<typeof prov.model_status> = {}
                  if (prov.model_status) {
                    Object.entries(prov.model_status).forEach(([m, st]) => {
                      if (allowedSet.has(m)) keptStatus[m] = st
                    })
                  }
                  const fetchedAt = fetched.fetched_at && fetched.fetched_at > 0 ? fetched.fetched_at : undefined
                  await api
                    .saveProviderModelsStatus({
                      provider: prov.name,
                      models: dedupedModels,
                      model_status: keptStatus,
                      ...(fetchedAt ? { models_fetched_at: fetchedAt } : {}),
                    })
                    .catch(() => null)
                  hasModels = true
                }
              }
            }
            if (hasModels) {
              await api.testProvider(prov.name).catch(() => null)
            }
          } finally {
            autoVerifyingSetRef.current.delete(prov.name.toLowerCase())
            setAutoVerifyingIds(Array.from(autoVerifyingSetRef.current))
            setCloudRefreshNonce((n) => n + 1)
          }
        }
      }
      await Promise.all(
        Array.from({ length: Math.min(CONCURRENCY, candidates.length) }, () => runWorker())
      )
      await loadGlobalData()
      setCloudRefreshNonce((n) => n + 1)
    } catch {
      // ignore non-fatal probe errors after import
    }
  }, [loadGlobalData])

  const navigateToTab = useCallback((tab: string, extra?: any) => {
    if (tab === 'playground') {
      setPlaygroundProvider(extra?.provider || '')
      setPlaygroundModel(extra?.model || '')
      setPlaygroundApiTab(extra?.apiTab || '')
      setPlaygroundAudioSubMode(extra?.audioSubMode || '')
    }
    if (tab === 'agents' && extra?.subTab === 'mcp') {
      setCurrentTab('mcp')
      return
    }
    if (extra?.selectedId) {
      setSelectedProviderId(extra.selectedId)
    }
    if (tab === 'providers' && extra?.action === 'add') {
      setProviderOpenAddNonce((n) => n + 1)
    }
    if (tab === 'providers' && extra?.action === 'edit') {
      setProviderOpenEditNonce((n) => n + 1)
    }
    if (tab === 'logs') {
      setLogsProviderId(extra?.provider || 'all')
    }
    if (tab === 'settings' && extra?.section) {
      setSettingsSection(extra.section)
    }
    setCurrentTab(tab as TabType)
  }, [])

  return (
    <div className="flex h-screen bg-canvas text-label-slate-800 antialiased overflow-hidden font-sans">
      <SetupTour currentTab={currentTab} onBackToOverview={() => setCurrentTab('overview')} />
      <AgentSyncNotice
        onOpenAgents={() => setCurrentTab('agents')}
        onNotify={showToast}
      />
      {toastMsg && createPortal(
        <div role={toastMsg.type === 'error' ? 'alert' : 'status'}
          className={`fixed top-4 left-1/2 -translate-x-1/2 z-[9999] max-w-lg w-auto pointer-events-none flex items-center gap-2 px-4 py-2.5 rounded-xl shadow-lg border text-xs font-semibold backdrop-blur-md animate-in fade-in slide-in-from-top-2 duration-200 ${
            toastMsg.type === 'error'
              ? 'bg-rose-50/95 border-rose-200 text-label-rose-800'
              : toastMsg.type === 'info'
              ? 'bg-amber-50/95 border-amber-200 text-label-amber-800'
              : 'bg-emerald-50/95 border-emerald-200 text-label-emerald-800'
          }`}
        >
          {toastMsg.type === 'error' ? (
            <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
          ) : toastMsg.type === 'info' ? (
            <Info className="w-4 h-4 text-label-amber-600 shrink-0" />
          ) : (
            <Check className="w-4 h-4 text-label-emerald-600 shrink-0" />
          )}
          <span>{toastMsg.text}</span>
        </div>,
        Array.from(document.querySelectorAll('dialog[open]')).pop() || document.body
      )}

      <DeepLinkModal
        key={pendingDeepLink?.id}
        pending={pendingDeepLink}
        onConfirm={async (apiKey, accountId) => {
          try {
            const res = await api.confirmDeepLink(pendingDeepLink!.id, apiKey, accountId)
            setPendingDeepLink(null)
            await loadGlobalData()
            setCloudRefreshNonce((n) => n + 1)
            showToast(t('cloud.deeplink_imported', { name: res.name }), 'success')
            setCurrentTab('providers')
            void autoVerifyImportedProviders(res.name ? [res.name] : undefined)
          } catch (err: any) {
            showToast(err.message || t('cloud.deeplink_failed'), 'error')
          }
        }}
        onDismiss={async () => {
          await api.dismissDeepLink().catch(() => {})
          setPendingDeepLink(null)
        }}
      />

      <CloudImportModal
        open={cloudImportModal.open}
        mode={cloudImportModal.mode}
        initialUpgrade={Boolean(cloudImportModal.upgrade)}
        initialUpgradeSurface={cloudImportModal.upgradeSurface}
        session={cloudSession}
        onClose={() =>
          setCloudImportModal((prev) => ({
            ...prev,
            open: false,
            upgrade: false,
            upgradeSurface: undefined,
          }))
        }
        onSessionChanged={loadGlobalData}
        onLoginStarted={handleCloudLoginStarted}
        onHintSnapshotUpdated={bumpCloudHint}
        onHintDismissed={handleDismissCloudHint}
        onNotify={showToast}
        onImported={async (msg, shouldAutoVerify) => {
          await loadGlobalData()
          setCloudRefreshNonce((n) => n + 1)
          showToast(msg, 'success')
          if (shouldAutoVerify !== false) {
            void autoVerifyImportedProviders()
          }
        }}
      />

      <Sidebar
        currentTab={currentTab}
        onSelectTab={(tab) => {
          if (tab === 'logs') {
            setLogsProviderId('all')
          }
          if (tab === 'playground') {
            setPlaygroundModel('')
            setPlaygroundProvider('')
            setPlaygroundApiTab('')
            setPlaygroundAudioSubMode('')
          }
          setCurrentTab(tab)
        }}
        status={gatewayPaused ? 'degraded' : 'online'}
        paused={gatewayPaused}
        version={appVersion}
        updateAvailable={Boolean(updateInfo?.update_available)}
        latestVersion={updateInfo?.latest_version}
        cloudSession={cloudSession}
        cloudHintCue={cloudHintCue}
        onDismissCloudHint={() => handleDismissCloudHint()}
        onCloudChanged={async () => {
          await loadGlobalData()
          setCloudRefreshNonce((n) => n + 1)
        }}
        onOpenAccountSettings={() => {
          setSettingsSection('cloud')
          setCurrentTab('settings')
        }}
        onOpenCloudImport={(mode) => openCloudImport(mode)}
        onOpenAbout={() => {
          setSettingsSection('about')
          setCurrentTab('settings')
        }}
        onNotify={showToast}
      />

      <main className="flex-1 overflow-y-auto p-4 md:p-5 min-w-0 bg-canvas">
        <div className="w-full">
          {currentTab === 'overview' && (
            <OverviewPage
              onStatusChange={(paused) => setGatewayPaused(paused)}
              cloudSession={cloudSession}
              onOpenCloudImport={(mode, options) => openCloudImport(mode, options)}
              updateInfo={updateInfo}
              onOpenAbout={() => {
                setSettingsSection('about')
                setCurrentTab('settings')
              }}
              cloudRefreshNonce={cloudRefreshNonce}
              onNavigateTab={navigateToTab}
            />
          )}
          {currentTab === 'providers' && (
            <ProvidersPage
              initialSelectedId={selectedProviderId}
              onInitialSelectionConsumed={handleInitialSelectionConsumed}
              openAddNonce={providerOpenAddNonce}
              onAddNonceConsumed={() => setProviderOpenAddNonce(0)}
              openEditNonce={providerOpenEditNonce}
              onEditNonceConsumed={() => setProviderOpenEditNonce(0)}
              cloudRefreshNonce={cloudRefreshNonce}
              cloudScopeKey={currentCloudScopeKey}
              cloudSession={cloudSession}
              autoVerifyingIds={autoVerifyingIds}
              onConfigSaved={loadGlobalData}
              onOpenCloudImport={(mode, options) => openCloudImport(mode, options)}
              cloudHintCue={cloudHintCue}
              onDismissCloudHint={() => handleDismissCloudHint()}
              onNotify={showToast}
              onNavigateTab={(tab, extra) => {
                if (extra?.provider) {
                  // Leaving Providers for logs/playground must not write the
                  // one-shot selection intent, or returning via the sidebar
                  // would reopen this provider's drawer.
                  if (tab === 'logs') {
                    setLogsProviderId(extra.provider)
                  }
                  if (tab === 'playground') {
                    setPlaygroundProvider(extra.provider)
                    setPlaygroundModel(extra.model || '')
                    setPlaygroundApiTab(extra.apiTab || '')
                    setPlaygroundAudioSubMode(extra.audioSubMode || '')
                  }
                }
                setCurrentTab(tab as TabType)
              }}
            />
          )}
          {currentTab === 'models' && (
            <ModelsPage
              defaultModel={defaultModel}
              refreshNonce={cloudRefreshNonce}
              onSetDefaultModel={handleSetDefaultModel}
              onNavigateToPlayground={(modelId) => {
                setPlaygroundProvider('')
                setPlaygroundModel(modelId)
                setPlaygroundApiTab('')
                setPlaygroundAudioSubMode('')
                setCurrentTab('playground')
              }}
              onNavigateToProvider={(providerId) => {
                setSelectedProviderId(providerId)
                setCurrentTab('providers')
              }}
              onNavigateTab={navigateToTab}
            />
          )}
          {currentTab === 'routes' && (
            <RoutesPage
              onConfigSaved={loadGlobalData}
              refreshNonce={cloudRefreshNonce}
              cloudSession={cloudSession}
              onOpenCloudImport={(mode, options) => openCloudImport(mode, options)}
              onNotify={showToast}
              onNavigateToProviders={() => setCurrentTab('providers')}
              onNavigateToPlayground={(modelId, apiTab, audioSubMode) => {
                setPlaygroundProvider('')
                setPlaygroundModel(modelId)
                setPlaygroundApiTab(apiTab || '')
                setPlaygroundAudioSubMode(audioSubMode || '')
                setCurrentTab('playground')
              }}
            />
          )}
          {currentTab === 'agents' && (
            <AgentsPage
              onNavigateTab={navigateToTab}
              onOpenCloudImport={(mode) => openCloudImport(mode)}
              refreshNonce={cloudRefreshNonce}
              onAgentStateChanged={loadGlobalData}
            />
          )}
          {currentTab === 'mcp' && (
            <div className="space-y-4 pb-8">
              <div className="flex flex-col sm:flex-row sm:items-end justify-between gap-3">
                <div>
                  <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">
                    {t('nav.mcp')}
                  </h2>
                  <p className="text-xs text-label-slate-500 mt-0.5">
                    {t('mcplib.page_subtitle')}
                  </p>
                </div>
              </div>
              <McpLibraryPanel
                onNotify={showToast}
                onOpenPlaygroundMCP={() => navigateToTab('playground', { apiTab: 'mcp' })}
                onOpenProviders={() => navigateToTab('providers', { action: 'add' })}
              />
            </div>
          )}
          {currentTab === 'skills' && (
            <div className="space-y-4 pb-8">
              <div>
                <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('nav.skills')}</h2>
                <p className="text-xs text-label-slate-500 mt-0.5">{t('skills.page_subtitle')}</p>
              </div>
              <SkillsPanel onNotify={showToast} />
            </div>
          )}
          {currentTab === 'logs' && <LogsPage initialProvider={logsProviderId} />}
          {currentTab === 'playground' && (
            <PlaygroundPage
              initialModel={playgroundModel}
              initialProvider={playgroundProvider}
              initialApiTab={playgroundApiTab || undefined}
              initialAudioSubMode={playgroundAudioSubMode || undefined}
              refreshNonce={cloudRefreshNonce}
              onNavigateTab={navigateToTab}
              onOpenCloudImport={(mode) => openCloudImport(mode)}
              onConfigChanged={loadGlobalData}
              onInitialModelConsumed={() => {
                setPlaygroundModel('')
                setPlaygroundProvider('')
                setPlaygroundApiTab('')
                setPlaygroundAudioSubMode('')
              }}
            />
          )}
          {currentTab === 'settings' && (
            <SettingsPage
              onConfigSaved={loadGlobalData}
              initialSection={settingsSection}
              onInitialSectionConsumed={() => setSettingsSection('')}
              cloudSession={cloudSession}
              onCloudChanged={async () => {
                await loadGlobalData()
                setCloudRefreshNonce((n) => n + 1)
              }}
              onCloudHintUpdated={bumpCloudHint}
              onOpenCloudImport={(mode, options) => openCloudImport(mode, options)}
              updateInfo={updateInfo}
              onUpdateChecked={setUpdateInfo}
              onNotify={showToast}
            />
          )}
        </div>
      </main>
    </div>
  )
}

export default App
