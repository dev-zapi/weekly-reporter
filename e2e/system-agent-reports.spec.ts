import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

test('opens writing material and confirms source regeneration in the Agent workspace', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()
  const report = await request.post('/api/reports', {
    data: {
      title: 'December outcomes',
      weekStart: '2026-12-13T00:00:00Z',
      weekEnd: '2026-12-18T23:59:59Z',
    },
  })
  expect(report.status()).toBe(201)
  const { report: { id } } = await report.json() as { report: { id: number } }
  const reportPath = `/api/reports/${id}`
  const target = `Report #${id} · December outcomes`

  try {
    const final = await request.put(`${reportPath}/final`, {
      data: { variant: 'leadership', content: 'Externally published release outcomes.' },
    })
    expect(final.ok()).toBeTruthy()

    await page.goto('/agent')
    await page.getByRole('button', { name: 'New session' }).click()
    await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction(
      `Find report #${id} in leadership history, show the writing inputs, and refresh its source drafts.`,
      {
        steps: [
          { kind: 'stream', toolCalls: [
            {
              name: 'query_report_content',
              arguments: { audience: 'leadership', reportId: id },
            },
            {
              name: 'reports',
              arguments: { operation: 'read_writing_inputs', params: { id, audience: 'leadership', templateId: 'official-general' } },
            },
            {
              name: 'reports',
              arguments: { operation: 'regenerate_source', params: { id }, reason: 'Refresh the source drafts.' },
            },
          ] },
        ],
        writingSteps: [{
          kind: 'stream',
          text: 'I checked the leadership writing inputs.',
          requiredRequestText: ['"audience":"leadership"', '"emptySourceDraft":true'],
          forbiddenRequestText: ['Externally published release outcomes.', 'reports.regenerate_source'],
        }],
      },
    ))
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(page.getByText('I checked the leadership writing inputs.')).toBeVisible()

    await page.reload()
    await page.getByText('query_report_content', { exact: true }).click()
    await expect(page.getByText(/Externally published release outcomes\./)).toBeVisible()
    await page.getByText('reports.read_writing_inputs', { exact: true }).click()
    await expect(page.getByText(/"template": \{/)).toContainText('"emptySourceDraft": true')
    await expect(page.getByText(/"template": \{/)).toContainText('"official-general"')

    const pending = page.getByRole('region', { name: 'Pending changes' })
    await pending.getByText(target, { exact: true }).click()
    await expect(pending.getByText('stale', { exact: true })).toBeVisible()
    const before = await (await request.get(reportPath)).json()
    expect(before.variants).toEqual(expect.arrayContaining([expect.objectContaining({
      variant: 'leadership', sourceRevision: 1, finalStatus: 'current',
    })]))

    await pending.getByRole('button', { name: `Confirm ${target}`, exact: true }).click()
    await expect.poll(async () => (await (await request.get(reportPath)).json()).variants).toEqual(
      expect.arrayContaining([expect.objectContaining({ variant: 'leadership', sourceRevision: 2, finalStatus: 'stale' })]),
    )
  } finally {
    await request.delete(reportPath)
  }
})
