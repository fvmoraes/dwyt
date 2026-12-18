import { useState, useEffect } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import FileBrowser from '../components/FileBrowser'
import Logo from '../components/Logo'
import LangToggle from '../components/LangToggle'
import { CardHeader, CardPeek, Metric, Strip } from '../components/CardParts'
import { useLang } from '../LangContext'
import * as api from '../api'

type ToolSource = { mode: 'dwyt' | 'external', path?: string }
const defaultSources = (): Record<string, ToolSource> => ({
  cbmcp: { mode: 'dwyt' }, obsidian: { mode: 'dwyt' },
  headroom: { mode: 'dwyt' }, rtk: { mode: 'dwyt' },
})

const TOOL_ICONS: Record<string, string> = { cbmcp: '⌗', obsidian: '✦', headroom: '∿', rtk: '❯' }

export default function SetupWizard() {
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const { t } = useLang()

  const TOOLS = [
    { id: 'cbmcp',    label: t.toolCodebase, desc: t.cbmcpDesc    },
    { id: 'obsidian', label: t.toolObsidian, desc: t.obsidianDesc },
    { id: 'headroom', label: t.toolHeadroom, desc: t.headroomDesc },
    { id: 'rtk',      label: t.toolRTK,      desc: t.rtkDesc      },
  ]
  const IAS = [
    { id: 'claude',   label: 'Claude Code',    desc: t.claudeDesc   },
    { id: 'codex',    label: 'Codex',          desc: t.codexDesc    },
    { id: 'copilot',  label: 'GitHub Copilot', desc: t.copilotDesc  },
    { id: 'kiro',     label: 'Kiro',           desc: t.kiroDesc     },
    { id: 'cursor',   label: 'Cursor',         desc: t.cursorDesc   },
    { id: 'opencode', label: 'OpenCode',       desc: t.opencodeDesc },
    { id: 'windsurf', label: 'Windsurf',       desc: t.windsurfDesc },
    { id: 'continue', label: 'Continue',       desc: t.continueDesc },
  ]

  const [tools,       setTools]       = useState<string[]>(['cbmcp', 'rtk', 'headroom', 'obsidian'])
  const [ias,         setIas]         = useState<string[]>([])
  const [projectPath, setProjectPath] = useState('')
  const [saving,      setSaving]      = useState(false)
  const [clientWarning, setClientWarning] = useState(false)
  const [installing,  setInstalling]  = useState(false)
  const [installProgress, setInstallProgress] = useState<Record<string, string>>({})
  const [ready,       setReady]       = useState(false)
  const [toolSources, setToolSources] = useState<Record<string, ToolSource>>(defaultSources)
  const [saveError, setSaveError] = useState('')
  const [providers, setProviders] = useState<string[]>([])
  const [browseOpen, setBrowseOpen] = useState(false)

  useEffect(() => {
    const urlProject = searchParams.get('project')
    Promise.allSettled([
      api.loadSetup().catch(() => null),
      api.getCwd().catch(() => null),
    ]).then(([configRes, cwdRes]) => {
      const config  = configRes.status === 'fulfilled' ? configRes.value : null
      const cwdData = cwdRes.status    === 'fulfilled' ? cwdRes.value    : null
      if (config?.tools?.length) setTools(config.tools)
      if (config?.tool_sources) setToolSources({ ...defaultSources(), ...config.tool_sources })
      if (Array.isArray(config?.providers)) setProviders(config.providers)
      // AI clients start disabled by default; the user explicitly enables the
      // ones to install. Returning users keep their previously saved selection.
      setIas(config?.ias?.length ? config.ias : (config?.clients || []))
      setProjectPath(urlProject || config?.project_path || cwdData?.cwd || '')
      setReady(true)
    })
  }, [searchParams])

  useEffect(() => {
    if (!installing) return
    const timer = setInterval(async () => {
      try {
        const data = await api.getInstallStatus()
        setInstallProgress(data.tools || {})
        if (!data.installing) { setInstalling(false); navigate('/dashboard') }
      } catch { /* ignore */ }
    }, 1500)
    return () => clearInterval(timer)
  }, [installing, navigate])

  function toggle(list: string[], id: string, setter: (v: string[]) => void) {
    setter(list.includes(id) ? list.filter(x => x !== id) : [...list, id])
  }

  async function handleSave() {
    if (!projectPath) return
    if (ias.length === 0) { setClientWarning(true); return }
    setSaving(true)
    setSaveError('')
    const selectedTools = tools.includes('obsidian') ? tools : [...tools, 'obsidian']
    try {
      const config = { tools: selectedTools, ias, providers, project_path: projectPath, tool_sources: toolSources }
      await api.saveSetup(config)
      await api.installSetup(config)
      setInstalling(true)
    } catch (err) { setSaveError(err instanceof Error ? err.message : 'Unable to save setup') }
    finally { setSaving(false) }
  }

  function installIcon(s: string) {
    if (!s || s === 'pending')  return '⏳'
    if (s === 'installing')     return '↻'
    if (s === 'ok' || s.startsWith('external:')) return '✓'
    if (s.startsWith('skipped')) return '—'
    if (s.startsWith('error'))  return '✕'
    if (s.startsWith('warning')) return '!'
    return '⏳'
  }

  function isDoneStatus(s: string): boolean {
    return s === 'ok' || s.startsWith('external:') || s.startsWith('error') || s.startsWith('skipped') || s.startsWith('warning')
  }

  function calcProgress(progress: Record<string, string>): number {
    const entries = Object.values(progress)
    if (entries.length === 0) return 0
    const done = entries.filter(isDoneStatus).length
    return Math.round((done / entries.length) * 100)
  }

  // ── Installing screen ──────────────────────────────────────────────────────
  const TOOL_LABELS: Record<string, string> = {
    'cbmcp':    t.toolCodebase,
    'obsidian': t.toolObsidian,
    'headroom': t.toolHeadroom,
    'rtk':      t.toolRTK,
    'integrate': 'Setup',
    'index':    'Index',
  }
  function toolLabel(id: string): string {
    return TOOL_LABELS[id] || id
  }

  if (installing) {
    const pct = calcProgress(installProgress)
    const total = Object.keys(installProgress).length
    const done  = Object.values(installProgress).filter(isDoneStatus).length

    return (
      <div className="app" style={{ maxWidth: 640, justifyContent: 'center', paddingBottom: 24 }}>
        <Logo size={24} showText />
        <div className="section-title">
          <span>{t.installing}</span>
          {total > 0 && <span className="section-meta num">{done} / {total} · {pct}%</span>}
        </div>
        {total > 0 && (
          <div className="track" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={t.installing}>
            <div className="track-fill" style={{ width: `${pct}%`, background: pct === 100 ? 'var(--green)' : 'var(--blue)' }} />
          </div>
        )}
        <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
          {Object.keys(installProgress).length === 0 ? (
            <Strip kind="info">{t.starting}</Strip>
          ) : Object.entries(installProgress).map(([tool, s]) => {
            const isActive = s === 'installing'
            const isOk     = s === 'ok'
            const isErr    = s.startsWith('error')
            return (
              <div key={tool} className="row">
                <span className="card-icon" aria-hidden="true">{installIcon(s)}</span>
                <span style={{
                  flex: 1,
                  fontSize: 12.5,
                  minWidth: 0,
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  color: isActive ? 'var(--blue)' : isOk ? 'var(--text)' : isErr ? 'var(--red)' : 'var(--text-3)',
                  fontWeight: isActive ? 600 : 450,
                }}>{toolLabel(tool)}</span>
                <span className="row-value mono" style={{ color: isOk ? 'var(--green)' : isErr ? 'var(--red)' : isActive ? 'var(--blue)' : 'var(--text-3)' }}>{s}</span>
              </div>
            )
          })}
        </div>
      </div>
    )
  }

  // ── Loading ────────────────────────────────────────────────────────────────
  if (!ready) {
    return <div className="boot">{t.loading}</div>
  }

  const managedCount = tools.filter(id => (toolSources[id] || { mode: 'dwyt' }).mode === 'dwyt').length

  return (
    <main className="app">
      <header className="app-head">
        <Logo size={22} showText />
        <div className="head-actions">
          <LangToggle />
        </div>
      </header>

      <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
        <h1>{t.setupTitle}</h1>
        <span className="project-sub">{t.setupSubtitle}</span>
      </div>

      {clientWarning && (
        <Strip kind="error">{t.selectAtLeastOneClient}</Strip>
      )}
      {saveError && <Strip kind="error">{saveError}</Strip>}

      <div className="setup-stack">
        {/* ── Project ── */}
        <details className="card">
          <summary>
            <CardHeader icon="🗂" label={t.project} color="var(--text)" state="active" badgeText={{ icon: '', text: projectPath ? t.selectedLabel : t.noneSelected, color: projectPath ? 'var(--green)' : 'var(--text-3)' }} />
            <CardPeek value={projectPath || '-'} label={t.projectDirectoryLabel} />
          </summary>
          <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)', display: 'flex', flexDirection: 'column', gap: 8 }}>
            <div style={{ display: 'flex', gap: 8 }}>
              <input
                type="text"
                aria-label={t.project}
                value={projectPath}
                onChange={e => setProjectPath(e.target.value)}
                placeholder={t.projectPlaceholder}
                style={{ flex: 1 }}
              />
              <button className="icon-btn" aria-expanded={browseOpen} aria-controls="setup-file-browser"
                onClick={() => setBrowseOpen(v => !v)} title={t.browseDirectory}>🗂</button>
            </div>
            <div className="row">
              <span className="row-label">{t.projectDirectoryLabel}</span>
              <button className="btn-ghost" style={{ fontSize: 11.5 }} aria-expanded={browseOpen}
                onClick={() => setBrowseOpen(v => !v)}>
                {t.browseDirectory} <span className="chevron" aria-hidden="true" style={{ display: 'inline-block', transform: browseOpen ? 'rotate(90deg)' : 'none' }}>▶</span>
              </button>
            </div>
            {browseOpen && (
              <div id="setup-file-browser">
                <FileBrowser onSelect={setProjectPath} selected={projectPath} initialPath={projectPath} />
              </div>
            )}
          </div>
        </details>

        {/* ── Tools ── */}
        <details className="card">
          <summary>
            <CardHeader icon="⚙" label={t.tools} color="var(--text)" state="active" badgeText={{ icon: '', text: `${tools.length} ${t.of} ${TOOLS.length} ${t.selectedSuffix}`, color: 'var(--text-3)' }} />
            <CardPeek value={`${tools.length}/${TOOLS.length}`} label={t.selectedToolsLabel} />
          </summary>
          <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)' }}>
            <div className="setup-tool-grid">
              {TOOLS.map(tool => {
                const source = toolSources[tool.id] || { mode: 'dwyt' as const }
                const checked = tools.includes(tool.id)
                const locked = tool.id === 'obsidian'
                return (
                  <div key={tool.id} className="setup-tool">
                    <label style={{ display: 'flex', gap: 10, flex: 1, minWidth: 0, cursor: locked ? 'not-allowed' : 'pointer', alignItems: 'flex-start' }}>
                      <span className="check" style={{ marginTop: 1 }}>
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={locked}
                          onChange={() => toggle(tools, tool.id, setTools)}
                          aria-label={tool.label}
                        />
                        <span className="check-ring" aria-hidden="true">✓</span>
                      </span>
                      <span className="tool-info">
                        <span className="tool-name"><span className="card-icon" aria-hidden="true">{TOOL_ICONS[tool.id]}</span> {tool.label}</span>
                        <span className="tool-desc">{tool.desc}</span>
                        <span className="seg" role="group" aria-label={`${tool.label}: ${t.toolSource}`}>
                          {(['dwyt', 'external'] as const).map(mode => (
                            <button
                              key={mode}
                              type="button"
                              aria-pressed={source.mode === mode}
                              onClick={e => { e.preventDefault(); setToolSources(prev => ({ ...prev, [tool.id]: { ...prev[tool.id], mode } })) }}
                            >
                              {mode === 'dwyt' ? t.toolSourceManaged : t.toolSourceExternal}
                            </button>
                          ))}
                        </span>
                        {source.mode === 'external' && (
                          <input
                            type="text"
                            aria-label={`${tool.label}: ${t.toolSourcePath}`}
                            value={source.path || ''}
                            onChange={e => setToolSources(prev => ({ ...prev, [tool.id]: { mode: 'external', path: e.target.value } }))}
                            placeholder={t.toolSourcePath}
                          />
                        )}
                      </span>
                    </label>
                  </div>
                )
              })}
            </div>
          </div>
        </details>

        {/* ── AI Clients ── */}
        <details className="card">
          <summary>
            <CardHeader icon="⌥" label={t.clients} color="var(--text)" state="active" badgeText={{ icon: '', text: `${ias.length} ${t.of} ${IAS.length} ${t.selectedSuffix}`, color: 'var(--text-3)' }} />
            <CardPeek value={`${ias.length}/${IAS.length}`} label={t.selectedClientsLabel} />
          </summary>
          <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)' }}>
            <div className="client-grid">
              {IAS.map(ia => {
                const checked = ias.includes(ia.id)
                return (
                  <label key={ia.id} className="client-row" style={{ cursor: 'pointer' }}>
                    <span className="card-icon" aria-hidden="true">▤</span>
                    <span className="client-name" title={ia.desc}>{ia.label}</span>
                    <span className="check">
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => { toggle(ias, ia.id, setIas); if (clientWarning) setClientWarning(false) }}
                        aria-label={ia.label}
                      />
                      <span className="check-ring" aria-hidden="true">✓</span>
                    </span>
                  </label>
                )
              })}
            </div>
          </div>
        </details>

        {/* ── Installation summary ── */}
        <details className="card">
          <summary>
            <CardHeader icon="≡" label={t.installationSummary} color="var(--text)" state="active" badgeText={{ icon: '', text: '', color: 'var(--text-3)' }} />
            <CardPeek value={`${tools.filter(id => id !== 'obsidian').length + 1} / ${ias.length}`} label={`${t.selectedToolsLabel} / ${t.selectedClientsLabel}`} />
          </summary>
          <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)', display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(170px, 1fr))', gap: 8 }}>
            <Metric label={t.selectedToolsLabel} value={String(tools.filter(id => id !== 'obsidian').length + 1)} size="sm" />
            <Metric label={t.selectedClientsLabel} value={String(ias.length)} size="sm" />
            <Metric label={t.managedToolsLabel} value={String(managedCount)} size="sm" />
          </div>
          <div className="actions" style={{ padding: '0 var(--pad) var(--pad)' }}>
            <span className="spacer" />
            <button onClick={() => navigate('/dashboard?' + searchParams.toString())}>{t.dashboard}</button>
            <button className="btn-primary" onClick={handleSave} disabled={saving || !projectPath}>
              {saving ? t.installing : `${t.install} →`}
            </button>
          </div>
        </details>
      </div>
    </main>
  )
}
