/**
 * Formats a latency/duration in milliseconds consistently across the dashboard.
 * Returns `<1 ms` for sub-millisecond durations (`0 <= ms < 1`), `<n> ms` below
 * 1 second, and `<n.n>s` at or above 1 second.
 */
export function formatLatencyMs(ms?: number | null, emptyLabel = '—'): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) {
    return emptyLabel
  }
  if (ms < 1) {
    return '<1 ms'
  }
  if (ms < 1000) {
    return `${Math.round(ms)} ms`
  }
  return `${(ms / 1000).toFixed(1)}s`
}

/**
 * Formats an elapsed client-side duration in milliseconds (e.g. Playground).
 */
export function formatElapsedMs(ms?: number | null, emptyLabel = '—'): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) {
    return emptyLabel
  }
  if (ms < 1) {
    return '<1 ms'
  }
  if (ms < 1000) {
    return `${Math.round(ms)} ms`
  }
  return `${(ms / 1000).toFixed(2)}s`
}
