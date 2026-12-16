import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { sessionJSON, SessionRequestError, type ProposalRef } from '@/app/agent/api'
import { Button } from '@/components/ui/button'
import { ProposalDocumentViews, type ProposalAnchorJump } from '@/components/generation/ProposalReviewPanel'
import { ProposalAnnotationLedger, type ProposalAnnotation } from '@/components/report/annotations/ProposalAnnotationLedger'
import { AnnotationImpactSummary } from '@/components/report/annotations/AnnotationImpactSummary'
import type { AnnotationImpact } from '@/components/report/annotations/impact'
import { apiFetch, traceSuffix } from '@/lib/api-client'
import type { AudienceVariant, ReportVariant } from '@/lib/db/schema'
import styles from '@/components/generation/generation.module.css'
import reportStyles from './report-workspace.module.css'

export type ReportVariantWithProposal = ReportVariant & { agentProposalId?: number }

type AgentReview = ProposalRef & {
  content: string
  summary: string[]
  baselineContent: string
  finalRevision: number
  sourceChanged: boolean
  annotationImpact: AnnotationImpact
  annotationReview?: ProposalAnnotation[]
  annotationReviewVersion?: string
  writingMaterial: {
    receiptId: number
    template: { name: string }
    style: { label: string }
  }
  directEdits?: { finalRevision: number; createdAt: number }[]
}

type Adoption = {
  variant: ReportVariantWithProposal
  annotationImpact: AnnotationImpact
}

type FinalSource = {
  kind: 'agent' | 'legacy'
  proposalId: number
  sessionId: number
  sourceRevision: number
}

type LegacySource = FinalSource & {
  content: string
  baselineContent?: string
  templateName: string
  styleKey: string
}

function sourcePath(reportId: number, audience: AudienceVariant) {
  return `/api/agent/reports/${reportId}/sources/${audience}`
}

async function readSourceJSON<T>(path: string, signal: AbortSignal): Promise<T> {
  const response = await apiFetch(path, { signal })
  if (!response.ok) {
    const { error } = await response.json().catch(() => ({}))
    throw new Error((error || 'Could not load final sources.') + traceSuffix(response))
  }
  return response.json() as Promise<T>
}

export function FinalSources({ variant }: { variant: ReportVariantWithProposal }) {
  const { reportId, variant: audience, acceptedProposalId, agentProposalId } = variant
  const [open, setOpen] = useState(false)
  const [sources, setSources] = useState<FinalSource[]>()
  const [error, setError] = useState('')
  useEffect(() => {
    if (!open) return
    const request = new AbortController()
    void readSourceJSON<FinalSource[]>(sourcePath(reportId, audience), request.signal).then(setSources).catch((cause) => {
      if (!request.signal.aborted) setError((cause as Error).message)
    })
    return () => request.abort()
  }, [open, reportId, audience, acceptedProposalId, agentProposalId])

  if (!agentProposalId && !acceptedProposalId) return null
  return (
    <details className={reportStyles.reviewPanel} onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>Adopted final sources</summary>
      {error && <p role="alert">{error}</p>}
      {!sources && !error && open && <p role="status">Loading sources…</p>}
      <ul>
        {sources?.map((source) => {
          const current = source.kind === 'agent' ? agentProposalId === source.proposalId : !agentProposalId && acceptedProposalId === source.proposalId
          const params = new URLSearchParams({ audience })
          if (source.kind === 'agent') {
            params.set('proposalId', String(source.proposalId))
            params.set('proposalSessionId', String(source.sessionId))
          } else {
            params.set('legacyProposalId', String(source.proposalId))
          }
          return (
            <li key={`${source.kind}:${source.proposalId}`}>
              <Link to={`/reports/${reportId}?${params}`}>
                {source.kind === 'agent' ? 'Agent proposal' : 'Legacy proposal'} #{source.proposalId}
              </Link>
              {current && ' · Current source'}
            </li>
          )
        })}
      </ul>
    </details>
  )
}

export function LegacyFinalReview({ reportId, audience, proposalId }: {
  reportId: number
  audience: AudienceVariant
  proposalId: number
}) {
  const [source, setSource] = useState<LegacySource>()
  const [error, setError] = useState('')
  useEffect(() => {
    const request = new AbortController()
    void readSourceJSON<LegacySource>(`${sourcePath(reportId, audience)}/legacy/${proposalId}`, request.signal).then(setSource).catch((cause) => {
      if (!request.signal.aborted) setError((cause as Error).message)
    })
    return () => request.abort()
  }, [reportId, audience, proposalId])

  if (error) return <p role="alert">{error}</p>
  if (!source) return <p role="status">Loading adopted source…</p>
  return (
    <section className={styles.proposalPanel} aria-label="Legacy final source">
      <h2 className={styles.proposalTitle}>Legacy proposal #{proposalId}</h2>
      <p>Source revision r{source.sourceRevision} · {source.templateName} · {source.styleKey}</p>
      <ProposalDocumentViews content={source.content} baselineContent={source.baselineContent} />
    </section>
  )
}

