import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import en from '../web/locales/en.js'
import tw from '../web/locales/zh-TW.js'

const click = (root, name) => root.getByRole('button', { name, exact: true }).click()
const field = (root, name) => root.getByLabel(name, { exact: true })
const modal = (tab, name) => tab.getByRole('dialog', { name, exact: true })
const fits = async root => assert.ok(await root.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
const pagePath = '/api/spaces/1/templates'
const directoryPath = '/api/spaces/1/directory-templates'

async function update(request, path, data) {
  const response = await request.put(path, { data: { userId: 1, ...data } })
  assert.ok(response.ok(), await response.text())
  return response.json()
}

async function publish(request, path, draft) {
  const { id, revision } = await update(request, path, { action: 'draft', draft })
  return update(request, path, { action: 'publish', id, revision })
}

test('page and directory copies require review before insertion, with receipts and independent starter libraries', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await publish(request, pagePath, { name: 'Local secret', title: '{{project}} report', body: 'Report by {{user}}',
    fields: [{ label: 'project', default: 'Secret default', limit: 30, required: true }] })
  await publish(request, directoryPath, { name: 'Local folder', nodes: [
    { title: 'Delivery', tags: 'Secret tag' }, { depth: 1, pageId: page.id, version: page.version, optional: true },
  ] })
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  await tab.setViewportSize({ width: 320, height: 568 })
  const errors = []
  tab.on('pageerror', err => errors.push(err.message))
  for (const [language, dictionary, directory, accept] of [
    ['zh-CN', {}, false, true], ['en', en, true, true], ['zh-TW', tw, false, false],
  ]) {
    const tr = key => dictionary[key] || key
    const title = 'Approved ' + language
    const audience = /工作区管理员审核|Workspace admins can review|工作區管理員審核/
    const manage = tr(directory ? '管理目录模板' : '管理页面模板')
    const origin = modal(tab, manage)
    const queue = modal(tab, tr('管理空间模板'))
    const picker = modal(tab, tr('从模板创建'))
    const open = async () => {
      await tab.goto('/?space=1')
      await click(tab, tr('从模板创建'))
      await click(picker, manage)
    }
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    await open()
    await click(origin, tr('提交副本'))
    await field(origin, tr('副本名称')).fill(title)
    await click(origin, tr('预览副本'))
    const confirm = origin.getByRole('button', { name: tr('确认提交副本'), exact: true })
    assert.equal(await confirm.isDisabled(), true)
    assert.equal(await origin.getByText(audience).count(), 1)
    assert.match(await origin.innerText(), /Report by \{\{user\}\}/)
    assert.doesNotMatch(await origin.innerText(), /Secret default|Secret tag/)
    await fits(origin)
    await origin.getByRole('checkbox').check()
    await field(origin, tr('副本名称')).fill(title + ' changed')
    assert.equal(await confirm.count(), 0)
    await field(origin, tr('副本名称')).fill(title)
    await click(origin, tr('预览副本'))
    await origin.getByRole('checkbox').check()
    await confirm.click()
    await origin.getByRole('status').getByText(tr('待审核'), { exact: true }).waitFor()

    await tab.goto('/?space=1')
    await click(tab, tr('新建空间'))
    await field(tab, tr('空间名称')).fill('Team ' + language)
    await click(tab, tr('选择空间模板'))
    await click(picker, tr('管理空间模板'))
    await click(queue, tr('审核模板副本'))
    for (let i = 0; i < 2; i++) {
      const refreshed = tab.waitForResponse(response => response.url().includes('/api/template-submissions?') && response.request().method() === 'GET')
      await click(queue, tr('刷新'))
      await refreshed
      await queue.locator('.template-picker:not([inert])').waitFor()
      assert.equal(await queue.getByRole('button', { name: title, exact: true }).count(), 1)
    }
    await click(queue, title)
    await queue.getByText('Report by {{user}}', { exact: true }).waitFor()
    assert.equal(await queue.getByText(audience).count(), 1)
    assert.doesNotMatch(await queue.innerText(), /Local secret|Secret default|Secret tag|Local folder/)
    await fits(queue)
    await click(queue, tr(accept ? '通过审核' : '拒绝副本'))
    const outcome = tr(accept ? '已通过' : '已拒绝')
    await queue.getByRole('status').getByText(outcome, { exact: true }).waitFor()
    await click(queue, tr('返回模板列表'))
    await click(queue, tr('新建空间模板'))
    await field(queue, tr('模板名称')).fill(title)
    await field(queue, tr('页面标题')).fill('Home')
    await click(queue, tr('添加已通过的副本'))
    if (accept) {
      await click(queue, title)
      await click(queue, tr('作为起始模板添加'))
      await queue.getByText(tr(directory ? '起始目录模板' : '起始页面模板'), { exact: true }).waitFor()
      assert.equal(await field(queue, tr('模板名称')).last().inputValue(), title)
      assert.equal(await queue.locator('.template-starter textarea').last().inputValue(), 'Report by {{user}}')
      assert.equal(await field(queue, tr('默认值')).last().inputValue(), '')
      await fits(queue)
      await click(queue, tr('保存模板草稿'))
      await click(queue, tr('发布空间模板'))
      await queue.getByText(tr('已发布'), { exact: true }).waitFor()
      await click(queue, tr('关闭'))
      await click(picker, title)
      await click(picker, tr('预览创建内容'))
      await click(picker, tr('确认创建'))
      await tab.getByRole('heading', { name: 'Team ' + language }).waitFor()
      const space = (await (await request.get('/api/spaces')).json()).find(row => row.name === 'Team ' + language)
      const path = directory ? 'directory-templates' : 'templates'
      const installed = await request.get('/api/spaces/' + space.id + '/' + path + '?userId=1')
      assert.deepEqual((await installed.json()).map(row => row.name), [title])
    } else {
      await queue.getByRole('button', { name: 'Approved en', exact: true }).waitFor()
      assert.equal(await queue.getByRole('button', { name: title, exact: true }).count(), 0)
    }
    await open()
    await click(origin, tr('我的提交'))
    await origin.getByText(title, { exact: true }).waitFor()
    await origin.getByText(outcome, { exact: true }).waitFor()
    await fits(origin)
  }
  assert.deepEqual(errors, [])
})

