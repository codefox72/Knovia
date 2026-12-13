import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'
import { chooseOption } from './select-controls.js'
import { memberInviter } from './smtp-inbox.js'

async function reviewWorkspace(t, defaultRole = 'edit') {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-document-review-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listener = createServer()
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve))
  const listen = `127.0.0.1:${listener.address().port}`
  await new Promise(resolve => listener.close(resolve))
  const baseURL = `http://${listen}`
  const child = spawn(binary, ['-listen', listen, '-data', dir])
  t.after(() => child.exitCode !== null || child.signalCode !== null ? undefined : new Promise(resolve => {
    child.once('exit', resolve)
    child.kill()
  }))
  const deadline = Date.now() + 20000
  while (!await fetch(`${baseURL}/api/session`).then(res => res.ok).catch(() => false)) {
    assert.equal(child.exitCode ?? child.signalCode, null, 'test service exited before startup')
    assert.ok(Date.now() < deadline, 'test service did not become ready')
    await delay(100)
  }
  const browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const admin = await browser.newPage({ baseURL })
  const password = 'initial-password'
  const request = admin.request
  async function succeeded(pending, code = 200) {
    const response = await pending
    assert.equal(response.status(), code, await response.text())
    return response.json()
  }
  await succeeded(request.post('/api/setup', { data: { name: '管理员', email: 'admin@example.test', password } }), 201)
  await succeeded(request.post('/api/admin', { data: { action: 'space', space: 1, name: '研发空间', defaultRole } }))
  const inviter = await memberInviter(t, request, baseURL)
  async function member(name, address) {
    const email = `${address}@example.test`
    const { users } = await inviter.add({ name, email, password })
    const { id } = users.find(user => user.email === email)
    await succeeded(request.post('/api/admin', { data: { action: 'spaceMember', space: 1, user: id } }))
    const page = await browser.newPage({ baseURL })
    await succeeded(page.request.post('/api/login', { data: { email, password } }))
    return { page, id }
  }
  return { admin, request, member, succeeded, browser, baseURL }
}

