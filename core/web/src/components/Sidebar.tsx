import { useEffect, useState, useCallback } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import * as api from '../api'
import { useLang } from '../LangContext'

interface Project {
  id: string
  path: string
  name: string
  active: boolean
  last_open: string
  indexed_at?: string
  nodes?: number
  edges?: number
}

interface Props {
  open: boolean
  onToggle: (open: boolean) => void
  projects: Project[]
  onProjectsLoaded: (projects: Project[]) => void
}

export default function Sidebar({ open, onToggle, projects, onProjectsLoaded }: Props) {
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const { t } = useLang()
  const [switching, setSwitching] = useState<string | null>(null)
  const [menuFor, setMenuFor] = useState<string | null>(null)
  const [removing, setRemoving] = useState<string | null>(null)

  const loadProjects = useCallback(async () => {
    try {
      const data = await api.getProjects()
      onProjectsLoaded(data.projects || [])
    } catch { /* ignore */ }
  }, [onProjectsLoaded])

  useEffect(() => {
    if (open) void loadProjects()
  }, [open, loadProjects])

  // Close the per-project menu when clicking anywhere outside it, and the
  // drawer itself on Escape.
  useEffect(() => {
    if (!menuFor) return
    const close = () => setMenuFor(null)
    window.addEventListener('click', close)
    return () => window.removeEventListener('click', close)
  }, [menuFor])

  useEffect(() => {
    if (!open) return
    const escape = (e: KeyboardEvent) => { if (e.key === 'Escape') onToggle(false) }
    window.addEventListener('keydown', escape)
    return () => window.removeEventListener('keydown', escape)
  }, [open, onToggle])

  async function switchTo(path: string) {
    setSwitching(path)
    try {
      const r = await fetch('/api/project/switch', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path }),
      })
      if (r.ok) {
        await loadProjects()
        navigate('/dashboard?project=' + encodeURIComponent(path))
      }
    } catch { /* ignore */ }
    setSwitching(null)
  }

  async function removeProject(path: string) {
    if (!window.confirm(t.removeProjectConfirm)) return
    setMenuFor(null)
    setRemoving(path)
    try {
      const r = await api.removeProject(path)
      await loadProjects()
      // If the active project was removed, follow the server's fallback.
      if (searchParams.get('project') === path) {
        if (r.active_project) {
          navigate('/dashboard?project=' + encodeURIComponent(r.active_project))
        } else {
          navigate('/dashboard')
        }
      }
    } catch { /* ignore */ }
    setRemoving(null)
  }

  return (
    <>
      <button
        className="sidebar-toggle"
        onClick={() => onToggle(!open)}
        aria-controls="projects"
        aria-expanded={open}
        aria-label={"☰ " + t.allRepos}
      >
        {open ? '✕' : '☰'}
      </button>

      {open && (
        <button className="sidebar-scrim" aria-label={t.allRepos} onClick={() => onToggle(false)} />
      )}

      <nav id="projects" aria-label={t.allRepos} data-open={open} inert={!open} className="sidebar">
        <div className="section-title" style={{ padding: '0 4px 10px' }}>
          <span>{t.allRepos}</span>
          <span className="section-meta num">{projects.length}</span>
        </div>

        {projects.length === 0 && (
          <div style={{ fontSize: 12, color: 'var(--text-3)', padding: '6px 4px' }}>
            {t.noProjectsHint}
          </div>
        )}

        {projects.map(p => {
          const isActive = p.active || searchParams.get('project') === p.path
          const isSwitching = switching === p.path
          const isRemoving = removing === p.path
          const menuOpen = menuFor === p.id
          return (
          <div key={p.id} style={{ position: 'relative', opacity: isSwitching || isRemoving ? 0.55 : 1 }}>
            <div style={{ display: 'flex', alignItems: 'stretch', gap: 4 }}>
              <button
                className="sidebar-item"
                style={{ flex: 1, minWidth: 0 }}
                onClick={() => !isSwitching && !isRemoving && switchTo(p.path)}
                disabled={isSwitching || isRemoving}
                aria-current={isActive || undefined}
                data-testid="sidebar-project-name"
                data-id={p.id}
              >
                <span className="s-name">
                  {isRemoving || isSwitching ? (
                    <span className="sidebar-folder" aria-hidden="true">{isRemoving ? '🗑' : '↻'}</span>
                  ) : (
                    <svg className="sidebar-folder" width="16" height="16" viewBox="0 0 20 20" aria-hidden="true">
                      <path d="M2.5 5.5a1 1 0 0 1 1-1h4l2 2h7a1 1 0 0 1 1 1v7a1 1 0 0 1-1 1h-13a1 1 0 0 1-1-1z"
                        fill="currentColor" fillOpacity="0.18" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" />
                    </svg>
                  )}
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {p.name || (p.path ? p.path.split(/[\\/]/).pop() : p.id)}
                  </span>
                  {p.id && <span className="badge-id" data-testid="sidebar-project-hash" data-id={p.id} title={p.id}>{p.id}</span>}
                </span>
                <span className="s-path">
                  {p.path}{p.indexed_at ? ` · ✓ ${new Date(p.indexed_at).toLocaleDateString()}` : ''}{p.nodes ? ` · ${p.nodes} nodes` : ''}
                </span>
              </button>
              <button
                className="icon-btn"
                style={{ alignSelf: 'flex-start', marginTop: 2 }}
                title={t.projectMenu}
                aria-haspopup="menu"
                aria-expanded={menuOpen}
                onClick={(e) => { e.stopPropagation(); setMenuFor(menuOpen ? null : p.id) }}
              >☰</button>
            </div>

            {menuOpen && (
              <div
                role="menu"
                onClick={(e) => e.stopPropagation()}
                style={{
                  position: 'absolute', right: 6, top: 30, zIndex: 1002,
                  background: 'var(--surface)', border: '1px solid var(--line-strong)',
                  borderRadius: 6, padding: 3, minWidth: 160,
                  boxShadow: '0 8px 24px rgba(0,0,0,0.45)',
                }}
              >
                <button
                  role="menuitem"
                  className="btn-danger"
                  style={{ width: '100%', justifyContent: 'flex-start', background: 'transparent', border: 'none' }}
                  onClick={() => removeProject(p.path)}
                >
                  🗑 {t.removeProject}
                </button>
              </div>
            )}
          </div>
        )})}
      </nav>
    </>
  )
}
