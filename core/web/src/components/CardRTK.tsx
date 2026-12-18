import type { ComponentStatus, ToolDetail, BadgeText, ToolState } from '../types'
import { CardHeader, CardPeek, Metric, HealthTiles, Row, Hr, RepoRow, TechDetails } from './CardParts'
import { metricText } from '../utils'

interface Props {
  indexPath: string
  repoName: string
  t: Record<string, string>
  component?: ComponentStatus
  getDetail: (n: string) => ToolDetail | undefined
  badge: (s: ToolState) => BadgeText
  fmtUptimeFromDet: (det: ToolDetail | undefined) => string
}

// Global RTK totals are never rendered: when the selected project has no RTK
// data the scoped metrics simply do not exist and every figure renders "-".
export default function CardRTK({ indexPath, repoName, t, component, getDetail, badge, fmtUptimeFromDet }: Props) {
  const det = getDetail('rtk')
  const state = component?.display_state || 'unknown'
  const b = badge(state)
  const source = det?.provenance?.tokens_saved
  const scoped = !!det && det.scope !== 'global' && !!source && source !== 'unsupported'
  const saved = metricText(det?.tokens_saved, source)
  const commands = metricText(det?.total_commands, det?.provenance?.total_commands)
  // A percentage needs a measured baseline; the gate keeps 0% from appearing
  // when RTK never reported one.
  const pct = scoped && det?.without_dwyt_tokens ? (det.pct_saved != null ? `${det.pct_saved.toFixed(1)}%` : '-') : '-'
  const pctKnown = scoped && det?.without_dwyt_tokens != null && det.without_dwyt_tokens > 0 && det.pct_saved != null

  return (
    <details className="card">
      <summary>
        <CardHeader icon="❯" label={t.terminalOptimized} color="var(--sky)" state={state} badgeText={b} />
        <CardPeek value={saved} label={t.tokensSavedLabel} side={fmtUptimeFromDet(det) || undefined} />
      </summary>
      <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)' }}>
        <div className="metrics-3">
          <Metric label={t.tokensSavedLabel} value={saved} color="var(--sky)" />
          <Metric label={t.commands} value={commands} />
          <Metric label={t.savingsPct} value={pct} />
        </div>
        {pctKnown && (
          <>
            <Hr />
            <div
              className="track"
              role="img"
              aria-label={`${t.savingsPct}: ${pct}`}
              title={`${t.savingsPct}: ${pct}`}
            >
              <div className="track-fill" style={{ width: `${Math.min(det!.pct_saved!, 100)}%`, background: 'var(--sky)' }} />
            </div>
          </>
        )}
        <Hr />
        <TechDetails title={t.technicalDetails}>
          <HealthTiles component={component} t={t} />
          <RepoRow projectName={repoName} projectPath={indexPath} label={t.repos} />
          <Row label={t.rtkCli} value={t.rtkCliDesc} mono={false} />
          <Row label={t.uptime} value={fmtUptimeFromDet(det) || '-'} />
        </TechDetails>
      </div>
    </details>
  )
}
