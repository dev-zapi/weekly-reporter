import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Link, useLocation, useMatch, useNavigate } from 'react-router'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { MessageSquare, Plus, Send, Square, X } from 'lucide-react'

import { WorkbenchLayout } from '@/components/WorkbenchLayout'
import { Button } from '@/components/ui/button'
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { formatSystemDateTime } from '@/lib/time-format'
import { loadModelPreferences, modelPreferencesChanged, reasoningEffortLabels, type ModelPreferences, type ReasoningEffort } from '@/lib/model-parameters'
import {
  agentSkills, proposalReviewURL, readTurnStream, sessionJSON, SessionRequestError, sessionResponse,
  type History, type PageContext, type PendingChange, type ProposalRef, type ReadReceipt, type Session,
  type SessionEdit, type SessionPage, type SkillMetadata, type SkillUse, type StreamEvent, type Submission, type SyncReceipt, type Turn,
  type TurnModelParameters, type WriteReceipt,
} from './api'
import { AgentDockContext, type DockNavigation, type DockPage, type DockSource } from './dock-context'
import { PendingChanges } from './pending-changes'
import { SyncReceiptDetails } from './sync-receipt'
import styles from './workspace.module.css'

type SessionFilter = 'active' | 'archived'
type SessionLists = Partial<Record<SessionFilter, SessionPage>>

const sourceLabels = { timeline: 'Timeline', plans: 'Plans', reports: 'Reports' }

