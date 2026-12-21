import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'

const click = (root, name) => root.getByRole('button', { name, exact: true }).click()
const input = (root, name) => root.getByLabel(name, { exact: true })
const modal = (tab, name) => tab.getByRole('dialog', { name, exact: true })
const fits = async root => assert.ok(await root.evaluate(node => node.scrollWidth <= node.clientWidth + 1))

async function publish(editor, kind) {
  await click(editor, '保存模板草稿')
  await editor.getByText('草稿预览', { exact: true }).waitFor()
  await fits(editor)
  await click(editor, '发布' + kind)
  await editor.getByText('已发布', { exact: true }).waitFor()
  await click(editor, '关闭')
}

test('a directory binds a page version, reorders optional branches and reuses one value on mobile', async t => {
  const { context, request } = await testWorkspace(t)
  const endpoint = '/api/spaces/1/templates'
  const saved = await request.put(endpoint, { data: { userId: 1, action: 'draft', draft: {
    name: '诊断', title: '{{系统}} 检查', body: '检查 {{系统}}', fields: [{ label: '系统', limit: 50, required: true }],
  } } })
  const { id, revision } = await saved.json()
  const published = await request.put(endpoint, { data: { userId: 1, action: 'publish', id, revision } })
  assert.ok(published.ok(), await published.text())
  const tab = await context.newPage()
  tab.setDefaultTimeout(6500)
  await tab.setViewportSize({ width: 320, height: 568 })
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  const picker = modal(tab, '从模板创建')
  await click(picker, '管理目录模板')
  const editor = modal(tab, '管理目录模板')
  await click(editor, '新建目录模板')
  assert.doesNotMatch(await editor.innerText(), /null|undefined/)
  await input(editor, '模板名称').fill('每周检查')
  const title = input(editor, '页面标题')
  await title.first().fill('{{系统}} 周报')
  await click(editor, '添加子页面')
  await editor.getByRole('combobox', { name: '绑定页面模板' }).last().selectOption({ label: '诊断 · v2' })
  assert.equal(await input(editor, '模板正文').last().isVisible(), false)
  await editor.getByRole('button', { name: '添加子页面' }).first().click()
  await title.last().fill('测试')
  await input(editor, '可选分支').last().check()
  await editor.getByRole('button', { name: '上移', exact: true }).last().click()
  assert.equal(await title.nth(1).inputValue(), '测试')
  await editor.getByRole('button', { name: '添加子页面' }).nth(1).click()
  await title.nth(2).fill('测试报告')
  await publish(editor, '目录模板')
  await click(picker, '每周检查')
  await input(picker, '系统').fill('园区')
  assert.equal(await input(picker, '园区 周报').count(), 1)
  const report = input(picker, '测试报告')
  await input(picker, '测试').uncheck()
  assert.equal(await report.isChecked(), false)
  await input(picker, '测试').check()
  assert.equal(await report.isChecked(), true)
  await input(picker, '测试').uncheck()
  await picker.getByText('预计 2 个页面').waitFor()
  await click(picker, '预览创建内容')
  await picker.getByText('检查 园区', { exact: true }).waitFor()
  assert.doesNotMatch(await picker.locator('.template-preview').innerText(), /测试/)
  assert.doesNotMatch(await picker.textContent(), /null|undefined/)
  await fits(picker)
  await click(picker, '确认创建')
  await tab.locator('.tiptap').getByText('园区 检查', { exact: true }).waitFor()
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  await click(picker, '管理目录模板')
  await click(editor, '每周检查')
  await click(editor, '停用目录模板')
  await editor.getByText('已停用', { exact: true }).waitFor()
  for (const [language, open, manage, create, heading] of [
    ['en', 'Create from template', 'Manage folder templates', 'New folder template', 'Page structure'],
    ['zh-TW', '從範本建立', '管理目錄範本', '建立目錄範本', '頁面結構'],
  ]) {
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    await tab.goto('/?space=1')
    await click(tab, open)
    await click(modal(tab, open), manage)
    await click(modal(tab, manage), create)
    await modal(tab, manage).getByText(heading, { exact: true }).waitFor()
    await fits(modal(tab, manage))
  }
})

