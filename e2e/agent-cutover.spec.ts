import { expect, test } from '@playwright/test'
import { spawn, type ChildProcess } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import path from 'node:path'
import { runWr } from './app-fixture'
import { wrBin, wrRollbackBin } from './go-server'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

test('preserves generation history and rejects a pre-rollback review after restarting in Agent mode', async ({ page, request }) => {
  test.setTimeout(90_000)
  const root = await mkdtemp(path.join(process.cwd(), '.e2e-worker-agent-cutover-'))
  const env = {
    ...process.env,
    XDG_DATA_HOME: path.join(root, 'data'),
    XDG_CONFIG_HOME: path.join(root, 'config'),
    PORT: '3392',
    HOSTNAME: '127.0.0.1',
    WR_AUTH_DISABLED: '1',
  }
  const base = 'http://127.0.0.1:3392'
  const url = (pathname: string) => `${base}${pathname}`
  let server: ChildProcess | undefined
  let serverExit: Promise<unknown[]> | undefined

  async function start(binary: string) {
    server = spawn(binary, ['serve'], { env, stdio: ['ignore', 'pipe', 'pipe'] })
    serverExit = once(server, 'exit')
    let logs = ''
    server.stderr?.on('data', (data) => { logs += data.toString() })
    await expect.poll(async () => {
      if (server?.exitCode !== null) throw new Error(logs)
      return fetch(url('/health')).then((response) => response.ok).catch(() => false)
    }).toBe(true)
  }

  async function stop() {
    server?.kill()
    await serverExit
    server = undefined
    serverExit = undefined
  }

  const change = (operation: string) => runWr(['db', 'agent-cutover', operation], env)
  const oldFinal = '# Legacy adopted version'
  const rollbackFinal = '# Saved during rollback'
  const newFinal = '# Agent final after renewed review'

  try {
    const initialMigration = await runWr(['db', 'migrate'], env)
    expect(initialMigration).toContain('applied')
    await change('rollback')
    await start(wrRollbackBin)
    expect((await request.get(url('/api/agent/sessions'))).status()).toBe(404)
    expect((await request.put(url('/api/settings/ai'), {
      data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
    })).ok()).toBe(true)
    const frozenResponse = await request.post(url('/api/events'), {
      data: { content: 'Approved frozen cutover evidence', eventTime: '2026-12-09T12:00:00Z' },
    })
    expect(frozenResponse.status()).toBe(201)
    const { id: frozenEventID } = await frozenResponse.json()
    const reportResponse = await request.post(url('/api/reports'), {
      data: { title: 'Cutover report', weekStart: '2026-12-06T00:00:00Z', weekEnd: '2026-12-11T23:59:59Z' },
    })
    expect(reportResponse.status()).toBe(201)
    const { report: { id: reportID } } = await reportResponse.json()
    const reportAPI = url(`/api/reports/${reportID}`)
    const sessions = `${reportAPI}/generation-sessions`
    const sessionResponse = await request.post(sessions, {
      data: { variant: 'personal', templateId: 'official-general' },
    })
    expect(sessionResponse.status()).toBe(201)
    const { id: legacySession } = await sessionResponse.json()
    const legacySessionPath = `${sessions}/${legacySession}`
    const legacyProposal = (content: string) => ({
      kind: 'stream' as const,
      toolCalls: [{ name: 'propose_final_report', arguments: { content, summary: ['Cutover evidence'] } }],
    })
    const oldTurns = scriptedInstruction('Draft legacy versions for the archive.', {
      steps: [legacyProposal(oldFinal), legacyProposal('# Unadopted legacy draft')],
    })
    expect((await request.post(`${legacySessionPath}/turns`, { data: { message: oldTurns } })).ok()).toBe(true)
    const { proposals: [adopted] } = await (await request.get(legacySessionPath)).json()
    expect((await request.post(`${legacySessionPath}/proposals/${adopted.id}/accept`)).ok()).toBe(true)
    expect((await request.post(`${legacySessionPath}/turns`, { data: { message: 'Draft the next legacy version.' } })).ok()).toBe(true)
    const { proposals: [, unadopted] } = await (await request.get(legacySessionPath)).json()
    expect(unadopted).toMatchObject({ status: 'pending' })
    expect((await request.delete(legacySessionPath)).ok()).toBe(true)

    await stop()
    await change('resume')
    await start(wrBin)
    const sources = url(`/api/agent/reports/${reportID}/sources/personal`)
    expect(await (await request.get(sources)).json()).toEqual([
      expect.objectContaining({ kind: 'legacy', proposalId: adopted.id, sessionId: legacySession }),
    ])
    expect((await request.get(`${sources}/legacy/${unadopted.id}`)).status()).toBe(404)
    expect((await request.get(legacySessionPath)).status()).toBe(404)
    expect((await request.post(sessions, { data: { variant: 'personal' } })).status()).toBe(404)
    expect((await request.post(`${legacySessionPath}/turns`, { data: { message: 'Old tab' } })).status()).toBe(404)
    expect((await request.post(`${legacySessionPath}/proposals/${unadopted.id}/accept`)).status()).toBe(404)
    expect((await request.delete(reportAPI)).status()).toBe(409)

    await page.goto(url(`/reports/${reportID}?audience=personal`))
    await expect(page.getByRole('button', { name: 'Open Agent Dock' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'AI chat' })).toHaveCount(0)
    await page.getByText('Adopted final sources', { exact: true }).click()
    await page.getByRole('link', { name: `Legacy proposal #${adopted.id}` }).click()
    await expect(page.getByRole('region', { name: 'Legacy final source' }).getByRole('heading', { name: 'Legacy adopted version' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Adopt final' })).toHaveCount(0)

    await page.goto(url('/agent'))
    await page.getByRole('button', { name: 'New session' }).click()
    await expect(page).toHaveURL(/\/agent\/\d+$/)
    const sessionID = page.url().split('/').at(-1)
    const agentSessionPath = url(`/api/agent/sessions/${sessionID}`)
    const send = async (message: string) => {
      await page.getByRole('textbox', { name: 'Message' }).fill(message)
      await page.getByRole('button', { name: 'Send', exact: true }).click()
    }

    await send(scriptedInstruction('Record a shared receipt before cutting over.', {
      steps: [{
        kind: 'stream',
        toolCalls: [
          { name: 'events', arguments: { operation: 'create', params: { content: 'Agent write survives rollback' }, reason: 'Requested record' } },
          { name: 'events', arguments: { operation: 'update', params: { id: frozenEventID, content: 'Confirmed event update survives rollback' }, reason: 'Record the confirmed outcome' } },
        ],
      }, { kind: 'stream', text: 'Recorded shared evidence.' }],
    }))
    await expect(page.getByText('Recorded shared evidence.')).toBeVisible()
    const receipts = page.getByRole('region', { name: 'Write receipts' })
    await expect(receipts.getByText('Agent write survives rollback', { exact: true })).toBeVisible()
    const pending = page.getByRole('region', { name: 'Pending changes' })
    await pending.getByText(`Event #${frozenEventID}`, { exact: true }).click()
    await pending.getByRole('button', { name: `Confirm Event #${frozenEventID}` }).click()
    await expect(pending.getByText('Change receipts', { exact: true })).toBeVisible()
    await send(scriptedInstruction('Draft after recording the receipt.', {
      steps: [{
        kind: 'stream',
        toolCalls: [{
          name: 'reports', arguments: { operation: 'read_writing_inputs', params: { id: reportID, audience: 'personal' } },
        }],
      }],
      writingSteps: [{
        kind: 'stream',
        toolCalls: [{
          name: 'propose_final_report',
          arguments: { receiptId: 1, reportId: reportID, audience: 'personal', content: newFinal, summary: ['Renewed review'] },
        }],
      }, { kind: 'stream', text: 'The final is ready for a renewed review.' }],
    }))
    await expect(page.getByText('The final is ready for a renewed review.')).toBeVisible()
    const reviewPath = `${agentSessionPath}/proposals/1`
    const oldReview = await (await request.get(reviewPath)).json()
    expect(oldReview).toMatchObject({ status: 'pending', baselineContent: oldFinal })
    expect(JSON.parse(await change('status'))).toMatchObject({ agentSourceAdopted: false, sharedWriteReceipts: 1, confirmedChanges: 1 })

    await stop()
    await change('rollback')
    await start(wrRollbackBin)
    expect((await request.get(reviewPath)).status()).toBe(404)
    expect(await (await request.get(url(`/api/events/${frozenEventID}`))).json())
      .toMatchObject({ content: 'Confirmed event update survives rollback' })
    expect((await request.get(`${sources}/legacy/${adopted.id}`)).ok()).toBe(true)
    expect((await request.delete(reportAPI)).status()).toBe(409)
    const rollbackSave = await request.put(`${reportAPI}/final`, {
      data: { variant: 'personal', content: rollbackFinal },
    })
    expect(rollbackSave.ok()).toBe(true)
    expect(await rollbackSave.json()).toMatchObject({ finalRevision: oldReview.finalRevision + 1 })

    await stop()
    expect(JSON.parse(await change('resume'))).toMatchObject({ legacyGeneration: false, invalidatedFinalReviews: 2 })
    expect(JSON.parse(await change('resume'))).not.toHaveProperty('invalidatedFinalReviews')
    await start(wrBin)
    const staleAcceptance = await request.post(`${reviewPath}/accept`, {
      data: {
        expectedFinalRevision: oldReview.finalRevision,
        expectedAnnotationReviewVersion: oldReview.annotationReviewVersion,
      },
    })
    expect(staleAcceptance.status()).toBe(409)
    expect(await staleAcceptance.json()).toMatchObject({ code: 'FINAL_REVISION_CONFLICT' })
    const renewedReview = await (await request.get(reviewPath)).json()
    expect(renewedReview).toMatchObject({ status: 'pending', baselineContent: rollbackFinal, finalRevision: oldReview.finalRevision + 2 })
    await page.reload()
    await expect(page.getByText('Recorded shared evidence.')).toBeVisible()
    await expect(receipts.getByText('Agent write survives rollback', { exact: true })).toBeVisible()
    await pending.getByText('Change receipts', { exact: true }).click()
    await expect(pending.getByText('Confirmed', { exact: true })).toBeVisible()
    await page.getByRole('link', { name: 'Review personal final proposal #1' }).click()
    await page.getByRole('button', { name: 'Adopt final' }).click()
    await expect(page.getByText('Adopted', { exact: true })).toBeVisible()
    expect((await request.delete(agentSessionPath)).status()).toBe(409)
    expect(await (await request.get(sources)).json()).toEqual([
      expect.objectContaining({ kind: 'agent', proposalId: 1 }),
      expect.objectContaining({ kind: 'legacy', proposalId: adopted.id }),
    ])

    await stop()
    await expect(change('rollback')).rejects.toThrow(/already been adopted/)
    await expect(runWr(['serve'], env, wrRollbackBin)).rejects.toThrow(/already been adopted/)
    await start(wrBin)
    expect(await (await request.get(reviewPath)).json()).toMatchObject({ status: 'accepted', content: newFinal })
    expect(await runWr(['db', 'migrate'], env)).toContain('no-op')
  } finally {
    await stop()
    await rm(root, { recursive: true, force: true })
  }
})