export default function AgentWorkspace({ children }: { children: ReactNode }) {
  const workspace = useMatch('/agent/:sessionId?')
  const routeSessionId = workspace?.params.sessionId
  const location = useLocation()
  const dockOrigin = (location.state as DockNavigation | null)?.agentDockSource
  const navigate = useNavigate()
  const [dockPage, setDockPage] = useState<DockPage | null>(null)
  const [dockOpen, setDockOpen] = useState(false)
  const [dockSessionId, setDockSessionId] = useState<string>()
  const [draftKey, setDraftKey] = useState(0)
  const [firstSession, setFirstSession] = useState<{ id: string; key: string }>()
  const dockLauncher = useRef<HTMLButtonElement>(null)
  const activePage = !workspace && dockPage?.locationKey === location.key ? dockPage : null
  const sessionId = routeSessionId ?? dockSessionId
  const conversationKey = sessionId === undefined ? `draft-${draftKey}` : sessionId === firstSession?.id ? firstSession.key : sessionId
  const showConversation = Boolean(workspace ? routeSessionId || dockOrigin : activePage && dockOpen)

  useEffect(() => {
    if (workspace && !routeSessionId && dockOrigin && dockSessionId) {
      void navigate(`/agent/${dockSessionId}`, { replace: true, state: location.state })
    }
  }, [workspace, routeSessionId, dockOrigin, dockSessionId, navigate, location.state])
  const [lists, setLists] = useState<SessionLists>({})
  const [filter, setFilter] = useState<SessionFilter>('active')
  const [creating, setCreating] = useState(false)
  const [listError, setListError] = useState('')
  const list = lists[filter]
  const query = `?archived=${filter === 'archived'}`

  const inWorkspace = Boolean(workspace)
  useEffect(() => {
    if (!inWorkspace) return
    const controller = new AbortController()
    sessionJSON<SessionPage>(query, { signal: controller.signal })
      .then((page) => {
        if (!controller.signal.aborted) setLists((current) => ({ ...current, [filter]: page }))
      })
      .catch((error: Error) => { if (!controller.signal.aborted) setListError(error.message) })
    return () => controller.abort()
  }, [filter, inWorkspace, query])

  const updateSession = useCallback((session: Session) => {
    const id = String(session.id)
    setDockSessionId((current) => session.archived ? (current === id ? undefined : current) : id)
    const group = session.archived ? 'archived' : 'active'
    const other = session.archived ? 'active' : 'archived'
    setLists((current) => {
      const saved = current[group]?.sessions.find((item) => item.id === session.id)
        ?? current[other]?.sessions.find((item) => item.id === session.id)
      if (saved && saved.version >= session.version) return current
      const lists = { ...current }
      const previous = current[other]
      if (previous) lists[other] = { ...previous, sessions: previous.sessions.filter((item) => item.id !== session.id) }
      const page = current[group]
      lists[group] = {
        ...page,
        sessions: [...(page?.sessions.filter((item) => item.id !== session.id) ?? []), session].sort((a, b) => b.id - a.id),
      }
      return lists
    })
  }, [])

  function startSession(session: Session) {
    setFirstSession({ id: String(session.id), key: conversationKey })
    setDraftKey((key) => key + 1)
    updateSession(session)
  }

  function removeSession(session: Session) {
    setDockSessionId((current) => current === String(session.id) ? undefined : current)
    const group = session.archived ? 'archived' : 'active'
    setLists((current) => {
      const page = current[group]
      if (!page) return current
      return { ...current, [group]: { ...page, sessions: page.sessions.filter((item) => item.id !== session.id) } }
    })
    navigate('/agent', { replace: true })
  }

  function showSessions(next: SessionFilter) {
    setListError('')
    setFilter(next)
  }

  async function create() {
    setCreating(true)
    setListError('')
    try {
      const session = await sessionJSON<Session>('', { method: 'POST' })
      updateSession(session)
      setFilter('active')
      navigate(`/agent/${session.id}`)
    } catch (error) {
      setListError(errorMessage(error))
    } finally {
      setCreating(false)
    }
  }

  async function loadMore() {
    if (!list?.before) return
    setListError('')
    try {
      const next = await sessionJSON<SessionPage>(`${query}&before=${list.before}`)
      setLists((current) => {
        const sessions = new Map(current[filter]?.sessions.map((session) => [session.id, session]))
        for (const session of next.sessions) if (!sessions.has(session.id)) sessions.set(session.id, session)
        return { ...current, [filter]: { sessions: [...sessions.values()], before: next.before } }
      })
    } catch (error) {
      setListError(errorMessage(error))
    }
  }

  const dockSource: DockSource | null = activePage && { href: activePage.href, context: activePage.context }

  return (
    <AgentDockContext value={setDockPage}>
      {children}
      <div className={workspace ? styles.workspace : styles.dock}>
        {workspace && <>
          <header className={styles.header}>
            <h1>Agent</h1>
            <div className={styles.sessionActions}>
              {dockOrigin && <Link to={dockOrigin.href} state={{ returnFromAgent: dockOrigin.context } satisfies DockNavigation} className={styles.sourceLink}>
                Back to {sourceLabels[dockOrigin.context.page]}
              </Link>}
              <Button onClick={() => void create()} disabled={creating}><Plus aria-hidden="true" />New session</Button>
            </div>
          </header>
          {listError && <p role="alert" className={styles.error}>{listError}</p>}
          <nav aria-label="Agent sessions" className={styles.sessions}>
            <div className={styles.filters} role="group" aria-label="Session status">
              <Button size="sm" variant={filter === 'active' ? 'secondary' : 'ghost'} aria-pressed={filter === 'active'}
                onClick={() => showSessions('active')}>Active</Button>
              <Button size="sm" variant={filter === 'archived' ? 'secondary' : 'ghost'} aria-pressed={filter === 'archived'}
                onClick={() => showSessions('archived')}>Archived</Button>
            </div>
            <div className={styles.sessionLinks}>
              {list?.sessions.map((session) => (
                <Link key={session.id} to={`/agent/${session.id}`}
                  aria-current={routeSessionId === String(session.id) ? 'page' : undefined}
                  title={session.title}>
                  {session.title}
                </Link>
              ))}
              {list?.before && <Button size="sm" variant="ghost" onClick={() => void loadMore()}>More sessions</Button>}
              {filter === 'archived' && list?.sessions.length === 0 && <span className={styles.status}>No archived sessions.</span>}
            </div>
          </nav>
          {!showConversation && <p className={styles.empty}>{list?.sessions.length ? 'Choose a session to continue.' : 'Start a session to query your timeline.'}</p>}
        </>}
        {activePage && !dockOpen && (
          <Button ref={dockLauncher} className={styles.dockLauncher} aria-label="Open Agent Dock"
            aria-expanded={false} aria-controls="agent-conversation" onClick={() => setDockOpen(true)}>
            <MessageSquare aria-hidden="true" />Agent
          </Button>
        )}
        <div id="agent-conversation" hidden={!showConversation}
          role={activePage ? 'complementary' : undefined} aria-label={activePage ? 'Agent Dock' : undefined}
          className={workspace ? undefined : styles.dockPanel}>
          {dockSource && dockOpen && <header className={styles.dockHeader}>
            <h2>{sourceLabels[dockSource.context.page]} Agent</h2>
            <Link className={styles.sourceLink} to={sessionId ? `/agent/${sessionId}` : '/agent'}
              state={{ agentDockSource: dockSource } satisfies DockNavigation}>Open Agent workspace</Link>
            <Button size="icon-sm" variant="ghost" aria-label="Close Agent Dock" onClick={() => {
              setDockOpen(false)
              requestAnimationFrame(() => dockLauncher.current?.focus())
            }}><X aria-hidden="true" /></Button>
          </header>}
          <Conversation key={conversationKey} path={sessionId && `/${encodeURIComponent(sessionId)}`}
            workspace={inWorkspace} visible={showConversation} pageContext={activePage?.context}
            onCreate={startSession} onSession={updateSession} onDelete={removeSession} />
        </div>
      </div>
    </AgentDockContext>
  )
}

