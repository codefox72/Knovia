import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('link check opens the source paragraph, rechecks the official edit and closes on loss of access', async t => {
  const { context, request, create } = await testWorkspace(t)
  const source = await create('/api/pages', { space: 1, title: '手册' })
  const path = '/api/pages/' + source.id
  const response = await request.put(path, { data: { title: source.title,
    html: '<p>首段</p><p>需要修复<a href="/?page=9999999">此处</a></p>' } })
  assert.ok(response.ok())
  const { revision, epoch } = await response.json()
  const tab = await context.newPage()
  tab.setDefaultTimeout(6500)
  await tab.goto('/?space=1')
  await tab.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = tab.getByRole('dialog', { name: '维护中心' })
  await modal.getByRole('button', { name: '失效链接巡检' }).click()
  await modal.getByText('目标暂不可用', { exact: true }).waitFor()
  await tab.setViewportSize({ width: 320, height: 568 })
  assert.ok(await modal.evaluate(n => n.scrollWidth <= n.clientWidth + 1))
  const opened = context.waitForEvent('page')
  await modal.getByRole('link', { name: /手册/ }).click()
  const page = await opened
  page.setDefaultTimeout(6500)
  const target = page.locator('.tiptap .block-link-target')
  await target.waitFor()
  assert.match(await target.textContent(), /需要修复/)
  await page.close()
  assert.ok((await request.put(path, { data: { title: source.title, revision, epoch, html: '<p>已修复</p>' } })).ok())
  await modal.getByRole('button', { name: '复查本批' }).click()
  await modal.getByText('本批未发现链接问题').waitFor()
  assert.equal(await modal.getByRole('link').count(), 0)
  await tab.route('**/api/spaces/1/link-check?*', route => route.fulfill({ status: 404, json: {} }))
  await modal.getByRole('button', { name: '复查本批' }).click()
  await modal.waitFor({ state: 'detached' })
})

test('link check advances past empty batches and retries failed batches with the same cursor', async t => {
  const { context } = await testWorkspace(t)
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  const cursors = []
  await tab.route('**/api/spaces/1/link-check?*', route => {
    const cursor = new URL(route.request().url()).searchParams.get('cursor')
    cursors.push(cursor)
    if (cursor && cursors.length === 2) return route.fulfill({ status: 503, json: { error: '请再试一次' } })
    const items = cursor ? [{ id: 3, title: '第二批', revision: 2, position: 65, kind: 'web', reason: 'invalidURL' }] : []
    return route.fulfill({ json: { next: cursor ? '' : '3.2.64', checkedAt: 234567, pages: 1, references: 2, items } })
  })
  await tab.goto('/?space=1')
  await tab.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = tab.getByRole('dialog', { name: '维护中心' })
  await modal.getByRole('button', { name: '失效链接巡检' }).click()
  await modal.getByText('仍有内容待检查', { exact: false }).waitFor()
  await modal.getByRole('button', { name: '继续检查' }).click()
  await modal.getByText('请再试一次').waitFor()
  await modal.getByRole('button', { name: '复查本批' }).click()
  await modal.getByText('网页地址格式有误').waitFor()
  await modal.getByRole('button', { name: '上一批' }).click()
  await modal.getByText('本批未发现链接问题').waitFor()
  assert.equal(await modal.getByRole('link').count(), 0)
  assert.deepEqual(cursors, [null, '3.2.64', '3.2.64', null])
  await modal.getByRole('button', { name: '返回列表' }).click()
  await modal.getByRole('button', { name: '失效链接巡检' }).waitFor()
})