test('a shared draft goes through multi-reviewer decisions, resubmission and disposal while the formal link stays readable', { timeout: 150000 }, async t => {
  const { admin, request, member, succeeded, browser, baseURL } = await reviewWorkspace(t)
  const anonymous = await browser.newContext({ baseURL })
  const author = await member('小李', 'author')
  const collaborator = await member('小陈', 'collaborator')
  const reviewer = await member('小王', 'reviewer')
  const reader = await member('读者', 'reader')
  const outsider = await member('普通编辑', 'uninvited')
  const { id } = await succeeded(request.post('/api/pages', { data: { space: 1, title: '接口对接说明' } }), 201)
  const path = `/api/pages/${id}`
  const address = `/?page=${id}`
  await succeeded(request.put(path, { data: { title: '接口对接说明', body: '超时 15 秒', html: '<p>超时 15 秒</p>', revision: 0 } }))
  const { share: { token: shareId } } = await succeeded(request.put(path + '/share', { data: {} }))
  const publicPath = `/api/public/${shareId}`
  await admin.goto(address)
  await admin.getByRole('button', { name: '更多', exact: true }).click()
  await admin.getByRole('menuitem', { name: '启用审阅发布', exact: true }).click()
  const settings = admin.getByRole('dialog', { name: '启用审阅发布', exact: true })
  await settings.getByRole('button', { name: '启用审阅发布', exact: true }).click()
  await settings.getByRole('alert').filter({ hasText: '请选择成员' }).waitFor()
  await settings.getByRole('button', { name: '加入我' }).click()
  await settings.getByRole('button', { name: '移除管理员' }).click()
  await chooseOption(settings.getByRole('group', { name: '页面审阅人' }).getByRole('combobox'), reviewer.id)
  assert.equal(await settings.getByRole('group', { name: '发布规则' }).getByRole('radio').count(), 0)
  await settings.getByRole('radio', { name: /^持续审阅/ }).check()
  await chooseOption(settings.getByRole('group', { name: '页面审阅人' }).getByRole('combobox'), reader.id)
  await settings.getByRole('radio', { name: /^全员通过/ }).check()
  await settings.getByRole('button', { name: '启用审阅发布', exact: true }).click()
  await admin.getByRole('region', { name: '发布状态' }).waitFor()

  await succeeded(author.page.request.put('/api/account/preferences', { data: { theme: 'system', fullWidth: true, toolbar: true } }))
  await author.page.goto(address)
  await author.page.getByRole('button', { name: '创建草稿', exact: true }).click()
  const draft = tab => tab.getByRole('dialog', { name: '页面审阅', exact: true })
  const edit = tab => draft(tab).locator('.review-editor .tiptap')
  async function waitForDraftBody(tab, text) {
    await tab.waitForFunction(text => {
      const copy = document.querySelector('.review-editor .tiptap')?.cloneNode(true)
      copy?.querySelectorAll('.remote-cursor').forEach(cursor => cursor.remove())
      return copy?.textContent.includes(text)
    }, text)
  }
  const authorDraft = draft(author.page)
  await edit(author.page).waitFor()
  const viewSize = author.page.viewportSize()
  const frame = await authorDraft.boundingBox()
  const writingArea = await edit(author.page).boundingBox()
  assert.ok(frame.width >= viewSize.width - 2 && frame.height >= viewSize.height - 2, JSON.stringify(frame))
  assert.ok(writingArea.width >= viewSize.width * 0.75 && writingArea.height >= viewSize.height * 0.62, JSON.stringify(writingArea))
  const records = authorDraft.getByRole('button', { name: '审阅记录', exact: true })
  assert.equal(await records.getAttribute('aria-expanded'), 'false')
  const canvas = authorDraft.locator('.review-canvas')
  await edit(author.page).fill(Array.from({ length: 80 }, (_, i) => `接口说明第 ${i + 1} 段`).join('\n'))
  const pinned = authorDraft.getByRole('toolbar', { name: '常用格式' })
  assert.equal(await authorDraft.getByRole('button', { name: '插入与排版' }).count(), 0)
  await pinned.getByRole('button', { name: '插入', exact: true }).click()
  await authorDraft.getByRole('menuitem', { name: '上传附件' }).waitFor()
  await author.page.keyboard.press('Escape')
  const pinnedPosition = await pinned.boundingBox()
  const submitPosition = await authorDraft.getByRole('button', { name: '提交审阅', exact: true }).boundingBox()
  await canvas.evaluate(el => { el.scrollTop = el.scrollHeight })
  assert.ok(await canvas.evaluate(el => el.scrollTop > 100))
  assert.deepEqual(await pinned.boundingBox(), pinnedPosition)
  assert.ok(pinnedPosition.y + pinnedPosition.height <= (await canvas.boundingBox()).y)
  assert.deepEqual(await authorDraft.getByRole('button', { name: '提交审阅', exact: true }).boundingBox(), submitPosition)
  await records.click()
  await authorDraft.getByRole('complementary', { name: '审阅详情' }).waitFor()
  await authorDraft.getByRole('button', { name: '收起审阅记录' }).click()
  assert.match(await edit(author.page).innerText(), /接口说明第 80 段/)
  await author.page.setViewportSize({ width: 390, height: 780 })
  await pinned.getByRole('button', { name: '更多工具' }).click()
  await authorDraft.getByRole('menuitem', { name: '链接到空间页面' }).waitFor()
  await author.page.keyboard.press('Escape')
  await records.click()
  assert.equal(await canvas.isVisible(), false)
  await author.page.keyboard.press('Escape')
  await authorDraft.waitFor()
  assert.equal(await canvas.isVisible(), true)
  assert.equal(await authorDraft.evaluate(el => el.scrollWidth <= innerWidth), true)
  await author.page.setViewportSize(viewSize)
  const previousEditor = await edit(author.page).elementHandle()
  await authorDraft.getByRole('button', { name: '刷新状态' }).click()
  await author.page.waitForFunction(node => !node.isConnected, previousEditor)
  assert.match(await edit(author.page).innerText(), /接口说明第 80 段/)
  assert.ok(await canvas.evaluate(el => el.scrollTop > 100))
  await edit(author.page).fill('超时 30 秒')
  assert.equal(await authorDraft.getByRole('button', { name: '邀请协作' }).count(), 0)
  const channel = collaborator.page.waitForEvent('websocket', { predicate: socket => /\/review\/draft\/\d+\/collaboration$/.test(socket.url()) })
  await collaborator.page.goto(address)
  await collaborator.page.getByRole('button', { name: '打开草稿', exact: true }).click()
  const socket = await channel
  const draftInsert = draft(collaborator.page).getByRole('button', { name: '插入与排版' })
  await draftInsert.click()
  assert.equal(await draft(collaborator.page).getByRole('menuitem').count(), 14)
  await collaborator.page.keyboard.press('Escape')
  const online = tab => draft(tab).getByLabel('草稿在线成员')
  await online(author.page).filter({ hasText: '小陈' }).waitFor()
  await online(collaborator.page).filter({ hasText: '小李' }).waitFor()
  await edit(collaborator.page).locator('.remote-cursor').filter({ hasText: '小李' }).waitFor({ state: 'attached' })
  await edit(author.page).locator('.remote-cursor').filter({ hasText: '小陈' }).waitFor({ state: 'attached' })
  await edit(author.page).fill('超时 30 秒，等待重试')
  await waitForDraftBody(collaborator.page, '等待重试')
  const pushed = socket.waitForEvent('framereceived', { predicate: ({ payload }) => Boolean(JSON.parse(payload).delta) })
  await edit(collaborator.page).fill('超时 30 秒，保留重试一次')
  await pushed
  await waitForDraftBody(author.page, '保留重试一次')
  // Both editors type before the autosave debounce expires.
  await Promise.all([author, collaborator].map(person => edit(person.page).press('ControlOrMeta+End')))
  await Promise.all([author.page.keyboard.insertText('甲'), collaborator.page.keyboard.insertText('乙')])
  for (const person of [author, collaborator]) {
    await person.page.waitForFunction(() => {
      const value = document.querySelector('.review-editor .tiptap').textContent
      return value.includes('甲') && value.includes('乙')
    })
  }
  await reviewer.page.goto(address)
  await reviewer.page.getByRole('button', { name: '打开草稿' }).click()
  await online(author.page).filter({ hasText: '小王' }).waitFor()
  await draft(reviewer.page).getByRole('button', { name: '返回正式页' }).click()
  const draftUpload = url => url.pathname === path + '/review/draft/files'
  let failUploads
  const uploadsHeld = new Promise(resolve => { failUploads = resolve })
  await author.page.route(draftUpload, async route => {
    await uploadsHeld
    await route.fulfill({ status: 503, json: { error: '上传中断' } })
  })
  await pinned.getByRole('button', { name: '插入', exact: true }).click()
  const [picker] = await Promise.all([
    author.page.waitForEvent('filechooser'),
    authorDraft.getByRole('menuitem', { name: '上传附件', exact: true }).click(),
  ])
  await picker.setFiles([
    { name: '联调补充.txt', mimeType: 'text/plain', buffer: Buffer.from('draft attachment') },
    { name: '临时笔记.txt', mimeType: 'text/plain', buffer: Buffer.from('omit this attachment') },
  ])
  await authorDraft.getByRole('button', { name: '提交审阅', exact: true }).click()
  const blockedSubmit = author.page.getByRole('dialog', { name: '提交审阅', exact: true })
  await blockedSubmit.getByRole('button', { name: '提交审阅', exact: true }).click()
  await blockedSubmit.locator('form[data-busy]').waitFor()
  failUploads()
  await blockedSubmit.getByRole('alert').filter({ hasText: '有 2 个附件未能插入' }).waitFor()
  assert.equal((await succeeded(author.page.request.get(path + '/review'))).draft.state, 'draft')
  await blockedSubmit.getByRole('button', { name: '关闭' }).click()
  await author.page.unroute(draftUpload)
  await authorDraft.getByRole('button', { name: '移除 临时笔记.txt' }).click()
  await authorDraft.getByRole('button', { name: '重试 联调补充.txt' }).click()
  const attachment = edit(author.page).getByRole('link', { name: '联调补充.txt' })
  await attachment.waitFor()
  const file = await attachment.getAttribute('href')
  await authorDraft.getByRole('button', { name: '附件', exact: true }).click()
  const draftFiles = author.page.getByRole('dialog', { name: '附件', exact: true })
  await draftFiles.getByRole('button', { name: '联调补充.txt' }).click()
  const preview = author.page.getByRole('dialog', { name: '附件预览' })
  assert.match(await preview.getByRole('link', { name: '下载原文件' }).getAttribute('href'), /\?download=1$/)
  await preview.getByRole('button', { name: '关闭' }).click()
  await draftFiles.getByRole('button', { name: '关闭' }).click()
  assert.equal((await reader.page.request.get(file)).status(), 200)
  const sharedFile = publicPath + '/' + id + file
  assert.equal((await anonymous.request.get(file)).status(), 401)
  assert.equal((await anonymous.request.get(sharedFile)).status(), 404)
  assert.equal((await outsider.page.request.get(`${path}/review/draft`)).status(), 200)
  assert.deepEqual(await succeeded(reader.page.request.get('/api/search', { params: { q: '保留重试一次' } })), [])
  assert.match((await succeeded(reader.page.request.get(path))).body, /15 秒/)
  assert.match((await succeeded(anonymous.request.get(publicPath))).page.html, /15 秒/)

  async function submit() {
    await authorDraft.getByRole('button', { name: '提交审阅', exact: true }).click()
    const form = author.page.getByRole('dialog', { name: '提交审阅', exact: true })
    await form.getByText('小王', { exact: true }).waitFor()
    await form.getByText('读者', { exact: true }).waitFor()
    assert.equal(await form.getByRole('combobox').count(), 0)
    await form.getByLabel('修改说明').fill('确认联调参数')
    await form.getByRole('button', { name: '提交审阅', exact: true }).click()
    await form.waitFor({ state: 'hidden' })
    await authorDraft.getByText('待审阅', { exact: true }).waitFor()
  }
  await submit()
  const submitted = await succeeded(author.page.request.get(path + '/review/compare'))
  assert.match(submitted.after.html, /联调补充\.txt/)
  assert.doesNotMatch(submitted.after.html, /临时笔记\.txt/)
  const reviewAlerts = await succeeded(reviewer.page.request.get('/api/notifications'))
  assert.ok(reviewAlerts.some(alert => alert.Kind === 'reviewRequest' && alert.Page === id))
  await reader.page.goto('/?space=1')
  const overview = reader.page.getByRole('region', { name: '进行中的草稿' })
  await overview.getByRole('button', { name: /接口对接说明.*待我审阅/ }).click()
  const readerDraft = draft(reader.page)
  await readerDraft.getByRole('button', { name: '同意本版', exact: true }).click()
  await readerDraft.getByText('你已同意本版').waitFor()
  assert.equal(await readerDraft.getByRole('button', { name: '退回修改' }).count(), 0)
  assert.match((await succeeded(anonymous.request.get(publicPath))).page.html, /15 秒/)
  await reviewer.page.goto(address)
  await reviewer.page.getByRole('button', { name: '开始审阅', exact: true }).waitFor()
  await reviewer.page.getByRole('button', { name: '通知', exact: true }).click()
  await reviewer.page.getByRole('dialog', { name: '通知', exact: true }).getByRole('button', { name: /请你审阅/ }).click()
  const reviewerDraft = draft(reviewer.page)
  await reviewerDraft.getByRole('complementary', { name: '审阅详情' }).waitFor()
  await reviewerDraft.getByRole('button', { name: '收起审阅记录' }).click()
  await reviewer.page.setViewportSize({ width: 390, height: 780 })
  const bounds = await reviewerDraft.boundingBox()
  assert.ok(bounds && bounds.x >= 0 && bounds.x + bounds.width <= 390)
  await reviewerDraft.locator('del').first().waitFor()
  await reviewerDraft.locator('ins').first().waitFor()
  await reviewerDraft.getByRole('button', { name: '页面预览' }).click()
  await reviewerDraft.getByRole('heading', { name: '草稿预览' }).waitFor()
  await reviewerDraft.getByRole('button', { name: '审阅记录', exact: true }).click()
  const position = reviewerDraft.getByRole('combobox', { name: '评论位置' })
  await position.selectOption({ index: 1 })
  await reviewerDraft.getByLabel('审阅意见', { exact: true }).fill('请在这段补充失败处理')
  const commentSaved = reviewer.page.waitForResponse(response => response.url().endsWith('/review/actions') && response.request().method() === 'POST')
  await reviewerDraft.getByRole('button', { name: '添加意见' }).click()
  const posted = await succeeded(commentSaved)
  assert.match(posted.draft.comments.at(-1).section, /超时|联调/)
  assert.equal(posted.draft.round.reviewers.find(person => person.id === reviewer.id).decision, 'pending')
  await reviewerDraft.locator('blockquote button').first().click()
  assert.ok(await reviewerDraft.locator('.review-preview > section:last-child .prose').evaluate(node => node.contains(document.activeElement)))
  await reviewerDraft.getByRole('button', { name: '退回修改', exact: true }).click()
  const feedback = reviewer.page.getByRole('dialog', { name: '退回修改', exact: true })
  await feedback.getByLabel('退回原因').fill('请说明超时后的重试次数')
  await feedback.getByRole('combobox', { name: '对应段落' }).selectOption({ index: 1 })
  await feedback.getByRole('button', { name: '退回修改', exact: true }).click()
  await feedback.waitFor({ state: 'hidden' })
  const authorAlerts = await succeeded(author.page.request.get('/api/notifications'))
  assert.ok(authorAlerts.some(alert => alert.Kind === 'reviewResult' && alert.Page === id))
  await authorDraft.getByRole('region', { name: '退回原因' }).getByText('请说明超时后的重试次数').waitFor()
  assert.equal(await records.getAttribute('aria-expanded'), 'false')
  await authorDraft.getByRole('button', { name: '返回正式页' }).click()
  await author.page.getByRole('button', { name: '通知', exact: true }).click()
  await author.page.getByRole('dialog', { name: '通知', exact: true }).getByRole('button', { name: /审阅结果/ }).click()
  await authorDraft.getByRole('region', { name: '退回原因' }).getByText('请说明超时后的重试次数').waitFor()
  await edit(author.page).press('End')
  await edit(author.page).press('Enter')
  await author.page.keyboard.insertText('说明：超时仅重试一次')
  await submit()

  // A notification opens its own round. It cannot cast a vote in the resubmission.
  assert.equal(await reviewerDraft.getByRole('button', { name: '退回修改' }).count(), 0)
  await reviewerDraft.getByRole('button', { name: '打开本轮记录' }).click()
  const oldRound = reviewer.page.getByRole('dialog', { name: '审阅记录', exact: true })
  await oldRound.getByText('请说明超时后的重试次数', { exact: true }).waitFor()
  assert.equal(await oldRound.getByRole('button', { name: '同意本版' }).count(), 0)
  for (const person of [reader, reviewer]) {
    await person.page.goto(address)
    await person.page.getByRole('button', { name: '开始审阅', exact: true }).click()
  }
  await readerDraft.getByRole('region', { name: '上次审阅' }).getByText(/你上次同意了此稿/).waitFor()
  const prior = reviewerDraft.getByRole('region', { name: '上次审阅' })
  await prior.getByText(/你上次退回了此稿/).waitFor()
  await prior.getByText('请说明超时后的重试次数', { exact: true }).waitFor()
  await prior.getByText(/请在这段补充失败处理/).waitFor()
  await reviewerDraft.locator('.review-diff ins').filter({ hasText: /超时仅重试一次/ }).waitFor()
  assert.doesNotMatch(await reviewerDraft.locator('.review-diff').innerText(), /15 秒/)
  await reviewerDraft.getByRole('button', { name: '与正式版比较' }).click()
  await reviewerDraft.locator('.review-diff del').filter({ hasText: /15/ }).waitFor()
  await reviewerDraft.getByRole('button', { name: '同意本版', exact: true }).click()
  await reviewerDraft.getByText('你已同意本版').waitFor()
  await readerDraft.getByRole('button', { name: '同意并发布', exact: true }).click()
  await readerDraft.waitFor({ state: 'hidden' })
  assert.match((await succeeded(reader.page.request.get(path))).body, /30 秒/)
  assert.match((await succeeded(anonymous.request.get(publicPath))).page.html, /30 秒/)
  assert.equal((await reader.page.request.get(file)).status(), 200)
  assert.equal((await anonymous.request.get(file)).status(), 401)
  assert.equal((await anonymous.request.get(sharedFile)).status(), 200)
  const hits = await succeeded(reader.page.request.get('/api/search', { params: { q: '重试一次 接口' } }))
  assert.ok(hits.some(hit => hit.id === id))
  await succeeded(request.put(`${path}/permissions`, { data: {
    restricted: true, defaultRole: 'view', grants: [author, collaborator, reviewer, outsider].map(member => ({ user: member.id, role: 'edit' })),
  } }))
  assert.equal((await succeeded(reader.page.request.get(path))).writable, false)
  assert.match((await succeeded(anonymous.request.get(publicPath))).page.html, /30 秒/)
  const history = await succeeded(author.page.request.get(`${path}/history?compare=1`))
  assert.ok(history.versions.some(version => version.Body.includes('15 秒')))
  assert.ok(history.versions.some(version => version.Body.includes('30 秒')))

  await reviewer.page.setViewportSize({ width: 1120, height: 800 })
  await reviewer.page.goto(address)
  await reviewer.page.getByRole('button', { name: '审阅记录', exact: true }).click()
  const archive = reviewer.page.getByRole('dialog', { name: '审阅记录', exact: true })
  await archive.getByRole('button', { name: /接口对接说明.*已发布/ }).click()
  await archive.getByRole('combobox', { name: '送审轮次' }).selectOption({ index: 1 })
  await archive.getByText('请说明超时后的重试次数', { exact: true }).waitFor()
  await archive.getByRole('button', { name: '关闭', exact: true }).click()

  await author.page.goto(address)
  await author.page.getByRole('button', { name: '创建草稿', exact: true }).click()
  const saved = author.page.waitForResponse(response => response.url().includes('/review/draft?') &&
    response.request().method() === 'PUT' && response.ok())
  await edit(author.page).fill('待交接的第二稿')
  await authorDraft.getByRole('button', { name: '返回正式页', exact: true }).click()
  await saved
  await succeeded(request.put(`${path}/permissions`, { data: {
    restricted: true, defaultRole: 'view', grants: [{ user: collaborator.id, role: 'edit' }],
  } }))
  await admin.goto(address)
  await admin.getByRole('button', { name: '转交草稿', exact: true }).click()
  await draft(admin).getByRole('button', { name: '转交草稿', exact: true }).click()
  const handover = admin.getByRole('dialog', { name: '转交草稿', exact: true })
  await chooseOption(handover.getByRole('combobox'), collaborator.id)
  await handover.getByRole('button', { name: '转交草稿', exact: true }).click()
  await handover.waitFor({ state: 'hidden' })
  await collaborator.page.goto(address)
  await collaborator.page.getByRole('button', { name: '打开草稿' }).click()
  await waitForDraftBody(collaborator.page, '待交接的第二稿')
  assert.equal((await author.page.request.get(`${path}/review/draft`)).status(), 404)

  // Only the workspace admin can edit this page until another member is granted access.
  const limited = await succeeded(request.post('/api/pages', { data: { space: 1, title: '仅作者可编辑的草稿' } }), 201)
  const limitedPath = `/api/pages/${limited.id}`
  const grantEditors = grants => succeeded(request.put(`${limitedPath}/permissions`, { data: {
    restricted: true, defaultRole: 'view', grants: grants.map(person => ({ user: person.id, role: 'edit' })),
  } }))
  await grantEditors([])
  await succeeded(request.put(`${limitedPath}/review`, { data: { enabled: true, reviewer: 1, duration: 'continuous' } }))
  await admin.goto(`/?page=${limited.id}`)
  await admin.getByRole('button', { name: '创建草稿', exact: true }).click()
  const solo = draft(admin)
  await edit(admin).waitFor()
  const limitedDraft = (await succeeded(request.get(`${limitedPath}/review`))).draft
  assert.equal((await reader.page.request.get(`${limitedPath}/review/draft`)).status(), 404)
  assert.equal((await reader.page.request.post(`${limitedPath}/review/draft/${limitedDraft.id}/presence`, {
    data: { anchor: '', epoch: limitedDraft.id },
  })).status(), 404)
  assert.equal((await succeeded(reader.page.request.get(`${limitedPath}/review`))).draft, undefined)
  await solo.getByRole('button', { name: '提交审阅', exact: true }).click()
  const reviewPicker = admin.getByRole('dialog', { name: '提交审阅', exact: true })
  await reviewPicker.getByText(/草稿发起人不能审阅本稿/).waitFor()
  assert.equal((await succeeded(request.get(`${limitedPath}/review`))).draft.state, 'draft')
  await grantEditors([collaborator])
  await collaborator.page.goto(`/?page=${limited.id}`)
  const live = collaborator.page.waitForEvent('websocket', { predicate: socket => socket.url().endsWith(`/${limitedDraft.id}/collaboration`) })
  await collaborator.page.getByRole('button', { name: '打开草稿' }).click()
  const disconnected = (await live).waitForEvent('close')
  await online(admin).filter({ hasText: '小陈' }).waitFor()
  await grantEditors([reviewer])
  await disconnected
  await draft(collaborator.page).waitFor({ state: 'hidden' })
  assert.equal((await collaborator.page.request.get(`${limitedPath}/review/draft`)).status(), 404)
  await admin.route(`**${limitedPath}/review/settings`, route => route.fulfill({
    status: 503, json: { error: '成员名单暂时不可用' },
  }), { times: 1 })
  await reviewPicker.getByRole('button', { name: '审阅设置' }).click()
  const configure = admin.getByRole('dialog', { name: '审阅设置' })
  await configure.getByRole('alert').filter({ hasText: '成员名单暂时不可用' }).waitFor()
  await configure.getByRole('button', { name: '重试' }).click()
  await chooseOption(configure.getByRole('group', { name: '页面审阅人' }).getByRole('combobox'), reviewer.id)
  await configure.getByRole('radio', { name: /^全员通过/ }).check()
  await configure.getByRole('button', { name: '保存设置' }).click()
  await reviewPicker.getByText(/需要所有指定审阅人/).waitFor()
  assert.equal(await reviewPicker.getByRole('button', { name: '提交审阅' }).count(), 0)
  await reviewPicker.getByRole('button', { name: '审阅设置' }).click()
  await configure.getByRole('radio', { name: /^任一人处理/ }).check()
  await configure.getByRole('button', { name: '保存设置' }).click()
  await reviewPicker.getByText('小王', { exact: true }).waitFor()
  await reviewPicker.getByText(/管理员.*草稿发起人/).waitFor()
  await reviewPicker.getByRole('button', { name: '提交审阅', exact: true }).click()
  await solo.getByText('待审阅', { exact: true }).waitFor()
  assert.equal(await solo.getByRole('button', { name: '放弃本稿' }).count(), 0)
  await solo.getByRole('button', { name: '撤回送审' }).click()
  await solo.getByRole('button', { name: '放弃本稿', exact: true }).click()
  const discard = admin.getByRole('dialog', { name: '放弃本稿', exact: true })
  await discard.getByRole('button', { name: '确认放弃本稿' }).click()
  assert.equal(await discard.getByLabel('放弃原因').evaluate(node => node.validity.valueMissing), true)
  await discard.getByLabel('放弃原因').fill('改用新版方案')
  await discard.getByRole('button', { name: '确认放弃本稿' }).click()
  await solo.waitFor({ state: 'hidden' })
  await admin.getByRole('button', { name: '审阅记录', exact: true }).click()
  const abandoned = admin.getByRole('dialog', { name: '审阅记录', exact: true })
  await abandoned.getByRole('button', { name: /已放弃/ }).click()
  await abandoned.getByText(/管理员.*改用新版方案/).waitFor()
  await abandoned.getByRole('button', { name: '查看送审全文' }).click()
  await abandoned.getByRole('button', { name: '关闭' }).click()

  await admin.getByRole('button', { name: '创建草稿', exact: true }).click()
  await edit(admin).fill('尚未送审的临时说明')
  await solo.getByRole('button', { name: '放弃本稿', exact: true }).click()
  assert.equal(await discard.getByLabel('放弃原因').count(), 0)
  await discard.getByRole('button', { name: '保留草稿' }).click()
  await waitForDraftBody(admin, '尚未送审的临时说明')
  await solo.getByRole('button', { name: '放弃本稿', exact: true }).click()
  await discard.getByRole('button', { name: '确认放弃本稿' }).click()
  await solo.waitFor({ state: 'hidden' })
  assert.equal((await succeeded(request.get(`${limitedPath}/review/records`))).length, 1)
  const empty = await succeeded(request.get(`${limitedPath}/review`))
  assert.ok(empty.enabled && empty.canCreate && !empty.hasDraft)

  // A pending feedback dialog remains bound to the old round when a peer publishes first.
  await grantEditors([collaborator, reviewer])
  await succeeded(request.put(`${limitedPath}/review`, { data: { enabled: true, mode: 'any', reviewers: [collaborator.id, reviewer.id] } }))
  await admin.getByRole('button', { name: '创建草稿', exact: true }).click()
  await edit(admin).fill('任一人处理的方案')
  await solo.getByRole('button', { name: '提交审阅', exact: true }).click()
  await reviewPicker.getByRole('button', { name: '提交审阅', exact: true }).click()
  await solo.getByText('待审阅', { exact: true }).waitFor()
  for (const person of [collaborator, reviewer]) {
    await person.page.goto(`/?page=${limited.id}`)
    await person.page.getByRole('button', { name: '开始审阅' }).click()
  }
  await reviewerDraft.getByRole('button', { name: '退回修改' }).click()
  await feedback.getByLabel('退回原因').fill('稍迟送达的意见')
  await draft(collaborator.page).getByRole('button', { name: '批准并发布' }).click()
  await draft(collaborator.page).waitFor({ state: 'hidden' })
  const replacement = await succeeded(request.post(`${limitedPath}/review/draft`), 201)
  await feedback.getByRole('button', { name: '退回修改' }).click()
  await feedback.getByRole('alert').waitFor()
  const unaffected = (await succeeded(request.get(`${limitedPath}/review`))).draft
  assert.equal(unaffected.id, replacement.draft.id)
  assert.equal(unaffected.state, 'draft')
  assert.deepEqual(unaffected.comments, [])
})

