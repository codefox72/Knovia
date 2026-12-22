import assert from 'node:assert/strict'
import { test } from 'node:test'
import { compressPageSave, savedPage } from '../web/page-save.js'
import { testWorkspace } from './test-workspace.js'

const token = '3.0123456789abcdef0123456789abcdef'

test('a title that the JSON decoder would replace uses the ordinary save path', async () => {
  const body = '段落'.repeat(2000)
  assert.equal(await compressPageSave({ body, html: '<p>' + body + '</p>', title: '\ud800' }), undefined)
})

test('save confirmations restore only explicitly acknowledged fields from the request', () => {
  const page = { id: 4, htmlBase: 2 }
  const submitted = { revision: 5, epoch: 1, title: '新稿', body: "It's", state: 'AQ==', html: "<p>It's</p>" }
  const metadata = { ...page, revision: 6, epoch: 1, title: '新稿', writable: true }
  const exact = { ...metadata, saveAck: token, submittedContent: true }
  const partial = { ...metadata, saveAck: token, submittedBodyAndState: true, html: '<p>It&#39;s</p>' }
  const saved = { ...metadata, body: submitted.body, state: submitted.state, html: submitted.html }
  assert.deepEqual(savedPage(exact, submitted, page, token), saved)
  assert.deepEqual(savedPage(partial, submitted, page, token), { ...saved, html: partial.html })
  const full = { ...saved, html: partial.html, body: 'changed' }
  assert.deepEqual(savedPage(full, submitted, page), full)
  assert.deepEqual(savedPage(full, submitted, page, token), full)
  assert.throws(() => savedPage(exact, submitted, page))
  assert.throws(() => savedPage({ ...exact, saveAck: undefined }, submitted, page))
  for (const invalid of [
    { ...exact, saveAck: undefined }, { ...partial, saveAck: '3.' + 'f'.repeat(32) },
    { ...full, saveAck: token }, { ...exact, title: '错页' }, { ...full, title: '错页' },
    { ...full, state: 'Ag==' }, metadata, { ...metadata, html: partial.html }, { ...partial, html: null }, { ...partial, html: '' },
    { ...partial, submittedBodyAndState: 'true' }, { ...partial, submittedContent: true },
    { ...partial, body: 'other' }, { ...partial, state: 'Ag==' }, { ...exact, html: partial.html },
    { ...partial, id: 7 }, { ...partial, epoch: 0 }, { ...partial, revision: 4 }, { ...partial, htmlBase: 3 },
  ]) {
    assert.throws(() => savedPage(invalid, submitted, page, token), JSON.stringify(invalid))
  }
})

