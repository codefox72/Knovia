import assert from 'node:assert/strict'
import { test } from 'node:test'
import { savedPage } from '../web/page-save.js'
import { testWorkspace } from './test-workspace.js'

test('save confirmations restore only explicitly acknowledged fields from the request', () => {
  const page = { id: 4, htmlBase: 2 }
  const submitted = { revision: 5, epoch: 1, title: '新稿', body: "It's", state: 'AQ==', html: "<p>It's</p>" }
  const metadata = { ...page, revision: 6, epoch: 1, title: '新稿', writable: true }
  const exact = { ...metadata, submittedContent: true }
  const partial = { ...metadata, submittedBodyAndState: true, html: '<p>It&#39;s</p>' }
  const saved = { ...metadata, body: submitted.body, state: submitted.state, html: submitted.html }
  assert.deepEqual(savedPage(exact, submitted, page), saved)
  assert.deepEqual(savedPage(partial, submitted, page), { ...saved, html: partial.html })
  const full = { ...saved, html: partial.html, body: 'changed' }
  assert.deepEqual(savedPage(full, submitted, page), full)
  for (const invalid of [
    { ...full, state: 'Ag==' }, metadata, { ...metadata, html: partial.html }, { ...partial, html: null }, { ...partial, html: '' },
    { ...partial, submittedBodyAndState: 'true' }, { ...partial, submittedContent: true },
    { ...partial, body: 'other' }, { ...partial, state: 'Ag==' }, { ...exact, html: partial.html },
    { ...partial, id: 7 }, { ...partial, epoch: 0 }, { ...partial, revision: 4 }, { ...partial, htmlBase: 3 },
  ]) {
    assert.throws(() => savedPage(invalid, submitted, page), JSON.stringify(invalid))
  }
})

