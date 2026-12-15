import { chineseInterface } from './language.js'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

test('space overview filters drafts and opens the selected draft from a shared child', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-review-overview-'))
  const server = await createServer({ plugins: [chineseInterface], configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => {
    await server.close()
    await rm(cacheDir, { recursive: true, force: true })
  })
  await server.listen()
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({
    baseURL: `http://127.0.0.1:${server.httpServer.address().port}`, viewport: { width: 390, height: 844 },
  })
  const user = { id: 7, name: '陈林' }
  const other = { id: 8, name: '李江' }
  const updated = 1797000000
  let canEdit = true
  let activeID = 101
  let drafts = Array.from({ length: 6 }, (_, i) => ({
    draftId: 101 + i, pageId: 21 + i, title: `项目手册${i + 1}`, state: ['pending', 'pending', 'returned', 'draft'][i % 4],
    updated: updated - i, author: i === 3 ? user : other, approved: 1, waiting: 1, awaitingMe: i === 0, iApproved: i === 1,
  }))
  const currentPage = { id: 21, space: 1, title: '项目手册1', writable: true, reviewEnabled: true, revision: 1, updated, html: '<p>正式版</p>' }
  const mutations = []
  const comparisons = []
  const recordRequests = []
  await page.route('**/api/**', route => {
    const { pathname, searchParams } = new URL(route.request().url())
    if (route.request().method() !== 'GET' && pathname.includes('/review')) mutations.push(pathname)
    let json = []
    if (pathname === '/api/session') json = { ready: true, user }
    if (pathname === '/api/spaces') json = [{ id: 1, name: '共享空间', writable: false }]
    if (pathname === '/api/pages') json = [currentPage]
    if (pathname === '/api/pages/21') json = currentPage
    if (pathname === '/api/spaces/1/review-drafts') {
      const scope = searchParams.get('scope')
      const visible = !canEdit ? [] : drafts.filter(item => scope === 'mine' ? item.author.id === user.id : scope === 'awaiting' ? item.awaitingMe : true)
      json = { canEdit, total: visible.length, drafts: scope ? visible : visible.slice(0, 5) }
    }
    if (pathname === '/api/pages/21/review') json = {
      enabled: true, hasDraft: true, draft: {
        id: activeID, revision: 2, baseRevision: 1, state: 'pending', author: other, participants: [], comments: [], canReview: true,
        round: { id: 55, number: 1, state: 'pending', mode: 'all', reviewers: [
          { ...other, decision: 'approved' }, { ...user, decision: 'pending' },
        ] },
      },
    }
    if (pathname === '/api/pages/21/review/compare') {
      comparisons.push(searchParams.get('draftId'))
      json = { before: currentPage, after: { ...currentPage, html: '<p>审阅稿</p>', revision: 2 } }
    }
    if (pathname.includes('/review/records/')) {
      recordRequests.push(pathname)
      return route.fulfill({ status: 404, json: { error: '草稿已结束' } })
    }
    return route.fulfill({ json })
  })
  await page.goto('/?space=1')
  const section = page.getByRole('region', { name: '进行中的草稿' })
  const more = section.getByRole('button', { name: /进行中的草稿.*6 项/ })
  await more.click()
  const list = page.getByRole('dialog', { name: '进行中的草稿' })
  await list.getByText('项目手册6').waitFor()
  assert.equal(await list.getByRole('listitem').count(), 6)
  await list.getByText('待我审阅 · 1/2 已同意', { exact: true }).waitFor()
  await list.getByText('我已同意，等待其他人 · 1/2 已同意').waitFor()
  await list.getByText('已退回，待修改').waitFor()
  await list.getByRole('button', { name: '我发起的', exact: true }).click()
  await list.getByText('陈林 发起').waitFor()
  assert.equal(await list.getByRole('listitem').count(), 1)
  await list.getByRole('button', { name: '待我审阅', exact: true }).press('Enter')
  await list.getByText('项目手册1').waitFor()
  assert.equal(await list.getByRole('listitem').count(), 1)
  const bounds = await list.boundingBox()
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 390)
  await list.getByRole('button', { name: /项目手册1/ }).click()
  await page.getByRole('dialog', { name: '页面审阅' }).locator('.review-diff').waitFor()
  assert.deepEqual(comparisons, ['101'])
  assert.equal(new URL(page.url()).searchParams.get('page'), '21')

  activeID = 200
  await page.goto('/?space=1')
  await more.click()
  await list.getByRole('button', { name: /项目手册1/ }).click()
  await page.getByRole('dialog', { name: '审阅记录' }).getByRole('alert').waitFor()
  assert.deepEqual(recordRequests, ['/api/pages/21/review/records/101'])
  assert.deepEqual(comparisons, ['101'])
  assert.deepEqual(mutations, [])

  drafts = []
  await page.goto('/?space=1')
  const emptyList = section.getByRole('button', { name: /进行中的草稿.*0 项/ })
  await emptyList.click()
  await list.getByText('此空间暂无进行中的草稿。').waitFor()
  canEdit = false
  await list.getByRole('button', { name: '待我审阅' }).click()
  await section.waitFor({ state: 'hidden' })
  await list.waitFor({ state: 'hidden' })
})
