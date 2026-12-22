import assert from 'node:assert/strict'
import { test } from 'node:test'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'
import { testWorkspace } from './test-workspace.js'

async function participants(t) {
  const workspace = await testWorkspace(t)
  const { context, request, browser, baseURL } = workspace
  const inviter = await memberInviter(t, request, baseURL)
  const email = 'reader@example.test', password = 'reader password'
  const { users } = await inviter.add({ email, password, name: 'Reader' })
  const id = users.find(x => x.email === email).id
  const member = await browser.newContext({ baseURL })
  assert.ok((await member.request.post('/api/login', { data: { email, password } })).ok())
  await inviteSpace(request, member.request, 1, id)
  const manager = await context.newPage()
  const reader = await member.newPage()
  for (const tab of [manager, reader]) tab.setDefaultTimeout(6000)
  return { ...workspace, reader, manager, inviter, readerId: id }
}

const click = (root, name) => root.getByRole('button', { name, exact: true }).first().click()
const cases = [
  ['zh-CN', '申请阅读', '申请编辑', '我的权限', '提交申请', '撤回申请', '访问申请', '预览授权', '同意', '已同意', '站外分享', '页面访问申请待审批'],
  ['zh-TW', '申請閱讀', '申請編輯', '我的權限', '提交申請', '撤回申請', '存取申請', '預覽授權', '同意', '已同意', '站外分享', '頁面存取申請待審核'],
  ['en', 'Request read access', 'Request edit access', 'My permissions', 'Submit request', 'Withdraw request', 'Access requests', 'Preview access', 'Approve', 'Approved', 'External sharing', 'Page access request awaiting review'],
]

async function openNotification(tab, title, action) {
  await tab.goto('/')
  await tab.locator('[data-notification-bell]').click()
  const inbox = tab.locator('.inbox-dialog')
  await inbox.getByRole('button', { name: new RegExp(title) }).first().click()
  await click(inbox, action)
  const detail = tab.locator('.page-access-dialog')
  await detail.waitFor()
  return detail
}

