import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'

async function workspace(t) {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-nav-'))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listener = createServer()
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve))
  const address = '127.0.0.1:' + listener.address().port
  await new Promise(resolve => listener.close(resolve))
  const baseURL = 'http://' + address
  const server = spawn(binary, ['-listen', address, '-data', dir])
  t.after(async () => {
    if (server.exitCode === null && server.signalCode === null) {
      await new Promise(resolve => { server.once('exit', resolve); server.kill() })
    }
    await rm(dir, { recursive: true, force: true })
  })
  for (let attempt = 0; attempt < 50; attempt++) {
    if (await fetch(baseURL + '/api/session').then(res => res.ok).catch(() => false)) break
    await delay(100)
  }
  const browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const context = await browser.newContext({ baseURL })
  const request = context.request
  const create = async (path, data) => {
    const response = await request.post(path, { data })
    assert.equal(response.status(), 201, await response.text())
    return response.json()
  }
  await create('/api/setup', { defaultLanguage: 'zh-CN', name: '作者', email: 'author@example.test', password: 'navigation test password' })
  const add = async (title, space = 1) => {
    const { id } = await create('/api/pages', { space, title })
    return { id, title, path: '/api/pages/' + id }
  }
  const next = await add('下一章')
  const last = await add('末章')
  async function open(t, edit = false) {
    const current = await add(t.name)
    const page = await context.newPage()
    t.after(() => page.close())
    page.setDefaultTimeout(5000)
    const tree = page.locator('.page-tree')
    const link = target => tree.getByRole('button', { name: target.title, exact: true })
    const document = target => page.locator(`.document[data-page="${target.id}"]`)
    const reads = []
    page.on('request', request => {
      if (request.method() === 'GET') reads.push(new URL(request.url()).pathname)
    })
    const checked = page.waitForResponse(res => res.url().endsWith(current.path) && reads.filter(p => p === current.path).length === 2)
    await page.goto('/?page=' + current.id)
    await (await checked).finished()
    if (edit) {
      await page.getByRole('switch', { name: '编辑模式' }).click()
      await page.locator('.tiptap[contenteditable=true]').waitFor()
    }
    await link(next).waitFor()
    reads.length = 0
    return { page, current, reads, link, document }
  }
  return { request, create, add, next, last, open }
}

function gate(t) {
  const { promise, resolve } = Promise.withResolvers()
  t.after(() => resolve())
  return { promise, resolve }
}

