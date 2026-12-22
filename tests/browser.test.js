import { enableSharing, inviteSpace, acceptSpace, settingsChange } from './space-access.js'
import assert from 'node:assert/strict'
import { chooseOption } from './select-controls.js'
import { execFileSync, spawn } from 'node:child_process'
import { createServer as httpServer, request as httpRequest } from 'node:http'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'
import { memberInviter, readAccountLink, smtpInbox } from './smtp-inbox.js'

function launchBrowser() {
  return process.env.KNOVIA_BROWSER === 'webkit'
    ? webkit.launch()
    : chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
}

async function until(check, message) {
  const deadline = Date.now() + 18000
  let error
  while (Date.now() < deadline) {
    try { if (await check()) return } catch (caught) { error = caught }
    await delay(200)
  }
  throw new Error(message, { cause: error })
}

async function checkSidebarMenu(page, labels) {
  const menu = page.getByRole('menu', { name: '侧栏页面操作' })
  await menu.waitFor()
  assert.equal(await menu.getByRole('menuitem').count(), labels.length)
  const bounds = await menu.boundingBox()
  const { width, height } = page.viewportSize()
  assert.ok(bounds.x >= 0 && bounds.y >= 0 && bounds.x + bounds.width <= width && bounds.y + bounds.height <= height)
  let bottom = bounds.y
  let content = 0
  for (const name of labels) {
    const item = menu.getByRole('menuitem', { name, exact: true })
    const box = await item.boundingBox()
    assert.ok(box.height > 0 && box.height < 45)
    assert.ok(box.y >= bottom && box.x >= bounds.x && box.x + box.width <= bounds.x + bounds.width)
    assert.ok(await item.evaluate(el => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight))
    bottom = box.y + box.height
    content += box.height
  }
  // The remaining space fits the border, padding and gap, never a blank row.
  assert.ok(bottom <= bounds.y + bounds.height && bounds.height - content < 15)
  if (labels.length === 1) assert.ok(bounds.height < 45)
  const zipItem = menu.getByRole('menuitem', { name: '导出页面', exact: true })
  assert.equal(await zipItem.locator('svg').count(), 1)
  assert.ok((await zipItem.boundingBox()).height < 30)
  return zipItem
}

async function resaveDrawing(page, path, kind, ready, save) {
  const diagram = page.locator(`.tiptap [data-kind="${kind}"]`)
  async function persistedSource() {
    const { file, preview } = JSON.parse(await diagram.getAttribute('data-source'))
    await until(async () => {
      const { html } = await (await page.request.get(path)).json()
      return html?.includes(file) && html.includes(preview)
    }, `${kind} source and preview did not persist`)
    return { file, preview }
  }

  const original = await persistedSource()
  await page.reload()
  await page.getByRole('switch', { name: '编辑模式' }).click()
  await diagram.getByRole('button', { name: '编辑块' }).click()
  await ready.waitFor({ timeout: 12000 })
  const [upload] = await Promise.all([
    page.waitForResponse(res => res.request().method() === 'POST' && res.url().endsWith('/files')),
    save.click(),
  ])
  assert.equal(new URL(upload.url()).pathname, path + '/files')
  assert.equal(upload.status(), 201)
  await ready.waitFor({ state: 'hidden', timeout: 12000 })
  const updated = await persistedSource()
  assert.notEqual(updated.file, original.file)
  assert.notEqual(updated.preview, original.preview)
}

async function port() {
  const server = createServer()
  await new Promise((resolve, reject) => server.listen(0, '127.0.0.1', resolve).once('error', reject))
  const value = server.address().port
  await new Promise(resolve => server.close(resolve))
  return value
}

