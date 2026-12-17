import { Button } from '@/components/ui/button'
import type { ProposalAnchorJump } from '@/components/generation/ProposalReviewPanel'
import { anchorStateLabels, type AnchorLocation, type AnchorResolution, type AnnotationImpactItem } from './impact'
import styles from './annotations.module.css'

const actions = {
  resolve: 'Resolve',
  reanchor: 'Re-anchor',
  resolve_and_reanchor: 'Resolve and re-anchor',
}

export type ProposalAnnotation = AnnotationImpactItem & {
  body?: string
  handling?: {
    action: keyof typeof actions
    reply?: string
  }
  newStatus?: 'resolved'
  conflict?: string
}

export function ProposalAnnotationLedger({ entries, accepted, onJump }: {
  entries: ProposalAnnotation[]
  accepted: boolean
  onJump: (jump: ProposalAnchorJump) => void
}) {
  return (
    <section className={styles.proposalLedger} aria-label="Proposal annotation review">
      <h3>Annotation review</h3>
      <ol>
        {entries.map((entry) => (
          <li key={entry.id}>
            <div className={styles.proposalEntryHeading}>
              <strong>{entry.number || `Annotation #${entry.id}`}</strong>
              {entry.status && <span>{entry.status === 'open' ? 'Open' : 'Resolved'} · r{entry.revision}</span>}
            </div>
            {entry.body && <p>{entry.body}</p>}
            {entry.conflict && <p role="alert" className={styles.error}>{entry.conflict}</p>}
            <div className={styles.proposalAnchors}>
              <AnchorPreview
                label="Previous anchor"
                resolution={entry.before}
                fallback={entry.anchor.selector?.exact}
                onJump={(location) => onJump({ document: 'previous', location })}
              />
              <AnchorPreview
                label="Candidate anchor"
                resolution={entry.after}
                onJump={(location) => onJump({ document: 'preview', location })}
              />
            </div>
            {entry.handling && (
              <div className={styles.proposalHandling}>
                <p>{accepted ? 'Applied action' : 'Proposed action'} · {actions[entry.handling.action]}</p>
                {entry.handling.reply && <p>Reply · {entry.handling.reply}</p>}
              </div>
            )}
          </li>
        ))}
      </ol>
    </section>
  )
}

function AnchorPreview({ label, resolution, fallback, onJump }: {
  label: string
  resolution: AnchorResolution
  fallback?: string
  onJump: (location: AnchorLocation) => void
}) {
  if (!resolution.state) return null
  const { block, start, end, candidates, state } = resolution
  const location = block && start !== undefined && end !== undefined ? { block, start, end } : undefined
  const quote = location ? [...location.block.text].slice(location.start, location.end).join('') : fallback
  return (
    <div className={styles.proposalAnchor}>
      <strong>{label}</strong>
      <span>{anchorStateLabels[state]}</span>
      {quote && <q>{quote}</q>}
      {location && (
        <Button type="button" size="sm" variant="outline" onClick={() => onJump(location)}>
          View {label.toLowerCase()}
        </Button>
      )}
      {candidates?.map((candidate, i) => (
        <Button type="button" size="sm" variant="outline" key={`${candidate.block.index}:${candidate.start}`} onClick={() => onJump(candidate)}>
          View {label.toLowerCase()} option {i + 1}
        </Button>
      ))}
    </div>
  )
}
