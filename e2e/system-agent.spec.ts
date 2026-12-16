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

test('stops from another window and manages the recovered session', async ({ page, context, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()

  await page.goto('/agent')
  await page.getByRole('button', { name: 'New session' }).click()
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Read the timeline and wait.', {
    steps: [
      { kind: 'stream', toolCalls: [{ name: 'events', arguments: { operation: 'list', params: { relativeRange: 'today' } } }] },
      { kind: 'stream', text: 'This progress was already received.', requiredToolOutput: ['events.list'], waitForCancel: true },
    ],
  }))
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.getByText('This progress was already received.')).toBeVisible()
  await expect(page.getByText('events.list', { exact: true })).toBeVisible()

  const secondWindow = await context.newPage()
  await secondWindow.goto(page.url())
  await secondWindow.getByRole('button', { name: 'Stop', exact: true }).click()
  await expect(secondWindow.getByText('Turn stopped.')).toBeVisible()
  await page.reload()
  await expect(page.getByText('This progress was already received.')).toBeVisible()
  await expect(page.getByText('events.list', { exact: true })).toBeVisible()

  await page.getByRole('button', { name: 'Rename session' }).click()
  const rename = page.getByRole('dialog', { name: 'Rename session' })
  await rename.getByRole('textbox', { name: 'Session name' }).fill('Recovered timeline')
  await rename.getByRole('button', { name: 'Save name' }).click()
  await expect(page.getByRole('heading', { name: 'Recovered timeline' })).toBeVisible()

  const sessions = page.getByRole('navigation', { name: 'Agent sessions' })
  await page.getByRole('button', { name: 'Archive session' }).click()
  await expect(page.getByRole('button', { name: 'Restore session' })).toBeVisible()
  await expect(sessions.getByRole('link', { name: 'Recovered timeline' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Archived', exact: true }).click()
  await expect(sessions.getByRole('link', { name: 'Recovered timeline' })).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'Message' })).toHaveCount(0)

  await page.getByRole('button', { name: 'Restore session' }).click()
  await expect(page.getByRole('textbox', { name: 'Message' })).toBeEnabled()
  await page.getByRole('button', { name: 'Active', exact: true }).click()
  await expect(sessions.getByRole('link', { name: 'Recovered timeline' })).toBeVisible()

  await page.getByRole('button', { name: 'Delete session' }).click()
  await page.getByRole('alertdialog', { name: 'Delete session' }).getByRole('button', { name: 'Delete session' }).click()
  await expect(page).toHaveURL(/\/agent$/)
  await expect(sessions.getByRole('link', { name: 'Recovered timeline' })).toHaveCount(0)
})

test('uses verified model settings and records automatic reasoning after a model switch', async ({ page, request }) => {
  const provider = { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted' }
  const configured = await request.put('/api/settings/ai', {
    data: { ...provider, model: 'e2e-verified-effort' },
  })
  expect(configured.ok()).toBeTruthy()

  await page.goto('/agent')
  await page.getByRole('button', { name: 'Settings', exact: true }).click()
  await page.getByRole('tab', { name: 'AI', exact: true }).click()
  await page.getByRole('spinbutton', { name: 'Temperature' }).fill('0')
  await page.getByRole('button', { name: 'Verify level' }).click()
  await page.getByRole('checkbox', { name: 'Enable Medium' }).check()
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Saved ✓' })).toBeVisible()
  await page.getByRole('button', { name: 'Done', exact: true }).click()

  await page.getByRole('button', { name: 'New session' }).click()
  const reasoning = page.getByRole('combobox', { name: 'Reasoning effort' })
  await expect(reasoning.locator('option')).toHaveText(['Automatic', 'Medium'])
  await reasoning.selectOption('medium')
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Start with medium reasoning.', {
    steps: [
      { kind: 'stream', text: 'Medium turn.', parameters: { reasoning_effort: 'medium', temperature: null } },
      { kind: 'stream', text: 'Automatic turn.', parameters: { reasoning_effort: null, temperature: 0 } },
    ],
  }))
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.getByText('Medium turn.')).toBeVisible()
  await expect(page.getByText('Reasoning Medium', { exact: true })).toBeVisible()

  const switched = await request.put('/api/settings/ai', {
    data: { ...provider, model: 'e2e-unverified-effort', temperature: 0 },
  })
  expect(switched.ok()).toBeTruthy()

  await page.getByRole('textbox', { name: 'Message' }).fill('Continue after the model changed.')
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.getByText('Automatic turn.')).toBeVisible()
  await expect(page.getByText('Medium reasoning is unavailable for the current model. This turn used Automatic.')).toBeVisible()
  await expect(page.getByText('Temperature 0', { exact: true })).toBeVisible()
  await expect(reasoning).toHaveCount(0)

  await page.reload()
  await expect(page.getByText('Reasoning Medium', { exact: true })).toBeVisible()
  await expect(page.getByText('Reasoning Automatic', { exact: true })).toBeVisible()
  await expect(page.getByText('Temperature 0', { exact: true })).toBeVisible()
})

