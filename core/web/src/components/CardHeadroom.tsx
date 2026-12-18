import type { ComponentStatus, ToolDetail, BadgeText, ToolState } from '../types'
import { CardHeader, CardPeek, Metric, HealthTiles, Row, Hr, RepoRow, Strip, TechDetails } from './CardParts'
import { metricText } from '../utils'
import Button from './Button'

interface Props {
  det: ToolDetail | undefined
  component?: ComponentStatus
  badge: (s: ToolState) => BadgeText
  repoName: string
  indexPath: string
  t: Record<string, string>
  onStart: () => Promise<void>
  onStop: () => Promise<void>
  onOpenStats: () => Promise<void>
}

// The shared headroom proxy reports daemon-wide counters. Without a time
// window those do not exist per project: rows render "-" and the ratio shows
// an explicit empty state instead of a fabricated 0%.
export default function CardHeadroom({ det, component, badge, repoName, indexPath, t, onStart, onStop, onOpenStats }: Props) {
  const state = component?.display_state || 'unknown'
  const badgeText = badge(state)
  const source = det?.provenance?.tokens_saved
  const scoped = !!det && det.scope !== 'global' && !!source && source !== 'unsupported'
  const saved = metricText(det?.tokens_saved, source)
  const requests = metricText(det?.requests, det?.provenance?.requests)
  const compression = scoped && det?.without_dwyt_tokens != null && det.without_dwyt_tokens > 0 && det?.compression_pct != null
    ? `${det.compression_pct.toFixed(1)}%`
    : '-'

  return (
    <details className="card">
      <summary>
        <CardHeader icon="∿" label={t.compressionActive} color="var(--peach)" state={state} badgeText={badgeText} />
        <CardPeek value={saved} label={t.tokensSavedLabel} side={det?.uptime_label && det.uptime_label !== 'installed' ? det.uptime_label : undefined} />
      </summary>
      <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)' }}>
        <div className="metrics-3">
          <Metric label={t.tokensSavedLabel} value={saved} color="var(--peach)" />
          <Metric label={t.compression} value={compression} />
          <Metric label={t.requests} value={requests} />
        </div>
        <Hr />
        <div className="block-title">{t.compressionRatioTitle}</div>
        <div className="track" role="img" aria-label={compression === '-' ? t.noCompressionData : `${t.compression}: ${compression}`}>
          {compression === '-'
            ? <span className="track-note">{t.noCompressionData}</span>
            : <div className="track-fill" style={{ width: `${Math.min(det!.compression_pct!, 100)}%`, background: 'var(--peach)' }} />}
        </div>
        <Hr />
        <TechDetails title={t.technicalDetails}>
          <HealthTiles component={component} t={t} />
          <RepoRow projectName={repoName} projectPath={indexPath} label={t.repos} />
          {det?.proxy_port ? <Row label={t.port} value={String(det.proxy_port)} /> : null}
        </TechDetails>
        <Hr />
        <div className="actions">
          <Button variant="primary" size="xs" label={t.openStats} onClick={onOpenStats} />
          <span className="spacer" />
          <Button variant="success" size="xs" label={t.start} onClick={onStart} />
          <Button variant="danger" size="xs" label={t.stop} onClick={onStop} />
        </div>
        {state === 'not_installed' && <div style={{ marginTop: 8 }}><Strip kind="info">{t.notInstalled}</Strip></div>}
      </div>
    </details>
  )
}
