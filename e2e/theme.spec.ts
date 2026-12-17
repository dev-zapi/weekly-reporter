import type { Locator } from '@playwright/test'
import { expect, test } from './app-fixture'

function colors(locator: Locator) {
  return locator.evaluate((element) => {
    const { color, colorScheme } = getComputedStyle(element)
    let surface: Element | null = element
    while (surface) {
      const { backgroundColor } = getComputedStyle(surface)
      if (backgroundColor !== 'rgba(0, 0, 0, 0)') {
        return { color, colorScheme, backgroundColor }
      }
      surface = surface.parentElement
    }
    throw new Error('No background found')
  })
}

test('applies light and dark to the workbench and follows the system preference', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  const html = page.locator('html')
  const switchTheme = page.getByRole('button', { name: 'Switch theme' })
  const selectTheme = async (name: 'Light' | 'Dark' | 'System') => {
    await switchTheme.click()
    await page.getByRole('menuitemradio', { name }).click()
  }

  await page.goto('/agent')
  await selectTheme('Light')
  await expect(html).toHaveClass(/\blight\b/)
  const empty = page.getByText(/Start a session to query your timeline|Choose a session to continue/)
  const lightEmpty = await colors(empty)
  await selectTheme('Dark')
  await expect(html).toHaveClass(/\bdark\b/)
  const darkEmpty = await colors(empty)
  expect(darkEmpty.color).not.toBe(lightEmpty.color)
  expect(darkEmpty.backgroundColor).not.toBe(lightEmpty.backgroundColor)
  expect(darkEmpty.colorScheme).toBe('dark')

  await page.getByRole('button', { name: 'New session' }).click()
  const composer = page.getByRole('textbox', { name: 'Message' })
  await expect(composer).toBeVisible()
  await expect(composer).toHaveCSS('color-scheme', 'dark')
  await page.getByRole('button', { name: 'Rename session' }).click()
  await expect(page.getByRole('dialog', { name: 'Rename session' })).toHaveCSS('color-scheme', 'dark')

  for (const [path, name] of [
    ['/plans', 'Plan items'],
    ['/reports', 'Report library'],
    ['/prompts', 'Prompt Management'],
  ]) {
    await page.goto(path)
    await expect(html).toHaveClass(/\bdark\b/)
    const heading = page.getByRole('heading', { name, exact: true })
    const dark = await colors(heading)
    expect(dark.colorScheme).toBe('dark')
    await selectTheme('Light')
    await expect(html).toHaveClass(/\blight\b/)
    const light = await colors(heading)
    expect(light.color).not.toBe(dark.color)
    expect(light.backgroundColor).not.toBe(dark.backgroundColor)
    await selectTheme('Dark')
  }

  await selectTheme('System')
  await expect(html).toHaveClass(/\blight\b/)
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(html).toHaveClass(/\bdark\b/)
  await page.reload()
  await expect(html).toHaveClass(/\bdark\b/)
  await switchTheme.click()
  await expect(page.getByRole('menuitemradio', { name: 'System' })).toHaveAttribute('aria-checked', 'true')
})
