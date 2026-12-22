import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import { enableSharing } from './space-access.js'
import { testWorkspace } from './test-workspace.js'
import { chooseOption } from './select-controls.js'
import { memberInviter } from './smtp-inbox.js'

const button = (host, name) => host.getByRole('button', { name, exact: true })

test('audit filters, CSV and retention stay in the selected scope on mobile', async t => {
  const { context, request, create } = await testWorkspace(t)
  const change = { userId: 1, revision: 0, items: [{ title: 'Private link', url: 'https://example.test/private' }] }
  assert.ok((await request.put('/api/spaces/1/shortcuts', { data: change })).ok())
  assert.equal((await request.put('/api/spaces/1/shortcuts', { data: change })).status(), 409)
  const space = await create('/api/spaces', { name: '独立空间' })
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  const loaded = []
  page.on('request', r => { if (r.url().includes('/audit') || r.url().includes('audit-center')) loaded.push(r.url()) })
  await page.goto('/?space=1')
  await button(page, '空间审计').first().waitFor()
  assert.deepEqual(loaded, [])
  await button(page, '空间审计').first().click()
  const panel = page.getByRole('region', { name: '空间审计', exact: true })
  const entries = panel.locator('details')
  await entries.nth(1).waitFor()
  assert.ok(!(await panel.textContent()).includes('Private link'))
  await page.setViewportSize({ width: 320, height: 600 })
  await entries.first().locator('summary').click()
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
  await button(panel, '更多筛选条件').click()
  await panel.getByLabel('操作人编号').fill('1')
  await chooseOption(panel.getByRole('combobox', { name: '结果', exact: true }), 'success')
  await button(panel, '查询').click()
  await entries.nth(1).waitFor({ state: 'detached' })
  await entries.first().locator('summary').click()
  await button(panel, '查看同一请求').click()
  await button(panel, '导出 CSV').waitFor()
  await panel.getByLabel('请求编号', { exact: true }).waitFor()
  assert.ok(await panel.getByLabel('请求编号', { exact: true }).inputValue())
  const saved = page.waitForEvent('download')
  await button(panel, '导出 CSV').click()
  const csv = await readFile(await (await saved).path(), 'utf8')
  assert.match(csv, /space.shortcuts.update,success/)
  assert.doesNotMatch(csv, /rejected|private/i)
  await chooseOption(page.getByRole('combobox', { name: '要修改的空间', exact: true }), space.id)
  await panel.getByText('此范围内还没有审计记录').waitFor()
  assert.equal(await entries.count(), 0)
  await page.goto('/?settings=audit')
  const system = page.getByRole('region', { name: '操作审计', exact: true })
  const days = system.getByLabel('保留天数')
  await days.waitFor()
  assert.equal(await days.inputValue(), '180')
  await days.fill('60')
  await button(system, '预览清理').click()
  await button(system, '确认保留并清理').waitFor()
  await days.fill('30')
  assert.equal(await button(system, '确认保留并清理').count(), 0)
  await button(system, '预览清理').click()
  await button(system, '确认保留并清理').click()
  await system.getByText('保留期已更新').waitFor()
  await system.locator('summary').filter({ hasText: '调整审计保留期' }).waitFor()
  assert.ok(await system.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
  assert.ok((await request.post('/api/logout')).ok())
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await system.locator('details').waitFor({ state: 'detached' })
  assert.equal(await days.count(), 0)
})

test('a delayed audit download is discarded after workspace administrator access is revoked', async t => {
  const { request, browser, baseURL } = await testWorkspace(t)
  const inviter = await memberInviter(t, request, baseURL)
  const email = 'auditor@example.test'
  const password = 'admin test password'
  const { users } = await inviter.add({ name: '临时管理员', email, password })
  const user = users.find(entry => entry.email === email).id
  async function role(role) {
    assert.ok((await request.post('/api/admin', { data: { user, action: 'role', role } })).ok())
  }
  await role('admin')
  assert.ok((await request.post('/api/admin/audit/export?userId=1')).ok())
  const context = await browser.newContext({ baseURL })
  assert.ok((await context.request.post('/api/login', { data: { email, password } })).ok())
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.goto('/?settings=audit')
  await page.locator('.audit-center details').first().waitFor()
  let downloaded = false
  page.on('download', () => { downloaded = true })
  await page.route('**/api/admin/audit/export?*', async route => {
    const response = await route.fetch()
    assert.ok(response.ok())
    await role('member')
    await route.fulfill({ response })
  }, { times: 1 })
  await button(page, '导出 CSV').click()
  await page.getByRole('alert').filter({ hasText: '无法确认审计权限' }).waitFor()
  assert.equal(await page.locator('.audit-center').count(), 0)
  assert.equal(downloaded, false)
})

test('paging keeps one export for the original filters and supports restore and mail actions', async t => {
  const { context, request } = await testWorkspace(t)
  for (let i = 0; i < 51; i++) assert.ok((await request.post('/api/admin/audit/export?userId=1')).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  await tab.goto('/?settings=audit')
  const panel = tab.getByRole('region', { name: '操作审计', exact: true })
  const download = button(panel, '导出 CSV')
  const fetched = Promise.withResolvers()
  const release = Promise.withResolvers()
  await tab.route('**/api/admin/audit/export?*', async route => {
    const response = await route.fetch()
    fetched.resolve()
    await release.promise
    await route.fulfill({ response })
  }, { times: 1 })
  await download.click()
  await fetched.promise
  await button(panel, '加载更多').click()
  await panel.locator('details').nth(50).waitFor()
  const stillRunning = await download.isDisabled()
  const saved = tab.waitForEvent('download')
  release.resolve()
  const csv = await readFile(await (await saved).path(), 'utf8')
  assert.ok(stillRunning)
  assert.equal(csv.split('audit.export,success').length - 1, 51)
  for (const key of ['backup.restore', 'backup.mail.resume', 'backup.mail.discard']) {
    await chooseOption(panel.getByRole('combobox', { name: '动作', exact: true }), key)
    const next = tab.waitForRequest(r => new URL(r.url()).searchParams.get('action') === key)
    await button(panel, '查询').click()
    await next
    await panel.getByText('没有符合条件的记录').waitFor()
  }
})

test('space audit filters and identifies the template modified by the administrator', async t => {
  const { context, request } = await testWorkspace(t)
  const draft = { name: '工作周报', title: '周报', body: '本周进展', fields: [] }
  const saved = await request.put('/api/spaces/1/templates', { data: { userId: 1, action: 'draft', draft } })
  assert.ok(saved.ok(), await saved.text())
  const { id } = await saved.json()
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.goto('/?settings=space-audit')
  const panel = tab.getByRole('region', { name: '空间审计', exact: true })
  await button(panel, '更多筛选条件').click()
  await chooseOption(panel.getByRole('combobox', { name: '对象类型', exact: true }), 'template')
  const filtered = tab.waitForResponse(res => res.url().includes('/api/spaces/1/audit?') && res.url().includes('objectType=template'))
  await button(panel, '查询').click()
  assert.equal((await filtered).status(), 200)
  await panel.getByText('页面模板 #' + id, { exact: true }).waitFor()
  assert.match(await panel.locator('details').innerText(), /保存模板草稿/)
  const savedCSV = tab.waitForEvent('download')
  await button(panel, '导出 CSV').click()
  const csv = await readFile(await (await savedCSV).path(), 'utf8')
  assert.ok(csv.includes('template,' + id + ',space.templates.draft,success'), csv)
  assert.doesNotMatch(csv, /本周进展/)
})

test('workspace group actions and space permission changes have scoped filters and translated summaries', async t => {
  const { context, request, create } = await testWorkspace(t)
  assert.ok((await request.post('/api/admin', { data: { action: 'group', name: 'Private label' } })).ok())
  await enableSharing(request)
  const doc = await create('/api/pages', { space: 1, title: 'Private title' })
  assert.ok((await request.put('/api/pages/' + doc.id + '/share', { data: { descendants: false } })).ok())
  const settings = '/api/spaces/1/attachment-index'
  const { revision, spaceRevision } = await (await request.get(settings)).json()
  assert.ok((await request.post(settings, { data: {
    action: 'space-exclude', userId: 1, spaceId: 1, revision, spaceRevision, exclusions: 'Private-*.log',
  } })).ok())
  const stale = { name: 'Private trash confirmation', password: 'navigation test password' }
  assert.equal((await request.post('/api/admin/space-trash/empty', { data: stale })).status(), 409)
  assert.ok((await request.put('/api/pages/' + doc.id + '/permissions', { data: { defaultRole: 'none' } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  for (const [route, action, object, label] of [
    ['audit', 'group.create', 'group', '创建用户组'],
    ['audit', 'space.empty', 'workspace', '清空空间回收站'],
    ['space-audit', 'share.page', 'page', '分享页面变更'],
    ['space-audit', 'page.permissions', 'page', '修改页面权限'],
    ['space-audit', 'attachment.index.space-exclude', 'space', '修改空间附件排除规则'],
  ]) {
    await tab.goto('/?settings=' + route)
    const panel = tab.locator('.audit-center')
    await button(panel, '更多筛选条件').click()
    await chooseOption(panel.getByRole('combobox', { name: '动作', exact: true }), action)
    await chooseOption(panel.getByRole('combobox', { name: '对象类型', exact: true }), object)
    const filtered = tab.waitForResponse(res => new URL(res.url()).searchParams.get('action') === action)
    await button(panel, '查询').click()
    assert.equal((await filtered).status(), 200)
    await panel.locator('summary strong').filter({ hasText: label }).waitFor()
    assert.equal(await panel.locator('summary strong').innerText(), label)
    await panel.locator('summary').click()
    assert.doesNotMatch(await panel.innerText(), /Private|navigation test password/)
    if (action === 'share.page') assert.ok((await panel.innerText()).includes('root:' + doc.id + ',decision:published'))
  }
})
