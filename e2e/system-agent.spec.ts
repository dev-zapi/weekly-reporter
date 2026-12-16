import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

test.use({ timezoneId: 'Pacific/Kiritimati' })

test('opens the system Agent, pages through real timeline reads, and continues after reload', async ({ page, request }) => {
  await page.goto('/')
  const { yesterday, sunday, saturday, previousFriday } = await page.evaluate(() => {
    const format = new Intl.DateTimeFormat('sv-SE', { dateStyle: 'short' })
    const local = new Date()
    const dateFromToday = (offset: number) => new Date(local.getFullYear(), local.getMonth(), local.getDate() + offset, 12)
    const weekday = local.getDay()
    const sundayOffset = weekday === 6 ? 1 : -weekday
    return {
      yesterday: format.format(dateFromToday(-1)),
      sunday: format.format(dateFromToday(sundayOffset)),
      saturday: format.format(dateFromToday(sundayOffset - 1)),
      previousFriday: format.format(dateFromToday(sundayOffset - 2)),
    }
  })
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()

  const firstTime = `${yesterday}T01:30:00+14:00`
  const record = async (content: string, eventTime: string) => {
    const response = await request.post('/api/events', { data: { content, eventTime } })
    expect(response.ok()).toBeTruthy()
    return (await response.json() as { id: number }).id
  }
  const olderDay = new Date(Date.parse(firstTime) - 24 * 60 * 60 * 1000)
    .toLocaleDateString('sv-SE', { timeZone: 'Pacific/Kiritimati' })
  const eventIds = await Promise.all([
    record('Yesterday’s newest timeline evidence', firstTime),
    record('Yesterday’s earlier timeline evidence', `${yesterday}T00:30:00+14:00`),
    record('Outside the requested browser day', `${olderDay}T23:45:00+14:00`),
  ])

  try {
    await page.getByRole('link', { name: 'Agent', exact: true }).click({ timeout: 5000 })
    await expect(page.getByRole('heading', { name: 'Agent', exact: true })).toBeVisible()
    await page.getByRole('button', { name: 'New session' }).click()

    const list = (params: Record<string, unknown>) => ({
      name: 'events',
      arguments: { operation: 'list', params },
    })
    await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Show yesterday’s timeline, one event per page.', {
      steps: [
        { kind: 'stream', text: 'I’ll read yesterday’s timeline.', toolCalls: [list({ relativeRange: 'yesterday', limit: 1 })] },
        {
          kind: 'stream',
          requiredToolOutput: ['Yesterday’s newest timeline evidence'],
          toolCalls: [list({ relativeRange: 'yesterday', limit: 1, cursor: { id: eventIds[0], eventTime: Date.parse(firstTime) } })],
        },
        { kind: 'stream', text: 'I found two timeline events.', requiredToolOutput: ['Yesterday’s earlier timeline evidence'] },
        {
          kind: 'stream',
          requiredToolOutput: ['Yesterday’s newest timeline evidence', 'Yesterday’s earlier timeline evidence'],
          toolCalls: [list({ relativeRange: 'this_week' })],
        },
        { kind: 'stream', text: 'I checked this work week.', requiredToolOutput: ['Saturday evidence for the next work week'] },
      ],
    }))
    const stream = page.waitForResponse((response) => response.url().includes('/api/agent/sessions/') && response.request().method() === 'POST')
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    expect((await stream).headers()['content-type']).toContain('application/x-ndjson')
    await expect(page.getByText('I found two timeline events.')).toBeVisible()

    const receipts = page.getByRole('complementary', { name: 'Read receipts' })
    const pages = receipts.getByText('events.list', { exact: true })
    await expect(pages).toHaveCount(2)
    await pages.nth(0).click()
    await pages.nth(1).click()
    await expect(receipts.getByText(yesterday, { exact: false }).first()).toBeVisible()
    await expect(receipts.getByText('Timeline', { exact: true })).toHaveCount(2)
    await expect(receipts.getByText('Yesterday’s newest timeline evidence')).toBeVisible()
    await expect(receipts.getByText('Yesterday’s earlier timeline evidence')).toBeVisible()
    await expect(receipts.getByText('Outside the requested browser day')).toHaveCount(0)

    const sessionURL = page.url()
    await page.reload()
    await expect(page.getByText('I found two timeline events.')).toBeVisible()
    await expect(pages).toHaveCount(2)
    eventIds.push(await record('Saturday evidence for the next work week', `${saturday}T14:00:00+14:00`))
    eventIds.push(await record('Friday evidence from the previous work week', `${previousFriday}T14:00:00+14:00`))
    await page.getByRole('textbox', { name: 'Message' }).fill('Continue by checking this work week.')
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(page.getByText('I checked this work week.')).toBeVisible()
    await expect(pages).toHaveCount(3)
    await pages.nth(2).click()
    await expect(receipts.getByText(sunday, { exact: false }).last()).toBeVisible()
    await expect(receipts.getByText(`${saturday} (Saturday)`, { exact: true })).toBeVisible()
    await expect(receipts.getByText('Saturday evidence for the next work week')).toBeVisible()
    await expect(receipts.getByText('Friday evidence from the previous work week')).toHaveCount(0)
    await page.getByRole('link', { name: 'Timeline', exact: true }).first().click()
    await page.getByRole('link', { name: 'Agent', exact: true }).click({ timeout: 5000 })
    await page.getByRole('link', { name: /Show yesterday’s timeline/ }).click()
    await expect(page).toHaveURL(sessionURL)
    await expect(page.getByText('I checked this work week.')).toBeVisible()
  } finally {
    await request.delete('/api/e2e/fixtures', { data: { eventIds } })
  }
})
