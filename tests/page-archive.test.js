import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { enableSharing } from './space-access.js'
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
