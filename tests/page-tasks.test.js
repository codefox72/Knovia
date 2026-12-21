import assert from 'node:assert/strict'
import { test } from 'node:test'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'
import { testWorkspace } from './test-workspace.js'

test('assign a specific duplicate, follow its alert and keep independent checkboxes across languages', async t => {
  const { context, request, create } = await testWorkspace(t, { basePath: '/wiki' })
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  const errors = []
  tab.on('pageerror', error => errors.push(error.message))
  const row = (text, child = '') => '<li data-type="taskItem" data-checked="false"><p>' + text + '</p>' + child + '</li>'
  const list = rows => '<ul data-type="taskList">' + rows + '</ul>'
  const html = list(row('Same') + row('Same', list(row('Nested'))) + row('Final'))
  for (const [language, label, mine] of [['zh-CN', '任务设置', '我的任务'], ['zh-TW', '任務設定', '我的任務'], ['en', 'Task settings', 'My tasks']]) {
    await tab.setViewportSize({ width: 1200, height: 800 })
    assert.ok((await request.put('/wiki/api/account/preferences', { data: { theme: 'light', language } })).ok())
    const p = await create('/wiki/api/pages', { space: 1, title: 'Meeting ' + language })
    const path = '/wiki/api/pages/' + p.id
    assert.ok((await request.put(path, { data: { html, title: p.title } })).ok())
    await tab.goto('/wiki/?page=' + p.id)
    await tab.locator('.mode-switch').click()
    const editor = tab.locator('.editor-host .ProseMirror[contenteditable=true]')
    const tasks = editor.locator('li p')
    await tasks.nth(1).click()
    const settings = tab.locator('[data-task-settings]')
    await settings.waitFor()
    assert.equal(await settings.innerText(), label)
    await settings.click()
    const dialog = tab.getByRole('dialog', { name: label })
    await dialog.locator('select[name=assignee]').selectOption('1')
    await dialog.locator('input[name=due]').fill('2034-04-23')
    await dialog.locator('input[name=remind]').check()
    await tab.setViewportSize({ width: 390, height: 700 })
    assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
    await dialog.locator('button[type=submit]').click()
    await dialog.waitFor({ state: 'hidden' })
    await tab.setViewportSize({ width: 1200, height: 800 })
    const ids = await tasks.evaluateAll(nodes => nodes.map(p => p.dataset.knoviaBlock))
    assert.equal(new Set(ids).size, 4)
    const alert = (await (await request.get('/wiki/api/notifications')).json()).find(a => a.Kind === 'pageTask' && a.Page === p.id)
    assert.equal(alert.Block, ids[1])
    await tab.goto('/wiki/?notice=pageTask-' + alert.ID)
    await tab.locator('.document[data-page="' + p.id + '"] .ProseMirror .block-link-target[data-knovia-block="' + ids[1] + '"]').waitFor()
    await tab.locator('[data-my-tasks]').click()
    const inbox = tab.getByRole('dialog', { name: mine })
    await inbox.locator('[data-task-block="' + ids[1] + '"] button').first().click()
    await inbox.waitFor({ state: 'hidden' })
    await tab.locator('.mode-switch[aria-checked=false]').click()
    const save = tab.waitForResponse(r => r.request().method() === 'PUT' && new URL(r.url()).pathname === path)
    await editor.locator('input[type=checkbox]').first().click()
    assert.ok((await save).ok())
    const persisted = await (await request.get(path)).json()
    assert.match(persisted.html, /<li[^>]*data-checked="true"/)
    await tab.reload()
    const checks = tab.locator('.editor-host .ProseMirror input[type=checkbox]')
    await checks.first().waitFor()
    assert.deepEqual(await checks.evaluateAll(nodes => nodes.map(item => item.checked)), [true, false, false, false])
    const result = await (await request.get('/wiki/api/tasks')).json()
    assert.deepEqual(result.items.filter(item => item.pageId === p.id).map(item => item.block), [ids[1]])
  }
  assert.deepEqual(errors, [])
})

