import { type ChangeEvent } from 'react'
import type { ComponentStatus, ToolDetail, BadgeText, ToolState, MCPRegistry } from '../types'
import { CardHeader, ComponentStatusRows, Row, Hr, RepoRow } from './CardParts'
import { fmtKnown, scopedMetric } from '../utils'
import Button from './Button'
import MCPFeedbackBanner from './MCPFeedbackBanner'

interface Props {
  det: ToolDetail | undefined
  component?: ComponentStatus
  badge: (s: ToolState) => BadgeText
  repoName: string
  indexPath: string
  obsidianCount: number | null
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

export default function CardObsidian({
  det, component, badge, repoName, indexPath, obsidianCount,
  savingBrain, openingBrain, openingDir, summarizing, configuringMCP,
  mcpRegistry, searchQuery, saveType, saveContent, searchResult,
  configureFeedback, t,
  setSaveType, setSaveContent, setSearchQuery,
  onSave, onSearch, onSummarize, onOpenVault, onOpenDir, onConfigure,
  onDismissFeedback,
}: Props) {
  const state = component?.display_state || 'unknown'
  const badgeText = badge(state)
  // Registry state is retained solely to choose Configure/Reconfigure. The
  // visible state grid is the server-derived components v2 contract.
  const mcp = mcpRegistry['obsidian']
  const mcpReady = mcp?.status === 'installed' || mcp?.status === 'port_open_no_health' || mcp?.installed
  const configureRunning = configuringMCP === 'obsidian'
  const configureDisabled = configuringMCP !== ''

  return (
    <details className="card" style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
      <summary className="card-summary">
        <CardHeader label={t.obsidianActive} color="var(--mauve)" state={state} badgeText={badgeText} />
        <div className="metrics">
          <Row label={t.tokensSavedLabel} value={scopedMetric(det, 'tokens_saved')} title={det?.savings_basis} />
          <Row label={t.memories} value={fmtKnown(obsidianCount)} />
        </div>
      </summary>
      <Row label={t.uptime} value={det?.uptime_label || '—'} />
      <ComponentStatusRows component={component} t={t} />
      <RepoRow projectName={repoName} projectPath={indexPath} label={t.repos} />
      <Hr />
      <MCPFeedbackBanner feedback={configureFeedback} name="obsidian" onDismiss={onDismissFeedback} />
      <div style={{ display: 'flex', gap: 3, alignItems: 'center' }}>
        <select aria-label={t.noteType} value={saveType} onChange={(e: ChangeEvent<HTMLSelectElement>) => setSaveType(e.target.value)}
          style={{ fontSize: 11, padding: '2px 4px', background: 'var(--card)', color: 'var(--text)', border: '1px solid var(--border)', borderRadius: 4 }}>
          <option value="note">note</option>
          <option value="decision">decision</option>
          <option value="session">session</option>
          <option value="error">error</option>
        </select>
        <input type="text" value={saveContent} onChange={(e: ChangeEvent<HTMLInputElement>) => setSaveContent(e.target.value)}
          placeholder={t.saveMemoryPlaceholder} style={{ flex: 1, fontSize: 11 }} />
        <Button variant="primary" size="xs" label={savingBrain ? '...' : (t.saveMemory || 'Save')} onClick={onSave} />
      </div>
      <div style={{ display: 'flex', gap: 4 }}>
        <input type="text" value={searchQuery} onChange={(e: ChangeEvent<HTMLInputElement>) => setSearchQuery(e.target.value)}
          placeholder={t.searchPlaceholder} style={{ flex: 1 }} />
        <Button variant="primary" size="xs" label={t.search} onClick={onSearch} />
      </div>
      {searchResult && <pre style={{ fontSize: 12, color: 'var(--muted)', maxHeight: 60, overflow: 'auto', margin: 0 }}>{searchResult}</pre>}
      <Button variant="primary" size="xs"
        label={configureRunning ? t.mcpConfiguring : (mcpReady ? t.mcpReconfigure : t.mcpConfigure)}
        loading={configureRunning} disabled={configureDisabled}
        onClick={onConfigure} />
      <div style={{ display: 'flex', gap: 4 }}>
        <Button variant="primary" size="xs" label={summarizing ? '...' : t.rebuildSummary} onClick={onSummarize} />
        <Button variant="primary" size="xs" label={openingBrain ? '...' : (t.openBrain || 'Open Vault')} onClick={onOpenVault} />
        <Button variant="primary" size="xs" label={openingDir ? '...' : (t.openVaultDir || 'Open Dir')} onClick={onOpenDir} />
      </div>
    </details>
  )
}
