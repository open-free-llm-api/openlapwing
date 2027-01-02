import type {
  CloudAccountState,
  CloudCatalogSyncMeta,
  CloudResourcePreview,
  CloudSession,
} from '../api'

export const CLOUD_HINT_CHECK_INTERVAL_MS = 24 * 60 * 60 * 1000 // 24 hours
export const CLOUD_HINT_DISMISS_COOLDOWN_MS = 7 * 24 * 60 * 60 * 1000 // 7 days
export const CLOUD_HINT_RETRY_BACKOFF_MS = 10 * 60 * 1000 // 10 minutes on transient failure
export const CLOUD_HINT_MAX_RETRIES_PER_DAY = 3 // max retries per UTC day after initial failure (4 attempts total)

const CHECK_TS_PREFIX = 'lapwing_cloud_check_ts:'
const HINT_STATE_PREFIX = 'lapwing_cloud_hint_state:'
const HINT_DISMISSED_PREFIX = 'lapwing_cloud_hint_dismissed:'
const RETRY_STATE_PREFIX = 'lapwing_cloud_retry:'

export type CloudHintReason = 'vault_limit' | 'catalog_update'

export interface CloudHintState {
  hasCatalogChanges: boolean
  addedModelsCount: number
  deprecatedModelsCount: number
  catalogVersion: string
  vaultImportedCount: number
  vaultFreeLimit: number
  vaultLockedCount: number
  hasServerVaultState?: boolean
  updatedAt: number
}

export interface CloudHintDismissEntry {
  fingerprint: string
  untilMs: number
}

export type CloudHintDismissedMap = Partial<Record<CloudHintReason, CloudHintDismissEntry>>

export interface CloudHintCue {
  reason: CloudHintReason
  fingerprint: string
  addedModelsCount: number
  deprecatedModelsCount: number
  vaultImportedCount: number
  vaultFreeLimit: number
  vaultLockedCount: number
  localVaultCount: number
  usedVaultCount: number
}

export interface CloudAccountResponse {
  session: CloudSession
  account_state: CloudAccountState
}

export interface CloudHintRetryState {
  day: string
  failures: number
  retryAfterMs?: number
}

const cloudAccountInFlight = new Map<string, Promise<CloudAccountResponse>>()
const cloudAccountRetryFallback = new Map<string, CloudHintRetryState>()

const CLOUD_HINT_MAX_DAILY_ATTEMPTS = 1 + CLOUD_HINT_MAX_RETRIES_PER_DAY

function getUtcDayKey(nowMs: number): string {
  return new Date(nowMs).toISOString().slice(0, 10)
}

function normalizeRetryState(raw: unknown, todayUtc: string): CloudHintRetryState | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const obj = raw as Record<string, unknown>
  if (typeof obj.day !== 'string' || obj.day !== todayUtc) return null
  const failures =
    typeof obj.failures === 'number' && Number.isFinite(obj.failures) && obj.failures > 0
      ? Math.floor(obj.failures)
      : 0
  const retryAfterMs =
    typeof obj.retryAfterMs === 'number' && Number.isFinite(obj.retryAfterMs) && obj.retryAfterMs > 0
      ? obj.retryAfterMs
      : undefined
  return retryAfterMs !== undefined ? { day: obj.day, failures, retryAfterMs } : { day: obj.day, failures }
}

export function readCloudHintRetryState(
  userId?: string,
  nowMs = Date.now()
): CloudHintRetryState | null {
  const actor = (userId || '').trim()
  if (!actor) return null
  const todayUtc = getUtcDayKey(nowMs)
  const fallback = normalizeRetryState(cloudAccountRetryFallback.get(actor), todayUtc)
  let stored: CloudHintRetryState | null = null
  try {
    const raw = localStorage.getItem(RETRY_STATE_PREFIX + actor)
    if (raw) {
      stored = normalizeRetryState(JSON.parse(raw), todayUtc)
    }
  } catch {
    return fallback
  }
  if (!stored) return fallback
  if (!fallback) return stored
  const failures = Math.max(stored.failures, fallback.failures)
  const retryAfterMs =
    stored.retryAfterMs !== undefined && fallback.retryAfterMs !== undefined
      ? Math.max(stored.retryAfterMs, fallback.retryAfterMs)
      : fallback.retryAfterMs ?? stored.retryAfterMs
  return retryAfterMs !== undefined
    ? { day: todayUtc, failures, retryAfterMs }
    : { day: todayUtc, failures }
}

