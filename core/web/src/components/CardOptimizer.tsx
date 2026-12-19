import { useState } from 'react'
import type { BadgeText, ToolState } from '../types'
import { CardHeader, CardPeek, Metric, Row, Hr, Strip, TechDetails } from './CardParts'
import { metricText, fmtKnown, isKnownSource } from '../utils'
import {
  type HousekeeperReport,
  type TelemetryPayload,
  type TelemetrySummary,
} from '../api'

interface Props {
  t: Record<string, string>
  badge: (s: ToolState) => BadgeText
  window: string
  projectPath?: string
  payload: TelemetryPayload | null
  onHousekeeper: (apply: boolean) => Promise<HousekeeperReport>
}

// The Optimizer card makes the savings claim inspectable, so it follows two
// rules:
//   - A ratio the backend could not measure renders as "-", never as 0%.
//   - Observed and estimated cost are separate rows.
export default function CardOptimizer({ t, badge, payload, onHousekeeper }: Props) {
  const [report, setReport] = useState<HousekeeperReport | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const summary = payload?.summary
  const brain = payload?.brain
  const keeper = payload?.housekeeper
  const raw = payload?.raw_store
  const capability = payload?.cache_capability

  const state: ToolState = payload?.available ? 'active' : 'inactive'
  const b = badge(state)
  const avoided = metricText(summary?.avoided_tokens, summary?.provenance?.avoided_tokens)
  const reduction = summary?.context_reduction_pct
  const reductionSource = summary?.provenance?.context_reduction_pct
  const cacheHit = summary?.cache_hit_pct
  const cacheSource = summary?.provenance?.cache_hit_pct

  const preview = async (apply: boolean) => {
    setBusy(true)
    setError('')
    try {
      setReport(await onHousekeeper(apply))
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const sessionsLabel =
    keeper?.sessions_retained !== undefined && keeper?.sessions_limit !== undefined
      ? `${keeper.sessions_retained} / ${keeper.sessions_limit}`
      : '-'

  return (
    <details className="card" open>
      <summary>
        <CardHeader icon="⚡" label={t.optimizerTitle} color="var(--yellow)" state={state} badgeText={b} />
        <CardPeek value={avoided} label={t.optimizerAvoidedTokens} side={capability?.state} />
      </summary>
      <div className="card-body">
        <div className="metrics-3">
          <Metric label={t.optimizerAvoidedTokens} value={avoided} color="var(--yellow)" />
          <Metric label={t.optimizerContextReduction} value={pct(reduction, reductionSource)} percent={isKnownSource(reductionSource) ? reduction : null} color="var(--mauve)" />
          <Metric label={t.optimizerCacheHit} value={pct(cacheHit, cacheSource)} percent={isKnownSource(cacheSource) ? cacheHit : null} color="var(--blue)" />
        </div>
        <Hr />
        <Row label={t.optimizerCacheControl} value={capability?.state ?? '-'} title={capability?.note || t.optimizerCacheControlHint} />
        <Row
          label={t.optimizerCostObserved}
          value={usd(summary?.observed_cost_usd, summary?.coverage.cost_reported_requests)}
          title={t.optimizerObservedHint}
        />
        <Row label={t.optimizerCostEstimated} value={estimatedCost(summary)} title={t.optimizerEstimatedHint} />
        <Row label={t.optimizerCostPerTask} value={usdOrDash(summary?.cost_per_completed_task)} />
        <Row label={t.optimizerCompletion} value={pct(summary?.completion_pct, summary?.provenance?.completion_pct)} />
        <Hr />
        <Row label={t.optimizerCanonicalNotes} value={fmtKnown(brain?.canonical_notes)} />
        <Row label={t.optimizerSessions} value={sessionsLabel} />
        <Row label={t.optimizerStaleNotes} value={fmtKnown(brain?.stale_notes)} />
        <Row label={t.optimizerExpiringSoon} value={fmtKnown(brain?.expiring_within_24h)} />
        <Row label={t.optimizerRawObjects} value={raw?.enabled ? `${fmtKnown(raw.objects)} (${fmtBytes(raw.bytes)})` : '-'} />
        <Row label={t.optimizerLastHousekeeping} value={keeper?.last_run ? fmtWhen(keeper.last_run) : t.optimizerNever} />

        {summary && summary.requests > 0 && summary.observed_requests < summary.requests && (
          <div style={{ marginTop: 8 }}>
            <Strip kind="info">
              {t.optimizerPartialCoverage
                .replace('{observed}', String(summary.observed_requests))
                .replace('{total}', String(summary.requests))}
            </Strip>
          </div>
        )}
        {payload && !payload.available && (
          <div style={{ marginTop: 8 }}><Strip kind="info">{payload.reason || t.optimizerUnavailable}</Strip></div>
        )}
        <Hr />
        <div className="actions">
          <button className="btn-xs" disabled={busy} onClick={() => preview(false)}>{t.optimizerPreviewCleanup}</button>
          <button className="btn-xs" disabled={busy} onClick={() => preview(true)}>{t.optimizerRunCleanup}</button>
        </div>
        {report && (
          <div className="result-text">
            <div>
              {report.dry_run ? t.optimizerDryRunPrefix : t.optimizerAppliedPrefix}{' '}
              {t.optimizerReportLine
                .replace('{sessions}', String(report.sessions_removed))
                .replace('{expired}', String(report.expired_removed))
                .replace('{stale}', String(report.stale_marked))
                .replace('{raw}', String(report.raw_pruned))}
            </div>
            {report.knowledge_promoted && report.knowledge_promoted.length > 0 && (
              <div style={{ color: 'var(--accent)' }}>
                {t.optimizerPromoted.replace('{count}', String(report.knowledge_promoted.length))}
              </div>
            )}
            {report.skipped && <div>{report.skipped}</div>}
            {report.errors && report.errors.length > 0 && (
              <div style={{ color: 'var(--red)' }}>{report.errors[0]}</div>
            )}
          </div>
        )}
        {error && <div style={{ marginTop: 8 }}><Strip kind="error">{error}</Strip></div>}
        <Hr />
        <TechDetails title={t.technicalDetails}>
          <Row label={t.window} value={payload?.summary?.window ?? '-'} />
        </TechDetails>
      </div>
    </details>
  )
}


function estimatedCost(summary: TelemetrySummary | undefined): string {
  if (summary?.provenance?.estimated_cost_usd !== 'estimated') return '-'
  return `~$${summary.estimated_cost_usd.toFixed(4)}`
}

// pct renders a nullable percentage with its provenance. A null value or an
// unsupported source means "not measured", which must never be shown as 0%.
function pct(value: number | null | undefined, source?: string): string {
  if (value === null || value === undefined || !isKnownSource(source)) return '-'
  return `${source === 'estimated' ? '~' : ''}${value.toFixed(1)}%`
}

// usd renders an observed cost. It requires at least one request to have
// reported a real cost, otherwise the figure is not an observation.
function usd(value: number | undefined, reportedRequests: number | undefined): string {
  if (!reportedRequests || value === undefined) return '-'
  return `$${value.toFixed(4)}`
}

function usdOrDash(value: number | null | undefined): string {
  if (value === null || value === undefined) return '-'
  return `$${value.toFixed(4)}`
}

function fmtBytes(bytes: number | undefined): string {
  if (!bytes) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`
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