test('a deactivated publication clears the open submission on focus, retaining only the manually entered name', async t => {
  const { request, context } = await testWorkspace(t)
  const { id, revision } = await publish(request, pagePath, { name: 'Internal', title: 'Release', body: 'Confidential text' })
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  await click(modal(tab, '从模板创建'), '管理页面模板')
  const origin = modal(tab, '管理页面模板')
  await click(origin, '提交副本')
  await field(origin, '副本名称').fill('User input')
  await click(origin, '预览副本')
  await origin.getByText('Confidential text', { exact: true }).waitFor()
  await update(request, pagePath, { action: 'disable', id, revision })
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await origin.getByRole('alert').waitFor()
  assert.doesNotMatch(await origin.innerHTML(), /Confidential text|Release|确认提交副本/)
  assert.equal(await origin.locator('input').inputValue(), 'User input')
})

test('receipt refresh replaces empty and paginated results', async t => {
  const { context, request } = await testWorkspace(t)
  const { id, version } = await publish(request, pagePath, { name: 'Manual', title: 'Procedure' })
  const tab = await context.newPage()
  tab.setDefaultTimeout(7000)
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  await click(modal(tab, '从模板创建'), '管理页面模板')
  const manager = modal(tab, '管理页面模板')
  await click(manager, '我的提交')
  await manager.getByText('暂无记录').waitFor()
  const endpoint = '/api/spaces/1/template-submissions'
  for (let i = 0; i < 51; i++) {
    const data = { id, version, kind: 'page', scope: 'workspace', name: 'Copy ' + i }
    const { token } = await update(request, endpoint, { ...data, action: 'preview' })
    await update(request, endpoint, { ...data, action: 'submit', token, confirmed: true })
  }
  const oldest = manager.getByText('Copy 0', { exact: true })
  await click(manager, '刷新')
  await manager.getByText('Copy 50').waitFor()
  assert.equal(await manager.getByText('暂无记录').count(), 0)
  assert.equal(await oldest.count(), 0)
  await click(manager, '加载更多')
  await oldest.waitFor()
  assert.equal(await manager.getByText('待审核', { exact: true }).count(), 51)
  await click(manager, '刷新')
  await manager.getByRole('button', { name: '加载更多' }).waitFor()
  assert.equal(await oldest.count(), 0)
  assert.equal(await manager.getByText('待审核', { exact: true }).count(), 50)
})

