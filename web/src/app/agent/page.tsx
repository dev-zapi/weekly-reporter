import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { Plus, Send, Square } from 'lucide-react'

import { WorkbenchLayout } from '@/components/WorkbenchLayout'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import {
  readTurnStream, sessionJSON, SessionRequestError, sessionResponse,
  type History, type ReadReceipt, type Session, type SessionPage, type StreamEvent, type Submission, type Turn,
} from './api'
import styles from './workspace.module.css'

export default function AgentWorkspace() {
  const { sessionId } = useParams()
  const navigate = useNavigate()
  const [list, setList] = useState<SessionPage | null>(null)
  const [creating, setCreating] = useState(false)
  const [listError, setListError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    sessionJSON<SessionPage>('', { signal: controller.signal })
      .then((page) => setList((previous) => {
        if (!previous) return page
        const current = new Map(previous.sessions.map((session) => [session.id, session]))
        for (const session of page.sessions) {
          const saved = current.get(session.id)
          if (!saved || saved.version < session.version) current.set(session.id, session)
        }
        return { sessions: [...current.values()].sort((a, b) => b.id - a.id), before: page.before }
      }))
      .catch((error: Error) => { if (!controller.signal.aborted) setListError(error.message) })
    return () => controller.abort()
  }, [])

  const updateSession = useCallback((session: Session) => {
    setList((current) => {
      if (!current) return { sessions: [session] }
      const existing = current.sessions.find((item) => item.id === session.id)
      if (existing && existing.version > session.version) return current
      const sessions = existing
        ? current.sessions.map((item) => item.id === session.id ? session : item)
        : [...current.sessions, session].sort((a, b) => b.id - a.id)
      return { ...current, sessions }
    })
  }, [])

  async function create() {
    setCreating(true)
    setListError('')
    try {
      const session = await sessionJSON<Session>('', { method: 'POST' })
      updateSession(session)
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
      const next = await sessionJSON<SessionPage>(`?before=${list.before}`)
      setList((current) => {
        const sessions = new Map(current?.sessions.map((session) => [session.id, session]))
        for (const session of next.sessions) if (!sessions.has(session.id)) sessions.set(session.id, session)
        return { sessions: [...sessions.values()], before: next.before }
      })
    } catch (error) {
      setListError(errorMessage(error))
    }
  }

  return (
    <div className={styles.workspace}>
      <header className={styles.header}>
        <h1>Agent</h1>
        <Button onClick={() => void create()} disabled={creating}><Plus aria-hidden="true" />New session</Button>
      </header>
      {listError && <p role="alert" className={styles.error}>{listError}</p>}
      {list && list.sessions.length > 0 && (
        <nav aria-label="Agent sessions" className={styles.sessions}>
          {list.sessions.map((session) => (
            <Link key={session.id} to={`/agent/${session.id}`}
              aria-current={sessionId === String(session.id) ? 'page' : undefined}
              title={session.title}>
              {session.title}
            </Link>
          ))}
          {list.before && <Button size="sm" variant="ghost" onClick={() => void loadMore()}>More sessions</Button>}
        </nav>
      )}
      {sessionId
        ? <Conversation key={sessionId} path={`/${encodeURIComponent(sessionId)}`} onSession={updateSession} />
        : <p className={styles.empty}>{list && list.sessions.length > 0 ? 'Choose a session to continue.' : 'Start a session to query your timeline.'}</p>}
    </div>
  )
}

type LiveTurn = {
  id?: number
  message: string
  texts: string[]
  receipts: ReadReceipt[]
  activity: string
}

