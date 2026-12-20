import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readingHistory, readLastPage, saveLastPage } from '../web/local-storage.js'
import { testWorkspace } from './test-workspace.js'

test('recent pages store IDs and positions, expire and stay isolated by account and prefix', () => {
  const entries = new Map()
  const storage = {
    get length() { return entries.size },
    key: index => [...entries.keys()][index],
    getItem: key => entries.get(key) ?? null,
    setItem: (key, value) => entries.set(key, value),
    removeItem: key => entries.delete(key),
  }
  let now = Date.now()
  const recent = readingHistory(storage, '/docs', 1, () => now)
  saveLastPage(storage, '/docs', 1, 4, 88)
  saveLastPage(storage, '/docs', 1, 5, 98)
  saveLastPage(storage, '/docs', 10, 3, 11)
  assert.deepEqual(recent.entries().map(p => [p.id, p.legacy]), [[88, true], [98, true]])
  const other = readingHistory(storage, '/wiki', 1)
  const member = readingHistory(storage, '/docs', 10)
  for (let id = 1; id <= 55; id++) recent.visit({ id, space: 4, title: '机密标题', body: '机密正文' })
  recent.visit({ id: 25, space: 4 })
  recent.position(25, 0.54)
  assert.equal(recent.entries()[0].offset, 0.54)
  assert.equal(recent.entries().length, 50)
  assert.equal(new Set(recent.entries().map(p => p.id)).size, 50)
  assert.ok(!JSON.stringify([...entries]).includes('机密'))
  assert.deepEqual(other.entries(), [])
  assert.deepEqual(member.entries().map(p => p.id), [11])
  recent.remove(25)
  assert.equal(readLastPage(storage, '/docs', 1, 4), 0)
  assert.ok(!recent.entries().some(p => p.id === 25))
  const before = recent.entries()
  recent.visit({ id: 60, space: 5 })
  recent.prune(before, new Set([50]))
  assert.deepEqual(recent.entries().map(p => p.id), [60, 50])
  now += 31 * 86400000
  assert.deepEqual(recent.entries(), [])
  assert.equal(readLastPage(storage, '/docs', 1, 5), 0)
  recent.visit({ id: 62, space: 5 })
  const write = storage.setItem
  storage.setItem = (key, value) => {
    if (key.endsWith(':off') && entries.has('knovia-last-page/docs:1:5')) throw new Error('full')
    write(key, value)
  }
  recent.setEnabled(false)
  recent.visit({ id: 91, space: 4 })
  assert.deepEqual(recent.entries(), [])
  assert.equal(recent.enabled(), false)
  recent.setEnabled(true)
  recent.visit({ id: 42, space: 3 })
  recent.clear()
  assert.deepEqual(recent.entries(), [])
  assert.equal(readLastPage(storage, '/docs', 1, 3), 0)
  assert.equal(readLastPage(storage, '/docs', 10, 3), 11)
  assert.equal(member.entries().length, 1)
})

test('recent pages restore reading progress and can be paused and cleared', async t => {
  const { context, create, request } = await testWorkspace(t)
  const first = await create('/api/pages', { space: 1, title: '回到阅读进度' })
  const second = await create('/api/pages', { space: 1, title: '其他文档' })
  const response = await request.put('/api/pages/' + first.id, {
    data: { ...first, html: '<p>阅读记录测试</p>'.repeat(180), body: '阅读记录测试' },
  })
  assert.ok(response.ok())
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?page=' + first.id)
  await page.locator('.tiptap').first().waitFor()
  await page.evaluate(() => window.scrollTo(0, 1500))
  await page.locator('.tree-link[data-page="' + second.id + '"]').click()
  await page.locator('.document[data-page="' + second.id + '"]').waitFor()
  const recent = async () => {
    await page.keyboard.press('Control+k')
    await page.getByRole('dialog').getByRole('button', { name: '最近访问', exact: true }).click()
  }
  const results = page.getByRole('dialog').getByRole('list', { name: '文档结果' })
  await recent()
  await results.getByRole('button', { name: first.title, exact: true }).click()
  await page.locator('.document[data-page="' + first.id + '"]').waitFor()
  await page.waitForFunction(() => window.scrollY > 1400 && window.scrollY < 1600)
  await recent()
  await results.getByRole('button', { name: '移除记录 其他文档' }).click()
  await results.getByText(second.title).waitFor({ state: 'detached' })
  await page.getByRole('button', { name: '关闭记录' }).click()
  await page.getByRole('button', { name: '开启记录' }).waitFor()
  await page.reload()
  await page.locator('.tiptap').waitFor()
  await recent()
  await page.getByRole('button', { name: '开启记录' }).click()
  await page.getByText('暂无访问记录').waitFor()
  await page.keyboard.press('Escape')
  await page.reload()
  await page.locator('.tiptap').waitFor()
  await recent()
  await results.getByText(first.title).waitFor()
  await page.getByRole('button', { name: '清空全部空间记录' }).click()
  await page.getByText('暂无访问记录').waitFor()
})

test('dashboard recent history spans spaces and drops unavailable titles from Continue reading', async t => {
  const { context, create } = await testWorkspace(t)
  const other = await create('/api/spaces', { name: '另一空间', defaultRole: 'view' })
  const here = await create('/api/pages', { space: 1, title: '临时权限页面' })
  const there = await create('/api/pages', { space: other.id, title: '跨空间页面' })
  const page = await context.newPage()
  page.setDefaultTimeout(4000)
  for (const doc of [there, here]) {
    await page.goto('/?page=' + doc.id)
    await page.locator('.tiptap').waitFor()
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  }
  await page.goto('/?space=1')
  const resume = page.locator('.home-continue [data-resume]')
  await resume.waitFor()
  await page.route('**/api/recent-pages/resolve', async route => {
    const response = await route.fetch()
    await route.fulfill({ response, json: (await response.json()).filter(hit => hit.id !== here.id) })
  })
  await page.locator('.home-continue').getByRole('button', { name: '最近访问' }).click()
  await page.getByRole('dialog').getByText(there.title, { exact: true }).waitFor()
  assert.equal(await resume.count(), 0)
  const sibling = await context.newPage()
  await sibling.goto('/?space=1')
  await sibling.locator('.home-continue').getByRole('button', { name: '最近访问' }).click()
  await sibling.getByRole('button', { name: '清空全部空间记录' }).click()
  await page.getByRole('dialog').getByText('暂无访问记录').waitFor()
})
