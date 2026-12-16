import { useEffect, useLayoutEffect, useRef, useState, useId, type FormEvent, type KeyboardEvent, type PointerEvent } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { ReferencePreviewDialog } from '@/components/ReferencePreviewDialog'
import { apiFetch, traceSuffix } from '@/lib/api-client'
import type { AudienceVariant } from '@/lib/db/schema'
import { annotationBlocks, blockForElement, findReportBlock, type ReportBlock } from './blocks'
import { AnnotationThread, type AnnotationThreadData, type ThreadAction } from './AnnotationThread'
import { AnnotationImpactSummary } from './AnnotationImpactSummary'
import { anchorStateLabels, type AnnotationAnchor, type AnnotationImpact, type AnchorResolution } from './impact'
import { blockTextRange, mapBlockText, selectionOffsets } from './dom-map'
import styles from './annotations.module.css'

interface Annotation extends AnnotationThreadData {
  anchor: AnnotationAnchor
  resolution: AnchorResolution
}

interface Target {
  block: ReportBlock
  range?: [number, number]
}

type ReanchorAction = { kind: 're-anchor'; target: Target; resolve: boolean; reply: string }

function targetInput(target: Target) {
  return {
    blockIndex: target.block.index,
    blockId: target.block.id,
    start: target.range?.[0],
    end: target.range?.[1],
  }
}

function targetText(target: Target) {
  return target.range ? [...target.block.text].slice(...target.range).join('') : target.block.text
}

const remarkPlugins = [remarkGfm, annotationBlocks]
const savedHighlight = 'report-annotation'
const focusedHighlight = 'report-annotation-focused'

function getBlock(root: HTMLElement, block: ReportBlock): HTMLElement | undefined {
  return [...root.querySelectorAll<HTMLElement>('[data-report-block]')].find((element) => {
    const current = blockForElement(element)
    return current.index === block.index && current.id === block.id
  })
}

async function readResponse<T>(response: Response): Promise<T> {
  const result = await response.json()
  if (!response.ok) {
    throw new AnnotationRequestError((result.error ?? 'Could not access annotations') + traceSuffix(response), response.status)
  }
  return result as T
}

class AnnotationRequestError extends Error {
  constructor(message: string, readonly status: number) {
    super(message)
  }
}