test('a workspace admin authors starters and creates a private independent space', async t => {
  const { context, request } = await testWorkspace(t)
  const tab = await context.newPage()
  tab.setDefaultTimeout(6500)
  await tab.goto('/?space=1')
  await click(tab, '新建空间')
  await input(tab, '空间名称').fill('研发组')
  await click(tab, '选择空间模板')
  const picker = modal(tab, '从模板创建')
  await click(picker, '管理空间模板')
  const editor = modal(tab, '管理空间模板')
  await click(editor, '新建空间模板')
  await input(editor, '模板名称').fill('新团队')
  await input(editor, '页面标题').fill('{{项目}} 首页')
  await input(editor, '标签').fill('手册,常用')
  await click(editor, '添加变量')
  await input(editor, '变量名称').fill('项目')
  await input(editor, '默认值').fill('默认项目')
  await click(editor, '添加起始页面模板')
  await input(editor, '模板名称').last().fill('日报')
  await input(editor, '页面标题').last().fill('{{date}} 记录')
  await input(editor, '模板正文').last().fill('进度汇总')
  await click(editor, '添加起始目录模板')
  await input(editor, '模板名称').last().fill('会议')
  await input(editor, '页面标题').last().fill('例会')
  await editor.getByRole('combobox', { name: '绑定页面模板' }).last().selectOption({ label: '日报' })
  await tab.setViewportSize({ width: 320, height: 608 })
  await publish(editor, '空间模板')
  await click(picker, '新团队')
  assert.equal(await input(picker, '项目').inputValue(), '默认项目')
  await input(picker, '项目').fill('云服务')
  await click(picker, '预览创建内容')
  const preview = picker.locator('.template-preview')
  await preview.getByText('云服务 首页', { exact: false }).waitFor()
  assert.match(await preview.innerText(), /日报/)
  assert.match(await preview.innerText(), /会议/)
  assert.match(await preview.innerText(), /手册,常用/)
  assert.doesNotMatch(await picker.textContent(), /null|undefined/)
  await fits(picker)
  await click(picker, '确认创建')
  await tab.getByRole('heading', { name: '研发组' }).waitFor()
  const created = (await (await request.get('/api/spaces')).json()).find(space => space.name === '研发组')
  assert.equal(created.visibility, 'private')
  assert.equal(created.defaultRole, 'view')
  assert.equal(created.sharing, false)
  for (const [library, name] of [['templates', '日报'], ['directory-templates', '会议']]) {
    const result = await request.get(`/api/spaces/${created.id}/${library}?userId=1&manage`)
    assert.deepEqual((await result.json()).map(row => row.name), [name])
  }
})

