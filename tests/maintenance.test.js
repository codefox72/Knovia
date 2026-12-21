import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { chooseOption } from './select-controls.js'

test('maintenance groups a page once, follows a filtered branch and clears on loss of access', async t => {
  const { context, create, request } = await testWorkspace(t)
  const root = await create('/api/pages', { space: 1, title: '运行手册' })
  const child = await create('/api/pages', { space: 1, parent: root.id, title: '每周检查' })
  await create('/api/pages', { space: 1, title: '不相关' })
  assert.ok((await request.patch('/api/pages/' + child.id, { data: { tags: '运维' } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  const open = () => tab.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = tab.getByRole('dialog', { name: '维护中心' })
  await tab.goto('/?space=1')
  await open()
  await modal.getByText('没有符合条件的页面').waitFor()
  await chooseOption(modal.getByRole('combobox', { name: '维护原因' }), 'all')
  await chooseOption(modal.getByRole('combobox', { name: '所在目录' }), root.id)
  await modal.getByLabel('标签', { exact: true }).fill('运维')
  await modal.getByRole('button', { name: '查询' }).click()
  const rows = modal.getByRole('listitem')
  await rows.first().waitFor()
  assert.equal(await rows.count(), 1)
  assert.match(await rows.innerText(), /未设负责人/)
  assert.match(await rows.innerText(), /正文为空/)
  await tab.setViewportSize({ width: 320, height: 568 })
  assert.ok(await modal.evaluate(n => n.scrollWidth <= n.clientWidth + 1))
  await rows.getByRole('button', { name: '每周检查', exact: true }).click()
  await tab.waitForURL('**/?page=' + child.id)
  await tab.setViewportSize({ width: 1200, height: 820 })
  await tab.goto('/?space=1')
  await open()
  await modal.getByText('没有符合条件的页面').waitFor()
  await tab.route('**/api/spaces/1/maintenance?*', route => route.fulfill({ status: 404, json: {} }))
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await modal.waitFor({ state: 'detached' })
})

test('a directory number selects beyond the first 50 choices and failed batches can be retried', async t => {
  const { context, create, request } = await testWorkspace(t)
  await create('/api/pages', { space: 1, title: '目录' })
  const [example] = await (await request.get('/api/pages?space=1&trash=0')).json()
  const page = await context.newPage()
  page.setDefaultTimeout(4000)
  const rows = []
  for (let i = 1; i <= 51; i++) {
    rows.push({ ...example, id: i, space: 1, title: '同名目录', parent: 0, tags: '' })
    rows.push({ ...example, id: i + 100, space: 1, title: '子项', parent: i, tags: '' })
  }
  await page.route('**/api/pages?space=1&trash=0', route => route.fulfill({ json: rows }))
  let attempts = 0
  await page.route('**/api/spaces/1/maintenance?*', route => {
    const params = new URL(route.request().url()).searchParams
    if (route.request().method() === 'HEAD') return route.fulfill({ status: 200 })
    if (params.get('directory') !== '51') return route.fulfill({ json: { items: [] } })
    if (params.get('cursor') && ++attempts === 1) return route.fulfill({ status: 503, json: { error: '稍后重试' } })
    return route.fulfill({ json: { items: [{ id: 151 - attempts, title: '已检查' + attempts,
      updated: 123, reasons: ['handover'] }], next: attempts ? 0 : 151 } })
  })
  await page.goto('/?space=1')
  await page.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = page.getByRole('dialog', { name: '维护中心' })
  await modal.getByLabel('搜索目录', { exact: true }).fill('#51')
  await chooseOption(modal.getByRole('combobox', { name: '所在目录' }), 51)
  await modal.getByRole('button', { name: '查询' }).click()
  const more = modal.getByRole('button', { name: '继续检查' })
  await more.click()
  await modal.getByText('稍后重试').waitFor()
  await more.click()
  await modal.getByText('已检查2').waitFor()
  assert.equal(await modal.getByRole('listitem').count(), 2)
})

test('unreadable files are reported separately from pages known to be empty', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(4500)
  await page.route('**/api/spaces/1/maintenance?*', route => route.fulfill({ json: { items: [
    { id: 1, title: '空白', updated: 123, reasons: ['empty'] },
    { id: 2, title: '文件异常', updated: 456, reasons: ['unavailable'] },
  ] } }))
  await page.goto('/?space=1')
  await page.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = page.getByRole('dialog', { name: '维护中心' })
  await chooseOption(modal.getByRole('combobox', { name: '维护原因' }), 'empty')
  await modal.getByRole('button', { name: '查询' }).click()
  await modal.getByText('文件异常', { exact: true }).waitFor()
  const status = await modal.getByRole('status').innerText()
  assert.match(status, /页面数 1/)
  assert.match(status, /无法检查正文 1 页/)
})

test('retrying handover refresh excludes disabled plans and discards pending checks after a filter change', async t => {
  const { context, create, request } = await testWorkspace(t)
  const docs = []
  for (const title of ['复核中', '停用计划']) {
    const p = await create('/api/pages', { space: 1, title })
    docs.push(p)
    assert.ok((await request.put('/api/pages/' + p.id + '/verification',
      { data: { userId: 1, ownerId: 1, action: 'assign', revision: 0 } })).ok())
  }
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?space=1')
  await page.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = page.getByRole('dialog', { name: '维护中心' })
  const reason = modal.getByRole('combobox', { name: '维护原因' })
  const query = () => modal.getByRole('button', { name: '查询' }).click()
  const check = p => modal.getByRole('checkbox', { name: new RegExp(p.title) })
  await chooseOption(reason, 'all')
  await query()
  for (const p of docs) await check(p).check()
  assert.ok((await request.put('/api/pages/' + docs[1].id + '/verification',
    { data: { userId: 1, action: 'disable', revision: 1 } })).ok())
  async function failOnce(message) {
    await page.route('**/api/spaces/1/maintenance?*',
      route => route.fulfill({ status: 503, json: { error: message } }), { times: 1 })
  }
  await failOnce('暂时不可用')
  await modal.getByRole('button', { name: '批量交接' }).click()
  await modal.getByText(/请重新预览.*暂时不可用/).waitFor()
  await failOnce('再次失败')
  await query()
  await modal.getByText(/再次失败/).waitFor()
  assert.doesNotMatch(await modal.innerText(), /复核中|停用计划/)
  await query()
  assert.ok(await check(docs[0]).isChecked())
  assert.ok(!await check(docs[1]).isChecked())
  await failOnce('查询失败')
  await query()
  await modal.getByText(/查询失败/).waitFor()
  await chooseOption(reason, 'pending')
  await query()
  assert.ok(!await check(docs[0]).isChecked())
})