function Conversation({ path, onSession }: { path: string; onSession: (session: Session) => void }) {
  const [history, setHistory] = useState<History | null>(null)
  const [draft, setDraft] = useState('')
  const [live, setLive] = useState<LiveTurn | null>(null)
  const [error, setError] = useState('')
  const [stopping, setStopping] = useState(false)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const pending = useRef<Submission | null>(null)
  const submitting = useRef(false)
  const controller = useRef<AbortController | null>(null)

  const latest = history?.turns.at(-1)
  const activeTurnId = live?.id ?? (latest?.status === 'running' ? latest.id : undefined)
  const running = live !== null || activeTurnId !== undefined

  const receiveHistory = useCallback((result: History) => {
    setHistory((current) => {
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

  const loadHistory = useCallback(async (signal?: AbortSignal) => {
    const result = await sessionJSON<History>(path, { signal })
    if (!signal?.aborted) receiveHistory(result)
    return result
  }, [path, receiveHistory])

  useEffect(() => {
    const request = new AbortController()
    sessionJSON<History>(path, { signal: request.signal })
      .then((result) => { if (!request.signal.aborted) receiveHistory(result) })
      .catch((cause: unknown) => { if (!request.signal.aborted) setError(errorMessage(cause)) })
    return () => {
      request.abort()
      controller.current?.abort()
    }
  }, [path, receiveHistory])

  useEffect(() => {
    if (live || !activeTurnId) return
    const request = new AbortController()
    const poll = setInterval(() => {
      loadHistory(request.signal).catch((cause: unknown) => {
        if (!request.signal.aborted) setError(errorMessage(cause))
      })
    }, 1200)
    return () => {
      clearInterval(poll)
      request.abort()
    }
  }, [activeTurnId, live, loadHistory])

  async function loadOlder() {
    if (!history?.before || loadingOlder) return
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
    if (!history || !message || running || submitting.current) return
    const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone
    const retry = pending.current
    const submission: Submission = retry?.message === message && retry.timeZone === timeZone ? retry : {
      message, timeZone, expectedSessionVersion: history.session.version, clientSubmissionId: crypto.getRandomValues(new Uint32Array(4)).join('-'),
    }
    pending.current = submission
    submitting.current = true
    const request = new AbortController()
    controller.current = request
    setError('')
    setLive({ message, texts: [], receipts: [], activity: 'Connecting' })

    let accepted = false
    const acknowledge = () => {
      accepted = true
      setDraft('')
    }
    const onEvent = (event: StreamEvent) => {
      if (event.type === 'start') acknowledge()
      setLive((turn) => turn && updateLiveTurn(turn, event))
    }

    try {
      const response = await sessionResponse(`${path}/turns`, {
        signal: request.signal,
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(submission),
      })
      if (response.headers.get('content-type')?.startsWith('application/x-ndjson')) {
        await readTurnStream(response, onEvent)
      } else {
        await response.json()
        acknowledge()
      }
    } catch (cause) {
      if (!request.signal.aborted) setError(errorMessage(cause))
      if (cause instanceof SessionRequestError && cause.status < 500) pending.current = null
    } finally {
      if (!request.signal.aborted) {
        try {
          const result = await loadHistory(request.signal)
          if (result.turns.some((turn) => turn.clientSubmissionId === submission.clientSubmissionId)) acknowledge()
        } catch (cause) {
          if (!request.signal.aborted) setError(errorMessage(cause))
        }
      }
      if (accepted) pending.current = null
      if (!request.signal.aborted) setLive(null)
      submitting.current = false
    }
  }

  async function stop() {
    if (!activeTurnId || stopping) return
    setStopping(true)
    try {
      await sessionJSON<Turn>(`${path}/turns/${activeTurnId}/stop`, { method: 'POST' })
      if (!live) await loadHistory()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setStopping(false)
    }
  }

  const savedTurns = history?.turns.filter((turn) => turn.id !== live?.id) ?? []
  const receipts = savedTurns.flatMap((turn) =>
    turn.steps.flatMap((step) => (step.tools ?? []).flatMap((tool) => tool.receipt ? [tool.receipt] : []))
      .map((receipt, index) => ({ key: `${turn.id}-${index}`, receipt })),
  )
  if (live) {
    for (const [index, receipt] of live.receipts.entries()) receipts.push({ key: `${live.id}-${index}`, receipt })
  }

  return (
    <WorkbenchLayout className={styles.layout}>
      <WorkbenchLayout.Primary className={styles.conversation} aria-label="Conversation">
        {!history && !error && <p role="status">Loading session…</p>}
        {history?.before && (
          <Button variant="outline" onClick={() => void loadOlder()} disabled={loadingOlder}>Earlier messages</Button>
        )}
        <div className={styles.transcript}>
          {savedTurns.map((turn) => (
            <article key={turn.id} className={styles.turn}>
              <Message speaker="You" text={turn.message} />
              {turn.steps.map((step, index) => step.text && <Message key={index} speaker="Agent" text={step.text} />)}
              {turn.status === 'aborted' && <p className={styles.status}>Turn stopped.</p>}
              {turn.error && <p className={styles.status}>{turn.error}</p>}
            </article>
          ))}
          {live && (
            <article className={styles.turn}>
              <Message speaker="You" text={live.message} />
              {live.texts.map((text, index) => text && <Message key={index} speaker="Agent" text={text} />)}
            </article>
          )}
        </div>
        {running && <p className={styles.status} role="status">{live?.activity ?? 'Working'}</p>}
        {error && <p className={styles.error} role="alert">{error}</p>}
        <form className={styles.composer} onSubmit={(event) => void send(event)}>
          <label htmlFor="agent-message">Message</label>
          <Textarea id="agent-message" value={draft} onChange={(event) => setDraft(event.target.value)}
            placeholder="What did I work on yesterday?" disabled={running || !history} rows={3} />
          <div className={styles.composerActions}>
            {running ? (
              <Button type="button" variant="outline" onClick={() => void stop()} disabled={!activeTurnId || stopping}>
                <Square aria-hidden="true" />Stop
              </Button>
            ) : (
              <Button type="submit" disabled={!draft.trim() || !history}><Send aria-hidden="true" />Send</Button>
            )}
          </div>
        </form>
      </WorkbenchLayout.Primary>
      <WorkbenchLayout.Rail className={styles.reads} label="Read receipts">
        <h2>Read receipts</h2>
        {receipts.length === 0 && <p className={styles.status}>Timeline reads will appear here.</p>}
        {receipts.map(({ key, receipt }) => <Receipt key={key} value={receipt} />)}
      </WorkbenchLayout.Rail>
    </WorkbenchLayout>
  )
}

function updateLiveTurn(turn: LiveTurn, event: StreamEvent): LiveTurn {
  switch (event.type) {
    case 'start':
      return { ...turn, id: event.turnId }
    case 'working':
      return { ...turn, texts: [...turn.texts, ''], activity: event.label }
    case 'text-delta': {
      const current = turn.texts.at(-1) ?? ''
      return { ...turn, texts: [...turn.texts.slice(0, -1), current + event.text] }
    }
    case 'tool-input-delta':
    case 'tool-call':
      return { ...turn, activity: 'Reading the timeline' }
    case 'tool-result':
      return event.receipt ? { ...turn, receipts: [...turn.receipts, event.receipt] } : turn
    case 'finish':
    case 'error':
      return { ...turn, activity: 'Saving the turn' }
    default:
      return turn
  }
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

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : 'Could not load the Agent session.'
}
