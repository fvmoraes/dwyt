import { useState, useEffect } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import FileBrowser from '../components/FileBrowser'
import Logo from '../components/Logo'
import LangToggle from '../components/LangToggle'
import { Strip } from '../components/CardParts'
import { useLang } from '../LangContext'
import * as api from '../api'

type ToolSource = { mode: 'dwyt' | 'external', path?: string }
const defaultSources = (): Record<string, ToolSource> => ({
  cbmcp: { mode: 'dwyt' }, obsidian: { mode: 'dwyt' },
  headroom: { mode: 'dwyt' }, rtk: { mode: 'dwyt' },
})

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
      <main className="app install-progress">
        <Logo size={24} showText />
        <div className="section-title">
          <h1>{t.installing}</h1>
          {total > 0 && <span className="section-meta num">{done} / {total} · {pct}%</span>}
        </div>
        {total > 0 && (
          <div className="track" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={t.installing}>
            <div className="track-fill" style={{ width: `${pct}%`, background: pct === 100 ? 'var(--green)' : 'var(--blue)' }} />
          </div>
        )}
        <div className="card progress-list" role="status">
          {Object.keys(installProgress).length === 0 ? (
            <Strip kind="info">{t.starting}</Strip>
          ) : Object.entries(installProgress).map(([tool, s]) => {
            const isActive = s === 'installing'
            const isOk     = s === 'ok'
            const isErr    = s.startsWith('error')
            return (
              <div key={tool} className="row">
                <span className="card-icon" aria-hidden="true">{installIcon(s)}</span>
                <span className="progress-tool">{toolLabel(tool)}</span>
                <span className="row-value mono" style={{ color: isOk ? 'var(--green)' : isErr ? 'var(--red)' : isActive ? 'var(--blue)' : 'var(--text-3)' }}>{s}</span>
              </div>
            )
          })}
        </div>
      </main>
    )
  }

  // ── Loading ────────────────────────────────────────────────────────────────
  if (!ready) {
    return <main className="boot"><span role="status">{t.loading}</span></main>
  }

  const managedCount = tools.filter(id => (toolSources[id] || { mode: 'dwyt' }).mode === 'dwyt').length

  return (
    <main className="app setup-page">
      <header className="app-head">
        <Logo size={22} showText />
        <div className="head-actions">
          <button className="btn-primary" onClick={handleSave} disabled={saving || !projectPath}>
            {saving ? t.installing : t.install}
          </button>
          <button onClick={() => navigate('/dashboard?' + searchParams.toString())}>{t.dashboard}</button>
          <LangToggle />
        </div>
      </header>

      <div className="setup-intro">
        <h1>{t.setupTitle}</h1>
        <span className="project-sub">{t.setupSubtitle}</span>
      </div>

      {clientWarning && (
        <Strip kind="error">{t.selectAtLeastOneClient}</Strip>
      )}
      {saveError && <Strip kind="error">{saveError}</Strip>}

      <div className="setup-stack">
        <details className="card setup-card" open>
          <summary>
            <SetupHeading icon="⌂" title={t.setupLocation} status={projectPath ? t.selectedLabel : t.noneSelected} />
          </summary>
          <div className="card-body setup-location">
            <label htmlFor="setup-project">{t.projectDirectoryLabel}</label>
            <div className="setup-input-group">
              <input
                id="setup-project"
                className="mono"
                type="text"
                value={projectPath}
                title={projectPath}
                onChange={e => setProjectPath(e.target.value)}
                placeholder={t.projectPlaceholder}
              />
              <button aria-expanded={browseOpen} aria-controls="setup-file-browser" onClick={() => setBrowseOpen(v => !v)}>
                {t.browseDirectory}
              </button>
            </div>
            <div id="setup-file-browser" hidden={!browseOpen}>
              {browseOpen && <FileBrowser onSelect={setProjectPath} selected={projectPath} initialPath={projectPath} />}
            </div>
          </div>
        </details>

        <details className="card setup-card" open>
          <summary>
            <SetupHeading icon="⚙" title={t.tools} status={`${tools.length} ${t.of} ${TOOLS.length} ${t.selectedSuffix}`} />
          </summary>
          <div className="card-body setup-tool-grid">
              {TOOLS.map(tool => {
                const source = toolSources[tool.id] || { mode: 'dwyt' as const }
                const checked = tools.includes(tool.id)
                const locked = tool.id === 'obsidian'
                return (
                  <div key={tool.id} className="setup-tool">
                    <label className="setup-choice">
                      <span className="check">
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={locked}
                          onChange={() => toggle(tools, tool.id, setTools)}
                          aria-label={tool.label}
                        />
                        <span className="check-ring" aria-hidden="true">✓</span>
                      </span>
                      <span className="setup-choice-text">
                        <span className="tool-name">{tool.label}</span>
                        <span className="tool-desc">{tool.desc}</span>
                      </span>
                    </label>
                    <div className="setup-tool-source">
                        <div className="seg" role="group" aria-label={`${tool.label}: ${t.toolSource}`}>
                          {(['dwyt', 'external'] as const).map(mode => (
                            <button
                              key={mode}
                              type="button"
                              aria-pressed={source.mode === mode}
                              onClick={() => setToolSources(prev => ({ ...prev, [tool.id]: { ...prev[tool.id], mode } }))}
                            >
                              {mode === 'dwyt' ? t.toolSourceManaged : t.toolSourceExternal}
                            </button>
                          ))}
                        </div>
                        {source.mode === 'external' && (
                          <input
                            type="text"
                            className="mono"
                            aria-label={`${tool.label}: ${t.toolSourcePath}`}
                            value={source.path || ''}
                            title={source.path}
                            onChange={e => setToolSources(prev => ({ ...prev, [tool.id]: { mode: 'external', path: e.target.value } }))}
                            placeholder={t.toolSourcePath}
                          />
                        )}
                    </div>
                  </div>
                )
              })}
          </div>
        </details>

        <details className="card setup-card" open>
          <summary>
            <SetupHeading icon="⌥" title={t.setupHarness} status={`${ias.length} ${t.of} ${IAS.length} ${t.selectedSuffix}`} />
          </summary>
          <div className="card-body client-grid">
              {IAS.map(ia => {
                const checked = ias.includes(ia.id)
                return (
                  <label key={ia.id} className="client-row setup-choice">
                    <span className="check">
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => { toggle(ias, ia.id, setIas); if (clientWarning) setClientWarning(false) }}
                        aria-label={ia.label}
                      />
                      <span className="check-ring" aria-hidden="true">✓</span>
                    </span>
                    <span className="setup-choice-text">
                      <span className="tool-name">{ia.label}</span>
                      <span className="tool-desc">{ia.desc}</span>
                    </span>
                  </label>
                )
              })}
          </div>
        </details>
      </div>

      <footer className="setup-summary">
        <h2>{t.installationSummary}</h2>
        <dl>
          <div><dt>{t.selectedToolsLabel}</dt><dd className="num">{tools.filter(id => id !== 'obsidian').length + 1}</dd></div>
          <div><dt>{t.selectedClientsLabel}</dt><dd className="num">{ias.length}</dd></div>
          <div><dt>{t.managedToolsLabel}</dt><dd className="num">{managedCount}</dd></div>
        </dl>
      </footer>
    </main>
  )
}

function SetupHeading({ icon, title, status }: { icon: string; title: string; status: string }) {
  return (
    <div className="card-head">
      <span className="card-icon" aria-hidden="true">{icon}</span>
      <h2 className="card-title">{title}</h2>
      <span className="card-status">{status}</span>
      <span className="chevron" aria-hidden="true" />
    </div>
  )
}