test('two browsers merge offline edits across a process restart', { timeout: 100000 }, async t => {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-browser-'))
  t.after(() => rm(dir, { force: true, recursive: true }))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listen = `127.0.0.1:${await port()}`
  const base = `http://${listen}`
  let child
  async function start() {
    child = spawn(binary, ['-listen', listen, '-data', dir], { stdio: 'ignore' })
    await until(async () => (await fetch(`${base}/api/session`)).ok, 'Go server did not start')
  }
  async function stop() {
    if (!child || child.exitCode !== null || child.signalCode !== null) return
    await new Promise(resolve => { child.once('exit', resolve); child.kill('SIGTERM') })
  }
  t.after(stop)
  await start()
  const browser = await launchBrowser()
  t.after(() => browser.close())
  const one = await browser.newContext({ baseURL: base })
  const two = await browser.newContext({ baseURL: base })
  const a = await one.newPage()
  const b = await two.newPage()
  const errors = []
  a.on('pageerror', error => errors.push(error.message))
  b.on('pageerror', error => errors.push(error.message))
  const collaborationFrames = []
  b.on('websocket', ws => {
    if (ws.url().endsWith('/collaboration')) {
      ws.on('framereceived', frame => collaborationFrames.push(JSON.parse(String(frame.payload))))
    }
  })
  await a.goto(base)
  await a.getByLabel('Name', { exact: true }).fill('作者甲')
  await a.getByLabel('Email').fill('a@example.test')
  await a.getByLabel('Password').fill('a test password')
  await chooseOption(a.getByRole('combobox', { name: 'Default language' }), 'zh-CN')
  await a.getByRole('button', { name: 'Create administrator account' }).click()
  await a.getByRole('button', { name: '新建页面' }).last().click()
  await a.locator('.tiptap[contenteditable=true]').waitFor()
  const insertButton = a.getByRole('button', { name: '插入与排版', exact: true })
  const insertMenu = a.getByRole('menu', { name: '插入与排版', exact: true })
  await insertButton.click()
  const formatting = insertMenu.getByRole('group', { name: '排版', exact: true })
  const links = insertMenu.getByRole('group', { name: '链接与引用', exact: true })
  const inserts = insertMenu.getByRole('group', { name: '插入', exact: true })
  assert.deepEqual(await insertMenu.getByRole('group', { name: '文字格式' }).getByRole('menuitem').allTextContents(), ['加粗', '斜体'])
  await formatting.getByRole('menuitem', { name: '列表', exact: true }).waitFor()
  assert.deepEqual(await formatting.getByRole('menuitem').allTextContents(), ['列表', '待办', '引用块', '代码块'])
  assert.deepEqual(await links.getByRole('menuitem').allTextContents(), ['网页链接', '链接到空间页面', '脚注', '@成员'])
  assert.deepEqual(await inserts.getByRole('menuitem').allTextContents(), ['表格', '上传附件', 'Draw.io', 'Excalidraw'])
  await formatting.getByRole('menuitem', { name: '代码块', exact: true }).press('ArrowDown')
  assert.ok(await links.getByRole('menuitem', { name: '网页链接', exact: true }).evaluate(node => node === document.activeElement))
  await a.keyboard.press('Escape')
  await insertMenu.waitFor({ state: 'hidden' })
  await a.getByRole('textbox', { name: '页面标题' }).fill('合作页面')
  const editorA = a.locator('.tiptap')
  await editorA.click()
  await a.keyboard.press('/')
  const commands = a.getByRole('searchbox', { name: '搜索插入命令' })
  await commands.fill('二级标题')
  await commands.press('Enter')
  await a.keyboard.insertText('初始段落')
  assert.equal(await editorA.locator('h2').textContent(), '初始段落')
  const url = new URL(a.url())
  const id = url.searchParams.get('page')
  assert.ok(id)
  const path = `/api/pages/${id}`

  await until(async () => (await (await one.request.get(path)).json()).body?.includes('初始段落'), 'initial edit did not persist')
  await enableSharing(one.request)
  const inviter = await memberInviter(t, one.request, base)
  const { users } = await inviter.add({ name: '作者乙', email: 'b@example.test', password: 'b test password' })
  const collaborator = users.find(user => user.email === 'b@example.test')
  assert.equal((await one.request.post('/api/spaces/1/settings', {
    data: { action: 'invite', user: collaborator.id },
  })).status(), 200)
  assert.equal((await one.request.post('/api/spaces/1/settings', {
    data: { action: 'space', name: '知识库', defaultRole: 'edit' },
  })).status(), 200)
  await b.goto(a.url())
  await b.getByLabel('邮箱').fill('b@example.test')
  await b.getByLabel('密码').fill('b test password')
  await b.getByRole('button', { name: '登录', exact: true }).click()
  await until(async () => (await two.request.get('/api/spaces/directory')).ok(), 'sign in')
  await acceptSpace(two.request, 1)
  await b.goto(a.url())
  await b.getByRole('button', { name: '合作页面的页面操作', exact: true }).click()
  await checkSidebarMenu(b, ['导出页面', '批量操作'])
  await b.keyboard.press('Escape')
  const editorB = b.locator('.tiptap')
  await b.getByRole('switch', { name: '编辑模式' }).click()
  await b.locator('.tiptap[contenteditable=true]').waitFor()
  assert.match(await editorB.textContent(), /初始段落/)
  await a.keyboard.press('Control+k')
  const searchDialog = a.getByRole('dialog', { name: '搜索文档' })
  await searchDialog.getByRole('searchbox', { name: '搜索词' }).fill('初始段落')
  await searchDialog.getByRole('button', { name: '合作页面', exact: true }).waitFor()
  await a.keyboard.press('Escape')
  await searchDialog.waitFor({ state: 'hidden' })

  await until(async () => (await a.locator('.presence').textContent())?.includes('作者乙'), 'collaborator presence was not delivered')
  const pageRoute = url => url.pathname === path
  await b.route(pageRoute, route => route.request().method() === 'GET' ? route.abort() : route.continue())
  await a.bringToFront()
  await editorA.locator('h2').first().click()
  await editorA.press('End')
  const latency = []
  for (const mark of ['实时同步', '实时乙', '实时丙', '实时丁', '实时戊']) {
    const liveStart = performance.now()
    await a.keyboard.insertText(mark)
    try {
      await editorB.getByText(mark, { exact: false }).waitFor({ timeout: 5000 })
    } catch (error) {
      const saved = await (await one.request.get(path)).json()
      const frames = collaborationFrames.slice(-6).map(frame => [frame.revision, Boolean(frame.delta)])
      const context = await a.evaluate(() => ({
        focus: document.activeElement?.ariaLabel, editable: document.querySelector('.tiptap')?.getAttribute('contenteditable'),
        status: document.querySelector('.save-status')?.textContent,
      }))
      throw new Error(`Online edit missing (saved revision ${saved.revision}, saved text contains edit: ${saved.body?.includes(mark)}, recent frames: ${JSON.stringify(frames)}, editor: ${JSON.stringify(context)})`, { cause: error })
    }
    latency.push(Math.round(performance.now() - liveStart))
  }
  t.diagnostic(`WebSocket edit visibility in ms: ${latency.join(', ')}`)
  assert.ok(collaborationFrames.some(frame => frame.delta && frame.stateHash), 'missing incremental update')
  await b.unroute(pageRoute)
  await editorA.press('Home')
  await editorA.press('Shift+End')
  await a.getByRole('button', { name: '添加评论', exact: true }).click()
  const comments = a.getByRole('dialog', { name: '评论' })
  await comments.getByRole('textbox', { name: '评论内容' }).fill('协作验收')
  await comments.getByRole('button', { name: '发送评论', exact: true }).click()
  await editorA.locator('.comment-marker').first().waitFor()
  assert.ok(!(await comments.innerText()).includes('null'))
  await comments.getByRole('button', { name: '定位' }).click()
  await editorA.locator('.comment-marker-active').first().waitFor()
  const [posted] = await (await one.request.get(`${path}/comments`)).json()
  assert.equal((await one.request.post(`${path}/comments`, {
    data: { body: '同一位置的补充评论', quote: posted.Quote, anchor: posted.Anchor },
  })).status(), 200)
  await a.getByRole('switch', { name: '编辑模式' }).click()
  await a.locator('.tiptap[contenteditable=false] .comment-marker').first().waitFor()
  assert.equal(await editorA.locator('.comment-marker').count(), 1)
  await editorA.getByRole('button', { name: '查看评论', exact: true }).first().click()
  const focusedThread = comments.locator('.comment-thread-focused')
  await focusedThread.waitFor()
  await until(() => focusedThread.evaluate(node => node.isConnected && getComputedStyle(node).outlineStyle === 'none'),
    'focused comment thread retained its outline')
  await focusedThread.getByRole('button', { name: '定位' }).click()
  await comments.waitFor({ state: 'hidden' })
  await editorA.locator('.comment-marker-active').waitFor()
  assert.equal(await editorA.locator('.comment-marker').count(), 1)
  await editorA.locator('h2').first().evaluate(heading => {
    const range = document.createRange()
    range.selectNodeContents(heading)
    const selection = window.getSelection()
    selection.removeAllRanges()
    selection.addRange(range)
  })
  await a.getByRole('button', { name: '添加评论', exact: true }).click()
  assert.match(await comments.locator('.comment-attachment').textContent(), /初始段落/)
  await comments.getByRole('button', { name: '关闭', exact: true }).click()
  await a.getByRole('switch', { name: '编辑模式' }).click()
  await a.locator('.tiptap[contenteditable=true] .comment-marker').first().waitFor()
  await a.getByRole('button', { name: '评论', exact: true }).click()
  await comments.locator('.comment-thread', { hasText: '协作验收' }).getByRole('button', { name: '标记解决' }).click()
  await comments.getByRole('button', { name: '已解决 1', exact: true }).click()
  await comments.getByRole('button', { name: '重新打开' }).waitFor()
  await comments.getByRole('button', { name: '关闭', exact: true }).click()
  await a.getByRole('button', { name: '更多', exact: true }).click()
  const pageActions = a.getByRole('menu', { name: '页面操作', exact: true })
  const menuBounds = await pageActions.boundingBox()
  assert.ok(menuBounds.x >= 0 && menuBounds.x + menuBounds.width <= a.viewportSize().width)
  await pageActions.getByRole('group', { name: '查看与收藏' }).getByRole('menuitem', { name: '版本历史' }).waitFor()
  await pageActions.getByRole('group', { name: '页面管理' }).getByRole('menuitem', { name: '移动页面' }).waitFor()
  await pageActions.getByRole('group', { name: '导出与打印' }).getByRole('menuitem', { name: '打印为 PDF' }).waitFor()
  await pageActions.getByRole('group', { name: '删除' }).getByRole('menuitem', { name: '移入回收站' }).waitFor()
  const pageInfo = pageActions.locator('.page-menu-meta')
  await pageInfo.getByText('字数', { exact: true }).waitFor()
  assert.ok(Number(await pageInfo.locator('dd').first().textContent()) > 0)
  await pageInfo.getByText('作者甲', { exact: true }).waitFor()
  await pageInfo.locator('time[datetime]').waitFor()
  await pageActions.getByRole('group', { name: '查看与收藏' }).getByRole('menuitem', { name: '收藏页面', exact: true }).click()
  await until(async () => (await (await one.request.get('/api/favorites')).json()).some(page => page.id === Number(id)), 'favorite not persisted')
  await two.setOffline(true)
  await editorB.click()
  await b.keyboard.press('End')
  await b.keyboard.insertText('乙的离线修改')
  await editorA.click()
  await a.keyboard.press('Home')
  const busy = route => route.request().method() === 'PUT'
    ? route.fulfill({ status: 503, json: { code: 'database_busy', error: '数据库暂忙' } })
    : route.continue()
  await a.route(`**${path}`, busy)
  await a.keyboard.insertText('甲的在线修改')
  await a.getByText('数据库暂忙，修改待保存', { exact: true }).waitFor()
  assert.equal(await editorA.getAttribute('contenteditable'), 'true')
  assert.ok(await a.evaluate(() => Object.keys(localStorage).some(key =>
    key.startsWith('knovia-draft') && JSON.parse(localStorage[key]).text.includes('甲的在线修改'))))
  await a.unroute(`**${path}`, busy)
  await until(async () => (await (await one.request.get(path)).json()).body?.includes('甲的在线修改'), 'online edit did not persist')
  await stop()
  await start()
  await two.setOffline(false)
  const complete = text => text?.includes('甲的在线修改') && text?.includes('乙的离线修改')
  await until(async () => complete(await editorA.textContent()) && complete(await editorB.textContent()), 'browser contents did not converge')

  const response = await one.request.put(path + '/share', { data: { descendants: false, indexable: false } })
  assert.equal(response.status(), 200)
  const { share: { token: shareId } } = await response.json()
  const publicPage = await browser.newPage({ baseURL: base })
  await publicPage.goto(`${base}/share/${shareId}`)
  await until(async () => complete(await publicPage.locator('.readonly').textContent({ timeout: 1500 })), 'shared document does not contain the merged state')
  assert.equal((await publicPage.request.get(`/share/${shareId}`)).headers()['x-robots-tag'], 'noindex')
  const search = await (await one.request.get(`/api/search?q=${encodeURIComponent('离线')}`)).json()
  assert.equal(search[0].id, Number(id))

  await a.locator('input[type=file]').setInputFiles({ name: '说明.txt', mimeType: 'text/plain', buffer: Buffer.from('upload sample') })
  await until(async () => (await (await one.request.get(path)).json()).html?.includes('说明.txt'), 'attachment link did not persist')
  const fileLink = await editorA.locator('a[href^="/files/"]').filter({ hasText: '说明.txt' }).getAttribute('href')
  assert.ok(fileLink?.startsWith('/files/'))
  assert.equal(await readFile(join(dir, 'uploads', fileLink.split('/').at(-1)), 'utf8'), 'upload sample')
  await publicPage.reload()
  const publicFile = await publicPage.getByRole('link', { name: '说明.txt' }).getAttribute('href')
  assert.ok(publicFile.includes(`/api/public/${shareId}/`))
  assert.equal(await (await publicPage.request.get(publicFile)).text(), 'upload sample')
  assert.ok((await publicPage.request.get(fileLink)).status() >= 400)
  await a.bringToFront()
  const [download] = await Promise.all([
    a.waitForEvent('download', { timeout: 8000 }),
    editorA.locator('.attachment-reference').filter({ hasText: '说明.txt' })
      .getByRole('link', { name: '下载附件', exact: true }).click(),
  ])
  assert.equal(download.suggestedFilename(), '说明.txt')

  const history = await (await one.request.get(`${path}/history`)).json()
  assert.ok(history[0].ID)
  await a.getByRole('button', { name: '更多', exact: true }).click()
  await a.getByRole('menuitem', { name: '版本历史', exact: true }).click()
  await a.getByRole('button', { name: '恢复这个版本', exact: true }).click()
  await until(async () => !(await editorB.textContent()).includes('乙的离线修改'), 'remote editor did not reload after restore')
  const externalRequests = []
  await one.route(url => ['https:', 'http:'].includes(url.protocol) && url.origin !== base, route => {
    externalRequests.push(route.request().url())
    return route.abort()
  })
  await a.getByRole('button', { name: '插入与排版', exact: true }).click()
  await a.getByRole('menuitem', { name: 'Excalidraw', exact: true }).click()
  const drawing = a.getByRole('dialog', { name: 'Excalidraw' })
  const canvas = drawing.locator('canvas.interactive')
  await canvas.waitFor({ timeout: 12000 })
  const fonts = await a.evaluate(async () => (await Promise.all([
    document.fonts.load('16px Excalifont', 'Knovia'),
    document.fonts.load('16px Xiaolai', '知识之路'),
  ])).map(faces => faces.length))
  assert.ok(fonts.every(count => count > 0), 'Excalidraw fonts loaded from Knovia')
  await drawing.getByTestId('toolbar-rectangle').locator('..').click()
  const bounds = await canvas.boundingBox()
  assert.ok(bounds)
  await a.mouse.move(bounds.x + bounds.width * 0.45, bounds.y + bounds.height * 0.35)
  await a.mouse.down()
  await a.mouse.move(bounds.x + bounds.width * 0.65, bounds.y + bounds.height * 0.57, { steps: 8 })
  await a.mouse.up()
  const saveDrawing = drawing.getByRole('button', { name: '保存图表', exact: true })
  await saveDrawing.click()
  try {
    await a.locator('.tiptap img[alt="excalidraw"]').waitFor({ timeout: 12000 })
  } catch (error) {
    if (process.env.KNOVIA_SCREENSHOT) await a.screenshot({ path: process.env.KNOVIA_SCREENSHOT })
    throw new Error(`图表未保存：${await a.locator('.toast').textContent({ timeout: 500 }).catch(() => '')}; ${errors.join('; ')}`, { cause: error })
  }
  await resaveDrawing(a, path, 'excalidraw', canvas, saveDrawing)
  await editorA.locator('p').last().click()
  await a.keyboard.press('End')
  await a.keyboard.press('Enter')
  await a.keyboard.press('/')
  await a.getByRole('searchbox', { name: '搜索插入命令' }).fill('内容块')
  await a.getByRole('button', { name: '内容块', exact: true }).click()
  const block = a.getByRole('dialog', { name: '内容块' })
  await chooseOption(block.getByRole('combobox', { name: '类型', exact: true }), 'mermaid')
  await block.getByLabel('内容').fill('flowchart LR\n A --> B')
  await block.getByRole('button', { name: '保存内容块' }).click()
  await a.locator('.tiptap img[alt="Mermaid 图表"]').waitFor({ timeout: 12000 })
  assert.deepEqual(externalRequests, [])

  await two.setOffline(true)
  await b.bringToFront()
  await editorB.locator('h2').first().click()
  await b.keyboard.press('End')
  await b.keyboard.insertText('保留到本地的草稿')
  const hasOfflineDraft = () => b.evaluate(() => Object.keys(localStorage).some(key =>
    key.startsWith('knovia-draft') && (localStorage.getItem(key) || '').includes('保留到本地的草稿')))
  await until(hasOfflineDraft, 'the collaborator did not save an offline draft')
  assert.equal((await one.request.post('/api/spaces/1/settings', { data: {
    action: 'space', space: 1, name: '常规', defaultRole: 'view',
  } })).status(), 200)
  await two.setOffline(false)
  await b.locator('.tiptap[contenteditable=false]').waitFor({timeout: 10000})
  await a.bringToFront()
  await editorA.locator('h2').first().click()
  await a.keyboard.press('End')
  await a.keyboard.insertText('查看权限下接收更新')
  await until(async () => (await (await one.request.get(path)).json()).body?.includes('查看权限下接收更新'), 'the author did not save the edit while the collaborator had view access')
  await editorB.getByText('查看权限下接收更新', { exact: false }).waitFor({ timeout: 10000 })
  assert.ok(!(await (await one.request.get(path)).json()).body.includes('保留到本地的草稿'))
  assert.ok(await hasOfflineDraft())
  if (process.env.KNOVIA_SCREENSHOT) await a.screenshot({ path: process.env.KNOVIA_SCREENSHOT })
  assert.deepEqual(errors, [])
})

