import { afterEach, describe, expect, it } from 'vitest'
import { runWrp, startStubServer } from './wrp-cli-harness.mjs'

const base = '/api/reports/31/variants/leadership/annotations'
const detail = base + '/A2'
const scope = ['--variant', 'leadership']
const annotation = {
  id: 12,
  number: 'A2',
  body: 'Clarify the timeline.',
  status: 'open',
  revision: 4,
  anchor: { selector: { exact: 'Last month' } },
  resolution: { state: 'ambiguous' },
  replies: [{ id: 27, kind: 'reply', body: 'Can use the release date.' }],
}
const stubs = []

async function stub(respond) {
  const server = await startStubServer(respond)
  stubs.push(server)
  return server
}

afterEach(async () => {
  await Promise.all(stubs.splice(0).map((server) => server.close()))
})

describe('wrp annotations reads', () => {
  it('prints intact scoped list and detail responses, including unrecognized fields', async () => {
    const returned = { ...annotation, futureField: 'preserved' }
    const server = await stub((request) => ({ body: request.url === detail ? returned : [returned] }))

    const listed = await runWrp(['annotations', 'list', '31', ...scope, '--status', 'resolved'], { stub: server })
    const shown = await runWrp(['annotations', 'show', '#31', 'A2', ...scope], { stub: server })

    expect(listed).toEqual({ code: 0, stdout: JSON.stringify([returned]) + '\n', stderr: '' })
    expect(shown).toEqual({ code: 0, stdout: JSON.stringify(returned) + '\n', stderr: '' })
    expect(server.requests.map(({ method, url }) => [method, url])).toEqual([
      ['GET', base + '?status=resolved'],
      ['GET', detail],
    ])
  })
})

describe('wrp annotation writes', () => {
  const reply = 'Updated from the report source.'
  const anchor = { blockIndex: 0, blockId: 'b1', start: 4, end: 12 }
  const exact = { exact: '**Dispatch**', prefix: 'Pilot' }

  it.each([
    ['add', [], ['--body', annotation.body, '--anchor', JSON.stringify(exact)], 201, base,
      { body: annotation.body, anchor: exact }, 'added'],
    ['reply', ['A2'], ['--body', reply], 201, detail + '/replies', { body: reply }, 'replied to'],
    ['resolve', ['A2'], ['--expected-revision', '4'], 200, detail + '/resolve', { expectedRevision: 4 }, 'resolved'],
    ['reopen', ['A2'], ['--expected-revision', '4'], 200, detail + '/reopen', { expectedRevision: 4 }, 'reopened'],
    ['re-anchor', ['A2'], ['--expected-revision', '4', '--anchor', JSON.stringify(anchor), '--expected-final-revision', '9', '--resolve', '--reply', reply],
      200, detail + '/re-anchor', { expectedRevision: 4, anchor, expectedFinalRevision: 9, resolve: true, reply }, 're-anchored'],
  ])('issues %s and prints the verbatim receipt after feedback', async (verb, positional, flags, status, url, payload, action) => {
    const returned = { ...annotation, revision: 5, serverField: 44 }
    const server = await stub(() => ({ status, body: returned }))
    const result = await runWrp(['annotations', verb, '31', ...positional, ...scope, ...flags], { stub: server })
    expect(result).toEqual({
      code: 0,
      stdout: `✓ annotation ${action}: #31 (leadership) A2\n${JSON.stringify(returned)}\n`,
      stderr: '',
    })
    expect(server.requests).toHaveLength(1)
    expect(server.requests[0]).toMatchObject({ method: 'POST', url, body: JSON.stringify(payload) })
  })

  it('leaves a version conflict in the error envelope', async () => {
    const server = await stub(() => ({
      status: 409, body: { code: 'REVISION_CONFLICT', error: 'The annotation changed.' },
    }))
    const result = await runWrp(['annotations', 'resolve', '31', 'A2', ...scope, '--expected-revision', '4'], { stub: server })

    expect(result.code).toBe(1)
    expect(result.stdout).toBe('')
    expect(JSON.parse(result.stderr).error).toMatchObject({ status: 409, code: 'REVISION_CONFLICT' })
  })
})

