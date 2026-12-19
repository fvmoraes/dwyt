import { useState } from 'react'
import { type BadgeText, type ToolState } from '../types'
import { CardHeader, CardPeek, Metric, Row, Hr, Strip } from './CardParts'
import { metricText, fmtKnown, isKnownSource } from '../utils'
import Button from './Button'
import * as api from '../api'
import type { SessionSummary } from '../api'

interface Props {
  t: Record<string, string>
  badge: (s: ToolState) => BadgeText
  projectPath?: string
  session: SessionSummary | null
  onResetStats?: () => void
}

// The current-session card: what this sitting saved and how the observed LLM
// conversation flowed. Honesty rules are the dashboard's own: a figure the
// backend could not measure renders as "-", never as 0. Usage numbers are
// observed only (providers report them); savings come from the activity ledger.
export default function CardSession({ t, badge, session, projectPath, onResetStats }: Props) {
  const state: ToolState = session?.available ? 'active' : 'inactive'
  const b = badge(state)
  const savings = session?.savings
  const llm = session?.llm
  const saved = metricText(savings?.tokens_saved, savings?.provenance?.tokens_saved)
  const [resetError, setResetError] = useState('')

  // Estimated throughput: this session's measured baseline (what the work
  // would have cost without DWYT) spread over the session duration — labelled
  // "(est.)" so it is never mistaken for an observation.
  const estTps =
    session?.available && savings?.provenance?.without_dwyt_tokens !== 'unsupported' && session.session && session.session.duration_secs > 0 && (savings?.without_dwyt_tokens ?? 0) > 0
      ? savings!.without_dwyt_tokens! / session.session.duration_secs
      : null

  return (
    <details className="card">
      <summary>
        <CardHeader icon="◔" label={t.sessionTitle} color="var(--lavender)" state={state} badgeText={b} />
        <CardPeek value={saved} label={t.sessionSaved} side={session?.session ? fmtDuration(session.session.duration_secs) : undefined} />
      </summary>
      <div className="card-body">
        {!session?.available ? (
          <Strip kind="info">{session?.reason || t.sessionNone}</Strip>
        ) : (
          <>
            <div className="metrics-3">
              <Metric label={t.sessionSaved} value={saved} color="var(--yellow)" />
              <Metric label={t.sessionMcpCalls} value={fmtKnown(session.mcp?.calls)} />
              <Metric
                label={t.sessionTps}
                value={
                  llm?.tokens_per_sec != null
                    ? metricNumber(llm.tokens_per_sec, llm.provenance?.tokens_per_sec, 1)
                    : estTps
                      ? `~${estTps.toFixed(1)} (est.)`
                      : '-'
                }
              />
            </div>
            <Hr />
            <Row label={t.sessionStarted} value={session.session ? fmtWhen(session.session.started_at) : '-'} />
            <Row label={t.sessionDuration} value={session.session ? fmtDuration(session.session.duration_secs) : '-'} />
            <Row
              label={t.sessionRequests}
              value={llm?.available ? `${llm.observed_requests}/${llm.requests}` : '-'}
              title={t.sessionObservedHint}
            />
            {llm?.available && llm.models.length > 0 && (
              <>
                <Hr />
                <div className="block-title">{t.sessionModels}</div>
                {llm.models.map(m => (
                  <Row
                    key={`${m.model}|${m.variant || ''}|${m.effort || ''}`}
                    label={`${m.model || 'unknown'}${m.variant ? ` · ${m.variant}` : ''}${m.effort ? ` · ${m.effort}` : ''}`}
                    value={
                      [
                        metricNumber(m.tokens_total, m.provenance?.tokens_total),
                        m.share_pct > 0 && isKnown(m.provenance?.share_pct) ? `${m.share_pct.toFixed(0)}%` : null,
                        m.tokens_per_sec > 0 && isKnown(m.provenance?.tokens_per_sec) ? `${m.tokens_per_sec.toFixed(1)} t/s` : null,
                      ].filter(Boolean).join(' · ') || '-'
                    }
                  />
                ))}
              </>
            )}
            {session.previous_sessions && session.previous_sessions.length > 0 && (
              <>
                <Hr />
                <div className="block-title">{t.sessionPrevious}</div>
                {session.previous_sessions.slice(0, 4).map(s => (
                  <Row
                    key={s.started_at}
                    label={`${fmtWhen(s.started_at)} · ${fmtDuration(s.duration_secs)}`}
                    value={metricText(s.tokens_saved, s.provenance?.tokens_saved)}
                    valueColor={s.tokens_saved > 0 ? 'var(--yellow)' : undefined}
                  />
                ))}
              </>
            )}
          </>
        )}
        {resetError && (
          <div style={{ marginTop: 8 }}>
            <Strip kind="error">{resetError}</Strip>
          </div>
        )}
        {projectPath && onResetStats && (
          <div style={{ marginTop: 10, display: 'flex', alignItems: 'center', gap: 8 }} data-testid="stats-reset-section">
            <Button
              variant="danger"
              size="xs"
              label={t.statsReset}
              title={t.statsResetScope}
              data-testid="stats-reset-button"
              onClick={async () => {
                if (!window.confirm(t.statsResetConfirm)) return
                try {
                  await api.resetStats(projectPath)
                  setResetError('')
                  onResetStats()
                } catch (e) {
                  setResetError(e instanceof Error ? e.message : String(e))
                }
              }}
            />
            <span className="filter-label">{t.statsResetScope}</span>
          </div>
        )}
      </div>
    </details>
  )
}

function isKnown(source?: string): boolean {
  return isKnownSource(source)
}

function metricNumber(value: number | null | undefined, source: string | undefined, precision?: number): string {
  if (value == null || !isKnown(source)) return '-'
  const body = precision !== undefined ? value.toFixed(precision) : fmtKnown(value)
  return (source === 'estimated' ? '~' : '') + body
}

function fmtDuration(secs: number | undefined): string {
  if (secs === undefined || secs < 0) return '-'
  if (secs < 60) return `${secs}s`
  if (secs < 3600) return `${Math.floor(secs / 60)}m`
  const h = Math.floor(secs / 3600)
  const m = Math.floor((secs % 3600) / 60)
  return m > 0 ? `${h}h ${m}m` : `${h}h`
}

function fmtWhen(iso: string): string {
  const then = new Date(iso).getTime()
  if (Number.isNaN(then)) return '-'
  const seconds = Math.max(0, Math.floor((Date.now() - then) / 1000))
  if (seconds < 60) return `${seconds}s`
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h`
  return `${Math.floor(seconds / 86400)}d`
}