test('an unchanged revision can only confirm a no-op', () => {
  const page = { id: 4, revision: 7, epoch: 1, title: '长文', state: 'AQ==', html: '<p>正文</p>', body: '正文', writable: true }
  const { state, body, html, ...metadata } = page
  const ack = { ...metadata, saveAck: token, submittedContent: true }
  assert.deepEqual(savedPage(ack, page, page, token), page)
  assert.throws(() => savedPage(ack, { ...page, state: 'Ag==' }, page, token))
  assert.throws(() => savedPage(ack, { ...page, title: '新标题' }, page, token))
  assert.throws(() => savedPage(ack, { ...page, title: '' }, page, token))
  const blank = { ...page, title: '　' }
  assert.throws(() => savedPage({ ...page, revision: 8 }, blank, page))
  for (const title of ['', '未命名页面', '未命名頁面', 'Untitled page']) {
    const untitled = { ...page, title }
    assert.deepEqual(savedPage(untitled, blank, untitled), untitled)
    assert.deepEqual(savedPage({ ...ack, title }, blank, untitled, token), untitled)
    assert.throws(() => savedPage({ ...ack, title }, blank, page, token))
    const changed = { ...untitled, revision: 8 }
    assert.deepEqual(savedPage(changed, blank, page), changed)
  }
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
    // WebKit can omit both Content-Length and the request body size.
    await page.evaluate(() => {
      const send = window.fetch
      window.fetch = (url, options) => {
        if (options?.method === 'PUT') window.uploadBytes = options.body.size
        return send(url, options)
      }
    })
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
      const firstToken = write.headers()['x-knovia-page-ack']
      assert.match(firstToken, /^3\.[0-9a-f]{32}$/)
      assert.equal(write.headers()['x-knovia-workspace'], 'knovia.1.')
      assert.equal(write.headers()['content-type'], 'application/json')
      await insert('追加')
      const later = await draft()
      const second = sent()
      const response = saving()
      gates[0].resolve()
      const ack = await (await response).json()
      assert.equal(ack.saveAck, firstToken)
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
      assert.notEqual((await second).headers()['x-knovia-page-ack'], firstToken)
      assert.deepEqual(await draft(), later)
      assert.equal(await page.locator('.save-status').textContent(), '有待保存的修改')
      const confirmed = saving()
      gates[1].resolve()
      const complete = await confirmed
      await saved()
      const sizes = await complete.request().sizes()
      // Chromium can report zero for a Blob even after a successful PUT.
      const length = Number(await complete.request().headerValue('content-length'))
      const upload = length || sizes.requestBodySize || await page.evaluate(() => window.uploadBytes)
      if (length && sizes.requestBodySize > 0) assert.equal(length, sizes.requestBodySize)
      assert.ok(Number.isSafeInteger(upload) && upload > 0 && upload < 80000, JSON.stringify({ upload, length, ...sizes }))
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

  await t.test('without a random request ID the browser still uploads gzip and requires a full reply', async t => {
    const { page, body, insert, saving, saved, draft } = await open(t, { paragraphs: 100 })
    await page.evaluate(() => Object.defineProperty(crypto, 'getRandomValues', { value: undefined }))
    const sent = saving()
    await insert('整页')
    const response = await sent
    assert.equal(response.request().headers()['content-encoding'], 'gzip')
    assert.equal(response.request().headers()['x-knovia-page-ack'], undefined)
    assert.equal((await response.json()).body, '整页' + body)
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
      ? route.fulfill({ json: { ...ack, saveAck: route.request().headers()['x-knovia-page-ack'] } }) : route.continue())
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

  await t.test('a lost success replayed for another edit on the same base keeps its draft', async t => {
    const { page, path, body, insert, saved, draft } = await open(t, { paragraphs: 100, setup: () => {
      // Delay the collaboration notice so both PUTs use the same revision.
      window.WebSocket = class extends WebSocket {
        addEventListener(type, ...args) {
          if (type !== 'message') super.addEventListener(type, ...args)
        }
      }
      // Send the original Blob through the browser, then lose only its reply.
      window.send = window.fetch
      window.fetch = async (url, options) => {
        if (options?.method !== 'PUT') return window.send(url, options)
        if (window.receipt) return window.receipt.clone()
        window.receipt = await window.send(url, options)
        throw new TypeError('Response lost')
      }
    } })
    const status = page.locator('.save-status')
    await insert('先')
    await status.filter({ hasText: '离线' }).waitFor()
    const receipt = await page.evaluate(() => window.receipt.clone().json())
    assert.equal(receipt.submittedContent, true)
    await insert('后')
    const pending = await draft()
    assert.equal(pending.text, '后先' + body)
    await status.filter({ hasText: /离线|已保存/ }).waitFor()
    assert.deepEqual(await draft(), pending)
    assert.equal((await (await request.get(path)).json()).body, '先' + body)
    await page.evaluate(() => { window.fetch = window.send })
    await saved()
    assert.equal((await (await request.get(path)).json()).body, pending.text)
    assert.equal(await draft(), null)
  })

  await t.test('clearing an explicit title stays blank across a language change and permits navigation', async t => {
    const next = await create('/api/pages', { space: 1, title: '下一页' })
    const { page, insert, saving, saved, draft } = await open(t, { paragraphs: 100 })
    const title = page.locator('.page-title')
    const first = saving()
    await title.fill('未命名頁面')
    await insert('文')
    const initial = await (await first).json()
    await saved()
    const setLanguage = async language => {
      const response = await request.put('/api/account/preferences', { data: { language, theme: 'light' } })
      assert.ok(response.ok())
    }
    t.after(() => setLanguage('zh-CN'))
    await setLanguage('zh-TW')
    const write = saving()
    await title.fill('')
    await page.locator('.tree-link[title="下一页"]').click()
    const ack = await (await write).json()
    assert.equal(initial.title, '未命名頁面')
    assert.equal(ack.revision, initial.revision + 1)
    assert.equal(ack.title, '')
    const destination = page.locator('article[data-page="' + next.id + '"]')
    await destination.or(page.locator('.toast')).first().waitFor()
    assert.equal(await destination.isVisible(), true)
    assert.equal(await draft(), null)
  })

  for (const [name, edit, full] of [
    ['a previous confirmation after typing', 'text'],
    ['a previous confirmation after a title edit', 'title'],
    ['a full reply with the wrong title', 'title', { title: '旧标题' }],
    ['an invalid base64 state', 'title', { state: '!' }],
    ['a truncated Yjs state', 'title', { state: 'AQ==' }],
  ]) {
    await t.test(name + ' keeps the local draft', async t => {
      const { page, path, insert, saving, saved, draft } = await open(t, { paragraphs: 100 })
      const first = saving()
      await insert('先')
      const ack = await (await first).json()
      assert.equal(ack.submittedContent, true)
      await saved()
      const stored = await (await request.get(path)).json()
      const reply = full ? { ...stored, revision: stored.revision + 1, title: '修订', ...full } : ack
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

test('untitled pages keep a real placeholder while autosaving the body, renaming and clearing', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(7000)
  await page.goto('/')
  await page.getByRole('button', { name: '新建页面', exact: true }).last().click()
  const title = page.getByRole('textbox', { name: '页面标题' })
  await title.waitFor()
  const id = new URL(page.url()).searchParams.get('page')
  const path = '/api/pages/' + id
  const get = async () => (await request.get(path)).json()
  const check = async value => {
    const label = value || '未命名页面'
    assert.equal(await title.inputValue(), value)
    assert.equal(await page.locator('.breadcrumb-current').textContent(), label)
    assert.equal(await page.locator('.tree-link[data-page="' + id + '"]').textContent(), label)
    assert.equal(await page.title(), label + ' · Knovia')
    assert.equal((await get()).title, value)
  }
  const edit = async (action, value) => {
    const saving = page.waitForResponse(r => r.request().method() === 'PUT' && new URL(r.url()).pathname === path)
    await action()
    assert.equal((await saving).status(), 200)
    await page.locator('.save-status').filter({ hasText: '已保存' }).waitFor()
    await check(value)
  }
  await check('')
  assert.equal(await title.getAttribute('placeholder'), '未命名页面')
  assert.equal(await title.isEditable(), true)
  assert.equal(await title.evaluate(el => document.activeElement === el), true)
  const body = page.locator('.tiptap[contenteditable=true]')
  await edit(async () => { await body.click(); await page.keyboard.insertText('正文示例不作标题') }, '')
  const reader = await context.newPage()
  reader.setDefaultTimeout(8000)
  await reader.goto(page.url())
  await reader.locator('.page-title[readonly]').waitFor()
  await edit(async () => { await title.click(); await page.keyboard.insertText('测试记录') }, '测试记录')
  await reader.locator('.breadcrumb-current[title="测试记录"]').waitFor()
  await edit(() => title.fill(''), '')
  await reader.locator('.breadcrumb-current[title="未命名页面"]').waitFor()
  assert.equal(await reader.locator('.page-title').inputValue(), '')
  await reader.close()
  await edit(() => title.fill('未命名页面'), '未命名页面')
  await edit(() => title.fill('　 '), '')
  await page.reload()
  await title.waitFor()
  await check('')
  assert.equal((await get()).body, '正文示例不作标题')
  await page.keyboard.press('Control+k')
  const search = page.getByRole('dialog', { name: '搜索文档' })
  await search.getByRole('searchbox', { name: '搜索词' }).fill('正文示例')
  await search.getByRole('button', { name: '未命名页面', exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await search.waitFor({ state: 'hidden' })
  assert.equal(await title.isEditable(), false)
  await page.getByRole('switch', { name: '编辑模式' }).click()
  await page.locator('.page-title:not([readonly])').waitFor()
  await edit(() => title.fill('补填的标题'), '补填的标题')
})
