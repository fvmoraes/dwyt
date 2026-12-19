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
  [1920, 768], [1920, 1080], [1440, 900], [1366, 768], [1280, 800],
  [1024, 768], [768, 1024], [390, 844], [320, 720],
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
      assert.equal(await page.locator('.tools-grid > details[open]').count(), 0, 'tool and session cards start closed')
      assert.equal(await page.locator('details.card:has-text("Savings distribution"), details.card:has-text("Distribuição de economia")').first().getAttribute('open'), '', 'savings distribution starts open')
      const loadDiagnostics = page.locator('details.card:has-text("Diagnostics"), details.card:has-text("Diagnóstico")').first()
      assert.equal(await loadDiagnostics.getAttribute('open'), null, 'diagnostics starts closed')

      const dashboardSetup = page.locator('.app-head').getByRole('button', { name: /Setup/ })
      await dashboardSetup.click()
      await page.locator('.setup-stack').waitFor()
      const setupHeader = page.locator('.app-head')
      const back = setupHeader.getByRole('button', { name: /^Dashboard/ })
      assert.ok(await back.isVisible(), 'Dashboard return belongs in the Setup header')
      assert.ok(await setupHeader.getByRole('button', { name: /^Install$|^Instalar$/ }).isVisible())
      const panels = page.locator('.setup-stack > .card')
      assert.equal(await panels.count(), 3)
      assert.ok(await panels.first().getByRole('textbox').isVisible(), 'Local starts visible')
      assert.ok(await panels.nth(1).getByRole('checkbox').first().isVisible(), 'Tools starts visible')
      assert.ok(await panels.nth(2).getByRole('checkbox').first().isVisible(), 'AI Harness starts visible')
      if (width >= 1024) {
        const boxes = await Promise.all([0, 1, 2].map(i => panels.nth(i).boundingBox()))
        assert.ok(boxes.every(box => box.y === boxes[0].y && Math.abs(box.width - boxes[0].width) < 1 && box.height === boxes[0].height))
      }
      if (width === 390) {
        const boxes = await Promise.all([0, 1, 2].map(i => panels.nth(i).boundingBox()))
        assert.ok(boxes[0].y < boxes[1].y && boxes[1].y < boxes[2].y)
      }
      await back.click()
      assert.equal(new URL(page.url()).hash.split('?')[0], '#/dashboard')
      assert.equal(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('project'), context.active_project)

      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-dashboard-default.png`, fullPage: true })

      // Screenshot + geometry checks
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (overflow > 0) issues.push(`${width} dashboard: overflow ${overflow}px`)
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-dashboard.png`, fullPage: true })

      const dashboardAxe = await new AxeBuilder({ page }).analyze()
      for (const v of dashboardAxe.violations) issues.push(`${width} ${lang} dashboard axe: ${v.id} ×${v.nodes.length}`)

      await page.getByRole('button', { name: /Expand all|Expandir tudo/ }).click()
      await page.waitForFunction(() => document.querySelectorAll('.tools-grid > details[open] .tech-details[open]').length === 5,
        undefined, { timeout: 6000 })
      const expandedAxe = await new AxeBuilder({ page }).analyze()
      for (const v of expandedAxe.violations) issues.push(`${width} ${lang} expanded dashboard axe: ${v.id} ×${v.nodes.length}`)
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-expanded.png`, fullPage: true })
      if (await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) {
        issues.push(`${width} ${lang} expanded dashboard: overflow`)
      }
      await page.getByRole('button', { name: /Collapse all|Recolher tudo/ }).click()
      assert.equal(await page.locator('.tools-grid > details[open]').count(), 0)

      if (width === 1440) {
        const cards = page.locator('.tools-grid > details')
        // from the collapsed default, open only Obsidian and check the pair realigns
        await cards.nth(3).evaluate(el => { el.open = true })
        await page.waitForFunction(() => {
          const cards = document.querySelectorAll('.tools-grid > details')
          return cards[4].getBoundingClientRect().top < cards[5].getBoundingClientRect().top
        }, undefined, { timeout: 6000 })
        await cards.nth(3).locator(':scope > summary').press('Enter')
        assert.equal(await cards.nth(3).getAttribute('open'), null)
        await page.waitForFunction(() => {
          const cards = document.querySelectorAll('.tools-grid > details')
          return cards[4].getBoundingClientRect().top === cards[5].getBoundingClientRect().top
        }, undefined, { timeout: 6000 })
        await cards.nth(3).locator(':scope > summary').press('Enter')
        assert.equal(await cards.nth(3).getAttribute('open'), '')
        await page.waitForFunction(() => {
          const cards = document.querySelectorAll('.tools-grid > details')
          return cards[4].getBoundingClientRect().top < cards[5].getBoundingClientRect().top
        }, undefined, { timeout: 6000 })
        const [headroom, obsidian, optimizer, session] = await Promise.all(
          [2, 3, 4, 5].map(index => cards.nth(index).boundingBox()),
        )
        assert.equal(headroom.x, optimizer.x, 'Optimizer keeps the left column')
        assert.equal(obsidian.x, session.x, 'Current Session keeps the right column')
        assert.ok(optimizer.y - (headroom.y + headroom.height) <= 16, 'no blank space below Headroom')
      }

      await page.getByRole('button', { name: /Expand all|Expandir tudo/ }).click()
      assert.equal(await page.locator('.tools-grid > details[open]').count(), 6)
      await page.getByRole('button', { name: /Collapse all|Recolher tudo/ }).click()
      assert.equal(await page.locator('.tools-grid > details[open]').count(), 0)

      if (width === 1920) {
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 0, 'cards stay collapsed after Collapse all')

        // hero tiles show honest dashes when nothing measured
        const tileValues = await page.locator('.metric-tile .metric-value').allTextContents()
        assert.ok(tileValues.length >= 3, 'three hero tiles')
        for (const v of tileValues) assert.match(v, /^(-|\d|~)/, `hero tile value ${v}`)

        // expand all opens every card; collapse all closes them
        await page.getByRole('button', { name: /Expand all|Expandir tudo/ }).click()
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 6)
        await page.getByRole('button', { name: /Collapse all|Recolher tudo/ }).click()
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 0)
        await page.locator('.tools-grid .tech-details[open]').first().waitFor({ state: 'detached' })

        // open one card: metrics render, keyboard works
        const codebase = page.locator('.tools-grid > details').first()
        const cardSummary = codebase.locator(':scope > summary')
        await cardSummary.press('Enter')
        assert.equal(await page.locator('.tools-grid > details[open]').count(), 1)
        assert.ok((await page.locator('.tools-grid > details[open] .metrics-3 .metric').count()) >= 3)
        const technicalSummary = codebase.locator('.tech-details > summary')
        await codebase.locator('.tech-details[open]').waitFor()
        await technicalSummary.press('Enter')
        await codebase.locator('.tech-details[open]').waitFor({ state: 'detached' })
        await cardSummary.press('Enter')
        await cardSummary.press('Enter')
        await codebase.locator('.tech-details[open]').waitFor()

        // primary actions stay pastel instead of solid amber
        const obsidianCard = page.locator('.tools-grid > details').nth(3)
        await obsidianCard.locator(':scope > summary').press('Enter')
        const primary = obsidianCard.getByRole('button', { name: /Open Vault|Abrir Vault/ }).first()
        const primaryStyles = await primary.evaluate(el => {
          const s = getComputedStyle(el)
          return [s.backgroundColor, s.color]
        })
        assert.notEqual(primaryStyles[0], 'rgb(249, 226, 175)', 'primary buttons use a pastel tint, not solid amber')
        assert.equal(primaryStyles[1], 'rgb(249, 226, 175)')
        await obsidianCard.locator(':scope > summary').press('Enter')

        // distribution card starts open and keeps showing real content
        const distribution = page.locator('details.card:has-text("Savings distribution"), details.card:has-text("Distribuição de economia")').first()
        assert.equal(await distribution.getAttribute('open'), '')
        assert.ok(await page.locator('.treemap, .strip.info').count() >= 1)

        // diagnostics starts closed; opening it fetches its real series, and
        // changing the window refetches it
        const diagnostics = page.locator('details.card:has-text("Diagnostics"), details.card:has-text("Diagnóstico")').first()
        assert.equal(await diagnostics.getAttribute('open'), null, 'diagnostics stays closed until opened')
        assert.match(await diagnostics.locator(':scope > summary .card-title').innerText(), /^(Diagnostics|Diagnóstico)$/)
        const activityLoaded = page.waitForResponse(r => r.url().includes('/telemetry/timeseries') && r.url().includes('window=24h') && r.ok())
        const updated = page.waitForResponse(r => r.url().includes('/tool-details?') && r.url().includes('window=24h'))
        await diagnostics.locator(':scope > summary').click()
        await page.getByRole('button', { name: '24h', exact: true }).click()
        await Promise.all([activityLoaded, updated])

        await page.locator('html').evaluate(el => { el.style.zoom = '2' })
        assert.ok(await page.locator('.app-head').getByRole('button', { name: /Setup/ }).isVisible())
        assert.equal(await page.evaluate(() => document.scrollingElement.scrollWidth > innerWidth), false, 'dashboard reflows at 200%')
        if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-dashboard-zoom.png`, fullPage: true })
        await page.locator('html').evaluate(el => { el.style.zoom = '' })
      }

      // sidebar: keyboard + escape
      await page.locator('button.sidebar-toggle').click()
      assert.equal(await page.locator('nav.sidebar').getAttribute('data-open'), 'true')
      const drawer = await page.locator('nav.sidebar').boundingBox()
      assert.ok(drawer.width >= Math.min(400, width - 24) - 1 && drawer.width <= width - 23, 'project drawer is wider and leaves room to dismiss')
      await page.keyboard.press('Escape')
      assert.equal(await page.locator('nav.sidebar').getAttribute('data-open'), 'false')

      // Configuration and controls remain available without opening a summary.
      await page.getByRole('button', { name: /Setup/ }).click()
      await page.locator('.setup-stack').waitFor()
      const setupOverflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (setupOverflow > 0) issues.push(`${width} setup: overflow ${setupOverflow}px`)
      const styles = await page.evaluate(() => {
        const boxes = [...document.querySelectorAll('.setup-card')].map(card => {
          const title = card.querySelector('h2')
          const style = getComputedStyle(title)
          return [title.getBoundingClientRect().y, style.fontSize, style.fontWeight, style.lineHeight]
        })
        const heading = getComputedStyle(document.querySelector('.setup-intro h1'))
        const actions = [...document.querySelectorAll('.app-head button')].map(button => button.getBoundingClientRect().height)
        const grid = getComputedStyle(document.querySelector('.setup-stack'))
        return { boxes, heading: heading.fontSize, actions, gap: grid.columnGap }
      })
      assert.equal(styles.heading, '20px')
      assert.equal(styles.gap, '12px')
      assert.ok(styles.actions.every(height => height >= 34))
      assert.ok(styles.boxes.every(([, fontSize, weight, lineHeight]) => fontSize === '15px' && weight === '600' && lineHeight === '22px'))
      if (width >= 1024) assert.ok(styles.boxes.every(([y]) => y === styles.boxes[0][0]))
      if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-setup.png`, fullPage: true })
      const setupAxe = await new AxeBuilder({ page }).analyze()
      for (const v of setupAxe.violations) issues.push(`${width} ${lang} setup axe: ${v.id} ×${v.nodes.length}`)
      if (width === 1440 || width === 390) {
        const path = `/workspace/${'deep-project-directory/'.repeat(12)}project`
        await page.route('**/api/fs/browse?*', route => route.fulfill({ json: { path, entries: [] } }))
        await page.getByRole('button', { name: /Browse directory|Explorar diretório/ }).click()
        await page.getByTitle(path, { exact: true }).last().waitFor()
        const local = page.locator('.setup-card').first()
        const card = await local.boundingBox()
        for (const target of [local.locator('.fb'), local.getByRole('button', { name: /Browse directory|Explorar diretório/ })]) {
          const box = await target.boundingBox()
          assert.ok(box.x >= card.x && box.x + box.width <= card.x + card.width, `${width} ${lang}: directory controls must fit inside Local`)
        }
        const crumbs = local.locator('.fb-crumbs')
        await crumbs.getByRole('button', { name: 'project', exact: true }).scrollIntoViewIfNeeded()
        assert.ok(await crumbs.evaluate(el => el.scrollLeft > 0), 'long breadcrumbs scroll within the picker')
        if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-setup-browser.png`, fullPage: true })
      }
      if (width === 1920) {
        const clients = await page.locator('.client-row input[type=checkbox]')
        assert.equal(await clients.count(), 8, 'eight AI clients')
        const first = clients.first()
        await first.press('Space')
        assert.equal(await first.isChecked(), true)
        const seg = page.locator('.setup-tool .seg button').first()
        await seg.click() // stays pressed (dwyt already pressed) — real control
        assert.equal(await seg.getAttribute('aria-pressed'), 'true')
        await page.locator('.setup-tool .seg button').nth(1).click()
        const sourcePath = page.locator('.setup-tool').first().getByRole('textbox')
        await sourcePath.fill(`/workspace/${'external-tool/'.repeat(16)}bin`)
        assert.match(await sourcePath.inputValue(), /\/bin$/)
        await page.getByRole('button', { name: /Browse directory|Explorar diretório/ }).click()
        await page.locator('.fb-toolbar').waitFor()
        await page.locator('html').evaluate(el => { el.style.zoom = '2' })
        assert.equal(await page.evaluate(() => document.scrollingElement.scrollWidth > innerWidth), false, 'setup reflows at 200%')
        if (out) await page.screenshot({ path: `${out}/${width}x${height}-${lang}-setup-zoom.png`, fullPage: true })
        await page.locator('html').evaluate(el => { el.style.zoom = '' })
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
  const simulatedActions = {
    '/api/services/headroom/start': {},
    '/api/services/headroom/stop': {},
    '/api/headroom/stats-url': {},
    '/api/codebase/open-ui': {},
    '/api/mcp/configure': { clients: ['opencode'] },
  }
  await fixtureContext.route('**/*', route => {
    const url = new URL(route.request().url())
    if (url.origin !== base.origin) return route.abort()
    if (Object.hasOwn(simulatedActions, url.pathname)) return route.fulfill({ json: simulatedActions[url.pathname] })
    if (route.request().method() !== 'GET') return route.abort()
    if (url.pathname === '/api/status') return route.fulfill({ json: { components: {} } })
    if (url.pathname === '/api/tool-details') {
      const detail = n => ({ tokens_saved: n, scope: 'project', provenance: { tokens_saved: 'observed' }, repos: [], uptime_secs: 0, uptime_label: '' })
      return route.fulfill({ json: { 'codebase-memory-mcp': detail(9900), rtk: detail(100), headroom: { ...detail(50000), scope: 'global' }, obsidian: detail(0) } })
    }
    if (url.pathname === '/api/telemetry/summary') {
      // The optimizer enters the distribution from the request ledger, not
      // from toolDetails: observed avoided tokens for the same project+window.
      return route.fulfill({ json: { available: true, summary: { avoided_tokens: 500, provenance: { avoided_tokens: 'observed' }, coverage: { cost_reported_requests: 1 } } } })
    }
    if (url.pathname === '/api/telemetry/timeseries') {
      return route.fulfill({ json: { window: '6h', bucket_secs: 60, buckets: 1, points: [{ t: 1, input: 100, saved: 25, requests: 1 }] } })
    }
    return route.continue()
  })
  await fixturePage.goto(`${base.origin}/#/dashboard?${new URLSearchParams({ reload: '0', project: context.active_project })}`)
  await fixturePage.locator('.treemap-seg').first().waitFor({ state: 'attached' })
  // The optimizer segment arrives with the telemetry summary fetch, which
  // resolves independently of tool-details.
  await fixturePage.waitForFunction(() => document.querySelectorAll('.treemap-seg').length === 3, undefined, { timeout: 6000 })
  await fixturePage.locator('details.card:has(.treemap)').evaluate(el => { el.open = true })
  const segments = await fixturePage.locator('.treemap-seg').evaluateAll(nodes => nodes.map(n => n.getBoundingClientRect().width))
  assert.equal(segments.length, 3)
  assert.ok(Math.abs(segments[0] / segments[1] - 99) < 2, `99:1 treemap was distorted: ${segments}`)
  const legend = await fixturePage.locator('.legend-value').allTextContents()
  // codebase 9900 + rtk 100 + optimizer 500 (request ledger) = 10500
  assert.deepEqual(legend, ['10K · 94%', '100 · 1%', '—', '—', '500 · 5%'])
  await fixturePage.locator('details.card:has-text("Diagnostics")').first().evaluate(el => { el.open = true })
  await fixturePage.locator('.spark-bar.saved').waitFor()
  const inputHeight = (await fixturePage.locator('.spark-bar.input').boundingBox()).height
  const savedHeight = (await fixturePage.locator('.spark-bar.saved').boundingBox()).height
  assert.ok(inputHeight > 0 && Math.abs(savedHeight / inputHeight - 0.25) < 0.01, 'sparkbars must share one scale')

  const tools = fixturePage.locator('.tools-grid > details')
  // Action buttons live inside the card bodies; tool cards start collapsed.
  await fixturePage.getByRole('button', { name: /Expand all|Expandir tudo/ }).click()
  for (const [card, name, endpoint, method] of [
    [0, /Open Graph/, '/api/codebase/open-ui', 'POST'],
    [2, /Open Stats/, '/api/headroom/stats-url', 'GET'],
    [2, /Start/, '/api/services/headroom/start', 'POST'],
    [2, /Stop/, '/api/services/headroom/stop', 'POST'],
    [3, /Configure MCP|Reconfigure MCP/, '/api/mcp/configure', 'POST'],
  ]) {
    await Promise.all([
      fixturePage.waitForResponse(r => new URL(r.url()).pathname === endpoint && r.request().method() === method && r.ok(), { timeout: 6000 }),
      tools.nth(card).getByRole('button', { name }).click({ timeout: 6000 }),
    ]).catch(error => { throw new Error(`Simulated dashboard action ${method} ${endpoint}`, { cause: error }) })
  }
  await fixtureContext.close()
  assert.deepEqual(issues, [], `issues found:\n${issues.join('\n')}`)
} finally {
  await browser.close()
}
console.log('UI validation passed')