function writeCloudHintRetryState(userId: string, state: CloudHintRetryState): void {
  const actor = userId.trim()
  if (!actor) return
  try {
    localStorage.setItem(RETRY_STATE_PREFIX + actor, JSON.stringify(state))
    cloudAccountRetryFallback.delete(actor)
  } catch {
    cloudAccountRetryFallback.set(actor, state)
  }
}

function clearCloudHintRetryState(userId: string): void {
  const actor = userId.trim()
  if (!actor) return
  cloudAccountRetryFallback.delete(actor)
  try {
    localStorage.removeItem(RETRY_STATE_PREFIX + actor)
  } catch {
    // ignore storage errors
  }
}

export function getCloudHintActor(session?: CloudSession | null): string {
  return (session?.user_id || session?.email || '').trim()
}

export function buildVaultHintFingerprint(
  vaultLockedCount: number,
  usedVaultCount: number
): string {
  const locked = Math.max(0, vaultLockedCount)
  const used = Math.max(0, usedVaultCount)
  return `locked:${locked}:used:${used}`
}

export function buildCatalogHintFingerprint(
  remoteCatalogVersion: string,
  addedModelsCount: number,
  deprecatedModelsCount: number
): string {
  const ver = (remoteCatalogVersion || '').trim()
  const added = Math.max(0, addedModelsCount)
  const deprecated = Math.max(0, deprecatedModelsCount)
  return `${ver}|+${added}|-${deprecated}`
}

export function readCloudHintState(userId?: string): CloudHintState | null {
  const actor = (userId || '').trim()
  if (!actor) return null
  try {
    const raw = localStorage.getItem(HINT_STATE_PREFIX + actor)
    if (!raw) return null
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null
    return {
      hasCatalogChanges: Boolean(parsed.hasCatalogChanges),
      addedModelsCount:
        typeof parsed.addedModelsCount === 'number' && parsed.addedModelsCount > 0
          ? parsed.addedModelsCount
          : 0,
      deprecatedModelsCount:
        typeof parsed.deprecatedModelsCount === 'number' && parsed.deprecatedModelsCount > 0
          ? parsed.deprecatedModelsCount
          : 0,
      catalogVersion: typeof parsed.catalogVersion === 'string' ? parsed.catalogVersion : '',
      vaultImportedCount:
        typeof parsed.vaultImportedCount === 'number' && parsed.vaultImportedCount > 0
          ? parsed.vaultImportedCount
          : 0,
      vaultFreeLimit:
        typeof parsed.vaultFreeLimit === 'number' && parsed.vaultFreeLimit > 0
          ? parsed.vaultFreeLimit
          : 5,
      vaultLockedCount:
        typeof parsed.vaultLockedCount === 'number' && parsed.vaultLockedCount > 0
          ? parsed.vaultLockedCount
          : 0,
      hasServerVaultState: Boolean(parsed.hasServerVaultState),
      updatedAt: typeof parsed.updatedAt === 'number' ? parsed.updatedAt : 0,
    }
  } catch {
    return null
  }
}