type LiveTurn = {
  id?: number
  model?: string
  protocol?: string
  modelParameters?: TurnModelParameters
  skill?: SkillUse
  message: string
  texts: string[]
  receipts: ReadReceipt[]
  writeReceipts: WriteReceipt[]
  pendingChanges: number
  proposal?: ProposalRef
  syncReceipt?: SyncReceipt
  activity: string
}

function Conversation({ path, workspace, visible, pageContext, onCreate, onSession, onDelete }: {
  path?: string
  workspace: boolean
  visible: boolean
  pageContext?: PageContext
  onCreate: (session: Session) => void
  onSession: (session: Session) => void
  onDelete: (session: Session) => void
}) {
  const [history, setHistory] = useState<History | null>(null)
  const [draft, setDraft] = useState('')
  const [preferences, setPreferences] = useState<ModelPreferences>()
  const [skills, setSkills] = useState<SkillMetadata[]>([])
  const [skillOption, setSkillOption] = useState('')
  const [reasoningEffort, setReasoningEffort] = useState<ReasoningEffort | 'auto'>('auto')
  const enabledEfforts = preferences?.enabledEfforts ?? []
  const [live, setLive] = useState<LiveTurn | null>(null)
  const [error, setError] = useState('')
  const [stopping, setStopping] = useState(false)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const [managing, setManaging] = useState(false)
  const [dialog, setDialog] = useState<'rename' | 'delete' | null>(null)
  const [title, setTitle] = useState('')
  const pending = useRef<Submission | null>(null)
  const submitting = useRef(false)
  const controller = useRef<AbortController | null>(null)
  const composer = useRef<HTMLTextAreaElement>(null)

  const latest = history?.turns.at(-1)
  const activeTurnId = live?.id ?? (latest?.status === 'running' ? latest.id : undefined)
  const running = live !== null || activeTurnId !== undefined

  const receiveHistory = useCallback((result: History) => {
    setHistory((current) => {
      if (current && current.session.version > result.session.version) return current
      const earliest = result.turns[0]?.sequence ?? 0
      const older = current?.turns.filter((turn) => turn.sequence < earliest) ?? []
      return {
        ...result,
        turns: [...older, ...result.turns],
        before: older.length ? current?.before : result.before,
      }
    })
    onSession(result.session)
  }, [onSession])

  const loadHistory = useCallback(async (sessionPath: string, signal?: AbortSignal) => {
    const result = await sessionJSON<History>(sessionPath, { signal })
    if (!signal?.aborted) receiveHistory(result)
    return result
  }, [receiveHistory])

  useEffect(() => {
    if (!path) return
    const request = new AbortController()
    sessionJSON<History>(path, { signal: request.signal })
      .then((result) => { if (!request.signal.aborted) receiveHistory(result) })
      .catch((cause: unknown) => { if (!request.signal.aborted) setError(errorMessage(cause)) })
    return () => request.abort()
  }, [path, receiveHistory])

  useEffect(() => () => controller.current?.abort(), [])

  useEffect(() => {
    if (!visible) return
    const controller = new AbortController()
    void agentSkills(controller.signal).then((skills) => {
      if (!controller.signal.aborted) setSkills(skills)
    }).catch(() => {
      // The composer still supports automatic selection when the catalog is unavailable.
    })
    return () => controller.abort()
  }, [visible])

  const composerEnabled = !running && !history?.session.archived && (!path || Boolean(history))
  useEffect(() => {
    if (visible && composerEnabled) composer.current?.focus()
  }, [visible, composerEnabled])

  useEffect(() => {
    if (!visible) return
    let request: AbortController | undefined
    function refresh() {
      request?.abort()
      const next = new AbortController()
      request = next
      void loadModelPreferences(next.signal).then(({ current }) => {
        if (next.signal.aborted) return
        setPreferences(current)
        setReasoningEffort((effort) => effort !== 'auto' && current?.enabledEfforts?.includes(effort) ? effort : 'auto')
      }).catch(() => {
        if (!next.signal.aborted) {
          setPreferences(undefined)
          setReasoningEffort('auto')
        }
      })
    }
    refresh()
    window.addEventListener('focus', refresh)
    window.addEventListener(modelPreferencesChanged, refresh)
    return () => {
      request?.abort()
      window.removeEventListener('focus', refresh)
      window.removeEventListener(modelPreferencesChanged, refresh)
    }
  }, [visible])

  useEffect(() => {
    if (!path || live || !activeTurnId) return
    const sessionPath = path
    const request = new AbortController()
    let timeout: ReturnType<typeof setTimeout>
    async function poll() {
      try {
        const turn = await sessionJSON<Turn>(`${sessionPath}/turns/${activeTurnId}`, { signal: request.signal })
        if (request.signal.aborted) return
        if (turn.status !== 'running') {
          await loadHistory(sessionPath, request.signal)
          return
        }
        setHistory((current) => current && ({
          ...current,
          turns: current.turns.map((saved) => saved.id === turn.id && saved.status === 'running' ? turn : saved),
        }))
      } catch (cause) {
        if (!request.signal.aborted) setError(errorMessage(cause))
      }
      if (!request.signal.aborted) timeout = setTimeout(() => void poll(), 1200)
    }
    timeout = setTimeout(() => void poll(), 1200)
    return () => {
      clearTimeout(timeout)
      request.abort()
    }
  }, [activeTurnId, live, loadHistory, path])

  async function loadOlder() {
    if (!path || !history?.before || loadingOlder) return
    setLoadingOlder(true)
    try {
      const older = await sessionJSON<History>(`${path}?before=${history.before}`)
      setHistory((current) => {
        if (!current) return older
        const earliest = current.turns[0]?.sequence ?? 0
        return { ...current, before: older.before, turns: [...older.turns.filter((turn) => turn.sequence < earliest), ...current.turns] }
      })
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setLoadingOlder(false)
    }
  }

  async function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const message = draft.trim()
    if (!composerEnabled || !message || managing || submitting.current) return
    const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone
    const requestedEffort = reasoningEffort === 'auto' ? undefined : reasoningEffort
    const resumeTurnId = skillOption.startsWith('resume:') ? Number(skillOption.slice(7)) : undefined
    const skillId = resumeTurnId ? undefined : skillOption || undefined
    submitting.current = true
    const request = new AbortController()
    controller.current = request
    setError('')
    setLive({ message, texts: [], receipts: [], writeReceipts: [], pendingChanges: 0, activity: 'Connecting' })

    let accepted = false
    const acknowledge = () => {
      accepted = true
      setDraft('')
      setSkillOption('')
    }
    const onEvent = (event: StreamEvent) => {
      if (event.type === 'start') {
        acknowledge()
        if (event.modelParameters?.effortFallback) window.dispatchEvent(new Event(modelPreferencesChanged))
      }
      setLive((turn) => turn && updateLiveTurn(turn, event))
    }

    let sendError: unknown
    let sessionPath = path
    let submission: Submission | undefined
    try {
      let session = history?.session
      if (!session) {
        session = await sessionJSON<Session>('', { method: 'POST', signal: request.signal })
        onCreate(session)
        sessionPath = `/${session.id}`
        setHistory({ session, turns: [] })
      }
      const retry = pending.current
      submission = retry?.message === message && retry.timeZone === timeZone && retry.reasoningEffort === requestedEffort
        && retry.skillId === skillId && retry.resumeTurnId === resumeTurnId
        && JSON.stringify(retry.pageContext) === JSON.stringify(pageContext) ? retry : {
          message, timeZone, reasoningEffort: requestedEffort, pageContext, skillId, resumeTurnId,
          expectedSessionVersion: session.version, clientSubmissionId: crypto.getRandomValues(new Uint32Array(4)).join('-'),
        }
      pending.current = submission
      const response = await sessionResponse(`${sessionPath}/turns`, {
        signal: request.signal,
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(submission),
      })
      if (response.headers.get('content-type')?.startsWith('application/x-ndjson')) {
        await readTurnStream(response, onEvent)
      } else {
        const turn: Turn = await response.json()
        if (turn.modelParameters?.effortFallback) window.dispatchEvent(new Event(modelPreferencesChanged))
        acknowledge()
      }
    } catch (cause) {
      sendError = cause
      if (cause instanceof SessionRequestError && cause.status < 500) pending.current = null
    } finally {
      if (submission && sessionPath && !request.signal.aborted) {
        try {
          const result = await loadHistory(sessionPath, request.signal)
          const savedTurn = result.turns.find((turn) => turn.clientSubmissionId === submission?.clientSubmissionId)
          if (savedTurn) {
            acknowledge()
            if (savedTurn.modelParameters?.effortFallback) window.dispatchEvent(new Event(modelPreferencesChanged))
          }
        } catch (cause) {
          if (!request.signal.aborted) setError(errorMessage(cause))
        }
      }
      if (accepted) pending.current = null
      if (!request.signal.aborted) {
        if (sendError && !accepted) setError(errorMessage(sendError))
        setLive(null)
      }
      submitting.current = false
    }
  }

  async function confirmSync(change: PendingChange, retryTurnId?: number) {
    if (!path || !history || history.session.archived || running || managing || submitting.current) return
    submitting.current = true
    const request = new AbortController()
    controller.current = request
    setError('')
    setLive({
      message: retryTurnId ? 'Retry collection sync' : 'Sync approved collection sources',
      texts: [], receipts: [], writeReceipts: [], pendingChanges: 0, activity: 'Starting collection sync',
    })
    try {
      const response = await sessionResponse(`${path}/pending-changes/confirm`, {
        signal: request.signal,
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ changes: [{ id: change.id, expectedVersion: change.version }], retryTurnId }),
      })
      if (response.headers.get('content-type')?.startsWith('application/x-ndjson')) {
        await readTurnStream(response, (event) => setLive((turn) => turn && updateLiveTurn(turn, event)))
      }
    } catch (cause) {
      if (!request.signal.aborted) setError(errorMessage(cause))
    } finally {
      if (!request.signal.aborted) {
        try {
          await loadHistory(path, request.signal)
        } catch (cause) {
          if (!request.signal.aborted) setError(errorMessage(cause))
        }
        setLive(null)
      }
      submitting.current = false
    }
  }

  async function stop() {
    if (!path || !activeTurnId || stopping) return
    setStopping(true)
    try {
      await sessionJSON<Turn>(`${path}/turns/${activeTurnId}/stop`, { method: 'POST' })
      if (!live) await loadHistory(path)
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setStopping(false)
    }
  }

  async function manageSession(edit?: SessionEdit) {
    if (!path || !history || managing) return
    const session = history.session
    setManaging(true)
    setError('')
    try {
      if (!edit) {
        await sessionResponse(path, { method: 'DELETE' })
        onDelete(session)
        return
      }
      const saved = await sessionJSON<Session>(path, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...edit, expectedSessionVersion: session.version }),
      })
      setHistory((current) => current && current.session.version <= saved.version ? { ...current, session: saved } : current)
      onSession(saved)
      setDialog(null)
    } catch (cause) {
      if (cause instanceof SessionRequestError && cause.status === 409) {
        await loadHistory(path).catch(() => undefined)
      }
      setError(errorMessage(cause))
    } finally {
      setManaging(false)
    }
  }

  function receiveWriteReceipt(value: WriteReceipt) {
    setHistory((current) => current && ({
      ...current,
      turns: current.turns.map((turn) => turn.id === value.turnId ? {
        ...turn,
        writeReceipts: turn.writeReceipts?.map((receipt) => receipt.id === value.id ? value : receipt),
      } : turn),
    }))
  }

  const savedTurns = history?.turns.filter((turn) => turn.id !== live?.id) ?? []
  const receipts = savedTurns.flatMap((turn) =>
    turn.steps.flatMap((step) => (step.tools ?? []).flatMap((tool) => tool.receipt ? [tool.receipt] : []))
      .map((receipt, index) => ({ key: `${turn.id}-${index}`, receipt })),
  )
  if (live) {
    for (const [index, receipt] of live.receipts.entries()) receipts.push({ key: `${live.id}-${index}`, receipt })
  }
  const writeReceipts = [...savedTurns.flatMap((turn) => turn.writeReceipts ?? []), ...(live?.writeReceipts ?? [])]

  return (
    <WorkbenchLayout className={workspace ? styles.layout : styles.dockLayout}>
      <WorkbenchLayout.Primary className={styles.conversation} aria-label="Conversation">
        {path && !history && !error && <p role="status">Loading session…</p>}
        {workspace && history && (
          <header className={styles.sessionHeader}>
            <h2>{history.session.title}</h2>
            <div className={styles.sessionActions}>
              <Button size="sm" variant="outline" disabled={managing} onClick={() => {
                setError('')
                setTitle(history.session.title)
                setDialog('rename')
              }}>Rename session</Button>
              <Button size="sm" variant="outline" disabled={running || managing} onClick={() => void manageSession({ archived: !history.session.archived })}>
                {history.session.archived ? 'Restore session' : 'Archive session'}
              </Button>
              <Button size="sm" variant="outline" disabled={running || managing} onClick={() => {
                setError('')
                setDialog('delete')
              }}>Delete session</Button>
            </div>
          </header>
        )}
        {history?.before && (
          <Button variant="outline" onClick={() => void loadOlder()} disabled={loadingOlder}>Earlier messages</Button>
        )}
        <div className={styles.transcript}>
          {savedTurns.map((turn) => (
            <article key={turn.id} className={styles.turn}>
              <Message speaker="You" text={turn.message} />
              <TurnModel model={turn.model} protocol={turn.protocol} parameters={turn.modelParameters} />
              {turn.skill && <TurnSkill skill={turn.skill} />}
              {turn.steps.map((step, index) => step.syncReceipt
                ? <SyncReceiptDetails key={index} value={step.syncReceipt} interrupted={turn.status === 'aborted'} />
                : step.text && <Message key={index} speaker="Agent" text={step.text} />)}
              {turn.steps.flatMap((step) => step.tools?.flatMap((tool) => tool.proposal ? [tool.proposal] : []) ?? [])
                .map((proposal) => <ProposalLink key={proposal.id} proposal={proposal} />)}
              {turn.status === 'aborted' && !turn.error && <p className={styles.status}>Turn stopped.</p>}
              {turn.error && <p className={styles.status}>{turn.error}</p>}
            </article>
          ))}
          {live && (
            <article className={styles.turn}>
              <Message speaker="You" text={live.message} />
              {live.model && <TurnModel model={live.model} protocol={live.protocol} parameters={live.modelParameters} />}
              {live.skill && <TurnSkill skill={live.skill} />}
              {live.texts.map((text, index) => text && <Message key={index} speaker="Agent" text={text} />)}
              {live.proposal && <ProposalLink proposal={live.proposal} />}
              {live.syncReceipt && <SyncReceiptDetails value={live.syncReceipt} />}
            </article>
          )}
        </div>
        {running && <p className={styles.status} role="status">{live?.activity ?? 'Working'}</p>}
        {error && <p className={styles.error} role="alert">{error}</p>}
        {!history?.session.archived && <form className={styles.composer} onSubmit={(event) => void send(event)}>
          <label htmlFor="agent-message">Message</label>
          <Textarea ref={composer} id="agent-message" value={draft} onChange={(event) => setDraft(event.target.value)}
            placeholder="What did I work on yesterday?" disabled={!composerEnabled} rows={workspace ? 3 : 2} />
          <div className={styles.composerActions}>
            <div className={styles.reasoningPicker}>
              <label htmlFor="agent-skill">Skill</label>
              <select id="agent-skill" value={skillOption} disabled={!composerEnabled || managing}
                onChange={(event) => setSkillOption(event.currentTarget.value)}>
                <option value="">Automatic</option>
                {skills.map((skill) => <option key={skill.id} value={skill.id}>{skill.name}</option>)}
                {savedTurns.some((turn) => turn.skill) && (
                  <optgroup label="Continue a skill workflow">
                    {[...savedTurns].reverse().map((turn) => turn.skill && (
                      <option key={turn.id} value={`resume:${turn.id}`}>
                        Continue {turn.skill.name} from turn {turn.sequence}
                      </option>
                    ))}
                  </optgroup>
                )}
              </select>
            </div>
            {enabledEfforts.length > 0 && (
              <div className={styles.reasoningPicker}>
                <label htmlFor="agent-reasoning">Reasoning effort</label>
                <select id="agent-reasoning" value={reasoningEffort} disabled={!composerEnabled || managing}
                  onChange={(event) => setReasoningEffort(event.currentTarget.value as ReasoningEffort | 'auto')}>
                  <option value="auto">Automatic</option>
                  {enabledEfforts.map((effort) => <option key={effort} value={effort}>{reasoningEffortLabels[effort]}</option>)}
                </select>
              </div>
            )}
            {running ? (
              <Button type="button" variant="outline" onClick={() => void stop()} disabled={!activeTurnId || stopping}>
                <Square aria-hidden="true" />Stop
              </Button>
            ) : (
              <Button type="submit" disabled={!draft.trim() || !composerEnabled || managing}><Send aria-hidden="true" />Send</Button>
            )}
          </div>
        </form>}
        <Dialog open={workspace && dialog !== null} onOpenChange={(open) => { if (!open && !managing) setDialog(null) }}>
          <DialogContent role={dialog === 'delete' ? 'alertdialog' : 'dialog'} showCloseButton={false}>
            {dialog === 'rename' && (
              <form className={styles.sessionForm} onSubmit={(event) => {
                event.preventDefault()
                if (title.trim()) void manageSession({ title })
              }}>
                <DialogHeader><DialogTitle>Rename session</DialogTitle></DialogHeader>
                <label htmlFor="agent-session-title">Session name</label>
                <Input id="agent-session-title" maxLength={120} value={title} onChange={(event) => setTitle(event.target.value)} />
                {error && <p className={styles.error} role="alert">{error}</p>}
                <DialogFooter>
                  <DialogClose disabled={managing} render={<Button variant="outline" />}>Cancel</DialogClose>
                  <Button type="submit" disabled={managing || !title.trim()}>Save name</Button>
                </DialogFooter>
              </form>
            )}
            {dialog === 'delete' && (
              <>
                <DialogHeader>
                  <DialogTitle>Delete session</DialogTitle>
                  <DialogDescription>Delete {history?.session.title} and its conversation history?</DialogDescription>
                </DialogHeader>
                {error && <p className={styles.error} role="alert">{error}</p>}
                <DialogFooter>
                  <DialogClose disabled={managing} render={<Button variant="outline" />}>Cancel</DialogClose>
                  <Button variant="destructive" disabled={managing || running} onClick={() => void manageSession()}>Delete session</Button>
                </DialogFooter>
              </>
            )}
          </DialogContent>
        </Dialog>
      </WorkbenchLayout.Primary>
      {workspace && path && <WorkbenchLayout.Rail className={styles.reads} label="Read receipts">
        {history && (
          <PendingChanges
            path={path}
            refreshKey={`${history.session.version}:${latest?.status}:${live?.pendingChanges ?? 0}`}
            disabled={running || history.session.archived}
            onConfirmSync={confirmSync}
          />
        )}
        <h2>Read receipts</h2>
        {receipts.length === 0 && <p className={styles.status}>Timeline reads will appear here.</p>}
        {receipts.map(({ key, receipt }) => <Receipt key={key} value={receipt} />)}
        {writeReceipts.length > 0 && (
          <section className={styles.writeReceipts} aria-label="Write receipts">
            <h2>Write receipts</h2>
            {writeReceipts.map((receipt) => (
              <WriteReceiptCard key={receipt.id} value={receipt} path={path} disabled={running} onReceipt={receiveWriteReceipt} />
            ))}
          </section>
        )}
      </WorkbenchLayout.Rail>}
    </WorkbenchLayout>
  )
}

