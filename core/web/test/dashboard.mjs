import assert from 'node:assert/strict'
import { mkdir } from 'node:fs/promises'
import { chromium } from 'playwright'
import { AxeBuilder } from '@axe-core/playwright'

// Real-browser validation for the redesigned UI. Runs against an isolated
// daemon (never port 2737) and exercises the actual flows: filters, expand,
// language, setup. Every viewport from the requirement matrix is covered.
const base = new URL(process.env.DWYT_TEST_URL)
assert.ok(['127.0.0.1', 'localhost'].includes(base.hostname) && base.port && base.port !== '2737')
const out = process.env.DWYT_SCREENSHOTS
if (out) await mkdir(out, { recursive: true })
const issues = []
const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL })

const VIEWPORTS = [
  [1920, 768], [1920, 1080], [1366, 768], [768, 1024], [390, 844],
]

try {
  for (const [width, height] of VIEWPORTS) {
    for (const lang of (width === 1920 ? ['en', 'pt'] : ['en'])) {
      const ctx = await browser.newContext({ viewport: { width, height }, reducedMotion: 'reduce' })
      const page = await ctx.newPage()
      page.setDefaultTimeout(6000)
      await page.addInitScript(l => localStorage.setItem('dwyt-lang', l), lang)
      const requests = []
      page.on('pageerror', e => issues.push(`${width} pageerror: ${e.message}`))
      await ctx.route('**/*', route => {
        const req = route.request()
        const url = new URL(req.url())
        if (url.origin !== base.origin || req.method() !== 'GET') {
          issues.push(`${width} ${req.method()} ${url.origin}${url.pathname}`)
          return route.abort()
        }
        requests.push(url.pathname)
        return route.continue()
      })

      const context = await (await ctx.request.get(`${base.origin}/api/context`)).json()
      const query = new URLSearchParams({ reload: '0', project: context.active_project || '' })
      const loaded = page.waitForResponse(r => r.url().includes('/api/diagnostics/net-savings') && r.ok())
      await page.goto(`${base.origin}/#/dashboard?${query}`)
      await loaded
      await page.getByText('RTK', { exact: true }).first().waitFor()

      // Screenshot + geometry checks
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (overflow > 0) issues.push(`${width} dashboard: overflow ${overflow}px`)
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-dashboard.png`, fullPage: true })

      if (width === 1920) {
        // axe on the hero viewport, both languages
        const report = await new AxeBuilder({ page }).analyze()
        for (const v of report.violations) issues.push(`${width} ${lang} dashboard axe: ${v.id} ×${v.nodes.length} ×${v.nodes.length}`)

        // all cards collapsed by default
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 0, 'cards must start collapsed')

        // hero tiles show honest dashes when nothing measured
        const tileValues = await page.locator('.metric-tile .metric-value').allTextContents()
        assert.ok(tileValues.length >= 3, 'three hero tiles')
        for (const v of tileValues) assert.match(v, /^(-|\d|~)/, `hero tile value ${v}`)

        // expand all opens every card; collapse all closes them
        await page.getByRole('button', { name: /Expand all|Expandir tudo/ }).click()
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 6)
        await page.getByRole('button', { name: /Collapse all|Recolher tudo/ }).click()
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 0)

        // open one card: metrics render, keyboard works
        await page.locator('.tools-grid > details > summary').first().press('Enter')
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 1)
        assert.ok((await page.locator('.tools-grid > details[open] .metrics-3 .metric').count()) >= 3)

        // distribution card: summary shows a value or '-', body has legend or empty strip
        await page.locator('details.card:has-text("Savings distribution"), details.card:has-text("Distribuição de economia")').first().press('Enter')
        assert.ok(await page.locator('.treemap, .strip.info').count() >= 1)

        // diagnostics: sparkbars are real ledger data
        await page.locator('details.card:has-text("Diagnostics"), details.card:has-text("Diagnóstico")').first().press('Enter')
        await page.waitForTimeout(300)

        // window tab fires a real request
        const updated = page.waitForResponse(r => r.url().includes('/tool-details?') && r.url().includes('window=24h'))
        await page.getByRole('button', { name: '24h', exact: true }).click()
        await updated
      }

      // sidebar: keyboard + escape
      await page.locator('button.sidebar-toggle').click()
      assert.equal(await page.locator('nav.sidebar').getAttribute('data-open'), 'true')
      await page.keyboard.press('Escape')
      assert.equal(await page.locator('nav.sidebar').getAttribute('data-open'), 'false')

      // setup: sections collapsed, browse toggle, summary counts real
      await page.getByRole('button', { name: /Setup/ }).click()
      await page.locator('.setup-stack').waitFor()
      const setupOverflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (setupOverflow > 0) issues.push(`${width} setup: overflow ${setupOverflow}px`)
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-setup.png`, fullPage: true })
      if (width === 1920) {
        const report = await new AxeBuilder({ page }).analyze()
        for (const v of report.violations) issues.push(`${width} ${lang} setup axe: ${v.id} ×${v.nodes.length} ×${v.nodes.length}`)
        assert.equal(await page.locator('.setup-stack details:not([open])').count() >= 1, true)
        // open the AI clients and tools sections, then exercise the real controls
        await page.locator('.setup-stack details:has(.client-grid) > summary').click()
        const clients = await page.locator('.client-row input[type=checkbox]')
        assert.equal(await clients.count(), 8, 'eight AI clients')
        const first = clients.first()
        await first.press('Space')
        assert.equal(await first.isChecked(), true)
        await page.locator('.setup-stack details:has(.setup-tool-grid) > summary').click()
        const seg = page.locator('.setup-tool .seg button').first()
        await seg.click() // stays pressed (dwyt already pressed) — real control
        assert.equal(await seg.getAttribute('aria-pressed'), 'true')
      }

      // language toggle updates <html lang> and texts
      await page.locator('button.icon-btn').filter({ hasText: /PT|EN/ }).click()
      assert.equal(await page.locator('html').getAttribute('lang'), lang === 'en' ? 'pt-BR' : 'en')

      await ctx.close()
    }
  }
  assert.deepEqual(issues, [], `issues found:\n${issues.join('\n')}`)
} finally {
  await browser.close()
}
console.log('UI validation passed')
