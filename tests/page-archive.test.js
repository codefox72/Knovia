import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { enableSharing, inviteSpace } from './space-access.js'
import { memberInviter } from './smtp-inbox.js'
import { chooseOption } from './select-controls.js'

const click = (root, name) => root.getByRole('button', { name, exact: true }).first().click()
test('page and branch previews, readonly links and maintenance work in all languages', async t => {
  const { context, create, request } = await testWorkspace(t, { basePath: '/wiki' })
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  const errors = []
  tab.on('pageerror', err => errors.push(err))
  for (const [language, archive, branch, confirm, restore, undo, center, reason, search, placeholder] of [
    ['zh-CN', '归档页面', '整个分支', '确认归档', '恢复归档', '确认恢复', '维护中心', '维护原因', '查询', '已归档的上级'],
    ['zh-TW', '封存頁面', '整個分支', '確認封存', '還原封存', '確認還原', '維護中心', '維護原因', '查詢', '已封存的上層頁面'],
    ['en', 'Archive page', 'Entire branch', 'Confirm archive', 'Restore from archive', 'Confirm restore', 'Maintenance center', 'Maintenance reason', 'Search', 'Archived parent'],
  ]) {
    assert.ok((await request.put('/wiki/api/account/preferences', { data: { theme: 'light', language } })).ok())
    const parent = await create('/wiki/api/pages', { space: 1, title: 'Archive ' + language })
    const child = await create('/wiki/api/pages', { space: 1, parent: parent.id, title: 'Child ' + language })
    await tab.setViewportSize({ width: 1200, height: 800 })
    await tab.goto('/wiki/?page=' + parent.id)
    await tab.locator('.document .editor-host .ProseMirror').waitFor()
    await tab.locator('.mode-switch').waitFor()
    const row = tab.locator('.tree-row').filter({ has: tab.locator('[data-page="' + parent.id + '"]') }).first()
    await row.hover()
    await row.locator('.tree-actions').click()
    await tab.getByText(archive, { exact: true }).first().click()
    const dialog = tab.getByRole('dialog', { name: archive })
    await dialog.getByText(parent.title, { exact: false }).first().waitFor()
    await dialog.getByRole('radio', { name: branch }).check()
    await dialog.getByText(child.title, { exact: false }).waitFor()
    await dialog.getByRole('radio').first().check()
    await dialog.getByText(child.title, { exact: false }).waitFor({ state: 'hidden' })
    await tab.setViewportSize({ width: 320, height: 620 })
    assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
    await click(dialog, confirm)
    await tab.locator('.document .archive-banner').waitFor()
    await tab.reload()
    assert.ok(await tab.locator('.archive-banner').evaluate(el =>
      parseFloat(getComputedStyle(el).paddingLeft) > 0 && el.scrollWidth <= el.clientWidth + 1))
    await tab.locator('.document .archive-banner').waitFor()
    assert.equal(await tab.locator('.editor-host .ProseMirror').getAttribute('contenteditable'), 'false')
    assert.equal(await tab.locator('.feedback-trigger:visible').count(), 0)
    await tab.setViewportSize({ width: 1200, height: 800 })
    await tab.goto('/wiki/?page=' + child.id)
    await tab.getByRole('button', { name: placeholder, exact: true }).first().waitFor()
    await tab.locator('.document .editor-host .ProseMirror').waitFor()
    await tab.locator('.mode-switch').waitFor()
    await tab.goto('/wiki/?space=1')
    await click(tab, center)
    const maintenance = tab.getByRole('dialog', { name: center })
    await chooseOption(maintenance.getByRole('combobox', { name: reason }), 'archived')
    await click(maintenance, search)
    await click(maintenance, parent.title)
    await tab.setViewportSize({ width: 320, height: 620 })
    await click(tab.locator('.document .archive-banner'), restore)
    await click(tab.getByRole('dialog', { name: restore }), undo)
    await tab.locator('.document .editor-host .ProseMirror').waitFor()
    await tab.locator('.mode-switch').waitFor()
    assert.equal(await tab.locator('.archive-banner').count(), 0)
  }
  assert.deepEqual(errors, [])
})

