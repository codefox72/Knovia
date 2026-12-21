import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium, webkit } from 'playwright'
import { createServer } from 'vite'
import config from '../vite.config.js'
import { chooseOption } from './select-controls.js'

test('password-protected shares keep secrets out of URLs and off the locked page', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-share-password-'))
  const server = await createServer({
    configFile: false, plugins: config.plugins, cacheDir,
    server: { host: '127.0.0.1', port: 0, hmr: false }, logLevel: 'error',
  })
  t.after(async () => { await server.close(); await rm(cacheDir, { recursive: true, force: true }) })
  await server.listen()
  const browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const baseURL = 'https://127.0.0.1:' + server.httpServer.address().port
  const secret = 'visitor test password'
  const title = 'Private design notes'
  for (const [lang, label, print, width] of [
    ['zh-CN', '访问密码', '打印为 PDF', 360],
    ['en', 'Access password', 'Print to PDF', 1280],
    ['zh-TW', '存取密碼', '列印為 PDF', 375],
  ]) {
    await t.test(lang, async () => {
      const page = await browser.newPage({ baseURL, viewport: { width, height: 680 } })
      page.setDefaultTimeout(5000)
      const errors = []
      page.on('pageerror', error => errors.push(error.message))
      // The fixture does not run Vite's live-reload WebSocket.
      await page.routeWebSocket('wss://127.0.0.1:*/**', () => {})
      // Serve local Vite modules under a secure browser origin, mirroring
      // the localized and subpath-aware entry document returned by Go.
      await page.route('**/*', async route => {
        const response = await route.fetch({ url: route.request().url().replace(/^https:/, 'http:') })
        await route.fulfill({ response })
      })
      const frame = (locked = false) => ({
        contentType: 'text/html',
        body: `<html lang="${lang}"><head><base href="/notes/"></head><body ${locked ? 'data-share-locked' : ''}>
          <div id="app"></div>${locked ? '<script type="module" src="/web/start.js"></script>' : ''}</body></html>`,
      })
      await page.route('**/fixture', route => route.fulfill(frame()))
      await page.route('**/notes/share/test-link/2', route => route.fulfill(frame(true)))
      await page.route('**/notes/assets/**', route => route.fulfill({ body: '' }))
      const requests = []
      let share
      const counts = []
      await page.route('**/notes/api/pages/1/share/preview', route => {
        counts.push(route.request().postDataJSON())
        return route.fulfill({ json: { chapterCount: 1, fileCount: 0 } })
      })
      await page.route('**/notes/api/pages/1/share', route => {
        if (route.request().method() === 'PUT') {
          const data = route.request().postDataJSON()
          requests.push(data)
          share = { id: 1, token: 'test-link', expiresAt: 0, descendants: false, accessGeneration: requests.length,
            passwordProtected: data.passwordAction !== 'remove' }
        }
        return route.fulfill({ json: { canShare: true, share } })
      })
      await page.goto('/fixture')
      await page.evaluate(async () => {
        await import('/web/style.css')
        const { managePageShare } = await import('/web/external-shares.js')
        await managePageShare({ id: 1, space: 1, title: 'Notes' })
      })
      const choice = page.getByRole('combobox', { name: label })
      const save = page.locator('form button[type=submit]')
      const password = page.locator('input[type=password]')
      assert.equal(await choice.count(), 1)
      const commit = async action => {
        const previous = await choice.elementHandle()
        await save.click()
        await previous.waitForElementState('hidden')
        assert.equal(requests.at(-1).passwordAction, action)
        assert.equal(await page.locator('input[type=password]:visible').count(), 0)
      }
      for (const action of ['set', 'change']) {
        await chooseOption(choice, action)
        await password.fill('短')
        assert.ok(await save.isDisabled())
        await password.fill(secret)
        assert.ok(await page.locator('.share-form-body').evaluate(el => el.scrollWidth <= el.clientWidth))
        await commit(action)
        assert.equal(requests.at(-1).password, secret)
      }
      await chooseOption(choice, 'remove')
      assert.ok(await save.isDisabled())
      await page.locator('input[name=confirmPasswordRemoval]').check()
      await commit('remove')
      assert.equal(requests.at(-1).confirmPasswordRemoval, true)
      assert.equal(requests.at(-1).expectedAccessGeneration, 2)
      assert.equal(requests.at(-1).password, undefined)
      assert.ok(counts.length >= 3 && counts.length <= 4, 'only one summary per mounted panel')
      assert.ok(counts.every(data => !JSON.stringify(data).includes(secret) && data.summaryOnly))
      let documents = 0
      let checks = 0
      const urls = []
      page.on('request', request => urls.push(decodeURI(request.url())))
      await page.route('**/notes/api/public/test-link/2', route => {
        documents++
        return route.fulfill({ json: { page: { id: 2, title, html: '<p>Private contents</p>' }, rootId: 1, creatorName: 'Private author' } })
      })
      await page.route('**/notes/api/public/test-link/unlock', route => {
        checks++
        const valid = route.request().method() === 'POST' && route.request().postDataJSON().password === secret
        return route.fulfill(valid ? { json: {} } : { status: checks === 1 ? 401 : 429, json: { error: checks === 1 ? 'Try again' : 'Wait' } })
      })
      await page.goto('/notes/share/test-link/2')
      await password.waitFor()
      const localeBytes = await page.evaluate(() => performance.getEntriesByType('resource')
        .filter(item => item.name.includes('/web/locales/')).reduce((sum, item) => sum + item.decodedBodySize, 0))
      assert.ok(localeBytes < 90000, 'locked share dictionary bytes ' + localeBytes)
      assert.equal(documents, 0)
      assert.ok(!(await page.title()).includes(title))
      assert.ok(!(await page.content()).includes('Private'))
      assert.ok(await page.getByLabel(label, { exact: true }).isVisible())
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      for (const message of ['Try again', 'Wait']) {
        await password.fill('incorrect')
        await save.click()
        await page.getByRole('alert').filter({ hasText: message }).waitFor()
        assert.equal(documents, 0)
        assert.equal(await password.inputValue(), '')
      }
      await password.fill(secret)
      await save.click()
      await page.getByRole('heading', { name: title }).waitFor()
      await page.getByRole('button', { name: print, exact: true }).waitFor()
      assert.equal(documents, 1)
      assert.ok(urls.every(url => !url.includes(secret)))
      assert.ok(await page.evaluate(secret => !JSON.stringify([localStorage, sessionStorage]).includes(secret), secret))
      assert.deepEqual(errors, [])
      await page.close()
    })
  }
})
