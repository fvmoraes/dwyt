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
    for (const lang of ['en', 'pt']) {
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
      const memoryLoaded = page.waitForResponse(r => {
        const url = new URL(r.url())
        return url.pathname === '/api/memory/stats' && url.searchParams.get('project') === context.active_project && r.ok()
      })
      await page.goto(`${base.origin}/#/dashboard?${query}`)
      await loaded
      await memoryLoaded
      await page.getByText('RTK', { exact: true }).first().waitFor()

      // Screenshot + geometry checks
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (overflow > 0) issues.push(`${width} dashboard: overflow ${overflow}px`)
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-dashboard.png`, fullPage: true })

      const dashboardAxe = await new AxeBuilder({ page }).analyze()
      for (const v of dashboardAxe.violations) issues.push(`${width} ${lang} dashboard axe: ${v.id} ×${v.nodes.length}`)

      await page.getByRole('button', { name: /Expand all|Expandir tudo/ }).click()
      assert.equal(await page.locator('.tools-grid > details[open]').count(), 6)
      const expandedAxe = await new AxeBuilder({ page }).analyze()
      for (const v of expandedAxe.violations) issues.push(`${width} ${lang} expanded dashboard axe: ${v.id} ×${v.nodes.length}`)
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-expanded.png`, fullPage: true })
      if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) {
        issues.push(`${width} ${lang} expanded dashboard: overflow`)
      }
      await page.getByRole('button', { name: /Collapse all|Recolher tudo/ }).click()
      assert.equal(await page.locator('.tools-grid > details[open]').count(), 0)

      if (width === 1920) {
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
        const diagnostics = page.locator('details.card:has-text("Diagnostics"), details.card:has-text("Diagnóstico")').first()
        assert.match(await diagnostics.locator(':scope > summary .card-title').innerText(), /^(Diagnostics|Diagnóstico)$/)
        const activityLoaded = page.waitForResponse(r => r.url().includes('/api/telemetry/timeseries') && r.ok())
        await diagnostics.locator(':scope > summary').click()
        await activityLoaded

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
      assert.equal(await page.locator('.setup-stack > details[open]').count(), 0, 'setup cards must start collapsed')
      const setupOverflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (setupOverflow > 0) issues.push(`${width} setup: overflow ${setupOverflow}px`)
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-setup.png`, fullPage: true })
      const setupAxe = await new AxeBuilder({ page }).analyze()
      for (const v of setupAxe.violations) issues.push(`${width} ${lang} setup axe: ${v.id} ×${v.nodes.length}`)
      if (width === 1920) {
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
  // Deliberately synthetic chart fixtures test geometry, not savings efficacy.
  // They are browser-only responses and never enter the daemon's ledgers.
  const fixtureContext = await browser.newContext({ viewport: { width: 1920, height: 1080 } })
  const fixturePage = await fixtureContext.newPage()
  await fixturePage.addInitScript(() => localStorage.setItem('dwyt-lang', 'en'))
  const context = await (await fixtureContext.request.get(`${base.origin}/api/context`)).json()
  await fixtureContext.route('**/*', route => {
    const url = new URL(route.request().url())
    if (url.origin !== base.origin || route.request().method() !== 'GET') return route.abort()
    if (url.pathname === '/api/tool-details') {
      const detail = n => ({ tokens_saved: n, scope: 'project', provenance: { tokens_saved: 'observed' }, repos: [], uptime_secs: 0, uptime_label: '' })
      return route.fulfill({ json: { 'codebase-memory-mcp': detail(9900), rtk: detail(100) } })
    }
    if (url.pathname === '/api/telemetry/timeseries') {
      return route.fulfill({ json: { window: '6h', bucket_secs: 60, buckets: 1, points: [{ t: 1, input: 100, saved: 25, requests: 1 }] } })
    }
    return route.continue()
  })
  await fixturePage.goto(`${base.origin}/#/dashboard?${new URLSearchParams({ reload: '0', project: context.active_project })}`)
  await fixturePage.locator('.treemap-seg').first().waitFor({ state: 'attached' })
  await fixturePage.locator('details.card:has(.treemap) > summary').click()
  const segments = await fixturePage.locator('.treemap-seg').evaluateAll(nodes => nodes.map(n => n.getBoundingClientRect().width))
  assert.equal(segments.length, 2)
  assert.ok(Math.abs(segments[0] / segments[1] - 99) < 2, `99:1 treemap was distorted: ${segments}`)
  await fixturePage.locator('details.card:has-text("Diagnostics") > summary').first().click()
  await fixturePage.locator('.spark-bar.saved').waitFor()
  const inputHeight = (await fixturePage.locator('.spark-bar.input').boundingBox()).height
  const savedHeight = (await fixturePage.locator('.spark-bar.saved').boundingBox()).height
  assert.ok(inputHeight > 0 && Math.abs(savedHeight / inputHeight - 0.25) < 0.01, 'sparkbars must share one scale')
  await fixtureContext.close()
  assert.deepEqual(issues, [], `issues found:\n${issues.join('\n')}`)
} finally {
  await browser.close()
}
console.log('UI validation passed')