test('sharing requires approval and a stale preview cannot silently revoke a link', async t => {
  const { context, create, request } = await testWorkspace(t)
  await enableSharing(request)
  const p = await create('/api/pages', { space: 1, title: 'Shared page' })
  const path = '/api/pages/' + p.id
  const res = await request.put(path + '/share', { data: { expectedAbsent: true } })
  assert.equal(res.status(), 200)
  const { share } = await res.json()
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.goto('/?page=' + p.id)
  await tab.locator('.desktop-document-more').click()
  await tab.getByRole('menuitem', { name: '归档页面' }).click()
  const dialog = tab.getByRole('dialog', { name: '归档页面' })
  const submit = dialog.getByRole('button', { name: '确认归档' })
  const consent = dialog.getByRole('checkbox')
  await consent.waitFor()
  assert.doesNotMatch(await consent.locator('..').innerText(), /任务/)
  assert.ok(await submit.isDisabled())
  await consent.check()
  assert.ok((await request.patch(path, { data: { title: 'Revised title' } })).ok())
  await submit.click()
  await dialog.getByRole('button', { name: '重新预览' }).click()
  await dialog.getByText(/Revised title/).first().waitFor()
  assert.ok(await submit.isDisabled())
  assert.equal((await request.get('/api/public/' + share.token)).status(), 200)
  await consent.check()
  await submit.click()
  await tab.locator('.archive-banner').waitFor()
  assert.equal((await request.get('/api/public/' + share.token)).status(), 404)
})

