import { useState, useEffect, useCallback, useRef } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import * as api from '../api'
import type { Timeseries } from '../api'
import Logo from '../components/Logo'
import LangToggle from '../components/LangToggle'
import Sidebar from '../components/Sidebar'
import Button from '../components/Button'
import CardCodebase from '../components/CardCodebase'
import CardRTK from '../components/CardRTK'
import CardHeadroom from '../components/CardHeadroom'
import CardObsidian from '../components/CardObsidian'
import CardOptimizer from '../components/CardOptimizer'
import CardSession from '../components/CardSession'
import VaultMigrationCard from '../components/VaultMigrationCard'
import { Metric, RatioMeter, Strip } from '../components/CardParts'
import { fmtKnown, isKnownSource, metricText } from '../utils'
import { logColor } from '../utils'
import { useLang } from '../LangContext'
import type { ToolDetail, Details, ToolState, ComponentStatus, MCPRegistry, ProjectContext, BadgeText } from '../types'

const RELOAD_OPTIONS = [
  { label: 'Off', value: 0 },
  { label: '5s', value: 5 },
  { label: '10s', value: 10 },
]

const WINDOW_OPTIONS = [
  { label: 'All', value: 'all' },
  { label: '1h', value: '1h' },
  { label: '6h', value: '6h' },
  { label: '24h', value: '24h' },
  { label: '2d', value: '2d' },
  { label: '7d', value: '7d' },
]

function fmtUptime(secs: number): string {
  if (secs < 0) return ''
  if (secs < 60) return `${secs}s`
  const m = Math.floor(secs / 60)
  const s = secs % 60
  return s > 0 ? `${m}m ${s}s` : `${m}m`
}

function badge(s: ToolState, t: Record<string, string>): BadgeText {
  if (s === 'not_installed') return { icon: '', text: t.notInstalled, color: 'var(--red)' }
  if (s === 'failed') return { icon: '', text: t.failed, color: 'var(--red)' }
  if (s === 'starting') return { icon: '', text: t.cardStarting, color: 'var(--peach)' }
  if (s === 'degraded') return { icon: '', text: t.degraded, color: 'var(--peach)' }
  if (s === 'unknown') return { icon: '', text: t.unknownState, color: 'var(--text-3)' }
  if (s === 'inactive') return { icon: '', text: t.inactive, color: 'var(--peach)' }
  return { icon: '', text: t.active, color: 'var(--green)' }
}

// Component counters feed the hero tiles. The rule is unchanged: a detail
// marked "global" is a lifetime aggregate that is not the selected project's
// number, so it never feeds these totals — scoped metrics either exist
// (possibly 0) or render "-". The baseline tile only appears when every
// contributing tool carries a measured "without DWYT" denominator.
function calculateLegacyGrossTokenSavings(details: Details) {
  const values = Object.values(details).filter(d => d && d.scope === 'project' && isKnownSource(d.provenance?.tokens_saved))
  const tokensSaved = values.reduce((a, d) => a + (d?.tokens_saved || 0), 0)
  const known = values.length > 0 && values.every(d => d.without_dwyt_tokens != null && d.without_dwyt_tokens >= d.tokens_saved)
  const withoutDwyt = known ? values.reduce((sum, d) => sum + (d.without_dwyt_tokens ?? 0), 0) : undefined
  return {
    tokensSaved,
    available: values.length > 0,
    estimated: values.some(d => d.provenance?.tokens_saved === 'estimated'),
    observed: values.length > 0 && values.every(d => d.provenance?.tokens_saved === 'observed'),
    withoutDwyt,
    withDwyt: withoutDwyt === undefined ? undefined : withoutDwyt - tokensSaved,
  }
}

