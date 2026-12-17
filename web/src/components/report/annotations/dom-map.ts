interface Point {
  node: Node
  offset: number
}

interface Span {
  start: Point
  end: Point
}

interface SourceMap {
  text: string
  spans: Span[]
}

const OMITTED_TAGS = new Set(['INPUT', 'IMG', 'SVG', 'SCRIPT', 'STYLE', 'TEMPLATE', 'UL', 'OL', 'BLOCKQUOTE', 'TABLE'])
const SEPARATED_TAGS = new Set(['P', 'TH', 'TD', 'BR'])
const graphemes = new Intl.Segmenter(undefined, { granularity: 'grapheme' })
const whitespace = /^\p{White_Space}$/u

/** Map normalized block characters back to their original DOM boundaries. */
export function mapBlockText(block: HTMLElement): SourceMap {
  let raw = ''
  const rawSpans: Span[] = []

  function add(value: string, span: Span) {
    raw += value
    for (let index = 0; index < value.length; index++) rawSpans.push(span)
  }

  function walk(container: Node) {
    container.childNodes.forEach((child, offset) => {
      if (child instanceof Text) {
        let start = 0
        for (const character of child.data) {
          const end = start + character.length
          add(character, { start: { node: child, offset: start }, end: { node: child, offset: end } })
          start = end
        }
      } else if (child instanceof HTMLElement && !child.dataset.reportBlock && !OMITTED_TAGS.has(child.tagName)) {
        if (SEPARATED_TAGS.has(child.tagName)) {
          add(' ', { start: { node: container, offset }, end: { node: container, offset } })
        }
        walk(child)
      }
    })
  }

  walk(block)
  let text = ''
  const spans: Span[] = []
  let pendingSpace: Span | undefined

  function append(character: string, span: Span) {
    if (character === '\uFEFF') return
    if (whitespace.test(character)) {
      if (spans.length) pendingSpace = { start: pendingSpace?.start ?? span.start, end: span.end }
      return
    }
    if (pendingSpace) {
      text += ' '
      spans.push(pendingSpace)
      pendingSpace = undefined
    }
    text += character
    spans.push(span)
  }

  for (const { segment, index } of graphemes.segment(raw)) {
    const normalized = segment.normalize('NFC')
    if (segment === normalized) {
      let offset = index
      for (const character of normalized) {
        append(character, rawSpans[offset])
        offset += character.length
      }
    } else {
      const span = { start: rawSpans[index].start, end: rawSpans[index + segment.length - 1].end }
      for (const character of normalized) append(character, span)
    }
  }
  return { text, spans }
}

function boundaryIndex(spans: Span[], node: Node, offset: number, edge: 'start' | 'end'): number {
  const probe = document.createRange()
  probe.setStart(node, offset)
  probe.collapse(true)
  const found = spans.findIndex((span) => {
    const point = span[edge]
    const comparison = probe.comparePoint(point.node, point.offset)
    return edge === 'start' ? comparison >= 0 : comparison > 0
  })
  return found < 0 ? spans.length : found
}

export function selectionOffsets(range: Range, map: SourceMap): [number, number] {
  let start = boundaryIndex(map.spans, range.startContainer, range.startOffset, 'start')
  let end = boundaryIndex(map.spans, range.endContainer, range.endOffset, 'end')
  const characters = [...map.text]
  while (start < end && characters[start] === ' ') start++
  while (end > start && characters[end - 1] === ' ') end--
  return [start, end]
}

export function blockTextRange(map: SourceMap, start: number, end: number): Range | null {
  const first = map.spans[start]?.start
  const last = map.spans[end - 1]?.end
  if (!first || !last) return null
  const range = document.createRange()
  range.setStart(first.node, first.offset)
  range.setEnd(last.node, last.offset)
  return range
}
