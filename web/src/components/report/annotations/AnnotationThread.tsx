import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { ContentWithReferences } from '@/components/ContentWithReferences'
import { formatSystemDateTime } from '@/lib/time-format'
import styles from './annotations.module.css'

interface AnnotationAuthor {
  kind: 'user' | 'external-agent' | 'system-agent'
  name?: string
  sessionId?: number
  turnId?: number
}

interface ThreadEntry {
  id: number
  kind: 'reply' | 'resolved' | 'reopened' | 'reanchored'
  body?: string
  author: AnnotationAuthor
  createdAt: string
}

export interface AnnotationThreadData {
  number: string
  body: string
  status: 'open' | 'resolved'
  revision: number
  author: AnnotationAuthor
  createdAt: string
  replies: ThreadEntry[]
}

export type ThreadAction =
  | { kind: 'reply'; body: string }
  | { kind: 'resolve' | 'reopen' | 'delete' }
  | { kind: 'deleteReply'; id: number }

const entryLabels = { resolved: 'Resolved', reopened: 'Reopened', reanchored: 'Reanchored' }

function Attribution({ author, createdAt }: { author: AnnotationAuthor; createdAt: string }) {
  const kind = author.kind === 'external-agent' ? 'External agent' : author.kind === 'system-agent' ? 'System Agent' : 'You'
  return (
    <div className={styles.attribution}>
      <span>{author.name ? `${author.name} · ${kind}` : kind}</span>
      {author.kind === 'system-agent' && author.sessionId && author.turnId && (
        <Link to={`/agent/${author.sessionId}`}>Session #{author.sessionId} · Turn #{author.turnId}</Link>
      )}
      <time dateTime={createdAt}>{formatSystemDateTime(new Date(createdAt))}</time>
    </div>
  )
}

export function AnnotationThread({
  annotation,
  pending,
  onAction,
  onReferenceClick,
}: {
  annotation: AnnotationThreadData
  pending: boolean
  onAction: (action: ThreadAction) => Promise<boolean>
  onReferenceClick: (id: number) => void
}) {
  const [replying, setReplying] = useState(false)
  const [body, setBody] = useState('')
  const { number, status } = annotation

  async function submitReply(event: FormEvent) {
    event.preventDefault()
    if (!body.trim() || pending) return
    if (await onAction({ kind: 'reply', body })) {
      setBody('')
      setReplying(false)
    }
  }

  return (
    <>
      <p><ContentWithReferences content={annotation.body} eventReferencesOnly onReferenceClick={onReferenceClick} /></p>
      <Attribution author={annotation.author} createdAt={annotation.createdAt} />
      {annotation.replies.length > 0 && (
        <ol className={styles.thread} aria-label={`Replies to ${number}`}>
          {annotation.replies.map((entry) => (
            <li key={entry.id} data-annotation-reply={entry.id} tabIndex={-1}>
              {entry.kind === 'reply' ? (
                <>
                  <p><ContentWithReferences content={entry.body ?? ''} eventReferencesOnly onReferenceClick={onReferenceClick} /></p>
                  <Attribution author={entry.author} createdAt={entry.createdAt} />
                  <button
                    className={styles.threadButton}
                    type="button"
                    disabled={pending}
                    onClick={() => {
                      if (window.confirm(`Delete this reply to ${number}?`)) void onAction({ kind: 'deleteReply', id: entry.id })
                    }}
                  >Delete reply</button>
                </>
              ) : (
                <>
                  <strong>{entryLabels[entry.kind]}</strong>
                  <Attribution author={entry.author} createdAt={entry.createdAt} />
                </>
              )}
            </li>
          ))}
        </ol>
      )}
      {replying && (
        <form className={styles.replyForm} onSubmit={(event) => void submitReply(event)}>
          <label>
            Reply to {number}
            <textarea value={body} onChange={(event) => setBody(event.target.value)} rows={3} autoFocus />
          </label>
          <div className={styles.threadActions}>
            <button className={styles.threadButton} type="submit" disabled={pending || !body.trim()}>Post reply</button>
            <button className={styles.threadButton} type="button" onClick={() => setReplying(false)} disabled={pending}>Cancel</button>
          </div>
        </form>
      )}
      <div className={styles.threadActions}>
        {!replying && (
          <button className={styles.threadButton} type="button" onClick={() => setReplying(true)} disabled={pending}>Reply</button>
        )}
        <button
          className={styles.threadButton}
          type="button"
          disabled={pending}
          aria-label={`${status === 'open' ? 'Resolve' : 'Reopen'} ${number}`}
          onClick={() => void onAction({ kind: status === 'open' ? 'resolve' : 'reopen' })}
        >{status === 'open' ? 'Resolve' : 'Reopen'}</button>
        <button
          className={styles.threadButton}
          type="button"
          disabled={pending}
          aria-label={`Delete ${number}`}
          onClick={() => {
            if (window.confirm(`Delete annotation ${number} and its entire thread?`)) void onAction({ kind: 'delete' })
          }}
        >Delete</button>
      </div>
    </>
  )
}