export default function Dashboard() {
  const navigate = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()
  const { t } = useLang()

  const [components, setComponents] = useState<Record<string, ComponentStatus>>({})
  const [details, setDetails] = useState<Details>({})
  const [telemetry, setTelemetry] = useState<api.TelemetryPayload | null>(null)
  const [session, setSession] = useState<api.SessionSummary | null>(null)
  const [logs, setLogs] = useState<Record<string, string>>({})
  const [showLogs, setShowLogs] = useState(searchParams.get('logs') === '1')
  const [indexPath, setIndexPath] = useState(searchParams.get('project') || '')
  const [projectCtx, setProjectCtx] = useState<ProjectContext>({})
  const [versionCheck, setVersionCheck] = useState<api.VersionCheck | null>(null)
  const [showUpdateInstructions, setShowUpdateInstructions] = useState(false)
  const [sidebarOpen, setSidebarOpen] = useState(false)
  const [sidebarPjs, setSidebarPjs] = useState<Array<{ id: string; path: string; name: string; active: boolean; last_open: string }>>([])
  const [indexing, setIndexing] = useState(false)
  const [indexError, setIndexError] = useState('')
  const [searchQuery, setSearchQuery] = useState('')
  const [searchResult, setSearchResult] = useState('')
  const [obsidianStats, setObsidianStats] = useState<Record<string, unknown> | null>(null)
  const [summarizing, setSummarizing] = useState(false)
  const [savingBrain, setSavingBrain] = useState(false)
  const [openingBrain, setOpeningBrain] = useState(false)
  const [openingDir, setOpeningDir] = useState(false)
  const [openingGraph, setOpeningGraph] = useState(false)
  const [saveType, setSaveType] = useState('note')
  const [saveContent, setSaveContent] = useState('')
  const [mcpRegistry, setMCPRegistry] = useState<MCPRegistry>({})
  const [configuringMCP, setConfiguringMCP] = useState('')
  const [configureFeedback, setConfigureFeedback] = useState<{ kind: 'success' | 'error'; message: string; name: string } | null>(null)
  const [kiroPower, setKiroPower] = useState<api.KiroPowerStatus | null>(null)
  const [netSavings, setNetSavings] = useState<api.NetSavingsReport | null>(null)
  const [refreshingKiroPower, setRefreshingKiroPower] = useState(false)
  // Cards start open (the packed layout reads best that way); Collapse all
  // still lets users fold the whole grid.
  const [allOpen, setAllOpen] = useState(false)
  // Defaults the product promises: auto-refresh every 10s and a 6h window.
  const reloadSecs = parseInt(searchParams.get('reload') || '10', 10)
  const savingsWindow = searchParams.get('window') || '6h'
  const timerRef = useRef<ReturnType<typeof setInterval> | null>(null)
  // Keep the latest selection outside async closures. A request started for A
  // must never apply after the dashboard has moved to B.
  const selectedProjectRef = useRef(indexPath)
  const generation = useRef(0)
  const toolsGridRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const grid = toolsGridRef.current
    if (!grid || typeof ResizeObserver === 'undefined') return

    const cards = Array.from(grid.querySelectorAll<HTMLDetailsElement>(':scope > details'))
    const layout = () => {
      if (!cards.some(card => card.open)) {
        grid.removeAttribute('data-packed')
        return
      }

      // Measure everything before writing positions. Each stack follows the
      // original column, so the DOM order and mobile layout stay intact.
      const gap = parseFloat(getComputedStyle(grid).rowGap)
      const heights = cards.map(card => card.offsetHeight)
      const columnEnds = [0, 0]
      cards.forEach((card, index) => {
        const column = index % 2
        card.style.setProperty('--tool-card-offset', `${columnEnds[column]}px`)
        columnEnds[column] += heights[index] + gap
      })
      grid.style.setProperty('--tools-packed-height', `${Math.max(...columnEnds) - gap}px`)
      grid.setAttribute('data-packed', '')
    }

    const observer = new ResizeObserver(layout)
    cards.forEach(card => observer.observe(card, { box: 'border-box' }))
    return () => observer.disconnect()
  }, [])

  const selectProject = useCallback((path: string) => {
    if (selectedProjectRef.current === path) return
    selectedProjectRef.current = path
    generation.current++
    setComponents({})
    setDetails({})
    setNetSavings(null)
    setTelemetry(null)
    setSession(null)
    setObsidianStats(null)
    setIndexPath(path)
  }, [])

  const setReload = useCallback((secs: number) => {
    const p = new URLSearchParams(searchParams)
    if (secs === 10) { p.delete('reload') } else { p.set('reload', String(secs)) }
    setSearchParams(p)
  }, [searchParams, setSearchParams])

  const setSavingsWindow = useCallback((w: string) => {
    if (w === savingsWindow) return
    generation.current++
    setDetails({})
    setNetSavings(null)
    setTelemetry(null)
    setSession(null)
    const p = new URLSearchParams(searchParams)
    if (w === '6h') { p.delete('window') } else { p.set('window', w) }
    setSearchParams(p)
  }, [savingsWindow, searchParams, setSearchParams])

  const toggleLogs = useCallback(() => {
    const next = !showLogs; setShowLogs(next)
    const p = new URLSearchParams(searchParams)
    if (next) { p.set('logs', '1') } else { p.delete('logs') }
    setSearchParams(p)
  }, [showLogs, searchParams, setSearchParams])

  const pollAll = useCallback(async () => {
    const requestedProject = indexPath
    const request = ++generation.current
    const isCurrentProject = () => selectedProjectRef.current === requestedProject && generation.current === request
    try {
      const payload = await api.getStatus(requestedProject || undefined)
      if (!isCurrentProject()) return
      const responseProject = payload.project_path || ''
      if (responseProject === requestedProject) {
        setComponents(payload.components || {})
      }
    } catch {
      if (!isCurrentProject()) return
      // Keep the last known component projection for a current-project error.
    }
    try {
      const nextDetails = await api.getToolDetails(requestedProject || undefined, savingsWindow)
      if (isCurrentProject()) setDetails(nextDetails || {})
    } catch { /* keep the current project's previous details */ }
    try {
      const report = await api.getNetSavings(savingsWindow, requestedProject || undefined)
      if (isCurrentProject()) setNetSavings(report)
    } catch { /* diagnostics are additive; retain the previous report on failure */ }
    try {
      const summary = await api.getTelemetrySummary(savingsWindow, requestedProject || undefined)
      if (isCurrentProject()) setTelemetry(summary)
    } catch { /* retain the previous summary */ }
    try {
      const data = await api.getSessionSummary(requestedProject || undefined)
      if (isCurrentProject()) setSession(data)
    } catch { /* transient — keep the last good view */ }
    if (!isCurrentProject()) return
    if (showLogs) {
      try {
        const result = await fetch('/api/logs').then(r => r.json())
        if (isCurrentProject()) setLogs(result.logs || {})
      } catch { /* keep the last log read */ }
    }
    try {
      const ms = await api.getBrainStatus()
      if (isCurrentProject()) {
        const stats = requestedProject === projectCtx.active_project && ms.active ? ms.stats ?? null : null
        setObsidianStats(stats)
      }
    } catch { /* */ }
    try {
      const reg = await api.getMCPRegistry()
      if (isCurrentProject() && reg.mcpServers) setMCPRegistry(reg.mcpServers)
    } catch { /* */ }
    if (showLogs) {
      try { if (isCurrentProject()) setKiroPower(await api.getKiroPowerStatus()) } catch { /* */ }
    }
  }, [indexPath, savingsWindow, showLogs, projectCtx.active_project])

  useEffect(() => {
    let current = true
    api.getContext().then(c => {
      if (!current) return
      setProjectCtx(c)
      if (c.projects) setSidebarPjs(c.projects || [])
      const selected = searchParams.get('project') || c.active_project
      if (selected) selectProject(selected)
    }).catch(() => {})
    return () => { current = false }
  }, [searchParams, selectProject])

  useEffect(() => {
    let active = true
    api.getVersionCheck().then(v => {
      if (active) setVersionCheck(v)
    }).catch(() => {})
    return () => { active = false }
  }, [])

  useEffect(() => {
    const subscriptionProject = indexPath
    const evtSource = new EventSource(api.statusEventsURL(subscriptionProject || undefined))
    evtSource.addEventListener('status', (e) => {
      try {
        const data = JSON.parse(e.data)
        // A queued callback can outlive EventSource.close(). It belongs to the
        // captured subscription only when both its payload and the live
        // selection still match that exact (possibly empty) project path.
        if (data.components && typeof data.components === 'object') {
          const responseProject = data.project_path || ''
          if (selectedProjectRef.current !== subscriptionProject || responseProject !== subscriptionProject) return
          setComponents(data.components as Record<string, ComponentStatus>)
          return
        }
        if (data.event === 'project_switch' && data.message) {
          if (selectedProjectRef.current !== subscriptionProject) return
          if (data.message !== subscriptionProject) {
            setObsidianStats(null)
            setSearchResult('')
            setIndexError('')
            selectProject(data.message)
            const p = new URLSearchParams(searchParams)
            p.set('project', data.message)
            setSearchParams(p)
          }
        }
      } catch { /* */ }
    })
    return () => { evtSource.close() }
  }, [indexPath, searchParams, setSearchParams, selectProject])

  // eslint-disable-next-line react-hooks/set-state-in-effect
  useEffect(() => { void pollAll() }, [indexPath, pollAll])

  useEffect(() => {
    if (timerRef.current) clearInterval(timerRef.current)
    if (reloadSecs > 0) timerRef.current = setInterval(pollAll, reloadSecs * 1000)
    return () => { if (timerRef.current) clearInterval(timerRef.current) }
  }, [reloadSecs, pollAll])

  const getDetail = (n: string) => details[n] as ToolDetail | undefined

  // ── actions ──────────────────────────────────────────────────────────────
  async function handleIndex() {
    if (!indexPath) return
    setIndexing(true); setIndexError('')
    try {
      const r = await api.indexRepo(indexPath)
      if (r.error) { setIndexError(r.error + (r.output ? '\n' + r.output : '')); setIndexing(false) }
      else {
        setIndexError('')
        const pollInterval = setInterval(async () => {
          try {
            const s = await api.getIndexStatus()
            if (!s.indexing) {
              clearInterval(pollInterval)
              setIndexing(false)
              pollAll()
              api.getContext().then(c => setProjectCtx(c)).catch(() => {})
            }
          } catch { clearInterval(pollInterval); setIndexing(false) }
        }, 2000)
        setTimeout(() => { clearInterval(pollInterval); setIndexing(false) }, 300000)
      }
    } catch (e: unknown) { setIndexError(String(e)); setIndexing(false) }
  }

  async function handleSearch() {
    if (!searchQuery) return
    try {
      const d = await api.searchBrain(searchQuery)
      if (d.results && d.results.length > 0) {
        setSearchResult(d.results.map((e: Record<string, unknown>) => `[${String(e.type)}] ${String(e.content).substring(0, 120)}...`).join('\n'))
      } else {
        setSearchResult(t.noResults)
      }
    } catch { setSearchResult(t.searchFailed) }
  }

  async function handleOpenGraph() {
    setOpeningGraph(true)
    try {
      const r = await api.openCodebaseUI()
      if (r.url) {
        const graphWindow = window.open(r.url)
        if (!r.ready && r.started) {
          const waitStart = Date.now()
          const healthURL = new URL('/health', r.url).toString()
          setOpeningGraph(false)
          const checkReady = setInterval(() => {
            fetch(healthURL)
              .then(res => {
                if (res.ok) {
                  clearInterval(checkReady)
                  if (graphWindow) graphWindow.location.href = r.url
                  pollAll()
                }
                else if (Date.now() - waitStart > 15000) { clearInterval(checkReady); pollAll(); setOpeningGraph(false) }
              }).catch(() => {
                if (Date.now() - waitStart > 15000) { clearInterval(checkReady); pollAll(); setOpeningGraph(false) }
              })
          }, 500)
        } else { setOpeningGraph(false) }
      } else {
        setOpeningGraph(false)
      }
    } catch { pollAll(); setOpeningGraph(false) }
  }

  async function handleConfigureMCP(name: string) {
    setConfiguringMCP(name)
    setConfigureFeedback(null)
    const successMsg = name === 'obsidian'
      ? t.mcpConfigureSuccess
      : (t.mcpConfigureSuccessGeneric || t.mcpConfigureSuccess)
    const failedTpl = name === 'obsidian'
      ? t.mcpConfigureFailed
      : (t.mcpConfigureFailedGeneric || t.mcpConfigureFailed)
    try {
      const r = await api.configureMCP(indexPath, name)
      const configuredClients = Array.isArray(r.clients) ? r.clients.length : 0
      if (configuredClients === 0) {
        setConfigureFeedback({ kind: 'error', message: failedTpl.replace('{cause}', t.mcpConfigureNoClients), name })
      } else {
        setConfigureFeedback({ kind: 'success', message: successMsg, name })
      }
      pollAll()
    } catch (e) {
      const cause = e instanceof Error ? e.message : String(e)
      setConfigureFeedback({ kind: 'error', message: failedTpl.replace('{cause}', cause), name })
    } finally {
      setConfiguringMCP('')
    }
  }

  function toggleAllTools() {
    const next = !allOpen
    toolsGridRef.current?.querySelectorAll<HTMLDetailsElement>(':scope > details').forEach(d => { d.open = next })
    setAllOpen(next)
  }

  // ── derived ──────────────────────────────────────────────────────────────
  const codebaseComponent = components.codebase
  const rtkComponent = components.rtk
  const headroomComponent = components.headroom
  const obsidianComponent = components.obsidian

  const totals = calculateLegacyGrossTokenSavings(details)
  const totalSaved = totals.tokensSaved
  const obsidianCount = typeof obsidianStats?.total_files === 'number' ? obsidianStats.total_files : null
  const obsidianMemories = obsidianCount != null && obsidianCount > 0

  const savingsPct = totals.withoutDwyt && totals.withoutDwyt > 0
    ? Math.round((totalSaved / totals.withoutDwyt) * 100)
    : null
  const pctSource = totals.observed ? 'reported' : totals.estimated ? 'estimated' : undefined
  const repoName = projectCtx.project_state?.name || indexPath.split(/[\\/]/).pop() || '-'
  const activeProject = projectCtx.projects?.find(p => p.path === indexPath)
  const isIndexed = !!(activeProject?.indexed_at ?? projectCtx.project_state?.indexed_at)
  const rawRelease = projectCtx.version || projectCtx.state?.version || ''
  const releaseVersion = rawRelease && rawRelease !== 'dev' && !rawRelease.startsWith('v') ? `v${rawRelease}` : rawRelease

  // Distribution segments: only tools with a known scoped contribution enter
  // the map; unknown tools appear in the legend as "-" instead of being drawn.
  // The optimizer segment comes from the request ledger (project-scoped
  // telemetry for the same window), not from toolDetails, so it only enters
  // when avoided tokens were actually reported with a known provenance.
  const optimizerSaved = telemetry?.summary?.avoided_tokens ?? 0
  const optimizerSource = telemetry?.summary?.provenance?.avoided_tokens
  const optimizerKnown = isKnownSource(optimizerSource) && optimizerSaved > 0
  const toolColors: Record<string, string> = {
    'codebase-memory-mcp': 'var(--green)',
    rtk: 'var(--sky)',
    headroom: 'var(--peach)',
    obsidian: 'var(--mauve)',
    optimizer: 'var(--blue)',
  }
  const legendOrder = ['codebase-memory-mcp', 'rtk', 'headroom', 'obsidian', 'optimizer']
  const legendNames: Record<string, string> = {
    'codebase-memory-mcp': t.codeMap,
    rtk: t.terminalOptimized,
    headroom: t.compressionActive,
    obsidian: t.obsidianActive,
    optimizer: t.optimizerTitle,
  }
  const segments = legendOrder
    .map(name => {
      if (name === 'optimizer') {
        if (!optimizerKnown) return null
        return { name, saved: optimizerSaved, source: optimizerSource as string, color: toolColors[name] }
      }
      const det = details[name]
      const source = det?.provenance?.tokens_saved
      if (!det || det.scope !== 'project' || !isKnownSource(source)) return null
      return { name, saved: det.tokens_saved, source: source as string, color: toolColors[name] }
    })
    .filter((s): s is { name: string; saved: number; source: string; color: string } => !!s && s.saved > 0)
  const segmentSum = segments.reduce((a, s) => a + s.saved, 0)
  const segmentByName = new Map(segments.map(s => [s.name, s]))

  return (
    <>
      <Sidebar open={sidebarOpen} onToggle={setSidebarOpen} projects={sidebarPjs} onProjectsLoaded={setSidebarPjs} />
      <main className="app dashboard-page">
      <header className="app-head">
        <h1 className="brand">
          <Logo size={22} showText />
        </h1>
        <div className="head-actions">
          <div className="tabs" role="group" aria-label={t.auto}>
            <span className="filter-label" aria-hidden="true">{t.auto}</span>
            {RELOAD_OPTIONS.map(o => (
              <button key={o.value} className="tab" aria-pressed={reloadSecs === o.value} onClick={() => setReload(o.value)}>{o.label}</button>
            ))}
          </div>
          <Button variant="ghost" size="xs" label={t.refresh} onClick={pollAll} />
          <Button variant="ghost" size="xs" label={showLogs ? t.hideLogs : t.logs} onClick={toggleLogs} />
          <Button variant="ghost" size="xs" label={t.setup} onClick={() => {
            const p = new URLSearchParams(searchParams)
            p.set('from', 'dashboard')
            if (indexPath) p.set('project', indexPath)
            navigate('/setup?' + p.toString())
          }} />
          <LangToggle />
        </div>
      </header>

      {indexPath && (
        <section className="project-strip">
          <div className="project-ident">
            <span className="card-icon" aria-hidden="true">🗂</span>
            <div style={{ minWidth: 0 }}>
              <div className="project-name" data-testid="active-project-name">{repoName}</div>
              <div className="project-sub">{t.projectOverview}</div>
            </div>
          </div>
          <div className="project-badges">
            {projectCtx.project_state?.id && (
              <span className="badge-id" data-testid="active-project-hash" title={projectCtx.project_state.id}>{projectCtx.project_state.id}</span>
            )}
            <span className="badge-ok"><i className="dot online" aria-hidden="true" />{t.protectedLabel}</span>
            {obsidianMemories && (
              <span className="badge-id">{fmtKnown(obsidianCount)} {t.memories}</span>
            )}
          </div>
          {(releaseVersion || isIndexed) && (
            <div className="project-badges project-end">
              {releaseVersion && <span className="badge-release">{t.releaseLabel} {releaseVersion}</span>}
              {isIndexed && <span className="badge-ok">{t.indexedLabel}</span>}
            </div>
          )}
        </section>
      )}

      {versionCheck?.update_available && (
        <Strip kind="warn">
          <span style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap', minWidth: 0 }}>
            <span className="mono" style={{ fontWeight: 600 }}>{t.updateAvailable}</span>
            <span style={{ color: 'var(--text-3)' }}>
              {t.currentVersion}: {versionCheck.current || releaseVersion || 'dev'} · {t.latestVersion}: {versionCheck.latest}
            </span>
            <Button variant="ghost" size="xs" label={showUpdateInstructions ? t.hideUpdateInstructions : t.downloadUpdate} onClick={() => setShowUpdateInstructions(v => !v)} />
          </span>
        </Strip>
      )}
      {versionCheck?.update_available && showUpdateInstructions && (
        <Strip kind="info">
          <code className="update-command">{versionCheck.install_command}</code>
          <span style={{ color: 'var(--text-3)' }}>{t.updateCommandHelp}</span>
        </Strip>
      )}

      <VaultMigrationCard t={t} />

      {!searchParams.get('project') && projectCtx.projects && projectCtx.projects.length > 0 && (
        <details className="card">
          <summary>
            <div className="card-head">
              <span className="card-icon" aria-hidden="true">▦</span>
              <span className="card-title">{t.allRepos}</span>
              <span className="card-status">{projectCtx.projects.length}</span>
              <span className="chevron" aria-hidden="true" />
            </div>
          </summary>
          <div style={{ padding: '10px var(--pad) var(--pad)', display: 'grid', gap: 4 }}>
            {projectCtx.projects.map((p) => (
              <button key={p.id || p.path} className="sidebar-item" onClick={() => {
                selectProject(p.path)
                const params = new URLSearchParams(searchParams)
                params.set('project', p.path)
                setSearchParams(params)
              }} aria-current={p.path === indexPath || undefined}>
                <span className="s-name">🗂 {p.name || p.path.split(/[\\/]/).pop()}</span>
                <span className="s-path">{p.path}{p.nodes ? ` · ${p.nodes} nodes` : ''}</span>
              </button>
            ))}
          </div>
        </details>
      )}

      <section className="section-stack" aria-label={t.tokenOverviewTitle}>
        <div className="filter-line">
          <span className="filter-label" aria-hidden="true">{t.savingsWindow}</span>
          <div className="tabs" role="group" aria-label={t.savingsWindow}>
            {WINDOW_OPTIONS.map(o => (
              <button key={o.value} className="tab" aria-pressed={savingsWindow === o.value} onClick={() => setSavingsWindow(o.value)}>{o.value === 'all' ? t.windowAll : o.label}</button>
            ))}
          </div>
          {savingsWindow !== 'all' && <span className="filter-label">{t.windowHint}</span>}
        </div>
        <div className="card savings-panel">
        <div className="metric-tiles">
          <div className="metric-tile">
            <Metric label={t.withoutDwyt} value={totals.withoutDwyt !== undefined ? fmtKnown(totals.withoutDwyt) : '-'} color="var(--red)" sub={totals.withoutDwyt !== undefined ? (totals.estimated ? t.estimatedTokens : t.reportedTokens) : undefined} />
          </div>
          <div className="metric-tile">
            <Metric label={t.withDwyt} value={totals.withDwyt !== undefined ? fmtKnown(totals.withDwyt) : '-'} color="var(--green)" sub={totals.withDwyt !== undefined ? t.tokensSpent : undefined} />
          </div>
          <div className="metric-tile">
            <Metric
              label={t.totalSavings}
              value={totals.available ? `${totals.estimated ? '~' : ''}${fmtKnown(totalSaved)}` : '-'}
              color="var(--yellow)"
              sub={savingsPct !== null && pctSource ? `${savingsPct}% ${t.reductionSuffix} · ${pctSource === 'reported' ? t.reportedSuffix : t.estimatedSuffix}` : undefined}
            />
          </div>
        </div>
        {!totals.available && (
          <Strip kind="info">{savingsWindow !== 'all' ? `${t.noWindowDataTitle} — ${t.noWindowDataSub}` : `${t.noDataTitle} — ${t.noDataSub}`}</Strip>
        )}
        <RatioMeter label={t.totalSavings} value={savingsPct} />

      <details className="card" open>
        <summary>
          <div className="card-head">
            <span className="card-icon" aria-hidden="true">▤</span>
            <span className="card-title">{t.distributionTitle}</span>
            <span className="card-status num">{segmentSum > 0 ? `${totals.estimated ? '~' : ''}${fmtKnown(segmentSum)} ${t.tokensUnit}` : '-'}</span>
            <span className="chevron" aria-hidden="true" />
          </div>
        </summary>
        <div className="card-body">
          {segmentSum > 0 ? (
            <>
              <div className="treemap" aria-hidden="true">
                {segments.map(s => {
                  const pct = Math.round((s.saved / segmentSum) * 100)
                  return (
                    <div key={s.name} className="treemap-seg" title={`${legendNames[s.name]}: ${s.saved.toLocaleString()} (${pct}%)`}
                      style={{ flex: `${s.saved} 1 0%`, background: `color-mix(in srgb, ${s.color} 68%, var(--surface-3))` }} />
                  )
                })}
              </div>
              <div className="legend">
                {legendOrder.map(name => {
                  const seg = segmentByName.get(name)
                  if (!seg) {
                    return (
                      <div key={name} className="legend-item">
                        <i className="legend-dot" style={{ background: toolColors[name] }} aria-hidden="true" />
                        <span className="legend-name">{legendNames[name]}</span>
                        <span className="legend-value">—</span>
                      </div>
                    )
                  }
                  const pct = Math.round((seg.saved / segmentSum) * 100)
                  return (
                    <div key={name} className="legend-item">
                      <i className="legend-dot" style={{ background: seg.color }} aria-hidden="true" />
                      <span className="legend-name">{legendNames[name]}</span>
                      <span className="legend-value" title={seg.saved.toLocaleString()}>
                        {seg.source === 'estimated' ? '~' : ''}{fmtKnown(seg.saved)} · {pct}%
                      </span>
                    </div>
                  )
                })}
              </div>
            </>
          ) : (
            <Strip kind="info">{t.noDistributionData}</Strip>
          )}
        </div>
      </details>
        </div>
      </section>

      <DiagnosticsCard
        t={t}
        netSavings={netSavings}
        windowName={savingsWindow}
        projectPath={indexPath || undefined}
      />

      {showLogs && (
        <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <div className="block-title">{t.logsTitle}</div>
          <div className="log-grid">
            {Object.entries(logs).map(([name, msg]) => (
              <div key={name} className="log-line">
                <span className="log-name">{name}:</span>
                <span className="log-msg" style={{ color: logColor(msg) }}>{msg}</span>
              </div>
            ))}
            {Object.keys(logs).length === 0 && <span className="filter-label">{t.loading}</span>}
          </div>
          {obsidianStats?.summary != null && (
            <div className="log-line">
              <span className="log-name">obsidian:</span>
              <span className="log-msg">{String(obsidianStats.summary ?? '')}</span>
            </div>
          )}
          {kiroPower && (
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10, flexWrap: 'wrap' }}>
              <span title={kiroPower.power_dir} className="filter-label log-msg">
                <span style={{ color: 'var(--blue)', fontWeight: 600 }}>{t.kiroPower}: </span>
                {kiroPower.installed ? t.kiroPowerInstalled : t.kiroPowerNotInstalled} · {kiroPower.activation_status || 'unknown'} · {t.kiroPowerMCPs}: codebase {kiroPower.mcps?.codebase ? 'on' : 'missing'} · obsidian {kiroPower.mcps?.obsidian ? 'on' : 'missing'}
                {kiroPower.activation_hint ? ` · ${kiroPower.activation_hint}` : ''}
                {kiroPower.errors && kiroPower.errors.length > 0 ? ` · ${kiroPower.errors.join(', ')}` : ''}
              </span>
              <Button
                variant="ghost"
                size="xs"
                label={refreshingKiroPower ? t.refreshing : t.kiroPowerRefresh}
                loading={refreshingKiroPower}
                onClick={async () => {
                  setRefreshingKiroPower(true)
                  try { setKiroPower(await api.refreshKiroPower()) } catch { /* */ }
                  setRefreshingKiroPower(false)
                }}
              />
            </div>
          )}
        </div>
      )}

      <section className="section-stack">
        <div className="section-title">
          <span>{t.toolsSessionTitle}</span>
          <button className="btn-ghost" aria-pressed={allOpen} onClick={toggleAllTools}>
            {allOpen ? t.collapseAll : t.expandAll}
          </button>
        </div>
        <div className="tools-grid" ref={toolsGridRef}>
          <CardCodebase
            indexPath={indexPath} repoName={repoName}
            isIndexed={isIndexed} indexing={indexing} openingGraph={openingGraph}
            configuringMCP={configuringMCP} mcpRegistry={mcpRegistry} indexError={indexError}
            configureFeedback={configureFeedback}
            t={t} component={codebaseComponent}
            getDetail={getDetail} badge={s => badge(s, t)}
            setIndexPath={selectProject} onIndex={handleIndex}
            onOpenGraph={handleOpenGraph}
            onConfigure={() => handleConfigureMCP('codebase')}
            onDismissFeedback={() => setConfigureFeedback(null)}
          />
          <CardRTK
            indexPath={indexPath} repoName={repoName}
            t={t} component={rtkComponent}
            getDetail={getDetail} badge={s => badge(s, t)}
            fmtUptimeFromDet={fmtUptimeFromDet}
          />
          <CardHeadroom
            det={getDetail('headroom')}
            component={headroomComponent}
            badge={s => badge(s, t)}
            repoName={repoName} indexPath={indexPath} t={t}
            onStart={async () => { await api.headroomStart(); setTimeout(pollAll, 2000) }}
            onStop={async () => { await api.headroomStop(); setTimeout(pollAll, 1000) }}
            onOpenStats={async () => {
              const r = await api.getHeadroomStatsURL()
              if (r.url) window.open(r.url)
              if (r.started) setTimeout(pollAll, 2000)
            }}
          />
          <CardObsidian
            det={getDetail('obsidian')}
            component={obsidianComponent}
            badge={s => badge(s, t)}
            repoName={repoName} indexPath={indexPath} obsidianCount={obsidianCount}
            obsidianStats={obsidianStats}
            savingBrain={savingBrain} openingBrain={openingBrain} openingDir={openingDir}
            summarizing={summarizing} configuringMCP={configuringMCP}
            mcpRegistry={mcpRegistry} searchQuery={searchQuery}
            saveType={saveType} saveContent={saveContent} searchResult={searchResult}
            configureFeedback={configureFeedback}
            t={t}
            setSaveType={setSaveType} setSaveContent={setSaveContent} setSearchQuery={setSearchQuery}
            onSave={async () => {
              if (!saveContent) return
              setSavingBrain(true)
              try { await api.saveBrain(saveType, saveContent); setSaveContent(''); pollAll() } catch { /* */ }
              setSavingBrain(false)
            }}
            onSearch={async () => { await handleSearch(); pollAll() }}
            onSummarize={async () => {
              setSummarizing(true)
              try {
                const r = await api.summarizeBrain()
                if (r.summary) { setObsidianStats(s => s ? { ...s, summary: r.summary as string } : null); pollAll() }
              } catch { /* */ }
              setSummarizing(false)
            }}
            onOpenVault={async () => { setOpeningBrain(true); try { await api.openBrain() } catch { /* */ }; setOpeningBrain(false) }}
            onOpenDir={async () => { setOpeningDir(true); try { await api.openBrainDir() } catch { /* */ }; setOpeningDir(false) }}
            onConfigure={() => handleConfigureMCP('obsidian')}
            onDismissFeedback={() => setConfigureFeedback(null)}
          />
          <CardOptimizer
            t={t} badge={s => badge(s, t)}
            window={savingsWindow}
            projectPath={indexPath || undefined}
            payload={telemetry}
            onHousekeeper={async (apply) => {
              const r = await api.runHousekeeper('deep', apply)
              pollAll()
              return r
            }}
          />
          <CardSession t={t} badge={s => badge(s, t)} projectPath={indexPath || undefined} session={session} onResetStats={pollAll} />
        </div>
      </section>

      <footer className="app-foot">
        <span>{t.footerTagline}</span>
        <span>{t.footerLocalFirst}{releaseVersion ? ` · ${releaseVersion}` : ''}</span>
      </footer>
      </main>
    </>
  )
}

