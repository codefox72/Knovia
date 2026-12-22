import assert from 'node:assert/strict'
import { test } from 'node:test'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace, enableSharing } from './space-access.js'
import { testWorkspace } from './test-workspace.js'

async function readers(t) {
  const workspace = await testWorkspace(t)
  const { context, request, browser, baseURL } = workspace
  const inviter = await memberInviter(t, request, baseURL)
  const email = 'reader@example.test', password = 'reader password'
  const { users } = await inviter.add({ email, password, name: 'Reader' })
  const user = users.find(x => x.email === email).id
  const member = await browser.newContext({ baseURL })
  assert.ok((await member.request.post('/api/login', { data: { email, password } })).ok())
  await inviteSpace(request, member.request, 1, user)
  const manager = await context.newPage()
  const reader = await member.newPage()
  for (const tab of [manager, reader]) tab.setDefaultTimeout(6000)
  return { ...workspace, reader, manager, user }
}

const click = (parent, name) => parent.getByRole('button', { name, exact: true }).first().click()
const modal = (tab, name) => tab.getByRole('dialog', { name, exact: true })

test('a read-only member reports an issue and sees the linked resolution in all three languages', async t => {
  const { reader, manager, request, create, user } = await readers(t)
  for (const [language, feedback, helpful, incorrect, send, pending, center, start, fixed, done, resolved, mail] of [
    ['zh-CN', '内容反馈', '有帮助', '有错误', '提交反馈', '待处理', '维护中心', '开始处理', '标为已修复', '已修复', '你反馈的问题已修复', '内容反馈和处理结果'],
    ['zh-TW', '內容回饋', '有幫助', '有錯誤', '提交回饋', '待處理', '維護中心', '開始處理', '標為已修復', '已修復', '你回報的問題已修復', '內容回饋和處理結果'],
    ['en', 'Page feedback', 'Helpful', 'Incorrect', 'Send feedback', 'Pending', 'Maintenance center', 'Start work', 'Mark as fixed', 'Fixed', 'The issue you reported has been fixed', 'Page feedback and outcomes'],
  ]) {
    for (const client of [request, reader.request]) {
      assert.ok((await client.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    }
    const doc = await create('/api/pages', { space: 1, title: 'Runbook ' + language })
    const path = '/api/pages/' + doc.id
    assert.ok((await request.put(path + '/permissions', { data: { restricted: true, grants: [{ user, role: 'view' }] } })).ok())
    const reads = []
    reader.on('request', r => { if (new URL(r.url()).pathname === path + '/feedback') reads.push(r.method()) })
    await reader.setViewportSize({ width: 320, height: 680 })
    await reader.goto('/?page=' + doc.id)
    await reader.locator('.editor-host .ProseMirror').waitFor()
    assert.deepEqual(reads, [])
    await click(reader.locator('.document'), feedback)
    const form = modal(reader, feedback)
    await click(form, helpful)
    assert.equal(await form.locator('textarea:visible').count(), 0)
    await click(form, incorrect)
    const note = '<img src=x> ' + language
    await form.locator('textarea[name=note]').fill(note)
    assert.ok(await form.evaluate(n => n.scrollWidth <= n.clientWidth + 1))
    await click(form, send)
    await form.getByText(pending, { exact: true }).waitFor()
    assert.equal(await form.locator('img').count(), 0)
    assert.equal(await form.getByRole('button', { name: fixed }).count(), 0)
    const title = 'Updated ' + language
    assert.ok((await request.patch(path, { data: { title } })).ok())
    await manager.goto('/?space=1')
    await click(manager, center)
    await click(modal(manager, center), feedback)
    const work = modal(manager, feedback)
    await click(work, title)
    await work.getByText(note, { exact: true }).waitFor()
    await click(work, start)
    await work.getByText({ 'zh-CN': '处理中', 'zh-TW': '處理中', en: 'In progress' }[language], { exact: true }).waitFor()
    await work.locator('textarea[name=result]').fill('fixed in v1')
    await work.locator('input[name=link]').check()
    await click(work, fixed)
    await work.getByText(done, { exact: true }).waitFor()
    await reader.setViewportSize({ width: 1100, height: 720 })
    await reader.goto('/')
    await reader.locator('[data-notification-bell]').click()
    const inbox = reader.locator('.inbox-dialog')
    await inbox.getByRole('button', { name: new RegExp(title + '.*' + resolved) }).click()
    await click(inbox, feedback)
    await form.getByText('fixed in v1', { exact: true }).waitFor()
    await form.getByText(done, { exact: true }).waitFor()
    assert.match(await form.innerText(), /1/)
    await reader.goto('/?settings=email')
    await reader.locator('[data-category=tasks]').click()
    const pref = reader.locator('input[name=mail][value=pageFeedback]').and(reader.getByRole('checkbox', { name: mail }))
    assert.equal(await pref.isChecked(), false)
  }
})

test('a paragraph report stays off public shares and is cleared on loss of read access', async t => {
  const { reader, manager, request, create, browser, baseURL, user } = await readers(t)
  const doc = await create('/api/pages', { space: 1, title: '手册' })
  const path = '/api/pages/' + doc.id
  assert.ok((await request.put(path, { data: { title: doc.title, html: '<p>有待更新</p>' } })).ok())
  await enableSharing(request)
  const { share } = await (await request.put(path + '/share', { data: { descendants: false } })).json()
  const visitor = await browser.newPage({ baseURL })
  await visitor.goto('/share/' + share.token)
  await visitor.getByText('有待更新').hover()
  await visitor.locator('.block-link-trigger').click()
  assert.equal(await visitor.getByText('反馈此段').count(), 0)
  assert.equal(await visitor.getByText('内容反馈').count(), 0)
  assert.ok((await request.put(path + '/permissions', { data: { restricted: true, grants: [{ user, role: 'view' }] } })).ok())
  await reader.goto('/?page=' + doc.id)
  await reader.locator('.tiptap').getByText('有待更新').hover()
  await reader.locator('.block-link-trigger').click()
  await reader.getByRole('menuitem', { name: '反馈此段' }).click()
  const form = modal(reader, '内容反馈')
  await click(form, '已过时')
  await form.locator('textarea[name=note]').fill('private text')
  await click(form, '提交反馈')
  await form.getByText('待处理', { exact: true }).waitFor()
  await manager.goto('/?page=' + doc.id)
  await click(manager.locator('.document'), '内容反馈')
  await click(modal(manager, '内容反馈'), '定位段落')
  await manager.locator('.block-link-target', { hasText: '有待更新' }).waitFor()
  assert.ok((await request.put(path + '/permissions', { data: { restricted: true, defaultRole: 'none', grants: [] } })).ok())
  await reader.evaluate(() => window.dispatchEvent(new Event('focus')))
  await form.waitFor({ state: 'detached' })
  assert.equal(await reader.getByText('private text').count(), 0)
})

test('a delayed response cannot restore private notes after a handler loses responsibility', async t => {
  const { request, reader, manager, create, user } = await readers(t)
  const doc = await create('/api/pages', { space: 1, title: '操作指南' })
  const path = '/api/pages/' + doc.id
  assert.ok((await request.put(path + '/permissions', { data: { restricted: true, grants: [{ user, role: 'edit' }] } })).ok())
  const item = await reader.request.post(path + '/feedback', {
    data: { userId: user, kind: 'incorrect', current: doc.revision, epoch: doc.epoch, note: 'sensitive note' },
  })
  assert.equal(item.status(), 200)
  await manager.goto('/?page=' + doc.id)
  const waiting = Promise.withResolvers()
  const release = Promise.withResolvers()
  const returned = Promise.withResolvers()
  await manager.route('**' + path + '/feedback?*', async route => {
    const response = await route.fetch()
    waiting.resolve()
    await release.promise
    await route.fulfill({ response })
    returned.resolve()
  }, { times: 1 })
  await click(manager.locator('.document'), '内容反馈')
  const form = modal(manager, '内容反馈')
  try {
    await waiting.promise
    assert.ok((await request.put(path + '/verification', {
      data: { action: 'assign', userId: 1, ownerId: user, revision: 0 },
    })).ok())
    await manager.evaluate(() => window.dispatchEvent(new Event('focus')))
    await form.getByRole('button', { name: '有错误', exact: true }).waitFor()
  } finally {
    release.resolve()
  }
  await returned.promise
  await manager.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  assert.doesNotMatch(await form.innerText(), /sensitive note/)
})

test('a handler keeps unsaved text and the publication choice across unrelated incoming reports', async t => {
  const { request, reader, manager, create, user } = await readers(t)
  await manager.clock.install()
  const doc = await create('/api/pages', { space: 1, title: '步骤表' })
  const path = '/api/pages/' + doc.id
  assert.ok((await request.put(path + '/permissions', { data: { restricted: true, grants: [{ user, role: 'edit' }] } })).ok())
  const report = { userId: user, current: doc.revision, epoch: doc.epoch, kind: 'incorrect', note: 'first issue' }
  assert.equal((await reader.request.post(path + '/feedback', { data: report })).status(), 200)
  await manager.goto('/?page=' + doc.id)
  await click(manager.locator('.document'), '内容反馈')
  const form = modal(manager, '内容反馈')
  const first = form.locator('.feedback-item', { hasText: report.note })
  const result = first.locator('textarea[name=result]')
  const link = first.locator('input[name=link]')
  await click(form, '看不懂')
  const note = form.locator('textarea[name=note]')
  await note.fill('unsubmitted report')
  await link.check()
  await result.fill('unsubmitted response')
  const another = { ...report, userId: 1, note: 'another issue' }
  assert.equal((await request.post(path + '/feedback', { data: another })).status(), 200)
  await manager.evaluate(() => window.dispatchEvent(new Event('focus')))
  await form.getByText(another.note, { exact: true }).waitFor()
  assert.equal(await result.inputValue(), 'unsubmitted response')
  assert.equal(await link.isChecked(), true)
  assert.equal(await note.inputValue(), 'unsubmitted report')
  assert.equal(await result.evaluate(node => document.activeElement === node), true)
  assert.ok((await request.put(path + '/verification', {
    data: { action: 'assign', userId: 1, ownerId: user, revision: 0 },
  })).ok())
  await manager.clock.fastForward(31000)
  await first.waitFor({ state: 'detached' })
  assert.equal(await form.locator('textarea[name=result]').count(), 0)
  assert.doesNotMatch(await form.innerText(), /first issue|unsubmitted response/)
})

test('a delayed decision rechecks success, conflict and validation after focus reads the old record', async t => {
  const { reader, manager, request, create, user } = await readers(t)
  for (const outcome of ['success', 'conflict', 'validation', 'revoked']) await t.test(outcome, async () => {
    const doc = await create('/api/pages', { space: 1, title: '使用指南 ' + outcome })
    const path = '/api/pages/' + doc.id
    assert.ok((await request.put(path + '/permissions', { data: { restricted: true, grants: [{ user, role: 'edit' }] } })).ok())
    const report = { userId: user, current: doc.revision, epoch: doc.epoch, kind: 'unclear', note: 'private issue ' + outcome }
    const submitted = await reader.request.post(path + '/feedback', { data: report })
    assert.equal(submitted.status(), 200)
    const item = await submitted.json()
    await manager.goto('/?page=' + doc.id)
    await click(manager.locator('.document'), '内容反馈')
    const form = modal(manager, '内容反馈')
    const result = form.locator('textarea[name=result]')
    await result.fill('new response')
    if (outcome === 'validation') await result.evaluate(node => { node.value = 'x'.repeat(501) })
    const waiting = Promise.withResolvers()
    const release = Promise.withResolvers()
    await manager.route('**' + path + '/feedback', async route => {
      waiting.resolve()
      await release.promise
      await route.continue()
    }, { times: 1 })
    const response = manager.waitForResponse(r => r.url().endsWith(path + '/feedback') && r.request().method() === 'PUT')
    try {
      await click(form, '标为已修复')
      await waiting.promise
      const read = manager.waitForResponse(r => r.url().includes(path + '/feedback?') && r.request().method() === 'GET')
      await manager.evaluate(() => window.dispatchEvent(new Event('focus')))
      assert.equal((await read).status(), 200)
      if (outcome === 'conflict') {
        assert.ok((await request.put(path + '/feedback', {
          data: { userId: 1, current: doc.revision, epoch: doc.epoch, id: item.id, revision: item.revision, status: 'declined', result: 'another decision' },
        })).ok())
      } else if (outcome === 'revoked') {
        assert.ok((await request.put(path + '/verification', {
          data: { action: 'assign', userId: 1, ownerId: user, revision: 0 },
        })).ok())
        await manager.evaluate(() => window.dispatchEvent(new Event('focus')))
        await result.waitFor({ state: 'detached' })
      }
    } finally {
      release.resolve()
    }
    assert.equal((await response).status(), { success: 200, conflict: 409, validation: 400, revoked: 404 }[outcome])
    if (outcome === 'revoked') {
      await form.waitFor({ state: 'detached' })
      assert.equal(await manager.getByText(report.note, { exact: true }).count(), 0)
    } else if (outcome === 'validation') {
      await form.getByRole('status').filter({ hasText: /500/ }).waitFor()
      assert.equal(await result.inputValue(), 'x'.repeat(501))
    } else {
      await form.getByText(outcome === 'success' ? '已修复' : 'another decision', { exact: true }).waitFor()
      assert.equal(await result.count(), 0)
      if (outcome === 'conflict') assert.match(await form.getByRole('status').innerText(), /重新核对/)
    }
  })
})
