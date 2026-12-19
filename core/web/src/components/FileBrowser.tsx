import { useState, useEffect } from 'react'
import * as api from '../api'
import { useLang } from '../LangContext'

interface FsEntry { name: string; path: string; is_dir: boolean }
interface Props {
  onSelect: (path: string) => void
  selected: string
  initialPath?: string
}

export default function FileBrowser({ onSelect, selected, initialPath }: Props) {
  const { t } = useLang()
  const [entries,     setEntries]     = useState<FsEntry[]>([])
  const [currentPath, setCurrentPath] = useState('')
  const [loading,     setLoading]     = useState(false)

  useEffect(() => { loadDir(initialPath && initialPath.startsWith('/') ? initialPath : '') }, [initialPath])

  async function loadDir(path: string) {
    setLoading(true)
    try {
      const data = await api.browseFs(path, 1)
      setCurrentPath(data.path || path || '/')
      setEntries(data.entries || [])
    } catch (e) { console.error(e) }
    setLoading(false)
  }

  function navigateTo(path: string) { loadDir(path); void onSelect(path) }
  function goUp() { navigateTo(currentPath.split('/').slice(0, -1).join('/') || '/') }
  function handleClick(e: FsEntry) { if (e.is_dir) { navigateTo(e.path) } else { onSelect(currentPath) } }

  const crumbs = currentPath.split('/').filter(Boolean)

  return (
    <div className="fb">
      {/* Breadcrumb */}
      <div className="fb-crumbs">
        <button onClick={() => navigateTo('/')} aria-label="/">/</button>
        {crumbs.map((part, i) => {
          const path = '/' + crumbs.slice(0, i + 1).join('/')
          return (
            <span key={path} style={{ display: 'flex', alignItems: 'center', gap: 2, flexShrink: 0 }}>
              <span style={{ color: 'var(--text-3)' }}>/</span>
              <button onClick={() => navigateTo(path)}>{part}</button>
            </span>
          )
        })}
        {loading && <span role="status" className="filter-label">{t.loading}</span>}
      </div>

      {/* Toolbar */}
      <div className="fb-toolbar">
        <button className="btn-xs" onClick={goUp}>{t.goUp}</button>
        <span className="mono fb-path" title={currentPath}>{currentPath}</span>
        <button className="btn-primary btn-xs" onClick={() => onSelect(currentPath)}>{t.selectDir}</button>
      </div>

      {/* Listing */}
      <div className="fb-list">
        {loading && entries.length === 0 ? (
          <div className="fb-empty">{t.loading}</div>
        ) : entries.length === 0 ? (
          <div className="fb-empty">—</div>
        ) : entries.map(entry => (
          <button
            key={entry.path}
            className="fb-item"
            onClick={() => handleClick(entry)}
            aria-current={selected === entry.path || undefined}
          >
            <span className="card-icon" aria-hidden="true">{entry.is_dir ? '⌑' : '▤'}</span>
            <span className="fb-name">{entry.name}</span>
            {entry.is_dir && <span className="chevron" aria-hidden="true" />}
          </button>
        ))}
      </div>
    </div>
  )
}