test('a member sees only published space templates and loses private preview data when creation access is revoked', async t => {
  const { request, browser, baseURL } = await testWorkspace(t)
  const inviter = await memberInviter(t, request, baseURL)
  const account = { email: 'templates@example.test', password: 'space template test' }
  await inviter.add({ ...account, name: '空间创建者' })
  const path = '/api/space-templates'
  const draft = { name: '内部资料', fields: [{ label: '项目', limit: 30, default: '内部项目' }], nodes: [{ title: '内部标题', body: '{{项目}}' }] }
  const saved = await request.put(path, { data: { userId: 1, action: 'draft', draft } })
  assert.ok(saved.ok(), await saved.text())
  const { id, revision } = await saved.json()
  const published = await request.put(path, { data: { userId: 1, id, revision, action: 'publish' } })
  assert.ok(published.ok(), await published.text())
  const next = { ...draft, name: '未发布草稿' }
  assert.ok((await request.put(path, { data: { userId: 1, action: 'draft', id, revision: (await published.json()).revision, draft: next } })).ok())
  const context = await browser.newContext({ baseURL })
  assert.ok((await context.request.post('/api/login', { data: account })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(6500)
  await tab.goto('/')
  await tab.getByRole('button', { name: '新建空间', exact: true }).first().click()
  await input(tab, '空间名称').fill('新空间')
  await click(tab, '选择空间模板')
  const picker = modal(tab, '从模板创建')
  await picker.getByText('内部资料', { exact: true }).waitFor()
  assert.doesNotMatch(await picker.textContent(), /管理空间模板|未发布草稿/)
  await click(picker, '内部资料')
  await input(picker, '项目').fill('手填内容')
  await click(picker, '预览创建内容')
  await picker.getByRole('button', { name: '确认创建' }).waitFor()
  const refocus = () => tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  const checked = tab.waitForResponse(res => res.url().includes(path) && res.request().method() === 'HEAD')
  await refocus()
  assert.equal((await checked).status(), 200)
  assert.equal(await input(picker, '项目').inputValue(), '手填内容')
  assert.ok((await request.put('/api/admin/space-creation', { data: { membersCanCreateSpaces: false } })).ok())
  await refocus()
  await picker.locator('.template-preview').waitFor({ state: 'detached' })
  assert.doesNotMatch(await picker.innerHTML(), /内部资料|内部标题|内部项目/)
  assert.equal(await picker.locator('input').inputValue(), '手填内容')
})

const pageLibrary = '/api/spaces/1/templates'
const directoryLibrary = '/api/spaces/1/directory-templates'
async function updateLibrary(request, path, draft, prior = {}, publish = true) {
  const save = async data => {
    const response = await request.put(path, { data: { userId: 1, ...data } })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const record = await save({ action: 'draft', id: prior.id, revision: prior.revision, draft })
  return publish ? save({ action: 'publish', id: record.id, revision: record.revision }) : record
}

async function openTemplates(context) {
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  return modal(tab, '从模板创建')
}

test('a changed binding is explicitly reselected in place without dropping unsaved work', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await updateLibrary(request, pageLibrary, { name: '公用记录', title: '记录', body: '旧版' })
  const draft = await updateLibrary(request, directoryLibrary, { name: '目录', nodes: [
    { title: '根页' }, { depth: 1, pageId: page.id, version: page.version },
  ] }, {}, false)
  const picker = await openTemplates(context)
  await click(picker, '管理目录模板')
  const editor = modal(picker.page(), '管理目录模板')
  await click(editor, '目录')
  const title = input(editor, '页面标题').first()
  await title.fill('尚未保存的标题')
  const binding = editor.getByRole('combobox', { name: '绑定页面模板' }).last()
  assert.match(await binding.locator(':checked').innerText(), /v2/)
  const latest = await updateLibrary(request, pageLibrary, { ...page.draft, body: '新版内容' }, page)
  await click(editor, '保存模板草稿')
  await editor.getByRole('alert').waitFor()
  await click(editor, '刷新页面模板版本')
  await binding.locator('option').filter({ hasText: '公用记录 · v4' }).waitFor({ state: 'attached' })
  assert.equal(await title.inputValue(), '尚未保存的标题')
  assert.match(await binding.locator(':checked').innerText(), /重新选择/)
  assert.equal(await binding.evaluate(element => element.validity.valid), false)
  await click(editor, '保存模板草稿')
  const current = () => request.get(directoryLibrary + '?userId=1&edit=' + draft.id).then(res => res.json())
  assert.equal((await current()).revision, draft.revision)
  await binding.selectOption({ label: '公用记录 · v4' })
  await click(editor, '保存模板草稿')
  await editor.getByText('草稿预览', { exact: true }).waitFor()
  const saved = await current()
  assert.equal(saved.draft.nodes[0].title, '尚未保存的标题')
  assert.equal(saved.draft.nodes[1].pageId, page.id)
  assert.equal(saved.draft.nodes[1].version, latest.version)
  assert.match(saved.preview.pages[1].html, /新版内容/)
})

test('a directory library error does not hide available custom page templates', async t => {
  const { context, request } = await testWorkspace(t)
  await updateLibrary(request, pageLibrary, { name: '可用记录', title: '记录标题' })
  await context.route('**/api/spaces/1/directory-templates?*', route => route.fulfill({ status: 500, json: { error: '目录暂不可用' } }))
  const picker = await openTemplates(context)
  await picker.getByRole('alert').waitFor()
  await click(picker, '可用记录')
  await click(picker, '预览创建内容')
  await picker.getByText('记录标题', { exact: true }).waitFor()
})

test('a creator without properties can omit the tagged branch and retry with their inputs intact', async t => {
  const { request, browser, baseURL } = await testWorkspace(t)
  const inviter = await memberInviter(t, request, baseURL)
  const account = { email: 'folder-creator@example.test', password: 'folder creation test' }
  const { users } = await inviter.add({ ...account, name: '目录创建者' })
  const settings = async data => {
    const response = await request.post('/api/spaces/1/settings', { data })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const { sets } = await settings({ action: 'set', name: '仅可创建', abilities: ['create'] })
  await settings({ action: 'space', name: '知识库', defaultRole: 'set:' + sets[0].id })
  const member = await browser.newContext({ baseURL })
  assert.ok((await member.request.post('/api/login', { data: account })).ok())
  await inviteSpace(request, member.request, 1, users.find(u => u.email === account.email).id)
  await updateLibrary(request, directoryLibrary, { name: '项目报告', fields: [{ label: '系统', limit: 30, required: true }],
    nodes: [{ title: '{{系统}} 报告' }, { title: '测试记录', depth: 1, tags: '测试', optional: true }] })
  const picker = await openTemplates(member)
  await click(picker, '项目报告')
  await input(picker, '系统').fill('园区')
  await click(picker, '预览创建内容')
  await picker.getByRole('alert').waitFor()
  assert.match(await picker.getByRole('alert').innerText(), /修改标题和标签/)
  assert.equal(await input(picker, '系统').inputValue(), '园区')
  await input(picker, '测试记录').uncheck()
  await click(picker, '预览创建内容')
  await picker.getByText('将创建 1 个页面').waitFor()
  const created = picker.page().waitForResponse(res => res.url().endsWith('/api/templates') && res.status() === 201)
  await click(picker, '确认创建')
  const { root } = await (await created).json()
  const result = await (await member.request.get('/api/pages/' + root)).json()
  assert.equal(result.title, '园区 报告')
  assert.doesNotMatch(result.html, /测试记录/)
})

test('sibling drag preserves descendant order and depth in the saved directory draft', async t => {
  const { context, request } = await testWorkspace(t)
  const record = await updateLibrary(request, directoryLibrary, { name: '交付', nodes: [
    { title: '项目' }, { title: '测试', depth: 1 }, { title: '计划', depth: 2 }, { title: '结果', depth: 2 },
    { title: '设计', depth: 1 }, { title: '架构', depth: 2 },
  ] }, {}, false)
  const picker = await openTemplates(context)
  await click(picker, '管理目录模板')
  const editor = modal(picker.page(), '管理目录模板')
  await click(editor, '交付')
  const branch = name => editor.locator('form').getByText(name, { exact: true })
  await branch('测试').click()
  await branch('设计').click()
  await branch('设计').dragTo(branch('测试'))
  await click(editor, '保存模板草稿')
  await editor.getByText('草稿预览', { exact: true }).waitFor()
  const saved = await (await request.get(directoryLibrary + '?userId=1&edit=' + record.id)).json()
  assert.deepEqual(saved.draft.nodes.map(node => [node.title, node.depth]), [
    ['项目', 0], ['设计', 1], ['架构', 2], ['测试', 1], ['计划', 2], ['结果', 2],
  ])
})

async function pendingLibrary(t) {
  const { context, request } = await testWorkspace(t)
  await updateLibrary(request, pageLibrary, {
    name: '受限记录', title: '内部标题', body: '{{编号}} {{部门}}',
    fields: [{ label: '编号', limit: 30, default: '内部编号' }, { label: '部门', limit: 30, default: '内部部门' }],
  })
  const release = Promise.withResolvers()
  await context.route('**/api/spaces/1/directory-templates?*', async route => {
    await release.promise
    await route.fulfill({ status: 403, json: { error: '访问已撤销' } })
  })
  const picker = await openTemplates(context)
  await picker.getByRole('button', { name: '受限记录' }).waitFor()
  return { picker, tab: picker.page(), release: release.resolve }
}

const denyActiveDestination = tab => tab.route('**/api/spaces/1/templates?*', route =>
  route.request().method() === 'HEAD' ? route.fulfill({ status: 403 }) : route.continue())

test('a delayed directory denial after page template selection clears protected defaults and blocks a late preview', async t => {
  const { picker, tab, release } = await pendingLibrary(t)
  const previewReady = Promise.withResolvers()
  const resume = Promise.withResolvers()
  await tab.route('**/api/templates/preview', async route => {
    const response = await route.fetch()
    previewReady.resolve(response.status())
    await resume.promise
    await route.fulfill({ response })
  })
  try {
    await click(picker, '受限记录')
    await input(picker, '编号').fill('手填值')
    await click(picker, '预览创建内容')
    assert.equal(await previewReady.promise, 200)
    await denyActiveDestination(tab)
    release()
    await picker.getByRole('alert').waitFor()
    assert.equal(await picker.locator('.template-preview').count(), 0)
    const returned = tab.waitForResponse('**/api/templates/preview')
    resume.resolve()
    await returned
    await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    assert.doesNotMatch(await picker.innerHTML(), /受限记录|内部标题|内部编号|内部部门|确认创建/)
    assert.deepEqual(await picker.locator('input').evaluateAll(nodes => nodes.map(node => [node.value, node.defaultValue])), [['手填值', '']])
  } finally {
    release()
    resume.resolve()
  }
})

test('a delayed denial checks the active destination and preserves an authorized form', async t => {
  const { picker, tab, release } = await pendingLibrary(t)
  await click(picker, '受限记录')
  await input(picker, '编号').fill('手填值')
  const checked = tab.waitForResponse(res => res.url().includes(pageLibrary) && res.request().method() === 'HEAD')
  release()
  assert.equal((await checked).status(), 200)
  assert.equal(await input(picker, '编号').inputValue(), '手填值')
  assert.equal(await input(picker, '部门').inputValue(), '内部部门')
  await click(picker, '预览创建内容')
  await picker.getByText('手填值 内部部门', { exact: true }).waitFor()
  const errors = []
  tab.on('pageerror', err => errors.push(err.message))
  const next = Promise.withResolvers()
  await tab.route('**/api/spaces/1/directory-templates?*', async route => {
    await next.promise
    await route.fulfill({ status: 403, json: { error: '撤销' } })
  })
  await click(picker, '重新选择模板')
  await click(picker, '受限记录')
  await click(picker, '关闭')
  await picker.waitFor({ state: 'detached' })
  const returned = tab.waitForResponse(res => res.url().includes(directoryLibrary))
  next.resolve()
  await returned
  assert.equal(await tab.getByRole('dialog').count(), 0)
  assert.deepEqual(errors, [])
})

test('denial for the active picker closes an open template manager without reloading the library', async t => {
  const { picker, tab, release } = await pendingLibrary(t)
  await click(picker, '管理页面模板')
  const editor = modal(tab, '管理页面模板')
  await click(editor, '受限记录')
  await editor.getByRole('textbox', { name: '模板正文' }).waitFor()
  await denyActiveDestination(tab)
  release()
  await editor.waitFor({ state: 'detached' })
  await picker.getByRole('alert').waitFor()
  assert.doesNotMatch(await picker.textContent(), /受限记录|管理页面模板|管理目录模板/)
})

test('a focus check covers the current destination even under a still-authorized manager', async t => {
  const { context, request } = await testWorkspace(t)
  await updateLibrary(request, pageLibrary, { name: '受限记录', title: '敏感标题' })
  const picker = await openTemplates(context)
  await click(picker, '管理页面模板')
  const tab = picker.page()
  const editor = modal(tab, '管理页面模板')
  await click(editor, '受限记录')
  await editor.getByRole('textbox', { name: '模板正文' }).waitFor()
  await tab.route('**/api/spaces/1/templates?*', route =>
    route.request().method() === 'HEAD' && route.request().url().includes('parent=0')
      ? route.fulfill({ status: 403 }) : route.continue())
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await editor.waitFor({ state: 'detached' })
  assert.doesNotMatch(await picker.textContent(), /受限记录|管理页面模板|管理目录模板/)
})

test('a denied preview rechecks access even when the field was edited during the request', async t => {
  const { context, request } = await testWorkspace(t)
  await updateLibrary(request, pageLibrary, {
    name: '受限记录', title: '内部标题', fields: [{ label: '编号', limit: 30, default: '内部编号' }],
  })
  const picker = await openTemplates(context)
  await click(picker, '受限记录')
  const tab = picker.page()
  const release = Promise.withResolvers()
  await tab.route('**/api/templates/preview', async route => {
    await release.promise
    await route.fulfill({ status: 403, json: { error: '无权访问' } })
  })
  const submitted = tab.waitForRequest('**/api/templates/preview')
  await click(picker, '预览创建内容')
  await submitted
  await input(picker, '编号').fill('最后的输入')
  await denyActiveDestination(tab)
  release.resolve()
  await picker.getByRole('alert').waitFor()
  assert.doesNotMatch(await picker.innerHTML(), /受限记录|内部编号/)
  assert.equal(await picker.locator('input').inputValue(), '最后的输入')
})

for (const before of [true, false]) test('own saved revision survives a focus check begun ' + (before ? 'before' : 'during') + ' save', async t => {
  const { context, request } = await testWorkspace(t)
  const draft = await updateLibrary(request, directoryLibrary, { name: '管理目录', nodes: [{ title: '第一版' }] }, {}, false)
  const picker = await openTemplates(context)
  const tab = picker.page()
  await click(picker, '管理目录模板')
  const manager = modal(tab, '管理目录模板')
  await click(manager, '管理目录')
  await input(manager, '页面标题').fill('第二版')
  const focus = () => tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  const committed = Promise.withResolvers()
  const release = Promise.withResolvers()
  const started = Promise.withResolvers()
  const editing = req => req.method() === 'HEAD' && req.url().includes(directoryLibrary) && req.url().includes('edit=' + draft.id)
  await tab.route('**' + directoryLibrary + '*', async route => {
    if (route.request().method() === 'PUT') {
      const response = await route.fetch()
      committed.resolve(response.status())
      await release.promise
      return route.fulfill({ response })
    }
    if (editing(route.request())) {
      started.resolve()
      await committed.promise
    }
    return route.continue()
  })
  try {
    const checked = tab.waitForResponse(res => editing(res.request()))
    if (before) {
      await focus()
      await started.promise
    }
    await click(manager, '保存模板草稿')
    assert.equal(await committed.promise, 200)
    if (!before) await focus()
    await checked
    await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    assert.equal(await manager.getByRole('alert').isVisible(), false)
    const refreshed = tab.waitForResponse(res => editing(res.request()) && res.url().includes('revision=2'))
    release.resolve()
    await manager.getByText('草稿预览', { exact: true }).waitFor()
    assert.equal((await refreshed).status(), 200)
    assert.equal(await input(manager, '页面标题').inputValue(), '第二版')
  } finally {
    release.resolve()
    committed.resolve()
  }
})