test('a reader reports completion once and an editor confirms by checking the item', async t => {
  const { context, request, browser, baseURL, create } = await testWorkspace(t)
  const inviter = await memberInviter(t, request, baseURL)
  const account = { email: 'task-reader@example.test', password: 'reader password', name: 'Task reader' }
  const { users } = await inviter.add(account)
  const user = users.find(x => x.email === account.email).id
  const member = await browser.newContext({ baseURL })
  assert.ok((await member.request.post('/api/login', { data: account })).ok())
  await inviteSpace(request, member.request, 1, user)
  const doc = await create('/api/pages', { space: 1, title: 'Agenda' })
  const path = '/api/pages/' + doc.id
  const grants = role => request.put(path + '/permissions', { data: { restricted: true, defaultRole: 'none', grants: [{ user, role }] } })
  assert.ok((await grants('view')).ok())
  const block = 'kb-' + 'f'.repeat(32)
  const html = '<ul data-type="taskList"><li data-checked="false" data-type="taskItem"><p data-knovia-block="' + block + '">Submit report</p></li></ul>'
  assert.ok((await request.put(path, { data: { title: doc.title, html, taskFormat: 1, taskChanges: [{ assignee: user, block }] } })).ok())
  const reader = await member.newPage()
  const editor = await context.newPage()
  for (const tab of [reader, editor]) tab.setDefaultTimeout(6000)
  await reader.goto('/?page=' + doc.id)
  await reader.locator('[data-my-tasks]').click()
  await reader.locator('[data-task-feedback]').click()
  await reader.locator('.my-tasks').getByText('待编辑者确认').waitFor()
  assert.equal((await (await request.get(path)).json()).revision, 1)
  await editor.goto('/?space=1')
  await editor.locator('[data-notification-bell]').click()
  await editor.locator('.inbox-dialog [data-key^=pageTask]').click()
  await editor.locator('.inbox-dialog').getByRole('button', { name: '定位任务' }).click()
  await editor.locator('.block-link-target').waitFor()
  await editor.locator('.mode-switch').click()
  await editor.locator('.ProseMirror[contenteditable=true] li p').click()
  await editor.locator('[data-task-settings]').click()
  await editor.locator('.task-settings .task-hint').waitFor()
  await editor.keyboard.press('Escape')
  const saving = editor.waitForResponse(r => r.request().method() === 'PUT' && new URL(r.url()).pathname === path)
  await editor.locator('.editor-host .ProseMirror input[type=checkbox]').click()
  assert.ok((await saving).ok())
  await reader.evaluate(() => window.dispatchEvent(new Event('focus')))
  await reader.locator('.my-tasks').getByText('暂无待办任务').waitFor()
  assert.equal((await (await request.get('/api/notifications')).json()).some(item => item.Kind === 'pageTask'), false)
  await reader.keyboard.press('Escape')
  assert.ok((await grants('edit')).ok())
  await reader.reload()
  await reader.locator('.mode-switch').click()
  await reader.locator('.ProseMirror[contenteditable=true] li p').click()
  await reader.locator('[data-task-settings]').click()
  await reader.locator('.task-settings').waitFor()
  assert.ok((await grants('view')).ok())
  await reader.evaluate(() => window.dispatchEvent(new Event('focus')))
  await reader.locator('.task-settings').waitFor({ state: 'detached' })
})

