import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { chooseOption } from './select-controls.js'

test('batch tagging previews changed and unchanged pages, even with no owner, and never includes unchecked children', async t => {
  const { context, create, request } = await testWorkspace(t)
  const a = await create('/api/pages', { space: 1, title: '值班手册' })
  const b = await create('/api/pages', { space: 1, title: '发布清单' })
  const child = await create('/api/pages', { space: 1, parent: a.id, title: '普通子页' })
  const path = id => '/api/pages/' + id
  const tags = async id => (await (await request.get(path(id))).json()).tags
  assert.ok((await request.patch(path(b.id), { data: { tags: 'Dev Ops, 已发布' } })).ok())
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?space=1')
  await page.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = page.getByRole('dialog', { name: '维护中心' })
  const click = name => modal.getByRole('button', { name, exact: true }).click()
  await chooseOption(modal.getByRole('combobox', { name: '维护原因' }), 'missing')
  await click('查询')
  await page.setViewportSize({ width: 320, height: 568 })
  const select = async () => {
    for (const doc of [a, b]) await modal.getByRole('checkbox', { name: new RegExp(doc.title) }).check()
    assert.ok(await modal.getByRole('button', { name: '批量交接' }).isDisabled())
    await click('批量标签')
    await modal.getByRole('textbox', { name: '目标标签' }).fill('Dev Ops')
  }
  await select()
  await click('预览添加')
  await modal.getByText('无需修改', { exact: true }).waitFor()
  assert.doesNotMatch(await modal.innerText(), /普通子页/)
  assert.match(await modal.innerText(), /dev-ops/)
  assert.ok(await modal.evaluate(d => d.scrollWidth <= d.clientWidth + 1))
  assert.equal((await tags(a.id)) || '', '')
  assert.ok((await request.patch(path(b.id), { data: { title: '新版发布清单' } })).ok())
  await page.route('**/api/spaces/1/maintenance?*',
    route => route.fulfill({ status: 503, json: { error: '刷新失败' } }), { times: 1 })
  await click('确认添加标签')
  await modal.getByText(/请重新预览.*刷新失败/).waitFor()
  assert.doesNotMatch(await modal.innerText(), /值班手册|发布清单/)
  await click('查询')
  await modal.getByRole('button', { name: '新版发布清单', exact: true }).waitFor()
  assert.equal((await tags(a.id)) || '', '')
  b.title = '新版发布清单'
  for (const doc of [a, b]) assert.ok(await modal.getByRole('checkbox', { name: new RegExp(doc.title) }).isChecked())
  await select()
  await click('预览添加')
  await click('确认添加标签')
  await modal.getByText(/已更新 1 页的标签/).waitFor()
  assert.equal(await tags(a.id), 'dev-ops')
  assert.equal(await tags(b.id), 'Dev Ops, 已发布')
  assert.equal((await tags(child.id)) || '', '')
  await select()
  await click('预览移除')
  await click('确认移除标签')
  await modal.getByText(/已更新 2 页的标签/).waitFor()
  assert.equal((await tags(a.id)) || '', '')
  assert.equal(await tags(b.id), '已发布')
})
