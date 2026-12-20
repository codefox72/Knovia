import assert from 'node:assert/strict'
import { test } from 'node:test'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'
import { testWorkspace } from './test-workspace.js'
import { chooseOption } from './select-controls.js'

test('verify a published page on mobile and compare with the held confirmation after renaming', async t => {
  const { create, context, request } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '发布手册' })
  const page = await context.newPage()
  page.setDefaultTimeout(5500)
  await page.setViewportSize({ width: 320, height: 600 })
  const visit = () => page.goto('/?page=' + doc.id)
  const click = (parent, name) => parent.getByRole('button', { name, exact: true }).click()
  await visit()
  await click(page, '页面详情')
  const section = page.getByRole('region', { name: '内容复核' })
  await click(section, '设置复核')
  const modal = page.getByRole('dialog', { name: '设置复核' })
  await chooseOption(modal.getByRole('combobox', { name: '文档负责人' }), 1)
  await chooseOption(modal.getByRole('combobox', { name: '复核周期' }), 90)
  assert.ok(await modal.evaluate(d => d.scrollWidth <= d.clientWidth + 1))
  await click(modal, '保存复核计划')
  await section.getByText('待确认', { exact: true }).waitFor()
  await click(section, '确认内容有效')
  await section.getByText('有效', { exact: true }).waitFor()
  assert.match(await section.innerText(), /90 天/)
  assert.ok(await section.evaluate(d => d.scrollWidth <= d.clientWidth + 1))
  const changed = await request.patch('/api/pages/' + doc.id, { data: { title: '新版发布手册' } })
  assert.ok(changed.ok())
  await visit()
  await page.locator('.page-byline').getByText(/待确认/).waitFor()
  await click(page, '页面详情')
  await click(section, '对比上次确认版本')
  await page.getByRole('dialog', { name: '版本历史' }).getByText('新版', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await click(section, '设置复核')
  await click(modal, '停用复核')
  await section.getByText('未启用', { exact: true }).waitFor()
  assert.equal(await section.getByRole('button', { name: '确认内容有效' }).count(), 0)
})

test('an owner opens the assignment from the inbox and loses the action when downgraded to viewer', async t => {
  const { create, baseURL, browser, request } = await testWorkspace(t)
  const email = 'owner@example.test', password = 'verification-test-password'
  const inviter = await memberInviter(t, request, baseURL)
  const { users } = await inviter.add({ name: '维护人甲', email, password })
  const user = users.find(x => x.email === email).id
  const guest = await browser.newContext({ baseURL })
  assert.ok((await guest.request.post('/api/login', { data: { email, password } })).ok())
  await inviteSpace(request, guest.request, 1, user)
  const doc = await create('/api/pages', { space: 1, title: '应急流程' })
  const path = '/api/pages/' + doc.id
  async function grant(role) {
    const res = await request.put(path + '/permissions', { data: { restricted: true, grants: [{ user, role }] } })
    assert.ok(res.ok(), await res.text())
  }
  await grant('edit')
  const assigned = await request.put(path + '/verification', { data: { action: 'assign', userId: 1, ownerId: user, revision: 0 } })
  assert.ok(assigned.ok(), await assigned.text())
  const page = await guest.newPage()
  page.setDefaultTimeout(6500)
  await page.goto('/')
  const click = name => page.getByRole('button', { name, exact: true }).click()
  await click('通知')
  await page.getByRole('button', { name: /应急流程.*你已成为文档负责人/ }).click()
  await click('内容复核')
  const section = page.getByRole('region', { name: '内容复核' })
  const confirm = section.getByRole('button', { name: '确认内容有效' })
  await confirm.waitFor()
  assert.equal(await section.getByRole('button', { name: '设置复核' }).count(), 0)
  await grant('view')
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await section.getByText('待交接', { exact: true }).waitFor()
  assert.equal(await confirm.count(), 0)
  const inbox = await (await guest.request.get('/api/notifications')).json()
  assert.equal(inbox.some(item => item.Kind === 'pageVerification'), false)
})

test('an enabled page header drops a stale verification on focus without opening details', async t => {
  const { create, context, request } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '已核对' })
  const path = '/api/pages/' + doc.id + '/verification'
  async function change(data) {
    const result = await request.put(path, { data: { userId: 1, ...data } })
    assert.ok(result.ok(), await result.text())
  }
  await change({ action: 'assign', ownerId: 1, revision: 0 })
  await change({ action: 'confirm', current: 0, revision: 1 })
  const page = await context.newPage()
  page.setDefaultTimeout(4000)
  await page.goto('/?page=' + doc.id)
  const badge = page.locator('.page-byline').getByText(/内容复核.*有效/)
  await badge.waitFor()
  await change({ action: 'disable', revision: 2 })
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await badge.waitFor({ state: 'hidden' })
})