test('internal links and their receipts hide target existence, including after withdrawal', async t => {
  const { reader, request, create } = await participants(t)
  const outside = await create('/api/spaces', { name: 'Secret space', defaultRole: 'view' })
  const hidden = await create('/api/pages', { space: 1, title: 'Secret parent' })
  const child = await create('/api/pages', { space: 1, parent: hidden.id, title: 'Secret child' })
  const privateDoc = await create('/api/pages', { space: outside.id, title: 'Secret outside' })
  assert.ok((await request.put('/api/pages/' + hidden.id + '/permissions', { data: { defaultRole: 'none' } })).ok())
  await reader.setViewportSize({ width: 320, height: 640 })
  for (const [language, read, , , send, withdraw] of cases) {
    assert.ok((await reader.request.put('/api/account/preferences', { data: { language, theme: 'light' } })).ok())
    const copies = new Set()
    const targets = language === 'zh-TW' ? [hidden.id, child.id, privateDoc.id, 9999] : [hidden.id, 9999]
    for (const id of targets) {
      await reader.goto('/?page=' + id)
      await reader.getByRole('button', { name: read, exact: true }).waitFor()
      const heading = { 'zh-CN': '无法访问此页面', 'zh-TW': '無法存取此頁面', en: 'Page unavailable' }
      assert.equal(await reader.locator('main h1').innerText(), heading[language])
      const initial = await reader.locator('body').innerText()
      assert.doesNotMatch(initial, /Secret/)
      await click(reader, read)
      const modal = reader.locator('.page-access-dialog')
      await modal.locator('[name=purpose]').fill('valid purpose')
      await click(modal, send)
      await modal.locator('.page-access-receipt').waitFor()
      const receipt = await reader.locator('body').innerText()
      assert.ok(await modal.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
      await click(modal, withdraw)
      await modal.getByRole('button', { name: withdraw }).waitFor({ state: 'hidden' })
      copies.add([initial, receipt, await reader.locator('body').innerText()].join('\n'))
    }
    assert.equal(copies.size, 1)
  }
})

test('read and edit approvals expose inherited scope and every new capability in all languages', async t => {
  const { reader, manager, request, create } = await participants(t)
  for (const [language, read, edit, mine, send, , center, preview, approve, approved, extra, pref] of cases) {
    for (const client of [request, reader.request]) {
      assert.ok((await client.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    }
    const doc = await create('/api/pages', { space: 1, title: 'Guide ' + language })
    const child = await create('/api/pages', { space: 1, parent: doc.id, title: 'More ' + language })
    assert.ok((await request.put('/api/pages/' + doc.id + '/permissions', { data: { defaultRole: 'none' } })).ok())
    for (const operation of [read, edit]) {
      await reader.goto('/?page=' + doc.id)
      if (operation === edit) {
        await reader.locator('.desktop-document-more').click()
        await reader.getByText(mine, { exact: true }).click()
      }
      await click(reader, operation)
      const submission = reader.locator('.page-access-dialog')
      const purpose = '<img src=x> ' + operation
      await submission.locator('[name=purpose]').fill(purpose)
      await click(submission, send)
      await submission.locator('.page-access-receipt').waitFor()
      const review = await openNotification(manager, doc.title, center)
      await review.getByText(purpose, { exact: true }).waitFor()
      assert.equal(await review.locator('img').count(), 0)
      await click(review, preview)
      const impact = review.locator('.page-access-preview')
      assert.ok((await impact.innerText()).includes(child.title))
      if (operation === edit) assert.ok((await impact.innerText()).includes(extra))
      const reason = 'Verified ' + operation
      await review.locator('[name=reason]').fill(reason)
      await click(review, approve)
      await review.waitFor({ state: 'hidden' })
      const result = await openNotification(reader, doc.title, center)
      await result.getByText(approved, { exact: true }).waitFor()
      await result.getByText(reason, { exact: true }).waitFor()
      assert.equal((await (await reader.request.get('/api/pages/' + doc.id)).json()).writable || false, operation === edit)
    }
    await manager.goto('/?settings=email')
    await manager.locator('[data-category=tasks]').click()
    assert.equal(await manager.locator('input[name=mail][value=pageAccessRequest]').and(manager.getByRole('checkbox', { name: pref })).isChecked(), false)
  }
})

async function readablePage(t) {
  const { reader, readerId, manager, request, create } = await participants(t)
  const doc = await create('/api/pages', { space: 1, title: 'Shared notes' })
  const path = '/api/pages/' + doc.id
  assert.ok((await request.put(path + '/permissions', { data: { defaultRole: 'view' } })).ok())
  await reader.goto('/?page=' + doc.id)
  const permissions = reader.getByRole('dialog', { name: '我的权限' })
  const edit = permissions.getByRole('button', { name: '申请编辑' })
  async function inspect() {
    await reader.locator('.desktop-document-more').click()
    await reader.getByText('我的权限', { exact: true }).click()
  }
  async function updateBody(text = 'New paragraph from another editor') {
    if (manager.url() === 'about:blank') {
      await manager.goto('/?page=' + doc.id)
      await manager.locator('.mode-switch').click()
    }
    await manager.locator('.editor-host .tiptap[contenteditable=true]').fill(text)
    await reader.locator('.editor-host .tiptap').getByText(text).waitFor()
  }
  return { reader, readerId, request, create, doc, path, inspect, permissions, edit, updateBody }
}

// Hold the real, authorized reply until the reader has seen a change.
async function delayResponse(reader, endpoint, trigger) {
  const pending = Promise.withResolvers()
  await reader.route(endpoint, route => pending.resolve(route), { times: 1 })
  await Promise.all([reader.waitForRequest(endpoint), trigger()])
  const route = await pending.promise
  const response = await route.fetch()
  assert.ok(response.ok())
  return async () => {
    const received = reader.waitForResponse(endpoint)
    await route.fulfill({ response })
    await (await received).finished()
    await reader.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  }
}

const delayInspection = (reader, inspect) => delayResponse(reader, '**/permissions/inspect', inspect)

for (const pending of [true, false]) {
  test('a remote edit preserves ' + (pending ? 'a pending permission inspection' : 'the open edit request action'), async t => {
    const { reader, request, doc, inspect, edit, updateBody } = await readablePage(t)
    if (pending) {
      const release = await delayInspection(reader, inspect)
      await updateBody()
      await release()
    } else {
      await inspect()
      await edit.waitFor()
      await updateBody()
    }
    await edit.click()
    const form = reader.locator('.page-access-dialog')
    await form.locator('[name=purpose]').fill('Update shared notes')
    await click(form, '提交申请')
    await form.locator('.page-access-receipt').waitFor()
    const { items } = await (await request.get('/api/access-requests')).json()
    assert.deepEqual(items.map(item => [item.page, item.operation]), [[doc.id, 'edit']])
  })
}

test('a delayed permission inspection shows the current source after a remote edit with unchanged abilities', async t => {
  const { reader, readerId, request, path, inspect, permissions, edit, updateBody } = await readablePage(t)
  const release = await delayInspection(reader, inspect)
  assert.ok((await request.put(path + '/permissions', {
    data: { defaultRole: 'none', grants: [{ user: readerId, role: 'view' }] },
  })).ok())
  await updateBody()
  await release()
  await edit.waitFor()
  assert.match(await permissions.innerText(), /个人授权/)
})

test('an open permission dialog updates its source without taking focus from the edit action', async t => {
  const { reader, readerId, request, path, inspect, permissions, edit, updateBody } = await readablePage(t)
  await inspect()
  await edit.focus()
  assert.match(await permissions.innerText(), /页面默认权限/)
  assert.ok((await request.put(path + '/permissions', {
    data: { defaultRole: 'none', grants: [{ user: readerId, role: 'view' }] },
  })).ok())
  await updateBody()
  await permissions.getByText('个人授权', { exact: true }).waitFor()
  assert.ok(await edit.evaluate(button => button === document.activeElement))
  await edit.click()
  await reader.locator('.page-access-dialog [name=purpose]').waitFor()
})

test('an open permission dialog coalesces updates while a refresh is pending', async t => {
  const { reader, readerId, request, path, inspect, permissions, edit, updateBody } = await readablePage(t)
  await inspect()
  await edit.waitFor()
  const checks = []
  reader.on('request', req => { if (req.url().endsWith('/permissions/inspect')) checks.push(req) })
  const release = await delayInspection(reader, updateBody)
  assert.ok((await request.put(path + '/permissions', {
    data: { defaultRole: 'none', grants: [{ user: readerId, role: 'view' }] },
  })).ok())
  await updateBody('Second revision')
  await updateBody('Third revision')
  assert.equal(checks.length, 1)
  await release()
  await permissions.getByText('个人授权', { exact: true }).waitFor()
  assert.equal(checks.length, 2)
  await click(permissions, '关闭')
  await updateBody('Another revision after dismissal')
  assert.equal(checks.length, 2)
})

test('a pending same-space visit prevents the old permission dialog and edit form', async t => {
  const { reader, request, create, inspect, permissions, edit } = await readablePage(t)
  const next = await create('/api/pages', { space: 1, title: 'Next chapter' })
  const path = '/api/pages/' + next.id
  assert.ok((await request.put(path + '/permissions', { data: { defaultRole: 'view' } })).ok())
  await reader.reload()
  const release = await delayResponse(reader, '**' + path, () => click(reader.locator('.page-tree'), next.title))
  const checks = []
  reader.on('request', req => { if (req.url().endsWith('/permissions/inspect')) checks.push(req) })
  await inspect()
  await reader.evaluate(() => new Promise(requestAnimationFrame))
  // Exercise the old action too if the inspector was allowed to start.
  if (checks.length) {
    await (await checks[0].response()).finished()
    await reader.evaluate(() => new Promise(requestAnimationFrame))
    if (await edit.isVisible()) {
      await edit.click()
      await reader.locator('.page-access-dialog [name=purpose]').waitFor()
    }
  }
  const dialogs = permissions.or(reader.locator('.page-access-dialog'))
  const pending = await dialogs.count()
  await release()
  await reader.locator('.document[data-page="' + next.id + '"]').waitFor()
  assert.equal(await dialogs.count(), 0)
  assert.equal(pending, 0)
  assert.equal(checks.length, 0)
  await inspect()
  await edit.click()
  await reader.locator('.page-access-dialog [name=purpose]').waitFor()
})

test('a delayed permission inspection cannot open over settings', async t => {
  const { reader, inspect, permissions } = await readablePage(t)
  const release = await delayInspection(reader, inspect)
  await click(reader.locator('.sidebar-primary'), '设置')
  await reader.locator('.settings-sidebar').waitFor()
  await release()
  assert.equal(await permissions.count(), 0)
})

test('a delayed permission inspection cannot reopen a newer dismissed dialog', async t => {
  const { reader, inspect, permissions, edit } = await readablePage(t)
  const release = await delayInspection(reader, inspect)
  await inspect()
  await edit.waitFor()
  await click(permissions, '关闭')
  await permissions.waitFor({ state: 'detached' })
  await release()
  assert.equal(await permissions.count(), 0)
})

test('a delayed permission inspection is discarded after losing read access', async t => {
  const { reader, request, path, inspect, permissions } = await readablePage(t)
  const release = await delayInspection(reader, inspect)
  assert.ok((await request.put(path + '/permissions', { data: { defaultRole: 'none' } })).ok())
  // Publish a change so the editor sees the revocation without waiting for a heartbeat.
  assert.ok((await request.patch(path, { data: { title: 'Private notes' } })).ok())
  await reader.locator('.save-status').filter({ hasText: '访问权限已变更' }).waitFor()
  await release()
  assert.equal(await permissions.count(), 0)
})

async function setArchived(request, pageId, restore) {
  const path = '/api/spaces/1/archive'
  const data = { userId: 1, pageId, restore }
  const { preview, expires } = await (await request.post(path + '/preview', { data })).json()
  assert.ok((await request.post(path, { data: { ...data, preview, expires, confirm: true } })).ok())
}

for (const change of ['a grant', 'an archive']) {
  test('an edit request rechecks ' + change + ' before collaboration has caught up', async t => {
    const { reader, request, doc, path, inspect, permissions, edit } = await readablePage(t)
    await inspect()
    await edit.waitFor()
    // Keep the reader on the old document snapshot while eligibility changes.
    await reader.route('**' + path, route => route.abort())
    if (change === 'an archive') await setArchived(request, doc.id, false)
    else assert.ok((await request.put(path + '/permissions', { data: { defaultRole: 'edit' } })).ok())
    await edit.click()
    await permissions.waitFor({ state: 'detached' })
    assert.equal(await reader.locator('.page-access-dialog').count(), 0)
  })
}

test('archiving retires an open edit request action until the page is restored', async t => {
  const { reader, request, doc, inspect, permissions, edit } = await readablePage(t)
  await inspect()
  await edit.waitFor()
  await setArchived(request, doc.id, false)
  await reader.locator('.archive-banner').waitFor()
  assert.equal(await edit.count(), 0)
  await inspect()
  await permissions.waitFor()
  assert.equal(await edit.count(), 0)
  await click(permissions, '关闭')
  await setArchived(request, doc.id, true)
  await reader.locator('.archive-banner').waitFor({ state: 'detached' })
  await inspect()
  await edit.click()
  await reader.locator('.page-access-dialog [name=purpose]').waitFor()
})

test('a live review keeps a private reason only on the same pending request and resets a stale grant', async t => {
  const { reader, manager, inviter, request, create, browser, baseURL } = await participants(t)
  const email = 'peer@example.test', password = 'another password'
  const { users } = await inviter.add({ email, password, name: 'Peer' })
  const user = users.find(x => x.email === email).id
  const peer = await browser.newContext({ baseURL })
  assert.ok((await peer.request.post('/api/login', { data: { email, password } })).ok())
  await inviteSpace(request, peer.request, 1, user)
  const doc = await create('/api/pages', { space: 1, title: 'Sensitive' })
  const path = '/api/pages/' + doc.id
  const endpoint = path + '/access-requests'
  assert.ok((await request.put(path + '/permissions', {
    data: { defaultRole: 'none', grants: [{ user, role: 'view' }] },
  })).ok())
  const submit = (client, operation, purpose) => client.post(endpoint, { data: { operation, purpose } })
  assert.equal((await submit(reader.request, 'read', 'Initial')).status(), 202)
  await manager.goto('/?page=' + doc.id)
  await manager.locator('.desktop-document-more').click()
  await manager.getByText('访问申请', { exact: true }).click()
  const modal = manager.locator('.page-access-dialog')
  const row = text => modal.locator('.page-access-item').filter({ hasText: text })
  const first = row('Initial')
  const second = row('Other')
  const check = () => manager.evaluate(() => window.dispatchEvent(new Event('focus')))
  const draft = 'Private assessment for this request only'
  await click(first, '预览授权')
  await first.locator('.page-access-preview').waitFor()
  await first.locator('[name=reason]').fill(draft)
  assert.equal((await submit(peer.request, 'edit', 'Other')).status(), 202)
  await check()
  await second.waitFor()
  assert.equal(await first.locator('[name=reason]').inputValue(), draft)
  assert.equal(await second.locator('[name=reason]').inputValue(), '')
  await click(first, '预览授权')
  await first.locator('.page-access-preview').waitFor()
  await create('/api/pages', { space: 1, parent: doc.id, title: 'New inherited content' })
  await click(first, '同意')
  await first.locator('.page-access-preview').waitFor({ state: 'detached' })
  assert.equal(await first.locator('[name=reason]').inputValue(), draft)
  assert.equal((await reader.request.get(path)).status(), 404)
  assert.ok((await reader.request.delete(endpoint + '?operation=read')).ok())
  assert.equal((await submit(reader.request, 'read', 'Replacement')).status(), 202)
  await check()
  await first.waitFor({ state: 'detached' })
  assert.equal(await row('Replacement').locator('[name=reason]').inputValue(), '')
  assert.equal(await second.locator('[name=reason]').inputValue(), '')
  await second.locator('[name=reason]').fill('Current role is sufficient')
  await click(second, '拒绝')
  await modal.waitFor({ state: 'detached' })
  const result = await (await peer.request.get('/api/access-requests')).json()
  assert.equal(result.items[0].status, 'declined')
  assert.equal(result.items[0].reason, 'Current role is sufficient')
})

test('withdrawing from an old edit card leaves the replacement and its manager notice intact', async t => {
  const { reader, browser, baseURL, request, create } = await participants(t)
  const second = await browser.newContext({ baseURL })
  assert.ok((await second.request.post('/api/login', {
    data: { email: 'reader@example.test', password: 'reader password' },
  })).ok())
  const doc = await create('/api/pages', { space: 1, title: 'Shared handbook' })
  const path = '/api/pages/' + doc.id
  const endpoint = path + '/access-requests'
  const submit = async purpose => {
    const response = await second.request.post(endpoint, { data: { operation: 'edit', purpose } })
    assert.equal(response.status(), 202)
  }
  const queue = async () => (await (await request.get('/api/access-requests')).json()).items
  const notices = async () => (await (await request.get('/api/notifications')).json())
    .filter(item => item.Kind === 'pageAccessRequest' && item.Page === doc.id)
  const mine = async () => {
    await reader.goto('/?page=' + doc.id)
    await reader.locator('.desktop-document-more').click()
    await reader.getByText('我的权限', { exact: true }).click()
  }
  const modal = reader.locator('.page-access-dialog')
  assert.ok((await request.put(path + '/permissions', { data: { defaultRole: 'view' } })).ok())
  await submit('Earlier request')
  await mine()
  await click(reader, '访问申请')
  await modal.getByText('Earlier request', { exact: true }).waitFor()
  assert.equal((await second.request.delete(endpoint + '?operation=edit')).status(), 202)
  await submit('Replacement request')
  const pending = await queue()
  const alerts = await notices()
  assert.equal(pending.length, 1)
  assert.equal(pending[0].purpose, 'Replacement request')
  assert.equal(alerts.length, 1)
  assert.equal(alerts[0].Request, pending[0].id)
  const remove = async () => {
    const deleted = reader.waitForResponse(res => res.request().method() === 'DELETE' && res.url().includes(endpoint))
    await click(modal, '撤回申请')
    const response = await deleted
    assert.equal(response.status(), 202)
    assert.deepEqual(await response.json(), { accepted: true })
  }
  await remove()
  assert.deepEqual(await queue(), pending)
  assert.deepEqual(await notices(), alerts)
  await modal.getByText('Replacement request', { exact: true }).waitFor()
  await remove()
  assert.deepEqual(await queue(), [])
  assert.deepEqual(await notices(), [])
})

test('the edit receipt opens current applications before offering withdrawal', async t => {
  const { reader, request, create } = await participants(t)
  const doc = await create('/api/pages', { space: 1, title: 'Team guidelines' })
  const path = '/api/pages/' + doc.id
  assert.ok((await request.put(path + '/permissions', { data: { defaultRole: 'view' } })).ok())
  await reader.goto('/?page=' + doc.id)
  await reader.locator('.desktop-document-more').click()
  await reader.getByText('我的权限', { exact: true }).click()
  await click(reader, '申请编辑')
  const modal = reader.locator('.page-access-dialog')
  await modal.locator('[name=purpose]').fill('Update monthly process')
  await click(modal, '提交申请')
  await modal.locator('.page-access-receipt').waitFor()
  assert.equal(await modal.getByRole('button', { name: '撤回申请' }).count(), 0)
  await click(modal, '访问申请')
  await modal.getByText('Update monthly process', { exact: true }).waitFor()
  await click(modal, '撤回申请')
  await modal.getByText('已撤回', { exact: true }).waitFor()
})