test('code blocks copy the current plain text in reading, editing and shared views', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-code-copy-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'])
  const listen = `127.0.0.1:${await port()}`
  const baseURL = `http://${listen}`
  const child = spawn(binary, ['-listen', listen, '-data', dir], { stdio: 'ignore' })
  t.after(() => child.exitCode !== null ? undefined : new Promise(resolve => {
    child.once('exit', resolve)
    child.kill()
  }))
  await until(async () => (await fetch(baseURL + '/api/session')).ok, 'server not ready')
  const browser = await launchBrowser()
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL })
  page.setDefaultTimeout(5000)
  const { request } = page
  assert.equal((await request.post('/api/setup', { data: {
    defaultLanguage: 'zh-CN', name: '管理员', email: 'admin@example.test', password: 'test-password',
  } })).status(), 201)
  const doc = await (await request.post('/api/pages', { data: { space: 1, title: '代码示例' } })).json()
  const path = '/api/pages/' + doc.id
  const text = 'const tag = "<示例>"\n\tconsole.log(tag)  \n\n'
  const plain = '  ' + 'abc'.repeat(60)
  const html = '<p><code>行内代码</code></p><pre><code class="language-javascript">' +
    text.replaceAll('<', '&lt;') + '</code></pre><pre><code>' + plain + '</code></pre>'
  assert.equal((await request.put(path, { data: { title: doc.title, html, body: text + plain } })).status(), 200)
  await page.goto('/?page=' + doc.id)
  await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', {
    configurable: true, value: { writeText: value => { window.copied = value } },
  }))
  const blocks = page.locator('.code-block-view')
  const copy = block => block.getByRole('button', { name: '复制代码', exact: true })
  await blocks.nth(1).waitFor()
  assert.equal(await page.locator('.code-copy').count(), 2)
  await blocks.first().hover()
  assert.equal(await copy(blocks.first()).evaluate(node => getComputedStyle(node).opacity), '1')
  await copy(blocks.first()).click()
  await blocks.first().getByRole('button', { name: '已复制' }).waitFor()
  assert.equal(await page.evaluate(() => window.copied), text)
  await page.getByRole('switch', { name: '编辑模式' }).click()
  const code = blocks.last().locator('code')
  await code.click()
  await page.keyboard.insertText('修改')
  const edited = await code.textContent()
  assert.ok(edited.includes('修改'))
  await copy(blocks.last()).click()
  assert.equal(await page.evaluate(() => window.copied), edited)
  await page.keyboard.insertText('后继续输入')
  assert.ok((await code.textContent()).includes('修改后继续输入'))
  await until(async () => (await (await request.get(path)).json()).html.includes('修改后继续输入'), 'code did not save')
  assert.doesNotMatch((await (await request.get(path)).json()).html, /code-copy|<button/)

  await enableSharing(request)
  const { share } = await (await request.put(path + '/share', { data: { descendants: false } })).json()
  const guest = await browser.newPage({ baseURL, viewport: { width: 375, height: 750 }, hasTouch: true })
  guest.setDefaultTimeout(5000)
  await guest.goto('/share/' + share.token)
  await guest.evaluate(() => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined })
    document.execCommand = command => {
      if (command !== 'copy') return false
      const field = document.activeElement
      window.copied = field.value.slice(field.selectionStart, field.selectionEnd)
      return true
    }
  })
  const shared = guest.locator('.readonly pre')
  const long = shared.last().locator('code')
  assert.equal(await copy(shared.last()).evaluate(node => getComputedStyle(node).opacity), '1')
  await long.evaluate(node => { node.scrollLeft = node.scrollWidth })
  assert.ok(await long.evaluate(node => node.scrollLeft > 0))
  await copy(shared.last()).click()
  assert.equal(await guest.evaluate(() => window.copied), await long.textContent())
  await guest.evaluate(() => { document.execCommand = () => false })
  await copy(shared.first()).click()
  const manual = guest.getByRole('dialog', { name: '复制代码' }).locator('textarea')
  assert.equal(await manual.evaluate(node => node.value.slice(node.selectionStart, node.selectionEnd)), text)
})

