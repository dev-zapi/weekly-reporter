import { useEffect, useState } from 'react'
import { apiFetch, traceSuffix } from '@/lib/api-client'
import { AnnotationImpactSummary } from './AnnotationImpactSummary'
import type { AnnotationImpact } from './impact'
import styles from './annotations.module.css'

type FinalConflict = 'FINAL_REVISION_CONFLICT' | 'SOURCE_REVISION_CONFLICT'
type ImpactResult = { impact: AnnotationImpact } | { error: string; conflict?: FinalConflict }

export function useAnnotationImpactPreview({
  path,
  content,
  finalContent,
  sourceRevision,
  finalRevision,
  enabled,
}: {
  path: string
  content: string
  finalContent: string
  sourceRevision: number
  finalRevision: number
  enabled: boolean
}) {
  const draft = content.trim()
  const relevant = enabled && draft.length > 0 && draft !== finalContent.trim()
  const [attempt, setAttempt] = useState(0)
  const [preview, setPreview] = useState<{ key: string; result: ImpactResult }>()
  const key = JSON.stringify([path, draft, sourceRevision, finalRevision, attempt])
  const result = preview?.key === key && relevant ? preview.result : undefined

  useEffect(() => {
    if (!relevant) return
    const controller = new AbortController()
    const timeout = window.setTimeout(async () => {
      try {
        const response = await apiFetch(`${path}/preview-impact`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ content: draft, sourceRevision, expectedFinalRevision: finalRevision }),
          signal: controller.signal,
        })
        const data = await response.json()
        if (controller.signal.aborted) return
        if (!response.ok || data.finalRevision !== finalRevision ||
            !Array.isArray(data.annotationImpact?.review) || !Array.isArray(data.annotationImpact?.recovered)) {
          setPreview({ key, result: {
            error: (data.error ?? 'Could not preview annotation impact.') + traceSuffix(response),
            conflict: response.status === 409 && (data.code === 'FINAL_REVISION_CONFLICT' || data.code === 'SOURCE_REVISION_CONFLICT')
              ? data.code : undefined,
          } })
          return
        }
        setPreview({ key, result: { impact: data.annotationImpact } })
      } catch (error) {
        if (!controller.signal.aborted) setPreview({ key, result: { error: (error as Error).message } })
      }
    }, 250)
    return () => {
      controller.abort()
      window.clearTimeout(timeout)
    }
  }, [draft, finalRevision, key, path, relevant, sourceRevision])

  return {
    relevant,
    result,
    retry: () => setAttempt((count) => count + 1),
    canSave: relevant && result !== undefined && 'impact' in result,
  }
}

export function AnnotationImpactPreview({
  relevant,
  result,
  onRetry,
}: {
  relevant: boolean
  result?: ImpactResult
  onRetry: (conflict?: FinalConflict) => void
}) {
  if (!relevant) return null
  if (!result) return <p className={styles.impactPending} role="status">Checking annotation impact…</p>
  if ('error' in result) {
    return (
      <div>
        <p className={styles.error} role="alert">{result.error}</p>
        <button className={styles.threadButton} type="button" onClick={() => onRetry(result.conflict)}>
          {result.conflict ? 'Reload latest report' : 'Retry annotation impact preview'}
        </button>
      </div>
    )
  }
  return <AnnotationImpactSummary title="Annotation impact preview" impact={result.impact} />
}
