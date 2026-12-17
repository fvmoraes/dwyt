import type { ToolState } from './types'

export function logColor(msg: string) {
  if (/not installed|não instalado|offline/.test(msg)) return 'var(--peach)'
  if (/error|erro/.test(msg)) return 'var(--red)'
  return 'var(--green)'
}

// fmtKnown renders a counter that distinguishes "not measured" from a real
// zero: null/undefined -> "—", a computed 0 -> "0". Global-scope fallbacks are
// never fed through this helper; callers gate them before formatting.
export function fmtKnown(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n)) return '-'
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(1) + 'M'
  if (n >= 1_000) return (n / 1_000).toFixed(0) + 'K'
  return String(n)
}

const KNOWN_SOURCE = new Set(['observed', 'estimated'])

// metricText is the single honesty gate for counter rendering. A metric the
// backend could not source renders "-", an estimate gets the "~" prefix, and
// an observed zero renders as a real "0".
export function metricText(
  value: number | null | undefined,
  source: string | undefined,
  format: (n: number) => string = fmtKnown,
): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '-'
  if (!source || !KNOWN_SOURCE.has(source)) return '-'
  return (source === 'estimated' ? '~' : '') + format(value)
}

export function isKnownSource(source: string | undefined): boolean {
  return !!source && KNOWN_SOURCE.has(source)
}

// pctText renders a ratio only when both sides are real; a missing denominator
// can never become 0%.
export function pctText(saved: number | null | undefined, without: number | null | undefined): string {
  if (saved === null || saved === undefined || !without || without <= 0 || saved < 0) return '-'
  return `${Math.round((saved / without) * 100)}%`
}

// mcpActivityLabel maps the honest, server-reported mcp_activity value to a
// display string. DWYT only observes traffic where it sits in the path; an
// absent or "unknown" value is rendered as "not observable", never as a
// fabricated offline/idle claim (Cross-Platform §15).
export function mcpActivityLabel(activity: string | undefined, t: Record<string, string>): string {
  switch (activity) {
    case 'active':
      return t.mcpActive
    case 'active_recently':
      return t.mcpActiveRecently
    case 'configured':
      return t.mcpConfiguredActivity
    case 'inactive':
      return t.inactive
    case 'error_observed':
      return t.stateError
    default:
      return t.mcpNotObservable
  }
}

// componentStateLabel keeps all status-v2 vocabulary in the language
// dictionaries while allowing the presenter to remain a pure renderer.
export function componentStateLabel(value: string | undefined, t: Record<string, string>): string {
  const labels: Record<string, string | undefined> = {
    not_installed: t.stateNotInstalled,
    installed: t.stateInstalled,
    version_unknown: t.stateVersionUnknown,
    incompatible: t.stateIncompatible,
    not_configured: t.stateNotConfigured,
    configured: t.stateConfigured,
    partial: t.statePartial,
    configuration_error: t.stateConfigurationError,
    stopped: t.stateStopped,
    starting: t.cardStarting,
    healthy: t.stateHealthy,
    degraded: t.degraded,
    unhealthy: t.stateUnhealthy,
    restarting: t.stateRestarting,
    failed: t.failed,
    disabled: t.stateDisabled,
    unknown: t.unknownState,
    available: t.stateAvailable,
    index_required: t.stateIndexRequired,
    indexing: t.indexing,
    ready: t.stateReady,
    stale: t.stateStale,
    error: t.stateError,
  }
  if (!value) return t.unknownState
  return labels[value] || value.replaceAll('_', ' ')
}

// hasStatusTime accepts only real RFC3339-like values. It also protects mixed
// dashboard/server versions where an older backend could still serialize the
// zero Go time as year one.
export function hasStatusTime(value: string | undefined): value is string {
  if (!value || value.startsWith('0001-01-01')) return false
  return !Number.isNaN(new Date(value).getTime())
}

export function formatStatusTime(value: string | undefined): string {
  if (!hasStatusTime(value)) return '—'
  return new Date(value).toLocaleString()
}

// getDotClass maps the ToolState vocabulary onto the status-dot color classes.
export function getDotClass(state: ToolState): string {
  if (state === 'not_installed' || state === 'failed') return 'error'
  if (state === 'inactive' || state === 'starting' || state === 'degraded') return 'warn'
  if (state === 'unknown') return 'offline'
  return 'online'
}
