import { expect, test } from '@playwright/test'

test('Create text and whole-block annotations, then find their highlights after reload', async ({ page, request }) => {
  const created = await request.post('/api/reports', {
    data: {
      title: 'Annotation review',
      weekStart: '2027-08-01T00:00:00.000Z',
      weekEnd: '2027-08-06T00:00:00.000Z',
    },
  })
  expect(created.status()).toBe(201)
  const { report: { id } } = await created.json()
  const markdown = '# Outcome\n\nWe **shipped** the migration.'
  try {
    for (const variant of ['personal', 'leadership']) {
      expect((await request.put(`/api/reports/${id}/final`, { data: { variant, content: markdown } })).ok()).toBe(true)
    }

    await page.setViewportSize({ width: 1500, height: 900 })
    await page.goto(`/reports/${id}`)
    const final = page.getByTestId('final-report-body')
    const paragraph = final.getByText('We shipped the migration.')
    await paragraph.evaluate((element) => {
      const start = element.querySelector('strong')!.firstChild!
      const end = element.lastChild!
      const selection = window.getSelection()!
      selection.setBaseAndExtent(start, 0, end, ' the migration'.length)
      element.dispatchEvent(new PointerEvent('pointerup', { bubbles: true }))
    })

    await page.getByRole('button', { name: 'Annotate selection' }).click()
    await page.getByRole('textbox', { name: 'Annotation' }).fill('Explain the rollout')
    await page.getByRole('button', { name: 'Add annotation', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Locate A1' })).toBeVisible()

    await final.getByRole('heading', { name: 'Outcome' }).click()
    await page.getByRole('button', { name: 'Annotate block' }).click()
    await page.getByRole('textbox', { name: 'Annotation' }).fill('Make the heading specific')
    await page.getByRole('button', { name: 'Add annotation', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Locate A2' })).toBeVisible()

    await page.reload()
    await page.getByRole('button', { name: 'Locate A1' }).click()
    await expect.poll(() => page.evaluate(() => [...CSS.highlights.get('report-annotation-focused') ?? []].map((range) => range.toString())))
      .toEqual(['shipped the migration'])
    await page.getByRole('button', { name: 'Locate A2' }).click()
    await expect(final.getByRole('heading', { name: 'Outcome' })).toHaveAttribute('data-annotation-highlight', 'focused')

    await page.getByRole('button', { name: 'Leadership' }).click()
    await expect(page.getByText('No open annotations.')).toBeVisible()
    await page.setViewportSize({ width: 390, height: 844 })
    await final.getByRole('heading', { name: 'Outcome' }).click()
    await page.getByRole('button', { name: 'Annotate block' }).click()
    const composer = page.getByRole('textbox', { name: 'Annotation' })
    await composer.fill('Leadership note')
    const review = page.getByRole('button', { name: 'Review annotations' })
    let completeAnnotation: () => void = () => {}
    const allowResponse = new Promise<void>((resolve) => { completeAnnotation = resolve })
    await page.route(`**/api/reports/${id}/variants/leadership/annotations`, async (route) => {
      if (route.request().method() === 'POST') await allowResponse
      await route.continue()
    })
    try {
      await page.getByRole('button', { name: 'Add annotation', exact: true }).click()
      await expect(review).toBeDisabled()
    } finally {
      completeAnnotation()
    }
    await expect(composer).toHaveCount(0)
    await review.click()
    await expect(page.getByRole('button', { name: 'Locate A1' })).toBeVisible()
    await page.reload()
    await page.setViewportSize({ width: 320, height: 844 })
    await review.click()
    await expect(page.getByText('Leadership note')).toBeVisible()
    await expect(page.getByText('Explain the rollout')).toHaveCount(0)
    await page.getByRole('button', { name: 'Close annotations' }).click()
    await expect(review).toBeFocused()

    const openDock = page.getByRole('button', { name: 'Open Agent Dock' })
    await openDock.click()
    const dock = page.getByRole('complementary', { name: 'Agent Dock' })
    await expect(dock.getByRole('textbox', { name: 'Message' })).toBeFocused()
    await dock.getByRole('button', { name: 'Close Agent Dock' }).click()
    await expect(openDock).toBeFocused()
  } finally {
    await request.delete(`/api/reports/${id}`)
  }
})

test('Reopen a thread from an event backlink and delete its reply', async ({ page, request }) => {
  const event = await request.post('/api/events', {
    data: { content: 'Rollout evidence', eventTime: new Date().toISOString() },
  })
  expect(event.status()).toBe(201)
  const { id: eventID } = await event.json()
  const report = await request.post('/api/reports', {
    data: {
      title: 'Annotation thread review',
      weekStart: '2027-09-05T00:00:00.000Z',
      weekEnd: '2027-09-10T00:00:00.000Z',
    },
  })
  expect(report.status()).toBe(201)
  const { report: { id: reportID } } = await report.json()
  const annotations = `/api/reports/${reportID}/variants/leadership/annotations`
  try {
    expect((await request.put(`/api/reports/${reportID}/final`, {
      data: { variant: 'leadership', content: '# Rollout' },
    })).ok()).toBe(true)
    expect((await request.post(annotations, {
      data: { body: 'Check the results', anchor: { blockIndex: 0 } },
    })).status()).toBe(201)

    await page.goto(`/reports/${reportID}?audience=leadership`)
    await page.getByRole('button', { name: 'Reply', exact: true }).click()
    await page.getByRole('textbox', { name: 'Reply to A1' }).fill(`See @${eventID} for rollout evidence`)
    await page.getByRole('button', { name: 'Post reply' }).click()
    await expect(page.getByRole('button', { name: `@${eventID}`, exact: true })).toBeVisible()
    await page.getByRole('button', { name: 'Resolve A1' }).click()
    await expect(page.getByText('No open annotations.')).toBeVisible()

    await page.goto('/')
    await page.getByRole('button', { name: 'Cited by 1 annotation' }).click()
    await page.getByRole('link', { name: /Leadership · A1 · Reply/ }).click()
    await expect(page.getByRole('button', { name: 'Reopen A1' })).toBeVisible()
    await expect(page.locator('[data-annotation-reply]:focus')).toContainText('rollout evidence')
    await expect(page.getByText('Resolved', { exact: true }).last()).toBeVisible()
    await page.getByRole('button', { name: 'Reopen A1' }).click()

    await page.getByRole('button', { name: 'Open', exact: true }).click()
    await expect(page.getByText('Reopened', { exact: true })).toBeVisible()
    page.once('dialog', (dialog) => void dialog.accept())
    await page.getByRole('button', { name: 'Delete reply' }).click()
    await expect(page.getByRole('button', { name: `@${eventID}`, exact: true })).toHaveCount(0)
    await expect(page.getByText('Reopened', { exact: true })).toBeVisible()
  } finally {
    await request.delete(`/api/reports/${reportID}`)
    await request.delete(`/api/events/${eventID}`)
  }
})

test('Preview edited anchors, then confirm one of two locations from the mobile review ledger', async ({ page, request }) => {
  const report = await request.post('/api/reports', {
    data: {
      title: 'Edited annotation anchors',
      weekStart: '2027-10-03T00:00:00.000Z',
      weekEnd: '2027-10-08T00:00:00.000Z',
    },
  })
  expect(report.status()).toBe(201)
  const { report: { id: reportID } } = await report.json()
  const path = `/api/reports/${reportID}/variants/leadership/annotations`
  try {
    expect((await request.put(`/api/reports/${reportID}/final`, {
      data: { variant: 'leadership', content: 'We launched Orion quietly.' },
    })).ok()).toBe(true)
    expect((await request.post(path, {
      data: { body: 'Verify the rollout', anchor: { exact: 'Orion' } },
    })).status()).toBe(201)

    await page.setViewportSize({ width: 1500, height: 900 })
    await page.goto(`/edit/${reportID}?audience=leadership`)
    await page.getByRole('tab', { name: 'Edit final' }).click()
    const editor = page.locator('.milkdown .ProseMirror')
    const save = page.getByRole('button', { name: 'Save', exact: true })
    await page.route(`**${path}/preview-impact`, (route) => route.fulfill({
      status: 500, json: { error: 'Preview unavailable' },
    }), { times: 1 })
    await editor.fill('An unreviewed draft.')
    await expect(save).toBeDisabled()
    await expect(page.getByRole('alert').filter({ hasText: 'Preview unavailable' })).toBeVisible()
    await expect(save).toBeDisabled()

    await editor.fill('Orion went live.')
    await editor.press('End')
    await editor.press('Enter')
    await editor.pressSequentially('Orion is ready.')
    const preview = page.getByRole('region', { name: 'Annotation impact preview' })
    await expect(preview.getByText('1 to review')).toBeVisible({ timeout: 5000 })
    await expect(preview.getByText('Ambiguous quote')).toBeVisible()
    await expect(save).toBeEnabled()
    await editor.press('End')
    await editor.pressSequentially(' Now.')
    await expect(save).toBeDisabled()
    await expect(preview.getByText('Ambiguous quote')).toBeVisible()
    await save.click()
    await expect(page.getByRole('region', { name: 'Saved annotation impact' }).getByText('1 to review')).toBeVisible()

    await page.setViewportSize({ width: 390, height: 844 })
    await page.getByRole('button', { name: 'Review annotations' }).click()
    await page.getByRole('button', { name: 'Change anchor A1' }).click()
    await page.getByRole('button', { name: /Orion is ready/ }).click()
    await expect(page.getByRole('button', { name: 'Save anchor' })).toBeEnabled()
    let detail = await (await request.get(`${path}/A1`)).json()
    expect(detail.resolution.state).toBe('ambiguous')
    expect(detail.revision).toBe(1)
    await page.getByRole('button', { name: 'Save anchor' }).click()
    await expect(page.getByText('Reanchored', { exact: true })).toBeVisible()
    detail = await (await request.get(`${path}/A1`)).json()
    expect(detail.anchor.block.text).toBe('Orion is ready. Now.')
    expect(detail.revision).toBe(2)
  } finally {
    await request.delete(`/api/reports/${reportID}`)
  }
})

test('a final without annotations saves after its empty impact preview', async ({ page, request }) => {
  const report = await request.post('/api/reports', {
    data: {
      title: 'Final without annotations',
      weekStart: '2027-11-07T00:00:00.000Z',
      weekEnd: '2027-11-12T00:00:00.000Z',
    },
  })
  expect(report.status()).toBe(201)
  const { report: { id } } = await report.json()
  try {
    const final = await request.put(`/api/reports/${id}/final`, {
      data: { variant: 'personal', content: 'Original clean final.' },
    })
    expect(final.ok()).toBe(true)
    await page.goto(`/edit/${id}?audience=personal`)
    await page.getByRole('tab', { name: 'Edit final' }).click()
    await page.locator('.milkdown .ProseMirror').fill('Verified clean final.')
    const preview = page.getByRole('region', { name: 'Annotation impact preview' })
    await expect(preview.getByText('No anchor changes.')).toBeVisible()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByTestId('final-report-body').getByText('Verified clean final.')).toBeVisible()
  } finally {
    await request.delete(`/api/reports/${id}`)
  }
})
