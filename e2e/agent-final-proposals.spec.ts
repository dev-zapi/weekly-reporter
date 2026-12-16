import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

test('reviews and adopts a leadership final from the same Agent session after a baseline conflict', async ({ page, request }) => {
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
  expect((await request.post('/api/events', {
    data: { content: 'Fresh evidence outside the frozen draft', eventTime: '2026-12-09T13:00:00Z' },
  })).ok()).toBeTruthy()

  await page.goto('/agent')
  await page.getByRole('button', { name: 'New session' }).click()
  await expect(page).toHaveURL(/\/agent\/\d+$/)
  const sessionURL = page.url()
  const candidate = '# Leadership delivery\n\nApproved frozen release.'
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Draft a leadership final for Release recap.', {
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
      forbiddenRequestText: ['Private planning note', 'Fresh evidence outside the frozen draft'],
      toolCalls: [{ name: 'propose_final_report', arguments: { receiptId: 1, reportId: report.id, audience: 'leadership', content: candidate, summary: ['Lead with the approved release'] } }],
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
  await review.getByRole('tab', { name: 'Difference' }).click()
  await expect(review.locator('[data-diff-type="add"]').filter({ hasText: 'Approved frozen release.' })).toBeVisible()

  expect((await request.put(reportPath, { data: { variant: 'leadership', content: 'Someone edited the final', expectedFinalRevision: 0 } })).ok()).toBeTruthy()
  await review.getByRole('button', { name: 'Adopt final' }).click()
  await expect(review.getByRole('alert')).toContainText('The final changed.')
  await expect(review.locator('[data-diff-type="remove"]').filter({ hasText: 'Someone edited the final' })).toBeVisible()

  await review.getByRole('button', { name: 'Adopt final' }).click()
  await expect(review.getByText('Adopted', { exact: true })).toBeVisible()
  const bundle = await (await request.get(`/api/reports/${report.id}`)).json()
  expect(bundle.variants).toEqual(expect.arrayContaining([
    expect.objectContaining({ variant: 'leadership', finalContent: candidate, finalRevision: 2, agentProposalId: 1 }),
    expect.objectContaining({ variant: 'personal', finalContent: 'Private planning note', finalRevision: 1 }),
  ]))

  await review.getByRole('link', { name: 'Return to Agent session' }).click()
  await expect(page).toHaveURL(sessionURL)
  await expect(page.getByRole('link', { name: 'Review leadership final proposal #1' })).toBeVisible()
})