const skillModes = { selected: 'Selected for this turn', loaded: 'Loaded by the Agent', resumed: 'Resumed' }

function TurnSkill({ skill }: { skill: SkillUse }) {
  return (
    <details className={styles.turnSkill}>
      <summary>{skill.name} · {skillModes[skill.mode]}</summary>
      {skill.resumeSequence && <p>Resumed from turn {skill.resumeSequence}</p>}
      <p>Source {skill.source} · Version <code>{skill.version}</code></p>
      <ReactMarkdown>{skill.instructions}</ReactMarkdown>
    </details>
  )
}

function updateLiveTurn(turn: LiveTurn, event: StreamEvent): LiveTurn {
  switch (event.type) {
    case 'start':
      return { ...turn, id: event.turnId, model: event.model, protocol: event.protocol,
        modelParameters: event.modelParameters, syncReceipt: event.syncReceipt, skill: event.skill }
    case 'working':
      return { ...turn, texts: [...turn.texts, ''], activity: event.label }
    case 'text-delta': {
      const current = turn.texts.at(-1) ?? ''
      return { ...turn, texts: [...turn.texts.slice(0, -1), current + event.text] }
    }
    case 'tool-input-delta':
    case 'tool-call':
      return { ...turn, activity: 'Using a tool' }
    case 'tool-result': {
      if (event.skill) return { ...turn, skill: event.skill, receipts: event.receipt ? [...turn.receipts, event.receipt] : turn.receipts }
      if (event.proposal) return { ...turn, proposal: event.proposal }
      if (event.pendingChange) return { ...turn, pendingChanges: turn.pendingChanges + 1 }
      const write = event.writeReceipt
      if (write && !turn.writeReceipts.some((receipt) => receipt.id === write.id)) {
        return { ...turn, writeReceipts: [...turn.writeReceipts, write] }
      }
      return event.receipt ? { ...turn, receipts: [...turn.receipts, event.receipt] } : turn
    }
    case 'sync-progress': {
      if (!turn.syncReceipt) return turn
      const { sourceId, ...branch } = event.syncProgress
      const sources = turn.syncReceipt.sources.map((source) => source.sourceId === sourceId
        ? { ...source, branches: source.branches.map((previous) => previous.name === branch.name ? branch : previous) }
        : source)
      return { ...turn, syncReceipt: { ...turn.syncReceipt, sources } }
    }
    case 'finish':
      return { ...turn, activity: 'Saving the turn', syncReceipt: event.syncReceipt ?? turn.syncReceipt }
    case 'error':
      return { ...turn, activity: 'Saving the turn' }
    default:
      return turn
  }
}