test('workspace navigation', { timeout: 90000 }, async t => {
  const { request, create, add, next, last, open } = await workspace(t)
  await t.test('clean navigation checks the destination and keeps its live sync without reading the old page', async t => {
    const { page, current, reads, link, document } = await open(t)
    const checked = page.waitForResponse(res => res.url().endsWith(next.path) && reads.filter(p => p === next.path).length === 2)
    await link(next).click()
    await document(next).waitFor()
    await (await checked).finished()
    assert.deepEqual(reads.filter(p => [current.path, next.path, '/api/spaces'].includes(p)), ['/api/spaces', next.path, next.path])
  })
  await t.test('slow sidebar requests do not hold up the document and comments can be retried independently', async t => {
    const { page, link, document } = await open(t)
    const comments = next.path + '/comments'
    assert.ok((await request.post(comments, { data: { body: '稍后显示' } })).ok())
    const release = gate(t)
    const waiting = ['/api/pages', '/api/favorites', comments]
    await page.route(url => waiting.includes(url.pathname), async route => {
      await release.promise
      if (route.request().url().endsWith(comments)) return route.fulfill({ status: 503, json: { error: '评论暂时不可用' } })
      await route.continue()
    })
    const requests = waiting.map(path => page.waitForRequest(req => new URL(req.url()).pathname === path))
    await link(next).click()
    await Promise.all([...requests, document(next).locator('.tiptap').waitFor()])
    assert.equal(await page.locator('.page-title').inputValue(), next.title)
    release.resolve()
    await page.getByText(/评论暂时不可用/).waitFor()
    await page.unrouteAll()
    await page.getByRole('button', { name: '评论', exact: true }).click()
    await page.locator('.comment-thread').filter({ hasText: '稍后显示' }).waitFor()
  })
  await t.test('input during a destination read is saved, and another click shares the write without a phantom back entry', async t => {
    const { page, current, link, document } = await open(t, true)
    const read = gate(t), write = gate(t)
    await page.route('**' + next.path, async route => {
      await read.promise
      await route.continue()
    })
    const writes = []
    await page.route('**' + current.path, async route => {
      if (route.request().method() === 'PUT') {
        writes.push(route.request().postDataJSON().body)
        await write.promise
      }
      await route.continue()
    })
    const reading = page.waitForRequest('**' + next.path)
    await link(next).click()
    await reading
    assert.ok(await link(next).evaluate(node => node.classList.contains('active')))
    assert.equal(await page.locator('.page-title').inputValue(), current.title)
    await page.getByText('正在加载…', { exact: true }).waitFor()
    const saving = page.waitForRequest(req => req.method() === 'PUT' && req.url().endsWith(current.path))
    await page.locator('.tiptap').fill('途中输入')
    read.resolve()
    await saving
    await link(last).click()
    await page.locator('.tiptap').fill('途中再次输入')
    write.resolve()
    await document(last).waitFor()
    assert.deepEqual(writes, ['途中输入', '途中再次输入'])
    assert.equal((await (await request.get(current.path)).json()).body, '途中再次输入')
    await page.goBack()
    await document(current).waitFor()
    assert.match(await page.locator('.tiptap').innerText(), /途中再次输入/)
  })
  await t.test('a failed save keeps the editor and local draft available for retry', async t => {
    const { page, current, link, document } = await open(t, true)
    await page.route('**' + current.path, route => route.request().method() === 'PUT'
      ? route.fulfill({ status: 503, json: { code: 'database_busy' } }) : route.continue())
    await page.locator('.tiptap').fill('不能丢失')
    await link(next).click()
    await page.locator('.toast, .document[data-page="' + next.id + '"]').first().waitFor()
    assert.equal(await document(current).isVisible(), true)
    assert.equal(new URL(page.url()).search, '?page=' + current.id)
    assert.match(await page.locator('.tiptap').innerText(), /不能丢失/)
    const drafts = () => page.evaluate(() => Object.keys(localStorage).filter(k => k.startsWith('knovia-draft')).map(k => JSON.parse(localStorage[k]).text))
    assert.ok((await drafts()).includes('不能丢失'))
    await page.unroute('**' + current.path)
    await link(last).click()
    await document(last).waitFor()
    assert.equal((await (await request.get(current.path)).json()).body, '不能丢失')
    assert.deepEqual(await drafts(), [])
  })
  await t.test('an upload failure keeps its retry action, and leaving waits for the successful insertion', async t => {
    const { page, current, link, document } = await open(t, true)
    await page.route('**' + current.path + '/files', route => route.fulfill({ status: 503, json: { error: '暂时无法上传' } }), { times: 1 })
    await page.locator('input[type=file]').setInputFiles({ name: '记录.txt', mimeType: 'text/plain', buffer: Buffer.from('note') })
    await link(next).click()
    await page.locator('.toast').filter({ hasText: '附件未能插入' }).waitFor()
    await page.getByRole('button', { name: '重试 记录.txt' }).click()
    await link(next).click()
    await document(next).waitFor()
    assert.match((await (await request.get(current.path)).json()).html, /记录\.txt/)
  })
  await t.test('unfinished composition and a denied destination both keep source mode usable', async t => {
    const { page, current, link, document } = await open(t)
    await page.getByRole('button', { name: '源码模式' }).click()
    const source = page.getByRole('textbox', { name: 'Markdown 源码' })
    await source.waitFor()
    await source.dispatchEvent('compositionstart')
    await link(next).click()
    await page.locator('.toast, .document[data-page="' + next.id + '"]').first().waitFor()
    assert.ok(await source.isVisible())
    await source.dispatchEvent('compositionend')
    await source.fill('源码修改')
    await page.route('**' + next.path, route => route.fulfill({ status: 404, json: { error: '无权打开目标页面' } }))
    await link(next).click()
    await page.getByText('无权打开目标页面').waitFor()
    assert.ok(await source.isEditable())
    assert.equal((await (await request.get(current.path)).json()).body, '源码修改')
    await link(last).click()
    await document(last).waitFor()
  })
  await t.test('cross-space and trash navigation keep the matching tree on back and forward', async t => {
    const other = await create('/api/spaces', { name: '另一空间', defaultRole: 'view' })
    const deleted = await add('回收站页面', other.id)
    const live = await add('普通页面', other.id)
    assert.ok((await request.patch(deleted.path, { data: { deleted: true } })).ok())
    const { page, link, document } = await open(t)
    await page.locator('.sidebar-primary').getByRole('button', { name: '首页' }).click()
    await page.getByRole('button', { name: other.name, exact: true }).click()
    await link(live).click()
    await document(live).waitFor()
    assert.equal(await link(next).count(), 0)
    await page.getByRole('button', { name: '空间菜单', exact: true }).click()
    await page.getByRole('menuitem', { name: '回收站', exact: true }).click()
    await link(deleted).click()
    await document(deleted).locator('.trash-preview').waitFor()
    assert.equal(await link(live).count(), 0)
    await page.goBack()
    await page.getByRole('region', { name: '已删除页面' }).waitFor()
    await page.goBack()
    await document(live).waitFor()
    await link(live).waitFor()
    assert.equal(await link(deleted).count(), 0)
    await page.goForward()
    await link(deleted).waitFor()
  })
})
