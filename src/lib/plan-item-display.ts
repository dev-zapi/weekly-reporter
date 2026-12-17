import type { LucideIcon } from 'lucide-react'
import { ArrowRight, Circle, CircleCheck, CircleX, LoaderCircle } from 'lucide-react'
import type { PeriodPlanItemPriority, PeriodPlanItemStatus } from '@/lib/db/schema'

/**
 * Single source of truth for how plan-item labels, colours, and tints are
 * presented across the plans page and the timeline panel. Keeping the display
 * order as the key order avoids a second list drifting from the schema enum.
 */
export const PLAN_ITEM_STATUS_LABELS: Record<PeriodPlanItemStatus, string> = {
  planned: 'Planned',
  in_progress: 'In Progress',
  done: 'Done',
  cancelled: 'Cancelled',
  deferred: 'Deferred',
}

/** Status tokens share the Numbered Evidence palette across themes. */
export const PLAN_ITEM_STATUS_COLORS: Record<PeriodPlanItemStatus, string> = {
  planned: 'rounded-[3px] border-border bg-muted text-muted-foreground',
  in_progress: 'rounded-[3px] border-(--wr-cobalt-line) bg-accent text-accent-foreground',
  done: 'rounded-[3px] border-(--wr-green-line) bg-(--wr-green-bg) text-(--wr-green)',
  cancelled: 'rounded-[3px] border-(--wr-red-line) bg-(--wr-red-bg) text-(--wr-red)',
  deferred: 'rounded-[3px] border-(--wr-amber-line) bg-(--wr-amber-bg) text-(--wr-amber)',
}

export const PLAN_ITEM_STATUS_ORDER = Object.keys(
  PLAN_ITEM_STATUS_LABELS,
) as PeriodPlanItemStatus[]

/**
 * Icon for each status, used in filter checkboxes and inline status badges.
 * Kept in the same key order as the labels so display stays consistent.
 */
export const PLAN_ITEM_STATUS_ICONS: Record<PeriodPlanItemStatus, LucideIcon> = {
  planned: Circle,
  in_progress: LoaderCircle,
  done: CircleCheck,
  cancelled: CircleX,
  deferred: ArrowRight,
}

/**
 * Priority labels are also display order: high -> normal -> low, matching the
 * grouping the plans endpoint applies. The manager uses the short Chinese
 * labels for its explicit per-row control.
 */
export const PLAN_ITEM_PRIORITY_LABELS: Record<PeriodPlanItemPriority, string> = {
  high: '高',
  normal: '中',
  low: '低',
}

export const PLAN_ITEM_PRIORITY_ORDER = Object.keys(
  PLAN_ITEM_PRIORITY_LABELS,
) as PeriodPlanItemPriority[]

/**
 * Priority dot tones from the workbench palette. The visible priority label
 * carries the meaning; the dot is a secondary cue, never the only signal.
 */
export const PLAN_ITEM_PRIORITY_TINTS: Record<PeriodPlanItemPriority, string> = {
  high: 'bg-(--wr-cobalt-ink)',
  normal: 'bg-(--wr-control-line)',
  low: 'bg-border',
}