test('designated page readers coauthor, submit and hand over their shared draft after access is removed', { timeout: 100000 }, async t => {
  const { admin, request, member, succeeded } = await reviewWorkspace(t, 'view')
  const author = await member('小李', 'author')
  const next = await member('小王', 'next')
  const promoted = await member('小周', 'promoted')
  const reader = await member('普通读者', 'reader')
  const title = '轮值交接说明'
  const { id } = await succeeded(request.post('/api/pages', { data: { space: 1, title } }), 201)
  const path = `/api/pages/${id}`
  const address = `/?page=${id}`
  const dialog = (tab, name) => tab.getByRole('dialog', { name, exact: true })
  const action = (host, name) => host.getByRole('button', { name, exact: true })
  const draft = tab => dialog(tab, '页面审阅')
  const body = tab => draft(tab).locator('.review-editor .tiptap')
  const banner = tab => tab.getByRole('region', { name: '发布状态' })
  const settings = async label => {
    await action(admin, '更多').click()
    await admin.getByRole('menuitem', { name: label, exact: true }).click()
    return dialog(admin, label)
  }
  const readerGroup = form => form.getByRole('group', { name: '可参与草稿的只读成员' })
  const reviewerGroup = form => form.getByRole('group', { name: '页面审阅人' })
  const save = async (form, label) => {
    await action(form, label).click()
    await form.waitFor({ state: 'hidden' })
  }
  await admin.goto(address)
  const enable = await settings('启用审阅发布')
  await enable.getByRole('radio', { name: /^持续审阅/ }).check()
  await action(enable, '加入我').click()
  await readerGroup(enable).waitFor({ timeout: 4000 })
  for (const person of [author, next, promoted]) {
    await chooseOption(readerGroup(enable).getByRole('combobox'), person.id)
  }
  await save(enable, '启用审阅发布')
  const readerStatus = reader.page.waitForResponse(response => response.url().endsWith(path + '/review'))
  await reader.page.goto(address)
  await (await readerStatus).finished()
  await banner(reader.page).waitFor()
  assert.equal(await banner(reader.page).getByRole('button').count(), 0)
  await author.page.goto(address)
  assert.equal(await author.page.getByLabel('页面标题', { exact: true }).isEditable(), false)
  await action(banner(author.page), '创建草稿').click()
  await body(author.page).fill('本周值班表')
  const draftID = (await succeeded(request.get(path + '/review'))).draft.id
  await next.page.goto('/?space=1')
  await next.page.getByRole('region', { name: '进行中的草稿' }).getByRole('button', { name: /轮值交接说明.*小李/ }).click()
  await body(next.page).getByText('本周值班表').waitFor()
  assert.equal(await action(draft(next.page), '提交审阅').count(), 0)
  await draft(next.page).locator('input[type=file]').setInputFiles({
    name: '交接清单.txt', mimeType: 'text/plain', buffer: Buffer.from('handover'),
  })
  const file = body(author.page).getByRole('link', { name: '交接清单.txt' })
  await file.waitFor()
  assert.equal((await reader.page.request.get(await file.getAttribute('href'))).status(), 404)
  await action(draft(next.page), '返回正式页').click()

  // An existing reader grant survives an unrelated reviewer change after a promotion.
  await succeeded(request.put(path + '/permissions', { data: {
    restricted: true, defaultRole: 'view', grants: [{ user: promoted.id, role: 'edit' }],
  } }))
  const policy = await settings('审阅设置')
  await action(readerGroup(policy), '移除小周').waitFor()
  await chooseOption(reviewerGroup(policy).getByRole('combobox'), promoted.id)
  await save(policy, '保存设置')
  const configured = await succeeded(request.get(path + '/review/settings'))
  assert.ok(configured.draftMembers.some(person => person.id === promoted.id))

  const submit = async tab => {
    await action(draft(tab), '提交审阅').click()
    await save(dialog(tab, '提交审阅'), '提交审阅')
    await draft(tab).getByText('待审阅', { exact: true }).waitFor()
    assert.equal(await body(tab).count(), 0)
  }
  await submit(author.page)
  await promoted.page.goto(address)
  await action(banner(promoted.page), '开始审阅').click()
  const vote = action(draft(promoted.page), '批准并发布')
  await vote.waitFor()
  const opinion = draft(promoted.page).getByLabel('审阅意见', { exact: true })
  await opinion.fill('需要再核对值班时间')
  await action(draft(promoted.page), '退回修改').click()
  const returnDialog = dialog(promoted.page, '退回修改')
  await returnDialog.getByLabel('退回原因').fill('请补交接时间')
  // A normal poll preserves the open form and its input while the vote is still available.
  await promoted.page.waitForResponse(response => response.url().endsWith(path + '/review'))
  assert.equal(await returnDialog.getByLabel('退回原因').inputValue(), '请补交接时间')
  await succeeded(request.put(path + '/permissions', { data: { restricted: true, defaultRole: 'view', grants: [] } }))
  await returnDialog.waitFor({ state: 'hidden', timeout: 8000 })
  await vote.waitFor({ state: 'hidden' })
  assert.equal(await opinion.inputValue(), '需要再核对值班时间')
  await draft(promoted.page).locator('.review-diff').waitFor()
  assert.equal(await action(draft(promoted.page), '退回修改').count(), 0)
  assert.equal(await draft(promoted.page).getByText('等待你处理', { exact: true }).count(), 0)
  await action(draft(author.page), '返回正式页').click()
  await admin.goto(address)
  await action(banner(admin), '开始审阅').click()
  await action(draft(admin), '退回修改').click()
  const feedback = dialog(admin, '退回修改')
  await feedback.getByLabel('退回原因').fill('请确认交接人')
  await save(feedback, '退回修改')
  await action(draft(admin), '返回正式页').click()
  await action(author.page, '通知').click()
  await dialog(author.page, '通知').getByRole('button', { name: /审阅结果/ }).click()
  await file.waitFor()

  const change = await settings('审阅设置')
  await action(reviewerGroup(change), '移除小周').click()
  await action(readerGroup(change), '移除小周').click()
  await action(readerGroup(change), '移除小李').click()
  // Hold one real autosave in flight across revocation with a submission dialog open.
  const writing = Promise.withResolvers()
  const releaseSave = Promise.withResolvers()
  let writes = 0
  await author.page.route(`**${path}/review/draft?*`, async route => {
    if (route.request().method() === 'PUT') {
      writes++
      writing.resolve()
      await releaseSave.promise
    }
    await route.continue()
  })
  try {
    await draft(author.page).getByLabel('草稿标题').fill('未保存的改名')
    await action(draft(author.page), '提交审阅').click()
    await action(dialog(author.page, '提交审阅'), '提交审阅').waitFor()
    await writing.promise
    await save(change, '保存设置')
    await draft(author.page).waitFor({ state: 'hidden', timeout: 6000 })
  } finally {
    releaseSave.resolve()
  }
  await dialog(author.page, '提交审阅').waitFor({ state: 'hidden' })
  await author.page.getByRole('status').filter({ hasText: /访问权限已变更/ }).waitFor()
  await banner(author.page).waitFor()
  assert.equal(await banner(author.page).getByRole('button').count(), 0)
  assert.equal((await author.page.request.get(path + '/review/draft')).status(), 404)

  await action(banner(admin), '转交草稿').click()
  await action(draft(admin), '转交草稿').click()
  const handover = dialog(admin, '转交草稿')
  await chooseOption(handover.getByRole('combobox', { name: '新负责人' }), next.id)
  await save(handover, '转交草稿')
  await action(draft(admin), '返回正式页').click()
  await next.page.goto(address)
  await action(banner(next.page), '打开草稿').click()
  assert.equal(await draft(next.page).getByLabel('草稿标题').inputValue(), title)
  await body(next.page).getByRole('link', { name: '交接清单.txt' }).waitFor()
  assert.equal((await succeeded(request.get(path + '/review'))).draft.id, draftID)
  await submit(next.page)
  await admin.goto(address)
  await action(banner(admin), '开始审阅').click()
  await action(draft(admin), '同意并发布').click()
  await draft(admin).waitFor({ state: 'hidden' })
  await next.page.goto(address)
  await action(banner(next.page), '审阅记录').click()
  await dialog(next.page, '审阅记录').getByRole('button', { name: /轮值交接说明.*已发布/ }).waitFor()
  assert.equal((await succeeded(reader.page.request.get(path))).title, title)
  assert.equal(writes, 1)
})

