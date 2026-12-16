import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

test('reviews a plan update alongside an appended comment in the Agent workspace', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()
  const created = await request.post('/api/plan-items', {
    data: {
      scope: 'week',
      weekStart: '2026-12-13T00:00:00-05:00',
      weekEnd: '2026-12-18T23:59:59-05:00',
      text: 'Test the December release',
    },
  })
  expect(created.status()).toBe(201)
  const item = await created.json() as { id: number }
  const itemPath = `/api/plan-items/${item.id}`
  const content = 'Staging checks are complete.'

  try {
    await page.goto('/agent')
    await page.getByRole('button', { name: 'New session' }).click()
    await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction(
      `Append "${content}" to plan item #${item.id} and mark it complete.`,
      {
        steps: [
          { kind: 'stream', toolCalls: [
            {
              name: 'plan_comments',
              arguments: { operation: 'add', params: { id: item.id, content }, reason: 'Record the staging checks.' },
            },
            {
              name: 'plans',
              arguments: { operation: 'update', params: { id: item.id, status: 'done' }, reason: 'Complete the plan item.' },
            },
          ] },
          { kind: 'stream', text: 'I added the note and proposed completion.', requiredToolOutput: ['plan_comments.add', 'plans.update'] },
        ],
      },
    ))
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(page.getByText('I added the note and proposed completion.')).toBeVisible()

    await page.reload()
    const writes = page.getByRole('region', { name: 'Write receipts' })
    await expect(writes.getByText(content, { exact: true })).toBeVisible()
    await expect(writes.getByRole('heading', { name: /Plan item comment #\d+/ })).toBeVisible()

    const pending = page.getByRole('region', { name: 'Pending changes' })
    await pending.getByText(`Plan item #${item.id}`, { exact: true }).click()
    await expect(pending.getByText('planned', { exact: true })).toBeVisible()
    await expect(pending.getByText('done', { exact: true })).toBeVisible()
    expect(await (await request.get(itemPath)).json()).toMatchObject({ status: 'planned' })

    await pending.getByRole('button', { name: `Confirm Plan item #${item.id}`, exact: true }).click()
    await pending.getByText('Change receipts', { exact: true }).click()
    await expect(pending.getByText('Confirmed', { exact: true })).toBeVisible()
    await pending.getByText(`Plan item #${item.id}`, { exact: true }).click()
    await expect(pending.getByText(`Updated plan item #${item.id}`, { exact: true })).toBeVisible()
    expect(await (await request.get(itemPath)).json()).toMatchObject({ status: 'done' })

    await writes.getByRole('button', { name: 'Undo', exact: true }).click()
    await expect(writes.getByText('Undone', { exact: true })).toBeVisible()
    expect(await (await request.get(`${itemPath}/comments`)).json()).toMatchObject({ comments: [] })
  } finally {
    await request.delete(itemPath)
  }
})
