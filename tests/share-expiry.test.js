import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'
import { createServer } from 'vite'
import { chooseOption } from './select-controls.js'

test('share expiry handles delayed snapshots, skew and suspended timers', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-share-expiry-'))
  const server = await createServer({ configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => { await server.close(); await rm(cacheDir, { recursive: true, force: true }) })
  await server.listen()
  const browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: `http://127.0.0.1:${server.httpServer.address().port}` })
  page.setDefaultTimeout(4000)
  const record = { id: 2, creatorName: '作者', title: '手册', token: 'test-link', created: 1, descendants: false }
  let now = Math.floor(Date.now() / 1000) + 3600
  let deadline = now + 1
  let requests = 0
  await page.route('**/fixture', route => route.fulfill({ contentType: 'text/html', body: '<html lang="zh-CN"><head><base href="/"></head><body></body></html>' }))
  await page.route('**/api/pages/1/share', async route => {
    requests++
    // The first response was valid for another 20ms when the server read it.
    if (requests === 1) await delay(80)
    return route.fulfill({ json: { serverTimeMs: now * 1000 + 980, canShare: true, share: { ...record, expiresAt: deadline } } })
  })
  await page.route('**/api/spaces/1/shares', route => route.fulfill({ json: {
    serverTimeMs: now * 1000, shares: [{ ...record, token: undefined, paused: true, expiresAt: now + 2 }],
  } }))
  await page.route('**/api/pages/1/share/preview', route => route.fulfill({ json: { chapterCount: 1, fileCount: 0 } }))
  await page.goto('/fixture')
  await page.evaluate(async () => {
    window.shareUI = await import('/web/external-shares.js')
    window.domUI = await import('/web/dom.js')
    window.copied = []
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: text => window.copied.push(text) } })
  })
  const show = () => page.evaluate(() => window.shareUI.managePageShare({ id: 1, space: 1, title: '手册' }))
  const close = () => page.evaluate(() => document.querySelector('dialog[open]')?.close())
  const copy = page.getByRole('button', { name: '复制链接' })
  await t.test('a stale response cannot mount a public URL or trigger repeated refreshes', async () => {
    await show()
    assert.equal(await page.locator('input[name=address]').count(), 0)
    assert.equal(await copy.count(), 0)
    await page.getByRole('button', { name: '生成新链接' }).waitFor()
    await delay(80)
    assert.equal(requests, 1)
  })
  await close()
  await t.test('the server clock takes precedence over a fast local clock and copying checks again', async () => {
    now -= 7200
    deadline = now + 30
    await show()
    await copy.waitFor()
    await page.evaluate(() => {
      window.restoreClock = () => { Date.now = window.wallClock; delete performance.now }
      window.wallClock = Date.now
      const time = Date.now()
      const elapsed = performance.now()
      Date.now = () => time + 60000
      Object.defineProperty(performance, 'now', { value: () => elapsed + 60000, configurable: true })
    })
    await copy.click()
    assert.deepEqual(await page.evaluate(() => window.copied), [])
    await page.getByRole('button', { name: '生成新链接' }).waitFor()
  })
  await page.evaluate(() => window.restoreClock?.())
  await close()
  await t.test('the expiry timer notices an extension made in a different tab', async () => {
    deadline = now + 2
    const start = requests
    await show()
    await copy.waitFor()
    deadline = now + 7200
    await page.waitForResponse(res => res.url().endsWith('/api/pages/1/share'))
    await copy.waitFor()
    assert.equal(requests, start + 2)
    assert.equal(await page.getByRole('button', { name: '生成新链接' }).count(), 0)
  })
  await close()
  await t.test('a paused row enters the expired filter while the list stays open', async () => {
    now += 7200
    await page.evaluate(() => { window.domUI.dialog('站外分享', window.shareUI.spaceShares({ id: 1 })) })
    await page.getByText(/已暂停/).waitFor()
    await chooseOption(page.getByRole('combobox', { name: '分享状态' }), 'expired')
    await page.getByText('暂无站外分享').waitFor()
    await page.getByRole('article').getByText('手册').waitFor()
    assert.equal(await copy.count(), 0)
  })
})