test('an open formal page refreshes reader grants, removals and restored editor rights', { timeout: 65000 }, async t => {
  const { request, member, succeeded } = await reviewWorkspace(t, 'view')
  const reader = await member('小王', 'reader')
  const { id } = await succeeded(request.post('/api/pages', { data: { space: 1, title: '开放页面' } }), 201)
  const path = `/api/pages/${id}`
  const members = draftMemberIds => succeeded(request.put(path + '/review', {
    data: { enabled: true, reviewers: [1], draftMemberIds },
  }))
  await members([])
  const initial = reader.page.waitForResponse(response => response.url().endsWith(path + '/review'))
  await reader.page.goto(`/?page=${id}`)
  await (await initial).finished()
  const original = await reader.page.getByLabel('页面标题', { exact: true }).elementHandle()
  const create = reader.page.getByRole('region', { name: '发布状态' }).getByRole('button', { name: '创建草稿' })
  assert.equal(await create.count(), 0)
  await members([reader.id])
  await create.waitFor({ timeout: 9000 })
  await members([])
  await create.waitFor({ state: 'hidden', timeout: 9000 })
  await succeeded(request.put(path + '/permissions', { data: {
    restricted: true, defaultRole: 'view', grants: [{ user: reader.id, role: 'edit' }],
  } }))
  await create.waitFor({ timeout: 9000 })
  assert.ok(await original.evaluate(element => element.isConnected && element.readOnly))
})

