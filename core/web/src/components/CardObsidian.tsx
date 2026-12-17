import { useState, type ChangeEvent } from 'react'
import type { ComponentStatus, ToolDetail, MCPRegistry, BadgeText, ToolState } from '../types'
import { CardHeader, CardPeek, Metric, HealthTiles, Hr, RepoRow, Row, Strip, TechDetails } from './CardParts'
import { metricText, fmtKnown } from '../utils'
import Button from './Button'
import MCPFeedbackBanner from './MCPFeedbackBanner'

interface Props {
  det: ToolDetail | undefined
  component?: ComponentStatus
  badge: (s: ToolState) => BadgeText
  repoName: string
  indexPath: string
  obsidianCount: number | null
  obsidianStats: Record<string, unknown> | null
  savingBrain: boolean
  openingBrain: boolean
  openingDir: boolean
  summarizing: boolean
  configuringMCP: string
  mcpRegistry: MCPRegistry
  searchQuery: string
  saveType: string
  saveContent: string
  searchResult: string
  configureFeedback?: { kind: 'success' | 'error'; message: string; name: string } | null
  t: Record<string, string>
  setSaveType: (v: string) => void
  setSaveContent: (v: string) => void
  setSearchQuery: (v: string) => void
  onSave: () => Promise<void>
  onSearch: () => Promise<void>
  onSummarize: () => Promise<void>
  onOpenVault: () => Promise<void>
  onOpenDir: () => Promise<void>
  onConfigure: () => Promise<void>
  onDismissFeedback?: () => void
}

function num(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? v : undefined
}

