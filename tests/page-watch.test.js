import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'
import { selectOptions } from './select-controls.js'

test('page watch controls and an unread digest open the saved snapshot range', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-watch-vite-'))
  const server = await createServer({ configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => {
    await server.close()
    await rm(cacheDir, { recursive: true, force: true })
  })
  await server.listen()
  const baseURL = `http://127.0.0.1:${server.httpServer.address().port}`
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const tab = await browser.newPage({ baseURL })
  tab.setDefaultTimeout(8000)

  const updated = 1796806800
  const current = { id: 7, space: 1, parent: 0, writable: false, title: '发布手册', html: '<p>最新期限：7 天</p>', revision: 12, updated }
  const versions = [
    { ID: 40, Revision: 8, Created: updated, Author: '编辑甲', Title: current.title, HTML: '<p>期限：3 天</p>', Editors: [{ id: 2, name: '编辑甲' }], EditorsComplete: true },
    { ID: 39, Revision: 7, Created: updated - 600, Author: '编辑乙', Title: current.title, HTML: '<p>期限：2 天</p>', Editors: [{ id: 3, name: '编辑乙' }], EditorsComplete: true },
    { ID: 32, Revision: 4, Created: updated - 1200, Author: '编辑丙', Title: current.title, HTML: '<p>期限：1 天</p>', Editors: [{ id: 4, name: '编辑丙' }], EditorsComplete: true },
  ]
  let watching = false
  let seen = false
  const watchUpdates = []
  const comparisons = []
  await tab.route('**/api/**', async route => {
    const request = route.request()
    const { pathname, searchParams } = new URL(request.url())
    let json = []
    if (pathname === '/api/session') json = { ready: true, user: { id: 1, name: '读者' } }
    else if (pathname === '/api/spaces') json = [{ id: 1, name: '工程文档' }]
    else if (pathname === '/api/pages') json = [current]
    else if (pathname === '/api/pages/7') json = current
    else if (pathname === '/api/pages/7/watch') {
      if (request.method() === 'PUT') {
        watching = request.postDataJSON().watching
        watchUpdates.push(watching)
      }
      json = { watching }
    } else if (pathname === '/api/pages/7/history') {
      comparisons.push(Object.fromEntries(searchParams))
      json = { versions, current }
    } else if (pathname === '/api/notifications/unread') json = { unread: !seen }
    else if (pathname === '/api/notifications') {
      json = [{ ID: 45, Kind: 'pageWatch', Page: current.id, Title: current.title, Day: '2026-12-09', From: 32, To: 40, Seen: seen }]
    } else if (pathname === '/api/notifications/pageWatch/45/read') seen = request.method() === 'POST'
    return route.fulfill({ json })
  })

  await tab.goto('/?page=7')
  const more = tab.getByRole('button', { name: '更多', exact: true })
  await more.click()
  await tab.getByRole('menuitem', { name: '关注页面', exact: true }).click()
  await tab.getByText('已关注页面', { exact: true }).waitFor()
  await more.click()
  await tab.getByRole('menuitem', { name: '取消关注', exact: true }).click()
  await tab.getByText('已取消关注', { exact: true }).waitFor()
  assert.deepEqual(watchUpdates, [true, false])

  await tab.getByRole('button', { name: '通知', exact: true }).click()
  const digest = tab.getByRole('button', { name: '「发布手册」的更新摘要（2026-12-09）', exact: true })
  assert.equal(await digest.getAttribute('aria-description'), '未读')
  await digest.click()
  const history = tab.getByRole('dialog', { name: '版本历史', exact: true })
  await history.waitFor()
  assert.equal(seen, true)
  assert.deepEqual(comparisons, [{ compare: '1', from: '32', to: '40' }])
  assert.deepEqual(await history.locator('del').allTextContents(), ['1'])
  assert.deepEqual(await history.locator('ins').allTextContents(), ['3'])
  assert.match(await history.locator('.history-attribution').textContent(), /编辑甲、编辑乙/)
  assert.doesNotMatch(await history.locator('.history-attribution').textContent(), /编辑丙/)
  const compare = history.getByRole('combobox', { name: '比较版本' })
  const targets = await selectOptions(compare)
  assert.equal(await targets.locator('[data-value="current"]').count(), 0)
  await compare.press('Escape')
  await history.getByRole('button', { name: /版本 4/ }).click()
  assert.equal(await compare.textContent(), '预览所选版本')
  assert.match(await history.getByRole('region', { name: '版本内容' }).textContent(), /期限：1 天/)
})