test('an open manager editor updates handover eligibility without interrupting an unsaved draft', { timeout: 80000 }, async t => {
  const { admin, request, member, succeeded } = await reviewWorkspace(t, 'view')
  const owner = await member('小李', 'owner')
  const next = await member('小王', 'next')
  const { id } = await succeeded(request.post('/api/pages', { data: { space: 1, title: '值班安排' } }), 201)
  const path = `/api/pages/${id}/review`
  const grantOwner = allowed => succeeded(request.put(path, {
    data: { enabled: true, reviewers: [1], draftMemberIds: allowed ? [owner.id, next.id] : [next.id] },
  }))
  await grantOwner(true)
  const created = await succeeded(owner.page.request.post(path + '/draft'), 201)
  await admin.goto(`/?page=${id}`)
  await admin.getByRole('button', { name: '打开草稿' }).click()
  const draft = admin.getByRole('dialog', { name: '页面审阅', exact: true })
  const transfer = draft.getByRole('button', { name: '转交草稿', exact: true })
  const handover = admin.getByRole('dialog', { name: '转交草稿', exact: true })
  const input = draft.getByLabel('草稿标题')
  const original = await input.elementHandle()
  const writing = Promise.withResolvers()
  const release = Promise.withResolvers()
  await admin.route(`**${path}/draft?*`, async route => {
    if (route.request().method() === 'PUT') {
      writing.resolve()
      await release.promise
    }
    await route.continue()
  })
  try {
    await input.fill('下周值班安排')
    await writing.promise
    await draft.locator('.review-editor .tiptap').fill('周一由小王值班')
    await grantOwner(false)
    await transfer.waitFor({ timeout: 8000 })
    await transfer.click()
    await chooseOption(handover.getByRole('combobox'), next.id)
    await grantOwner(true)
    await handover.waitFor({ state: 'hidden', timeout: 8000 })
    await transfer.waitFor({ state: 'hidden', timeout: 8000 })
    await grantOwner(false)
    await transfer.waitFor({ timeout: 8000 })
    assert.equal(await original.evaluate(element => element.isConnected && element.value), '下周值班安排')
    const saved = admin.waitForResponse(response => response.url().includes(path + '/draft?') && response.request().method() === 'PUT')
    await transfer.click()
    await chooseOption(handover.getByRole('combobox'), next.id)
    await handover.getByRole('button', { name: '转交草稿', exact: true }).click()
    await Promise.race([
      handover.getByRole('status').filter({ hasText: '正在保存草稿' }).waitFor(),
      handover.waitFor({ state: 'hidden' }),
    ])
    assert.equal((await succeeded(request.get(path))).draft.author.id, owner.id, 'handover overtook the manager’s pending autosave')
    release.resolve()
    await succeeded(saved)
    await handover.getByRole('alert').filter({ hasText: '刷新' }).waitFor()
    await handover.getByRole('button', { name: '刷新名单' }).click()
    await chooseOption(handover.getByRole('combobox'), next.id)
    const displayed = await succeeded(request.get(path + '/draft'))
    assert.equal(displayed.title, '下周值班安排')
    const actions = () => admin.waitForResponse(response => response.url().endsWith(path + '/actions'))
    const edited = await succeeded(next.page.request.put(path + '/draft', { data: { ...displayed, title: '最新值班安排' } }))
    const conflict = actions()
    await handover.getByRole('button', { name: '转交草稿', exact: true }).click()
    const rejected = await conflict
    assert.equal(rejected.status(), 409)
    assert.equal(rejected.request().postDataJSON().revision, displayed.revision)
    assert.equal((await succeeded(request.get(path))).draft.author.id, owner.id)
    await handover.getByRole('alert').waitFor()
    await handover.getByRole('button', { name: '刷新名单' }).click()
    await chooseOption(handover.getByRole('combobox'), next.id)
    const result = actions()
    await handover.getByRole('button', { name: '转交草稿', exact: true }).click()
    const latest = await succeeded(result)
    assert.equal(latest.draft.id, created.draft.id)
    assert.equal(latest.draft.author.id, next.id)
    const received = await succeeded(next.page.request.get(path + '/draft'))
    assert.equal(received.revision, edited.revision + 1)
    assert.equal(received.title, '最新值班安排')
    assert.equal(received.body, '周一由小王值班')
  } finally {
    release.resolve()
  }
})