function ProposalLink({ proposal }: { proposal: ProposalRef }) {
  return (
    <p className={styles.receipt}>
      <Link to={proposalReviewURL(proposal)}>
        Review {proposal.audience} final proposal #{proposal.id}
      </Link>
    </p>
  )
}

function TurnModel({ model, protocol, parameters }: { model: string; protocol?: string; parameters?: TurnModelParameters }) {
  return (
    <div className={styles.turnModel}>
      <span>{model}{parameters?.providerHost ? ` · ${parameters.providerHost}` : protocol ? ` · ${protocol}` : ''}</span>
      {parameters && (
        <>
          <span>Reasoning {reasoningEffortLabels[parameters.reasoningEffort ?? 'auto']}</span>
          <span>Temperature {parameters.temperature ?? 'provider default'}</span>
        </>
      )}
      {parameters?.effortFallback && parameters.requestedReasoningEffort && (
        <p role="status">
          {reasoningEffortLabels[parameters.requestedReasoningEffort]} reasoning is unavailable for the current model. This turn used Automatic.
        </p>
      )}
    </div>
  )
}

function Message({ speaker, text }: { speaker: 'You' | 'Agent'; text: string }) {
  return (
    <div className={speaker === 'You' ? styles.user : styles.answer}>
      <h3>{speaker}</h3>
      {speaker === 'You' ? <p>{text}</p> : <ReactMarkdown remarkPlugins={[remarkGfm]} disallowedElements={['img']} skipHtml>{text}</ReactMarkdown>}
    </div>
  )
}

