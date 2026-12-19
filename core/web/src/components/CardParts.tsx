import { useEffect, useRef, type ReactNode } from 'react'
import { componentStateLabel, formatStatusTime, getDotClass, hasStatusTime, mcpActivityLabel } from '../utils'
import type { BadgeText, ComponentStatus, ToolState } from '../types'

/* ── Design-system primitives shared by every card ────────────────────────── */

export function CardHeader({ icon, label, color, state, badgeText, sub }: {
  icon: string
  label: string
  color: string
  state: ToolState
  badgeText: BadgeText
  sub?: string
}) {
  return (
    <>
      <div className="card-head">
        <span className="card-icon" aria-hidden="true">{icon}</span>
        <span className="card-title" style={{ color }}>{label}</span>
        <span className="card-status">
          <i aria-hidden="true" className={`dot ${getDotClass(state)}`} />
          {badgeText.text}
        </span>
        <span className="chevron" aria-hidden="true" />
      </div>
      {sub && <div className="card-sub">{sub}</div>}
    </>
  )
}

// Peek is the collapsed-card headline: one real metric + the operational side
// note. It lives inside <summary> and disappears once the card is open.
export function CardPeek({ value, label, side }: { value: string; label: string; side?: string }) {
  return (
    <div className="card-peek">
      <div>
        <div className="peek-value num">{value}</div>
        <div className="peek-label">{label}</div>
      </div>
      {side && <span className="peek-side">{side}</span>}
    </div>
  )
}

// Metric renders one labeled figure. `sub` carries real context only — callers
// pass undefined rather than an invented caption, and the design system shows
// nothing instead of fabricating text.
export function Metric({ label, value, color, sub, size, percent }: {
  label: string
  value: string
  color?: string
  sub?: string
  size?: 'sm'
  percent?: number | null
}) {
  return (
    <div className="metric">
      <div className="metric-label">{label}</div>
      <div className={`metric-value${size === 'sm' ? ' size-sm' : ''}`} style={color ? { color } : undefined}>{value}</div>
      {sub && <div className="metric-sub" title={sub}>{sub}</div>}
      <RatioMeter label={label} value={percent} color={color} />
    </div>
  )
}

export function RatioMeter({ label, value, color = 'var(--accent)' }: {
  label: string
  value?: number | null
  color?: string
}) {
  if (value == null || !Number.isFinite(value) || value < 0 || value > 100) return null
  return (
    <div className="track ratio-meter" role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={value}>
      <div className="track-fill" style={{ width: `${value}%`, background: color }} />
    </div>
  )
}

export function Row({ label, value, valueColor, title, mono = true }: {
  label: string
  value: string
  valueColor?: string
  title?: string
  mono?: boolean
}) {
  return (
    <div className="row">
      <span className="row-label">{label}</span>
      <span
        title={title}
        className={`row-value${mono ? ' mono' : ''}`}
        style={valueColor ? { color: valueColor } : undefined}
      >{value}</span>
    </div>
  )
}

export function Hr() {
  return <div className="hr" />
}

export function BlockTitle({ children }: { children: ReactNode }) {
  return <div className="block-title">{children}</div>
}

// Strip renders an honest inline state: a warning, an error, or an explicit
// "nothing here" note. Never decorative — callers pass real reasons.
export function Strip({ kind, children }: { kind: 'warn' | 'error' | 'info'; children: ReactNode }) {
  return <div className={`strip ${kind}`} role={kind === 'error' ? 'alert' : undefined}><span className="strip-text">{children}</span></div>
}

export function RepoRow({ projectName, projectPath, label }: {
  projectName: string
  projectPath?: string
  label: string
}) {
  const name = projectName || projectPath?.split(/[\\/]/).pop() || '—'
  return <Row label={label} value={name} title={projectPath} />
}

// HealthTiles presents the server-derived v2 component contract as diagnostic
// tiles. It never infers state in the browser: absent facts are omitted.
export function HealthTiles({ component, t }: { component?: ComponentStatus; t: Record<string, string> }) {
  if (!component) {
    return <Row label={t.runtimeState} value={t.unknownState} />
  }
  const tiles: Array<{ label: string; value: string; mono?: boolean; color?: string }> = [
    { label: t.installState, value: componentStateLabel(component.install_state, t) },
    { label: t.configState, value: componentStateLabel(component.config_state, t) },
    { label: t.runtimeState, value: componentStateLabel(component.runtime_state, t) },
    { label: t.capabilityState, value: componentStateLabel(component.capability_state, t) },
    { label: t.mcpActivity, value: mcpActivityLabel(component.mcp_activity, t) },
  ]
  if (component.pid) tiles.push({ label: t.processId, value: String(component.pid), mono: true })
  if (component.port) tiles.push({ label: t.effectivePort, value: String(component.port), mono: true })
  if (component.version) tiles.push({ label: t.version, value: component.version, mono: true })
  if (hasStatusTime(component.last_activity_at)) tiles.push({ label: t.lastActivity, value: formatStatusTime(component.last_activity_at), mono: true })
  if (hasStatusTime(component.last_health_at)) tiles.push({ label: t.lastHealth, value: formatStatusTime(component.last_health_at), mono: true })
  if (hasStatusTime(component.last_healthy_at)) tiles.push({ label: t.lastHealthy, value: formatStatusTime(component.last_healthy_at), mono: true })
  if (hasStatusTime(component.last_transition_at)) tiles.push({ label: t.lastTransition, value: formatStatusTime(component.last_transition_at), mono: true })
  if (component.attempt) tiles.push({ label: t.attempts, value: String(component.attempt), mono: true })
  return <div className="tiles">{tiles.map(tile => <Tile key={tile.label} {...tile} />)}</div>
}

export function Tile({ label, value, mono, color }: { label: string; value: string; mono?: boolean; color?: string }) {
  return (
    <div className="tile">
      <span className="tile-label">{label}</span>
      <span className={`tile-value${mono ? ' mono' : ''}`} style={color ? { color } : undefined} title={value}>{value}</span>
    </div>
  )
}

// TechDetails nests the raw operational facts (timestamps, PIDs, log paths)
// one level deeper, matching the progressive-disclosure reference.
export function TechDetails({ title, children }: { title: string; children: ReactNode }) {
  const detailsRef = useRef<HTMLDetailsElement>(null)

  useEffect(() => {
    const details = detailsRef.current
    const card = details?.parentElement?.closest('details')
    if (!details || !card) return

    // Reopen with the card, while still letting users collapse the subsection.
    const openWithCard = () => {
      details.open = card.open
    }
    openWithCard()
    card.addEventListener('toggle', openWithCard)
    return () => card.removeEventListener('toggle', openWithCard)
  }, [])

  return (
    <details className="tech-details" ref={detailsRef}>
      <summary className="tech-summary">
        {title}
        <span className="chevron" aria-hidden="true" />
      </summary>
      <div style={{ paddingTop: 8 }}>{children}</div>
    </details>
  )
}
