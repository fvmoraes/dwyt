import { useEffect, useState } from 'react'
import * as api from '../api'
import Button from './Button'

interface Props {
  t: Record<string, string>
}

function format(template: string, n: number): string {
  return template.replace('{n}', String(n))
}

// VaultMigrationCard surfaces the result of the startup vault-layout
// migration and offers a manual "Rename legacy vaults" button. It is
// intentionally compact: most of the time the report is empty (everything
// already canonical) and the card collapses to a single line. When there
// is real work pending, it expands into per-vault chips the user can act on
// (open the vault directory in Obsidian, see which ones could not be
// auto-named, etc.).
export default function VaultMigrationCard({ t }: Props) {
  const [report, setReport] = useState<api.VaultMigrationReport | null>(null)
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')

  const load = async () => {
    try {
      const r = await api.getVaultMigrationReport()
      setReport(r.report)
      setError('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }

  // eslint-disable-next-line react-hooks/set-state-in-effect
  useEffect(() => { void load() }, [])

  // Silent when there is nothing to act on: an all-canonical vault layout
  // (the steady state) must not render a title-and-button-only card.
  if (!report) return null
  if (report.migrated === 0 && report.unidentifiable === 0) {
    return null
  }

  async function runMigration() {
    setRunning(true)
    setError('')
    try {
      await api.runVaultMigration()
      // The POST reports what it just changed. Reload the dry-run state so a
      // successful migration disappears immediately instead of leaving a
      // stale "migrated" card on screen until the dashboard is refreshed.
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setRunning(false)
    }
  }

  const hasPending = report.unidentifiable > 0
  const migrated = report.migrated
  const pending = report.unidentifiable

  return (
    <details
      className="card"
      data-testid="vault-migration-card"
      data-migrated={migrated}
      data-pending={pending}
    >
      <summary>
        <div className="card-head">
          <span className="card-icon" aria-hidden="true">⚠</span>
          <span className="card-title" style={{ color: hasPending ? 'var(--yellow)' : 'var(--green)' }}>{t.vaultMigrationTitle}</span>
          <span />
          <span className="card-status">
            {migrated > 0 && <span style={{ color: 'var(--green)' }}>{format(t.vaultMigrationMigrated, migrated)}</span>}
            {pending > 0 && <span style={{ color: 'var(--yellow)' }}>{format(t.vaultMigrationPending, pending)}</span>}
          </span>
          <span className="chevron" aria-hidden="true">▶</span>
        </div>
      </summary>
      <div style={{ padding: 'var(--pad-sm) var(--pad) var(--pad)', display: 'flex', flexDirection: 'column', gap: 10 }}>
        {pending > 0 && (
          <div style={{ fontSize: 11, color: 'var(--text-3)' }}>
            {t.vaultMigrationPendingHelp}
          </div>
        )}
        {pending > 0 && (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
            {report.results
              .filter(r => r.status === 'unidentifiable' || r.status === 'skipped_reserved')
              .map(r => (
                <span
                  key={r.hash}
                  data-testid="vault-migration-pending-chip"
                  data-hash={r.hash}
                  data-status={r.status}
                  title={r.reason || r.status}
                  className="mono"
                  style={{
                    fontSize: 10.5,
                    padding: '2px 7px', borderRadius: 4,
                    background: 'rgba(249,226,175,0.12)',
                    border: '1px solid var(--yellow)',
                    color: 'var(--yellow)',
                  }}
                >
                  {r.legacy_name}
                </span>
              ))}
          </div>
        )}
        {error && (
          <div role="alert" data-testid="vault-migration-error" style={{ fontSize: 11, color: 'var(--red)' }}>
            {error}
          </div>
        )}
        <div className="actions">
          <Button
            variant={hasPending ? 'primary' : 'secondary'}
            size="xs"
            label={running ? t.vaultMigrationRunning : t.vaultMigrationRun}
            loading={running}
            onClick={runMigration}
          />
        </div>
      </div>
    </details>
  )
}
