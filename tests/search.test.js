import { chineseInterface } from './language.js'
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer as createListener } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'
import { createServer } from 'vite'
import { chooseOption } from './select-controls.js'
import { testWorkspace } from './test-workspace.js'
import { memberInviter } from './smtp-inbox.js'
import { inviteSpace } from './space-access.js'

test('document search shows paths and matches and opens the keyboard-selected result', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-search-vite-'))
  const server = await createServer({ plugins: [chineseInterface], configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => {
    await server.close()
    await rm(cacheDir, { recursive: true, force: true })
  })
  await server.listen()
  const base = `http://127.0.0.1:${server.httpServer.address().port}`
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: base, viewport: { width: 390, height: 740 } })
  page.setDefaultTimeout(5000)

  const updated = 1796806800
  const first = { id: 2, space: 1, parent: 1, updated, title: '发布 [指南]', body: '正文 '.repeat(28) + '包含 [指南] 和 <img src=x> 示例。' }
  const second = { id: 3, space: 2, parent: 0, updated, title: '发布清单', body: '补充 [指南] 的验收列表。', tags: '发布' }
  const spaces = [{ id: 1, name: '工程文档', writable: true }, { id: 2, name: '项目归档', writable: true }]
  let releaseEarlier
  const earlier = new Promise(resolve => { releaseEarlier = resolve })
  let finishEarlier
  const earlierFinished = new Promise(resolve => { finishEarlier = resolve })
  t.after(releaseEarlier)
  const requests = []
  await page.route('**/api/**', async route => {
    const { pathname, searchParams } = new URL(route.request().url())
    let json
    if (pathname === '/api/session') json = { ready: true, user: { id: 1, name: '作者', admin: true } }
    else if (pathname === '/api/spaces') json = spaces
    else if (pathname === '/api/pages') json = searchParams.get('space') === '1' ? [{ id: 1, title: '操作手册', space: 1, updated }, first] : [second]
    else if (pathname === '/api/pages/3') json = { ...second, html: '<p>已打开页面</p>', revision: 0 }
    else if (pathname === '/api/search') {
      const q = searchParams.get('q')
      requests.push(Object.fromEntries(searchParams))
      if (q === '过期请求') {
        await earlier
        return route.fulfill({ json: [{ ...first, title: '过期页面' }] }).catch(() => {}).finally(finishEarlier)
      }
      json = q === '[指南]' ? (searchParams.get('space') === '0' ? [first, second] : [first]) : []
    } else json = []
    return route.fulfill({ json })
  })

  await page.goto('/')
  await page.getByRole('heading', { name: '工程文档', exact: true }).waitFor()
  await page.getByRole('button', { name: '导航', exact: true }).click()
  const menu = page.getByRole('navigation', { name: 'Knovia 菜单', exact: true })
  await menu.getByRole('button', { name: '搜索文档', exact: true }).click()
  const search = page.getByRole('dialog', { name: '搜索文档' })
  const term = search.getByRole('searchbox', { name: '搜索词' })
  await term.waitFor()
  await Promise.all([
    page.waitForRequest(request => new URL(request.url()).searchParams.get('q') === '过期请求'), term.fill('过期请求'),
  ])
  await term.fill('[指南]')
  const results = search.getByRole('list', { name: '文档结果' })
  const firstResult = results.getByRole('button', { name: first.title, exact: true })
  await firstResult.waitFor()
  releaseEarlier()
  await earlierFinished
  assert.match(await firstResult.innerText(), /工程文档\s*[›/]\s*操作手册/)
  assert.deepEqual(await firstResult.locator('mark').allTextContents(), ['[指南]', '[指南]'])
  assert.equal(await firstResult.locator('img').count(), 0)
  assert.equal(await results.getByRole('button', { name: '过期页面' }).count(), 0)

  const scope = search.getByRole('combobox', { name: '空间', exact: true })
  await scope.press('ArrowDown')
  const options = search.getByRole('listbox', { name: '空间', exact: true })
  await options.getByRole('option', { name: '全部空间', exact: true }).waitFor()
  await scope.press('Escape')
  await options.waitFor({ state: 'detached' })
  await search.waitFor()
  await scope.press('ArrowDown')
  await scope.press('Home')
  await scope.press('Enter')
  assert.equal(await scope.textContent(), '全部空间')
  await search.getByRole('textbox', { name: '标签', exact: true }).fill('发布')
  const secondResult = results.getByRole('button', { name: second.title, exact: true })
  await secondResult.waitFor()
  assert.deepEqual(requests.at(-1), { paged: '1', q: '[指南]', space: '0', tag: '发布' })
  assert.match(await secondResult.innerText(), /项目归档/)
  const bounds = await search.boundingBox()
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 390)
  await term.press('ArrowDown')
  assert.ok(await firstResult.evaluate(node => node === document.activeElement))
  await page.keyboard.press('ArrowDown')
  assert.ok(await secondResult.evaluate(node => node === document.activeElement))
  await page.keyboard.press('Enter')
  await page.waitForURL(url => url.searchParams.get('page') === '3')
  await search.waitFor({ state: 'hidden' })
  const title = page.getByRole('textbox', { name: '页面标题', exact: true })
  await title.waitFor()
  assert.equal(await title.inputValue(), second.title)
  await page.keyboard.press('Control+k')
  await search.waitFor()
  await term.fill('清空前的搜索')
  await search.getByRole('button', { name: '清空搜索词' }).click()
  assert.equal(await term.inputValue(), '')
  await term.fill('退出前的搜索')
  await page.keyboard.press('Escape')
  await search.waitFor({ state: 'hidden' })
})

