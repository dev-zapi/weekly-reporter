import { expect, test } from './app-fixture'
import { SCRIPTED_AI_URL, scriptedInstruction } from './scripted-ai'

const requestText = '帮我补一下昨天'

const timelineRead = { name: 'events', arguments: { operation: 'list', params: { relativeRange: 'yesterday' } } }

test('carries the timeline Dock session and unsent draft into the workspace and back on a narrow screen', async ({ page, request }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()

  await page.goto('/')
  await page.getByRole('button', { name: 'Open Agent Dock' }).click()
  const dock = page.getByRole('complementary', { name: 'Agent Dock' })
  const message = dock.getByRole('textbox', { name: 'Message' })
  await expect(message).toBeFocused()
  await message.fill(scriptedInstruction(requestText, {
    steps: [
      { kind: 'stream', toolCalls: [timelineRead], requiredRequestText: ['"page":"timeline"'] },
      { kind: 'stream', requiredToolOutput: ['events.list'], text: 'I checked yesterday’s timeline.' },
      { kind: 'stream', toolCalls: [timelineRead], requiredToolOutput: ['events.list'], forbiddenRequestText: ['Current page hints'] },
      { kind: 'stream', requiredToolOutput: ['events.list'], text: 'I checked the same timeline task again.' },
      { kind: 'stream', requiredRequestText: ['"page":"timeline"'], text: 'This reply is still running.', waitForCancel: true },
    ],
  }))
  const stream = page.waitForResponse((response) => response.url().endsWith('/turns') && response.request().method() === 'POST')
  await dock.getByRole('button', { name: 'Send', exact: true }).click()
  const firstResponse = await stream
  expect(firstResponse.request().postDataJSON().pageContext).toEqual({ page: 'timeline' })
  await expect(dock.getByText('I checked yesterday’s timeline.')).toBeVisible()
  await expect(message).toBeEnabled()
  await message.fill(requestText)

  await dock.getByRole('link', { name: 'Open Agent workspace' }).click()
  const sessionURL = page.url()
  expect(sessionURL).toMatch(/\/agent\/\d+$/)
  expect(firstResponse.url().replace('/api', '').replace('/sessions', '').replace('/turns', '')).toBe(sessionURL)
  await expect(dock).toHaveCount(0)
  await expect(page.getByRole('textbox', { name: 'Message' })).toHaveValue(requestText)
  await expect(page.getByText('I checked yesterday’s timeline.')).toBeVisible()
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.getByText('I checked the same timeline task again.')).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'Message' })).toBeEnabled()
  await page.getByRole('textbox', { name: 'Message' }).fill('Draft for the return trip')

  await page.getByRole('link', { name: 'Back to Timeline' }).click()
  await expect(page).toHaveURL('/')
  await expect(message).toHaveValue('Draft for the return trip')
  await expect(dock.getByText('I checked the same timeline task again.')).toBeVisible()
  const workspaceLink = dock.getByRole('link', { name: 'Open Agent workspace' })
  await expect(workspaceLink).toHaveAttribute('href', new URL(sessionURL).pathname)
  await dock.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(dock.getByText('This reply is still running.')).toBeVisible()
  await workspaceLink.click()
  await expect(page).toHaveURL(sessionURL)
  await page.getByRole('button', { name: 'Stop', exact: true }).click()
  await expect(page.getByText('Turn stopped.')).toBeVisible()
  await expect(page.getByText('This reply is still running.')).toBeVisible()
})