test('records a manual event and undoes it from a recovered write receipt', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()

  await page.goto('/agent')
  await page.getByRole('button', { name: 'New session' }).click()
  const content = 'Verified the release rollback #release'
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction(`Record this manual event now. ${content}`, {
    steps: [
      {
        kind: 'stream',
        toolCalls: [{
          name: 'events',
          arguments: { operation: 'create', params: { content }, reason: 'The user asked to record the release rollback.' },
        }],
      },
      { kind: 'stream', requiredToolOutput: ['events.create', content], text: 'The event is on the timeline.' },
    ],
  }))
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  const receipts = page.getByRole('region', { name: 'Write receipts' })
  await expect(receipts.getByText(content, { exact: true })).toBeVisible()
  await expect(page.getByText('The event is on the timeline.')).toBeVisible()

  await page.reload()
  await expect(receipts.getByText(content, { exact: true })).toBeVisible()
  const eventLabel = await receipts.getByText(/Manual event #\d+/).textContent()
  const eventID = eventLabel?.match(/#(\d+)/)?.[1]
  expect(eventID).toBeTruthy()
  expect((await request.get(`/api/events/${eventID}`)).ok()).toBeTruthy()

  await receipts.getByRole('button', { name: 'Undo', exact: true }).click()
  await expect(receipts.getByText('Undone', { exact: true })).toBeVisible()
  expect((await request.get(`/api/events/${eventID}`)).status()).toBe(404)

  await page.reload()
  await expect(receipts.getByText('Undone', { exact: true })).toBeVisible()
  await expect(receipts.getByRole('button', { name: 'Undo', exact: true })).toHaveCount(0)
})