test('aliases lead to a prefixed attachment preview, download and containing page', { timeout: 60000 }, async t => {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-search-aliases-'))
  const binary = join(dir, 'knovia')
  let child
  let server
  let browser
  t.after(async () => {
    await browser?.close()
    await server?.close()
    if (child && child.exitCode === null && child.signalCode === null) {
      await new Promise(resolve => {
        child.once('exit', resolve)
        child.kill()
      })
    }
    await rm(dir, { recursive: true, force: true })
  })
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listener = createListener()
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve))
  const address = `127.0.0.1:${listener.address().port}`
  await new Promise(resolve => listener.close(resolve))
  const backend = `http://${address}`
  child = spawn(binary, ['-listen', address, '-data', dir])
  for (let tries = 0; tries < 50; tries++) {
    if (await fetch(`${backend}/api/session`).then(response => response.ok).catch(() => false)) break
    await delay(100)
  }
  server = await createServer({
    plugins: [chineseInterface, { name: 'search-prefix', transformIndexHtml: html => html.replace('<base href="/">', '<base href="/kb/">') }],
    configFile: false, cacheDir: join(dir, 'vite'), logLevel: 'error',
    server: { host: '127.0.0.1', port: 0, proxy: {
      '/api': backend, '/kb/': { target: backend, ws: true, rewrite: path => path.slice(3) },
    } },
  })
  await server.listen()
  browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  const tab = await browser.newPage({ baseURL: `http://127.0.0.1:${server.httpServer.address().port}` })
  tab.setDefaultTimeout(8000)
  const request = tab.request
  async function created(pending) {
    const response = await pending
    assert.equal(response.status(), 201, await response.text())
    return response.json()
  }
  await created(request.post('/api/setup', { data: { defaultLanguage: 'zh-CN', name: '管理员', email: 'admin@example.test', password: 'initial-password' } }))
  const parent = await created(request.post('/api/pages', { data: { space: 1, title: '运营' } }))
  const current = await created(request.post('/api/pages', { data: { space: 1, parent: parent.id, title: '值班手册' } }))
  const path = `/api/pages/${current.id}`
  const file = await created(request.post(`${path}/files`, { multipart: {
    file: { name: '轮班日历.txt', mimeType: 'text/plain', buffer: Buffer.from('calendar') },
  } }))
  await tab.goto(`/?page=${current.id}`)
  await tab.getByRole('button', { name: '页面详情', exact: true }).click()
  const details = tab.getByRole('dialog', { name: '页面详情', exact: true })
  await details.getByRole('button', { name: '管理别名', exact: true }).click()
  const aliases = tab.getByRole('dialog', { name: '搜索别名', exact: true })
  const entry = aliases.getByRole('textbox', { name: '搜索别名', exact: true })
  await entry.fill('交接 指南\n交接　指南')
  await aliases.getByRole('button', { name: '保存别名', exact: true }).click()
  await aliases.getByText('已保存', { exact: true }).waitFor()
  assert.equal(await entry.inputValue(), '交接 指南')
  const target = aliases.getByRole('combobox', { name: '别名对象', exact: true })
  await chooseOption(target, file.id)
  await entry.fill('夜班 计划')
  await aliases.getByRole('button', { name: '保存别名', exact: true }).click()
  await aliases.getByText('已保存', { exact: true }).waitFor()
  await aliases.getByRole('button', { name: '关闭', exact: true }).click()
  await details.getByRole('button', { name: '关闭', exact: true }).click()
  await tab.locator(`.tree-link[data-page="${parent.id}"]`).click()
  await tab.waitForURL(url => url.searchParams.get('page') === String(parent.id))
  await tab.keyboard.press('Control+k')
  const search = tab.getByRole('dialog', { name: '搜索文档' })
  const term = search.getByRole('searchbox', { name: '搜索词' })
  await term.fill('"交接 指南"')
  const pageHit = search.getByRole('button', { name: current.title, exact: true })
  await pageHit.waitFor()
  assert.deepEqual(await pageHit.locator('mark').allTextContents(), ['交接 指南'])
  await term.fill('轮班 "夜班 计划"')
  const attachmentHit = search.getByRole('button', { name: file.name, exact: true })
  await attachmentHit.waitFor()
  assert.match(await attachmentHit.innerText(), /运营 › 值班手册/)
  assert.match(await attachmentHit.innerText(), /附件别名 · 夜班 计划/)
  assert.deepEqual(await attachmentHit.locator('mark').allTextContents(), ['轮班', '夜班 计划'])
  const preview = search.getByRole('region', { name: '附件预览' })
  await term.press('Enter')
  await tab.waitForURL(url => url.pathname === '/kb/' && url.searchParams.get('page') === String(current.id))
  await tab.getByRole('button', { name: '返回搜索结果' }).click()
  await attachmentHit.waitFor()
  assert.ok(await term.evaluate(node => node === document.activeElement))
  // Access can disappear between the metadata check and the body read.
  await tab.route('**/files/' + file.id + '?preview=1', route => route.fulfill({ status: 404 }), { times: 1 })
  await tab.route('**/api/search?*', route => route.fulfill({ json: [] }), { times: 1 })
  await attachmentHit.press('ArrowRight')
  await search.getByText('没有找到匹配的文档').waitFor({ timeout: 3000 })
  assert.equal(await attachmentHit.count(), 0)
  assert.equal(await preview.count(), 0)
  assert.equal(await term.inputValue(), '轮班 "夜班 计划"')
  await term.press('Enter')
  await attachmentHit.waitFor()
  await attachmentHit.press('ArrowRight')
  assert.equal(await preview.locator('pre').textContent(), 'calendar')
  await preview.getByRole('button', { name: '收起预览' }).click()
  assert.ok(await attachmentHit.evaluate(node => node === document.activeElement))
  await tab.keyboard.press('ArrowUp')
  assert.ok(await term.evaluate(node => node === document.activeElement))
  await tab.keyboard.press('ArrowDown')
  // WebKit on macOS uses Option+Tab to include buttons in the focus order.
  await tab.keyboard.press(process.platform === 'darwin' && process.env.KNOVIA_BROWSER === 'webkit' ? 'Alt+Tab' : 'Tab')
  assert.ok(await search.getByRole('button', { name: '附件预览', exact: true }).evaluate(node => node === document.activeElement))
  await tab.keyboard.press('Enter')
  assert.equal(await preview.locator('pre').textContent(), 'calendar')
  const save = preview.getByRole('link', { name: /下载/ })
  assert.equal(await save.getAttribute('href'), `/kb/files/${file.id}?download=1`)
  const downloaded = tab.waitForEvent('download')
  await save.click()
  assert.equal((await downloaded).suggestedFilename(), file.name)
  await preview.getByRole('button', { name: '打开所属页面' }).click()
  await search.waitFor({ state: 'hidden' })
  await tab.waitForURL(url => url.pathname === '/kb/' && url.searchParams.get('page') === String(current.id))
})