test('uses the selected plan and report audience in one session and follows an explicit timeline request', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()
  const sessionsBefore = (await (await request.get('/api/agent/sessions')).json()).sessions
  const startDate = '2026-12-13'
  const endDate = '2026-12-18'
  const weekStart = `${startDate}T00:00:00Z`
  const weekEnd = `${endDate}T23:59:59Z`
  const planText = 'Verify December release follow-through'
  const reportTitle = 'December release checks'
  const createdPlan = await request.post('/api/plan-items', { data: { scope: 'week', weekStart, weekEnd, text: planText } })
  const createdReport = await request.post('/api/reports', { data: { title: reportTitle, weekStart, weekEnd } })
  expect(createdPlan.status()).toBe(201)
  expect(createdReport.status()).toBe(201)
  const { id: itemId } = await createdPlan.json() as { id: number }
  const { report: { id: reportId } } = await createdReport.json() as { report: { id: number } }

  try {
    const plansPath = `/plans?scope=week&start=${startDate}&item=${itemId}`
    await page.goto(plansPath)
    await expect(page.getByRole('complementary', { name: 'Plan inspector' }).getByText(`Selected item: ${planText}`, { exact: true })).toBeVisible()
    await page.getByRole('button', { name: 'Open Agent Dock' }).click()
    const dock = page.getByRole('complementary', { name: 'Agent Dock' })
    const message = dock.getByRole('textbox', { name: 'Message' })
    const draft = scriptedInstruction(requestText, {
      steps: [
        {
          kind: 'stream', requiredRequestText: ['"page":"plans"', `"itemId":${itemId}`, `"startDate":"${startDate}"`],
          toolCalls: [{ name: 'plans', arguments: { operation: 'get', params: { id: itemId } } }],
        },
        { kind: 'stream', requiredToolOutput: [planText], text: 'I checked the selected plan item.' },
        {
          kind: 'stream', requiredRequestText: ['"page":"reports"', `"reportId":${reportId}`, '"audience":"personal"'],
          forbiddenRequestText: ['"page":"plans"'],
          toolCalls: [{ name: 'reports', arguments: { operation: 'get', params: { id: reportId, audience: 'personal' } } }],
        },
        { kind: 'stream', requiredToolOutput: ['reports.get', reportTitle], text: 'I checked the personal report.' },
        {
          kind: 'stream', requiredRequestText: ['"page":"reports"', 'explicit target in the current user message takes precedence'],
          toolCalls: [timelineRead],
        },
        { kind: 'stream', requiredToolOutput: ['events.list'], text: 'I checked the timeline you specified.' },
      ],
    })
    await message.fill(draft)
    await dock.getByRole('link', { name: 'Open Agent workspace' }).click()
    await expect(page).toHaveURL('/agent')
    await expect(page.getByRole('textbox', { name: 'Message' })).toHaveValue(draft)
    expect((await (await request.get('/api/agent/sessions')).json()).sessions).toEqual(sessionsBefore)
    await page.getByRole('link', { name: 'Back to Plans' }).click()
    await expect(page).toHaveURL(plansPath)
    await expect(message).toHaveValue(draft)
    await dock.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(dock.getByText('I checked the selected plan item.')).toBeVisible()
    await expect(message).toBeEnabled()
    const sessionHref = await dock.getByRole('link', { name: 'Open Agent workspace' }).getAttribute('href')
    expect(sessionHref).toMatch(/^\/agent\/\d+$/)

    await dock.getByRole('button', { name: 'Close Agent Dock' }).click()
    await page.getByRole('navigation', { name: 'Primary' }).getByRole('link', { name: 'Reports' }).click()
    await page.getByRole('list', { name: 'Reports' }).getByRole('button', { name: new RegExp(reportTitle) }).click()
    const reportPreview = page.getByRole('complementary', { name: 'Selected report preview' })
    await reportPreview.getByRole('link', { name: 'Open full review' }).click()
    await page.getByRole('group', { name: 'Report audience' }).getByRole('button', { name: /Personal/ }).click()
    await page.getByRole('button', { name: 'Open Agent Dock' }).click()
    await expect(dock.getByRole('link', { name: 'Open Agent workspace' })).toHaveAttribute('href', sessionHref!)
    await message.fill(requestText)
    await dock.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(dock.getByText('I checked the personal report.')).toBeVisible()
    await expect(message).toBeEnabled()
    await message.fill(`${requestText}，先核对时间线。`)
    await dock.getByRole('button', { name: 'Send', exact: true }).click()
    await expect(dock.getByText('I checked the timeline you specified.')).toBeVisible()
    await expect(message).toBeEnabled()

    const history = await (await request.get(sessionHref!.replace('/agent', '/api/agent/sessions'))).json()
    const reportContext = { page: 'reports', reportId, audience: 'personal', startDate, endDate }
    expect(history.turns.map((turn: { pageContext?: unknown }) => turn.pageContext)).toEqual([
      { page: 'plans', scope: 'week', itemId, startDate, endDate },
      reportContext,
      reportContext,
    ])
    await dock.getByRole('link', { name: 'Open Agent workspace' }).click()
    await expect(page).toHaveURL(sessionHref!)
    const reads = page.getByRole('complementary', { name: 'Read receipts' })
    for (const operation of ['plans.get', 'reports.get', 'events.list']) {
      await expect(reads.getByText(operation, { exact: true })).toBeVisible()
    }
    await page.getByRole('link', { name: 'Back to Reports' }).click()
    await expect(page).toHaveURL(`/reports/${reportId}?audience=personal`)
    await expect(dock.getByText('I checked the timeline you specified.')).toBeVisible()
  } finally {
    await request.delete(`/api/plan-items/${itemId}`)
    await request.delete(`/api/reports/${reportId}`)
  }
})

test('checks evidence in a blank workspace and asks where an ambiguous update belongs', async ({ page, request }) => {
  const config = await request.put('/api/settings/ai', {
    data: { protocol: 'openai-compatible', apiUrl: SCRIPTED_AI_URL, apiKey: 'e2e-scripted', model: 'e2e-scripted' },
  })
  expect(config.ok()).toBeTruthy()
  await page.goto('/agent')
  await page.getByRole('button', { name: 'New session' }).click()
  await page.getByRole('textbox', { name: 'Message' }).fill(scriptedInstruction(requestText, {
    steps: [
      {
        kind: 'stream', forbiddenRequestText: ['Current page hints'],
        requiredRequestText: ['use read-only queries', 'ask a focused question'],
        toolCalls: [timelineRead],
      },
      {
        kind: 'stream', requiredToolOutput: ['events.list'],
        text: 'Should I add a timeline event for yesterday or record progress on a plan item?',
      },
    ],
  }))
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(page.getByText('Should I add a timeline event for yesterday or record progress on a plan item?')).toBeVisible()
  await expect(page.getByRole('complementary', { name: 'Read receipts' }).getByText('events.list', { exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Write receipts' })).toHaveCount(0)
  await expect(page.getByRole('region', { name: 'Pending changes' })).toHaveCount(0)
})
