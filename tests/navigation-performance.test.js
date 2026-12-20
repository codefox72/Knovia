import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

async function workspace(t) {
  const { context, request, create } = await testWorkspace(t)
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
  await t.test('focus and visibility events share pending notification and share checks', async t => {
    const { page } = await open(t)
    const counts = await page.evaluate(async () => {
      const original = window.fetch
      const calls = { notifications: 0, sharing: 0 }
      let release
      const gate = new Promise(resolve => { release = resolve })
      window.fetch = async (...args) => {
        if (args[0].endsWith('/notifications/unread')) calls.notifications++
        else if (args[0].endsWith('/share-status')) calls.sharing++
        else return original(...args)
        await gate
        // Keep this mock independent of when a browser streams a Response
        // body. Both JSON reads finish before the next animation frame.
        return { ok: true, status: 200, json: async () => ({ unread: true, shared: true }) }
      }
      window.dispatchEvent(new Event('focus'))
      document.dispatchEvent(new Event('visibilitychange'))
      window.dispatchEvent(new Event('focus'))
      release()
      await new Promise(requestAnimationFrame)
      const first = { ...calls }
      window.dispatchEvent(new Event('focus'))
      return [first, calls]
    })
    assert.deepEqual(counts, [{ notifications: 1, sharing: 1 }, { notifications: 2, sharing: 2 }])
    await page.locator('[data-notification-bell][data-unread]').waitFor()
    await page.locator('.page-share-badge').waitFor()
  })
  await t.test('unchanged directories revalidate and reuse the tree while new entries refresh it', async t => {
    const { page, link, document } = await open(t)
    const original = await link(last).elementHandle()
    // WebKit's protocol reports a revalidated network response as 200. Check
    // the actual status exposed to the application by fetch in both engines.
    await page.evaluate(() => {
      const send = window.fetch
      window.fetch = async (...args) => {
        const response = await send(...args)
        if (new URL(response.url).pathname === '/api/pages') window.treeStatus = response.status
        return response
      }
    })
    const treeResponse = () => page.waitForResponse(response => new URL(response.url()).pathname === '/api/pages')
    const same = treeResponse()
    await link(next).click()
    await document(next).waitFor()
    const reply = await same
    await page.waitForFunction(() => window.treeStatus === 304)
    assert.equal(reply.headers().etag, (await reply.request().allHeaders())['if-none-match'])
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
    assert.ok(await original.evaluate(node => node.isConnected))
    const added = await add('新加入目录')
    const changed = treeResponse()
    await link(last).click()
    assert.equal((await changed).status(), 200)
    await link(added).waitFor()
  })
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
  await t.test('a failed forward while saving keeps the previous and next history entries', async t => {
    const { page, current, link, document } = await open(t)
    await link(next).click()
    await document(next).waitFor()
    await link(last).click()
    await document(last).waitFor()
    await page.goBack()
    await document(next).waitFor()
    await page.locator('.mode-switch').click()
    const editor = page.locator('.tiptap[contenteditable=true]')
    await editor.waitFor()
    const before = await page.evaluate(() => [location.href, history.length, history.state])
    await page.route('**' + next.path, route => route.request().method() === 'PUT'
      ? route.fulfill({ status: 503, json: { error: '稍后保存' } }) : route.continue())
    await editor.fill('本地未保存')
    await page.goForward()
    await page.waitForURL(before[0])
    assert.deepEqual(await page.evaluate(() => [location.href, history.length, history.state]), before)
    assert.match(await editor.innerText(), /本地未保存/)
    await page.unrouteAll()
    await page.goBack()
    await document(current).waitFor()
    await page.goForward()
    await document(next).waitFor()
    await page.goForward()
    await document(last).waitFor()
  })
  await t.test('history traversal shields the old editor until the target is authorized', async t => {
    const { page, current, link, document } = await open(t)
    const release = gate(t)
    await link(next).click()
    await document(next).waitFor()
    await page.route('**' + current.path, async route => { await release.promise; await route.continue() })
    const loading = page.waitForRequest('**' + current.path)
    await page.goBack()
    await loading
    assert.ok(await document(next).evaluate(doc => doc.closest('[inert]') !== null))
    await page.keyboard.press('Control+k')
    await page.evaluate(() => new Promise(requestAnimationFrame))
    assert.equal(await page.locator('dialog[open]').count(), 0)
    release.resolve()
    await document(current).waitFor()
    assert.equal(await document(current).evaluate(doc => doc.closest('[inert]')), null)
  })
  await t.test('the menu can recover from a transient favorites error', async t => {
    const { page } = await open(t)
    await page.route('**/api/favorites?*', route => route.fulfill({ status: 503, json: { error: '收藏暂时不可用' } }), { times: 1 })
    await page.reload()
    await page.getByText('收藏暂时不可用').waitFor()
    await page.locator('.desktop-document-more').click()
    await page.getByRole('menuitem', { name: '收藏页面', exact: true }).waitFor({ timeout: 2000 })
  })
  await t.test('an open menu waits for the requested favorites and shows the correct action', async t => {
    const { page, current } = await open(t)
    assert.ok((await request.post(current.path + '/favorite')).ok())
    const release = gate(t)
    await page.route('**/api/favorites?*', async route => { await release.promise; await route.continue() })
    await page.reload()
    await page.locator('.desktop-document-more').click()
    assert.equal(await page.getByRole('menuitem', { name: '收藏页面', exact: true }).count(), 0)
    release.resolve()
    await page.getByRole('menuitem', { name: '取消收藏', exact: true }).waitFor()
  })
  await t.test('a late tree result preserves pending navigation feedback', async t => {
    const { page, link, document } = await open(t)
    const tree = gate(t), target = gate(t)
    await add('在刷新时增加的页面')
    await page.route('**/api/pages?*', async route => { await tree.promise; await route.continue() })
    await page.route('**' + last.path, async route => { await target.promise; await route.continue() })
    await link(next).click()
    await document(next).waitFor()
    await link(last).click()
    await page.locator('.tree-row [role=status]').waitFor()
    tree.resolve()
    await page.locator('.tree-link[title="在刷新时增加的页面"]').waitFor()
    assert.ok(await link(last).evaluate(el => el.classList.contains('active') && !!el.parentElement.querySelector('[role=status]')))
    target.resolve()
    await document(last).waitFor()
  })
})

