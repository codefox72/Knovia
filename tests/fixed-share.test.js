import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium, webkit } from 'playwright'
import { createServer } from 'vite'
import { chooseOption } from './select-controls.js'

test('fixed delivery previews the exact named version and requests version-specific consent', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-fixed-'))
  const server = await createServer({ configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => { await server.close(); await rm(cacheDir, { recursive: true, force: true }) })
  await server.listen()
  const browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  for (const [locale, open, prepare, publish] of [
    ['zh-CN', '固定版本分享', '生成交付清单', '确认发布'],
    ['zh-TW', '固定版本分享', '產生交付清單', '確認發布'],
    ['en', 'Fixed version share', 'Prepare manifest', 'Confirm publication'],
  ]) await t.test(locale, async () => {
    const page = await browser.newPage({ baseURL: `http://127.0.0.1:${server.httpServer.address().port}`, viewport: { width: 390, height: 740 } })
    page.setDefaultTimeout(3500)
    const requests = []
    const candidates = [{ id: 1, title: 'Book', versions: [{ id: 3, name: 'Release 1', revision: 2 }] }, { id: 2, parent: 1, title: 'Appendix' }]
    const chapters = [{ id: 1, historyId: 3, revision: 2, state: 'approved', title: 'Book V1', files: [{ name: 'Manual.pdf' }] }, { id: 2, parent: 1, historyId: 6, revision: 0, state: 'approved', title: 'Appendix' }]
    const invite = { shareId: 15, invitationId: 8, title: 'Book', sharer: 'Alice', fixed: true, pages: [{ ...chapters[1], state: 'pending' }] }
    let share = null
    let policyBlocked = false
    let changed = false
    await page.route('**/fixture', route => route.fulfill({ contentType: 'text/html', body: `<html lang="${locale}"><head><base href="/"></head><body></body></html>` }))
    await page.route('**/api/pages/1/share', route => route.fulfill({ json: { canShare: true, share, otherDirectShare: true } }))
    await page.route('**/api/pages/1/delivery', route => {
      if (route.request().method() === 'POST') {
        const body = route.request().postDataJSON()
        requests.push(body)
        if (body.action === 'refresh') changed = false
        else share = body.action === 'prepare' ? { id: 15, fixed: true, prepared: true } : { id: 15, fixed: true, token: 'public-v1' }
      }
      return route.fulfill({ json: share ? { share, chapters: changed ? [{ ...chapters[0], state: "changed", currentRevision: 5 }] : chapters, bytes: 2439, ready: !policyBlocked && !changed, policyBlocked, confirmation: 'approved' } : { candidates } })
    })
    await page.route('**/api/shares/15/invitation', route => {
      if (route.request().method() === 'PATCH') requests.push(route.request().postDataJSON())
      return route.fulfill({ json: invite })
    })
    await page.route('**/api/pages/1/share/preview', route => route.fulfill({ json: { chapterCount: 1, fileCount: 0 } }))
    await page.goto('/fixture')
    await page.evaluate(async () => {
      await import('/web/style.css')
      window.ui = await import('/web/external-shares.js')
      await ui.managePageShare({ id: 1, space: 1, title: 'Book' })
    })
    const click = name => page.getByRole('button', { name, exact: true }).click()
    assert.equal(await page.getByRole('button', { name: open }).count(), 1, 'fixed mode must be an explicit choice')
    await click(open)
    assert.match(await page.locator('.share-form-body').innerText(), /其他分享者|Other people have created direct links/)
    await page.getByRole('checkbox', { name: /Appendix/ }).check()
    await chooseOption(page.getByRole('combobox', { name: /Book/ }), '3')
    await click(prepare)
    await page.getByText(/Manual.pdf/).waitFor()
    assert.deepEqual(requests[0].pages, [2])
    assert.deepEqual(requests[0].versions, { 1: 3 })
    assert.equal(await page.locator('input[name=address]').count(), 0)
    await click(publish)
    await page.locator('input[name=address]').waitFor()
    assert.match(await page.locator('input[name=address]').inputValue(), /\/share\/public-v1$/)
    assert.deepEqual(requests[1], { action: 'publish', id: 15, confirmation: 'approved' })
    assert.equal(await page.locator('[name=autoNewChildren]').count(), 0)
    await page.evaluate(() => {
      document.querySelector('dialog[open]').close()
      document.body.append(ui.shareInvitationDetails(15))
    })
    await page.locator('a[href*="version=6"]').waitFor()
    assert.match(await page.locator('.share-invitation').innerText(), /(?:Version|版本) 0 · #6/)
    await page.locator('input[value=approved]').check()
    await page.locator('.share-invitation [type=submit]').click()
    await page.waitForFunction(() => !document.querySelector('input[value=approved]:checked'))
    assert.deepEqual(requests[2].decisions, [{ pageId: 2, historyId: 6, state: 'approved' }])
    share = { id: 15, fixed: true, prepared: true }
    policyBlocked = true
    await page.evaluate(() => ui.managePageShare({ id: 1, space: 1, title: 'Book' }))
    await page.getByRole('button', { name: publish }).waitFor()
    assert.equal(await page.getByRole('button', { name: publish }).isDisabled(), true)
    assert.match(await page.locator('.page-sharing-dialog[open] .share-reset').innerText(), /空间规则|空間規則|space policy/i)
    await page.evaluate(() => document.querySelector('dialog[open]').close())
    changed = true
    policyBlocked = false
    await page.evaluate(() => ui.managePageShare({ id: 1, space: 1, title: 'Book' }))
    await page.getByRole('button', { name: publish }).waitFor()
    const refresh = page.getByRole('button', { name: /使用最新版本|Use latest versions/ })
    assert.equal(await refresh.count(), 1)
    await refresh.click()
    await page.getByText(/Manual.pdf/).waitFor()
    assert.deepEqual(requests[3], { action: 'refresh', id: 15, confirmation: 'approved' })
    await page.close()
  })
})