export function saveCloudHintState(
  userId: string | undefined,
  patch: Partial<CloudHintState>
): CloudHintState | null {
  const actor = (userId || '').trim()
  if (!actor) return null
  const prev = readCloudHintState(actor)
  const next: CloudHintState = {
    hasCatalogChanges: patch.hasCatalogChanges ?? prev?.hasCatalogChanges ?? false,
    addedModelsCount: patch.addedModelsCount ?? prev?.addedModelsCount ?? 0,
    deprecatedModelsCount: patch.deprecatedModelsCount ?? prev?.deprecatedModelsCount ?? 0,
    catalogVersion: patch.catalogVersion ?? prev?.catalogVersion ?? '',
    vaultImportedCount: patch.vaultImportedCount ?? prev?.vaultImportedCount ?? 0,
    vaultFreeLimit:
      typeof patch.vaultFreeLimit === 'number' && patch.vaultFreeLimit > 0
        ? patch.vaultFreeLimit
        : prev?.vaultFreeLimit ?? 5,
    vaultLockedCount: patch.vaultLockedCount ?? prev?.vaultLockedCount ?? 0,
    hasServerVaultState: patch.hasServerVaultState ?? prev?.hasServerVaultState ?? false,
    updatedAt: patch.updatedAt ?? Date.now(),
  }
  try {
    localStorage.setItem(HINT_STATE_PREFIX + actor, JSON.stringify(next))
  } catch {
    // ignore storage errors
  }
  return next
}

function buildCatalogMetaPatch(meta: CloudCatalogSyncMeta): Partial<CloudHintState> {
  const patch: Partial<CloudHintState> = {
    updatedAt: Date.now(),
  }
  if (typeof meta.has_catalog_changes === 'boolean') {
    patch.hasCatalogChanges = meta.has_catalog_changes
    patch.addedModelsCount = meta.added_models_count ?? 0
    patch.deprecatedModelsCount = meta.deprecated_models_count ?? 0
  } else {
    if (typeof meta.added_models_count === 'number') {
      patch.addedModelsCount = meta.added_models_count
    }
    if (typeof meta.deprecated_models_count === 'number') {
      patch.deprecatedModelsCount = meta.deprecated_models_count
    }
  }
  // Strictly use remote catalog_version; never fall back to local session.catalog_version.
  const remoteVersion = (meta.catalog_version || '').trim()
  if (remoteVersion) {
    patch.catalogVersion = remoteVersion
  }
  return patch
}

export function updateCloudHintFromCatalogMeta(
  userId: string | undefined,
  meta: CloudCatalogSyncMeta | null | undefined
): CloudHintState | null {
  const actor = (userId || '').trim()
  if (!actor || !meta) return null
  return saveCloudHintState(actor, buildCatalogMetaPatch(meta))
}

export function updateCloudHintFromAccount(
  userId: string | undefined,
  account: CloudAccountState | null | undefined
): CloudHintState | null {
  const actor = (userId || '').trim()
  if (!actor || !account) return null
  const prev = readCloudHintState(actor)
  const patch = buildCatalogMetaPatch(account)

  const limit =
    typeof account.vault_free_limit === 'number' && account.vault_free_limit > 0
      ? account.vault_free_limit
      : prev?.vaultFreeLimit ?? 5
  patch.vaultFreeLimit = limit

  const countFromField =
    typeof account.vault_imported_count === 'number' ? account.vault_imported_count : undefined
  const countFromIds = Array.isArray(account.vault_imported_ids)
    ? account.vault_imported_ids.length
    : undefined
  const importedCount =
    typeof countFromField === 'number' || typeof countFromIds === 'number'
      ? Math.max(countFromField ?? 0, countFromIds ?? 0)
      : typeof account.vault_free_limit === 'number' && account.vault_free_limit > 0
      ? 0
      : undefined
  if (typeof importedCount === 'number') {
    patch.vaultImportedCount = Math.max(0, importedCount)
    patch.hasServerVaultState = true
  }

  return saveCloudHintState(actor, patch)
}

export function updateCloudHintFromVaultPreview(
  userId: string | undefined,
  preview: CloudResourcePreview | null | undefined,
  account?: CloudAccountState | null
): CloudHintState | null {
  const actor = (userId || '').trim()
  if (!actor || !preview) return null
  const prev = readCloudHintState(actor)
  const limit = preview.vault_free_limit ?? account?.vault_free_limit ?? prev?.vaultFreeLimit ?? 5
  const boundSet = new Set(preview.vault_imported_ids || account?.vault_imported_ids || [])
  const remaining = Math.max(0, limit - boundSet.size)
  const unboundEligibleCount = (preview.providers || []).filter(
    (p) => p.diff_status !== 'custom' && !boundSet.has(p.id)
  ).length
  const lockedCount = Math.max(0, unboundEligibleCount - remaining)

  return saveCloudHintState(actor, {
    vaultFreeLimit: limit,
    vaultImportedCount: boundSet.size,
    vaultLockedCount: lockedCount,
    hasServerVaultState: true,
    updatedAt: Date.now(),
  })
}

