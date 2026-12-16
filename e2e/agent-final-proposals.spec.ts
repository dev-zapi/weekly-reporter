import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

test('reviews old and candidate anchors, then adopts a leadership final and its annotation handling after a baseline conflict', async ({ page, request }) => {
  const configured = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(configured.ok()).toBeTruthy()
  const event = await request.post('/api/events', {
    data: { content: 'Approved frozen release', eventTime: '2026-12-09T12:00:00Z' },
  })
  expect(event.ok()).toBeTruthy()
  const created = await request.post('/api/reports', {
    data: { title: 'Release recap', weekStart: '2026-12-06T00:00:00Z', weekEnd: '2026-12-11T23:59:59Z' },
  })
  expect(created.status()).toBe(201)
  const { report } = await created.json() as { report: { id: number } }
  const reportPath = `/api/reports/${report.id}/final`
  expect((await request.put(reportPath, { data: { variant: 'personal', content: 'Private planning note' } })).ok()).toBeTruthy()
  expect((await request.put(reportPath, { data: { variant: 'leadership', content: '# Original delivery\n\nPrior release.' } })).ok()).toBeTruthy()
  const annotationPath = `/api/reports/${report.id}/variants/leadership/annotations`
  const annotationResponse = await request.post(annotationPath, {
    data: { body: 'Update the release language', anchor: { exact: 'Prior release.' } },
  })
  expect(annotationResponse.status()).toBe(201)
  const annotation = await annotationResponse.json() as { id: number; revision: number }
  expect((await request.post(`/api/reports/${report.id}/variants/personal/annotations`, {
    data: { body: 'Private annotation', anchor: { blockIndex: 0 } },
  })).status()).toBe(201)
  expect((await request.post('/api/events', {
    data: { content: 'Fresh evidence outside the frozen draft', eventTime: '2026-12-09T13:00:00Z' },
  })).ok()).toBeTruthy()

  await page.goto('/agent')
  await page.getByRole('button', { name: 'New session' }).click()
  await expect(page).toHaveURL(/\/agent\/\d+$/)
  const sessionURL = page.url()
  const candidate = '# Leadership delivery\n\nApproved frozen release.'
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Use Weekly report writing to draft the leadership final and address annotation A1.', {
    steps: [{
      kind: 'stream',
      toolCalls: [
        { name: 'events', arguments: { operation: 'list', params: { date: '2026-12-09T00:00:00Z' } } },
        { name: 'query_report_content', arguments: { reportId: report.id, audience: 'personal' } },
        { name: 'reports', arguments: { operation: 'read_writing_inputs', params: { id: report.id, audience: 'leadership' } } },
      ],
    }],
    writingSteps: [{
      kind: 'stream',
      requiredRequestText: ['Approved frozen release', '"audience":"leadership"'],
      forbiddenRequestText: ['Private planning note', 'Fresh evidence outside the frozen draft', 'Private annotation'],
      toolCalls: [
        { name: 'report_annotations', arguments: { operation: 'get', params: { reportId: report.id, audience: 'personal', number: 'A1' } } },
        { name: 'report_annotations', arguments: { operation: 'get', params: { reportId: report.id, audience: 'leadership', number: 'A1' } } },
      ],
    }, {
      kind: 'failure', status: 400, message: 'Writing connection interrupted after reading the annotation.',
    }],
  }))
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  const sessionPath = new URL(sessionURL).pathname
  await expect.poll(async () => {
    const history = await request.get(`/api/agent/sessions/${sessionPath.split('/').at(-1)}`)
    expect(history.ok()).toBe(true)
    return (await history.json()).turns[0]?.status
  }).toBe('failed')

  await page.reload()
  await page.getByLabel('Skill', { exact: true }).selectOption({ label: 'Continue Weekly report writing from turn 1' })
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Continue writing.', {
    steps: [{
      kind: 'stream',
      toolCalls: [{ name: 'reports', arguments: { operation: 'read_writing_inputs', params: { id: report.id, audience: 'leadership' } } }],
    }],
    writingSteps: [{
      kind: 'stream',
      requiredRequestText: ['Requested annotation read:', 'Update the release language', '"receiptId":1'],
      forbiddenRequestText: ['Private planning note', 'Fresh evidence outside the frozen draft', 'Private annotation'],
      toolCalls: [{
        name: 'propose_final_report',
        arguments: {
          receiptId: 1, reportId: report.id, audience: 'leadership', content: candidate, summary: ['Lead with the approved release'],
          annotationHandling: [{
            annotationId: annotation.id, expectedRevision: annotation.revision, action: 'resolve_and_reanchor',
            anchor: { exact: 'Approved frozen release.' }, reply: 'Updated to match the source draft.',
          }],
        },
      }],
    }, {
      kind: 'stream',
      requiredToolOutput: ['"status":"pending"'],
      text: 'The leadership final is ready for review.',
    }],
  }))
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.getByText('The leadership final is ready for review.')).toBeVisible()

  await page.getByRole('link', { name: 'Review leadership final proposal #1' }).click()
  const review = page.getByRole('region', { name: 'Agent final proposal' })
  await expect(review.getByRole('heading', { name: 'Leadership delivery' })).toBeVisible()
  const ledger = review.getByRole('region', { name: 'Proposal annotation review' })
  await expect(ledger.getByText('Proposed action · Resolve and re-anchor')).toBeVisible()
  await ledger.getByRole('button', { name: 'View previous anchor' }).click()
  await expect(review.getByRole('tab', { name: 'Previous final' })).toHaveAttribute('aria-selected', 'true')
  await expect(review.locator('[data-proposal-anchor="selected"]')).toHaveText('Prior release.')
  await ledger.getByRole('button', { name: 'View candidate anchor' }).click()
  await expect(review.getByRole('tab', { name: 'Rendered preview' })).toHaveAttribute('aria-selected', 'true')
  await expect(review.locator('[data-proposal-anchor="selected"]')).toHaveText('Approved frozen release.')
  await review.getByRole('tab', { name: 'Difference' }).click()
  await expect(review.locator('[data-diff-type="add"]').filter({ hasText: 'Approved frozen release.' })).toBeVisible()

  expect((await request.put(reportPath, { data: { variant: 'leadership', content: 'Someone edited the final', expectedFinalRevision: 1 } })).ok()).toBeTruthy()
  await review.getByRole('button', { name: 'Adopt final' }).click()
  await expect(review.getByRole('alert')).toContainText('The final changed.')
  await expect(review.locator('[data-diff-type="remove"]').filter({ hasText: 'Someone edited the final' })).toBeVisible()

  await review.getByRole('button', { name: 'Adopt final' }).click()
  await expect(review.getByText('Adopted', { exact: true })).toBeVisible()
  const bundle = await (await request.get(`/api/reports/${report.id}`)).json()
  expect(bundle.variants).toEqual(expect.arrayContaining([
    expect.objectContaining({ variant: 'leadership', finalContent: candidate, finalRevision: 3, agentProposalId: 1 }),
    expect.objectContaining({ variant: 'personal', finalContent: 'Private planning note', finalRevision: 1 }),
  ]))

  await expect(ledger.getByText('Applied action · Resolve and re-anchor')).toBeVisible()
  const thread = await (await request.get(`${annotationPath}/A1`)).json()
  expect(thread).toMatchObject({
    status: 'resolved',
    revision: 2,
    anchor: { selector: { exact: 'Approved frozen release.' } },
    replies: expect.arrayContaining([
      expect.objectContaining({ kind: 'reply', body: 'Updated to match the source draft.', author: { kind: 'system-agent', sessionId: 1, turnId: 2 } }),
    ]),
  })

  await review.getByRole('link', { name: 'Return to Agent session' }).click()
  await expect(page).toHaveURL(sessionURL)
  await expect(page.getByRole('link', { name: 'Review leadership final proposal #1' })).toBeVisible()
  await page.setViewportSize({ width: 1500, height: 900 })
  await page.goto(`/reports/${report.id}?audience=leadership&annotation=A1`)
  const replySource = page.getByRole('list', { name: 'Replies to A1' }).getByRole('link', { name: 'Session #1 · Turn #2' }).last()
  await expect(replySource).toHaveAttribute('href', sessionPath)
})
