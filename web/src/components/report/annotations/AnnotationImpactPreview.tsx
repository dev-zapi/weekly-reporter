import { useEffect, useState } from 'react'
import { apiFetch, traceSuffix } from '@/lib/api-client'
import { AnnotationImpactSummary } from './AnnotationImpactSummary'
import type { AnnotationImpact } from './impact'
import styles from './annotations.module.css'

export function AnnotationImpactPreview({
  path,
  content,
  finalContent,
  sourceRevision,
  finalRevision,
}: {
  path: string
  content: string
  finalContent: string
  sourceRevision: number
  finalRevision: number
}) {
  const draft = content.trim()
  const relevant = draft.length > 0 && draft !== finalContent.trim()
  const [preview, setPreview] = useState<{ draft: string; impact?: AnnotationImpact; error?: string }>()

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
        const result = await response.json()
        if (!response.ok) throw new Error((result.error ?? 'Could not preview annotation impact.') + traceSuffix(response))
        if (!controller.signal.aborted) setPreview({ draft, impact: result.annotationImpact })
      } catch (error) {
        if (!controller.signal.aborted) setPreview({ draft, error: (error as Error).message })
      }
    }, 250)
    return () => {
      controller.abort()
      window.clearTimeout(timeout)
    }
  }, [draft, finalRevision, path, relevant, sourceRevision])

  if (!relevant) return null
  if (preview?.draft !== draft) return <p className={styles.impactPending} role="status">Checking annotation impact…</p>
  if (preview.error) return <p className={styles.error} role="alert">{preview.error}</p>
  return preview.impact && <AnnotationImpactSummary title="Annotation impact preview" impact={preview.impact} />
}