export function shouldRunCloudHintCheck(userId: string | undefined, nowMs = Date.now()): boolean {
  const actor = (userId || '').trim()
  if (!actor) return false
  try {
    const raw = localStorage.getItem(CHECK_TS_PREFIX + actor)
    if (!raw) return true
    const lastTs = Number(raw)
    if (!Number.isFinite(lastTs) || lastTs <= 0) return true
    return nowMs - lastTs >= CLOUD_HINT_CHECK_INTERVAL_MS
  } catch {
    return false
  }
}

export function markCloudHintChecked(userId: string | undefined, nowMs = Date.now()): void {
  const actor = (userId || '').trim()
  if (!actor) return
  try {
    localStorage.setItem(CHECK_TS_PREFIX + actor, String(nowMs))
  } catch {
    // ignore storage errors
  }
}

/**
 * Deduplicates in-flight /api/cloud/account checks per actor (StrictMode safe),
 * stamps the 24h localStorage timestamp ONLY after resolving cleanly, and applies
 * a 10-minute retry backoff capped at 3 retries per UTC day (1 initial + 3 retries
 * = 4 attempts/day, persisted per actor in localStorage with in-memory fallback).
 */
export function runScheduledCloudHintAccountCheck(
  userId: string | undefined,
  fetcher: () => Promise<CloudAccountResponse>,
  nowMs = Date.now()
): Promise<CloudAccountResponse> | null {
  const actor = (userId || '').trim()
  if (!actor) return null

  const existing = cloudAccountInFlight.get(actor)
  if (existing) return existing

  const retryState = readCloudHintRetryState(actor, nowMs)
  if (retryState) {
    if (retryState.failures >= CLOUD_HINT_MAX_DAILY_ATTEMPTS) return null
    if (retryState.retryAfterMs !== undefined && nowMs < retryState.retryAfterMs) return null
  }
  if (!shouldRunCloudHintCheck(actor, nowMs)) return null

  const attemptDay = getUtcDayKey(nowMs)
  const promise = fetcher()
    .then((res) => {
      clearCloudHintRetryState(actor)
      markCloudHintChecked(actor, nowMs)
      if (res?.session?.logged_in && !res.session.is_pro) {
        updateCloudHintFromAccount(getCloudHintActor(res.session) || actor, res.account_state)
      }
      return res
    })
    .catch((err) => {
      const prev = readCloudHintRetryState(actor, nowMs)
      writeCloudHintRetryState(actor, {
        day: attemptDay,
        failures: (prev?.failures ?? 0) + 1,
        retryAfterMs: nowMs + CLOUD_HINT_RETRY_BACKOFF_MS,
      })
      throw err
    })
    .finally(() => {
      if (cloudAccountInFlight.get(actor) === promise) {
        cloudAccountInFlight.delete(actor)
      }
    })

  cloudAccountInFlight.set(actor, promise)
  return promise
}

export function readCloudHintDismissed(userId?: string): CloudHintDismissedMap | null {
  const actor = (userId || '').trim()
  if (!actor) return null
  try {
    const raw = localStorage.getItem(HINT_DISMISSED_PREFIX + actor)
    if (!raw) return null
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null

    // Backwards-compatible migration for legacy single-object dismissal format.
    if (
      (parsed.reason === 'vault_limit' || parsed.reason === 'catalog_update') &&
      typeof parsed.untilMs === 'number'
    ) {
      const reason = parsed.reason as CloudHintReason
      return {
        [reason]: {
          fingerprint: typeof parsed.fingerprint === 'string' ? parsed.fingerprint : '',
          untilMs: parsed.untilMs,
        },
      }
    }

    const out: CloudHintDismissedMap = {}
    for (const reason of ['vault_limit', 'catalog_update'] as const) {
      const entry = (parsed as Record<string, unknown>)[reason]
      if (entry && typeof entry === 'object' && !Array.isArray(entry)) {
        const obj = entry as Record<string, unknown>
        if (typeof obj.untilMs === 'number') {
          out[reason] = {
            fingerprint: typeof obj.fingerprint === 'string' ? obj.fingerprint : '',
            untilMs: obj.untilMs,
          }
        }
      }
    }
    return Object.keys(out).length > 0 ? out : null
  } catch {
    return null
  }
}

