interface MarkdownNode {
  type: string
  value?: string
  identifier?: string
  depth?: number
  children?: MarkdownNode[]
  data?: { hProperties?: Record<string, unknown> }
}

export interface ReportBlock {
  index: number
  id: string
  type: string
  text: string
  headingPath: string[]
  occurrence: number
}

const encoder = new TextEncoder()

export function normalizeBlockText(text: string): string {
  return text.normalize('NFC').replaceAll('\uFEFF', '').replace(/\p{White_Space}+/gu, ' ').replace(/^ | $/g, '')
}

function blockID(type: string, text: string, occurrence: number): string {
  let hash = 0xcbf29ce484222325n
  for (const byte of encoder.encode(`${type}\u001F${text}\u001F${occurrence}`)) {
    hash = BigInt.asUintN(64, (hash ^ BigInt(byte)) * 0x100000001b3n)
  }
  return `blk-${hash.toString(16).padStart(16, '0')}`
}

/** Stamp the same Markdown tree React uses to render the final report. */
export function annotationBlocks() {
  return (root: MarkdownNode) => {
    let index = 0
    const headings: { depth: number; text: string }[] = []
    const occurrences = new Map<string, number>()
    const footnotes = new Map<string, number>()

    function inline(node: MarkdownNode): string {
      switch (node.type) {
        case 'text':
        case 'inlineCode':
        case 'html':
          return node.value ?? ''
        case 'break':
          return ' '
        case 'image':
        case 'imageReference':
          return ''
        case 'footnoteReference': {
          const key = node.identifier ?? ''
          if (!footnotes.has(key)) footnotes.set(key, footnotes.size + 1)
          return String(footnotes.get(key))
        }
        default:
          return (node.children ?? []).map(inline).join('')
      }
    }

    function stamp(node: MarkdownNode, type: string, raw: string) {
      const text = normalizeBlockText(raw)
      if (!text) return
      const headingPath = headings.map((heading) => heading.text)
      const key = JSON.stringify([headingPath, type, text])
      const occurrence = occurrences.get(key) ?? 0
      occurrences.set(key, occurrence + 1)
      const block: ReportBlock = { index: index++, id: blockID(type, text, occurrence), type, text, headingPath, occurrence }
      node.data ??= {}
      node.data.hProperties = { ...node.data.hProperties, 'data-report-block': JSON.stringify(block), tabIndex: 0 }
    }

    function walk(node: MarkdownNode, paragraphType = 'p') {
      const children = node.children ?? []
      switch (node.type) {
        case 'root':
        case 'list':
        case 'blockquote':
          for (const child of children) walk(child, node.type === 'blockquote' ? 'blockquote-p' : paragraphType)
          break
        case 'heading': {
          const depth = node.depth ?? 1
          const text = normalizeBlockText(inline(node))
          while (headings.length && headings[headings.length - 1].depth >= depth) headings.pop()
          stamp(node, `h${depth}`, text)
          headings.push({ depth, text })
          break
        }
        case 'paragraph':
          stamp(node, paragraphType, inline(node))
          break
        case 'listItem':
          stamp(node, 'li', children.filter((child) => child.type === 'paragraph').map(inline).join(' '))
          for (const child of children) {
            if (child.type !== 'paragraph') walk(child)
          }
          break
        case 'table': {
          const width = children[0]?.children?.length ?? 0
          for (const row of children) stamp(row, 'tr', (row.children ?? []).slice(0, width).map(inline).join(' '))
          break
        }
        case 'code':
          stamp(node, 'code', node.value ?? '')
          break
      }
    }

    walk(root)
  }
}

export function blockForElement(element: HTMLElement): ReportBlock {
  return JSON.parse(element.dataset.reportBlock!) as ReportBlock
}

export function findReportBlock(root: HTMLElement, node: Node | null): HTMLElement | null {
  const origin = node instanceof Element ? node : node?.parentElement
  const block = origin?.closest<HTMLElement>('[data-report-block]')
  return block && root.contains(block) ? block : null
}

export function getReportBlockElement(root: HTMLElement, block: ReportBlock): HTMLElement | undefined {
  return [...root.querySelectorAll<HTMLElement>('[data-report-block]')].find((element) => {
    const current = blockForElement(element)
    return current.index === block.index && current.id === block.id
  })
}
