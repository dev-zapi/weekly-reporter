import { Link } from 'react-router'
import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { sessionJSON, syncOperation, type PendingChange, type PendingChangePage, type SyncReceipt } from './api'
import { SyncReceiptDetails } from './sync-receipt'
import styles from './workspace.module.css'

type ChangeLists = { pending: PendingChange[]; resolved: PendingChange[]; before?: number }

export function PendingChanges({ path, refreshKey, disabled, onConfirmSync }: {
  path: string
  refreshKey: string
  disabled: boolean
  onConfirmSync: (change: PendingChange, retryTurnId?: number) => Promise<void>
}) {
  const endpoint = `${path}/pending-changes`
  const [lists, setLists] = useState<ChangeLists>({ pending: [], resolved: [] })
  const [selected, setSelected] = useState<number[]>([])
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  const fetchChanges = useCallback(async (signal?: AbortSignal): Promise<ChangeLists> => {
    const [pending, resolved] = await Promise.all([
      sessionJSON<PendingChangePage>(`${endpoint}?status=pending`, { signal }),
      sessionJSON<PendingChangePage>(`${endpoint}?status=resolved`, { signal }),
    ])
    return { pending: pending.changes, resolved: resolved.changes, before: resolved.before }
  }, [endpoint])

  const receiveChanges = useCallback((result: ChangeLists) => {
    setLists(result)
    setSelected((current) => current.filter((id) => result.pending.some((change) => change.id === id)))
  }, [])

  useEffect(() => {
    const request = new AbortController()
    void fetchChanges(request.signal).then((result) => {
      if (!request.signal.aborted) receiveChanges(result)
    }).catch((cause: unknown) => {
      if (!request.signal.aborted) setError(changeError(cause))
    })
    return () => request.abort()
  }, [fetchChanges, receiveChanges, refreshKey])

  async function mutate(changes: PendingChange[], action: 'confirm' | 'discard') {
    setSaving(true)
    setError('')
    const confirm = action === 'confirm'
    try {
      if (confirm || changes.length > 1) {
        await sessionJSON<PendingChangePage>(`${endpoint}/${action}`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            changes: changes.map(({ id, version }) => ({ id, expectedVersion: version })),
          }),
        })
      } else {
        await sessionJSON<PendingChange>(`${endpoint}/${changes[0].id}/discard`, { method: 'POST' })
      }
      await fetchChanges().then(receiveChanges)
    } catch (cause) {
      const resolved = await Promise.all(changes.map(({ id }) =>
        sessionJSON<PendingChange>(`${endpoint}/${id}`).catch(() => undefined),
      ))
      await fetchChanges().then(receiveChanges).catch(() => undefined)
      const status = confirm ? 'confirmed' : 'discarded'
      if (!resolved.every((change) => change?.status === status)) setError(changeError(cause))
    } finally {
      setSaving(false)
    }
  }

  async function loadEarlier() {
    if (!lists.before) return
    setSaving(true)
    setError('')
    try {
      const page = await sessionJSON<PendingChangePage>(`${endpoint}?status=resolved&before=${lists.before}`)
      setLists((current) => ({
        ...current,
        resolved: [...current.resolved, ...page.changes.filter((change) => !current.resolved.some(({ id }) => id === change.id))],
        before: page.before,
      }))
    } catch (cause) {
      setError(changeError(cause))
    } finally {
      setSaving(false)
    }
  }

  if (!lists.pending.length && !lists.resolved.length && !error) return null
  const selection = lists.pending.filter((change) => change.operation !== syncOperation && selected.includes(change.id))
  return (
    <section className={styles.pending} aria-label="Pending changes">
      <h2>Pending changes</h2>
      {error && <p className={styles.error} role="alert">{error}</p>}
      {selection.length > 0 && (
        <div className={styles.changeActions}>
          <Button size="sm" disabled={disabled || saving} onClick={() => void mutate(selection, 'confirm')}>
            Confirm selected ({selection.length})
          </Button>
          <Button size="sm" variant="outline" disabled={disabled || saving} onClick={() => void mutate(selection, 'discard')}>
            Discard selected ({selection.length})
          </Button>
        </div>
      )}
      {lists.pending.map((change) => (
        <ChangeCard key={change.id} value={change}>
          <div className={styles.changeActions}>
            {change.operation !== syncOperation && <label>
              <input
                type="checkbox"
                aria-label={`Select ${change.target}`}
                checked={selected.includes(change.id)}
                disabled={disabled || saving}
                onChange={(event) => {
                  const checked = event.currentTarget.checked
                  setSelected((current) => checked ? [...current, change.id] : current.filter((id) => id !== change.id))
                }}
              />
              Select
            </label>}
            {change.operation === syncOperation ? (
              <Button size="sm" disabled={disabled || saving} onClick={() => void onConfirmSync(change)}>Confirm sync</Button>
            ) : (
              <Button size="sm" aria-label={`Confirm ${change.target}`} disabled={disabled || saving} onClick={() => void mutate([change], 'confirm')}>
                Confirm
              </Button>
            )}
            <Button size="sm" variant="outline" aria-label={`Discard ${change.target}`} disabled={disabled || saving} onClick={() => void mutate([change], 'discard')}>
              Discard
            </Button>
          </div>
        </ChangeCard>
      ))}
      {lists.resolved.length > 0 && (
        <details className={styles.changeHistory}>
          <summary>Change receipts</summary>
          {lists.resolved.map((change) => {
            const sync = change.operation === syncOperation && change.result ? change.result as SyncReceipt : undefined
            return (
              <ChangeCard key={change.id} value={change}>
                {sync && sync.sources.some((source) => source.branches.some((branch) => branch.status !== 'success')) && (
                  <Button size="sm" disabled={disabled || saving} onClick={() => void onConfirmSync(change, sync.turnId)}>
                    Retry remaining branches
                  </Button>
                )}
              </ChangeCard>
            )
          })}
          {lists.before && (
            <Button size="sm" variant="outline" disabled={saving} onClick={() => void loadEarlier()}>
              Load earlier receipts
            </Button>
          )}
        </details>
      )}
    </section>
  )
}

