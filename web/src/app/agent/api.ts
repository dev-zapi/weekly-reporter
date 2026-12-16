import { apiFetch, traceSuffix } from '@/lib/api-client'
import type { AudienceVariant } from '@/lib/db/schema'
import type { ReasoningEffort } from '@/lib/model-parameters'
import type { GenerationStreamEvent } from '@/lib/generation/stream'

export type Session = { id: number; title: string; version: number; archived: boolean }
export type SessionPage = { sessions: Session[]; before?: number }
export type SessionEdit = { title?: string; archived?: boolean }
type Cursor = { id: number; eventTime: number }

type TimelineReadReceipt = {
  operation: 'events.list'
  source: 'Timeline'
  query: {
    startDate: string
    endDate: string
    windowStart: string
    windowEndExclusive: string
    timeZone: string
    relativeRange?: string
    source?: string
    limit: number
    cursor?: Cursor
  }
  events: { id: number; eventTime: string; source: string; content: string; truncated?: boolean }[]
  nextCursor: Cursor | null
  hasMore: boolean
}

export type ReadReceipt = TimelineReadReceipt | {
  operation: string
  source: string
  query?: never
  result?: unknown
}

export type PendingChangeRef = {
  id: number
  operation: string
  target: string
  status: 'pending' | 'confirmed' | 'discarded'
  version: string
}

export type PendingChange = PendingChangeRef & {
  reason: string
  source: {
    turnId: number
    toolCallId: string
    usesUntrustedData?: boolean
    evidence?: { turnId: number; toolCallId: string; operation: string }
  }
  diff: { target?: string; field: string; before: unknown; after: unknown }[]
  createdAt: number
  resolvedAt?: number
  result?: unknown
}

export type PendingChangePage = { changes: PendingChange[]; before?: number }

export type TurnModelParameters = {
  providerHost?: string
  temperature?: number
  requestedReasoningEffort?: ReasoningEffort
  reasoningEffort?: ReasoningEffort
  effortFallback?: true
}

export type WriteReceipt = {
  id: number
  turnId: number
  resourceId: number
  reason: string
  modified?: boolean
  undoneAt?: number
} & ({
  operation: 'events.create'
  result: { content: string; eventTime: string }
} | {
  operation: 'plans.create'
  result: { text: string }
} | {
  operation: 'plan_comments.add'
  result: { content: string; planItemId: number }
} | {
  operation: 'reports.create'
  result: { title: string; weekStart: string; weekEnd: string }
} | {
  operation: 'report_annotations.reply'
  result: { reportId: number; audience: string; number: string; body: string }
})

export type SyncBranchReceipt = {
  name: string
  status: 'pending' | 'failed' | 'success'
  commitsCount: number
  eventsCount: number
  error?: string
}

export type SyncReceipt = {
  changeId: number
  turnId: number
  status: 'running' | 'completed' | 'partial' | 'failed' | 'stopped'
  sources: { sourceId: number; name: string; branches: SyncBranchReceipt[] }[]
}

export const syncOperation = 'collect_sources.sync'

export type PageContext = {
  page: 'timeline' | 'plans' | 'reports'
  startDate?: string
  endDate?: string
  eventId?: number
  scope?: 'week' | 'month'
  itemId?: number
  reportId?: number
  audience?: AudienceVariant
}

export type ProposalRef = {
  id: number
  sessionId: number
  turnId: number
  reportId: number
  audience: AudienceVariant
  sourceRevision: number
  status: 'pending' | 'accepted' | 'rejected'
}

export function proposalReviewURL(proposal: ProposalRef) {
  return `/reports/${proposal.reportId}?audience=${proposal.audience}&proposalId=${proposal.id}&proposalSessionId=${proposal.sessionId}`
}

export type SkillMetadata = {
  id: string
  name: string
  description: string
  useWhen: string
  version: string
  source: string
}

export type SkillUse = SkillMetadata & {
  instructions: string
  mode: 'selected' | 'loaded' | 'resumed'
  toolCallId?: string
  resumeTurnId?: number
  resumeSequence?: number
}

export type Turn = {
  id: number
  sequence: number
  clientSubmissionId: string
  message: string
  timeZone: string
  pageContext?: PageContext
  status: 'running' | 'completed' | 'aborted' | 'failed'
  model: string
  protocol: string
  modelParameters?: TurnModelParameters
  error?: string
  skill?: SkillUse
  writeReceipts?: WriteReceipt[]
  steps: { text?: string; syncReceipt?: SyncReceipt; tools?: { receipt?: ReadReceipt; error?: string; proposal?: ProposalRef }[] }[]
}

export type History = { session: Session; turns: Turn[]; before?: number }
export type Submission = {
  message: string
  timeZone: string
  pageContext?: PageContext
  expectedSessionVersion: number
  clientSubmissionId: string
  reasoningEffort?: ReasoningEffort
  skillId?: string
  resumeTurnId?: number
}

export type StreamEvent =
  | Exclude<GenerationStreamEvent, { type: 'tool-result' | 'start' | 'finish' }>
  | (Extract<GenerationStreamEvent, { type: 'start' }> & { modelParameters?: TurnModelParameters; syncReceipt?: SyncReceipt; skill?: SkillUse })
  | (Extract<GenerationStreamEvent, { type: 'tool-result' }> & { receipt?: ReadReceipt; writeReceipt?: WriteReceipt; pendingChange?: PendingChangeRef; proposal?: ProposalRef; skill?: SkillUse })
  | (Extract<GenerationStreamEvent, { type: 'finish' }> & { syncReceipt?: SyncReceipt })
  | { type: 'sync-progress'; syncProgress: SyncBranchReceipt & { sourceId: number } }

export async function agentSkills(signal: AbortSignal): Promise<SkillMetadata[]> {
  const response = await apiFetch('/api/agent/skills', { signal })
  if (!response.ok) throw new Error('Could not load the built-in skills.')
  return response.json() as Promise<SkillMetadata[]>
}

export async function sessionResponse(path = '', init?: RequestInit): Promise<Response> {
  const response = await apiFetch(`/api/agent/sessions${path}`, init)
  if (!response.ok) {
    const { error } = await response.json().catch(() => ({}))
    throw new SessionRequestError((error || 'Could not load the Agent session.') + traceSuffix(response), response.status)
  }
  return response
}

export class SessionRequestError extends Error {
  readonly status: number

  constructor(message: string, status: number) {
    super(message)
    this.status = status
  }
}

export async function sessionJSON<T>(path = '', init?: RequestInit): Promise<T> {
  const response = await sessionResponse(path, init)
  return response.json() as Promise<T>
}

export async function readTurnStream(response: Response, onEvent: (event: StreamEvent) => void) {
  if (!response.body) throw new Error('The Agent returned an empty stream.')
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
  let buffer = ''
  let finished = false
  const handleLine = (line: string) => {
    if (!line.trim()) return
    const event = JSON.parse(line) as StreamEvent
    if (event.type === 'error' || event.type === 'finish') finished = true
    onEvent(event)
  }
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      const lines = (buffer + value).split('\n')
      buffer = lines.pop() ?? ''
      for (const line of lines) handleLine(line)
    }
    handleLine(buffer)
  } finally {
    reader.releaseLock()
  }
  if (!finished) throw new Error('The Agent connection ended before the turn finished.')
}
