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

test('a shared draft goes through return and approval while the formal link stays readable', { timeout: 90000 }, async t => {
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
  const anonymous = await browser.newContext({ baseURL })
  const password = 'initial-password'
  const request = admin.request
  async function succeeded(pending, code = 200) {
    const response = await pending
    assert.equal(response.status(), code, await response.text())
    return response.json()
  }
  await succeeded(request.post('/api/setup', { data: { name: '管理员', email: 'admin@example.test', password } }), 201)
  await succeeded(request.post('/api/admin', { data: { action: 'space', space: 1, name: '研发空间', defaultRole: 'edit' } }))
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
  const author = await member('小李', 'author')
  const collaborator = await member('小陈', 'collaborator')
  const reviewer = await member('小王', 'reviewer')
  const reader = await member('读者', 'reader')
  const outsider = await member('普通编辑', 'uninvited')
  const { id } = await succeeded(request.post('/api/pages', { data: { space: 1, title: '接口对接说明' } }), 201)
  const path = `/api/pages/${id}`
  const address = `/?page=${id}`
  await succeeded(request.put(path, { data: { title: '接口对接说明', body: '超时 15 秒', html: '<p>超时 15 秒</p>', revision: 0 } }))
  const { shareId } = await succeeded(request.patch(path, { data: { public: true } }))
  const publicPath = `/api/public/${shareId}`
  await admin.goto(address)
  await admin.getByRole('button', { name: '更多', exact: true }).click()
  await admin.getByRole('menuitem', { name: '启用审阅发布', exact: true }).click()
  await admin.getByRole('dialog', { name: '启用审阅发布', exact: true }).getByRole('button', { name: '启用审阅发布', exact: true }).click()
  await admin.getByRole('region', { name: '发布状态' }).waitFor()

  await author.page.goto(address)
  await author.page.getByRole('button', { name: '创建草稿', exact: true }).click()
  const draft = tab => tab.getByRole('dialog', { name: '页面审阅', exact: true })
  const edit = tab => draft(tab).locator('.review-editor .tiptap')
  const authorDraft = draft(author.page)
  await edit(author.page).fill('超时 30 秒')
  await authorDraft.getByRole('button', { name: '邀请协作', exact: true }).click()
  const invite = author.page.getByRole('dialog', { name: '邀请协作', exact: true })
  await chooseOption(invite.getByRole('combobox'), collaborator.id)
  await invite.getByRole('button', { name: '邀请协作', exact: true }).click()
  await invite.waitFor({ state: 'hidden' })
  await collaborator.page.goto(address)
  await collaborator.page.getByRole('button', { name: '打开草稿', exact: true }).click()
  await edit(collaborator.page).getByText('超时 30 秒', { exact: true }).waitFor()
  await edit(collaborator.page).fill('超时 30 秒，保留重试一次')
  await edit(author.page).getByText('超时 30 秒，保留重试一次', { exact: true }).waitFor()
  await authorDraft.locator('input[type=file]').setInputFiles({ name: '联调补充.txt', mimeType: 'text/plain', buffer: Buffer.from('draft attachment') })
  const attachment = edit(author.page).getByRole('link', { name: '联调补充.txt' })
  await attachment.waitFor()
  const file = await attachment.getAttribute('href')
  assert.equal((await reader.page.request.get(file)).status(), 404)
  assert.equal((await anonymous.request.get(file)).status(), 404)
  assert.equal((await outsider.page.request.get(`${path}/review/draft`)).status(), 404)
  assert.deepEqual(await succeeded(reader.page.request.get('/api/search', { params: { q: '保留重试一次' } })), [])
  assert.match((await succeeded(reader.page.request.get(path))).body, /15 秒/)
  assert.match((await succeeded(anonymous.request.get(publicPath))).page.html, /15 秒/)

  async function submit() {
    await authorDraft.getByRole('button', { name: '提交审阅', exact: true }).click()
    const form = author.page.getByRole('dialog', { name: '提交审阅', exact: true })
    await chooseOption(form.getByRole('combobox'), reviewer.id)
    await form.getByLabel('修改说明').fill('确认联调参数')
    await form.getByRole('button', { name: '提交审阅', exact: true }).click()
    await form.waitFor({ state: 'hidden' })
    await authorDraft.getByText('待审阅', { exact: true }).waitFor()
  }
  await submit()
  const reviewAlerts = await succeeded(reviewer.page.request.get('/api/notifications'))
  assert.ok(reviewAlerts.some(alert => alert.Kind === 'reviewRequest' && alert.Page === id))
  await reviewer.page.goto(address)
  await reviewer.page.getByRole('button', { name: '开始审阅', exact: true }).waitFor()
  await reviewer.page.getByRole('button', { name: '通知', exact: true }).click()
  await reviewer.page.getByRole('dialog', { name: '通知', exact: true }).getByRole('button', { name: /请你审阅/ }).click()
  const reviewerDraft = draft(reviewer.page)
  await reviewer.page.setViewportSize({ width: 390, height: 780 })
  const bounds = await reviewerDraft.boundingBox()
  assert.ok(bounds && bounds.x >= 0 && bounds.x + bounds.width <= 390)
  await reviewerDraft.locator('del').first().waitFor()
  await reviewerDraft.locator('ins').first().waitFor()
  await reviewerDraft.getByRole('button', { name: '页面预览' }).click()
  await reviewerDraft.getByRole('heading', { name: '草稿预览' }).waitFor()
  const position = reviewerDraft.getByRole('combobox', { name: '评论位置' })
  await position.selectOption({ index: 1 })
  await reviewerDraft.getByLabel('审阅意见', { exact: true }).fill('请在这段补充失败处理')
  const commentSaved = reviewer.page.waitForResponse(response => response.url().endsWith('/review/actions') && response.request().method() === 'POST')
  await reviewerDraft.getByRole('button', { name: '添加意见' }).click()
  const posted = await succeeded(commentSaved)
  assert.match(posted.draft.comments.at(-1).section, /超时|联调/)
  await reviewerDraft.locator('blockquote button').first().click()
  assert.ok(await reviewerDraft.locator('.review-preview > section:last-child .prose').evaluate(node => node.contains(document.activeElement)))
  await reviewerDraft.getByRole('button', { name: '退回修改', exact: true }).click()
  const feedback = reviewer.page.getByRole('dialog', { name: '退回修改', exact: true })
  await feedback.getByLabel('退回原因').fill('请说明超时后的重试次数')
  await feedback.getByRole('button', { name: '退回修改', exact: true }).click()
  await feedback.waitFor({ state: 'hidden' })
  const authorAlerts = await succeeded(author.page.request.get('/api/notifications'))
  assert.ok(authorAlerts.some(alert => alert.Kind === 'reviewResult' && alert.Page === id))
  await authorDraft.getByRole('button', { name: '刷新状态' }).click()
  await authorDraft.getByText('请说明超时后的重试次数', { exact: true }).waitFor()
  await authorDraft.getByRole('button', { name: '编辑草稿' }).click()
  await edit(author.page).press('End')
  await edit(author.page).press('Enter')
  await author.page.keyboard.insertText('说明：超时仅重试一次')
  await submit()

  await reviewerDraft.getByRole('button', { name: '刷新状态' }).click()
  await reviewerDraft.getByRole('button', { name: '批准并发布', exact: true }).click()
  await reviewerDraft.waitFor({ state: 'hidden' })
  assert.match((await succeeded(reader.page.request.get(path))).body, /30 秒/)
  assert.match((await succeeded(anonymous.request.get(publicPath))).page.html, /30 秒/)
  assert.equal((await reader.page.request.get(file)).status(), 200)
  assert.equal((await anonymous.request.get(file)).status(), 200)
  const hits = await succeeded(reader.page.request.get('/api/search', { params: { q: '重试一次 接口' } }))
  assert.ok(hits.some(hit => hit.id === id))
  await succeeded(request.put(`${path}/permissions`, { data: {
    restricted: true, defaultRole: 'view', grants: [author, collaborator, reviewer, outsider].map(member => ({ user: member.id, role: 'edit' })),
  } }))
  assert.equal((await succeeded(reader.page.request.get(path))).writable, false)
  assert.equal((await anonymous.request.get(publicPath)).status(), 404)
  const history = await succeeded(author.page.request.get(`${path}/history?compare=1`))
  assert.ok(history.versions.some(version => version.Body.includes('15 秒')))
  assert.ok(history.versions.some(version => version.Body.includes('30 秒')))

  await reviewer.page.setViewportSize({ width: 1120, height: 800 })
  await reviewer.page.goto(address)
  await reviewer.page.getByRole('button', { name: '上次审阅记录' }).click()
  const archive = reviewer.page.getByRole('dialog', { name: '已发布的审阅记录' })
  await archive.getByText('请说明超时后的重试次数', { exact: true }).waitFor()
  await archive.getByRole('button', { name: '关闭', exact: true }).click()

  await author.page.goto(address)
  await author.page.getByRole('button', { name: '创建草稿', exact: true }).click()
  const saved = author.page.waitForResponse(response => response.url().includes('/review/draft?') &&
    response.request().method() === 'PUT' && response.ok())
  await edit(author.page).fill('待交接的第二稿')
  await authorDraft.getByRole('button', { name: '关闭', exact: true }).click()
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
  await edit(collaborator.page).getByText('待交接的第二稿', { exact: true }).waitFor()
  assert.equal((await author.page.request.get(`${path}/review/draft`)).status(), 404)
})