export function AnnotatedFinal({
  reportID,
  audience,
  markdown,
  bodyClassName,
  citedAnnotation,
  citedReply,
  impact,
}: {
  reportID: number
  audience: AudienceVariant
  markdown: string
  bodyClassName: string
  citedAnnotation?: string
  citedReply?: string
  impact?: AnnotationImpact
}) {
  const path = `/api/reports/${reportID}/variants/${audience}/annotations`
  const documentRef = useRef<HTMLDivElement>(null)
  const ledgerRef = useRef<HTMLOListElement>(null)
  const ledgerID = useId()
  const sheetButton = useRef<HTMLButtonElement>(null)
  const sheetClose = useRef<HTMLButtonElement>(null)
  const [annotations, setAnnotations] = useState<Annotation[]>([])
  const [selection, setSelection] = useState<Target | null>(null)
  const [target, setTarget] = useState<Target | null>(null)
  const [draft, setDraft] = useState('')
  const [focused, setFocused] = useState(citedAnnotation ?? '')
  const [status, setStatus] = useState<Annotation['status'] | null>(citedAnnotation ? null : 'open')
  const [refresh, setRefresh] = useState(0)
  const [referenceID, setReferenceID] = useState<number | null>(null)
  const [linkError, setLinkError] = useState('')
  const linkLocated = useRef(false)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [saveError, setSaveError] = useState('')
  const [saving, setSaving] = useState(false)
  const [sheetOpen, setSheetOpen] = useState(Boolean(citedAnnotation))
  const [reviewOnly, setReviewOnly] = useState(false)
  const [focusRequest, setFocusRequest] = useState<{ number: string } | null>(null)
  const [reanchoring, setReanchoring] = useState<Annotation | null>(null)
  const [anchorTarget, setAnchorTarget] = useState<Target | null>(null)
  const [pickingAnchor, setPickingAnchor] = useState(false)
  const [resolveOnReanchor, setResolveOnReanchor] = useState(false)
  const [reanchorReply, setReanchorReply] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    void (async () => {
      try {
        if (status === null) {
          const response = await apiFetch(`${path}/${citedAnnotation}`, { signal: controller.signal })
          const annotation = await readResponse<Annotation>(response)
          if (!controller.signal.aborted) setStatus(annotation.status)
          return
        }
        const response = await apiFetch(`${path}?status=${status}`, { signal: controller.signal })
        const result = await readResponse<Annotation[]>(response)
        if (!controller.signal.aborted) {
          setLoadError('')
          setAnnotations(result)
        }
      } catch (error) {
        if (!controller.signal.aborted) {
          if (status === null) {
            setLinkError((error as Error).message)
            setStatus('open')
          } else {
            setLoadError((error as Error).message)
          }
        }
      } finally {
        if (status !== null && !controller.signal.aborted) setLoading(false)
      }
    })()
    return () => controller.abort()
  }, [path, status, refresh, citedAnnotation])

  useEffect(() => {
    if (loading || !citedAnnotation || linkLocated.current) return
    const cards = ledgerRef.current?.querySelectorAll<HTMLElement>('[data-annotation-card]')
    const card = cards && [...cards].find((item) => item.dataset.annotationCard === citedAnnotation)
    if (!card) return
    const replies = card.querySelectorAll<HTMLElement>('[data-annotation-reply]')
    const reply = citedReply && [...replies].find((item) => item.dataset.annotationReply === citedReply)
    const element = reply || card
    element.focus({ preventScroll: true })
    element.scrollIntoView({ block: 'center' })
    linkLocated.current = true
  }, [annotations, loading, citedAnnotation, citedReply])

  useEffect(() => {
    if (!focusRequest || loading) return
    const cards = ledgerRef.current?.querySelectorAll<HTMLElement>('[data-annotation-card]')
    const card = cards && [...cards].find((item) => item.dataset.annotationCard === focusRequest.number)
    card?.focus({ preventScroll: true })
    card?.scrollIntoView({ block: 'center' })
  }, [focusRequest, annotations, loading])

  function selectStatus(next: Annotation['status']) {
    if (status === next || saving) return
    setAnnotations([])
    setLoadError('')
    setSaveError('')
    setLoading(true)
    setReanchoring(null)
    setPickingAnchor(false)
    setStatus(next)
  }

  const linkedThread = annotations.find((item) => item.number === citedAnnotation)
  const missingReply = citedReply && linkedThread && !linkedThread.replies.some((entry) => String(entry.id) === citedReply)
  const errorMessage = loadError || saveError || linkError || (missingReply ? 'This reply is no longer available.' : '')
  const ordered = annotations.filter((item) => !reviewOnly || !item.resolution.block).sort((a, b) => (
    (a.resolution.block?.index ?? a.resolution.candidates?.[0]?.block.index ?? Number.MAX_SAFE_INTEGER)
    - (b.resolution.block?.index ?? b.resolution.candidates?.[0]?.block.index ?? Number.MAX_SAFE_INTEGER)
  ))
  const focusedIndex = ordered.findIndex((item) => item.number === focused)

  function focusCard(number: string) {
    setSheetOpen(true)
    setFocused(number)
    setFocusRequest({ number })
  }

  function reviewImpact(number: string, nextStatus: Annotation['status']) {
    if (saving) return
    setReviewOnly(false)
    selectStatus(nextStatus)
    focusCard(number)
  }

  function closeSheet() {
    setSheetOpen(false)
    window.requestAnimationFrame(() => sheetButton.current?.focus())
  }

  function moveFocus(direction: -1 | 1) {
    const next = focusedIndex < 0 && direction < 0 ? ordered.length - 1 : focusedIndex + direction
    if (ordered[next]) focusCard(ordered[next].number)
  }

  function startReanchor(annotation: Annotation) {
    setReanchoring(annotation)
    setSelection(null)
    setAnchorTarget(null)
    setPickingAnchor(false)
    setResolveOnReanchor(false)
    setReanchorReply('')
    setSaveError('')
    focusCard(annotation.number)
  }

  function handleReviewKeys(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === 'Escape' && sheetOpen) {
      closeSheet()
      return
    }
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || target || reanchoring || loading || saving) return
    if (event.target instanceof HTMLElement && event.target.closest('input, textarea, select, [contenteditable]')) return
    switch (event.key.toLowerCase()) {
      case 'j': moveFocus(1); break
      case 'k': moveFocus(-1); break
      case 'r':
        if (!ordered[focusedIndex]) return
        startReanchor(ordered[focusedIndex])
        break
      default: return
    }
    event.preventDefault()
  }

  useLayoutEffect(() => {
    const root = documentRef.current
    const ledger = ledgerRef.current
    if (!root || !ledger) return

    const saved = typeof Highlight === 'function' ? new Highlight() : null
    const selected = typeof Highlight === 'function' ? new Highlight() : null
    const painted = new Set<HTMLElement>()
    const anchored = new Map<string, HTMLElement>()
    for (const annotation of annotations) {
      const { block, start, end } = annotation.resolution
      if (!block || start === undefined || end === undefined) continue
      const element = getBlock(root, block)
      if (!element) continue
      anchored.set(annotation.number, element)
      const active = annotation.number === focused
      const wholeBlock = annotation.anchor.selector.kind === 'block'
      if (wholeBlock || !saved || !selected) {
        if (active || !element.dataset.annotationHighlight) {
          element.dataset.annotationHighlight = active ? 'focused' : 'saved'
        }
        painted.add(element)
      } else {
        const map = mapBlockText(element)
        const range = map.text === block.text ? blockTextRange(map, start, end) : null
        if (range) (active ? selected : saved).add(range)
      }
    }
    const candidateElement = anchorTarget && reanchoring ? getBlock(root, anchorTarget.block) : undefined
    if (candidateElement) candidateElement.dataset.annotationCandidate = 'selected'
    if (saved && selected) {
      CSS.highlights.set(savedHighlight, saved)
      CSS.highlights.set(focusedHighlight, selected)
    }

    function alignCards() {
      const container = ledgerRef.current
      if (!container || container.getClientRects().length === 0) return
      const top = container.getBoundingClientRect().top
      let nextTop = 0
      for (const card of container.querySelectorAll<HTMLElement>('[data-annotation-card]')) {
        const annotation = card.dataset.annotationCard ?? ''
        const block = anchored.get(annotation)
        const blockTop = block?.getBoundingClientRect().top ?? top
        const gap = Math.max(0, blockTop - top - nextTop)
        card.style.setProperty('--annotation-gap', `${gap}px`)
        nextTop += gap + card.offsetHeight + 8
      }
    }

    alignCards()
    const observer = new ResizeObserver(alignCards)
    observer.observe(root)
    for (const card of ledger.children) observer.observe(card)
    return () => {
      observer.disconnect()
      for (const element of painted) delete element.dataset.annotationHighlight
      if (candidateElement) delete candidateElement.dataset.annotationCandidate
      CSS.highlights?.delete(savedHighlight)
      CSS.highlights?.delete(focusedHighlight)
    }
  }, [anchorTarget, annotations, focused, markdown, reanchoring, target])

  function selectBlock(element: HTMLElement) {
    if (target || (reanchoring && !pickingAnchor)) return
    setSelection({ block: blockForElement(element) })
    setSaveError('')
  }

  function captureSelection(event: PointerEvent<HTMLDivElement> | null) {
    const root = documentRef.current
    if (!root || target || (reanchoring && !pickingAnchor)) return
    const browserSelection = window.getSelection()
    const range = browserSelection?.rangeCount ? browserSelection.getRangeAt(0) : null
    if (range && !range.collapsed) {
      const blockElement = findReportBlock(root, range.startContainer)
      const end = findReportBlock(root, range.endContainer)
      if (!blockElement) return
      if (blockElement !== end) {
        setSelection(null)
        setSaveError('Select text within one block.')
        return
      }
      const block = blockForElement(blockElement)
      const map = mapBlockText(blockElement)
      const offsets = selectionOffsets(range, map)
      if (map.text === block.text && offsets[0] < offsets[1]) {
        setSelection({ block, range: offsets })
        setSaveError('')
        return
      }
    }
    const element = event ? findReportBlock(root, event.target as Node) : null
    if (element) selectBlock(element)
  }

  function locate(annotation: Annotation) {
    const root = documentRef.current
    const block = annotation.resolution.block
    const element = root && block ? getBlock(root, block) : undefined
    if (!element) return
    setFocused(annotation.number)
    setSheetOpen(false)
    element.focus({ preventScroll: true })
    element.scrollIntoView({ block: 'center' })
  }

  async function updateThread(annotation: Annotation, action: ThreadAction | ReanchorAction): Promise<boolean> {
    if (saving) return false
    const detailPath = `${path}/${annotation.number}`
    const requestPath = action.kind === 'delete' ? detailPath
      : action.kind === 'deleteReply' ? `${detailPath}/replies/${action.id}`
      : `${detailPath}/${action.kind === 'reply' ? 'replies' : action.kind}`
    const body = action.kind === 'reply' ? { body: action.body }
      : action.kind === 're-anchor' ? {
        expectedRevision: annotation.revision,
        anchor: targetInput(action.target),
        resolve: action.resolve,
        reply: action.reply.trim() || undefined,
      } : { expectedRevision: annotation.revision }
    setSaving(true)
    setSaveError('')
    try {
      const response = await apiFetch(requestPath, {
        method: action.kind === 'delete' || action.kind === 'deleteReply' ? 'DELETE' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      if (action.kind === 'delete') {
        await readResponse(response)
        setAnnotations((current) => current.filter((item) => item.number !== annotation.number))
      } else {
        const updated = await readResponse<Annotation>(response)
        setAnnotations((current) => updated.status === status
          ? current.map((item) => item.number === updated.number ? updated : item)
          : current.filter((item) => item.number !== updated.number))
      }
      return true
    } catch (error) {
      setSaveError((error as Error).message)
      if (error instanceof AnnotationRequestError && (error.status === 404 || error.status === 409)) {
        setRefresh((current) => current + 1)
      }
      return false
    } finally {
      setSaving(false)
    }
  }

  async function createAnnotation(event: FormEvent) {
    event.preventDefault()
    if (!target || !draft.trim() || saving) return
    setSaving(true)
    setSaveError('')
    try {
      const response = await apiFetch(path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          body: draft,
          anchor: targetInput(target),
        }),
      })
      const annotation = await readResponse<Annotation>(response)
      if (status === 'open') {
        setAnnotations((current) => [...current, annotation])
      } else {
        setLoading(true)
        setStatus('open')
      }
      setTarget(null)
      setDraft('')
      locate(annotation)
    } catch (error) {
      setSaveError((error as Error).message)
    } finally {
      setSaving(false)
    }
  }

  async function saveReanchor(event: FormEvent) {
    event.preventDefault()
    if (!reanchoring || !anchorTarget) return
    const success = await updateThread(reanchoring, {
      kind: 're-anchor', target: anchorTarget, resolve: resolveOnReanchor, reply: reanchorReply,
    })
    if (success) {
      setReanchoring(null)
      setReviewOnly(false)
      reviewImpact(reanchoring.number, resolveOnReanchor ? 'resolved' : reanchoring.status)
    }
  }

  return (
    <div className={styles.surface} onKeyDown={handleReviewKeys}>
      {impact && <AnnotationImpactSummary title="Saved annotation impact" impact={impact} onReview={reviewImpact} />}
      <div className={`${styles.actions} ${pickingAnchor ? styles.pickingActions : ''}`}>
        <p>{pickingAnchor ? `Select new text or a block for ${reanchoring?.number}.` : 'Select text or click a block to annotate.'}</p>
        {pickingAnchor ? (
          <>
            <button type="button" className={styles.secondaryButton} onClick={() => {
              setPickingAnchor(false)
              setSheetOpen(true)
            }}>Back to review</button>
            <button type="button" className={styles.primaryButton} disabled={!selection} onClick={() => {
              setAnchorTarget(selection)
              setPickingAnchor(false)
              setSheetOpen(true)
            }}>Use selection</button>
          </>
        ) : <button
          className={styles.primaryButton}
          type="button"
          disabled={!selection || Boolean(target) || Boolean(reanchoring) || loading || Boolean(loadError)}
          onClick={() => { setTarget(selection); setSaveError('') }}
        >
          {selection?.range ? 'Annotate selection' : 'Annotate block'}
        </button>}
      </div>
      {target && (
        <form className={styles.composer} onSubmit={(event) => void createAnnotation(event)}>
          <blockquote>
            {targetText(target)}
          </blockquote>
          <label>
            Annotation
            <textarea autoFocus value={draft} onChange={(event) => setDraft(event.target.value)} rows={3} />
          </label>
          <div className={styles.composerActions}>
            <button className={styles.secondaryButton} type="button" disabled={saving} onClick={() => {
              setTarget(null)
              setDraft('')
              setSaveError('')
            }}>Cancel</button>
            <button className={styles.primaryButton} type="submit" disabled={!draft.trim() || saving}>
              {saving ? 'Adding…' : 'Add annotation'}
            </button>
          </div>
        </form>
      )}
      {errorMessage && <p className={styles.error} role="alert">{errorMessage}</p>}
      <button
        className={`${styles.primaryButton} ${styles.sheetButton}`}
        type="button"
        ref={sheetButton}
        aria-expanded={sheetOpen}
        aria-controls={ledgerID}
        onClick={() => {
          setSheetOpen(true)
          const current = ordered[focusedIndex] ?? ordered[0]
          if (current) focusCard(current.number)
          else window.requestAnimationFrame(() => sheetClose.current?.focus())
        }}
      >Review annotations</button>
      <div className={styles.columns}>
        <div
          ref={documentRef}
          data-testid="final-report-body"
          className={`${bodyClassName} ${styles.document}`}
          onPointerUp={captureSelection}
          onKeyUp={() => captureSelection(null)}
          onFocus={(event) => {
            const element = findReportBlock(event.currentTarget, event.target)
            if (event.target === element) selectBlock(element)
          }}
        >
          <ReactMarkdown remarkPlugins={remarkPlugins}>{markdown}</ReactMarkdown>
        </div>
        <aside className={styles.ledger} id={ledgerID} data-sheet-open={sheetOpen} aria-label="Annotations">
          <div className={styles.ledgerHeading}>
            <h3>Annotations</h3>
            <button className={`${styles.threadButton} ${styles.sheetClose}`} ref={sheetClose} type="button" onClick={closeSheet}>Close annotations</button>
          </div>
          <div className={styles.threadActions} role="group" aria-label="Annotation status">
            {(['open', 'resolved'] as const).map((item) => (
              <button
                key={item}
                className={styles.threadButton}
                type="button"
                aria-pressed={status === item}
                disabled={loading || saving}
                onClick={() => selectStatus(item)}
              >{item === 'open' ? 'Open' : 'Resolved'}</button>
            ))}
          </div>
          <div className={styles.threadActions} role="group" aria-label="Annotation review">
            <button
              className={styles.threadButton}
              type="button"
              aria-pressed={reviewOnly}
              onClick={() => { setReviewOnly(!reviewOnly); setReanchoring(null); setPickingAnchor(false) }}
              disabled={loading || saving}
            >Needs review</button>
            <button className={styles.threadButton} type="button" aria-keyshortcuts="K" disabled={!ordered.length || focusedIndex === 0 || saving} onClick={() => moveFocus(-1)}>Prev</button>
            <button className={styles.threadButton} type="button" aria-keyshortcuts="J" disabled={!ordered.length || focusedIndex === ordered.length - 1 || saving} onClick={() => moveFocus(1)}>Next</button>
          </div>
          {errorMessage && sheetOpen && <p className={styles.sheetError} role="alert">{errorMessage}</p>}
          {loading && <p role="status">Loading annotations…</p>}
          {!loading && !loadError && !ordered.length && <p>{reviewOnly ? 'No anchors need review.' : `No ${status} annotations.`}</p>}
          <ol ref={ledgerRef} className={styles.cards}>
            {ordered.map((annotation) => (
              <li className={styles.card} key={annotation.number} data-annotation-card={annotation.number} tabIndex={-1}>
                {annotation.resolution.block ? (
                  <button
                    className={styles.annotationNumber}
                    type="button"
                    aria-label={`Locate ${annotation.number}`}
                    aria-pressed={focused === annotation.number}
                    onClick={() => locate(annotation)}
                  >{annotation.number}</button>
                ) : <span className={styles.annotationNumber}>{annotation.number}</span>}
                <span className={styles.quote}>{annotation.anchor.selector.exact}</span>
                <AnnotationThread
                  annotation={annotation}
                  pending={saving}
                  onAction={(action) => updateThread(annotation, action)}
                  onReferenceClick={setReferenceID}
                />
                {annotation.resolution.state !== 'active' && (
                  <span className={styles.unplaced}>{anchorStateLabels[annotation.resolution.state]}</span>
                )}
                {reanchoring?.number === annotation.number ? (
                  <form className={styles.reanchor} onSubmit={(event) => void saveReanchor(event)}>
                    {(annotation.resolution.candidates?.length ?? 0) > 0 && (
                      <fieldset>
                        <legend>Suggested locations</legend>
                        {annotation.resolution.candidates?.map((candidate) => {
                          const range: Target['range'] = annotation.resolution.state === 'ambiguous'
                            ? [candidate.start, candidate.end] : undefined
                          const selected = anchorTarget?.block.index === candidate.block.index
                            && anchorTarget.range?.[0] === range?.[0] && anchorTarget.range?.[1] === range?.[1]
                          return (
                            <button
                              className={styles.candidate}
                              key={`${candidate.block.index}:${candidate.start}`}
                              type="button"
                              aria-pressed={selected}
                              onClick={() => setAnchorTarget({ block: candidate.block, range })}
                            >
                              <small>
                                Block {candidate.block.index + 1}
                                {range && ` · Characters ${candidate.start + 1}–${candidate.end}`}
                                {candidate.block.headingPath.length > 0 && ` · ${candidate.block.headingPath.join(' › ')}`}
                              </small>
                              <span>{candidate.block.text}</span>
                            </button>
                          )
                        })}
                      </fieldset>
                    )}
                    <button className={styles.threadButton} type="button" disabled={saving} onClick={() => {
                      setSelection(null)
                      setPickingAnchor(true)
                      setSheetOpen(false)
                      documentRef.current?.querySelector<HTMLElement>('[data-report-block]')?.focus()
                    }}>Choose from report</button>
                    {anchorTarget && <q className={styles.selectedAnchor}>{targetText(anchorTarget)}</q>}
                    {annotation.status === 'open' && (
                      <label>
                        <input type="checkbox" checked={resolveOnReanchor} onChange={(event) => setResolveOnReanchor(event.target.checked)} /> Resolve annotation
                      </label>
                    )}
                    <label className={styles.reanchorReply}>
                      Reply (optional)
                      <textarea rows={2} value={reanchorReply} onChange={(event) => setReanchorReply(event.target.value)} />
                    </label>
                    <div className={styles.threadActions}>
                      <button className={styles.secondaryButton} type="button" disabled={saving} onClick={() => {
                        setReanchoring(null)
                        setPickingAnchor(false)
                        setSaveError('')
                      }}>Cancel</button>
                      <button className={styles.primaryButton} type="submit" disabled={!anchorTarget || saving}>Save anchor</button>
                    </div>
                  </form>
                ) : (
                  <button
                    className={styles.threadButton}
                    type="button"
                    aria-keyshortcuts="R"
                    aria-label={`Change anchor ${annotation.number}`}
                    onClick={() => startReanchor(annotation)}
                    disabled={Boolean(target) || saving}
                  >Change anchor</button>
                )}
              </li>
            ))}
          </ol>
        </aside>
      </div>
      <ReferencePreviewDialog eventId={referenceID} onClose={() => setReferenceID(null)} />
    </div>
  )
}