export function dismissCloudHint(
  userId: string | undefined,
  reason: CloudHintReason,
  fingerprint: string,
  nowMs = Date.now()
): void {
  const actor = (userId || '').trim()
  if (!actor) return
  const existing = readCloudHintDismissed(actor) || {}
  const next: CloudHintDismissedMap = {
    ...existing,
    [reason]: {
      fingerprint,
      untilMs: nowMs + CLOUD_HINT_DISMISS_COOLDOWN_MS,
    },
  }
  try {
    localStorage.setItem(HINT_DISMISSED_PREFIX + actor, JSON.stringify(next))
  } catch {
    // ignore storage errors
  }
}

export function clearCloudHintDismissed(userId?: string): boolean {
  const actor = (userId || '').trim()
  if (!actor) return false
  const hadStored = readCloudHintDismissed(actor) !== null
  try {
    localStorage.removeItem(HINT_DISMISSED_PREFIX + actor)
  } catch {
    // ignore storage errors
  }
  return hadStored
}

export function deriveCloudHintCue(params: {
  session: CloudSession | null | undefined
  state: CloudHintState | null
  dismissed: CloudHintDismissedMap | null
  localVaultCount: number
  nowMs?: number
}): CloudHintCue | null {
  const { session, state, dismissed, localVaultCount, nowMs = Date.now() } = params
  if (!session?.logged_in || session.is_pro) return null

  const vaultFreeLimit =
    state?.vaultFreeLimit && state.vaultFreeLimit > 0 ? state.vaultFreeLimit : 5
  const vaultImportedCount = state?.vaultImportedCount ?? 0
  const vaultLockedCount = state?.vaultLockedCount ?? 0
  const addedModelsCount = state?.addedModelsCount ?? 0
  const deprecatedModelsCount = state?.deprecatedModelsCount ?? 0
  const effectiveVaultUsed = state?.hasServerVaultState
    ? vaultImportedCount
    : Math.max(vaultImportedCount, localVaultCount)

  let candidate: CloudHintCue | null = null

  if (
    vaultLockedCount > 0 ||
    (vaultFreeLimit > 0 && effectiveVaultUsed >= vaultFreeLimit)
  ) {
    candidate = {
      reason: 'vault_limit',
      fingerprint: buildVaultHintFingerprint(vaultLockedCount, effectiveVaultUsed),
      addedModelsCount,
      deprecatedModelsCount,
      vaultImportedCount,
      vaultFreeLimit,
      vaultLockedCount,
      localVaultCount,
      usedVaultCount: effectiveVaultUsed,
    }
  } else if (
    Boolean(session.catalog_claimed) &&
    Boolean(state?.hasCatalogChanges) &&
    (addedModelsCount > 0 || deprecatedModelsCount > 0)
  ) {
    candidate = {
      reason: 'catalog_update',
      fingerprint: buildCatalogHintFingerprint(
        state?.catalogVersion || '',
        addedModelsCount,
        deprecatedModelsCount
      ),
      addedModelsCount,
      deprecatedModelsCount,
      vaultImportedCount,
      vaultFreeLimit,
      vaultLockedCount,
      localVaultCount,
      usedVaultCount: effectiveVaultUsed,
    }
  }

  if (!candidate) return null

  const entry = dismissed?.[candidate.reason]
  if (entry) {
    const cooldownActive = nowMs < entry.untilMs
    const sameFingerprint = entry.fingerprint === candidate.fingerprint
    if (cooldownActive || sameFingerprint) {
      return null
    }
  }

  return candidate
}
