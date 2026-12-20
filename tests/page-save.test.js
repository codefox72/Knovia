import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('negotiated page saves', { timeout: 60000 }, async t => {
  const { context, create, request } = await testWorkspace(t)
  async function open(t, { setup, legacy = false, paragraphs = 1200 } = {}) {
    const doc = await create('/api/pages', { space: 1, title: '长文' })
    const path = '/api/pages/' + doc.id
    const lines = Array.from({ length: paragraphs }, (_, i) => '第' + (i + 1) + '段 保存完整的协作状态、正文和格式。')
    const body = lines.join('\n')
    const seed = await request.put(path, { data: { title: doc.title, body, html: lines.map(line => '<p>' + line + '</p>').join('') } })
    assert.ok(seed.ok())
    const page = await context.newPage()
    t.after(() => page.close())
    page.setDefaultTimeout(8000)
    if (setup) await page.addInitScript(setup)
    if (legacy) await page.route('**/api/session', async route => {
      const response = await route.fetch()
      const session = await response.json()
      delete session.pageSaveGzip
      await route.fulfill({ response, json: session })
    })
    await page.goto('/?page=' + doc.id)
    await page.locator('.mode-switch').click()
    const editor = page.locator('article .tiptap[contenteditable=true]')
    await editor.waitFor()
    const saving = () => page.waitForResponse(res => res.request().method() === 'PUT' && new URL(res.url()).pathname === path)
    const saved = () => page.locator('.save-status').filter({ hasText: '已保存' }).waitFor()
    const insert = text => editor.evaluate(({ editor }, text) => editor.commands.insertContentAt(1, text), text)
    const draft = () => page.evaluate(id => {
      const key = Object.keys(localStorage).find(k => k.startsWith('knovia-draft:1:' + id + ':'))
      return JSON.parse(localStorage.getItem(key))
    }, doc.id)
    return { page, editor, path, body, saving, saved, insert, draft }
  }

  await t.test('long document saves omit the echo, preserve later edits and allow undo after acknowledgment', async t => {
    const { page, path, body, insert, saving, saved, draft, editor } = await open(t)
    const gates = [Promise.withResolvers(), Promise.withResolvers()]
    let count = 0
    await page.route('**' + path, async route => {
      if (route.request().method() === 'PUT') await gates[count++]?.promise
      await route.continue()
    })
    const sent = () => page.waitForRequest(req => req.method() === 'PUT' && req.url().endsWith(path))
    try {
      const first = sent()
      await insert('初次')
      const write = await first
      assert.equal(write.headers()['content-encoding'], 'gzip')
      assert.equal(write.headers()['x-knovia-workspace'], 'knovia.1.')
      assert.equal(write.headers()['content-type'], 'application/json')
      await insert('追加')
      const later = await draft()
      const second = sent()
      const response = saving()
      gates[0].resolve()
      const ack = await (await response).json()
      assert.equal(ack.submittedContent, true)
      assert.equal(ack.html ?? ack.body ?? ack.state, undefined)
      await second
      assert.deepEqual(await draft(), later)
      assert.equal(await page.locator('.save-status').textContent(), '有待保存的修改')
      const confirmed = saving()
      gates[1].resolve()
      const complete = await confirmed
      await saved()
      const sizes = await complete.request().sizes()
      assert.ok(sizes.requestBodySize < 80000 && sizes.responseBodySize < 2000, JSON.stringify(sizes))
      const remote = await (await request.get(path)).json()
      assert.equal(remote.body, '追加初次' + body)
      assert.equal(remote.state, later.state)
      assert.equal(await draft(), null)
      assert.equal(count, 2)
      const undone = saving()
      assert.ok(await editor.evaluate(({ editor }) => editor.commands.undo()))
      assert.ok((await undone).ok())
      await saved()
      const updated = await (await request.get(path)).json()
      assert.ok(updated.body === body || updated.body === '初次' + body)
      await page.reload()
      await page.locator('.mode-switch').click()
      assert.equal(await editor.evaluate(({ editor }) => editor.getText({ blockSeparator: '\n' })), updated.body)
    } finally {
      for (const gate of gates) gate.resolve()
    }
  })

  await t.test('a newer edit during compression replaces the unsent snapshot', async t => {
    const { page, body, path, insert, saved, draft } = await open(t, { paragraphs: 100, setup: () => {
      const Native = CompressionStream
      window.CompressionStream = class {
        constructor(format) {
          const compressor = new Native(format)
          this.writable = compressor.writable
          this.readable = compressor.readable.pipeThrough(new TransformStream({
            async transform(chunk, controller) {
              if (!window.releaseCompression) await new Promise(resolve => { window.releaseCompression = resolve })
              controller.enqueue(chunk)
            },
          }))
        }
      }
    } })
    let writes = 0
    page.on('request', req => {
      if (req.method() === 'PUT' && req.url().endsWith(path)) writes++
    })
    await insert('甲')
    await page.waitForFunction(() => window.releaseCompression)
    await insert('乙')
    await page.locator('.page-title').fill('修订')
    const pending = await draft()
    await page.evaluate(() => window.releaseCompression())
    await saved()
    const remote = await (await request.get(path)).json()
    assert.equal(writes, 1)
    assert.equal(remote.body, '乙甲' + body)
    assert.equal(remote.title, '修订')
    assert.equal(remote.state, pending.state)
  })

  await t.test('typing through every compression still saves intermediate revisions', async t => {
    const { insert, saving, saved, path, draft } = await open(t, { paragraphs: 100, setup: () => {
      let edits = 0
      window.CompressionStream = class extends CompressionStream {
        constructor(format) {
          super(format)
          if (edits < 6) queueMicrotask(() => {
            const title = document.querySelector('.page-title')
            title.value = '编辑' + ++edits
            title.dispatchEvent(new Event('input'))
          })
        }
      }
    } })
    const first = saving()
    await insert('全部保留')
    const initial = await (await first).json()
    assert.notEqual(initial.title, '编辑6', 'no revision reached storage while the user kept typing')
    await saved()
    const remote = await (await request.get(path)).json()
    assert.equal(remote.title, '编辑6')
    assert.ok(remote.body.startsWith('全部保留'))
    assert.equal(await draft(), null)
  })

  await t.test('network failure keeps the local draft and retries via ordinary autosave', async t => {
    const { page, insert, path, body, saved, draft } = await open(t, { paragraphs: 100 })
    const retry = Promise.withResolvers()
    const encodings = []
    await page.route('**' + path, async route => {
      if (route.request().method() === 'PUT') {
        encodings.push(route.request().headers()['content-encoding'])
        if (encodings.length === 1) return route.abort()
        await retry.promise
      }
      await route.continue()
    })
    try {
      await insert('离线')
      await page.locator('.save-status').filter({ hasText: '离线 · 草稿保存在此浏览器' }).waitFor()
      assert.equal((await draft()).text, '离线' + body)
      assert.equal((await (await request.get(path)).json()).body, body)
    } finally {
      retry.resolve()
    }
    await saved()
    assert.deepEqual(encodings, ['gzip', 'gzip'])
    assert.equal((await (await request.get(path)).json()).body, '离线' + body)
    assert.equal(await draft(), null)
  })

  for (const [name, options] of [
    ['old server', { legacy: true }],
    ['small page', { paragraphs: 1 }],
    ['old browser', { setup: () => { delete window.CompressionStream } }],
    ['compression failure', { setup: () => { window.CompressionStream = class { constructor() { throw new Error('failed') } } } }],
    ['no size benefit', { setup: () => { window.CompressionStream = class extends TransformStream { constructor() { super() } } } }],
  ]) {
    await t.test(name + ' uses one ordinary JSON save', async t => {
      const { page, path, body, insert, saving, saved } = await open(t, { paragraphs: 100, ...options })
      let writes = 0
      page.on('request', req => {
        if (req.method() === 'PUT' && req.url().endsWith(path)) writes++
      })
      const sent = saving()
      await insert('甲')
      const response = await sent
      await saved()
      assert.equal(writes, 1)
      assert.equal(response.request().headers()['content-encoding'], undefined)
      assert.equal(response.request().postDataJSON().body, '甲' + body)
      assert.equal((await response.json()).body, '甲' + body)
    })
  }
})