export function AgentProposalReview({ sessionId, proposalId, reportId, audience, onAccepted }: {
  sessionId: number
  proposalId: number
  reportId: number
  audience: AudienceVariant
  onAccepted: (updated: ReportVariantWithProposal, impact: AnnotationImpact) => void
}) {
  const path = `/${sessionId}/proposals/${proposalId}`
  const [review, setReview] = useState<AgentReview>()
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [refreshReview, setRefreshReview] = useState(0)
  const [anchorJump, setAnchorJump] = useState<ProposalAnchorJump>()

  useEffect(() => {
    const request = new AbortController()
    void sessionJSON<AgentReview>(path, { signal: request.signal }).then(setReview).catch((cause) => {
      if (!request.signal.aborted) setNotice((cause as Error).message)
    })
    return () => request.abort()
  }, [path])

  async function decide(action: 'accept' | 'reject', reviewed: AgentReview) {
    setBusy(true)
    setNotice('')
    try {
      if (action === 'accept') {
        const adoption = await sessionJSON<Adoption>(`${path}/accept`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            expectedFinalRevision: reviewed.finalRevision,
            expectedAnnotationReviewVersion: reviewed.annotationReviewVersion,
          }),
        })
        onAccepted(adoption.variant, adoption.annotationImpact)
      } else {
        await sessionJSON<ProposalRef>(`${path}/reject`, { method: 'POST' })
      }
      setReview(await sessionJSON<AgentReview>(path))
    } catch (cause) {
      setNotice((cause as Error).message)
      if (cause instanceof SessionRequestError && cause.status === 409) {
        try {
          setReview(await sessionJSON<AgentReview>(path))
          setAnchorJump(undefined)
          setRefreshReview((count) => count + 1)
        } catch (error) {
          setNotice((error as Error).message)
          setReview(undefined)
        }
      }
    } finally {
      setBusy(false)
    }
  }

  if (review && (review.reportId !== reportId || review.audience !== audience)) {
    return <p role="alert">This proposal belongs to a different report or audience.</p>
  }

  return (
    <section className={styles.proposalPanel} aria-label="Agent final proposal">
      <div className={styles.proposalHeader}>
        <div>
          <h2 className={styles.proposalTitle}>Final proposal #{proposalId}</h2>
          <Link to={`/agent/${sessionId}`}>Return to Agent session</Link>
        </div>
        {review && <span className={styles.statusPill}>{({ pending: 'Pending review', accepted: 'Adopted', rejected: 'Rejected' })[review.status]}</span>}
      </div>
      {notice && <p role="alert">{notice}</p>}
      {!review && !notice && <p role="status">Loading proposal…</p>}
      {review && (
        <>
          <p>Source r{review.sourceRevision} · {review.status === 'accepted' ? 'Adopted final' : 'Final baseline'} r{review.finalRevision}</p>
          <p>Writing receipt #{review.writingMaterial.receiptId} · {review.writingMaterial.template.name} · {review.writingMaterial.style.label}</p>
          {review.summary.length > 0 && <ul className={styles.proposalSummary}>{review.summary.map((summary, index) => <li key={`${index}:${summary}`}>{summary}</li>)}</ul>}
          <ProposalDocumentViews
            key={refreshReview}
            content={review.content}
            baselineContent={review.baselineContent}
            initialTab={anchorJump?.document ?? (refreshReview > 0 ? 'diff' : 'preview')}
            anchorJump={anchorJump}
            annotationNavigation={Boolean(review.annotationReview?.length)}
          />
          <AnnotationImpactSummary
            title={review.status === 'accepted' ? 'Adoption annotation impact' : 'Annotation impact preview'}
            impact={review.annotationImpact}
          />
          {review.annotationReview && review.annotationReview.length > 0 && (
            <ProposalAnnotationLedger
              entries={review.annotationReview}
              accepted={review.status === 'accepted'}
              onJump={(jump) => {
                setAnchorJump(jump)
                setRefreshReview((count) => count + 1)
              }}
            />
          )}
          {review.directEdits?.map((edit) => <p key={edit.finalRevision}>Direct edit saved as final r{edit.finalRevision}</p>)}
          {review.status === 'pending' && (
            <>
              {review.sourceChanged && <p role="status">The source draft changed. Read current writing materials and create a new proposal in the Agent session.</p>}
              <div className={reportStyles.inlineActions}>
                <Button type="button" disabled={busy || review.sourceChanged || review.annotationReview?.some((entry) => entry.conflict)} onClick={() => void decide('accept', review)}>Adopt final</Button>
                <Button type="button" variant="outline" disabled={busy} onClick={() => void decide('reject', review)}>Reject proposal</Button>
              </div>
            </>
          )}
        </>
      )}
    </section>
  )
}
