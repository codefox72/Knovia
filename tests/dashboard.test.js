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
  tab.on('request', req => {
    const url = new URL(req.url())
    if (url.pathname === '/api/dashboard' && url.searchParams.get('summary') !== '1') loads++
  })
  for (const [language, name, pending] of [
    ['zh-CN', '我的工作台', '待我处理'], ['zh-TW', '我的工作台', '待我處理'], ['en', 'My dashboard', 'To do'],
  ]) {
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    loads = 0
    await tab.goto('/?space=1')
    await tab.locator('.mobile-nav-toggle').click()
    await tab.locator('[data-dashboard] .pending-marker').getByText('2', { exact: true }).waitFor()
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

async function post(request, path, data) {
  const response = await request.post(path, { data })
  assert.ok(response.ok(), await response.text())
  return response.json()
}

async function openDashboard(context, width = 1150) {
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.setViewportSize({ width, height: 640 })
  await tab.goto('/?space=1')
  if (width < 700) await tab.locator('.mobile-nav-toggle').click()
  await tab.locator('[data-dashboard]').click()
  const modal = tab.locator('.personal-dashboard')
  const picker = modal.locator('select[name=dashboardSpace]')
  await picker.locator('option').first().waitFor({ state: 'attached' })
  return { tab, modal, picker }
}

const stale = '事项已处理或权限已变化。'
const expired = '这条通知已失效或你已无权查看。'

test('dashboard focuses the selected same-name space invite and manager invitation only', async t => {
  const { request, member, create, id } = await withReader(t)
  const first = await create('/api/spaces', { name: 'Minutes' })
  const chosen = await create('/api/spaces', { name: 'Minutes' })
  const invite = (space, action) => post(request, '/api/spaces/' + space.id + '/settings', { action, user: id })
  for (const kind of ['invite', 'manager']) {
    for (const space of [first, chosen]) await invite(space, kind)
    const { tab, modal, picker } = await openDashboard(member)
    await picker.selectOption(String(chosen.id))
    await count(modal, 1)
    await modal.locator('[data-kind=' + kind + '] button').click()
    const row = tab.locator('.directory-row')
    await row.first().waitFor()
    assert.equal(await row.count(), 1)
    assert.ok(await row.evaluate(el => el.contains(document.activeElement)))
    await row.getByRole('button', { name: '接受' }).click()
    await tab.waitForURL('**/?space=' + chosen.id)
    const { items } = await (await member.request.get('/api/dashboard')).json()
    assert.deepEqual(items.map(item => item.spaceId), [first.id])
    await post(member.request, '/api/spaces/' + first.id + '/participation', { action: 'accept', request: items[0].id })
    await tab.close()
  }
})

test('dashboard never substitutes a reissued invitation while loading the directory', async t => {
  const { request, member, create, id } = await withReader(t)
  const space = await create('/api/spaces', { name: 'Minutes' })
  const endpoint = '/api/spaces/' + space.id + '/settings'
  const invite = () => post(request, endpoint, { action: 'invite', user: id })
  await invite()
  const { items: [old] } = await (await member.request.get('/api/dashboard')).json()
  const { tab, modal } = await openDashboard(member)
  await tab.route('**/api/spaces/directory', async route => {
    await post(request, endpoint, { action: 'cancel', request: old.id })
    await invite()
    await route.continue()
  }, { times: 1 })
  await modal.locator('[data-kind=invite] button').click()
  await tab.locator('.home-content').getByText(stale).waitFor()
  assert.equal(await tab.locator('.directory-row').count(), 0)
  await tab.goBack()
  await count(modal, 1)
  const { items: [now] } = await (await member.request.get('/api/dashboard')).json()
  assert.notEqual(now.id, old.id)
})

test('dashboard returns to its filter and scroll in one Back after opening a specific application', async t => {
  const { context, request, member, create } = await withReader(t)
  const space = await create('/api/spaces', { name: 'Minutes', visibility: 'approval' })
  await post(member.request, '/api/spaces/' + space.id + '/participation', { action: 'apply', note: 'Request for minutes' })
  for (let i = 0; i < 8; i++) await assign(request, await create('/api/pages', { space: space.id, title: 'Minutes ' + i }), 1)
  await assign(request, await create('/api/pages', { space: 1, title: 'Other' }), 1)
  for (const width of [1150, 360]) {
    const { tab, modal, picker } = await openDashboard(context, width)
    const start = tab.url()
    await picker.selectOption(String(space.id))
    await count(modal, 9)
    const target = modal.locator('[data-kind=apply] button')
    await target.scrollIntoViewIfNeeded()
    const top = () => modal.locator('.dashboard-items').evaluate(list => list.scrollTop)
    const before = await top()
    assert.ok(before > 0)
    await target.click()
    const row = tab.locator('.settings-layout[data-active=space-requests] .access-row').filter({ hasText: 'Request for minutes' })
    await row.waitFor()
    assert.ok(await row.evaluate(el => el.contains(document.activeElement)))
    await tab.goBack()
    await count(modal, 9)
    assert.equal(tab.url(), start)
    assert.equal(await picker.inputValue(), String(space.id))
    assert.equal(await top(), before)
    if (width === 360) {
      await target.click()
      await row.waitFor()
      await tab.locator('.settings-home-back').click()
      await count(modal, 9)
    }
    await tab.close()
  }
})

test('dashboard application withdrawn before managed settings load has no approval action', async t => {
  const { context, member, create } = await withReader(t)
  const space = await create('/api/spaces', { name: 'Minutes', visibility: 'approval' })
  const path = '/api/spaces/' + space.id
  await post(member.request, path + '/participation', { action: 'apply', note: 'Withdraw me' })
  const { initiated: [old] } = await (await member.request.get('/api/dashboard')).json()
  const { tab, modal } = await openDashboard(context)
  await tab.route('**' + path + '/settings', async route => {
    await post(member.request, path + '/participation', { action: 'withdraw', request: old.id })
    await route.continue()
  }, { times: 1 })
  await modal.locator('[data-kind=apply] button').click()
  await tab.locator('.settings-layout').getByText(stale).waitFor()
  assert.equal(await tab.getByRole('button', { name: '通过', exact: true }).count(), 0)
  await tab.goBack()
  await count(modal, 0)
})

test('dashboard initiated application focuses the right withdrawal and restores the initiated tab', async t => {
  const { member, create } = await withReader(t)
  const spaces = []
  for (let i = 0; i < 2; i++) {
    const space = await create('/api/spaces', { name: 'Minutes', visibility: 'approval' })
    spaces.push(space)
    await post(member.request, '/api/spaces/' + space.id + '/participation', { action: 'apply' })
  }
  const { tab, modal, picker } = await openDashboard(member)
  await picker.selectOption(String(spaces[1].id))
  await modal.locator('[data-scope=initiated]').click()
  const apply = modal.locator('[data-kind=apply] button')
  await apply.click()
  const row = tab.locator('.directory-row')
  await row.first().waitFor()
  assert.equal(await row.count(), 1)
  assert.ok(await row.evaluate(el => el.contains(document.activeElement)))
  await tab.goBack()
  await modal.locator('[data-scope=initiated][aria-pressed=true]').waitFor()
  assert.equal(await picker.inputValue(), String(spaces[1].id))
  await apply.click()
  await row.getByRole('button', { name: '撤回申请' }).click()
  await tab.locator('.home-content').getByText(stale).waitFor()
  const { initiated } = await (await member.request.get('/api/dashboard')).json()
  assert.deepEqual(initiated.map(item => item.spaceId), [spaces[0].id])
})

test('dashboard detail discards a revoked mention on focus even after the notification was read', async t => {
  const { request, member, create, id } = await withReader(t)
  const page = await create('/api/pages', { space: 1, title: 'Confidential minutes' })
  const path = '/api/pages/' + page.id
  const save = await request.put(path, { data: { title: page.title, epoch: page.epoch, revision: page.revision,
    body: '@Reader', html: '<p><span data-mention="' + id + '">@Reader</span></p>' } })
  assert.ok(save.ok(), await save.text())
  const { tab, modal } = await openDashboard(member)
  await modal.locator('[data-scope=unread]').click()
  let marks = 0
  tab.on('request', req => { if (req.url().endsWith('/read') && req.method() === 'POST') marks++ })
  const seen = tab.waitForResponse(res => res.url().endsWith('/read'))
  await modal.locator('[data-kind=notice] button').filter({ hasText: page.title }).click()
  const top = tab.locator('.inbox-dialog[open]')
  await top.locator('.inbox-detail').getByText(page.title, { exact: false }).waitFor()
  assert.ok((await seen).ok())
  const revoke = await request.put(path + '/permissions', { data: { defaultRole: 'none' } })
  assert.ok(revoke.ok(), await revoke.text())
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await top.getByText(expired).waitFor()
  assert.equal(await top.locator('.inbox-footer button').count(), 0)
  assert.doesNotMatch(await top.innerText(), /Confidential minutes/)
  assert.equal(marks, 1)
  await top.locator('.inbox-back').click()
  await top.locator('.inbox-filters').waitFor()
  await tab.keyboard.press('Escape')
  await modal.locator('[data-scope=unread][aria-pressed=true]').waitFor()
})

async function shareChapters(t) {
  const { context, request, member, id, create } = await withReader(t)
  const space = await create('/api/spaces', { name: 'Publishing', sharing: true, defaultRole: 'edit' })
  await inviteSpace(request, member.request, space.id, id)
  const root = await post(member.request, '/api/pages', { space: space.id, title: 'Book' })
  const chapters = []
  for (const title of ['First chapter', 'Second chapter', 'Third chapter']) {
    chapters.push(await create('/api/pages', { space: space.id, parent: root.id, title }))
  }
  const linked = await member.request.put('/api/pages/' + root.id + '/share', { data: { descendants: true, expectedAbsent: true, expiresInDays: 7 } })
  assert.ok(linked.ok(), await linked.text())
  const endpoint = '/api/shares/' + (await linked.json()).share.id
  const invite = i => post(member.request, endpoint + '/candidates', { pages: [chapters[i].id] })
  await invite(0)
  const { tab, modal } = await openDashboard(context)
  const box = tab.locator('.inbox-dialog[open] .share-invitation')
  return { tab, modal, box, invite, path: endpoint + '/invitation' }
}

test('dashboard invitation rejects new batches arriving before initial display or after visibility changes', async t => {
  const { tab, modal, box, invite, path } = await shareChapters(t)
  const open = modal.locator('[data-kind=shareInvite] button')
  await tab.route('**' + path, async route => {
    await invite(1)
    await route.continue()
  }, { times: 1 })
  await open.click()
  await box.getByText(expired).waitFor()
  assert.equal(await box.locator('input').count(), 0)
  assert.doesNotMatch(await box.innerText(), /chapter/)
  await tab.keyboard.press('Escape')
  await box.waitFor({ state: 'detached' })
  await modal.locator('[data-dashboard-refresh]').click()
  await open.click()
  await box.getByText('Second chapter', { exact: false }).first().waitFor()
  await invite(2)
  await tab.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await box.getByText(expired).waitFor()
  assert.equal(await box.locator('input').count(), 0)
  assert.doesNotMatch(await box.innerText(), /chapter/)
})

test('dashboard invitation preserves current decisions on refocus and saves the original batch', async t => {
  const { tab, modal, box, path } = await shareChapters(t)
  await modal.locator('[data-kind=shareInvite] button').click()
  const choice = box.locator('input[value=declined]')
  await choice.check()
  const loaded = tab.waitForResponse(res => res.url().endsWith(path) && res.request().method() === 'GET')
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  assert.ok((await loaded).ok())
  await choice.waitFor()
  assert.ok(await choice.isChecked())
  await box.getByRole('button', { name: '保存授权决定' }).click()
  await box.locator('form').waitFor({ state: 'detached' })
  await tab.keyboard.press('Escape')
  await count(modal, 0)
})

// Hold the next save and focus check independently. The test controls which
// response wins while the server retains the real invitation and decisions.
async function holdInvitationSave({ tab, box, path }) {
  const gates = { PATCH: Promise.withResolvers(), GET: Promise.withResolvers() }
  await tab.route('**' + path, async route => {
    const method = route.request().method()
    const gate = gates[method]
    if (!gate) return route.continue()
    delete gates[method]
    const action = await gate.promise
    await action(route)
  })
  async function hold(method, start) {
    const gate = gates[method]
    const sent = tab.waitForRequest(req => req.url().endsWith(path) && req.method() === method)
    await start()
    const request = await sent
    return async action => {
      gate.resolve(action)
      return (await request.response())?.finished()
    }
  }
  const save = await hold('PATCH', () => box.locator('button[type=submit]').click())
  const check = await hold('GET', () => tab.evaluate(() => window.dispatchEvent(new Event('focus'))))
  await box.waitFor({ state: 'hidden' })
  return { save, check }
}

test('dashboard save failure keeps choices for explicit retry in both focus check orders', async t => {
  const fixture = await shareChapters(t)
  const { tab, modal, box, path } = fixture
  await modal.locator('[data-kind=shareInvite] button').click()
  const attempts = []
  tab.on('request', req => {
    if (req.method() === 'PATCH' && req.url().endsWith(path)) attempts.push(req.postDataJSON())
  })
  for (const [decision, outcome] of [['approved', '已同意'], ['withdrawn', '已撤回']]) {
    const choice = box.locator('input[value=' + decision + ']')
    await choice.check()
    const { save, check } = await holdInvitationSave(fixture)
    const fail = () => save(route => route.fulfill({ status: 500, json: { error: '保存暂时失败' } }))
    if (decision === 'approved') {
      await check(route => route.continue())
      await choice.waitFor()
      await fail()
    } else {
      await fail()
      await box.locator('form:not([data-busy])').waitFor({ state: 'attached' })
      assert.ok(await box.isHidden())
      await check(route => route.continue())
    }
    const error = box.getByRole('alert').filter({ hasText: /重试/ })
    await error.waitFor()
    assert.ok(await choice.isChecked())
    assert.equal(attempts.length, 1)
    await box.getByRole('button', { name: '重试', exact: true }).click()
    await box.getByText(outcome, { exact: true }).waitFor()
    assert.equal(await error.count(), 0)
    assert.deepEqual(attempts, [attempts[0], attempts[0]])
    attempts.length = 0
  }
})

test('dashboard save failure cannot revive a superseded invitation or transfer choices', async t => {
  const fixture = await shareChapters(t)
  const { modal, box, invite } = fixture
  await modal.locator('[data-kind=shareInvite] button').click()
  await box.locator('input[value=declined]').check()
  const { save, check } = await holdInvitationSave(fixture)
  await invite(1)
  await save(route => route.fulfill({ status: 500, json: { error: '保存暂时失败' } }))
  await box.locator('form:not([data-busy])').waitFor({ state: 'attached' })
  assert.ok(await box.isHidden())
  await check(route => route.continue())
  await box.getByText(expired).waitFor()
  assert.doesNotMatch(await box.innerText(), /chapter|重试|失败/)
  assert.equal(await box.locator('input, button').count(), 0)
})

test('dashboard save rejection overrides a delayed authorized response and success stays saved', async t => {
  const fixture = await shareChapters(t)
  const { tab, modal, box } = fixture
  await modal.locator('[data-kind=shareInvite] button').click()
  for (const status of [403, 404, 409, 200]) {
    await box.locator('input[value=declined]').check()
    const { save, check } = await holdInvitationSave(fixture)
    const older = await tab.request.get(fixture.path)
    assert.ok(older.ok())
    if (status === 200) await save(route => route.continue())
    else await save(route => route.fulfill({ status, json: { error: '已失效' } }))
    const message = box.getByText(status === 200 ? '已拒绝' : expired, { exact: true })
    await message.waitFor()
    await check(route => route.fulfill({ response: older }))
    await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
    assert.ok(await message.isVisible())
    assert.equal(await box.locator('input, button').count(), 0)
    if (status !== 200) await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  }
})

test('dashboard save transport failure allows an explicit retry and checks for a lost success', async t => {
  const { tab, modal, box, path } = await shareChapters(t)
  await modal.locator('[data-kind=shareInvite] button').click()
  const choice = box.locator('input[value=declined]')
  await choice.check()
  let attempts = 0
  await tab.route('**' + path, async route => {
    if (route.request().method() !== 'PATCH') return route.continue()
    if (++attempts === 2) assert.ok((await route.fetch()).ok())
    await route.abort()
  })
  await box.getByRole('button', { name: '保存授权决定' }).click()
  await box.getByRole('alert').filter({ hasText: /重试/ }).waitFor()
  assert.equal(attempts, 1)
  assert.ok(await choice.isChecked())
  await box.getByRole('button', { name: '重试', exact: true }).click()
  await box.getByText('已拒绝', { exact: true }).waitFor()
  assert.equal(await box.locator('form').count(), 0)
  assert.equal(attempts, 2)
})
