import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction, type ScriptedScenario } from './scripted-ai'

test('resumes timeline and plan review, then adopts a scoped leadership final in the same session', async ({ page, request }) => {
  expect((await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })).ok()).toBeTruthy()
  const eventTime = '2026-12-09T12:00:00Z'
  const frozenEvidence = 'Approved frozen release'
  expect((await request.post('/api/events', { data: { content: frozenEvidence, eventTime } })).status()).toBe(201)
  const newReport = await request.post('/api/reports', {
    data: { title: 'Release recap', weekStart: '2026-12-06T00:00:00Z', weekEnd: '2026-12-11T23:59:59Z' },
  })
  expect(newReport.status()).toBe(201)
  const { report: { id: reportId } } = await newReport.json() as { report: { id: number } }
  const reportPath = `/api/reports/${reportId}`
  expect((await request.put(`${reportPath}/final`, {
    data: { variant: 'leadership', content: '# Release recap\n\nPrior release.' },
  })).ok()).toBeTruthy()
  const personalFinal = 'Private planning note from personal final'
  expect((await request.put(`${reportPath}/final`, {
    data: { variant: 'personal', content: personalFinal },
  })).ok()).toBeTruthy()
  const annotationPath = `${reportPath}/variants/leadership/annotations`
  const newAnnotation = await request.post(annotationPath, {
    data: { body: 'Lead with the approved release', anchor: { exact: 'Prior release.' } },
  })
  expect(newAnnotation.status()).toBe(201)
  const annotation = await newAnnotation.json() as { id: number; revision: number }

  const newItem = await request.post('/api/plan-items', {
    data: {
      scope: 'week', weekStart: '2026-12-06T00:00:00Z', weekEnd: '2026-12-11T23:59:59Z', text: 'Ship the release',
    },
  })
  expect(newItem.status()).toBe(201)
  const { id: itemId } = await newItem.json() as { id: number }
  const itemPath = `/api/plan-items/${itemId}`
  const privateComment = 'Plan-only discussion about next sprint'
  expect((await request.post(`${itemPath}/comments`, { data: { content: privateComment } })).status()).toBe(201)

  const sourceResult = await request.post('/api/collect/sources', {
    data: {
      type: 'git-remote-github', name: 'Release repository', projectScope: 'work',
      config: { owner: 'acme', repo: 'release', token: 'fixture-token', authorEmails: ['author@example.test'], branches: ['main'] },
    },
  })
  expect(sourceResult.status()).toBe(201)
  const source = await sourceResult.json() as { id: number }

  await page.goto('/agent')
  await page.getByRole('button', { name: 'New session' }).click()
  await expect(page).toHaveURL(/\/agent\/\d+$/)
  const sessionURL = page.url()
  const picker = page.getByLabel('Skill', { exact: true })
  const composer = page.getByRole('textbox', { name: 'Message' })
  const conversation = page.getByRole('region', { name: 'Conversation' })
  const pending = page.getByRole('region', { name: 'Pending changes' })
  const send = async (message: string, scenario: ScriptedScenario, reply: string) => {
    await composer.fill(scriptedInstruction(message, scenario))
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(conversation.getByText(reply, { exact: true })).toBeVisible()
    await expect(composer).toBeEnabled()
  }

  await picker.selectOption('timeline-plan-review')
  await send('Review the December 9 timeline against the weekly plan, and check whether a sync would help.', {
    steps: [{
      kind: 'stream',
      requiredRequestText: ['Active built-in skill: Timeline and plan review'],
      toolCalls: [{ name: 'collect_sources', arguments: { operation: 'get', params: { id: source.id } } }],
    }, {
      kind: 'stream',
      requiredToolOutput: ['Release repository'],
      toolCalls: [{
        name: 'collect_sources', arguments: {
          operation: 'sync', reason: 'Refresh the release repository.', params: { sources: [{ sourceId: source.id, branches: ['main'] }] },
        },
      }],
    }, {
      kind: 'stream', requiredToolOutput: ['collect_sources.sync'], text: 'The release repository sync is ready for your approval.',
    }],
  }, 'The release repository sync is ready for your approval.')
  await pending.getByText('Collection source sync', { exact: true }).click()
  await pending.getByRole('button', { name: 'Discard Collection source sync' }).click()
  await expect(pending.getByText('Change receipts', { exact: true })).toBeVisible()

  const selected = conversation.getByText('Timeline and plan review · Selected for this turn', { exact: true })
  await selected.click()
  const firstVersion = await selected.locator('..').locator('code').innerText()
  expect(firstVersion).toMatch(/^sha256:[a-f0-9]{64}$/)
  await page.reload()
  await picker.selectOption({ label: 'Continue Timeline and plan review from turn 1' })
  const append = {
    name: 'events', arguments: {
      operation: 'create', params: { content: `Recorded after the source draft %${itemId}`, eventTime },
      reason: 'Record the fulfillment evidence supplied by the user.',
    },
  }
  const status = {
    name: 'plans', arguments: { operation: 'update', params: { id: itemId, status: 'done' }, reason: 'Mark the release complete.' },
  }
  await send(`Continue using the saved timeline. Record "${append.arguments.params.content}" at ${eventTime}, then mark plan item #${itemId} done.`, {
    steps: [{
      kind: 'stream',
      requiredRequestText: ['Saved continuation receipts from the server', '"status":"discarded"', firstVersion],
      toolCalls: [{ name: 'events', arguments: { operation: 'list', params: { date: eventTime } } }],
    }, {
      kind: 'stream', requiredToolOutput: [frozenEvidence],
      toolCalls: [{ name: 'plans', arguments: { operation: 'list', params: { scope: 'week', date: eventTime } } }],
    }, {
      kind: 'stream', requiredToolOutput: ['Ship the release'],
      toolCalls: [
        { name: 'plans', arguments: { operation: 'fulfillment', params: { id: itemId } } },
        { name: 'plan_comments', arguments: { operation: 'list', params: { id: itemId } } },
      ],
    }, {
      kind: 'stream', requiredToolOutput: ['plans.fulfillment', privateComment], toolCalls: [append, status],
    }, {
      kind: 'stream', requiredToolOutput: ['events.create', 'plans.update'],
      text: 'I recorded the fulfillment evidence. The status change needs confirmation.',
    }],
  }, 'I recorded the fulfillment evidence. The status change needs confirmation.')
  const resumed = conversation.getByText('Timeline and plan review · Resumed', { exact: true })
  await resumed.click()
  await expect(resumed.locator('..').locator('code')).toHaveText(firstVersion)
  expect(await (await request.get(itemPath)).json()).toMatchObject({ status: 'planned' })
  await pending.getByText(`Plan item #${itemId}`, { exact: true }).click()
  await pending.getByRole('button', { name: `Confirm Plan item #${itemId}`, exact: true }).click()
  await expect.poll(async () => (await (await request.get(itemPath)).json()).status).toBe('done')

  await page.reload()
  await picker.selectOption({ label: 'Continue Timeline and plan review from turn 1' })
  await send('Resume the review and summarize the completed work.', {
    steps: [{
      kind: 'stream', requiredRequestText: ['"status":"confirmed"', firstVersion], toolCalls: [append, status],
    }, {
      kind: 'stream', requiredToolOutput: ['events.create', '"operation":"plans.update"', '"status":"confirmed"'],
      text: 'The fulfillment evidence and status are saved.',
    }],
  }, 'The fulfillment evidence and status are saved.')
  await expect(page.getByRole('region', { name: 'Write receipts' }).getByText(append.arguments.params.content, { exact: true })).toHaveCount(1)
  const fulfillment = await (await request.get(`${itemPath}/fulfillment`)).json()
  expect(fulfillment.events).toHaveLength(1)

  const candidate = '# Release recap\n\nApproved frozen release.'
  await send(`Write the leadership final for report #${reportId} and address annotation A1.`, {
    steps: [{
      kind: 'stream',
      toolCalls: [{ name: 'skills', arguments: { operation: 'list', params: {} } }],
    }, {
      kind: 'stream', requiredToolOutput: ['weekly-report-writing', 'timeline-plan-review'],
      toolCalls: [{ name: 'skills', arguments: { operation: 'load', params: { id: 'weekly-report-writing' } } }],
    }, {
      kind: 'stream',
      requiredRequestText: ['Active built-in skill: Weekly report writing'],
      requiredToolOutput: ['skills.load'],
      toolCalls: [
        { name: 'query_report_content', arguments: { reportId, audience: 'personal' } },
        { name: 'reports', arguments: { operation: 'read_writing_inputs', params: { id: reportId, audience: 'leadership' } } },
      ],
    }],
    writingSteps: [{
      kind: 'stream',
      requiredRequestText: [frozenEvidence, '"audience":"leadership"', 'Active built-in skill: Weekly report writing'],
      forbiddenRequestText: [privateComment, personalFinal, append.arguments.params.content],
      toolCalls: [{ name: 'report_annotations', arguments: { operation: 'get', params: { reportId, audience: 'leadership', number: 'A1' } } }],
    }, {
      kind: 'stream', requiredToolOutput: ['Lead with the approved release'],
      toolCalls: [{
        name: 'propose_final_report',
        arguments: {
          receiptId: '$writingReceiptId', reportId, audience: 'leadership', content: candidate, summary: ['Lead with the approved release'],
          annotationHandling: [{
            annotationId: annotation.id, expectedRevision: annotation.revision, action: 'resolve',
            reply: 'Updated to match the source draft.',
          }],
        },
      }],
    }, {
      kind: 'stream', requiredToolOutput: ['"status":"pending"'], text: 'The leadership final is ready for review.',
    }],
  }, 'The leadership final is ready for review.')

  await expect(conversation.getByText('Weekly report writing · Loaded by the Agent', { exact: true })).toBeVisible()
  await page.getByRole('link', { name: /^Review leadership final proposal #\d+$/ }).click()
  const review = page.getByRole('region', { name: 'Agent final proposal' })
  await expect(review.getByText(frozenEvidence + '.', { exact: true })).toBeVisible()
  await expect(review.getByText('Proposed action · Resolve', { exact: true })).toBeVisible()
  await review.getByRole('button', { name: 'Adopt final' }).click()
  await expect(review.getByText('Adopted', { exact: true })).toBeVisible()
  expect(await (await request.get(`${annotationPath}/A1`)).json()).toMatchObject({ status: 'resolved', revision: 2 })
  expect((await (await request.get(reportPath)).json()).variants).toEqual(expect.arrayContaining([
    expect.objectContaining({ variant: 'leadership', finalContent: candidate }),
    expect.objectContaining({ variant: 'personal', finalContent: personalFinal }),
  ]))
  await review.getByRole('link', { name: 'Return to Agent session' }).click()
  await expect(page).toHaveURL(sessionURL)
})