test('an open read-only page observes first enablement with a grant and subsequent disablement', { timeout: 45000 }, async t => {
  const { request, member, succeeded } = await reviewWorkspace(t, 'view')
  const reader = await member('小李', 'reader')
  const { id } = await succeeded(request.post('/api/pages', { data: { space: 1, title: '现行说明' } }), 201)
  const path = `/api/pages/${id}`
  const ready = reader.page.waitForEvent('websocket', { predicate: socket => socket.url().endsWith(path + '/collaboration') })
    .then(socket => socket.waitForEvent('framereceived'))
  await reader.page.goto(`/?page=${id}`)
  await ready
  const banner = reader.page.getByRole('region', { name: '发布状态' })
  const title = reader.page.getByLabel('页面标题', { exact: true })
  assert.equal(await title.isEditable(), false)
  assert.equal(await banner.count(), 0)
  await succeeded(request.put(path + '/review', { data: { enabled: true, reviewers: [1], draftMemberIds: [reader.id] } }))
  await banner.getByRole('button', { name: '创建草稿' }).waitFor({ timeout: 8500 })
  await succeeded(request.put(path + '/review', { data: { enabled: false } }))
  await banner.waitFor({ state: 'hidden', timeout: 8500 })
  assert.equal(await title.isEditable(), false)
})