describe('wrp annotation deletion', () => {
  it.each([
    ['delete', [], detail, '2 thread entries', { number: 'A2', revision: 5, deleted: true }],
    ['delete-reply', ['27'], detail + '/replies/27', 'Can use the release date.', { ...annotation, revision: 5, replies: [] }],
  ])('previews %s, requires the reviewed revision and lets the server reject stale confirmation', async (verb, positional, url, previewText, receipt) => {
    const server = await stub(() => ({
      body: { ...annotation, replies: [...annotation.replies, { id: 28, kind: 'reopened' }] },
    }))
    const args = ['annotations', verb, '31', 'A2', ...positional, ...scope]

    const plan = await runWrp(args, { stub: server })
    expect(plan.code).toBe(1)
    expect(plan.stderr).toBe('')
    expect(plan.stdout).toContain('PLAN:\n')
    expect(plan.stdout).toContain('#31 (leadership) A2')
    expect(plan.stdout).toContain(previewText)
    expect(plan.stdout).toContain('--confirm --expected-revision 4')
    expect(server.requests.map(({ method, url }) => [method, url])).toEqual([['GET', detail]])

    const noRevision = await runWrp([...args, '--confirm'], { stub: server })
    expect(noRevision.code).toBe(1)
    expect(noRevision.stdout).toBe('')
    expect(JSON.parse(noRevision.stderr).error.message).toContain('--expected-revision')
    expect(server.requests).toHaveLength(1)

    const confirmed = [...args, '--confirm', '--expected-revision', '4']
    server.respond(() => ({ status: 409, body: { code: 'REVISION_CONFLICT', error: 'The annotation changed.' } }))
    const stale = await runWrp(confirmed, { stub: server })
    expect(stale.code).toBe(1)
    expect(stale.stdout).toBe('')
    expect(JSON.parse(stale.stderr).error.code).toBe('REVISION_CONFLICT')
    expect(server.requests[1]).toMatchObject({ method: 'DELETE', url, body: '{"expectedRevision":4}' })

    server.respond(() => ({ body: receipt }))
    const deleted = await runWrp(confirmed, { stub: server })
    expect(deleted.code).toBe(0)
    expect(deleted.stdout).toMatch(/^✓ annotation.* deleted:/)
    expect(JSON.parse(deleted.stdout.split('\n')[1])).toEqual(receipt)
    expect(server.requests[2]).toMatchObject({ method: 'DELETE', url, body: '{"expectedRevision":4}' })
  })

  it('identifies only ordinary replies as valid preview targets', async () => {
    const server = await stub(() => ({ body: {
      ...annotation, replies: [...annotation.replies, { id: 28, kind: 'resolved' }],
    } }))
    const result = await runWrp(['annotations', 'delete-reply', '31', 'A2', '28', ...scope], { stub: server })

    expect(result.code).toBe(1)
    expect(result.stdout).toBe('')
    expect(JSON.parse(result.stderr).error.message).toContain('System entries cannot be deleted individually')
    expect(server.requests.map(({ method, url }) => [method, url])).toEqual([['GET', detail]])
  })
})