test('reviews a batch of event and tag changes and keeps discard and confirmation receipts', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()
  const created = await Promise.all([
    request.post('/api/events', { data: { content: 'Initial test deployment' } }),
    request.post('/api/events', { data: { content: 'Reviewed rollback #pendingTest' } }),
    request.post('/api/events', { data: { content: 'Keep this event' } }),
  ])
  const [event, tagged, kept] = await Promise.all(created.map(async (response) => {
    expect(response.ok()).toBeTruthy()
    return await response.json() as { id: number }
  }))

  try {
    await page.goto('/agent')
    await page.getByRole('button', { name: 'New session' }).click()
    await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Propose the release edits and the event deletion.', {
      steps: [
        { kind: 'stream', toolCalls: [
          { name: 'events', arguments: { operation: 'update', params: { id: event.id, content: 'Deployment verified' }, reason: 'Update the release outcome.' } },
          { name: 'tags', arguments: { operation: 'rename', params: { from: 'pendingTest', to: 'testedRelease' }, reason: 'Use the release tag.' } },
          { name: 'events', arguments: { operation: 'delete', params: { id: kept.id }, reason: 'Review the candidate for deletion.' } },
        ] },
        { kind: 'stream', text: 'The changes are ready for review.', requiredToolOutput: ['events.update', 'tags.rename', 'events.delete'] },
      ],
    }))
    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(page.getByText('The changes are ready for review.')).toBeVisible()

    const pending = page.getByRole('region', { name: 'Pending changes' })
    await expect(pending).toBeVisible()
    await pending.getByText(`Event #${event.id}`, { exact: true }).click()
    await expect(pending.getByText('Initial test deployment', { exact: true })).toBeVisible()
    await expect(pending.getByText('Deployment verified', { exact: true })).toBeVisible()
    const before = await request.get(`/api/events/${event.id}`)
    expect(await before.json()).toMatchObject({ content: 'Initial test deployment' })

    await page.reload()
    await pending.getByText(`Event #${event.id}`, { exact: true }).click()
    await pending.getByText('#pendingTest → #testedRelease', { exact: true }).click()
    await pending.getByText(`Event #${kept.id}`, { exact: true }).click()
    await pending.getByRole('button', { name: `Discard Event #${kept.id}`, exact: true }).click()
    await pending.getByRole('checkbox', { name: `Select Event #${event.id}`, exact: true }).check()
    await pending.getByRole('checkbox', { name: 'Select #pendingTest → #testedRelease', exact: true }).check()
    await pending.getByRole('button', { name: 'Confirm selected (2)', exact: true }).click()

    const receipts = page.getByText('Change receipts', { exact: true })
    await receipts.click()
    await expect(page.getByRole('region', { name: 'Pending changes' }).getByText('Confirmed', { exact: true })).toHaveCount(2)
    await expect(pending.getByText('Discarded', { exact: true })).toBeVisible()

    const eventAfter = await request.get(`/api/events/${event.id}`)
    const tagAfter = await request.get(`/api/events/${tagged.id}`)
    const keptAfter = await request.get(`/api/events/${kept.id}`)
    expect(await eventAfter.json()).toMatchObject({ content: 'Deployment verified' })
    expect(await tagAfter.json()).toMatchObject({ tags: ['testedRelease'] })
    expect(await keptAfter.json()).toMatchObject({ content: 'Keep this event' })
  } finally {
    await request.delete('/api/e2e/fixtures', { data: { eventIds: [event.id, tagged.id, kept.id] } })
  }
})

test('a read-only turn sends attempted appends to review and can discard them together', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()
  await page.goto('/agent')
  await page.getByRole('button', { name: 'New session' }).click()

  const contents = ['Unrequested first timeline entry', 'Unrequested second timeline entry']
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction('Show yesterday’s timeline.', {
    steps: [{
      kind: 'stream',
      toolCalls: contents.map((content) => ({
        name: 'events',
        arguments: { operation: 'create', params: { content }, reason: 'The user asked me to record this.' },
      })),
    }, {
      kind: 'stream',
      requiredToolOutput: ['"status":"pending"'],
      text: 'These changes need review.',
    }],
  }))
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.getByText('These changes need review.')).toBeVisible()
  const pending = page.getByRole('region', { name: 'Pending changes' })
  const cards = pending.getByText('New manual event', { exact: true })
  await expect(cards).toHaveCount(2)
  await cards.first().click()
  await cards.last().click()
  const changes = pending.getByRole('checkbox', { name: 'Select New manual event' })
  await expect(changes).toHaveCount(2)
  await expect(page.getByRole('region', { name: 'Write receipts' })).toHaveCount(0)
  await changes.first().check()
  await changes.last().check()
  await pending.getByRole('button', { name: 'Discard selected (2)' }).click()
  await expect(changes).toHaveCount(0)
  await pending.getByText('Change receipts').click()
  await expect(pending.getByText('Discarded', { exact: true })).toHaveCount(2)
})