function Receipt({ value }: { value: ReadReceipt }) {
  if (!value.query) {
    return (
      <details className={styles.receipt}>
        <summary><span>{value.operation}</span><span>{value.source}</span></summary>
        <pre className={styles.readResult}>{JSON.stringify(value.result, null, 2)}</pre>
      </details>
    )
  }
  const { query, events, hasMore } = value
  const dates = query.startDate === query.endDate ? query.startDate : `${query.startDate} – ${query.endDate}`
  return (
    <details className={styles.receipt}>
      <summary><span>{value.operation}</span><span>{events.length} {events.length === 1 ? 'event' : 'events'}</span></summary>
      <dl>
        <dt>Source</dt><dd><Link to="/">{value.source}</Link></dd>
        <dt>Dates</dt><dd>{dates}</dd>
        <dt>Timezone</dt><dd>{query.timeZone}</dd>
        {query.windowStart.slice(0, 10) !== query.startDate && <><dt>Includes</dt><dd>{query.windowStart.slice(0, 10)} (Saturday)</dd></>}
        {query.source && <><dt>Filter</dt><dd>{query.source === 'auto' ? 'Collected events' : 'Manual events'}</dd></>}
        <dt>Page size</dt><dd>{query.limit}</dd>
        {query.cursor && <><dt>After event</dt><dd>#{query.cursor.id}</dd></>}
      </dl>
      {events.length > 0 && <ul>{events.map((event) => (
        <li key={event.id}>
          <span className={styles.evidence}>#{event.id} · {event.source}</span>
          <p>{event.content}{event.truncated && '…'}</p>
        </li>
      ))}</ul>}
      {hasMore && <p className={styles.status}>More events match this query.</p>}
    </details>
  )
}

function WriteReceiptCard({ value, path, disabled, onReceipt }: {
  value: WriteReceipt
  path: string
  disabled: boolean
  onReceipt: (value: WriteReceipt) => void
}) {
  const [undoing, setUndoing] = useState(false)
  const [error, setError] = useState('')
  const eventTime = value.operation === 'events.create' ? value.result.eventTime : undefined
  const title = {
    'events.create': 'Manual event',
    'plans.create': 'Plan item',
    'plan_comments.add': 'Plan item comment',
    'reports.create': 'Weekly report',
    'report_annotations.reply': 'Annotation reply',
  }[value.operation]
  const content = value.operation === 'reports.create' ? value.result.title
    : value.operation === 'plans.create' ? value.result.text
      : value.operation === 'report_annotations.reply' ? value.result.body : value.result.content

  async function undo() {
    setUndoing(true)
    setError('')
    try {
      onReceipt(await sessionJSON<WriteReceipt>(`${path}/write-receipts/${value.id}/undo`, { method: 'POST' }))
    } catch (cause) {
      const turn = await sessionJSON<Turn>(`${path}/turns/${value.turnId}`).catch(() => undefined)
      const receipt = turn?.writeReceipts?.find((item) => item.id === value.id)
      if (receipt) onReceipt(receipt)
      if (!receipt?.undoneAt) setError(errorMessage(cause))
    } finally {
      setUndoing(false)
    }
  }

  return (
    <article className={`${styles.receipt} ${styles.writeReceipt}`}>
      <div>
        <h3>{title} #{value.resourceId}</h3>
        {eventTime && <time className={styles.evidence} dateTime={eventTime}>{formatSystemDateTime(eventTime)}</time>}
        {value.operation === 'plan_comments.add' && <p className={styles.evidence}>Plan item #{value.result.planItemId}</p>}
        {value.operation === 'reports.create' && <p className={styles.evidence}>{value.result.weekStart} – {value.result.weekEnd}</p>}
        {value.operation === 'report_annotations.reply' && (
          <Link className={styles.evidence} to={`/reports/${value.result.reportId}?audience=${value.result.audience}&annotation=${value.result.number}&reply=${value.resourceId}`}>
            Annotation {value.result.number} · {value.result.audience}
          </Link>
        )}
      </div>
      <p>{value.operation === 'reports.create' && !value.undoneAt
        ? <Link to={`/reports/${value.resourceId}`}>{content}</Link>
        : content}</p>
      {value.undoneAt ? <p role="status" className={styles.status}>Undone</p>
        : value.modified ? <p className={styles.status}>Edited after recording</p>
        : <Button size="sm" variant="outline" disabled={disabled || undoing} onClick={() => void undo()}>
          {undoing ? 'Undoing…' : 'Undo'}
        </Button>}
      {error && <p role="alert" className={styles.error}>{error}</p>}
    </article>
  )
}

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : 'Could not load the Agent session.'
}