describe('Flow C through wrp', () => {
  const report = '/api/reports/31'
  const previewPath = base + '/preview-impact'
  const content = '# Outcomes\n\nWe shipped the pilot on Friday.'
  const previewArgs = ['annotations', 'preview-impact', '31', ...scope, '--content', content,
    '--source-revision', '5', '--expected-final-revision', '8']
  const saveArgs = ['reports', 'save-final', '31', ...scope, '--content', content,
    '--source-revision', '5', '--expected-final-revision', '8', '--template-id', '12', '--ai-style-key', 'concise']
  const review = { number: 'A2', revision: 4, before: { state: 'active' }, after: { state: 'lost' } }
  const previewed = { finalRevision: 8, annotationImpact: { review: [review], recovered: [] } }
  const actual = {
    variant: 'leadership',
    finalContent: content,
    finalStatus: 'current',
    finalRevision: 9,
    annotationImpact: { review: [review, { number: 'A7', revision: 3 }], recovered: [] },
  }
  const write = (verb, number, revision, server) =>
    runWrp(['annotations', verb, '31', number, ...scope, '--expected-revision', revision], { stub: server })

  it('performs a read-only preview and separates the actual save receipt from partial writeback', async () => {
    const server = await stub(({ url }) => {
      switch (url) {
        case previewPath: return { body: previewed }
        case report + '/final': return { body: actual }
        case base + '/A2/resolve': return { body: { ...annotation, revision: 5, status: 'resolved' } }
        case base + '/A3/resolve': return { status: 409, body: { code: 'REVISION_CONFLICT', error: 'The annotation changed.' } }
        case base + '/A3': return { body: { ...annotation, number: 'A3', revision: 2 } }
        default: return { status: 404 }
      }
    })
    const preview = await runWrp(previewArgs, { stub: server })
    expect(preview).toEqual({ code: 0, stdout: JSON.stringify(previewed) + '\n', stderr: '' })
    expect(server.requests).toHaveLength(1)
    expect(server.requests[0]).toMatchObject({
      method: 'POST', url: previewPath,
      body: JSON.stringify({ content, sourceRevision: 5, expectedFinalRevision: 8 }),
    })

    // The user approved the full candidate and actions on A2 and A3 after preview.
    const saved = await runWrp(saveArgs, { stub: server })
    expect(saved.code).toBe(0)
    expect(saved.stdout).toMatch(/^✓ final saved:/)
    expect(JSON.parse(saved.stdout.split('\n')[1])).toEqual(actual)
    expect(server.requests[1]).toMatchObject({
      method: 'PUT', url: report + '/final',
      body: JSON.stringify({
        variant: 'leadership', content, sourceRevision: 5, expectedFinalRevision: 8, templateId: '12', aiStyleKey: 'concise',
      }),
    })

    const applied = await write('resolve', 'A2', '4', server)
    const conflicted = await write('resolve', 'A3', '1', server)
    const refreshed = await runWrp(['annotations', 'show', '31', 'A3', ...scope], { stub: server })
    expect(applied.code).toBe(0)
    expect(JSON.parse(applied.stdout.split('\n')[1])).toMatchObject({ number: 'A2', revision: 5, status: 'resolved' })
    expect(conflicted.code).toBe(1)
    expect(JSON.parse(conflicted.stderr).error.code).toBe('REVISION_CONFLICT')
    expect(JSON.parse(refreshed.stdout)).toMatchObject({ number: 'A3', revision: 2, status: 'open' })
    expect(server.requests.slice(2).map(({ method, url }) => [method, url])).toEqual([
      ['POST', detail + '/resolve'],
      ['POST', base + '/A3/resolve'],
      ['GET', base + '/A3'],
    ])
  })

  it('keeps a conflicting save separate from a new preview and approval', async () => {
    let finalRevision = 8
    const server = await stub(({ method, url, body }) => {
      if (method === 'GET') return { body: { variants: [{ variant: 'leadership', sourceRevision: 5, finalRevision }] } }
      if (url === report + '/final') {
        finalRevision = 9
        return { status: 409, body: { error: 'The final version has changed.', code: 'FINAL_REVISION_CONFLICT' } }
      }
      if (JSON.parse(body).expectedFinalRevision !== finalRevision) return { status: 409 }
      return { body: { ...previewed, finalRevision } }
    })

    expect((await runWrp(previewArgs, { stub: server })).code).toBe(0)
    const conflict = await runWrp(saveArgs, { stub: server })
    expect(conflict.code).toBe(1)
    expect(conflict.stdout).toBe('')
    expect(JSON.parse(conflict.stderr).error.code).toBe('FINAL_REVISION_CONFLICT')

    const current = await runWrp(['reports', 'show', '31', ...scope], { stub: server })
    const revision = JSON.parse(current.stdout).variants[0].finalRevision
    const renewed = await runWrp([...previewArgs.slice(0, -1), String(revision)], { stub: server })
    expect(JSON.parse(renewed.stdout).finalRevision).toBe(9)
    expect(server.requests.map(({ method, url }) => [method, url])).toEqual([
      ['POST', previewPath],
      ['PUT', report + '/final'],
      ['GET', report],
      ['POST', previewPath],
    ])
  })

  it('does not present an unreadable save response as a writeback receipt', async () => {
    const server = await stub(({ method }) => method === 'PUT'
      ? { raw: '{' }
      : { body: { variants: [{ variant: 'leadership', finalContent: content, finalRevision: 9 }] } })

    const ambiguous = await runWrp(saveArgs, { stub: server })
    expect(ambiguous.code).toBe(1)
    expect(ambiguous.stdout).toBe('')
    expect(JSON.parse(ambiguous.stderr).error.code).toBe('RECEIPT_UNAVAILABLE')

    const recovered = await runWrp(['reports', 'show', '31', ...scope], { stub: server })
    expect(JSON.parse(recovered.stdout).variants[0]).toMatchObject({ finalContent: content, finalRevision: 9 })
    expect(server.requests.map(({ method, url }) => [method, url])).toEqual([
      ['PUT', report + '/final'],
      ['GET', report],
    ])
  })
})

