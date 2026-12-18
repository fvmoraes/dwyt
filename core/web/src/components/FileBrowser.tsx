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
        {loading && <span style={{ marginLeft: 6, color: 'var(--yellow)', fontSize: 11 }}>···</span>}
      </div>

      {/* Toolbar */}
      <div className="fb-toolbar">
        <button className="btn-xs" onClick={goUp}>{t.goUp}</button>
        <span className="mono" style={{ fontSize: 11, color: 'var(--text-3)', flex: 1, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{currentPath}</span>
        <button className="btn-primary btn-xs" onClick={() => onSelect(currentPath)}>{t.selectDir}</button>
      </div>

      {/* Listing */}
      <div className="fb-list">
        {loading && entries.length === 0 ? (
          <div style={{ padding: 10, fontSize: 12, color: 'var(--text-3)' }}>{t.loading}</div>
        ) : entries.length === 0 ? (
          <div style={{ padding: 10, fontSize: 12, color: 'var(--text-3)' }}>—</div>
        ) : entries.map(entry => (
          <button
            key={entry.path}
            className="fb-item"
            onClick={() => handleClick(entry)}
            aria-current={selected === entry.path || undefined}
          >
            <span aria-hidden="true" style={{ fontSize: 11, width: 14, textAlign: 'center' }}>{entry.is_dir ? '🗂' : '▤'}</span>
            <span style={{ flex: 1, fontWeight: selected === entry.path ? 600 : 450, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{entry.name}</span>
            {entry.is_dir && <span aria-hidden="true" style={{ color: 'var(--text-3)', fontSize: 10 }}>▶</span>}
          </button>
        ))}
      </div>
    </div>
  )
}
