import { createServer } from 'node:http'
import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

const sourceName = 'Release repository'
const token = 'fixture-repository-credential'
const authorEmail = 'tracked@example.test'

async function startGitHub() {
  const branches: string[] = []
  const allowFailure = Promise.withResolvers<void>()
  let releaseAttempts = 0
  const server = createServer(async (request, response) => {
    const branch = new URL(request.url ?? '/', 'http://localhost').searchParams.get('sha') ?? ''
    branches.push(branch)
    response.setHeader('Content-Type', 'application/json')
    if (request.headers.authorization !== `Bearer ${token}`) {
      response.writeHead(401).end()
    } else if (branch === 'main') {
      response.end('[]')
    } else if (branch !== 'release') {
      response.writeHead(404).end()
    } else if (++releaseAttempts === 1) {
      await allowFailure.promise
      response.writeHead(502).end(JSON.stringify({ message: token }))
    } else if (releaseAttempts === 2) {
      // Hold the first retry open until the user stops it.
      return
    } else {
      const date = '2026-01-01T00:00:00Z'
      response.end(JSON.stringify([{
        sha: 'test-release',
        commit: { message: 'Release shipped', author: { date, email: authorEmail }, committer: { date } },
      }]))
    }
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = server.address()
  if (!address || typeof address === 'string') throw new Error('GitHub fixture is missing its port')
  return {
    baseUrl: `http://127.0.0.1:${address.port}`,
    branches,
    failRelease: allowFailure.resolve,
    close: () => new Promise<void>((resolve, reject) => {
      allowFailure.resolve()
      server.close((error) => error ? reject(error) : resolve())
      server.closeAllConnections()
    }),
  }
}

test('approves a scoped collection sync separately and retries only unfinished branches in the same session', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()
  const github = await startGitHub()
  try {
    const created = await request.post('/api/collect/sources', {
      data: {
        type: 'git-remote-github',
        name: sourceName,
        projectScope: 'work',
        config: { baseUrl: github.baseUrl, owner: 'acme', repo: 'app', token, authorEmails: [authorEmail], branches: ['main', 'release', 'unselected'] },
      },
    })
    expect(created.status()).toBe(201)
    const source = await created.json() as { id: number }
    const eventResponse = await request.post('/api/events', { data: { content: 'Release status before review' } })
    expect(eventResponse.status()).toBe(201)
    const event = await eventResponse.json() as { id: number }

    await page.goto('/agent')
    await page.getByRole('button', { name: 'New session' }).click()
    await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction(
      'Sync main and release, and propose a wording change for the release event.',
      {
        steps: [
          { kind: 'stream', toolCalls: [
            { name: 'collect_sources', arguments: { operation: 'get', params: { id: source.id } } },
            {
              name: 'collect_sources',
              arguments: {
                operation: 'sync',
                params: { sources: [{ sourceId: source.id, branches: ['main', 'release'] }] },
                reason: 'Refresh the approved branches.',
              },
            },
            {
              name: 'events',
              arguments: {
                operation: 'update',
                params: { id: event.id, content: 'Release status after review' },
                reason: 'Clarify the release status.',
              },
            },
          ] },
          { kind: 'stream', text: 'The sync scope and the edit are ready for review.', requiredToolOutput: [sourceName, 'collect_sources.sync', 'events.update'] },
        ],
      },
    ))
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(page.getByText('The sync scope and the edit are ready for review.')).toBeVisible()
    const sessionURL = page.url()

    const reads = page.getByRole('complementary', { name: 'Read receipts' })
    await reads.getByText('collect_sources.get', { exact: true }).click()
    await expect(reads.getByText(new RegExp(`"name": "${sourceName}"`))).toBeVisible()
    for (const privateValue of [token, authorEmail, github.baseUrl]) {
      await expect(reads.getByText(privateValue, { exact: false })).toHaveCount(0)
    }

    const pending = page.getByRole('region', { name: 'Pending changes' })
    const syncCard = pending.getByText('Collection source sync', { exact: true })
    await syncCard.click()
    await expect(pending.getByText(`${sourceName} (#${source.id}) · Branches`, { exact: true })).toBeVisible()
    await expect(pending.getByText('["main","release"]', { exact: true })).toBeVisible()
    await expect(pending.getByText('unselected', { exact: false })).toHaveCount(0)

    await pending.getByText(`Event #${event.id}`, { exact: true }).click()
    const batch = pending.getByRole('button', { name: 'Confirm selected (1)', exact: true })
    await pending.getByRole('checkbox', { name: `Select Event #${event.id}`, exact: true }).check()
    await expect(pending.getByRole('checkbox')).toHaveCount(1)
    await expect(batch).toBeEnabled()
    expect(github.branches).toEqual([])

    const stream = page.waitForResponse((response) =>
      response.url().endsWith('/pending-changes/confirm') && response.request().method() === 'POST',
    )
    await pending.getByRole('button', { name: 'Confirm sync', exact: true }).click()
    expect((await stream).headers()['content-type']).toContain('application/x-ndjson')
    const conversation = page.getByRole('region', { name: 'Conversation' })
    const receipts = conversation.getByRole('region', { name: 'Collection sync receipt' })
    const live = receipts.filter({ hasText: 'Sync in progress' })
    await expect(live.getByText('main · 0 commits, 0 new events', { exact: true })).toBeVisible()
    await expect(live.getByText('release · Pending', { exact: true })).toBeVisible()
    await expect(page.getByRole('status').filter({ hasText: `Syncing ${sourceName} · release` })).toBeVisible()

    github.failRelease()
    const partial = receipts.filter({ hasText: 'Sync partially completed' })
    await expect(partial.getByText('release · Could not sync this branch.', { exact: true })).toBeVisible()
    await expect(partial.getByText(token)).toHaveCount(0)
    await expect(batch).toBeEnabled()

    await page.reload()
    await expect(page).toHaveURL(sessionURL)
    await expect(partial.getByText('main · 0 commits, 0 new events', { exact: true })).toBeVisible()
    await pending.getByText('Change receipts', { exact: true }).click()
    await syncCard.click()
    const retry = pending.getByRole('button', { name: 'Retry remaining branches', exact: true })
    await retry.click()
    await expect.poll(() => github.branches).toEqual(['main', 'release', 'release'])
    const stop = page.getByRole('button', { name: 'Stop', exact: true })
    await expect(stop).toBeEnabled()
    await stop.click()
    const stopped = receipts.filter({ hasText: 'Sync stopped' })
    await expect(stopped.getByText('main · 0 commits, 0 new events', { exact: true })).toBeVisible()

    await retry.click()
    const completed = receipts.filter({ hasText: 'Sync completed' })
    await expect(completed.getByText('release · 1 commit, 1 new event', { exact: true })).toBeVisible()
    await expect(retry).toHaveCount(0)
    expect(github.branches).toEqual(['main', 'release', 'release', 'release'])
    await page.reload()
    await expect(page).toHaveURL(sessionURL)
    await expect(completed.getByText('release · 1 commit, 1 new event', { exact: true })).toBeVisible()
    await expect(conversation.getByText('Retry collection sync', { exact: true })).toHaveCount(2)
  } finally {
    await github.close()
  }
})