test('reverse proxy can strip a public URL prefix', { timeout: 60000 }, async t => {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-prefix-'))
  const binary = join(dir, 'knovia')
  const prefix = '/docmost'
  execFileSync('go', ['build', '-ldflags=-X main.buildVersion=25.02.03', '-o', binary, '.'], { stdio: 'inherit' })
  const version = execFileSync(binary, ['-v'], { encoding: 'utf8' }).trim()
  const upstreamPort = await port()
  const child = spawn(binary, ['-listen', `127.0.0.1:${upstreamPort}`, '-data', dir, '-base-path', prefix], { stdio: 'ignore' })
  const requested = []
  const proxy = httpServer((req, res) => {
    requested.push(req.url)
    if (!req.url.startsWith(prefix + '/')) {
      res.writeHead(404).end()
      return
    }
    const upstream = httpRequest({
      hostname: '127.0.0.1', port: upstreamPort, path: req.url.slice(prefix.length), method: req.method,
      headers: { ...req.headers, 'x-forwarded-proto': 'http' },
    }, upstreamResponse => {
      res.writeHead(upstreamResponse.statusCode, upstreamResponse.headers)
      upstreamResponse.pipe(res)
    })
    upstream.on('error', () => res.writeHead(502).end())
    req.pipe(upstream)
  })
  await new Promise((resolve, reject) => proxy.listen(0, '127.0.0.1', resolve).once('error', reject))
  const base = `http://127.0.0.1:${proxy.address().port}`
  t.after(async () => {
    proxy.closeAllConnections()
    await new Promise(resolve => proxy.close(resolve))
    if (child.exitCode === null && child.signalCode === null) {
      await new Promise(resolve => { child.once('exit', resolve); child.kill('SIGTERM') })
    }
    await rm(dir, { force: true, recursive: true })
  })
  const scoped = path => prefix + path
  await until(async () => (await fetch(base + scoped('/api/session'))).ok, 'proxy did not reach Go')
  const browser = await launchBrowser()
  try {
    const owner = await browser.newContext({ baseURL: base })
    const externalRequests = []
    await owner.route(url => ['https:', 'http:'].includes(url.protocol) && url.origin !== base, route => {
      externalRequests.push(route.request().url())
      return route.abort()
    })
    const page = await owner.newPage()
    const errors = []
    page.on('pageerror', error => errors.push(error.message))
    await page.goto(base + scoped('/index.html'))
    const manifestURL = await page.evaluate(() => document.querySelector('link[rel="manifest"]')?.href)
    assert.equal(manifestURL, base + scoped('/manifest.webmanifest'))
    const manifestResponse = await page.request.get(manifestURL)
    assert.equal(manifestResponse.status(), 200)
    assert.match(manifestResponse.headers()['content-type'], /^application\/manifest\+json/)
    const manifest = await manifestResponse.json()
    assert.equal(manifest.short_name, 'Knovia')
    assert.equal(manifest.display, 'standalone')
    for (const key of ['id', 'start_url', 'scope']) {
      assert.equal(new URL(manifest[key], manifestURL).href, base + scoped('/'))
    }
    for (const size of [192, 512]) {
      const icon = manifest.icons.find(item => item.sizes === `${size}x${size}` && item.purpose === 'any')
      assert.ok(icon)
      const iconURL = new URL(icon.src, manifestURL)
      assert.ok(iconURL.pathname.startsWith(scoped('/assets/')))
      const dimensions = await page.evaluate(async url => {
        const image = new Image()
        image.src = url
        await image.decode()
        return [image.naturalWidth, image.naturalHeight]
      }, iconURL.href)
      assert.deepEqual(dimensions, [size, size])
    }
    await page.getByLabel('Name', { exact: true }).fill('管理员')
    await page.getByLabel('Email').fill('prefix@example.test')
    await page.getByLabel('Password').fill('proxy test password')
    await chooseOption(page.getByRole('combobox', { name: 'Default language' }), 'zh-CN')
    await page.getByRole('button', { name: 'Create administrator account' }).click()
    const sidebarVersion = page.locator('#workspace-sidebar').getByText(`版本 ${version}`, { exact: true })
    await sidebarVersion.waitFor()
    const sidebar = page.locator('#workspace-sidebar')
    const resizer = page.getByRole('separator', { name: '调整侧栏宽度' })
    const sidebarWidth = () => sidebar.evaluate(node => node.offsetWidth)
    const edge = await sidebar.boundingBox()
    const y = edge.y + edge.height / 2
    await page.mouse.move(edge.x + edge.width, y)
    await page.mouse.down()
    await page.mouse.move(edge.x + edge.width + 100, y, { steps: 5 })
    const draggedWidth = await sidebarWidth()
    assert.ok(Math.abs(draggedWidth - edge.width - 100) <= 1)
    await page.mouse.up()
    await page.reload()
    await resizer.waitFor()
    assert.equal(await sidebarWidth(), draggedWidth)
    await resizer.press('ArrowLeft')
    const chosenWidth = draggedWidth - 10
    assert.equal(await sidebarWidth(), chosenWidth)
    const desktopViewport = page.viewportSize()
    await page.setViewportSize({ width: 600, height: desktopViewport.height })
    await until(async () => await sidebarWidth() <= 300, 'sidebar did not adapt to the narrower window')
    await page.setViewportSize(desktopViewport)
    await until(async () => await sidebarWidth() === chosenWidth, 'sidebar did not restore its chosen width')
    const actions = page.locator('.quick-actions')
    const spaceActions = actions.getByRole('button', { name: '更多', exact: true })
    await actions.getByRole('button', { name: '空间设置' }).waitFor()
    await spaceActions.click()
    const singleMenu = page.getByRole('menu', { name: '更多', exact: true })
    await singleMenu.getByRole('menuitem', { name: '退出空间管理' }).waitFor()
    assert.equal(await singleMenu.getByRole('menuitem', { name: '删除空间' }).count(), 0)
    await page.keyboard.press('Escape')
    await singleMenu.waitFor({ state: 'hidden' })
    assert.equal(await spaceActions.getAttribute('aria-expanded'), 'false')
    await page.getByRole('button', { name: '新建页面' }).last().click()
    await page.waitForURL(url => url.pathname === scoped('/') && url.searchParams.has('page'))
    await page.getByRole('textbox', { name: '页面标题' }).waitFor()
    const mode = page.getByRole('switch', { name: '编辑模式' })
    assert.equal(await mode.getAttribute('aria-checked', { timeout: 3000 }), 'true')
    await mode.click()
    await page.locator('.page-title[readonly]').waitFor()
    const treeOnDesktop = page.getByRole('navigation', { name: '页面树' })
    assert.ok(await treeOnDesktop.isVisible())
    const collapseNavigation = page.getByRole('button', { name: '收起导航' })
    assert.equal((await collapseNavigation.textContent()).trim(), '')
    assert.equal(await collapseNavigation.locator('svg').count(), 1)
    await collapseNavigation.click()
    await treeOnDesktop.waitFor({ state: 'hidden' })
    const path = `/api/pages/${new URL(page.url()).searchParams.get('page')}`
    assert.equal(new URL(page.url()).pathname, scoped('/'))
    const editor = page.getByRole('textbox', { name: '文档正文' })
    const editorWidth = () => editor.evaluate(node => node.getBoundingClientRect().width / document.documentElement.clientWidth)
    assert.ok(Math.abs(await editorWidth() - 0.9) < 0.02)
    await mode.click()
    await page.locator('.tiptap[contenteditable=true]').waitFor()
    assert.ok(Math.abs(await editorWidth() - 0.9) < 0.02)
    await page.getByRole('button', { name: '展开导航' }).click()
    await treeOnDesktop.waitFor()
    assert.equal(await sidebarWidth(), chosenWidth)
    await editor.click()
    await editor.evaluate(node => {
      const clipboardData = new DataTransfer()
      clipboardData.setData('text/plain', [
        '# 粘贴标题', '', '**加粗内容**', '', '- 列表项', '', '- [x] 已完成的任务', '',
        '| 列名 |', '| --- |', '| 单元格 |', '',
        '```js', 'const answer = 42', '```',
      ].join('\n'))
      node.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData }))
    })
    assert.equal(await editor.locator('h1').textContent({ timeout: 3000 }), '粘贴标题')
    assert.equal(await editor.locator('strong').textContent(), '加粗内容')
    assert.equal(await editor.locator('ul:not([data-type]) > li').textContent(), '列表项')
    assert.equal(await editor.locator('li[data-checked=true] p').textContent(), '已完成的任务')
    assert.equal(await editor.locator('td').textContent(), '单元格')
    const table = editor.locator('table')
    const tableActions = page.getByRole('button', { name: '表格操作', exact: true })
    async function changeTable(action, rows, columns) {
      await table.locator('td').first().click()
      await tableActions.click()
      await page.getByRole('menu', { name: '表格操作' }).getByRole('menuitem', { name: action, exact: true }).click()
      assert.equal(await table.locator('tr').count(), rows)
      assert.equal(await table.locator('tr').first().locator('th, td').count(), columns)
    }
    await changeTable('在下方插入行', 3, 1)
    await changeTable('在右侧插入列', 3, 2)
    await changeTable('删除整行', 2, 2)
    await changeTable('删除整列', 2, 1)

    assert.match(await editor.locator('pre code').textContent(), /const answer = 42/)
    assert.equal(await editor.locator('pre .hljs-keyword').textContent(), 'const')
    const language = editor.getByRole('combobox', { name: '代码语言' })
    assert.equal(await language.textContent({ timeout: 3000 }), 'JavaScript')
    await chooseOption(language, 'python')
    await until(async () => (await (await owner.request.get(scoped(path))).json()).html?.includes('language-python'), 'changed code language did not save')
    await until(async () => (await (await owner.request.get(scoped(path))).json()).html?.match(/<h1 data-knovia-block="kb-[a-f0-9]{32}">粘贴标题<\/h1>/), 'Markdown paste did not persist')

    await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', {
      configurable: true, value: { writeText: text => { window.copiedBlock = text } },
    }))
    await editor.locator('h1').hover()
    await page.locator('.block-link-trigger').click()
    await page.getByRole('menuitem', { name: '复制定位链接', exact: true }).click()
    assert.equal(await page.evaluate(() => window.copiedBlock), page.url() + '&block=' + await editor.locator('h1').getAttribute('data-knovia-block'))
    await page.evaluate(() => { delete navigator.clipboard })
    const cookie = (await owner.cookies()).find(cookie => cookie.name === 'knovia_session')
    assert.equal(cookie.path, scoped('/'))
    const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aUNsAAAAASUVORK5CYII=', 'base64')
    const upload = page.locator('input[type=file]')
    await upload.setInputFiles({ name: '像素.png', mimeType: 'image/png', buffer: png })
    const image = page.locator('.tiptap img[alt="像素.png"]')
    await image.waitFor()
    const src = await image.getAttribute('src')
    assert.ok(src.startsWith(scoped('/files/')))
    await until(async () => (await (await owner.request.get(scoped(path))).json()).html?.includes('像素.png'), 'prefixed image did not persist')
    await editor.locator('h1').click()
    await page.getByRole('button', { name: '插入与排版', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Draw.io', exact: true }).click()
    const drawio = page.locator('iframe[title="Draw.io 编辑器"]')
    const editorURL = new URL(await drawio.getAttribute('src'), base)
    assert.equal(editorURL.origin, base)
    assert.match(editorURL.pathname, /^\/docmost\/assets\/drawio\//)
    const frame = drawio.contentFrame()
    const rectangle = frame.getByLabel('Rectangle', { exact: true }).first()
    const saveDrawing = frame.locator('button').filter({ hasText: /^保存$/ })
    await rectangle.click({ timeout: 12000 })
    await saveDrawing.click({ timeout: 8000 })
    const preview = page.locator('.tiptap img[alt="drawio"]')
    await preview.waitFor({ timeout: 12000 })
    assert.ok((await preview.getAttribute('src')).startsWith(scoped('/files/')))
    await resaveDrawing(page, scoped(path), 'drawio', rectangle, saveDrawing)
    assert.deepEqual(externalRequests, [])
    await until(async () => {
      const { html } = await (await owner.request.get(scoped(path))).json()
      return html?.includes('alt="drawio"') && html.includes('像素.png')
    }, 'prefixed Draw.io preview and standalone image did not persist')
    await enableSharing(owner.request, prefix)
    const { share: { token: shareId } } = await (await owner.request.put(scoped(path + '/share'), { data: { descendants: false } })).json()
    await page.reload()
    await page.getByRole('button', { name: '分享', exact: true }).click()
    const share = page.getByRole('link', { name: '打开公开页' })
    assert.equal(await share.getAttribute('href'), base + scoped(`/share/${shareId}`))
    const guest = await browser.newPage({ baseURL: base })
    async function rejectedAuthSubmit(path, label, message, status = 400) {
      await guest.route('**' + scoped(path), route => route.fulfill({ status, json: { error: message } }), { times: 1 })
      await guest.getByRole('button', { name: label, exact: true }).click()
      await guest.locator('.auth-panel form').getByRole('alert').filter({ hasText: message }).waitFor()
    }
    const guestSize = guest.viewportSize()
    await guest.setViewportSize({ width: 375, height: 667 })
    await guest.goto(base + scoped('/'))
    const loginTitle = await guest.getByRole('heading', { name: '登录 Knovia' }).boundingBox()
    const loginButton = await guest.getByRole('button', { name: '登录', exact: true }).boundingBox()
    assert.ok(loginTitle.y < 150 && loginButton.y + loginButton.height < 667)
    await guest.getByLabel('邮箱', { exact: true }).fill('guest@example.test')
    await guest.getByLabel('密码', { exact: true }).fill('mistyped password')
    await rejectedAuthSubmit('/api/login', '登录', '邮箱或密码错误', 401)
    assert.equal(await guest.getByLabel('邮箱', { exact: true }).inputValue(), 'guest@example.test')
    await guest.setViewportSize(guestSize)
    await guest.goto(base + scoped(`/share/${shareId}`))
    const sharedImage = guest.locator('.readonly img[alt="像素.png"]')
    await sharedImage.waitFor()
    const scopedImage = await sharedImage.getAttribute('src')
    assert.ok(scopedImage.startsWith(scoped(`/api/public/${shareId}/`)))
    assert.deepEqual(await (await guest.request.get(scopedImage)).body(), png)
    assert.ok((await guest.request.get(src)).status() >= 400)
    assert.equal((await owner.request.get(scoped(path + '/export?format=markdown'))).status(), 200)
    assert.ok(requested.some(url => url.startsWith(scoped('/assets/'))))
    assert.ok(requested.every(url => url.startsWith(scoped('/'))), requested.join('\n'))
    await page.getByRole('dialog', { name: '页面分享' }).getByRole('button', { name: '关闭', exact: true }).click()
    await page.setViewportSize({ width: 390, height: 760 })
    await page.getByRole('button', { name: '导航', exact: true }).click()
    await page.getByRole('navigation', { name: '页面树' }).waitFor()
    assert.equal(await resizer.isVisible(), false)
    assert.equal(await sidebarWidth(), 280)
    await page.keyboard.press('Escape')
    await page.getByRole('navigation', { name: '页面树' }).waitFor({ state: 'hidden' })

    const longPage = await (await owner.request.post(scoped('/api/pages'), { data: { space: 1, title: '长文档' } })).json()
    const headings = Array.from({ length: 45 }, (_, index) => `章节 ${index + 1}`)
    const zipChild = await (await owner.request.post(scoped('/api/pages'), {
      data: { space: 1, parent: longPage.id, title: '打包子页面' },
    })).json()
    const saved = await owner.request.put(scoped(`/api/pages/${longPage.id}`), { data: {
      title: longPage.title, html: headings.map(heading => `<h2>${heading}</h2><p>正文内容</p>`).join(''),
      body: headings.join('\n'),
    } })
    assert.equal(saved.status(), 200)
    await Promise.all(Array.from({ length: 26 }, async (_, index) => {
      const response = await owner.request.post(scoped('/api/pages'), { data: { space: 1, title: `树节点 ${index + 1}` } })
      assert.equal(response.status(), 201)
    }))
    await page.goto(base + scoped(`/?page=${longPage.id}`))
    await page.getByRole('button', { name: '导航', exact: true }).click()
    const tree = page.getByRole('navigation', { name: '页面树' })
    await tree.getByRole('button', { name: '长文档的页面操作', exact: true }).click()
    const zipItem = await checkSidebarMenu(page, ['导出页面', '归档页面', '批量操作'])
    await zipItem.click()
    const exportModal = page.getByRole('dialog', { name: '导出页面', exact: true })
    assert.equal(await exportModal.getByRole('combobox', { name: '文件格式' }).textContent(), 'Markdown')
    assert.equal(await exportModal.getByLabel('包含子页面').isChecked(), true)
    assert.equal(await exportModal.getByRole('radio', { name: '每个页面单独保存' }).isChecked(), true)
    const [archive] = await Promise.all([
      page.waitForEvent('download'), exportModal.getByRole('button', { name: '导出', exact: true }).click(),
    ])
    const bytes = await readFile(await archive.path())
    assert.ok(bytes.includes(Buffer.from(`pages/${longPage.id}/${zipChild.id}.md`)))
    await tree.getByRole('button', { name: '长文档的页面操作', exact: true }).click()
    await zipItem.click()
    const exportBounds = await exportModal.boundingBox()
    const layout = exportModal.getByRole('group', { name: '导出结果' })
    await layout.getByRole('radio', { name: '合并为一份文档' }).check()
    await exportModal.getByRole('combobox', { name: '文件格式' }).click()
    await page.getByRole('option', { name: 'HTML', exact: true }).click()
    assert.equal(await layout.isVisible(), false)
    await exportModal.getByRole('combobox', { name: '文件格式' }).click()
    await page.getByRole('option', { name: 'Markdown', exact: true }).click()
    await exportModal.getByLabel('包含子页面').uncheck()
    assert.equal(await layout.isVisible(), false)
    assert.deepEqual(await exportModal.boundingBox(), exportBounds)
    await exportModal.getByText('将下载「长文档.md」。').waitFor()
    await exportModal.getByLabel('包含子页面').check()
    const [combinedDownload] = await Promise.all([
      page.waitForEvent('download'), exportModal.getByRole('button', { name: '导出', exact: true }).click(),
    ])
    assert.equal(combinedDownload.suggestedFilename(), '长文档.md')
    const chapters = await readFile(await combinedDownload.path(), 'utf8')
    assert.match(chapters, /^# 长文档$/m)
    assert.match(chapters, /^## 章节 45$/m)
    assert.match(chapters, /^## 打包子页面$/m)
    await tree.hover()
    await page.mouse.wheel(0, 1000)
    await page.waitForFunction(() => document.querySelector('.page-tree').scrollTop > 0, null, { timeout: 3000 })
    await page.keyboard.press('Escape')
    await tree.waitFor({ state: 'hidden' })
    const more = page.getByRole('button', { name: '更多', exact: true })
    async function documentTool(group, action) {
      await more.click()
      const sheet = page.getByRole('dialog', { name: '更多工具', exact: true })
      const bounds = await sheet.boundingBox()
      assert.deepEqual(await sheet.locator('.document-tool-list button').allTextContents(),
        ['阅读与收藏', '目录、详情与附件', '版本与审阅', '导出与打印', '页面管理'])
      await sheet.getByRole('button', { name: group, exact: true }).click()
      const choices = page.getByRole('dialog', { name: group, exact: true })
      assert.deepEqual(await choices.boundingBox(), bounds)
      await choices.getByRole('button', { name: action, exact: true }).click()
    }
    await page.evaluate(() => window.scrollTo(0, 650))
    await page.waitForFunction(() => scrollY > 500 && document.querySelector('.topbar').getBoundingClientRect().top === 0)
    await documentTool('目录、详情与附件', '目录')
    assert.ok(await page.evaluate(() => scrollY > 500))
    const outline = page.getByRole('dialog', { name: '页面目录' })
    const outlineList = outline.locator('.dialog-content')
    await outlineList.hover()
    await page.mouse.wheel(0, 1700)
    await page.waitForFunction(() => document.querySelector('dialog.side-panel .dialog-content').scrollTop > 0, null, { timeout: 3000 })
    assert.ok(await outline.getByRole('button', { name: '关闭', exact: true }).isVisible())
    await outline.getByRole('button', { name: '章节 45', exact: true }).click()
    await outline.waitFor({ state: 'hidden' })
    const lastHeading = page.getByRole('heading', { name: '章节 45', exact: true })
    assert.ok(await lastHeading.evaluate(node => {
      const rect = node.getBoundingClientRect()
      return rect.top >= document.querySelector('.page-tools').getBoundingClientRect().bottom && rect.bottom <= innerHeight
    }))
    const sourcePage = await (await owner.request.post(scoped('/api/pages'), {
      data: { space: 1, title: '源码试验' },
    })).json()
    const sourcePath = scoped(`/api/pages/${sourcePage.id}`)
    assert.equal((await owner.request.put(sourcePath, { data: {
      title: sourcePage.title, body: '原始段落',
      html: '<p>原始段落</p><pre><code class="language-python">print(1)\n</code></pre>' +
        '<ul data-type="taskList"><li data-type="taskItem" data-checked="true"><div><p>已有任务</p></div></li></ul>',
    } })).status(), 200)
    await page.goto(base + scoped(`/?page=${sourcePage.id}`))
    const toggleSource = () => documentTool('阅读与收藏', '源码模式')
    const sourceInput = page.getByRole('textbox', { name: 'Markdown 源码' })
    await toggleSource()
    await sourceInput.waitFor()
    const markdown = await sourceInput.innerText()
    assert.match(markdown, /```python\nprint\(1\)\n\n```/)
    assert.match(markdown, /- \[x\] 已有任务/)
    assert.equal(await sourceInput.isEditable(), true)
    const rich = '<details open>\n<summary>示例</summary>\n\n<font color="red">甲<br>乙</font> List<T>\n\n' +
      '<details><summary>内层</summary><mark>重点</mark></details>\n\n</details>'
    await sourceInput.fill(markdown.replace('原始段落', '## 源码标题\n\n改写后的段落') + '\n\n' + rich)
    await until(async () => {
      const saved = await (await owner.request.get(sourcePath)).json()
      return saved.body?.includes('改写后的段落') && saved.epoch === 1
    }, 'Markdown source did not save in a new epoch')
    await toggleSource()
    await page.getByRole('heading', { name: '源码标题', exact: true }).waitFor()
    const rendered = page.getByRole('textbox', { name: '文档正文' })
    assert.equal(await rendered.getAttribute('contenteditable'), 'false')
    assert.equal(await rendered.locator('pre code').textContent(), 'print(1)\n')
    assert.equal(await rendered.locator('input[type="checkbox"]').isChecked(), true)
    assert.deepEqual(await rendered.locator('font[color="red"]').allTextContents(), ['甲', '乙'])
    assert.equal(await rendered.locator('details[open]').count(), 1)
    await rendered.locator('details details summary').click()
    await rendered.locator('details mark').waitFor()

    await rendered.getByText('改写后的段落', { exact: true }).evaluate(node => {
      const range = document.createRange()
      range.selectNodeContents(node)
      const selection = window.getSelection()
      selection.removeAllRanges()
      selection.addRange(range)
    })
    await page.getByRole('button', { name: '添加评论', exact: true }).click()
    const sourceComments = page.getByRole('dialog', { name: '评论' })
    await sourceComments.getByRole('textbox', { name: '评论内容' }).fill('源码编辑后保留选区')
    await sourceComments.getByRole('button', { name: '发送评论' }).click()
    await rendered.locator('.comment-marker').waitFor()
    await sourceComments.getByRole('button', { name: '关闭', exact: true }).click()
    await toggleSource()
    await sourceInput.waitFor()
    const reopened = await sourceInput.innerText()
    assert.match(reopened, /<font color="red">甲<\/font><br><font color="red">乙<\/font>/)
    assert.match(reopened, /<details>\s*<summary>内层<\/summary>/)
    await sourceInput.fill(reopened.trimEnd().replace('重点', '修改重点') + '\n\n源码新增段落')
    await page.getByText('源码已保存', { exact: true }).waitFor()
    await toggleSource()
    assert.equal(await rendered.locator('.comment-marker').count(), 1)
    assert.equal(await rendered.locator('details mark').textContent(), '修改重点')
    const [savedComment] = await (await owner.request.get(sourcePath + '/comments')).json()
    assert.equal(JSON.parse(savedComment.Anchor)[0], 2)

    const { state: savedState, epoch } = await (await owner.request.get(sourcePath)).json()
    const { user } = await (await owner.request.get(scoped('/api/session'))).json()
    await page.evaluate(({ key, draft }) => localStorage.setItem(key, JSON.stringify(draft)), {
      key: `knovia-draft${prefix}:${user.id}:${sourcePage.id}:${epoch}`,
      draft: { state: savedState, epoch, title: '离线标题草稿', titleDirty: true },
    })
    await toggleSource()
    await sourceInput.waitFor()
    assert.equal(await sourceInput.isEditable(), false)
    await page.getByRole('switch', { name: '编辑模式' }).click()
    await until(async () => (await (await owner.request.get(sourcePath)).json()).title === '离线标题草稿',
      'opening source mode must preserve the local visual draft')

    const removable = await (await owner.request.post(scoped('/api/spaces'), {
      data: { name: '临时测试空间', defaultRole: 'none' },
    })).json()
    await page.goto(base + scoped(`/?space=${removable.id}`))
    await page.getByRole('heading', { name: '临时测试空间', exact: true }).waitFor()
    const dashboard = page.locator('.space-dashboard')
    assert.ok((await dashboard.boundingBox()).width >= 340)
    const trashPages = await Promise.all(['废弃页面甲', '废弃页面乙'].map(async title => {
      const response = await owner.request.post(scoped('/api/pages'), { data: { space: removable.id, title } })
      const created = await response.json()
      const path = scoped(`/api/pages/${created.id}`)
      assert.equal((await owner.request.patch(path, { data: { deleted: true } })).status(), 200)
      return path
    }))
    await page.getByRole('button', { name: '导航', exact: true }).click()
    const spaceMenu = page.getByRole('button', { name: '空间菜单', exact: true })
    await sidebarVersion.waitFor()
    const sidebarSpaceActions = page.getByRole('menu', { name: '空间菜单', exact: true })
    await spaceMenu.click()
    await sidebarSpaceActions.getByRole('menuitem', { name: '导入文件', exact: true }).click()
    const importFiles = page.getByRole('dialog', { name: '导入文件', exact: true })
    await importFiles.getByLabel('Markdown、HTML 或 ZIP').waitFor()
    await importFiles.getByRole('button', { name: '关闭', exact: true }).click()
    await spaceMenu.click()
    await sidebarSpaceActions.getByRole('menuitem', { name: '导出空间', exact: true }).click()
    const spaceExport = page.getByRole('dialog', { name: '导出空间', exact: true })
    assert.equal(await spaceExport.getByRole('link', { name: 'Markdown ZIP' }).getAttribute('href'),
      scoped(`/api/spaces/${removable.id}/export?format=markdown`))
    await spaceExport.getByRole('button', { name: '关闭', exact: true }).click()
    await spaceMenu.click()
    await sidebarSpaceActions.getByRole('menuitem', { name: '回收站', exact: true }).click()
    await page.waitForURL(url => url.searchParams.get('trash') === '1')
    await page.reload()
    const trash = page.getByRole('region', { name: '已删除页面' })
    await trash.getByText('临时测试空间 / 废弃页面甲', { exact: true }).waitFor()
    await trash.getByRole('button', { name: '永久删除 废弃页面甲' }).click()
    await page.getByRole('dialog', { name: '永久删除页面' }).getByRole('button', { name: '永久删除', exact: true }).click()
    await trash.getByText('临时测试空间 / 废弃页面甲', { exact: true }).waitFor({ state: 'hidden' })
    assert.equal((await owner.request.get(trashPages[0])).status(), 404)
    await page.getByRole('button', { name: '清空回收站', exact: true }).click()
    await page.getByRole('dialog', { name: '清空回收站' }).getByLabel('空间名称').fill('临时测试空间')
    await page.getByRole('dialog', { name: '清空回收站' }).getByLabel('当前密码').fill('proxy test password')
    await page.getByRole('dialog', { name: '清空回收站' }).getByRole('button', { name: '清空回收站', exact: true }).click()
    await trash.getByText('回收站为空。').waitFor()
    assert.equal((await owner.request.get(trashPages[1])).status(), 404)
    await page.getByRole('button', { name: '导航', exact: true }).click()
    await spaceMenu.click()
    await sidebarSpaceActions.getByRole('menuitem', { name: '返回页面', exact: true }).click()
    await page.waitForURL(url => !url.searchParams.has('trash'))
    await page.getByRole('button', { name: '导航', exact: true }).click()
    await page.getByRole('button', { name: '设置', exact: true }).click()
    const settings = page.locator('.settings-layout')
    await settings.getByRole('button', { name: '工作区', exact: true }).click()
    await settings.getByRole('button', { name: '快照与备份', exact: true }).click()
    const snapshots = settings.getByRole('region', { name: '快照设置' })
    const interval = snapshots.getByLabel('快照间隔（分钟）')
    await interval.waitFor()
    assert.equal(await interval.inputValue(), '10')
    await snapshots.getByText(/停笔 5 分钟后/).waitFor()
    await interval.fill('12')
    await snapshots.getByRole('button', { name: '保存快照设置' }).click()
    await snapshots.getByText('快照设置已保存').waitFor()
    await settings.getByRole('button', { name: '返回设置首页' }).click()
    await settings.getByRole('button', { name: '空间', exact: true }).click()
    await settings.getByRole('button', { name: '基本设置', exact: true }).click()
    const selectSpace = settings.getByRole('combobox', { name: '要修改的空间', exact: true })
    const openSpace = settings.getByRole('combobox', { name: '页面默认权限', exact: true })
    await chooseOption(selectSpace, String(removable.id))
    await settings.getByLabel('名称', { exact: true }).fill('临时测试空间已编辑')
    await chooseOption(openSpace, 'edit')
    await settings.getByRole('button', { name: '更新空间', exact: true }).click()
    const readSettings = async () => (await (await owner.request.get(scoped(`/api/spaces/${removable.id}/settings`))).json()).spaces[0]
    await until(async () => {
      const space = await readSettings()
      return space.name === '临时测试空间已编辑' && space.defaultRole === 'edit'
    }, 'space settings did not accept enabling editing')
    await page.locator('.toast', { hasText: '设置已保存' }).waitFor()
    await chooseOption(selectSpace, String(removable.id))
    await chooseOption(openSpace, 'none')
    await settings.getByRole('button', { name: '更新空间', exact: true }).click()
    await until(async () => (await readSettings()).defaultRole === 'none', 'space settings did not accept disabling editing')
    await settings.getByRole('button', { name: '返回设置首页' }).click()
    await settings.getByRole('button', { name: '工作区', exact: true }).click()
    await settings.getByRole('button', { name: '空间与模板', exact: true }).click()
    await settings.getByRole('button', { name: '删除空间 临时测试空间已编辑', exact: true }).click()
    await page.getByRole('button', { name: '移入空间回收站', exact: true }).click()
    await until(async () => !(await (await owner.request.get(scoped('/api/spaces'))).json()).some(space => space.id === removable.id), 'temporary space not deleted')

    const relay = await smtpInbox(t)
    await settings.getByRole('button', { name: '返回设置首页' }).click()
    await settings.getByRole('button', { name: '邮件与 Webhook', exact: true }).click()
    await settings.getByLabel('SMTP 主机').fill('127.0.0.1')
    await settings.getByLabel('端口').fill(String(relay.port))
    await chooseOption(settings.getByRole('combobox', { name: '连接加密', exact: true }), 'none')
    await settings.getByLabel('发件人地址').fill('knovia@example.test')
    await settings.getByLabel('公开站点地址').fill(base)
    await settings.getByRole('button', { name: '保存邮件设置' }).click()
    await settings.getByText('邮件设置已保存').waitFor()
    await settings.getByRole('button', { name: '返回设置首页' }).click()
    await settings.getByRole('button', { name: '登录与注册', exact: true }).click()
    await settings.getByRole('tab', { name: '注册规则' }).click()
    await settings.getByLabel('允许通过邮箱验证自行注册').check()
    await settings.getByLabel('自行注册需工作区管理员审批').uncheck()
    await settings.getByRole('button', { name: '保存注册设置' }).click()
    await settings.getByText('注册设置已保存').waitFor()
    await guest.goto(base + scoped('/'))
    await guest.getByRole('link', { name: '注册账号' }).click()
    await guest.getByLabel('邮箱').fill('invitee@example.test')
    await guest.getByRole('button', { name: '发送验证邮件' }).click()
    await guest.getByRole('heading', { name: '请查收邮件' }).waitFor()
    await until(() => relay.messages.length === 1, 'signup email never arrived')
    const email = relay.messages[0].replaceAll('=\r\n', '').replaceAll('=3D', '=')
    const [verification] = email.match(/https?:\/\/[^\s]+#register=[a-f0-9]{64}/) || []
    assert.ok(verification?.startsWith(base + scoped('/#register=')))
    const [, code] = email.match(/(\d{6})\r?\n/) || []
    assert.ok(code)
    await guest.getByLabel('邮箱验证码', { exact: true }).fill(code)
    await guest.getByLabel('姓名', { exact: true }).fill('注册成员')
    const initialPassword = 'signup test password'
    await guest.getByLabel('新密码', { exact: true }).fill(initialPassword)
    await guest.getByLabel('确认密码', { exact: true }).fill(initialPassword)
    await rejectedAuthSubmit('/api/signup/verify', '创建账号', '验证码或验证链接无效、已过期或已使用')
    assert.equal(await guest.getByLabel('邮箱验证码', { exact: true }).getAttribute('aria-invalid'), 'true')
    assert.equal(await guest.getByLabel('姓名', { exact: true }).inputValue(), '注册成员')
    await guest.getByRole('button', { name: '创建账号' }).click()
    await guest.getByRole('heading', { name: '注册完成' }).waitFor()
    await guest.getByRole('link', { name: '返回登录' }).click()
    await guest.getByLabel('邮箱', { exact: true }).fill('invitee@example.test')
    await guest.getByLabel('密码', { exact: true }).fill(initialPassword)
    await guest.getByRole('button', { name: '登录', exact: true }).click()
    await guest.getByRole('button', { name: '注册成员', exact: true }).click()
    const account = guest.locator('.settings-layout')
    const profile = account.getByRole('region', { name: '个人资料', exact: true })
    const emailField = profile.getByLabel('登录邮箱', { exact: true })
    assert.equal(await emailField.inputValue(), 'invitee@example.test')
    assert.equal(await emailField.getAttribute('readonly'), '')
    assert.equal(await profile.getByLabel('姓名', { exact: true }).inputValue(), '注册成员')
    await profile.getByLabel('姓名', { exact: true }).fill('新的注册人姓名')
    await profile.getByRole('button', { name: '保存资料', exact: true }).click()
    await guest.getByText('个人资料已保存', { exact: true }).waitFor()
    assert.equal((await (await guest.request.get(scoped('/api/session'))).json()).user.name, '新的注册人姓名')
    await profile.getByRole('button', { name: '修改密码', exact: true }).click()
    const editPassword = guest.getByRole('region', { name: '修改密码', exact: true })
    await editPassword.getByLabel('当前密码', { exact: true }).fill(initialPassword)
    await editPassword.getByLabel('新密码', { exact: true }).fill('new account password')
    await editPassword.getByLabel('确认密码', { exact: true }).fill('new account password')
    await editPassword.getByRole('button', { name: '保存新密码', exact: true }).click()
    await editPassword.waitFor({ state: 'hidden' })
    await until(() => relay.messages.length === 2, 'password change notice never arrived')
    assert.ok(relay.messages[1].includes('To: invitee@example.test'))
    relay.messages.splice(0, 2)
    assert.ok((await (await guest.request.get(scoped('/api/session'))).json()).user.id > 0)
    await account.getByRole('button', { name: '界面与编辑', exact: true }).click()
    const preferences = account.getByRole('region', { name: '偏好设置' })
    await chooseOption(preferences.getByRole('combobox', { name: '外观主题', exact: true }), 'dark')
    await preferences.getByRole('button', { name: '保存偏好' }).click()
    await preferences.getByText('偏好设置已保存').waitFor()
    assert.equal(await guest.locator('html').getAttribute('data-theme'), 'dark')
    await account.getByRole('button', { name: '返回 Knovia', exact: true }).click()
    await guest.getByRole('button', { name: '新的注册人姓名', exact: true }).click()
    await profile.getByRole('button', { name: '退出登录', exact: true }).click()
    await guest.getByRole('link', { name: '忘记密码' }).click()
    await guest.getByLabel('邮箱').fill('invitee@example.test')
    await guest.getByRole('button', { name: '发送重置邮件' }).click()
    await guest.getByRole('heading', { name: '请查收邮件' }).waitFor()
    await until(() => relay.messages.length === 1, 'reset email never arrived')
    const resetLink = readAccountLink(relay, 'reset')
    await guest.goto(resetLink.href)
    await guest.getByLabel('新密码', { exact: true }).fill('recovered account secret')
    await guest.getByLabel('确认密码', { exact: true }).fill('recovered account secret')
    await rejectedAuthSubmit('/api/account/reset', '保存新密码', '链接已失效，请重新申请')
    assert.equal(await guest.getByLabel('新密码', { exact: true }).inputValue(), 'recovered account secret')
    await guest.getByRole('button', { name: '保存新密码' }).click()
    await guest.getByRole('heading', { name: '密码已重置' }).waitFor()
    assert.equal((await guest.request.post(scoped('/api/login'), { data: {
      email: 'invitee@example.test', password: 'recovered account secret',
    } })).status(), 200)
    assert.deepEqual(errors, [])
  } finally {
    await browser.close()
  }
})

async function pageTreeWorkspace(t) {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-tree-'))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listen = `127.0.0.1:${await port()}`
  const baseURL = `http://${listen}`
  const child = spawn(binary, ['-listen', listen, '-data', dir], { stdio: 'ignore' })
  t.after(async () => {
    if (child.exitCode === null && child.signalCode === null) {
      await new Promise(resolve => {
        child.once('exit', resolve)
        child.kill()
      })
    }
    await rm(dir, { force: true, recursive: true })
  })
  await until(async () => (await fetch(baseURL + '/api/session')).ok, 'Go server did not start')
  const browser = await launchBrowser()
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL })
  const setup = await page.request.post('/api/setup', { data: { defaultLanguage: 'zh-CN', name: '管理员', email: 'admin@example.test', password: 'admin test password' } })
  assert.equal(setup.status(), 201)
  const add = async (title, parent = 0) => {
    const response = await page.request.post('/api/pages', { data: { space: 1, title, parent } })
    assert.equal(response.status(), 201)
    return (await response.json()).id
  }
  return { page, add }
}

test('page tree keeps its scroll position when opening chapters on desktop and mobile', { timeout: 60000 }, async t => {
  const { page, add } = await pageTreeWorkspace(t)
  const folder = await add('操作手册')
  const chapters = []
  for (let i = 1; i <= 32; i++) chapters.push(await add(`章节 ${i}`, folder))
  const tree = page.locator('.page-tree')
  const chapter = n => tree.getByRole('button', { name: `章节 ${n}`, exact: true })
  const position = () => tree.evaluate(node => node.scrollTop)
  const openNavigation = () => page.getByRole('button', { name: '导航', exact: true }).click()
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 720 })
    await page.goto('/?page=' + chapters[0])
    if (width === 390) await openNavigation()
    await chapter(24).evaluate(node => node.scrollIntoView({ block: 'center' }))
    const before = await position()
    assert.ok(before > 0)
    for (const n of [24, 25]) {
      await chapter(n).click()
      await page.locator(`.document[data-page="${chapters[n - 1]}"]`).waitFor()
      if (width === 390) await openNavigation()
      await tree.waitFor()
      assert.equal(await position(), before)
      assert.equal(await chapter(n).getAttribute('aria-current'), 'page')
    }
    await page.goBack()
    await page.locator(`.document[data-page="${chapters[23]}"]`).waitFor()
    if (width === 390) await openNavigation()
    assert.equal(await position(), before)

    await page.goto('/?page=' + chapters.at(-1))
    if (width === 390) await openNavigation()
    assert.ok(await chapter(32).evaluate(node => {
      const tree = node.closest('.page-tree').getBoundingClientRect()
      const item = node.getBoundingClientRect()
      // Scroll offsets can round to whole pixels while the row has fractional bounds.
      return item.top >= tree.top - 1 && item.bottom <= tree.bottom + 1 && window.scrollY === 0
    }))
  }
})

