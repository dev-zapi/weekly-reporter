import { anchorStateLabels, type AnnotationImpact } from './impact'
import styles from './annotations.module.css'

export function AnnotationImpactSummary({
  title,
  impact,
  onReview,
}: {
  title: string
  impact: AnnotationImpact
  onReview?: (number: string, status: 'open' | 'resolved') => void
}) {
  const entries = [...impact.review, ...impact.recovered]
  return (
    <section className={styles.impact} aria-label={title}>
      <h3>{title}</h3>
      {entries.length > 0 ? (
        <>
          <p>{impact.review.length} to review · {impact.recovered.length} found automatically</p>
          <ul>
            {entries.map((entry) => (
              <li key={entry.number}>
                {onReview ? (
                  <button className={styles.threadButton} type="button" onClick={() => onReview(entry.number, entry.status)}>
                    Review {entry.number}
                  </button>
                ) : <strong>{entry.number}</strong>}
                <span>{anchorStateLabels[entry.after.state]}</span>
                <q>{entry.anchor.selector.exact}</q>
              </li>
            ))}
          </ul>
        </>
      ) : <p>No anchor changes.</p>}
    </section>
  )
}
