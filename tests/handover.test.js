import assert from 'node:assert/strict'
import { test } from 'node:test'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'
import { testWorkspace } from './test-workspace.js'
import { chooseOption } from './select-controls.js'

test('a manager previews only checked pages on mobile, retries a stale handover and the owner opens the summary', async t => {
  const { create, context, baseURL, browser, request } = await testWorkspace(t)
  const email = 'successor@example.test', password = 'handover-test-password'
  const inviter = await memberInviter(t, request, baseURL)
  const { users } = await inviter.add({ name: '新维护人', email, password })
  const user = users.find(x => x.email === email).id
  const guest = await browser.newContext({ baseURL })
  assert.ok((await guest.request.post('/api/login', { data: { email, password } })).ok())
  await inviteSpace(request, guest.request, 1, user)
  const a = await create('/api/pages', { space: 1, title: '手册甲' })
  // Force the first selection onto a different scan page.
  for (let i = 0; i < 48; i++) await create('/api/pages', { space: 1, title: '无计划' + i })
  const b = await create('/api/pages', { space: 1, title: '手册乙' })
  const disabled = await create('/api/pages', { space: 1, title: '已停用计划' })
  const deleted = await create('/api/pages', { space: 1, title: '即将删除' })
  const c = await create('/api/pages', { space: 1, title: '未选中的子页', parent: a.id })
  for (const p of [a, b, c, disabled, deleted]) {
    const path = '/api/pages/' + p.id
    const grant = await request.put(path + '/permissions', { data: { restricted: true, grants: [{ user, role: 'edit' }] } })
    assert.ok(grant.ok(), await grant.text())
    const assigned = await request.put(path + '/verification', { data: { userId: 1, action: 'assign', ownerId: 1, revision: 0 } })
    assert.ok(assigned.ok(), await assigned.text())
  }
  const feedback = await guest.request.post('/api/pages/' + b.id + '/feedback', {
    data: { userId: user, kind: 'incorrect', current: b.revision, epoch: b.epoch, note: '待处理的段落' },
  })
  assert.equal(feedback.status(), 200)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?space=1')
  await page.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const modal = page.getByRole('dialog', { name: '维护中心' })
  const click = name => modal.getByRole('button', { name, exact: true }).click()
  await chooseOption(modal.getByRole('combobox', { name: '维护原因' }), 'pending')
  await click('查询')
  await page.setViewportSize({ width: 320, height: 568 })
  await click('继续检查')
  await modal.getByText(a.title, { exact: true }).waitFor()
  const check = p => modal.getByRole('checkbox', { name: new RegExp(p.title) })
  assert.equal(await modal.getByRole('checkbox').count(), 5)
  for (const p of [a, b, disabled, deleted]) await check(p).check()
  await page.route('**/api/spaces/1/handover/candidates',
    route => route.fulfill({ status: 503, json: { error: '稍后重试' } }), { times: 1 })
  await click('批量交接')
  await modal.getByText('稍后重试').waitFor()
  await click('返回列表')
  assert.ok(await check(b).isChecked())
  const preview = async () => {
    await click('批量交接')
    await chooseOption(modal.getByRole('combobox', { name: '新负责人' }), user)
    await click('预览交接')
    await modal.getByRole('button', { name: '确认交接' }).waitFor()
    assert.match(await modal.innerText(), /新维护人/)
    assert.match(await modal.innerText(), /未解决的反馈 1 条/)
    assert.doesNotMatch(await modal.innerText(), /待处理的段落/)
    assert.doesNotMatch(await modal.innerText(), /未选中的子页/)
    assert.ok(await modal.evaluate(d => d.scrollWidth <= d.clientWidth + 1))
  }
  await preview()
  assert.ok((await request.patch('/api/pages/' + b.id, { data: { title: '新版手册乙' } })).ok())
  assert.ok((await request.patch('/api/pages/' + deleted.id, { data: { deleted: true } })).ok())
  assert.ok((await request.put('/api/pages/' + disabled.id + '/verification', {
    data: { userId: 1, action: 'disable', revision: 1 },
  })).ok())
  await page.route('**/api/spaces/1/maintenance?*selected=*',
    route => route.fulfill({ status: 503, json: { error: '补查失败' } }), { times: 1 })
  await click('确认交接')
  await modal.getByText(/请重新预览.*补查失败/).waitFor()
  assert.doesNotMatch(await modal.innerText(), /手册乙|即将删除/)
  assert.equal(await modal.getByRole('checkbox').count(), 0)
  await click('查询')
  await modal.getByRole('button', { name: '新版手册乙', exact: true }).waitFor()
  assert.equal(await modal.getByRole('button', { name: '新版手册乙', exact: true }).count(), 1)
  assert.equal(await modal.getByRole('button', { name: b.title, exact: true }).count(), 0)
  assert.doesNotMatch(await modal.innerText(), /已停用计划|即将删除/)
  assert.equal(await modal.getByRole('checkbox', { checked: true }).count(), 2)
  assert.ok(await check(a).isChecked())
  assert.ok(await check(b).isChecked())
  await click('查询')
  await modal.getByText(a.title, { exact: true }).waitFor()
  assert.ok(await check(a).isChecked())
  assert.ok(await check(b).isChecked())
  await preview()
  await modal.getByRole('region', { name: '批量交接' }).getByText(/新版手册乙/).waitFor()
  await click('确认交接')
  await modal.getByText(/已交接 2 页/).waitFor()
  assert.equal((await (await request.get('/api/pages/' + c.id + '/verification')).json()).ownerId, 1)
  const inbox = await guest.newPage()
  inbox.setDefaultTimeout(5000)
  await inbox.goto('/')
  await inbox.getByRole('button', { name: '通知', exact: true }).click()
  const first = Promise.withResolvers()
  const release = Promise.withResolvers()
  const returned = Promise.withResolvers()
  await inbox.route('**/api/notifications/pageVerification/*', async route => {
    const response = await route.fetch()
    first.resolve(await response.json())
    await release.promise
    await route.fulfill({ response })
    returned.resolve()
  }, { times: 1 })
  await inbox.getByRole('button', { name: /你已接手 2 页/ }).click()
  const detail = inbox.getByRole('dialog', { name: '通知详情' })
  try {
    assert.equal((await first.promise).Handover.length, 2)
    const revoke = await request.put('/api/pages/' + a.id + '/permissions', {
      data: { restricted: true, defaultRole: 'none', grants: [] },
    })
    assert.ok(revoke.ok(), await revoke.text())
    await inbox.evaluate(() => window.dispatchEvent(new Event('focus')))
    await detail.getByText('你已接手 1 页').waitFor()
  } finally {
    release.resolve()
  }
  await returned.promise
  await inbox.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
  assert.doesNotMatch(await detail.innerText(), /手册甲/)
  await detail.getByRole('button', { name: /未解决的反馈 1 条/ }).click()
  await inbox.getByRole('dialog', { name: '内容反馈' }).getByText('待处理的段落').waitFor()
  await inbox.keyboard.press('Escape')
  await inbox.getByRole('button', { name: '通知', exact: true }).click()
  await inbox.getByRole('button', { name: /你已接手 1 页/ }).click()
  await detail.getByRole('button', { name: /新版手册乙/ }).click()
  await inbox.waitForURL('**/?page=' + b.id)
  await inbox.getByRole('region', { name: '内容复核' }).getByRole('button', { name: '确认内容有效' }).waitFor()
})