test('trash warns about archived descendants and retained versions before purging', async t => {
  const { context, request, create } = await testWorkspace(t)
  const root = await create('/api/pages', { space: 1, title: 'Project' })
  const child = await create('/api/pages', { space: 1, parent: root.id, title: 'Manual' })
  const version = { userId: 1, current: child.revision, name: 'Release', retain: true }
  assert.ok((await request.put('/api/pages/' + child.id + '/history/label', { data: version })).ok())
  const path = '/api/spaces/1/archive'
  const data = { userId: 1, pageId: child.id }
  const { preview, expires } = await (await request.post(path + '/preview', { data })).json()
  assert.ok((await request.post(path, { data: { ...data, preview, expires, confirm: true } })).ok())
  assert.ok((await request.patch('/api/pages/' + root.id, { data: { deleted: true } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.goto('/?space=1&trash=1')
  await click(tab, '永久删除 Project')
  const dialog = tab.getByRole('dialog', { name: '永久删除页面' })
  await dialog.getByText(/已归档 1 页.*保留版本 1/).waitFor()
  await click(dialog, '永久删除')
  await dialog.waitFor({ state: 'detached' })
  assert.equal((await request.get('/api/pages/' + child.id)).status(), 404)
})

test('a lost parent requires a reviewed destination before leaving trash', async t => {
  const { context, request, create } = await testWorkspace(t, { basePath: '/wiki' })
  const url = '/wiki/api/pages'
  const old = await create(url, { space: 1, title: 'Original' })
  const dest = await create(url, { space: 1, title: 'Reviewed destination' })
  const orphan = await create(url, { space: 1, parent: old.id, title: 'Lost parent' })
  const path = '/wiki/api/spaces/1/archive'
  const data = { userId: 1, pageId: orphan.id }
  const { preview, expires } = await (await request.post(path + '/preview', { data })).json()
  assert.ok((await request.post(path, { data: { ...data, preview, expires, confirm: true } })).ok())
  assert.ok((await request.patch(url + '/' + orphan.id, { data: { deleted: true } })).ok())
  const purge = url + '/' + old.id + '/permanent'
  const plan = await (await request.get(purge)).json()
  assert.ok((await request.delete(purge, { data: { preview: plan.preview } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.setViewportSize({ width: 320, height: 620 })
  await tab.goto('/wiki/?page=' + orphan.id + '&trash=1')
  await click(tab, '恢复页面')
  const dialog = tab.getByRole('dialog', { name: '选择恢复位置' })
  await dialog.waitFor()
  const submit = dialog.getByRole('button', { name: '确认恢复' })
  assert.ok(await submit.isDisabled())
  await chooseOption(dialog.getByRole('combobox', { name: '上级页面' }), String(dest.id))
  await dialog.getByText(/作者.*管理员/).waitFor()
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
  assert.ok((await request.patch(url + '/' + dest.id, { data: { title: 'Renamed destination' } })).ok())
  await submit.click()
  await click(dialog, '重新预览')
  await dialog.getByText(/Renamed destination/).first().waitFor()
  assert.match(await dialog.getByRole('combobox', { name: '上级页面' }).innerText(), /Renamed destination/)
  await submit.click()
  await tab.locator('.archive-banner').waitFor()
  const result = await (await request.get(url + '/' + orphan.id)).json()
  assert.equal(result.parent, dest.id)
  assert.ok(result.archivedAt)
  assert.equal(result.writable, false)
})

async function personalShareWorkspace(t) {
  const { context, browser, request, baseURL } = await testWorkspace(t)
  await enableSharing(request)
  const email = 'chapter@example.test', password = 'temporary member passphrase'
  const inviter = await memberInviter(t, request, baseURL)
  const { users } = await inviter.add({ name: '作者乙', email, password })
  const member = await browser.newContext({ baseURL })
  assert.ok((await member.request.post('/api/login', { data: { email, password } })).ok())
  await inviteSpace(request, member.request, 1, users.find(u => u.email === email).id)
  assert.ok((await request.post('/api/spaces/1/settings', { data: { action: 'space', name: '知识库', defaultRole: 'edit' } })).ok())
  async function create(title, parent = 0) {
    const res = await member.request.post('/api/pages', { data: { space: 1, title, parent } })
    assert.equal(res.status(), 201)
    return res.json()
  }
  return { context, request, member, create }
}

test('restore previews the personal links that cannot silently read a moved chapter again', async t => {
  const { context, request, member, create } = await personalShareWorkspace(t)
  const book = await create('Book')
  const chapter = await create('Earlier chapter', book.id)
  const res = await member.request.put('/api/pages/' + book.id + '/share', { data: { expectedAbsent: true, descendants: true } })
  assert.equal(res.status(), 200)
  const { share } = await res.json()
  const publicPath = '/api/public/' + share.token + '/' + chapter.id
  assert.equal((await request.get(publicPath)).status(), 200)
  const path = '/api/pages/' + chapter.id
  assert.ok((await request.patch(path, { data: { parent: 0 } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.goto('/?page=' + chapter.id)
  await tab.locator('.desktop-document-more').click()
  await tab.getByRole('menuitem', { name: '归档页面' }).click()
  await click(tab.getByRole('dialog', { name: '归档页面' }), '确认归档')
  await click(tab.locator('.archive-banner'), '恢复归档')
  const modal = tab.getByRole('dialog', { name: '恢复归档' })
  await modal.getByText(/不会自动加入已有的 1 个个人分享链接/).waitFor()
  await click(modal, '确认恢复')
  await tab.locator('.archive-banner').waitFor({ state: 'detached' })
  assert.ok((await request.patch(path, { data: { parent: book.id } })).ok())
  assert.equal((await request.get(publicPath)).status(), 404)
})

test('a new personal link invalidates the destination preview and cannot expose an active branch', async t => {
  const { context, request, member, create } = await personalShareWorkspace(t)
  const old = await (await request.post('/api/pages', { data: { space: 1, title: 'Original parent' } })).json()
  const p = await create('Active branch', old.id)
  const c = await create('Archived child', p.id)
  const g = await create('Active child', p.id)
  const d = await create('Book')
  const s = await create('Already public', d.id)
  const path = '/api/spaces/1/archive'
  const data = { userId: 1, pageId: c.id }
  const { preview, expires } = await (await request.post(path + '/preview', { data })).json()
  assert.ok((await request.post(path, { data: { ...data, preview, expires, confirm: true } })).ok())
  assert.ok((await request.patch('/api/pages/' + p.id, { data: { deleted: true } })).ok())
  const purge = '/api/pages/' + old.id + '/permanent'
  const plan = await (await request.get(purge)).json()
  assert.ok((await request.delete(purge, { data: { preview: plan.preview } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.goto('/?page=' + p.id + '&trash=1')
  await click(tab, '恢复页面')
  const dialog = tab.getByRole('dialog', { name: '选择恢复位置' })
  await chooseOption(dialog.getByRole('combobox', { name: '上级页面' }), d.id)
  await dialog.getByText(/恢复后的权限.*Book/).waitFor()
  const response = await member.request.put('/api/pages/' + d.id + '/share', { data: { expectedAbsent: true, descendants: true } })
  assert.equal(response.status(), 200)
  const { share } = await response.json()
  async function checkScope() {
    const prefix = '/api/public/' + share.token + '/'
    assert.equal((await request.get(prefix + s.id)).status(), 200)
    for (const chapter of [p, c, g]) assert.equal((await request.get(prefix + chapter.id)).status(), 404)
  }
  await checkScope()
  await click(dialog, '确认恢复')
  await click(dialog, '重新预览')
  await dialog.getByText(/不会自动加入已有的 1 个个人分享链接/).waitFor()
  assert.equal((await member.request.get('/api/pages/' + p.id)).status(), 404)
  await click(dialog, '确认恢复')
  await dialog.waitFor({ state: 'detached' })
  assert.equal((await member.request.get('/api/pages/' + g.id)).status(), 200)
  await checkScope()
})