test('enabling review explains both durations and defaults to closing after this draft', async t => {
  const { admin, request, succeeded } = await reviewWorkspace(t)
  const { id } = await succeeded(request.post('/api/pages', { data: { space: 1, title: '临时审阅' } }), 201)
  await admin.goto(`/?page=${id}`)
  await admin.getByRole('button', { name: '更多', exact: true }).click()
  await admin.getByRole('menuitem', { name: '启用审阅发布' }).click()
  const enable = admin.getByRole('dialog', { name: '启用审阅发布' })
  const duration = enable.getByRole('group', { name: '审阅何时结束' })
  assert.equal(await duration.getByRole('radio', { name: /^仅本次审阅.*直接修改正式页/ }).isChecked(), true)
  assert.equal(await duration.getByRole('radio', { name: /^持续审阅.*直到手动关闭/ }).isChecked(), false)
  await enable.getByRole('button', { name: '加入我' }).click()
  await enable.getByRole('button', { name: '启用审阅发布' }).click()
  await admin.getByRole('button', { name: '创建草稿', exact: true }).click()
  await admin.getByRole('button', { name: '放弃本稿', exact: true }).click()
  const discard = admin.getByRole('dialog', { name: '放弃本稿' })
  await discard.getByText(/本页审阅将自动关闭/).waitFor()
  await discard.getByRole('button', { name: '确认放弃本稿' }).click()
  await admin.getByRole('switch', { name: '编辑模式' }).waitFor()
  assert.equal((await succeeded(request.get(`/api/pages/${id}/review`))).enabled, false)
})

