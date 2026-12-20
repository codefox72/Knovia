import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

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