function fmtUptimeFromDet(det: ToolDetail | undefined): string {
  if (!det || !Number.isFinite(det.uptime_secs) || det.uptime_secs < 0) return ''
  if (det.uptime_secs === 0 && det.uptime_label) return det.uptime_label
  if (det.uptime_secs === 0) return ''
  return fmtUptime(det.uptime_secs) || ''
}

// DiagnosticsCard keeps the net-savings derivation one level below the hero
// and pairs it with the real activity series. The series is fetched only when
// the card is open, and every bucket is a real ledger span.
function DiagnosticsCard({ t, netSavings, windowName, projectPath }: {
  t: Record<string, string>
  netSavings: api.NetSavingsReport | null
  windowName: string
  projectPath?: string
}) {
  const [open, setOpen] = useState(false)
  const [result, setResult] = useState<{ windowName: string; projectPath?: string; series: Timeseries | null }>()
  const current = result?.windowName === windowName && result.projectPath === projectPath ? result : undefined
  const series = current?.series

  useEffect(() => {
    if (!open) return
    let cancelled = false
    api.getTimeseries(windowName, projectPath)
      .then(series => { if (!cancelled) setResult({ windowName, projectPath, series }) })
      .catch(() => { if (!cancelled) setResult({ windowName, projectPath, series: null }) })
    return () => { cancelled = true }
  }, [open, windowName, projectPath])

  const net = metricText(netSavings?.net_estimated_tokens, netSavings?.metric_provenance?.net_estimated_tokens)
  const points = series?.points ?? []
  const maxInput = Math.max(0, ...points.map(p => p.input))
  const maxSaved = Math.max(0, ...points.map(p => p.saved))
  const maxActivity = Math.max(maxInput, maxSaved)
  const hasActivity = maxInput > 0 || maxSaved > 0

  return (
    <details className="card" onToggle={e => setOpen((e.target as HTMLDetailsElement).open)}>
      <summary>
        <div className="card-head">
          <span className="card-icon" aria-hidden="true">⌗</span>
          <span className="card-title">{t.diagnosticsTitle}</span>
          <span className="card-status">
            {t.netSavingsLabel} <strong className="num" style={{ color: net !== '-' ? 'var(--yellow)' : undefined }}>{net}</strong>
          </span>
          <span className="chevron" aria-hidden="true">▶</span>
        </div>
      </summary>
      <div className="card-body section-stack">
        <div className="metrics-3 diagnostics-metrics">
          <Metric size="sm" label={t.diagNet} value={net} color="var(--yellow)" />
          <Metric size="sm" label={t.diagGross} value={metricText(netSavings?.gross_avoided_tokens, netSavings?.metric_provenance?.avoided_tokens)} color="var(--green)" />
          <Metric size="sm" label={t.diagSchemaTax} value={metricText(netSavings?.startup_schema_tax_tokens, netSavings?.metric_provenance?.startup_schema_tax_tokens)} color="var(--peach)" />
          <Metric size="sm" label={t.diagInstructionTax} value={metricText(netSavings?.managed_instruction_tax_tokens, netSavings?.metric_provenance?.managed_instruction_tax_tokens)} color="var(--peach)" />
          <Metric size="sm" label={t.diagCompressionMeta} value={metricText(netSavings?.compression_metadata_tokens, netSavings?.metric_provenance?.compression_metadata_tokens)} color="var(--peach)" />
        </div>
        {netSavings && (
          <Strip kind="info">
            provenance: {netSavings.provenance} · startup catalogs: {netSavings.startup_tax_coverage.measured_mcps}/{netSavings.startup_tax_coverage.total_mcps} measured · context: {netSavings.coverage_context_requests}/{netSavings.coverage_requests} · compression metadata: {netSavings.coverage_compression_metadata_requests}/{netSavings.coverage_requests}{netSavings.reason ? ` · ${netSavings.reason}` : ''}
          </Strip>
        )}
        <div>
          <div className="section-title" style={{ marginBottom: 8 }}>
            <span className="section-meta">{t.activityTitle}</span>
            <span className="section-meta">{series?.window === 'all' ? '30d' : series?.window ?? windowName}</span>
          </div>
          {hasActivity ? (
            <div className="spark" role="img" aria-label={`${t.activityTitle} (${series?.window === 'all' ? '30d' : series?.window ?? windowName}): ${t.activityInput} ${fmtKnown(points.reduce((sum, p) => sum + p.input, 0))} · ${t.activitySaved} ${fmtKnown(points.reduce((sum, p) => sum + p.saved, 0))}`}>
              {points.map((p, i) => (
                <div key={p.t || i} className="spark-col" title={`${new Date(p.t * 1000).toLocaleTimeString()} · in ${p.input} · saved ${p.saved}`}>
                  {p.input > 0 && <div className="spark-bar input" style={{ height: `${(p.input / maxActivity) * 100}%` }} />}
                  {p.saved > 0 && <div className="spark-bar saved" style={{ height: `${(p.saved / maxActivity) * 100}%` }} />}
                </div>
              ))}
            </div>
          ) : (
            <Strip kind="info">{current ? t.noActivityData : t.loading}</Strip>
          )}
          <div className="legend" style={{ marginTop: 8 }}>
            <div className="legend-item"><i className="legend-dot" style={{ background: 'var(--ctp-lavender)' }} aria-hidden="true" /><span className="legend-name">{t.activityInput}</span></div>
            <div className="legend-item"><i className="legend-dot" style={{ background: 'var(--ctp-peach)' }} aria-hidden="true" /><span className="legend-name">{t.activitySaved}</span></div>
          </div>
        </div>
      </div>
    </details>
  )
}