test('a read-only author shares selected chapters with their authors’ consent', { timeout: 90000 }, async t => {
  const { admin, request, member, succeeded, browser, baseURL } = await reviewWorkspace(t)
  const author = await member('手册作者', 'manual-author')
  const guest = await browser.newPage({ baseURL })
  for (const tab of [author.page, admin, guest]) tab.setDefaultTimeout(8000)
  const create = (client, title, parent = 0) => succeeded(client.post('/api/pages', { data: { space: 1, parent, title } }), 201)
  const outer = await create(request, '内部项目')
  const root = await create(author.page.request, '部署手册', outer.id)
  const setup = await create(request, '安装指南', root.id)
  const steps = await create(author.page.request, '后续步骤', setup.id)
  const operations = await create(request, '运维指南', steps.id)
  const unselected = await create(request, '未邀请章节', root.id)
  const apiPage = page => '/api/pages/' + page.id
  const file = await succeeded(request.post(apiPage(setup) + '/files', { multipart: {
    file: { name: '配置说明.txt', mimeType: 'text/plain', buffer: Buffer.from('安装配置说明') },
  } }), 201)
  const publish = async text => {
    const latest = await succeeded(request.get(apiPage(setup)))
    return succeeded(request.put(apiPage(setup), { data: {
      revision: latest.revision, epoch: latest.epoch, title: setup.title, body: text,
      html: '<p>' + text + '</p><a href="' + file.url + '">配置说明.txt</a>',
    } }))
  }
  await publish('初版安装步骤')
  await succeeded(request.put(apiPage(outer) + '/permissions', { data: { restricted: true, defaultRole: 'none', grants: [] } }))
  await succeeded(request.put(apiPage(root) + '/permissions', { data: {
    restricted: true, defaultRole: 'inherit', grants: [{ user: author.id, role: 'view' }],
  } }))
  assert.equal((await succeeded(author.page.request.get(apiPage(root)))).writable, false)
  assert.equal((await request.put(apiPage(root) + '/share', { data: {} })).status(), 403)

  await author.page.goto('/?page=' + root.id)
  await author.page.getByRole('button', { name: '分享', exact: true }).click()
  const settings = author.page.getByRole('dialog', { name: '页面分享' })
  await settings.getByLabel('包含我创建的子页面').check()
  await settings.getByRole('button', { name: '生成分享链接' }).click()
  const publicURL = await settings.getByRole('link', { name: '打开公开页' }).getAttribute('href')
  const apiShare = '/api/public/' + new URL(publicURL, baseURL).pathname.split('/').pop()
  const publicChapters = async () => (await succeeded(guest.request.get(apiShare))).chapters.map(page => page.title).sort()
  assert.deepEqual(await publicChapters(), [root.title])
  const candidates = settings.getByRole('region', { name: '子页面与邀请' })
  const operationsRow = candidates.getByRole('listitem').filter({ hasText: operations.title })
  await operationsRow.getByText(/上级「后续步骤」/).waitFor()
  assert.equal(await candidates.getByRole('listitem').count(), 3)
  await settings.getByRole('checkbox', { name: '邀请《安装指南》的作者' }).check()
  await settings.getByRole('checkbox', { name: '邀请《运维指南》的作者' }).check()
  await settings.getByRole('button', { name: '发送分享邀请' }).click()
  await settings.getByText(/等待答复/).first().waitFor()
  assert.deepEqual(await publicChapters(), [root.title])

  await admin.goto('/?page=' + setup.id)
  await admin.getByRole('button', { name: '通知', exact: true }).click()
  const alert = admin.getByRole('dialog', { name: '通知', exact: true }).getByRole('button', { name: /手册作者.*邀请.*部署手册/ })
  await alert.waitFor()
  assert.equal(await alert.count(), 1)
  await alert.click()
  const invitation = admin.getByRole('dialog', { name: '站外分享邀请' })
  const decision = page => invitation.getByRole('combobox', { name: '《' + page.title + '》的授权决定' })
  await decision(setup).selectOption('approved')
  await decision(operations).selectOption('declined')
  await invitation.getByRole('button', { name: '保存授权决定' }).click()
  await invitation.getByText('已拒绝', { exact: true }).waitFor()
  assert.deepEqual(await publicChapters(), [root.title, setup.title, steps.title].sort())
  for (const page of [outer, operations, unselected]) {
    assert.equal((await guest.request.get(apiShare + '/' + page.id)).status(), 404)
  }
  await publish('更新后的安装步骤')
  await guest.goto(publicURL)
  await guest.getByRole('navigation', { name: '章节目录' }).getByRole('link', { name: setup.title }).click()
  await guest.getByText('更新后的安装步骤', { exact: true }).waitFor()
  const downloadURL = await guest.getByRole('link', { name: '配置说明.txt' }).getAttribute('href')
  const download = await guest.request.get(downloadURL)
  assert.equal(download.status(), 200)
  assert.equal(await download.text(), '安装配置说明')

  await admin.goto('/?space=1')
  await admin.getByRole('region', { name: '收到的分享邀请' }).getByRole('button', { name: '处理邀请' }).click()
  await decision(setup).selectOption('withdrawn')
  await invitation.getByRole('button', { name: '保存授权决定' }).click()
  await invitation.getByText('已撤回', { exact: true }).waitFor()
  assert.deepEqual(await publicChapters(), [root.title])
  assert.equal((await guest.reload()).status(), 404)
  assert.equal((await guest.request.get(downloadURL)).status(), 404)
  assert.equal((await guest.request.get(apiShare + '/' + steps.id)).status(), 404)
})