test('page tree previews sibling and child drops and clears cancelled targets', { timeout: 60000 }, async t => {
  const { page, add } = await pageTreeWorkspace(t)
  const source = await add('移动页面')
  const folder = await add('目标页面')
  await add('目标的子页面', folder)
  await page.goto('/')
  const tree = page.getByRole('navigation', { name: '页面树' })
  const toggle = tree.getByRole('button', { name: '目标页面的子页面' })
  await toggle.waitFor()
  assert.equal(await tree.locator('.tree-link').count(), 2)
  await toggle.click()
  await toggle.click()
  await toggle.click()
  assert.equal(await tree.locator('.tree-link').count(), 3)
  const row = name => tree.locator('.tree-row').filter({ has: page.getByRole('button', { name, exact: true }) })
  const sourceRow = row('移动页面')
  const folderRow = row('目标页面')
  const childRow = row('目标的子页面')
  const indicator = tree.locator('[data-drop-placement]')
  const sidebar = page.locator('#workspace-sidebar')
  const edge = await sidebar.boundingBox()
  const sourceBounds = await sourceRow.boundingBox()
  const rowCenter = sourceBounds.y + sourceBounds.height / 2
  await page.mouse.move(edge.x + edge.width, rowCenter)
  await page.mouse.down()
  await page.mouse.move(edge.x + edge.width + 100, rowCenter, { steps: 5 })
  await page.mouse.up()
  assert.ok(Math.abs((await sidebar.boundingBox()).width - edge.width - 100) <= 1)

  const drag = async (from, to, position) => {
    const origin = await from.boundingBox()
    const target = await to.boundingBox()
    const x = target.x + target.width * 0.55
    const y = target.y + target.height * position
    await page.mouse.move(origin.x + origin.width * 0.55, origin.y + origin.height / 2)
    await page.mouse.down()
    await page.mouse.move(x, y, { steps: 8 })
    await page.mouse.move(x + 1, y)
  }

  await drag(sourceRow, folderRow, 0.12)
  await folderRow.and(tree.locator('[data-drop-placement="before"]')).waitFor()
  assert.equal(await indicator.evaluate(node => getComputedStyle(node, '::before').height), '2px')
  await page.keyboard.press('Escape')
  await page.mouse.up()
  await indicator.waitFor({ state: 'detached' })

  await drag(sourceRow, folderRow, 0.9)
  await childRow.and(tree.locator('[data-drop-placement="after"]')).waitFor()
  await page.mouse.up()
  await until(async () => {
    const pages = await (await page.request.get('/api/pages?space=1')).json()
    return pages.filter(item => !item.parent).map(item => item.id).join() === `${folder},${source}`
  }, 'page did not move after the expanded branch')
  await until(async () => (await tree.locator('.tree-link').allTextContents()).join() === '目标页面,目标的子页面,移动页面',
    'sidebar order did not refresh')

  await drag(sourceRow, folderRow, 0.5)
  await folderRow.and(tree.locator('[data-drop-placement="inside"]')).waitFor()
  await page.mouse.up()
  await until(async () => (await (await page.request.get(`/api/pages/${source}`)).json()).parent === folder,
    'page did not become a child')
  await indicator.waitFor({ state: 'detached' })
  await sourceRow.waitFor()

  await drag(folderRow, childRow, 0.5)
  assert.equal(await indicator.count(), 0)
  await page.mouse.up()
  assert.equal((await (await page.request.get(`/api/pages/${folder}`)).json()).parent, 0)
})