test('a delayed preview cannot restore text after the publication is disabled', async t => {
  const { context, request } = await testWorkspace(t)
  const { id, revision } = await publish(request, pagePath, { name: 'Internal', title: 'Release', body: 'Delayed content' })
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  const sent = Promise.withResolvers()
  const resume = Promise.withResolvers()
  await tab.route('**/api/spaces/1/template-submissions', async route => {
    const response = await route.fetch()
    sent.resolve()
    await resume.promise
    await route.fulfill({ response })
  })
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  await click(modal(tab, '从模板创建'), '管理页面模板')
  const manager = modal(tab, '管理页面模板')
  await click(manager, '提交副本')
  await field(manager, '副本名称').fill('External')
  await click(manager, '预览副本')
  await sent.promise
  await update(request, pagePath, { action: 'disable', id, revision })
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await manager.getByRole('alert').waitFor()
  const late = tab.waitForResponse(res => res.url().endsWith('/template-submissions') && res.request().method() === 'PUT')
  resume.resolve()
  assert.equal((await late).status(), 200)
  await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
  assert.doesNotMatch(await manager.innerHTML(), /Delayed content|Release|确认提交副本/)
  assert.equal(await manager.locator('input').inputValue(), 'External')
})

test('approved page copies immediately refresh existing root and starter folder bindings without losing edits', async t => {
  const { context, request } = await testWorkspace(t)
  const { id, version } = await publish(request, pagePath, { name: 'Local', title: 'Report', body: 'New body' })
  const endpoint = '/api/spaces/1/template-submissions'
  const source = { id, version, kind: 'page', scope: 'workspace', name: 'Approved page' }
  const { token } = await update(request, endpoint, { action: 'preview', ...source })
  const sent = await update(request, endpoint, { action: 'submit', ...source, token, confirmed: true })
  const review = await (await request.get('/api/template-submissions?userId=1&id=' + sent.id)).json()
  await update(request, '/api/template-submissions', { action: 'approve', id: sent.id, token: review.token })
  await update(request, '/api/space-templates', { action: 'draft', draft: {
    name: 'Team draft', nodes: [{ title: 'Root' }, { title: 'Second root' }],
    starterPages: [{ name: 'Original', title: 'Existing page' }],
    starterDirectories: [{ name: 'Folder', nodes: [{ title: 'Folder root' }, { depth: 1, title: 'Child' }] }],
  } })
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  await tab.goto('/?space=1')
  await click(tab, '新建空间')
  await field(tab, '空间名称').fill('Example')
  await click(tab, '选择空间模板')
  await click(modal(tab, '从模板创建'), '管理空间模板')
  const editor = modal(tab, '管理空间模板')
  await click(editor, 'Team draft')
  const bindings = editor.getByRole('combobox', { name: '绑定页面模板' })
  const titles = editor.locator('.template-node input[name=title]')
  await titles.first().fill('Unsaved root')
  await titles.last().fill('Unsaved child')
  await bindings.nth(1).selectOption({ label: 'Original' })
  await bindings.nth(2).selectOption({ label: 'Original' })
  await click(editor, '添加已通过的副本')
  await click(editor, 'Approved page')
  await click(editor, '作为起始模板添加')
  await editor.locator('input[name=name][value="Approved page"]').waitFor()
  assert.equal(await bindings.locator('option').filter({ hasText: 'Approved page' }).count(), 4)
  assert.equal(await titles.first().inputValue(), 'Unsaved root')
  assert.equal(await titles.last().inputValue(), 'Unsaved child')
  assert.deepEqual(await bindings.locator('option:checked').allTextContents(), ['自行填写正文', 'Original', 'Original', '自行填写正文'])
  await bindings.first().selectOption({ label: 'Approved page' })
  await bindings.last().selectOption({ label: 'Approved page' })
  await click(editor, '保存模板草稿')
  await editor.getByText('草稿预览', { exact: true }).waitFor()
  assert.deepEqual(await bindings.locator('option:checked').allTextContents(), ['Approved page', 'Original', 'Original', 'Approved page'])
})