const changeLabels: Record<string, string> = {
  'plans.create': 'Create plan item',
  'plans.update': 'Edit plan item',
  'plans.delete': 'Delete plan item',
  'plans.defer': 'Defer plan item',
  'plan_comments.add': 'Add plan item comment',
  'plan_comments.delete': 'Delete plan item comment',
  'collect_sources.sync': 'Sync collection sources',
  'events.create': 'Create event',
  'reports.create': 'Create report',
  'reports.update': 'Edit report title',
  'reports.delete': 'Delete report',
  'reports.regenerate_source': 'Regenerate source drafts',
  'events.update': 'Edit event',
  'events.delete': 'Delete event',
  'tags.rename': 'Rename tag',
  'tags.delete': 'Remove tag',
  'templates.create': 'Create template',
  'templates.clone': 'Clone template',
  'templates.update': 'Edit template',
  'templates.delete': 'Delete template',
  'ai_styles.create': 'Create AI style',
  'ai_styles.update': 'Edit AI style',
  'ai_styles.delete': 'Delete AI style',
  'ai_styles.set_default': 'Set default AI style',
}

function ChangeCard({ value, children }: { value: PendingChange; children?: ReactNode }) {
  return (
    <details className={styles.receipt}>
      <summary>
        <span>{value.target}</span>
        <span>{value.status === 'pending' ? changeLabels[value.operation] ?? value.operation
          : value.status === 'confirmed' ? 'Confirmed' : 'Discarded'}</span>
      </summary>
      {value.status !== 'pending' && <p className={styles.evidence}>{changeLabels[value.operation] ?? value.operation}</p>}
      <p>{value.reason}</p>
      {value.source.evidence && <p className={styles.evidence}>Uses data from {value.source.evidence.operation}</p>}
      {value.status === 'confirmed' && <ChangeResult value={value} />}
      <dl className={styles.changeDiff}>
        {value.diff.map(({ target, field, before, after }, index) => (
          <div key={index}>
            <dt>{target ? `${target} · ${field}` : field}</dt>
            <dd>
              {before != null && <del>{diffValue(before)}</del>}
              {after != null && <ins>{diffValue(after)}</ins>}
            </dd>
          </div>
        ))}
      </dl>
      {children}
    </details>
  )
}

function ChangeResult({ value }: { value: PendingChange }) {
  if (!value.result || typeof value.result !== 'object') return null
  if (value.operation === syncOperation) return <SyncReceiptDetails value={value.result as SyncReceipt} />
  const result = value.result as Record<string, unknown>
  if (value.operation.startsWith('templates.') || value.operation.startsWith('ai_styles.')) {
    const isTemplate = value.operation.startsWith('templates.')
    const resource = isTemplate ? 'Template' : 'AI style'
    const material = (isTemplate ? result.template : result.style) as { id?: number } | undefined
    if (typeof material?.id === 'number') return <p>{resource} #{material.id}</p>
    if (result.deleted === true && typeof result.id === 'number') return <p>{resource} #{result.id} deleted</p>
  }
  if (value.operation === 'events.create' && typeof result.id === 'number') {
    return <p>Recorded event #{result.id}</p>
  }
  if (typeof result.id === 'number') {
    switch (value.operation) {
      case 'reports.create':
      case 'reports.update':
      case 'reports.regenerate_source':
        return <p><Link to={`/reports/${result.id}`}>Open report #{result.id}</Link></p>
      case 'reports.delete':
        return <p>Deleted report #{result.id}</p>
      case 'plans.create':
        return <p>Created plan item #{result.id}</p>
      case 'plans.update':
        return <p>Updated plan item #{result.id}</p>
      case 'plans.defer':
        return <p>Carried forward to plan item #{result.id}</p>
      case 'plans.delete':
        return <p>Deleted plan item #{result.id}</p>
      case 'plan_comments.add':
        return <p>Added plan item comment #{result.id}</p>
      case 'plan_comments.delete':
        return <p>Deleted plan item comment #{result.id}</p>
    }
  }
  if (value.operation === 'tags.rename' && typeof result.eventsUpdated === 'number') {
    return <p>Updated {result.eventsUpdated} {result.eventsUpdated === 1 ? 'event' : 'events'}</p>
  }
  if (value.operation === 'tags.delete' && typeof result.removed === 'number') {
    return <p>Removed from {result.removed} {result.removed === 1 ? 'event' : 'events'}</p>
  }
  return null
}

function diffValue(value: unknown): string {
  if (typeof value === 'string') return value
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  return JSON.stringify(value)
}

function changeError(cause: unknown): string {
  return cause instanceof Error ? cause.message : 'Could not update the pending changes.'
}