test('an unchanged revision can only confirm a no-op', () => {
  const page = { id: 4, revision: 7, epoch: 1, title: '长文', state: 'AQ==', html: '<p>正文</p>', body: '正文', writable: true }
  const { state, body, html, ...metadata } = page
  const ack = { ...metadata, submittedContent: true }
  assert.deepEqual(savedPage(ack, page, page), page)
  assert.throws(() => savedPage(ack, { ...page, state: 'Ag==' }, page))
  assert.throws(() => savedPage(ack, { ...page, title: '新标题' }, page))
  assert.throws(() => savedPage(ack, { ...page, title: '' }, page))
  const untitled = { ...page, title: 'Untitled page' }
  assert.deepEqual(savedPage(untitled, { ...page, title: '　' }, untitled), untitled)
})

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

  await t.test('long document saves omit the echo, preserve later edits and allow undo after acknowledgment',
    t => checkEdits(t, '初次'))
  await t.test('a save with canonical HTML preserves later edits and allows undo',
    t => checkEdits(t, `It's "中文"`, 'It&#39;s &#34;中文&#34;'))

  async function checkEdits(t, initial, canonical) {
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
      await insert(initial)
      const write = await first
      assert.equal(write.headers()['content-encoding'], 'gzip')
      assert.equal(write.headers()['x-knovia-page-ack'], '2')
      assert.equal(write.headers()['x-knovia-workspace'], 'knovia.1.')
      assert.equal(write.headers()['content-type'], 'application/json')
      await insert('追加')
      const later = await draft()
      const second = sent()
      const response = saving()
      gates[0].resolve()
      const ack = await (await response).json()
      assert.equal(ack.body, undefined)
      assert.equal(ack.state, undefined)
      if (canonical) {
        assert.equal(ack.submittedBodyAndState, true)
        assert.equal(ack.submittedContent, undefined)
        assert.ok(ack.html.includes(canonical))
      } else {
        assert.equal(ack.submittedContent, true)
        assert.equal(ack.html, undefined)
      }
      await second
      assert.deepEqual(await draft(), later)
      assert.equal(await page.locator('.save-status').textContent(), '有待保存的修改')
      const confirmed = saving()
      gates[1].resolve()
      const complete = await confirmed
      await saved()
      const sizes = await complete.request().sizes()
      assert.ok(sizes.requestBodySize < 80000, JSON.stringify(sizes))
      if (!canonical) assert.ok(sizes.responseBodySize < 2000, JSON.stringify(sizes))
      const remote = await (await request.get(path)).json()
      assert.equal(remote.body, '追加' + initial + body)
      assert.equal(remote.state, later.state)
      assert.equal(await draft(), null)
      assert.equal(count, 2)
      const undone = saving()
      assert.ok(await editor.evaluate(({ editor }) => editor.commands.undo()))
      assert.ok((await undone).ok())
      await saved()
      const updated = await (await request.get(path)).json()
      assert.ok(updated.body === body || updated.body === initial + body)
      await page.reload()
      await page.locator('.mode-switch').click()
      assert.equal(await editor.evaluate(({ editor }) => editor.getText({ blockSeparator: '\n' })), updated.body)
    } finally {
      for (const gate of gates) gate.resolve()
    }
  }

  await t.test('a gzip server ignoring the requested acknowledgment returns the full page', async t => {
    const { page, path, body, insert, saving, saved, draft } = await open(t, { paragraphs: 100 })
    await page.route('**' + path, route => route.continue({
      headers: { ...route.request().headers(), 'x-knovia-page-ack': undefined },
    }))
    const sent = saving()
    await insert("It's")
    const response = await sent
    const full = await response.json()
    assert.equal(response.request().headers()['content-encoding'], 'gzip')
    assert.equal(full.body, "It's" + body)
    assert.ok(full.html.includes('It&#39;s') && full.state)
    await saved()
    assert.equal(await draft(), null)
  })

  await t.test('a partial acknowledgment without canonical HTML leaves the draft recoverable', async t => {
    const { page, path, body, insert, draft } = await open(t, { paragraphs: 100 })
    const ack = await (await request.get(path)).json()
    delete ack.html
    delete ack.body
    ack.submittedBodyAndState = true
    ack.revision++
    await page.route('**' + path, route => route.request().method() === 'PUT'
      ? route.fulfill({ json: ack }) : route.continue())
    await insert("It's")
    await page.locator('.save-status').filter({ hasText: '离线 · 草稿保存在此浏览器' }).waitFor()
    assert.equal((await draft()).text, "It's" + body)
  })

  await t.test('the server can confirm an unchanged revision with sanitized HTML', async t => {
    const { page, insert, saving, saved, draft } = await open(t, { paragraphs: 100 })
    const first = saving()
    await insert("It's")
    const initial = await (await first).json()
    await saved()
    const next = saving()
    await page.locator('.page-title').dispatchEvent('input')
    const ack = await (await next).json()
    assert.equal(ack.revision, initial.revision)
    assert.equal(ack.submittedBodyAndState, true)
    await saved()
    assert.equal(await draft(), null)
  })

  for (const [name, edit, badState] of [
    ['a previous confirmation after typing', 'text'],
    ['a previous confirmation after a title edit', 'title'],
    ['an invalid base64 state', 'title', '!'],
    ['a truncated Yjs state', 'title', 'AQ=='],
  ]) {
    await t.test(name + ' keeps the local draft', async t => {
      const { page, path, insert, saving, saved, draft } = await open(t, { paragraphs: 100 })
      const first = saving()
      await insert('先')
      const ack = await (await first).json()
      assert.equal(ack.submittedContent, true)
      await saved()
      const stored = await (await request.get(path)).json()
      const reply = badState ? { ...stored, revision: stored.revision + 1, title: '修订', state: badState } : ack
      await page.route('**' + path, route => route.request().method() === 'PUT'
        ? route.fulfill({ json: reply }) : route.continue())
      const next = saving()
      if (edit === 'text') await insert('后')
      else await page.locator('.page-title').fill('修订')
      const pending = await draft()
      assert.ok(pending?.state)
      await next
      const status = page.locator('.save-status')
      await status.filter({ hasText: /已保存|离线/ }).waitFor()
      assert.equal(await status.textContent(), '离线 · 草稿保存在此浏览器')
      assert.deepEqual(await draft(), pending)
      assert.equal((await (await request.get(path)).json()).revision, stored.revision)
    })
  }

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
      assert.equal(response.request().headers()['x-knovia-page-ack'], undefined)
      assert.equal(response.request().postDataJSON().body, '甲' + body)
      assert.equal((await response.json()).body, '甲' + body)
    })
  }
})