// Native Memory Intelligence: only the capabilities the vault actually
// implements appear here — deterministic notes, session compaction and the
// observed retrieval ledger. Rows without a measured value render "-".
export default function CardObsidian(props: Props) {
  const {
    det, component, badge, repoName, indexPath, obsidianCount, obsidianStats,
    savingBrain, openingBrain, openingDir, summarizing, configuringMCP, mcpRegistry,
    searchQuery, saveType, saveContent, searchResult, configureFeedback, t,
    setSaveType, setSaveContent, setSearchQuery,
    onSave, onSearch, onSummarize, onOpenVault, onOpenDir, onConfigure, onDismissFeedback,
  } = props
  const state = component?.display_state || 'unknown'
  const badgeText = badge(state)
  const mcp = mcpRegistry['obsidian']
  const mcpReady = mcp?.status === 'installed' || mcp?.status === 'port_open_no_health' || mcp?.installed
  const configureRunning = configuringMCP === 'obsidian'
  const configureDisabled = configuringMCP !== ''
  const saved = metricText(det?.tokens_saved, det?.provenance?.tokens_saved)
  const retrievals = metricText(det?.requests, det?.provenance?.requests)
  const canonical = num(obsidianStats?.canonical_notes)
  const compact = num(obsidianStats?.compact_sessions)
  const bytes = num(obsidianStats?.total_bytes)
  const stale = num(obsidianStats?.stale_notes)
  const expiring = num(obsidianStats?.expiring_within_24h)
  const unmanaged = num(obsidianStats?.unmanaged_notes)
  // The vault card keeps search/create out of the way until they hold text:
  // the open flags are derived during render (no effect sync needed) and the
  // user can still close them manually afterwards.
  const [searchClosed, setSearchClosed] = useState(false)
  const [createClosed, setCreateClosed] = useState(false)
  const searchOpen = searchClosed ? false : !!searchQuery
  const createOpen = createClosed ? false : !!saveContent

  return (
    <details className="card">
      <summary>
        <CardHeader icon="✦" label={t.obsidianActive} color="var(--mauve)" state={state} badgeText={badgeText} />
        <CardPeek value={saved} label={t.tokensSavedLabel} side={obsidianCount != null ? `${fmtKnown(obsidianCount)} ${t.memories}` : undefined} />
      </summary>
      <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)' }}>
        <div className="metrics-3">
          <Metric label={t.tokensSavedLabel} value={saved} color="var(--mauve)" sub={det?.savings_basis} />
          <Metric label={t.vaultFilesLabel} value={obsidianCount != null ? String(obsidianCount) : '-'} />
          <Metric label={t.memoryRetrievalsLabel} value={retrievals} />
        </div>
        <Hr />
        <div className="block-title">{t.memoryIntelligenceTitle}</div>
        <div className="mi-row">
          <span className="mi-icon" aria-hidden="true">⬡</span>
          <span className="mi-info"><strong>{t.miDeterministic}</strong><small>{t.miDeterministicSub}</small></span>
          <span className="mi-value num">{canonical != null ? fmtKnown(canonical) : '-'}</span>
        </div>
        <div className="mi-row">
          <span className="mi-icon" aria-hidden="true">◷</span>
          <span className="mi-info"><strong>{t.miSessions}</strong><small>{t.miSessionsSub}</small></span>
          <span className="mi-value num">{compact != null ? fmtKnown(compact) : '-'}</span>
        </div>
        <div className="mi-row">
          <span className="mi-icon" aria-hidden="true">⌕</span>
          <span className="mi-info"><strong>{t.miRetrieval}</strong><small>{t.miRetrievalSub}</small></span>
          <span className="mi-value num">{retrievals !== '-' ? retrievals : '-'}</span>
        </div>
        <div className="mi-stats">
          <Row label={t.vaultBytesLabel} value={bytes != null ? fmtKnown(bytes) : '-'} />
          <Row label={t.lastUpdatedLabel} value={det?.last_updated ? new Date(det.last_updated).toLocaleString() : '-'} />
          <Row label={t.staleNotesLabel} value={stale != null ? String(stale) : '-'} />
          <Row label={t.expiringSoonLabel} value={expiring != null ? String(expiring) : '-'} />
          <Row label={t.unmanagedNotesLabel} value={unmanaged != null ? String(unmanaged) : '-'} />
        </div>
        {configureFeedback && <div style={{ marginTop: 8 }}><MCPFeedbackBanner feedback={configureFeedback} name="obsidian" onDismiss={onDismissFeedback} /></div>}
        {state === 'not_installed' && <div style={{ marginTop: 8 }}><Strip kind="info">{t.notInstalled}</Strip></div>}
        <Hr />
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <details open={searchOpen} onToggle={e => setSearchClosed(!(e.target as HTMLDetailsElement).open)}>
            <summary className="tech-summary">{t.searchKnowledge}<span className="chevron" aria-hidden="true">▶</span></summary>
            <div style={{ display: 'flex', gap: 8, paddingTop: 8 }}>
              <input type="search" aria-label={t.searchKnowledge} value={searchQuery}
                onChange={e => setSearchQuery(e.target.value)} placeholder={t.searchKnowledge} style={{ flex: 1 }} />
              <Button variant="primary" size="xs" label={t.search} onClick={onSearch} />
            </div>
            {searchResult && <pre className="mono" style={{ fontSize: 11, color: 'var(--text-2)', maxHeight: 80, overflow: 'auto', margin: '8px 0 0' }}>{searchResult}</pre>}
          </details>
          <details open={createOpen} onToggle={e => setCreateClosed(!(e.target as HTMLDetailsElement).open)}>
            <summary className="tech-summary">{t.createMemory}<span className="chevron" aria-hidden="true">▶</span></summary>
            <div style={{ display: 'flex', gap: 8, paddingTop: 8 }}>
              <select aria-label={t.noteType} value={saveType} onChange={(e: ChangeEvent<HTMLSelectElement>) => setSaveType(e.target.value)}>
                <option value="note">note</option>
                <option value="decision">decision</option>
                <option value="session">session</option>
                <option value="error">error</option>
              </select>
              <input type="text" aria-label={t.saveMemoryPlaceholder} value={saveContent}
                onChange={e => setSaveContent(e.target.value)} placeholder={t.saveMemoryPlaceholder} style={{ flex: 1 }} />
              <Button variant="primary" size="xs" label={savingBrain ? '...' : (t.saveMemory || 'Save')} onClick={onSave} loading={savingBrain} />
            </div>
          </details>
        </div>
        <Hr />
        <div className="actions">
          <Button variant="primary" size="xs" label={openingBrain ? '...' : (t.openBrain || 'Open Vault')} onClick={onOpenVault} loading={openingBrain} />
          <Button size="xs" label={openingDir ? '...' : (t.openVaultDir || 'Open Dir')} onClick={onOpenDir} loading={openingDir} />
          <Button size="xs" label={summarizing ? '...' : t.rebuildSummary} onClick={onSummarize} loading={summarizing} />
          <Button size="xs" label={configureRunning ? t.mcpConfiguring : (mcpReady ? t.mcpReconfigure : t.mcpConfigure)} loading={configureRunning} disabled={configureDisabled} onClick={onConfigure} />
        </div>
        <Hr />
        <TechDetails title={t.technicalDetails}>
          <HealthTiles component={component} t={t} />
          <RepoRow projectName={repoName} projectPath={indexPath} label={t.repos} />
        </TechDetails>
      </div>
    </details>
  )
}
