import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'

const button = (root, name) => root.getByRole('button', { name, exact: true })
const click = (root, name) => button(root, name).click()

async function formalPage(workspace) {
  const { request, create } = workspace
  const page = await create('/api/pages', { title: 'Report source', space: 1 })
  const path = '/api/pages/' + page.id
  const saved = await request.post(path + '/files', { multipart: { file: {
    name: 'report.txt', mimeType: 'text/plain', buffer: Buffer.from('report'),
  } } })
  assert.ok(saved.ok(), await saved.text())
  const { url } = await saved.json()
  const html = '<table><tbody><tr><td><p><strong>Weekly</strong></p></td></tr></tbody></table>' +
    '<ul data-type="taskList"><li data-type="taskItem" data-checked="true"><p>Follow up</p></li></ul>' +
    '<p><a href="' + url + '">report.txt</a></p>'
  const response = await request.put(path, { data: { title: page.title, html, epoch: page.epoch, revision: page.revision } })
  assert.ok(response.ok(), await response.text())
  return { ...page, url }
}

test('capture, edit and use a rich template in each language without transferring original file links', async t => {
  const workspace = await testWorkspace(t)
  const { context, request, create } = workspace
  const source = await formalPage(workspace)
  const other = await create('/api/spaces', { name: 'Destination' })
  const tab = await context.newPage()
  tab.setDefaultTimeout(6500)
  for (const [language, saveAs, manage, label, save, publish, published, close, open, from, preview, attachments, confirm] of [
    ['zh-CN', '另存为页面模板', '管理页面模板', '模板名称', '保存模板草稿', '发布页面模板', '已发布', '关闭', '从模板创建', '模板来源空间', '预览创建内容', '1 个附件', '确认创建'],
    ['zh-TW', '另存為頁面範本', '管理頁面範本', '範本名稱', '儲存範本草稿', '發布頁面範本', '已發佈', '關閉', '從範本建立', '範本來源空間', '預覽建立內容', '1 個附件', '確認建立'],
    ['en', 'Save as page template', 'Manage page templates', 'Template name', 'Save template draft', 'Publish page template', 'Published', 'Close', 'Create from template', 'Template source space', 'Preview content', '1 attachment', 'Confirm creation'],
  ]) {
    const name = 'Weekly ' + language
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    await tab.setViewportSize({ width: 1180, height: 800 })
    await tab.goto('/?page=' + source.id)
    await tab.locator('.desktop-document-more').click()
    await tab.getByRole('menuitem', { name: saveAs, exact: true }).click()
    const editor = tab.getByRole('dialog', { name: manage })
    await editor.waitFor()
    await editor.getByLabel(label, { exact: true }).fill(name)
    const cell = editor.locator('[contenteditable=true] td strong')
    await cell.waitFor()
    assert.doesNotMatch(await editor.innerText(), /###/)
    await cell.click()
    await cell.evaluate(node => window.getSelection().collapse(node.firstChild, node.textContent.length))
    await tab.keyboard.type(' {{space}}')
    await click(editor, save)
    await editor.locator('.template-preview td strong').waitFor()
    await click(editor, publish)
    await editor.getByText(published, { exact: true }).waitFor()
    await click(editor, close)
    await tab.setViewportSize({ width: 320, height: 640 })
    await tab.goto('/?space=' + other.id)
    await click(tab, open)
    const modal = tab.getByRole('dialog', { name: open })
    await modal.getByRole('combobox', { name: from, exact: true }).selectOption('1')
    await click(modal, name)
    await click(modal, preview)
    const block = modal.locator('.template-preview')
    await block.getByText(attachments, { exact: false }).waitFor()
    assert.equal(await block.locator('td strong').textContent(), 'Weekly Destination')
    assert.ok(await modal.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
    assert.doesNotMatch(await block.innerHTML(), /\/files\//)
    await click(modal, confirm)
    await tab.locator('.tiptap td strong').waitFor()
    const created = await (await request.get('/api/pages/' + new URL(tab.url()).searchParams.get('page'))).json()
    assert.equal(created.space, other.id)
    assert.ok(created.html.includes('data-checked="false"'))
    assert.ok(!created.html.includes(source.url))
    const url = created.html.match(/\/files\/[0-9a-f]{64}/)[0]
    assert.equal(await (await request.get(url)).text(), 'report')
  }
})

test('a folder template starts from a formal branch and keeps a rich child', async t => {
  const workspace = await testWorkspace(t)
  const { context, create, request } = workspace
  const source = await formalPage(workspace)
  const child = await create('/api/pages', { title: 'Steps', space: 1, parent: source.id })
  const childPath = '/api/pages/' + child.id
  const upload = await request.post(childPath + '/files', { multipart: { file: {
    name: 'steps.txt', mimeType: 'text/plain', buffer: Buffer.from('steps'),
  } } })
  assert.ok(upload.ok(), await upload.text())
  const { url } = await upload.json()
  const changed = await request.put(childPath, { data: {
    title: child.title, html: '<p><a href="' + url + '">steps</a></p>',
  } })
  assert.ok(changed.ok(), await changed.text())
  const rootPath = '/api/pages/' + source.id
  const root = await (await request.get(rootPath)).json()
  const linked = await request.put(rootPath, { data: {
    title: root.title, epoch: root.epoch, revision: root.revision,
    html: root.html + '<p><span data-page-ref="' + child.id + '"></span></p>',
  } })
  assert.ok(linked.ok(), await linked.text())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5500)
  await tab.goto('/?page=' + source.id)
  await tab.locator('.desktop-document-more').click()
  await tab.getByRole('menuitem', { name: '另存为目录模板', exact: true }).click()
  const editor = tab.getByRole('dialog', { name: '管理目录模板' })
  const titles = editor.getByLabel('页面标题', { exact: true })
  await titles.last().waitFor()
  assert.equal(await titles.count(), 2)
  assert.equal(await titles.last().inputValue(), 'Steps')
  await titles.first().fill('Published tree')
  await editor.getByLabel('可选分支', { exact: true }).check()
  assert.doesNotMatch(await editor.innerText(), /null|undefined/)
  await click(editor, '保存模板草稿')
  await editor.locator('.template-preview summary').first().click()
  await editor.locator('.template-preview td strong').waitFor()
  await click(editor, '发布目录模板')
  await editor.getByText('已发布', { exact: true }).waitFor()
  await click(editor, '关闭')
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  const modal = tab.getByRole('dialog', { name: '从模板创建' })
  await click(modal, 'Report source')
  const count = modal.locator('output')
  assert.match(await count.innerText(), /2 个附件.*11 B/)
  await modal.getByLabel('Steps', { exact: true }).uncheck()
  assert.match(await count.innerText(), /1 个附件.*6 B/)
  await modal.getByText('有链接指向未选中的分支，请重新勾选。').waitFor()
  await modal.getByLabel('Steps', { exact: true }).check()
  await click(modal, '预览创建内容')
  await modal.getByText('将创建 2 个页面').waitFor()
  await modal.locator('.template-preview td strong').waitFor()
  await click(modal, '确认创建')
  await tab.locator('.tiptap td strong').waitFor()
})

const pageLibrary = '/api/spaces/1/templates'
const treeLibrary = '/api/spaces/1/directory-templates'

async function publishTemplate(request, path, draft, current = {}) {
  const change = async (action, { id, revision }, draft) => {
    const res = await request.put(path, { data: { action, id, revision, userId: 1, draft } })
    assert.ok(res.ok(), await res.text())
    return res.json()
  }
  return change('publish', await change('draft', current, draft))
}

async function privateTemplate(t, rich = false) {
  const { context, create, request } = await testWorkspace(t)
  const source = await create('/api/pages', { title: 'Restricted source', space: 1 })
  const draft = { name: 'Private template', source: source.id, title: 'Private title', rich,
    body: rich ? '<table><tbody><tr><td><p><strong>Private body {{Work}}</strong></p></td></tr></tbody></table>' : 'Private body {{Work}}',
    fields: [{ label: 'Work', limit: 30, default: 'Private default' }] }
  const published = await publishTemplate(request, pageLibrary, draft)
  await publishTemplate(request, treeLibrary, { name: 'Private folder', nodes: [{ source: source.id, title: source.title, body: 'Step' }] })
  const tab = await context.newPage()
  tab.setDefaultTimeout(4400)
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  const picker = tab.getByRole('dialog', { name: '从模板创建' })
  await button(picker, draft.name).waitFor()
  const focus = () => tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  async function restrict() {
    const res = await request.put('/api/pages/' + source.id + '/permissions', { data: { restricted: true, defaultRole: 'none', grants: [] } })
    assert.ok(res.ok(), await res.text())
    await focus()
  }
  async function select() {
    await click(picker, draft.name)
    await picker.getByLabel('Work', { exact: true }).fill('Typed')
    await click(picker, '预览创建内容')
    await button(picker, '确认创建').waitFor()
  }
  return { request, picker, tab, restrict, draft, published, focus, select }
}

test('focus reconciles the open picker and management list after a source is restricted', async t => {
  const { picker, tab, restrict } = await privateTemplate(t)
  await button(picker, 'Private folder').waitFor()
  await click(picker, '管理页面模板')
  const manager = tab.getByRole('dialog', { name: '管理页面模板' })
  await button(manager, 'Private template').waitFor()
  await restrict()
  await manager.getByText('Private template').waitFor({ state: 'detached' })
  await tab.locator('dialog.template-catalog').getByText(/Private template|Private folder/).first().waitFor({ state: 'detached' })
  assert.ok(await button(manager, '新建页面模板').isVisible())
})

test('a binding that lost access disappears while a manager keeps typed edits', async t => {
  const { picker, tab, restrict } = await privateTemplate(t)
  await click(picker, '管理目录模板')
  const manager = tab.getByRole('dialog', { name: '管理目录模板' })
  await click(manager, '新建目录模板')
  await manager.getByLabel('模板名称').fill('Typed folder')
  const binding = manager.getByRole('combobox', { name: '绑定页面模板' })
  await binding.selectOption({ label: 'Private template · v2' })
  await restrict()
  await manager.locator('option').filter({ hasText: 'Private template' }).waitFor({ state: 'detached' })
  assert.doesNotMatch(await manager.innerHTML(), /Private template/)
  assert.equal(await manager.getByLabel('模板名称').inputValue(), 'Typed folder')
})

test('a republished version invalidates visible private defaults but keeps typed input', async t => {
  const { request, picker, select, published, draft, focus } = await privateTemplate(t)
  await select()
  await publishTemplate(request, pageLibrary, { ...draft, name: 'Changed' }, published)
  await focus()
  await picker.getByRole('alert').waitFor()
  assert.doesNotMatch(await picker.innerHTML(), /Private/)
  assert.equal(await picker.locator('input').inputValue(), 'Typed')
})

for (const denialFirst of [true, false]) test('a committed receipt survives a permission refresh, denial first = ' + denialFirst, async t => {
  const { tab, picker, select, focus } = await privateTemplate(t)
  await select()
  const committed = Promise.withResolvers()
  const check = Promise.withResolvers()
  const releaseCheck = Promise.withResolvers()
  const releaseReceipt = Promise.withResolvers()
  await tab.route('**/api/templates', async route => {
    const response = await route.fetch()
    committed.resolve(response.status())
    await releaseReceipt.promise
    await route.fulfill({ response })
  })
  await tab.route('**/api/spaces/1/templates?*', async route => {
    if (route.request().method() !== 'HEAD') return route.continue()
    check.resolve()
    await releaseCheck.promise
    await route.fulfill({ status: 404 })
  })
  try {
    await click(picker, '确认创建')
    assert.equal(await committed.promise, 201)
    await focus()
    await check.promise
    if (denialFirst) {
      releaseCheck.resolve()
      await picker.getByRole('alert').waitFor()
      releaseReceipt.resolve()
    } else {
      const received = tab.waitForResponse('**/api/templates')
      releaseReceipt.resolve()
      await received
      await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      releaseCheck.resolve()
    }
    await tab.getByText('内容已创建，当前权限已变化。').waitFor()
    assert.equal(new URL(tab.url()).searchParams.get('page'), null)
    assert.doesNotMatch(await picker.innerHTML(), /Private/)
    assert.equal(await picker.locator('input').inputValue(), 'Typed')
  } finally {
    releaseCheck.resolve()
    releaseReceipt.resolve()
  }
})

test('captured directory metadata retains source protection after a body rebind', async t => {
  const { context, create, request } = await testWorkspace(t)
  const source = await create('/api/pages', { space: 1, title: 'Captured title' })
  await publishTemplate(request, pageLibrary, { name: 'Reusable neutral body', title: 'Other', body: 'Blank' })
  const tab = await context.newPage()
  tab.setDefaultTimeout(4500)
  await tab.goto('/?page=' + source.id)
  await tab.locator('.desktop-document-more').click()
  await tab.getByRole('menuitem', { name: '另存为目录模板', exact: true }).click()
  const manager = tab.getByRole('dialog', { name: '管理目录模板' })
  await click(manager, '保存模板草稿')
  await manager.getByText('草稿预览').waitFor()
  await click(manager, '关闭')
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  const picker = tab.getByRole('dialog', { name: '从模板创建' })
  await click(picker, '管理目录模板')
  await click(manager, 'Captured title')
  await manager.getByRole('combobox', { name: '绑定页面模板' }).selectOption({ label: 'Reusable neutral body · v2' })
  await click(manager, '保存模板草稿')
  await click(manager, '发布目录模板')
  await manager.getByText('已发布', { exact: true }).waitFor()
  const result = await request.put('/api/pages/' + source.id + '/permissions', { data: { restricted: true, defaultRole: 'none', grants: [] } })
  assert.ok(result.ok(), await result.text())
  const catalog = await request.get(treeLibrary + '?userId=1')
  assert.deepEqual(await catalog.json(), [])
})

test('an open manager loses source metadata while retaining the explicitly entered replacement title', async t => {
  const { picker, tab, restrict } = await privateTemplate(t)
  await click(picker, '管理页面模板')
  const manager = tab.getByRole('dialog', { name: '管理页面模板' })
  await click(manager, 'Private template')
  await manager.getByLabel('页面标题', { exact: true }).fill('Typed title')
  await restrict()
  await manager.getByRole('alert').waitFor()
  assert.doesNotMatch(await manager.innerHTML(), /Private/)
  assert.equal(await manager.locator('input').inputValue(), 'Typed title')
})

test('a slow permission check cannot block a successful receipt or trigger late navigation', async t => {
  const { tab, picker, select, focus } = await privateTemplate(t)
  await select()
  const committed = Promise.withResolvers()
  const check = Promise.withResolvers()
  const releaseCheck = Promise.withResolvers()
  const releaseReceipt = Promise.withResolvers()
  await tab.route('**/api/templates', async route => {
    const response = await route.fetch()
    committed.resolve(response.status())
    await releaseReceipt.promise
    await route.fulfill({ response })
  })
  await tab.route('**/api/spaces/1/templates?*', async route => {
    if (route.request().method() !== 'HEAD') return route.continue()
    check.resolve()
    await releaseCheck.promise
    await route.fulfill({ status: 200 })
  })
  try {
    await click(picker, '确认创建')
    assert.equal(await committed.promise, 201)
    await focus()
    await check.promise
    releaseReceipt.resolve()
    await picker.getByText('内容已创建。', { exact: true }).waitFor({ timeout: 2500 })
    assert.ok(await button(picker, '关闭').isEnabled())
    assert.doesNotMatch(await picker.innerHTML(), /Private/)
    assert.equal(await picker.locator('input').inputValue(), 'Typed')
    const late = tab.waitForResponse(response => response.url().includes(pageLibrary) && response.request().method() === 'HEAD')
    releaseCheck.resolve()
    await late
    await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    assert.equal(new URL(tab.url()).searchParams.get('page'), null)
    assert.ok(await picker.isVisible())
  } finally {
    releaseCheck.resolve()
    releaseReceipt.resolve()
  }
})

test('a manager that stayed in the directory list opens a draft with fresh binding choices', async t => {
  const { picker, tab, restrict } = await privateTemplate(t)
  await click(picker, '管理目录模板')
  const manager = tab.getByRole('dialog', { name: '管理目录模板' })
  await button(manager, 'Private folder').waitFor()
  await restrict()
  await manager.getByText('Private folder').waitFor({ state: 'detached' })
  await click(manager, '新建目录模板')
  assert.doesNotMatch(await manager.innerHTML(), /Private template/)
})

test('a creator without upload keeps the form on focus after excluding an optional file branch', async t => {
  const workspace = await testWorkspace(t)
  const { request, browser, baseURL } = workspace
  const source = await formalPage(workspace)
  const captured = await (await request.get(pageLibrary + '?userId=1&rich=1&source=' + source.id)).json()
  const page = await publishTemplate(request, pageLibrary, captured.draft)
  await publishTemplate(request, pageLibrary, { name: 'Literal path', title: 'Examples', rich: true, body: '<p>Locate /files/ here</p>' })
  await publishTemplate(request, treeLibrary, { name: 'Optional files', nodes: [
    { title: 'Root' }, { title: 'Files', depth: 1, optional: true },
    { title: 'Record', pageId: page.id, version: page.version, depth: 2, tags: 'files' },
  ] })
  const inviter = await memberInviter(t, request, baseURL)
  const account = { email: 'optional-files@example.test', password: 'optional file coverage' }
  const { users } = await inviter.add({ ...account, name: 'Creator' })
  const settings = async data => {
    const response = await request.post('/api/spaces/1/settings', { data })
    assert.ok(response.ok(), await response.text())
    return response.json()
  }
  const { sets } = await settings({ action: 'set', name: 'No uploads', abilities: ['create', 'copy', 'download'] })
  await settings({ action: 'space', name: '知识库', defaultRole: 'set:' + sets[0].id })
  const member = await browser.newContext({ baseURL })
  assert.ok((await member.request.post('/api/login', { data: account })).ok())
  await inviteSpace(request, member.request, 1, users.find(u => u.email === account.email).id)
  const tab = await member.newPage()
  tab.setDefaultTimeout(4900)
  await tab.goto('/?space=1')
  await click(tab, '从模板创建')
  const picker = tab.getByRole('dialog', { name: '从模板创建' })
  await click(picker, 'Literal path')
  await click(picker, '预览创建内容')
  await picker.getByText('Locate /files/ here').waitFor()
  const literal = tab.waitForResponse(res => res.url().includes(pageLibrary) && res.request().method() === 'HEAD')
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  assert.equal((await literal).status(), 200)
  await click(picker, '重新选择模板')
  await click(picker, 'Optional files')
  await picker.locator('input[name=name]').fill('Typed')
  await picker.getByLabel('Files', { exact: true }).uncheck()
  const checked = tab.waitForResponse(res => res.url().includes(treeLibrary) && res.request().method() === 'HEAD')
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  assert.equal((await checked).status(), 200)
  assert.equal(await picker.locator('input[name=name]').inputValue(), 'Typed')
  await click(picker, '预览创建内容')
  await picker.getByText('将创建 1 个页面').waitFor()
})

async function appendText(tab, field, value) {
  await field.focus()
  await field.evaluate(node => node.setSelectionRange(node.value.length, node.value.length))
  await tab.keyboard.insertText(value)
}

test('revocation recovers only live additions to a partial title, default and plain body', async t => {
  const { picker, tab, restrict } = await privateTemplate(t)
  await click(picker, '管理页面模板')
  const manager = tab.getByRole('dialog', { name: '管理页面模板' })
  await click(manager, 'Private template')
  await appendText(tab, manager.getByLabel('页面标题', { exact: true }), ' extra')
  await appendText(tab, manager.locator('textarea'), 'A12')
  await tab.keyboard.press('Backspace')
  await tab.keyboard.press('Backspace')
  await appendText(tab, manager.getByLabel('默认值', { exact: true }), ' suffix')
  await restrict()
  await manager.getByRole('alert').waitFor()
  assert.deepEqual(await manager.locator('input,textarea').evaluateAll(nodes => nodes.map(node => node.value)), [' extra', 'A', ' suffix'])
})

test('revocation retains rich pasted text and removes deleted text inside a table', async t => {
  const { picker, tab, restrict } = await privateTemplate(t, true)
  await click(picker, '管理页面模板')
  const manager = tab.getByRole('dialog', { name: '管理页面模板' })
  await click(manager, 'Private template')
  const cell = manager.locator('[contenteditable=true] td strong')
  await cell.click()
  await cell.evaluate(node => window.getSelection().collapse(node.firstChild, node.textContent.length))
  await tab.keyboard.insertText('OneDEL')
  for (let i = 0; i < 3; i++) await tab.keyboard.press('Backspace')
  await cell.evaluate(node => {
    const clipboardData = new DataTransfer()
    clipboardData.setData('text/plain', '粘贴')
    const paste = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(paste, 'clipboardData', { value: clipboardData })
    node.dispatchEvent(paste)
  })
  assert.match(await manager.locator('[contenteditable=true]').innerText(), /One粘贴/)
  await restrict()
  await manager.getByRole('alert').waitFor()
  assert.equal(await manager.locator('input,textarea').inputValue(), 'One粘贴')
})

test('revocation never echoes the original default in a partially edited creation field', async t => {
  const { picker, tab, restrict } = await privateTemplate(t)
  await click(picker, 'Private template')
  await appendText(tab, picker.getByLabel('Work', { exact: true }), ' suffix')
  await restrict()
  await picker.getByRole('alert').waitFor()
  assert.equal(await picker.locator('input').inputValue(), ' suffix')
})
