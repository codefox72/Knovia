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

test('link check reports malformed queries on narrow screens in English and Traditional Chinese', async t => {
  const { context, request, create } = await testWorkspace(t)
  const source = await create('/api/pages', { space: 1, title: 'Source'.repeat(12) })
  const html = `<p><a href="/?page=${source.id}&amp;block=%zz">anchor</a>
    <a href="https://example.invalid/?q=%zz">external</a></p>`
  const response = await request.put('/api/pages/' + source.id, { data: { title: source.title, html } })
  assert.ok(response.ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(6500)
  await tab.setViewportSize({ width: 320, height: 568 })
  for (const [language, actions, center, check, anchor, web, retry] of [
    ['en', 'Space actions', 'Maintenance center', 'Check broken links', 'Target paragraph missing', 'Invalid web address', 'Recheck batch'],
    ['zh-TW', '空間操作', '維護中心', '失效連結巡檢', '目標段落已移除', '網頁網址格式有誤', '複查此批次'],
  ]) {
    const saved = await request.put('/api/account/preferences', { data: { theme: 'system', language } })
    assert.ok(saved.ok())
    await tab.goto('/?space=1')
    await tab.getByRole('button', { name: actions, exact: true }).click()
    await tab.getByRole('menuitem', { name: center, exact: true }).click()
    const modal = tab.getByRole('dialog', { name: center })
    await modal.getByRole('button', { name: check }).click()
    await modal.getByText(anchor, { exact: true }).waitFor()
    await modal.getByRole('button', { name: retry }).click()
    await modal.getByText(web, { exact: true }).waitFor()
    assert.equal(await modal.getByRole('link').count(), 2)
    assert.ok(await modal.evaluate(node => [node, node.querySelector('.link-check')].every(n => n.scrollWidth <= n.clientWidth + 1)))
  }
})

test('maintenance shows the problem source once, opens its scoped report and schedules a background run', async t => {
  const { context, create, request } = await testWorkspace(t)
  const target = await create('/api/pages', { space: 1, title: 'Old target' })
  const archive = { pageId: target.id, userId: 1, branch: false, restore: false }
  const plan = await (await request.post('/api/spaces/1/archive/preview', { data: archive })).json()
  assert.ok((await request.post('/api/spaces/1/archive', { data: { ...archive, preview: plan.preview, expires: plan.expires, confirm: true } })).ok())
  const source = await create('/api/pages', { space: 1, title: 'Repair me' })
  const html = `<p><span data-page-ref="${target.id}"></span><span data-page-ref="99999"></span><a href="https://example.invalid/?q=%zz">URL</a></p>`
  assert.ok((await request.put('/api/pages/' + source.id, { data: { title: source.title, html } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(7500)
  const errors = []
  tab.on('pageerror', err => errors.push(err))
  for (const [language, center, open, warning, run, complete] of [
    ['zh-CN', '维护中心', '查看链接问题', '目标已归档，仍可阅读', '后台复查全空间', '全空间复查完成'],
    ['zh-TW', '維護中心', '檢視連結問題', '目標已封存，仍可閱讀', '在背景複查整個空間', '全空間複查完成'],
    ['en', 'Maintenance center', 'View link issues', 'Archived target, still readable', 'Recheck space in background', 'Space recheck complete'],
  ]) {
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'system', language } })).ok())
    await tab.setViewportSize({ width: 1200, height: 820 })
    await tab.goto('/?space=1')
    await tab.getByRole('button', { name: center, exact: true }).first().click()
    const modal = tab.getByRole('dialog', { name: center })
    await modal.getByRole('button', { name: open }).click()
    await modal.getByText(warning, { exact: true }).waitFor()
    await tab.setViewportSize({ width: 320, height: 568 })
    assert.equal(await modal.getByRole('link', { name: /Repair me/ }).count(), 3)
    assert.ok(await modal.evaluate(n => n.scrollWidth <= n.clientWidth + 1))
    const queued = tab.waitForResponse(r => r.request().method() === 'POST' && r.url().includes('/link-check?'))
    await modal.getByRole('button', { name: run }).click()
    assert.equal((await queued).status(), 202)
    await modal.getByText(complete, { exact: false }).waitFor()
  }
  assert.deepEqual(errors, [])
})

test('an incomplete background scan explains the retry and allows a manual recheck', async t => {
  const { context } = await testWorkspace(t)
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  // Exercise the UI before a temporary disk read failure is retried. The
  // database recovery and subsequent transition to done are tested in Go.
  await tab.route('**/api/spaces/1/link-check?*', async route => {
    const response = await route.fetch()
    const data = await response.json()
    data.progress = { status: 'incomplete', checkedAt: 0 }
    await route.fulfill({ response, json: data })
  }, { times: 1 })
  await tab.goto('/?space=1')
  await tab.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = tab.getByRole('dialog', { name: '维护中心' })
  await modal.getByRole('button', { name: '失效链接巡检' }).click()
  await modal.getByText('部分正文暂时无法读取，后台将自动重试。').waitFor()
  assert.doesNotMatch(await modal.innerText(), /全空间复查完成/)
  await modal.getByRole('button', { name: '后台复查全空间' }).click()
  await modal.getByText('全空间复查完成', { exact: false }).waitFor()
})