test('reader preferences, live chapter navigation and withdrawal of a personal share', { timeout: 75000 }, async t => {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-personal-sharing-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const executable = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', executable, '.'])
  const address = `127.0.0.1:${await port()}`
  const baseURL = 'http://' + address
  const child = spawn(executable, ['-listen', address, '-data', dir], { stdio: 'ignore' })
  t.after(() => child.exitCode != null || child.signalCode != null ? undefined : new Promise(resolve => {
    child.once('exit', resolve)
    child.kill('SIGTERM')
  }))
  await until(() => fetch(baseURL + '/api/session').then(r => r.ok), 'setup service')
  const browser = await launchBrowser()
  t.after(() => browser.close())
  const reader = await browser.newPage({ baseURL })
  reader.setDefaultTimeout(7000)
  const account = reader.request
  assert.equal((await account.post('/api/setup', { data: { defaultLanguage: 'zh-CN', name: '设计组', email: 'design@example.test', password: 'reader password' } })).status(), 201)
  await enableSharing(account)
  const page = await (await account.post('/api/pages', { data: { space: 1, title: '对外手册' } })).json()
  const path = '/?page=' + page.id
  const html = '<h2><a href="https://example.org/guide">文档说明</a></h2><p>参考<a href="https://example.org/guide">使用指南</a>。</p>' +
    Array.from({ length: 9 }, (_, i) => `<p><a href="https://example.org/section/${i}">参考 ${i + 1}</a></p>`).join('') +
    '<p>操作说明</p>'.repeat(20) + '<h3>进阶操作</h3>' + '<p>操作说明</p>'.repeat(20)
  const saved = await account.put('/api/pages/' + page.id, { data: { title: page.title, epoch: page.epoch, revision: page.revision, html } })
  assert.equal(saved.status(), 200)
  let previews = 0
  let active = 0
  let maxActive = 0
  await reader.route('**/api/link-preview?**', async route => {
    previews++
    active++
    maxActive = Math.max(active, maxActive)
    await delay(25)
    active--
    await route.fulfill({ json: { title: '示例站点指南', site: '示例网站', description: '手册摘要' } })
  })
  await reader.goto(path)
  await reader.getByRole('link', { name: '使用指南' }).waitFor()
  assert.equal(await reader.getByRole('dialog', { name: '页面目录' }).count(), 0)
  assert.equal(previews, 0)
  await reader.goto('/?settings=preferences')
  await reader.getByLabel('编辑时固定工具栏').check()
  await reader.getByLabel('阅读时显示外部链接预览').check()
  await reader.getByLabel('打开页面时自动展开右侧目录').check()
  await reader.getByRole('button', { name: '保存偏好' }).click()
  await reader.getByText('偏好设置已保存').waitFor()
  await reader.goto(path)
  await reader.getByRole('dialog', { name: '页面目录' }).getByRole('button', { name: '文档说明' }).waitFor()
  await reader.locator('.website-preview-card').nth(10).waitFor()
  assert.equal(previews, 10)
  assert.ok(maxActive <= 3)
  await reader.getByRole('button', { name: '附件', exact: true }).click()
  await reader.getByRole('dialog', { name: '附件', exact: true }).getByRole('button', { name: '关闭', exact: true }).click()
  const outline = reader.getByRole('dialog', { name: '页面目录' })
  await outline.getByRole('button', { name: '文档说明', exact: true }).waitFor()
  const formatBar = reader.getByRole('toolbar', { name: '常用格式' })
  assert.equal(await formatBar.count(), 0)
  await outline.getByRole('button', { name: '进阶操作', exact: true }).click()
  await reader.waitForFunction(() => {
    const tools = document.querySelector('.page-tools')
    const chapter = document.querySelector('.tiptap h3').getBoundingClientRect()
    return scrollY > 500 && getComputedStyle(tools).boxShadow !== 'none' &&
      chapter.top >= tools.getBoundingClientRect().bottom && chapter.bottom <= innerHeight
  })
  await reader.locator('.desktop-document-more').click()
  await reader.getByRole('menu', { name: '页面操作' }).waitFor()
  assert.ok(await reader.evaluate(() => scrollY > 500))
  await reader.keyboard.press('Escape')
  await reader.getByRole('switch', { name: '编辑模式' }).click()
  await outline.getByRole('button', { name: '文档说明', exact: true }).waitFor()
  await formatBar.waitFor()
  assert.ok(await reader.evaluate(() => scrollY > 500))
  assert.equal(await reader.getByRole('button', { name: '插入与排版', exact: true }).count(), 0)
  const viewport = reader.viewportSize()
  await formatBar.getByRole('button', { name: '排版', exact: true }).click()
  await reader.getByRole('menuitem', { name: '引用块', exact: true }).waitFor()
  await reader.keyboard.press('Escape')
  for (const width of [900, 390]) {
    await reader.setViewportSize({ width, height: 740 })
    await reader.waitForFunction(() => {
      const tools = document.querySelector('.page-tools').getBoundingClientRect()
      const drawer = document.querySelector('.side-panel[open]').getBoundingClientRect()
      return tools.top === 0 && Math.abs(drawer.top - tools.bottom) <= 1
    })
    assert.deepEqual(await formatBar.getByRole('button').allTextContents(), ['加粗', '斜体', '更多工具'])
    await formatBar.getByRole('button', { name: '更多工具' }).click()
    const more = reader.getByRole('menu', { name: '更多工具' })
    await more.getByRole('menuitem', { name: '上传附件' }).waitFor()
    assert.equal(await more.getByRole('menuitem').count(), 12)
    await reader.keyboard.press('Escape')
  }
  await reader.setViewportSize({ width: 900, height: 740 })
  await outline.getByRole('button', { name: '关闭', exact: true }).click()
  await formatBar.getByRole('button', { name: '链接与引用' }).waitFor()
  await reader.setViewportSize(viewport)
  await reader.evaluate(() => window.scrollTo(0, 0))
  const paragraph = reader.locator('.tiptap p').filter({ hasText: /^操作说明$/ }).first()
  await paragraph.evaluate(node => {
    node.closest('.tiptap').focus()
    const range = document.createRange()
    range.selectNodeContents(node)
    getSelection().removeAllRanges()
    getSelection().addRange(range)
  })
  const selectionBar = reader.getByRole('toolbar', { name: '选区操作' })
  await selectionBar.getByRole('button', { name: '添加评论' }).waitFor()
  assert.deepEqual(await selectionBar.getByRole('button').allTextContents(), ['添加评论'])
  await formatBar.getByRole('button', { name: '斜体' }).click()
  await reader.locator('.tiptap p em').filter({ hasText: /^操作说明$/ }).first().waitFor()
  await reader.evaluate(() => window.scrollTo(0, 650))
  await reader.waitForFunction(() => {
    const header = document.querySelector('.topbar').getBoundingClientRect()
    const format = document.querySelector('.pinned-format-bar').getBoundingClientRect()
    return scrollY > 500 && header.top === 0 && format.top >= header.bottom && format.top <= header.bottom + 10
  })
  await formatBar.getByRole('button', { name: '加粗' }).click()
  assert.equal(await formatBar.getByRole('button', { name: '加粗' }).getAttribute('aria-pressed'), 'true')
  await reader.evaluate(() => window.scrollTo(0, 0))
  await reader.waitForFunction(() => getComputedStyle(document.querySelector('.page-tools')).boxShadow === 'none')
  const stored = await (await account.get('/api/pages/' + page.id)).json()
  assert.ok(!stored.html.includes('示例站点指南'))
  await reader.getByRole('button', { name: '分享', exact: true }).click()
  const settings = reader.getByRole('dialog', { name: '页面分享' })
  await settings.getByRole('radio', { name: '包含子页面' }).check()
  await settings.getByRole('switch', { name: '自动加入新增子页面' }).check()
  await settings.getByRole('button', { name: '创建分享链接' }).click()
  const publicURL = await settings.getByRole('link', { name: '打开公开页' }).getAttribute('href')
  const chapter = await (await account.post('/api/pages', { data: { space: 1, parent: page.id, title: '新章' } })).json()
  await settings.getByRole('button', { name: '关闭', exact: true }).click()
  await reader.getByRole('button', { name: '分享', exact: true }).click()
  await settings.getByRole('listitem').filter({ hasText: '新章' }).getByText('已分享', { exact: true }).waitFor()
  assert.ok(await settings.getByRole('switch', { name: '自动加入新增子页面' }).isChecked())
  const guest = await browser.newPage({ baseURL })
  await guest.goto(publicURL)
  await guest.getByText('分享者：设计组', { exact: true }).waitFor()
  assert.equal(await guest.locator('.share-watermark').count(), 1)
  assert.equal(await guest.locator('.website-preview-card').count(), 0)
  const directory = guest.getByRole('complementary', { name: '阅读导航' })
  const separator = directory.getByRole('separator', { name: '调整阅读导航宽度' })
  const files = directory.getByRole('navigation', { name: '文件列表' })
  const toc = directory.getByRole('navigation', { name: '本文目录' })
  const article = guest.getByRole('article')
  const rightColumnWidth = async () => (await guest.getByRole('main').boundingBox()).width - (await directory.boundingBox()).width
  const checkArticleWidth = async () => assert.ok(Math.abs((await article.boundingBox()).width - 0.9 * await rightColumnWidth()) <= 1)
  await checkArticleWidth()
  const edge = await separator.boundingBox()
  const x = edge.x + edge.width / 2
  const y = edge.y + edge.height / 2
  const chosenWidth = (await directory.boundingBox()).width + 100
  await guest.mouse.move(x, y)
  await guest.mouse.down()
  await guest.mouse.move(x + 100, y, { steps: 5 })
  await guest.mouse.up()
  assert.equal((await directory.boundingBox()).width, chosenWidth)
  await checkArticleWidth()
  const fileToggle = files.getByRole('button', { name: '文件列表' })
  const outlineHeight = (await toc.boundingBox()).height
  await fileToggle.click()
  assert.equal(await files.getByRole('link', { name: '新章' }).isVisible(), false)
  assert.ok((await toc.boundingBox()).height > outlineHeight)
  await toc.getByRole('button', { name: '进阶操作' }).click()
  assert.ok(Math.abs((await article.getByRole('heading', { name: '进阶操作' }).boundingBox()).y - 16) < 2)
  await toc.locator('[aria-current=location]').filter({ hasText: '进阶操作' }).waitFor()
  await guest.evaluate(() => window.scrollTo(0, 0))
  await toc.locator('[aria-current=location]').filter({ hasText: '文档说明' }).waitFor()
  await fileToggle.click()
  await files.getByRole('link', { name: '新章' }).click()
  assert.ok(guest.url().endsWith('/' + chapter.id))
  await guest.reload()
  await guest.getByRole('heading', { name: '新章', exact: true }).waitFor()
  assert.equal(await toc.count(), 0)
  assert.equal(await files.locator('a[aria-current=page]').textContent(), '新章')
  assert.equal((await directory.boundingBox()).width, chosenWidth)
  await checkArticleWidth()
  await guest.setViewportSize({ width: 640, height: 760 })
  assert.equal(await separator.isVisible(), false)
  const stackedWidth = (await guest.getByRole('main').boundingBox()).width
  assert.equal(await directory.isVisible(), false)
  assert.ok(Math.abs((await article.boundingBox()).width - 0.9 * stackedWidth) <= 1)
  await guest.getByRole('link', { name: '返回上级页面' }).click()
  await guest.getByRole('heading', { name: '对外手册' }).waitFor()
  const navigation = guest.getByRole('button', { name: '阅读导航' })
  const drawer = guest.getByRole('dialog', { name: '阅读导航' })
  await navigation.click()
  await drawer.getByRole('tab', { name: '文件', exact: true }).press('ArrowRight')
  await drawer.getByRole('tabpanel', { name: '本文目录' }).getByRole('button', { name: '进阶操作' }).click()
  await drawer.waitFor({ state: 'hidden' })
  assert.ok(Math.abs((await article.getByRole('heading', { name: '进阶操作' }).boundingBox()).y - 60) < 2)
  await navigation.click()
  await drawer.getByRole('tabpanel', { name: '文件' }).getByRole('link', { name: '新章' }).click()
  await guest.getByRole('heading', { name: '新章', exact: true }).waitFor()
  await drawer.waitFor({ state: 'hidden' })
  await reader.goto('/?space=1')
  await reader.getByRole('button', { name: '站外分享', exact: true }).click()
  const overview = reader.getByRole('dialog', { name: '站外分享' })
  await overview.getByRole('button', { name: '取消分享' }).click()
  await reader.getByRole('button', { name: '确认取消分享' }).click()
  await overview.getByText('暂无站外分享').waitFor()
  const revoked = await guest.goto(publicURL)
  assert.equal(revoked.status(), 404)
  assert.equal(revoked.headers()['x-robots-tag'], 'noindex')
  await guest.getByRole('heading', { name: '分享链接不可用' }).waitFor()
  await guest.getByText('请联系分享人，重新获取可用的链接。').waitFor()
  assert.doesNotMatch(await guest.locator('body').innerText(), /对外手册|分享者：/)
})

