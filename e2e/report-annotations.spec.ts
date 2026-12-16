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
    await page.getByRole('textbox', { name: 'Annotation' }).fill('Leadership note')
    await page.getByRole('button', { name: 'Add annotation', exact: true }).click()
    await expect(page.getByRole('button', { name: 'Locate A1' })).toBeVisible()
    await page.reload()
    await expect(page.getByText('Leadership note')).toBeVisible()
    await expect(page.getByText('Explain the rollout')).toHaveCount(0)
  } finally {
    await request.delete(`/api/reports/${id}`)
  }
})
