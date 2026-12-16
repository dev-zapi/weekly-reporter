import type { ReportBlock } from './blocks'

export interface AnnotationAnchor {
  block: ReportBlock
  selector: { kind: 'text' | 'block'; exact: string; prefix: string; suffix: string }
}

export interface AnchorLocation {
  block: ReportBlock
  start: number
  end: number
}

export type AnchorState = 'active' | 'moved' | 'ambiguous' | 'edited' | 'lost'

export interface AnchorResolution extends Partial<AnchorLocation> {
  state: AnchorState
  candidates?: AnchorLocation[]
}

export interface AnnotationImpactItem {
  id: number
  number: string
  status: 'open' | 'resolved'
  revision: number
  anchor: AnnotationAnchor
  before: AnchorResolution
  after: AnchorResolution
}

export interface AnnotationImpact {
  review: AnnotationImpactItem[]
  recovered: AnnotationImpactItem[]
}

export const anchorStateLabels: Record<AnchorState, string> = {
  active: 'Anchored',
  moved: 'Found automatically',
  ambiguous: 'Ambiguous quote',
  edited: 'Needs a new anchor',
  lost: 'Anchor lost',
}
