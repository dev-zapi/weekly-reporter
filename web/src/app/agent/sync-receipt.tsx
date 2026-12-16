import type { SyncReceipt } from './api'
import styles from './workspace.module.css'

const labels = {
  running: 'Sync in progress',
  completed: 'Sync completed',
  partial: 'Sync partially completed',
  failed: 'Sync failed',
  stopped: 'Sync stopped',
}

export function SyncReceiptDetails({ value, interrupted }: { value: SyncReceipt; interrupted?: boolean }) {
  const status = interrupted && value.status === 'running' ? 'stopped' : value.status
  return (
    <section aria-label="Collection sync receipt">
      <p className={styles.status}>{labels[status]}</p>
      {value.sources.map((source) => (
        <div key={source.sourceId}>
          <p>{source.name} (#{source.sourceId})</p>
          <ul>
            {source.branches.map((branch) => (
              <li key={branch.name}>
                <strong>{branch.name}</strong>{' · '}
                {branch.status === 'success'
                  ? `${branch.commitsCount} ${branch.commitsCount === 1 ? 'commit' : 'commits'}, ${branch.eventsCount} new ${branch.eventsCount === 1 ? 'event' : 'events'}`
                  : branch.error ?? 'Pending'}
              </li>
            ))}
          </ul>
        </div>
      ))}
    </section>
  )
}
