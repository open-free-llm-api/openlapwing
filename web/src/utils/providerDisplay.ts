export interface ProviderDisplayInput {
  name: string
  label?: string
  source?: string
}

export function formatProviderLabel(p: ProviderDisplayInput): string {
  const name = (p.name || '').trim()
  const label = (p.label || '').trim()
  if (!label) return name
  if (p.source === 'freellm_curated') return label
  if (name.toLowerCase().includes(label.toLowerCase())) return name
  return `${name} · ${label}`
}

/**
 * Builds a provider-ID -> canonical display name map using formatProviderLabel.
 * Keys remain exact provider IDs so consumers iterating Object.keys() only see canonical IDs.
 */
export function buildProviderDisplayMap(
  providers?: ReadonlyArray<ProviderDisplayInput> | null
): Record<string, string> {
  const map: Record<string, string> = {}
  if (!providers) return map
  for (const p of providers) {
    const name = (p.name || '').trim()
    if (!name) continue
    map[name] = formatProviderLabel(p)
  }
  return map
}

export function getProviderDisplayName(
  providerLabels: Record<string, string> | undefined,
  name?: string
): string {
  const trimmed = (name || '').trim()
  if (!trimmed) return ''
  if (!providerLabels) return trimmed
  if (Object.prototype.hasOwnProperty.call(providerLabels, trimmed)) {
    return providerLabels[trimmed] || trimmed
  }
  const lower = trimmed.toLowerCase()
  for (const [k, v] of Object.entries(providerLabels)) {
    if (k.toLowerCase() === lower) {
      return v || trimmed
    }
  }
  return trimmed
}

export function matchesProviderQuery(
  providerLabels: Record<string, string> | undefined,
  name: string,
  query: string
): boolean {
  const q = query.trim().toLowerCase()
  if (!q) return false
  if (name.toLowerCase().includes(q)) return true
  const display = getProviderDisplayName(providerLabels, name).toLowerCase()
  return display !== '' && display.includes(q)
}