test('switching mode temporarily disables the obsolete source editor and releases it on failure', async t => {
  const { context, create } = await testWorkspace(t)
  const current = await create('/api/pages', { title: '切换期间的源码', space: 1 })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?page=' + current.id)
  const mode = page.locator('.mode-switch')
  const source = page.locator('.source-toggle')
  await source.waitFor()
  for (const fail of [true, false]) {
    const block = Promise.withResolvers()
    const started = Promise.withResolvers()
    await page.route('**/api/spaces', async route => {
      started.resolve()
      await block.promise
      if (fail) await route.fulfill({ status: 503, json: { error: '稍后重试' } })
      else await route.continue()
    }, { times: 1 })
    try {
      await mode.click()
      await started.promise
      assert.equal(await source.isDisabled(), true)
      assert.equal(await page.locator('.desktop-document-more').isDisabled(), true)
      assert.equal(await page.locator('.mobile-document-more').isDisabled(), true)
      assert.equal(await mode.isDisabled(), true)
    } finally {
      block.resolve()
    }
    await page.locator('.mode-switch:enabled').waitFor()
    assert.equal(await source.isEnabled(), true)
    assert.equal(await page.locator('.desktop-document-more').isEnabled(), true)
    assert.equal(await page.locator('.mobile-document-more').isEnabled(), true)
    assert.equal(await mode.getAttribute('aria-checked'), String(!fail))
  }
  await source.click()
  await page.locator('.source-text[contenteditable="plaintext-only"]').waitFor()
})

test('discarding unsaved source does not disable the source button after a failed mode change', async t => {
  const { context, create } = await testWorkspace(t)
  const current = await create('/api/pages', { title: '重新打开源码', space: 1 })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?page=' + current.id)
  const mode = page.locator('.mode-switch')
  await mode.click()
  await page.locator('.mode-switch[aria-checked=true]').waitFor()
  const source = page.locator('.source-toggle')
  await source.click()
  const editor = page.locator('.source-text[contenteditable="plaintext-only"]')
  await editor.waitFor()
  await page.route('**/api/pages/' + current.id, route => route.request().method() === 'PUT'
    ? route.fulfill({ status: 503, json: { error: '稍后重试' } }) : route.continue())
  await page.route('**/api/spaces', route => route.fulfill({ status: 503, json: { error: '稍后重试' } }))
  await editor.fill('明确放弃本次修改')
  let discarded = false
  page.once('dialog', async prompt => {
    discarded = true
    await prompt.accept()
  })
  await mode.click()
  await page.locator('.mode-switch:enabled').waitFor()
  assert.ok(discarded)
  assert.equal(await source.isEnabled(), true)
  await source.click()
  await editor.waitFor()
  assert.doesNotMatch(await editor.innerText(), /明确放弃本次修改/)
})

test('a remote replacement freezes the obsolete editor after discard and a failed mode switch', async t => {
  const { context, create, request } = await testWorkspace(t)
  const current = await create('/api/pages', { title: '远端替换', space: 1 })
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  await page.goto('/?page=' + current.id)
  const mode = page.locator('.mode-switch')
  await mode.click()
  await page.locator('.mode-switch[aria-checked=true]').waitFor()
  await page.locator('.source-toggle').click()
  const editor = page.locator('.source-text')
  await editor.waitFor()
  await page.route('**/api/pages/' + current.id, route => route.request().method() === 'PUT'
    ? route.fulfill({ status: 503, json: { error: '稍后重试' } }) : route.continue())
  await editor.fill('放弃源码')
  const saved = await request.put('/api/pages/' + current.id, { data: {
    revision: current.revision, epoch: current.epoch, title: current.title,
    html: '<p>已恢复的内容</p>', body: '已恢复的内容', source: true,
  } })
  assert.ok(saved.ok(), await saved.text())
  await page.locator('.source-text[aria-readonly="true"]').waitFor()
  assert.equal(await page.getByRole('button', { name: '重新加载', exact: true }).count(), 1)
  await page.route('**/api/spaces', route => route.fulfill({ status: 503, json: { error: '稍后重试' } }), { times: 1 })
  page.once('dialog', prompt => prompt.accept())
  await mode.click()
  await page.locator('.mode-switch:enabled').waitFor()
  assert.equal(await page.locator('.tiptap').evaluate(node => node.isContentEditable), false)
  assert.equal(await page.getByLabel('页面标题', { exact: true }).isEditable(), false)
  await page.getByRole('button', { name: '重新加载', exact: true }).click()
  await page.locator('.tiptap[contenteditable=true]').getByText('已恢复的内容').waitFor()
})
