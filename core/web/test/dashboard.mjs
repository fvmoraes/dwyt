import assert from 'node:assert/strict'
import { mkdir } from 'node:fs/promises'
import { chromium } from 'playwright'
import { AxeBuilder } from '@axe-core/playwright'

// Run against an isolated daemon. Never contact a developer's default port.
const base = new URL(process.env.DWYT_TEST_URL)
assert.ok(['127.0.0.1', 'localhost'].includes(base.hostname) && base.port && base.port !== '2737')
const out = process.env.DWYT_SCREENSHOTS
if (out) await mkdir(out, { recursive: true })
const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL })
const issues = []
try {
  for (const [width, lang] of [[1440, 'en'], [390, 'pt'], [768, 'en'], [320, 'pt']]) {
    const ctx = await browser.newContext({ viewport: { width, height: 900 }, reducedMotion: 'reduce' })
    const page = await ctx.newPage()
    page.setDefaultTimeout(5000)
    await page.addInitScript(lang => localStorage.setItem('dwyt-lang', lang), lang)
    const requests = []
    page.on('pageerror', e => issues.push(e.message))
    await ctx.route('**/*', route => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.origin !== base.origin || req.method() !== 'GET') {
        issues.push(`${req.method()} ${url.origin}${url.pathname}`)
        return route.abort()
      }
      requests.push(url.pathname)
      return route.continue()
    })
    const capture = async name => {
      if (out) await page.screenshot({ path: `${out}/${width}-${name}.png`, fullPage: true })
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
      if (overflow > 0) issues.push(`${width} ${name}: overflow ${overflow}`)
      if (width === 1440 || width === 390) {
        const report = await new AxeBuilder({ page }).analyze()
        for (const v of report.violations) {
          issues.push(`${width} ${name}: ${v.id} ${v.nodes.slice(0, 3).map(n => n.target)}`)
        }
      }
    }
    const context = await (await ctx.request.get(`${base.origin}/api/context`)).json()
    const query = new URLSearchParams({ reload: '0', project: context.active_project || '' })
    const loaded = page.waitForResponse(r => r.url().includes('/api/diagnostics/net-savings') && r.ok())
    await page.goto(`${base.origin}/#/dashboard?${query}`)
    await loaded
    await page.getByText('RTK', { exact: true }).first().waitFor()
    await capture('dashboard')
    assert.equal(await page.locator('details[open]').count(), 0)
    assert.equal(await page.locator('.dashboard-grid > details > summary .metrics').count(), 6)
    assert.ok(!requests.includes('/api/logs'))
    const cards = page.locator('details > summary')
    for (const card of await cards.all()) await card.press('Enter')
    assert.equal(await page.locator('details[open]').count(), await cards.count())
    const updated = page.waitForResponse(r => r.url().includes('/tool-details?') && r.url().includes('window=24h'))
    await page.getByRole('button', { name: '24h', exact: true }).click()
    await updated
    assert.equal(await page.locator('details[open]').count(), await cards.count())
    await capture('expanded')
    const logged = page.waitForResponse(r => r.url().endsWith('/api/logs'))
    await page.getByRole('button', { name: 'Logs', exact: true }).click()
    await logged
    await page.locator('button[aria-controls="projects"]').click()
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: /Setup/ }).click()
    await page.locator('.setup-page summary').first().waitFor()
    assert.equal(await page.locator('.setup-page details[open]').count(), 0)
    const sections = await page.locator('.setup-page summary').all()
    assert.equal(sections.length, 3)
    if (width >= 1200) {
      const tops = await Promise.all(sections.map(async s => (await s.boundingBox()).y))
      assert.equal(new Set(tops).size, 1)
    }
    for (const section of sections) await section.press('Space')
    await capture('setup')
    const client = page.getByRole('checkbox', { name: /Claude Code/ })
    const original = await client.isChecked()
    await client.press('Space')
    assert.equal(await client.isChecked(), !original)
    await page.getByRole('button', { name: lang === 'pt' ? 'EN' : 'PT', exact: true }).click()
    assert.equal(await page.locator('html').getAttribute('lang'), lang === 'pt' ? 'en' : 'pt-BR')
    await ctx.close()
  }
  assert.deepEqual(issues, [])
} finally {
  await browser.close()
}
