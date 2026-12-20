import assert from 'node:assert/strict'
import { test } from 'node:test'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'
import { testWorkspace } from './test-workspace.js'

const block = 'kb-' + 'f'.repeat(32)
async function assign(request, page, user) {
  const html = '<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p data-knovia-block="' + block + '">File minutes</p></li></ul>'
  const response = await request.put('/api/pages/' + page.id, { data: { title: page.title, html, revision: page.revision, epoch: page.epoch, taskFormat: 1, taskChanges: [{ block, assignee: user }] } })
  assert.ok(response.ok(), await response.text())
  return response.json()
}

const count = (modal, n) => modal.locator('[data-dashboard-count]').getByText(String(n), { exact: true }).waitFor()

test('mobile dashboard restores its space and scope after following an assignment or notification in each language', async t => {
  const { context, request, create } = await testWorkspace(t)
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.setViewportSize({ width: 320, height: 690 })
  const failures = []
  tab.on('pageerror', err => failures.push(err.message))
  const [{ name }] = await (await request.get('/api/spaces')).json()
  const other = await create('/api/spaces', { name })
  const doc = await create('/api/pages', { space: other.id, title: '<img src=x> ' + 'Instructions'.repeat(10) })
  await assign(request, doc, 1)
  await assign(request, await create('/api/pages', { space: 1, title: 'Other minutes' }), 1)
  let loads = 0
  tab.on('request', req => { if (new URL(req.url()).pathname === '/api/dashboard') loads++ })
  for (const [language, name, pending] of [
    ['zh-CN', '我的工作台', '待我处理'], ['zh-TW', '我的工作台', '待我處理'], ['en', 'My dashboard', 'To do'],
  ]) {
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    loads = 0
    await tab.goto('/?space=1')
    await tab.locator('.mobile-nav-toggle').click()
    assert.equal(loads, 0)
    await tab.getByRole('button', { name, exact: true }).click()
    const modal = tab.getByRole('dialog', { name, exact: true })
    await count(modal, 2)
    await modal.getByRole('button', { name: new RegExp(pending), pressed: true }).waitFor()
    const select = modal.locator('select[name=dashboardSpace]')
    const options = await select.locator('option').allTextContents()
    assert.equal(new Set(options).size, 3)
    await select.selectOption(String(other.id))
    await count(modal, 1)
    assert.equal(await modal.locator('img').count(), 0)
    assert.doesNotMatch(await modal.innerText(), /Other minutes/)
    assert.ok(await modal.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
    await modal.getByRole('button', { name: /File minutes/ }).click()
    await tab.locator('.document[data-page="' + doc.id + '"] .block-link-target').waitFor()
    await tab.goBack()
    await count(modal, 1)
    assert.equal(await select.inputValue(), String(other.id))
    await modal.locator('[data-scope=recent]').click()
    await modal.locator('[data-kind=recent]').first().waitFor()
    if (language === 'en') {
      await modal.locator('[data-scope=unread]').click()
      await modal.getByRole('button', { name: /Instructions/ }).first().click()
      await tab.locator('.inbox-dialog .inbox-footer button.primary').click()
      await tab.locator('.document[data-page="' + doc.id + '"] .block-link-target').waitFor()
      await tab.goBack()
      await modal.locator('[data-scope=unread][aria-pressed=true]').waitFor()
      assert.equal(await select.inputValue(), String(other.id))
      await modal.locator('[data-scope=pending]').click()
      await count(modal, 1)
    }
    await tab.keyboard.press('Escape')
    await modal.waitFor({ state: 'detached' })
  }
  assert.deepEqual(failures, [])
})

async function withReader(t) {
  const workspace = await testWorkspace(t)
  const { request, browser, baseURL } = workspace
  const inviter = await memberInviter(t, request, baseURL)
  const account = { email: 'member@example.test', password: 'reader password', name: 'Reader' }
  const { users } = await inviter.add(account)
  const id = users.find(user => user.email === account.email).id
  const member = await browser.newContext({ baseURL })
  assert.ok((await member.request.post('/api/login', { data: account })).ok())
  await inviteSpace(request, member.request, 1, id)
  return { ...workspace, member, id }
}

test('reading all notices does not complete work and a stale row cannot open another user’s assignment', async t => {
  const { context, request, member, create, id } = await withReader(t)
  const first = await create('/api/pages', { space: 1, title: 'Private minutes' })
  const second = await create('/api/pages', { space: 1, title: 'Reassigned' })
  await assign(request, first, id)
  const assigned = await assign(request, second, id)
  const dashboard = await member.newPage()
  const inbox = await member.newPage()
  const manager = await context.newPage()
  for (const tab of [dashboard, inbox, manager]) tab.setDefaultTimeout(7000)
  await dashboard.goto('/')
  await dashboard.locator('[data-dashboard]').click()
  const modal = dashboard.locator('.personal-dashboard')
  await count(modal, 2)
  await inbox.goto('/')
  await inbox.locator('[data-notification-bell]').click()
  const mark = inbox.getByRole('button', { name: '全部标为已读' })
  await mark.click()
  await mark.waitFor({ state: 'hidden' })
  await dashboard.bringToFront()
  await modal.locator('[data-dashboard-refresh]').click()
  await modal.locator('[data-scope=unread]').click()
  await modal.getByText('暂无未读通知').waitFor()
  await modal.locator('[data-scope=pending]').click()
  await count(modal, 2)
  const report = dashboard.waitForResponse(res => res.url().endsWith('/tasks/feedback'))
  await modal.locator('[data-task-feedback]').first().click()
  const sent = await report
  assert.ok(sent.ok(), (await sent.text()) + ' ' + sent.request().postData())
  await modal.getByText('待编辑者确认').waitFor()
  await assign(manager.request, assigned, 1)
  await modal.getByRole('button', { name: /Reassigned/ }).click()
  await count(modal, 1)
  assert.doesNotMatch(await modal.innerText(), /Reassigned/)
  const revoke = await request.put('/api/pages/' + first.id + '/permissions', { data: { defaultRole: 'none' } })
  assert.ok(revoke.ok(), await revoke.text())
  await dashboard.evaluate(() => window.dispatchEvent(new Event('focus')))
  await count(modal, 0)
  assert.doesNotMatch(await modal.innerText(), /Private minutes/)
  const picker = modal.locator('select[name=dashboardSpace]')
  await picker.selectOption('1')
  const leave = await member.request.post('/api/spaces/1/participation', { data: { action: 'leave' } })
  assert.ok(leave.ok(), await leave.text())
  await dashboard.evaluate(() => window.dispatchEvent(new Event('focus')))
  await dashboard.locator('.home-view .home-results').waitFor()
  await count(modal, 0)
  assert.equal(await picker.inputValue(), '0')
  assert.equal(await picker.locator('option').count(), 1)
})

test('after mark all read, a second tab can still approve the only pending review and both counts drop once', async t => {
  const { context, request, member, create, id } = await withReader(t)
  const doc = await create('/api/pages', { space: 1, title: 'Review this' })
  const review = '/api/pages/' + doc.id + '/review'
  const submitted = await request.put(review, { data: {
    enabled: true, expectedSettingsRevision: 0, reviewer: 1, draftMemberIds: [id],
  } })
  assert.ok(submitted.ok(), await submitted.text())
  const { draft } = await (await member.request.post(review + '/draft')).json()
  const submit = await member.request.post(review + '/actions', { data: {
    draftId: draft.id, revision: draft.revision, action: 'submit',
  } })
  assert.ok(submit.ok(), await submit.text())
  const first = await context.newPage()
  const second = await context.newPage()
  for (const tab of [first, second]) {
    tab.setDefaultTimeout(7000)
    await tab.goto('/')
  }
  await first.locator('[data-notification-bell]').click()
  await first.getByRole('button', { name: '全部标为已读' }).click()
  await first.locator('.inbox-dialog [data-unread]').waitFor({ state: 'detached' })
  await first.keyboard.press('Escape')
  for (const tab of [first, second]) {
    await tab.locator('[data-dashboard]').click()
    await count(tab.locator('.personal-dashboard'), 1)
  }
  await second.locator('[data-kind=review]').getByRole('button', { name: /Review this/ }).click()
  await second.locator('.review-dialog').getByRole('button', { name: '同意并发布' }).click()
  await second.locator('.review-dialog').waitFor({ state: 'detached' })
  await count(second.locator('.personal-dashboard'), 0)
  await first.bringToFront()
  await first.locator('[data-dashboard-refresh]').click()
  await count(first.locator('.personal-dashboard'), 0)
  assert.equal((await (await request.get('/api/dashboard')).json()).count, 0)
})