test('source conversion previews a lost assignment and cancellation leaves the task untouched', async t => {
  const { context, request, create } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: 'Source' })
  const path = '/api/pages/' + doc.id
  const block = 'kb-' + 'e'.repeat(32)
  const html = '<ul data-type="taskList"><li data-checked="false" data-type="taskItem"><p data-knovia-block="' + block + '">Review minutes</p></li></ul>'
  const taskChanges = [{ assignee: 1, block, due: '2034-04-23' }]
  assert.ok((await request.put(path, { data: { title: doc.title, html, taskFormat: 1, taskChanges } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.goto('/?page=' + doc.id)
  await tab.locator('.mode-switch').click()
  await tab.locator('.source-toggle').click()
  const source = tab.locator('.source-text[aria-readonly=false]')
  await source.waitFor()
  const confirm = tab.waitForEvent('dialog')
  await source.fill('Updated minutes')
  const prompt = await confirm
  assert.match(prompt.message(), /Review minutes.*作者 \(#1\).*2034-04-23/)
  await prompt.dismiss()
  await tab.locator('.source-status').filter({ hasText: '已取消保存，源码修改仍保留。' }).waitFor()
  assert.equal((await (await request.get('/api/tasks')).json()).count, 1)
  const retry = tab.waitForEvent('dialog')
  await source.fill('Updated again')
  await (await retry).accept()
  await tab.getByText('源码已保存', { exact: true }).waitFor()
  assert.equal((await (await request.get('/api/tasks')).json()).count, 0)
})

test('a long English task fits a phone in read and edit mode with My tasks open', async t => {
  const { context, request, create } = await testWorkspace(t)
  assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language: 'en' } })).ok())
  const doc = await create('/api/pages', { space: 1, title: 'Long task' })
  const block = 'kb-' + 'c'.repeat(32)
  const text = 'ExportableDeploymentGuideWithRoomForEdits-'.repeat(3)
  const html = '<ul data-type="taskList"><li data-type="taskItem" data-checked="false"><p data-knovia-block="' + block + '">' + text + '</p></li></ul>'
  assert.ok((await request.put('/api/pages/' + doc.id, { data: { title: doc.title, html, taskFormat: 1, taskChanges: [{ block, assignee: 1 }] } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  for (const width of [320, 390]) {
    await tab.setViewportSize({ width, height: 710 })
    await tab.goto('/?page=' + doc.id)
    for (const editing of [false, true]) {
      if (editing) await tab.locator('.mode-switch').click()
      const row = tab.locator('.editor-host .ProseMirror[contenteditable=' + editing + '] li p')
      await row.waitFor()
      assert.equal(await row.textContent(), text)
      const fits = () => row.evaluate(el => document.documentElement.scrollWidth <= innerWidth + 1 &&
        el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= innerWidth + 1)
      assert.ok(await fits(), 'task overflows at ' + width + ' in ' + (editing ? 'edit' : 'read') + ' mode')
      await tab.locator('.mobile-nav-toggle').click()
      await tab.locator('[data-my-tasks]').click()
      const dialog = tab.getByRole('dialog', { name: 'My tasks' })
      await dialog.getByText(text).waitFor()
      assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
      assert.ok(await fits())
      await dialog.locator('header button').click()
      await tab.locator('.mobile-nav-backdrop').click({ position: { x: width - 2, y: 100 } })
    }
  }
})

async function taskDraft(t, { assigned = true, guestRole = 'view', namesake = false, guestAuthor = false } = {}) {
  const { context, request, browser, baseURL, create } = await testWorkspace(t)
  const inviter = await memberInviter(t, request, baseURL)
  async function addReader(name) {
    const account = { email: name + '@example.test', password: 'guest password', name }
    const { users } = await inviter.add(account)
    const id = users.find(x => x.email === account.email).id
    const tab = await browser.newPage({ baseURL })
    tab.setDefaultTimeout(6000)
    assert.ok((await tab.request.post('/api/login', { data: account })).ok())
    await inviteSpace(request, tab.request, 1, id)
    if (namesake) assert.ok((await tab.request.post('/api/account/profile', { data: { name: '赵辰' } })).ok())
    return { id, tab }
  }
  const guest = await addReader('guest')
  const other = namesake ? await addReader('second') : null
  const reviewer = guestAuthor ? await addReader('reviewer') : null
  const doc = await create('/api/pages', { space: 1, title: 'Protected rows' })
  const path = '/api/pages/' + doc.id
  const access = role => request.put(path + '/permissions', { data: {
    restricted: true, defaultRole: 'view', grants: [{ user: guest.id, role }, ...(reviewer ? [{ user: reviewer.id, role: 'edit' }] : [])],
  } })
  assert.ok((await access('view')).ok())
  const block = 'kb-' + 'b'.repeat(32)
  const row = (id, name) => '<li data-type="taskItem" data-checked="false"><p data-knovia-block="' + id + '">' + name + '</p></li>'
  const html = '<ul data-type="taskList">' + row('kb-' + 'a'.repeat(32), 'Ordinary') + row(block, 'Protected') + '</ul><p>Other text</p>'
  const taskChanges = [{ block, assignee: guest.id, due: '2034-05-17', remind: true }]
  assert.ok((await request.put(path, { data: { title: doc.title, html, taskFormat: 1, taskChanges: assigned ? taskChanges : [] } })).ok())
  const review = path + '/review'
  const draft = review + '/draft'
  assert.ok((await request.put(review, { data: { enabled: true, reviewer: reviewer?.id ?? 1, expectedSettingsRevision: 0, draftMemberIds: [guest.id] } })).ok())
  if (guestAuthor) assert.ok((await access('edit')).ok())
  assert.equal((await (guestAuthor ? guest.tab.request : request).post(draft)).status(), 201)
  if (guestAuthor || guestRole === 'edit') assert.ok((await access(guestRole)).ok())
  const url = '/?page=' + doc.id
  const tab = namesake ? await context.newPage() : guest.tab
  tab.setDefaultTimeout(6000)
  await tab.goto(url)
  await tab.getByRole('button', { name: '打开草稿', exact: true }).click()
  const editor = tab.locator('.review-editor .ProseMirror[contenteditable=true]')
  const checks = editor.locator('input[type=checkbox]')
  await checks.nth(1).waitFor()
  const put = r => r.request().method() === 'PUT' && new URL(r.url()).pathname === draft
  const draftPage = async () => (await request.get(draft)).json()
  const saveText = async text => {
    const save = tab.waitForResponse(put)
    await editor.locator('p').last().click()
    await tab.keyboard.press('End')
    await tab.keyboard.insertText(text)
    assert.equal((await save).status(), 200)
    assert.ok((await draftPage()).html.includes(text))
  }
  return { guest, other, tab, editor, checks, taskChanges, put, saveText, review, draft, draftPage, request, access }
}

test('invited draft writers keep assigned checkboxes intact and can still edit other rows', async t => {
  const { tab, checks, put, saveText } = await taskDraft(t)
  const rejected = []
  tab.on('response', r => { if (put(r) && !r.ok()) rejected.push(r.status()) })
  assert.equal(await tab.locator('.review-dialog [data-task-settings]').count(), 0)
  await checks.nth(1).click()
  assert.equal(await checks.nth(1).isChecked(), false)
  await saveText(' after checkbox')
  const saved = tab.waitForResponse(put)
  await checks.first().click()
  assert.equal((await saved).status(), 200)
  assert.equal(await checks.first().isChecked(), true)
  assert.deepEqual(rejected, [])
})

test('invited draft writers cannot delete an assigned row by spanning it in a selection', async t => {
  const { tab, editor, checks, put, saveText, draftPage } = await taskDraft(t)
  const rejected = []
  tab.on('response', r => { if (put(r) && !r.ok()) rejected.push(r.status()) })
  await editor.evaluate(el => {
    el.focus()
    const [first, , last] = el.querySelectorAll('p')
    getSelection().setBaseAndExtent(first.firstChild, first.firstChild.length, last.firstChild, 0)
  })
  await tab.waitForFunction(() => getSelection().toString().includes('Protected'))
  await tab.keyboard.press('Backspace')
  assert.equal(await checks.count(), 2)
  await saveText(' after range')
  const html = (await draftPage()).html
  assert.match(html, /data-checked="false".*Ordinary.*data-checked="false".*Protected.*after range/)
  assert.deepEqual(rejected, [])
})

for (const conflict of ['new assignment', 'reduced rights', 'unrelated text']) {
  const unrelated = conflict === 'unrelated text'
  const title = unrelated ? 'assignment arriving during a text edit still merges unrelated text'
    : 'unsaved task conflict after ' + conflict + ' keeps a recoverable local copy and ends retries'
  test(title, async t => {
    const reduced = conflict === 'reduced rights'
    const { tab, editor, checks, draft, request, access, draftPage, taskChanges, saveText, put } = await taskDraft(t, {
      assigned: reduced, guestRole: reduced ? 'edit' : 'view',
    })
    const held = tab.waitForRequest(r => r.method() === 'PUT' && new URL(r.url()).pathname === draft)
    const release = Promise.withResolvers()
    let puts = 0
    await tab.route('**' + draft + '?*', async route => {
      if (route.request().method() === 'PUT') {
        puts++
        await release.promise
      }
      await route.continue()
    })
    const merged = unrelated && tab.waitForResponse(r => put(r) && r.ok())
    try {
      if (!unrelated) await checks.nth(1).click()
      await editor.locator('p').last().click()
      await tab.keyboard.press('End')
      await tab.keyboard.insertText('keep this local note')
      await held
      if (reduced) assert.ok((await access('view')).ok())
      else {
        const current = await draftPage()
        const reply = await request.put(draft, { data: { ...current, taskFormat: 1, taskChanges } })
        assert.equal(reply.status(), 200, await reply.text())
      }
    } finally {
      release.resolve()
    }
    const recovery = tab.locator('.task-draft-conflict')
    if (unrelated) {
      await merged
      assert.equal(puts, 2)
      assert.match((await draftPage()).html, /keep this local note/)
      assert.equal(await recovery.count(), 0)
      await checks.nth(1).click()
      assert.equal(await checks.nth(1).isChecked(), false)
      return
    }
    await recovery.getByText(/任务或权限已变化/).waitFor()
    await recovery.locator('[data-continue-draft]').click()
    await recovery.waitFor({ state: 'hidden' })
    await tab.waitForFunction(() => !document.querySelector('.review-editor .ProseMirror')?.textContent.includes('keep this local note'))
    await checks.nth(1).waitFor()
    assert.equal(await checks.nth(1).isChecked(), false)
    assert.equal(puts, 1)
    await saveText(' fresh note')
    assert.ok(await tab.evaluate(() => Object.keys(localStorage).some(key =>
      key.includes(':review:') && key.includes(':replaced:') && JSON.parse(localStorage[key]).text.includes('keep this local note'))))
  })
}

test('same-name recipients are distinct in task settings and review impact', async t => {
  const { tab, editor, guest, other } = await taskDraft(t, { namesake: true })
  await editor.locator('li p').nth(1).click()
  await tab.locator('.review-dialog [data-task-settings]').click()
  const picker = tab.locator('.task-settings select[name=assignee]')
  for (const { id } of [guest, other]) {
    const label = '赵辰 (#' + id + ') · 仅可反馈'
    assert.equal(await picker.locator('option[value="' + id + '"]').textContent(), label)
  }
  await picker.selectOption(String(other.id))
  await tab.locator('.task-settings button[type=submit]').click()
  await tab.locator('.task-settings').waitFor({ state: 'hidden' })
  await tab.locator('.review-tabs button').last().click()
  await tab.locator('.task-review').getByText('赵辰 (#' + other.id + ')', { exact: false }).waitFor()
})

for (const code of [404, 409]) {
  test('a pending review submission stops when task save returns ' + code + ' and requires a fresh confirmation', async t => {
    const reduced = code === 404
    const { tab, editor, checks, review, draft, request, access, draftPage, taskChanges, saveText, put } = await taskDraft(t, {
      guestAuthor: true, assigned: reduced, guestRole: reduced ? 'edit' : 'view',
    })
    const submit = tab.getByRole('button', { name: '提交审阅', exact: true })
    const confirm = tab.getByRole('dialog', { name: '提交审阅', exact: true })
    const actions = []
    const isAction = r => r.method() === 'POST' && new URL(r.url()).pathname === review + '/actions'
    tab.on('request', r => { if (isAction(r)) actions.push(r.postDataJSON().action) })
    const held = tab.waitForRequest(r => r.method() === 'PUT' && new URL(r.url()).pathname === draft)
    const release = Promise.withResolvers()
    await tab.route('**' + draft + '?*', async route => {
      if (route.request().method() === 'PUT') await release.promise
      await route.continue()
    })
    const reply = tab.waitForResponse(put)
    let form
    try {
      await checks.nth(1).click()
      await editor.locator('p').last().click()
      await tab.keyboard.insertText('unsubmitted note')
      await held
      await submit.click()
      await confirm.getByRole('button', { name: '提交审阅', exact: true }).click()
      form = await confirm.locator('form[data-busy]').elementHandle()
      if (reduced) assert.ok((await access('view')).ok())
      else {
        const current = await draftPage()
        assert.equal((await request.put(draft, { data: { ...current, taskFormat: 1, taskChanges } })).status(), 200)
      }
    } finally {
      release.resolve()
    }
    assert.equal((await reply).status(), code)
    const recovery = tab.locator('.task-draft-conflict')
    await recovery.waitFor()
    await tab.waitForFunction(node => !node.dataset.busy, form)
    assert.deepEqual(actions, [])
    const state = async () => (await (await request.get(review)).json()).draft.state
    assert.equal(await state(), 'draft')
    assert.doesNotMatch((await draftPage()).html, /unsubmitted note/)
    assert.equal(await recovery.count(), 1)
    await recovery.locator('[data-continue-draft]').click()
    await editor.waitFor()
    assert.equal(await form.evaluate(node => node.isConnected), false)
    assert.equal(await confirm.count(), 0)
    assert.equal(await checks.nth(1).isChecked(), false)
    assert.equal(await tab.evaluate(() => Object.keys(localStorage).filter(key =>
      key.includes(':review:') && key.includes(':replaced:') && JSON.parse(localStorage[key]).text.includes('unsubmitted note')).length), 1)
    await saveText(' explicitly resubmitted')
    await submit.click()
    assert.deepEqual(actions, [])
    const posted = tab.waitForResponse(r => isAction(r.request()))
    await confirm.getByRole('button', { name: '提交审阅', exact: true }).click()
    assert.equal((await posted).status(), 200)
    assert.deepEqual(actions, ['submit'])
    assert.equal(await state(), 'pending')
    assert.match((await draftPage()).html, /explicitly resubmitted/)
  })
}
