import { useEffect, useLayoutEffect, useRef, useState, type FormEvent, type PointerEvent } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { apiFetch, traceSuffix } from '@/lib/api-client'
import type { AudienceVariant } from '@/lib/db/schema'
import { annotationBlocks, blockForElement, findReportBlock, type ReportBlock } from './blocks'
import { blockTextRange, mapBlockText, selectionOffsets } from './dom-map'
import styles from './annotations.module.css'

interface Annotation {
  number: string
  body: string
  anchor: {
    selector: { kind: 'text' | 'block'; exact: string }
  }
  resolution: {
    state: string
    block?: ReportBlock
    start?: number
    end?: number
  }
}

interface Target {
  block: ReportBlock
  range?: [number, number]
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
  if (!response.ok) throw new Error((result.error ?? 'Could not access annotations') + traceSuffix(response))
  return result as T
}

export function AnnotatedFinal({
  reportID,
  audience,
  markdown,
  bodyClassName,
}: {
  reportID: number
  audience: AudienceVariant
  markdown: string
  bodyClassName: string
}) {
  const path = `/api/reports/${reportID}/variants/${audience}/annotations`
  const documentRef = useRef<HTMLDivElement>(null)
  const ledgerRef = useRef<HTMLOListElement>(null)
  const [annotations, setAnnotations] = useState<Annotation[]>([])
  const [selection, setSelection] = useState<Target | null>(null)
  const [target, setTarget] = useState<Target | null>(null)
  const [draft, setDraft] = useState('')
  const [focused, setFocused] = useState('')
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [saveError, setSaveError] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    void (async () => {
      try {
        const response = await apiFetch(path, { signal: controller.signal })
        const result = await readResponse<Annotation[]>(response)
        if (!controller.signal.aborted) setAnnotations(result)
      } catch (error) {
        if (!controller.signal.aborted) setLoadError((error as Error).message)
      } finally {
        if (!controller.signal.aborted) setLoading(false)
      }
    })()
    return () => controller.abort()
  }, [path])

  const ordered = [...annotations].sort((a, b) => (
    (a.resolution.block?.index ?? Number.MAX_SAFE_INTEGER) - (b.resolution.block?.index ?? Number.MAX_SAFE_INTEGER)
  ))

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
      CSS.highlights?.delete(savedHighlight)
      CSS.highlights?.delete(focusedHighlight)
    }
  }, [annotations, focused, markdown, target])

  function selectBlock(element: HTMLElement) {
    if (target) return
    setSelection({ block: blockForElement(element) })
    setSaveError('')
  }

  function captureSelection(event: PointerEvent<HTMLDivElement> | null) {
    const root = documentRef.current
    if (!root || target) return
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
    element.focus({ preventScroll: true })
    element.scrollIntoView({ block: 'center' })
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
          anchor: {
            blockIndex: target.block.index,
            blockId: target.block.id,
            start: target.range?.[0],
            end: target.range?.[1],
          },
        }),
      })
      const annotation = await readResponse<Annotation>(response)
      setAnnotations((current) => [...current, annotation])
      setTarget(null)
      setDraft('')
      locate(annotation)
    } catch (error) {
      setSaveError((error as Error).message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className={styles.surface}>
      <div className={styles.actions}>
        <p>Select text or click a block to annotate.</p>
        <button
          className={styles.primaryButton}
          type="button"
          disabled={!selection || Boolean(target) || loading || Boolean(loadError)}
          onClick={() => { setTarget(selection); setSaveError('') }}
        >
          {selection?.range ? 'Annotate selection' : 'Annotate block'}
        </button>
      </div>
      {target && (
        <form className={styles.composer} onSubmit={(event) => void createAnnotation(event)}>
          <blockquote>
            {target.range ? [...target.block.text].slice(...target.range).join('') : target.block.text}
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
      {(loadError || saveError) && <p className={styles.error} role="alert">{loadError || saveError}</p>}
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
        <aside className={styles.ledger} aria-label="Annotations">
          <h3>Annotations</h3>
          {loading && <p role="status">Loading annotations…</p>}
          {!loading && !loadError && !ordered.length && <p>No open annotations.</p>}
          <ol ref={ledgerRef} className={styles.cards}>
            {ordered.map((annotation) => (
              <li className={styles.card} key={annotation.number} data-annotation-card={annotation.number}>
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
                <p>{annotation.body}</p>
                {!annotation.resolution.block && <span className={styles.unplaced}>Anchor unavailable</span>}
              </li>
            ))}
          </ol>
        </aside>
      </div>
    </div>
  )
}