test('Office attachments render inside an isolated viewer and archives download without lsar', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-office-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'])
  const listen = `127.0.0.1:${await port()}`
  const baseURL = `http://${listen}/docs/`
  const child = spawn(binary, ['-listen', listen, '-data', dir, '-base-path', '/docs'], { cwd: dir, env: { ...process.env, PATH: dir } })
  t.after(() => child.exitCode !== null || child.signalCode !== null ? undefined : new Promise(resolve => {
    child.once('exit', resolve)
    child.kill()
  }))
  await until(async () => (await fetch(baseURL + 'api/session')).ok, 'server did not start')
  const browser = await launchBrowser()
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL })
  page.setDefaultTimeout(8000)
  const req = page.request
  const json = async pending => {
    const res = await pending
    assert.ok(res.ok(), await res.text())
    return res.json()
  }
  await json(req.post('api/setup', { data: { defaultLanguage: 'zh-CN', email: 'office@example.test', name: '作者', password: 'preview password' } }))
  const space = await json(req.post('api/spaces', { data: { name: '预览测试空间' } }))
  const doc = await json(req.post('api/pages', { data: { space: space.id, title: 'Office 预览' } }))
  const links = []
  for (const name of ['sample.docx', 'sample.xls', 'sample.xlsx', 'sample.pptx', 'structure.7z', 'structure5.rar']) {
    const files = name.startsWith('sample') ? './fixtures/office/' : '../internal/knovia/testdata/archive/'
    const buffer = await readFile(new URL(files + name, import.meta.url))
    const file = await json(req.post(`api/pages/${doc.id}/files`, { multipart: { file: { name, mimeType: 'application/octet-stream', buffer } } }))
    const download = await req.get(`files/${file.id}?preview=1`)
    assert.match(download.headers()['content-disposition'], /^attachment;/)
    assert.deepEqual(await download.body(), buffer)
    links.push(`<a href="${file.url}">${name}</a>`)
  }
  await json(req.put(`api/pages/${doc.id}`, { data: { ...doc, html: `<p>${links.join(' ')}</p>` } }))
  const requests = []
  page.on('request', request => requests.push(new URL(request.url()).pathname))
  await page.goto(`?page=${doc.id}`)
  const modal = page.getByRole('dialog', { name: '附件预览' })
  for (const [ext, text] of [['docx', '文档预览样本'], ['xls', '年度汇总'], ['xlsx', '季度明细'], ['pptx', '演示文稿样本']]) {
    await page.getByRole('link', { name: 'sample.' + ext, exact: true }).click()
    const frame = modal.frameLocator('iframe')
    await frame.getByText(text, { exact: true }).filter({ visible: true }).first().waitFor()
    if (ext === 'docx') await frame.locator('#document img[src]').first().evaluate(img => img.decode())
    if (ext === 'xlsx' || ext === 'xls') {
      await frame.getByText(ext === 'xlsx' ? '全年' : '明细', { exact: true }).filter({ visible: true }).first().click()
    }
    if (ext === 'pptx') await frame.getByText('第二张幻灯片', { exact: true }).first().waitFor()
    assert.equal(await frame.locator('body').evaluate(() => window.origin), 'null')
    await modal.getByRole('link', { name: '下载原文件' }).waitFor()
    await modal.getByRole('button', { name: '关闭' }).click()
  }
  for (const name of ['structure.7z', 'structure5.rar']) {
    const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('link', { name, exact: true }).click()])
    assert.equal(download.suggestedFilename(), name)
  }
  await page.getByRole('button', { name: '附件', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '附件', exact: true })
  await drawer.getByRole('link', { name: 'structure5.rar', exact: true }).waitFor()
  await drawer.getByRole('button', { name: 'sample.docx', exact: true }).click()
  const inline = drawer.getByRole('region', { name: '附件预览' })
  const documentFrame = inline.frameLocator('iframe')
  await documentFrame.getByText('文档预览样本', { exact: true }).first().waitFor()
  assert.equal(await documentFrame.locator('body').evaluate(() => window.origin), 'null')
  assert.ok((await inline.locator('iframe').boundingBox()).height <= 340)
  await inline.getByRole('button', { name: '收起预览' }).click()
  assert.equal(await modal.count(), 0)
  assert.ok(requests.every(path => !path.endsWith('/archive')))
})
