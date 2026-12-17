import type { ComponentStatus, ToolDetail, MCPRegistry, BadgeText, ToolState } from '../types'
import { CardHeader, CardPeek, Metric, HealthTiles, Hr, RepoRow, Strip, TechDetails } from './CardParts'
import { metricText, mcpActivityLabel } from '../utils'
import Button from './Button'
import MCPFeedbackBanner from './MCPFeedbackBanner'

interface Props {
  indexPath: string
  repoName: string
  isIndexed: boolean
  indexing: boolean
  openingGraph: boolean
  configuringMCP: string
  mcpRegistry: MCPRegistry
  indexError: string
  configureFeedback?: { kind: 'success' | 'error'; message: string; name: string } | null
  t: Record<string, string>
  component?: ComponentStatus
  getDetail: (n: string) => ToolDetail | undefined
  badge: (s: ToolState) => BadgeText
  setIndexPath: (v: string) => void
  onIndex: () => void
  onOpenGraph: () => Promise<void>
  onConfigure: () => Promise<void>
  onDismissFeedback?: () => void
}

// Collapsed: icon + name + status + the scoped headline metric (reference §3).
// Expanded: overview metrics, service health tiles, technical details nested,
// and the same real actions the card always had.
export default function CardCodebase(props: Props) {
  const { indexPath, isIndexed, indexing, openingGraph, configuringMCP, mcpRegistry, indexError, t, component, getDetail, badge, setIndexPath, onIndex, onOpenGraph, onConfigure } = props
  const det = getDetail('codebase-memory-mcp')
  const state = component?.display_state || 'unknown'
  const b = badge(state)
  const mcp = mcpRegistry['codebase']
  const mcpReady = mcp?.status === 'installed' || mcp?.status === 'port_open_no_health' || mcp?.installed
  const configureRunning = configuringMCP === 'codebase'
  const configureDisabled = configuringMCP !== ''
  const saved = metricText(det?.tokens_saved, det?.provenance?.tokens_saved)
  const lastError = component?.last_error || ''

  return (
    <details className="card">
      <summary>
        <CardHeader icon="⌗" label={t.codeMap} color="var(--green)" state={state} badgeText={b} />
        <CardPeek value={saved} label={t.tokensSavedLabel} side={isIndexed ? t.indexed : state === 'not_installed' ? t.notInstalled : t.notIndexed} />
      </summary>
      <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)' }}>
        <div className="metrics-3">
          <Metric label={t.tokensSavedLabel} value={saved} color="var(--green)" sub={det?.savings_basis} />
          <Metric label={t.indexStatusLabel} value={isIndexed ? t.indexed : (state === 'not_installed' ? t.notInstalled : t.notIndexed)} color={isIndexed ? 'var(--text)' : 'var(--text-3)'} size="sm" />
          <Metric label={t.mcpStatusLabel} value={mcpActivityLabel(component?.mcp_activity, t)} color="var(--text-3)" size="sm" />
        </div>
        {props.configureFeedback && <div style={{ marginTop: 8 }}><MCPFeedbackBanner feedback={props.configureFeedback} name="codebase" onDismiss={props.onDismissFeedback} /></div>}
        {state === 'not_installed' ? (
          <div style={{ marginTop: 8 }}><Strip kind="info">{t.notInstalled}</Strip></div>
        ) : (
          <>
            <Hr />
            <div className="row" style={{ gap: 8 }}>
              <input
                type="text"
                aria-label={t.repoPlaceholder}
                value={indexPath}
                onChange={e => setIndexPath(e.target.value)}
                placeholder={t.repoPlaceholder}
                style={{ flex: 1 }}
              />
              <Button variant="primary" size="xs" label={indexing ? t.indexing : (isIndexed ? t.reindex : t.index)} onClick={onIndex} disabled={indexing} loading={indexing} />
            </div>
            {indexing && <div style={{ marginTop: 8 }}><progress aria-label={t.indexingInBg} /></div>}
            {indexError && <div style={{ marginTop: 8 }}><pre className="mono" style={{ fontSize: 11, color: 'var(--red)', maxHeight: 72, overflow: 'auto', whiteSpace: 'pre-wrap', margin: 0 }}>{indexError}</pre></div>}
            {lastError && !indexError && <div style={{ marginTop: 8 }}><Strip kind="error">{lastError}</Strip></div>}
            <Hr />
            <div className="actions">
              <Button variant="primary" size="xs" label={openingGraph ? '...' : (isIndexed ? t.openGraph : t.openGraphUnavailable)} loading={openingGraph} disabled={openingGraph} onClick={onOpenGraph} />
              <Button size="xs" label={configureRunning ? t.mcpConfiguring : (mcpReady ? t.mcpReconfigure : t.mcpConfigure)} loading={configureRunning} disabled={configureDisabled} onClick={onConfigure} />
            </div>
          </>
        )}
        <Hr />
        <TechDetails title={t.technicalDetails}>
          <HealthTiles component={component} t={t} />
          <RepoRow projectName={props.repoName} projectPath={indexPath} label={t.repos} />
        </TechDetails>
      </div>
    </details>
  )
}