test('attachment results load on demand and restore the search after preview and revocation', { timeout: 60000 }, async t => {
  const { browser, request, baseURL, create } = await testWorkspace(t)
  const inviter = await memberInviter(t, request, baseURL)
  const account = { name: '读者', email: 'reader@example.test', password: 'reader password' }
  const { users } = await inviter.add(account)
  const page = await browser.newPage({ baseURL, viewport: { width: 320, height: 650 } })
  page.setDefaultTimeout(5000)
  assert.equal((await page.request.post('/api/login', { data: account })).status(), 200)
  await inviteSpace(request, page.request, 1, users.find(user => user.email === account.email).id)
  const owner = await create('/api/pages', { space: 1, title: '交付清单' })
  const path = '/api/pages/' + owner.id
  assert.equal((await request.patch(path, { data: { tags: '交付' } })).status(), 200)
  const references = []
  for (let i = 1; i <= 22; i++) {
    const result = await request.post(path + '/files', { multipart: { file: {
      name: `备份${i}.7z`, mimeType: 'application/x-7z-compressed', buffer: Buffer.from([0, i]),
    } } })
    assert.equal(result.status(), 201)
    references.push(`<a href="${(await result.json()).url}">文件</a>`)
  }
  const current = await (await request.get(path)).json()
  assert.ok((await request.put(path, { data: { ...current, html: '<p>' + references.join(' ') + '</p>' } })).ok())
  await page.goto('/?space=1')
  await page.getByRole('button', { name: '导航', exact: true }).waitFor()
  const loads = []
  page.on('request', request => {
    if (request.url().includes('/files/')) loads.push(new URL(request.url()).pathname)
  })
  await page.keyboard.press('Control+k')
  const search = page.getByRole('dialog', { name: '搜索文档' })
  const term = search.getByRole('searchbox', { name: '搜索词' })
  const tag = search.getByRole('textbox', { name: '标签', exact: true })
  await tag.fill('交付')
  await term.fill('备份')
  const last = search.getByRole('button', { name: /备份\d+\.7z/ }).nth(21)
  await last.waitFor()
  assert.deepEqual(loads, [])
  await term.press('ArrowUp')
  const viewport = search.locator('.document-search-viewport')
  const scroll = () => viewport.evaluate(node => node.scrollTop)
  const before = await scroll()
  assert.ok(before > 0)
  await page.keyboard.press('ArrowRight')
  const preview = search.getByRole('region', { name: '附件预览' })
  await preview.getByText(/无法预览/).waitFor()
  assert.match(await preview.innerText(), /7Z · 2 B/)
  const link = preview.getByRole('link', { name: /下载/ })
  const href = await link.getAttribute('href')
  assert.match(href, /^\/files\/[0-9a-f]{64}\?download=1$/)
  assert.deepEqual(loads, ['/api/files/metadata'])
  assert.ok(await viewport.evaluate(node => node.scrollWidth <= node.clientWidth))
  await link.focus()
  await page.keyboard.press('Escape')
  await preview.waitFor({ state: 'hidden' })
  assert.equal(await scroll(), before)
  assert.ok(await last.evaluate(node => node === document.activeElement))
  assert.equal(await term.inputValue(), '备份')
  assert.equal(await tag.inputValue(), '交付')

  const tall = await page.addStyleTag({ content: '.inline-attachment-preview { min-height: 420px }' })
  const matches = search.getByRole('button', { name: /备份\d+\.7z/ })
  await matches.nth(6).focus()
  await page.keyboard.press('ArrowRight')
  await preview.getByText(/无法预览/).waitFor()
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('ArrowRight')
  await matches.nth(7).filter({ visible: true }).waitFor()
  await preview.getByText(/无法预览/).waitFor()
  await page.keyboard.press('Escape')
  assert.ok(await matches.nth(7).evaluate(el => {
    const rect = el.getBoundingClientRect()
    const box = el.closest('.document-search-viewport').getBoundingClientRect()
    return document.activeElement === el && rect.top >= box.top - 1 && rect.bottom <= box.bottom + 1
  }))
  await tall.evaluate(el => el.remove())
  loads.length = 0
  await last.focus()
  assert.equal((await request.put(path + '/permissions', { data: { restricted: true, defaultRole: 'none' } })).status(), 200)
  assert.equal((await page.request.get(href)).status(), 404)
  await page.keyboard.press('ArrowRight')
  await search.getByText('没有找到匹配的文档').waitFor()
  assert.equal(await search.getByRole('button', { name: /备份\d+\.7z/ }).count(), 0)
  assert.equal(await term.inputValue(), '备份')
  assert.equal(await tag.inputValue(), '交付')
  assert.equal(await link.count(), 0)
  assert.deepEqual(loads, ['/api/files/metadata'])
  await page.keyboard.press('Escape')
  await search.waitFor({ state: 'hidden' })
})