describe('annotation command scope', () => {
  it.each([
    ['list', []], ['show', ['A2']], ['add', []], ['reply', ['A2']],
    ['resolve', ['A2']], ['reopen', ['A2']], ['re-anchor', ['A2']],
    ['delete', ['A2']], ['delete-reply', ['A2', '27']], ['preview-impact', []],
  ])('requires an explicit audience for %s before making any request', async (verb, positional) => {
    const server = await stub()
    const result = await runWrp(['annotations', verb, '31', ...positional], { stub: server })
    expect(result.code).toBe(1)
    expect(JSON.parse(result.stderr).error.message).toContain('--variant')
    expect(server.requests).toHaveLength(0)
  })

  it('uses independent audience paths and rejects a block index without its identity', async () => {
    const server = await stub(() => ({ body: [] }))
    const result = await runWrp(['annotations', 'list', '31', '--variant', 'personal'], { stub: server })
    expect(result.stdout).toBe('[]\n')
    expect(server.requests[0].url).toBe('/api/reports/31/variants/personal/annotations?status=open')

    const invalid = await runWrp(['annotations', 're-anchor', '31', 'A2', ...scope,
      '--expected-revision', '4', '--anchor', '{"blockIndex":0}'], { stub: server })
    expect(invalid.code).toBe(1)
    expect(JSON.parse(invalid.stderr).error.message).toContain('blockIndex and blockId')
    expect(server.requests).toHaveLength(1)
  })
})

it('can read back a committed reply after the caller times out without repeating the append', async () => {
  const reply = 'The date is now explicit.'
  const replyArgs = ['annotations', 'reply', '31', 'A2', ...scope, '--body', reply]
  const readArgs = ['annotations', 'show', '31', 'A2', ...scope]
  let current = annotation
  let finishReply
  const delayedResponse = new Promise((resolve) => { finishReply = resolve })
  const server = await stub(({ method }) => {
    if (method === 'GET') return { body: current }
    current = {
      ...current,
      revision: current.revision + 1,
      replies: [...current.replies, { id: 29, kind: 'reply', body: reply, author: { kind: 'external-agent' } }],
    }
    return delayedResponse
  })

  try {
    const before = await runWrp(readArgs, { stub: server })
    expect(JSON.parse(before.stdout).replies).toHaveLength(1)
    const timedOut = await runWrp(replyArgs, { stub: server, timeoutMs: 1000 })
    expect(timedOut).toEqual({ code: null, stdout: '', stderr: '' })

    const readBack = await runWrp(readArgs, { stub: server })
    const after = JSON.parse(readBack.stdout)
    expect(after.revision).toBe(5)
    expect(after.replies.slice(1)).toEqual([
      { id: 29, kind: 'reply', body: reply, author: { kind: 'external-agent' } },
    ])
    expect(server.requests.map(({ method, url }) => [method, url])).toEqual([
      ['GET', detail], ['POST', detail + '/replies'], ['GET', detail],
    ])
  } finally {
    finishReply({ status: 201, body: current })
  }
})