test('a delayed member list cannot reopen settings after a newer details check', async t => {
  const { create, context } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '管理权限变化' })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?page=' + doc.id)
  await page.getByRole('button', { name: '页面详情', exact: true }).click()
  const open = page.getByRole('button', { name: '设置复核' })
  await open.waitFor()
  const ready = Promise.withResolvers()
  const release = Promise.withResolvers()
  const returned = Promise.withResolvers()
  await page.route('**/verification?candidates=*', async route => {
    const response = await route.fetch()
    ready.resolve(response.status())
    await release.promise
    await route.fulfill({ response })
    returned.resolve()
  })
  await open.click()
  try {
    assert.equal(await ready.promise, 200)
    await page.route('**/api/pages/' + doc.id + '/details', route => route.fulfill({ status: 404, json: { error: '已失权' } }))
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await page.getByText('已失权', { exact: false }).waitFor()
    assert.equal(await open.count(), 0)
  } finally {
    release.resolve()
  }
  await returned.promise
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
  assert.equal(await page.getByRole('dialog', { name: '设置复核' }).count(), 0)
  assert.equal(await open.count(), 0)
})

test('a disabled header learns about a new assignment on focus without a request at page opening', async t => {
  const { create, context, request } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '未启用复核' })
  const path = '/api/pages/' + doc.id + '/verification'
  const page = await context.newPage()
  page.setDefaultTimeout(4500)
  let reads = 0
  page.on('request', req => {
    if (new URL(req.url()).pathname === path && req.method() === 'GET') reads++
  })
  await page.goto('/?page=' + doc.id)
  await page.locator('.page-byline').waitFor()
  assert.equal(reads, 0)
  const result = await request.put(path, { data: { userId: 1, ownerId: 1, action: 'assign', revision: 0 } })
  assert.ok(result.ok(), await result.text())
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.locator('.page-byline').getByText(/内容复核.*待确认/).waitFor()
  assert.equal(reads, 1)
})

test('a verified replacement must not certify the older body while its fetch is delayed', async t => {
  const { create, context, request } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '原始版本' })
  const path = '/api/pages/' + doc.id
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  await page.goto('/?page=' + doc.id)
  await page.locator('.page-byline').waitFor()
  const release = Promise.withResolvers()
  await page.route('**' + path, async route => {
    await release.promise
    await route.continue()
  })
  const byline = page.locator('.page-byline .verification-label')
  try {
    const saved = await request.put(path, { data: { ...doc, title: '已核对新版', body: '新内容', html: '<p>新内容</p>' } })
    assert.ok(saved.ok(), await saved.text())
    const updated = await saved.json()
    for (const data of [
      { action: 'assign', ownerId: 1, revision: 0 },
      { action: 'confirm', current: updated.revision, revision: 1 },
    ]) {
      const result = await request.put(path + '/verification', { data: { userId: 1, ...data } })
      assert.ok(result.ok(), await result.text())
    }
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await byline.waitFor()
    assert.equal(await page.locator('.breadcrumb-current').innerText(), doc.title)
    assert.equal(await byline.getAttribute('data-verification'), 'pending')
  } finally {
    release.resolve()
  }
  await page.locator('.breadcrumb-current', { hasText: '已核对新版' }).waitFor()
  await page.locator('.page-byline .verification-label[data-verification=valid]').waitFor()
  assert.equal(await page.locator('.editor-host .ProseMirror').innerText(), '新内容')
})

test('single assignments recheck access on opening, list focus and detail visibility changes', async t => {
  const { create, baseURL, browser, request } = await testWorkspace(t)
  const email = 'assigned@example.test', password = 'verification-test-password'
  const inviter = await memberInviter(t, request, baseURL)
  const { users } = await inviter.add({ name: '维护人乙', email, password })
  const user = users.find(x => x.email === email).id
  const guest = await browser.newContext({ baseURL })
  assert.ok((await guest.request.post('/api/login', { data: { email, password } })).ok())
  await inviteSpace(request, guest.request, 1, user)
  async function assign(title) {
    const doc = await create('/api/pages', { space: 1, title })
    const path = '/api/pages/' + doc.id
    async function allow(edit) {
      const res = await request.put(path + '/permissions', { data: {
        restricted: true, defaultRole: 'none', grants: edit ? [{ user, role: 'edit' }] : [],
      } })
      assert.ok(res.ok(), await res.text())
    }
    await allow(true)
    const res = await request.put(path + '/verification', { data: { action: 'assign', userId: 1, ownerId: user, revision: 0 } })
    assert.ok(res.ok(), await res.text())
    return () => allow(false)
  }
  const revokeList = await assign('不可见甲')
  const revokeBeforeOpen = await assign('不可见乙')
  const revokeDetail = await assign('不可见丙')
  const page = await guest.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/')
  await page.getByRole('button', { name: '通知', exact: true }).click()
  const inbox = page.locator('.inbox-dialog')
  const row = name => inbox.getByRole('button', { name: new RegExp(name) })
  const action = inbox.getByRole('button', { name: '内容复核', exact: true })
  await row('不可见甲').waitFor()
  await revokeBeforeOpen()
  await row('不可见乙').click()
  await inbox.getByText('返回列表').waitFor()
  assert.doesNotMatch(await inbox.innerText(), /不可见乙/)
  assert.equal(await action.count(), 0)
  await inbox.getByText('返回列表').click()
  await row('不可见甲').waitFor()
  await revokeList()
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await row('不可见甲').waitFor({ state: 'detached' })
  await row('不可见丙').click()
  await action.waitFor()
  assert.match(await inbox.innerText(), /不可见丙/)
  await revokeDetail()
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await action.waitFor({ state: 'detached' })
  await inbox.getByText('这条通知已失效或你已无权查看。').waitFor()
  assert.doesNotMatch(await inbox.innerText(), /不可见丙/)
})
