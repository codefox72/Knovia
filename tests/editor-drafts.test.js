import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFile } from 'node:fs/promises'
import { testWorkspace } from './test-workspace.js'

test('editor drafts and autosave', { timeout: 60000 }, async t => {
  const { browser, baseURL, context, request, create } = await testWorkspace(t)
  const next = await create('/api/pages', { space: 1, title: '下一页' })

  async function open(t, { session = context, doc, legacy = false } = {}) {
    const { id, epoch } = doc ?? await create('/api/pages', { space: 1, title: '初稿' })
    const path = '/api/pages/' + id
    const page = await session.newPage()
    t.after(() => page.close())
    page.setDefaultTimeout(8000)
    if (legacy) await page.addInitScript(() => {
      delete Uint8Array.fromBase64
      delete Uint8Array.prototype.toBase64
    })
    await page.goto('/?page=' + id)
    const editor = page.locator('.tiptap[contenteditable=true]')
    const ready = page.waitForResponse(async res => res.url().endsWith(path) && await editor.count() > 0)
    await page.locator('.mode-switch').click()
    await (await ready).finished()
    await editor.evaluate(({ editor }) => {
      const text = editor.getText.bind(editor)
      const native = Uint8Array.prototype.toBase64
      const encode = native || window.btoa
      const decode = Uint8Array.fromBase64
      window.work = { reads: 0, states: [], decoded: decode ? [] : null }
      editor.getText = options => {
        window.work.reads++
        return text(options)
      }
      function trackedEncode(...args) {
        const result = encode.apply(this, args)
        window.work.states.push(result)
        return result
      }
      if (native) Uint8Array.prototype.toBase64 = trackedEncode
      else window.btoa = trackedEncode
      if (decode) Uint8Array.fromBase64 = value => {
        window.work.decoded.push(value)
        return decode(value)
      }
    })
    const key = `knovia-draft:1:${id}:${epoch}`
    const draft = () => page.evaluate(key => JSON.parse(localStorage.getItem(key)), key)
    const saving = () => page.waitForRequest(req => req.method() === 'PUT' && req.url().endsWith(path))
    const saved = () => page.locator('.save-status').filter({ hasText: '已保存' }).waitFor()
    return { page, editor, path, key, draft, saving, saved }
  }

  async function holdWrites(t, page, path, count) {
    const gates = Array.from({ length: count }, () => Promise.withResolvers())
    for (const gate of gates) t.after(() => gate.resolve())
    let sent = 0
    await page.route('**' + path, async route => {
      if (route.request().method() === 'PUT') await gates[sent++]?.promise
      await route.continue()
    })
    return gates
  }

  async function dismissSearch(page) {
    await page.keyboard.press('Control+k')
    const search = page.getByRole('dialog', { name: '搜索文档' })
    await search.getByRole('searchbox', { name: '搜索词' }).fill('初稿')
    await page.keyboard.press('Escape')
  }

  await t.test('dismissing document search restores the caret at the end of the heading for typing and undo', async t => {
    const doc = await create('/api/pages', { space: 1, title: '初稿' })
    const seed = await request.put('/api/pages/' + doc.id, { data: { ...doc, html: '<h2>初始段落</h2>', body: '初始段落' } })
    assert.ok(seed.ok())
    const { page, editor } = await open(t, { doc })
    const heading = editor.locator('h2')
    await heading.click()
    await dismissSearch(page)
    await page.keyboard.insertText('实时同步')
    assert.equal(await heading.textContent(), '初始段落实时同步')
    assert.ok(await editor.evaluate(({ editor }) => editor.commands.undo()))
    assert.equal(await heading.textContent(), '初始段落')
  })

  await t.test('dismissing document search retains the selected text of an unsaved draft and respects title focus', async t => {
    const { page, editor, path, draft } = await open(t)
    await holdWrites(t, page, path, 1)
    await editor.click()
    await dismissSearch(page)
    await page.keyboard.insertText('初始段落')
    assert.equal(await editor.textContent(), '初始段落')
    await page.keyboard.press('Shift+ArrowLeft')
    assert.equal(await page.evaluate(() => getSelection().toString()), '落')
    const before = await draft()
    await dismissSearch(page)
    assert.deepEqual(await draft(), before)
    await page.keyboard.insertText('首')
    assert.equal(await editor.textContent(), '初始段首')
    assert.equal((await draft()).text, '初始段首')

    const title = page.getByRole('textbox', { name: '页面标题' })
    await title.focus()
    await dismissSearch(page)
    assert.ok(await title.evaluate(node => node === document.activeElement))
  })

  await t.test('a body edit is durable immediately and encoded once across title edits and a network retry', async t => {
    const { page, editor, path, key, draft, saved } = await open(t)
    const writes = []
    await page.route('**' + path, route => {
      if (route.request().method() !== 'PUT') return route.continue()
      writes.push(route.request().postDataJSON())
      return writes.length === 1 ? route.abort() : route.continue()
    })
    const local = await editor.evaluate(({ editor }, key) => {
      editor.commands.insertContent('即时草稿')
      const local = JSON.parse(localStorage.getItem(key))
      const title = document.querySelector('.page-title')
      title.value = '新标题'
      title.dispatchEvent(new Event('input'))
      return local
    }, key)
    assert.equal(local.text, '即时草稿')
    assert.deepEqual(await draft(), { ...local, title: '新标题', titleDirty: true })
    await saved()
    assert.equal(writes.length, 2)
    for (const write of writes) {
      assert.equal(write.state, local.state)
      assert.equal(write.body, '即时草稿')
      assert.equal(write.title, '新标题')
    }
    assert.equal(await draft(), null)
    const { reads, states, decoded } = await page.evaluate(() => window.work)
    if (decoded) assert.ok(decoded.includes(local.state))
    assert.deepEqual([reads, states.filter(state => state === local.state).length], [1, 1])
  })

  await t.test('a revision conflict rebuilds the draft and retries with both editors’ content', async t => {
    const doc = await create('/api/pages', { space: 1, title: '共同编辑' })
    const other = await browser.newContext({ baseURL, storageState: await context.storageState() })
    t.after(() => other.close())
    const { page, editor, path, draft, saving, saved } = await open(t, { doc })
    const peer = await open(t, { session: other, doc, legacy: true })
    const [first, retry] = await holdWrites(t, page, path, 2)
    const sent = saving()
    await editor.fill('本地输入')
    await sent
    await editor.evaluate(({ editor }) => editor.commands.insertContent('新'))
    await peer.editor.fill('远端输入')
    await peer.page.locator('.page-title').fill('协作者标题')
    await peer.saved()
    const conflict = page.waitForResponse(res => res.url().endsWith(path) && res.status() === 409)
    const merging = saving()
    first.resolve()
    await conflict
    const merged = (await merging).postDataJSON()
    assert.match(merged.body, /本地输入/)
    assert.match(merged.body, /远端输入/)
    assert.match(merged.body, /新/)
    assert.equal(merged.title, '协作者标题')
    assert.deepEqual(await draft(), {
      title: merged.title, titleDirty: false, text: merged.body, epoch: merged.epoch, state: merged.state, baseSeed: null,
    })
    retry.resolve()
    await saved()
    const accepted = await (await request.get(path)).json()
    assert.equal(accepted.body, merged.body)
    assert.equal(accepted.state, merged.state)
    await peer.editor.filter({ hasText: '本地输入' }).waitFor()
    assert.equal(await page.evaluate(state => window.work.states.filter(s => s === state).length, merged.state), 1)
  })

  await t.test('a save acknowledgment leaves a newer draft from another tab intact', async t => {
    const { page, editor, path, key, draft, saving, saved } = await open(t)
    const [release] = await holdWrites(t, page, path, 1)
    const sent = saving()
    await editor.fill('已发送')
    await sent
    const newer = { ...await draft(), title: '另一窗口', titleDirty: true }
    const tab = await context.newPage()
    t.after(() => tab.close())
    await tab.goto('/?page=' + next.id)
    await tab.evaluate(({ key, newer }) => localStorage.setItem(key, JSON.stringify(newer)), { key, newer })
    release.resolve()
    await saved()
    assert.deepEqual(await draft(), newer)
    assert.equal((await (await request.get(path)).json()).body, '已发送')
  })

  await t.test('an older save neither acknowledges nor rebuilds subsequent input', async t => {
    const { page, editor, path, draft, saving, saved } = await open(t)
    const [first, second] = await holdWrites(t, page, path, 2)
    const sent = saving()
    await editor.fill('已发送')
    await sent
    await editor.fill('还在编辑')
    await page.locator('.page-title').fill('修改后的标题')
    const latest = await draft()
    const pending = saving()
    first.resolve()
    const next = (await pending).postDataJSON()
    assert.equal(next.state, latest.state)
    assert.equal(next.body, '还在编辑')
    assert.equal(next.title, '修改后的标题')
    assert.deepEqual(await draft(), latest)
    assert.equal(await page.locator('.save-status').textContent(), '有待保存的修改')
    second.resolve()
    await saved()
    assert.equal(await draft(), null)
    assert.equal(await page.evaluate(state => window.work.states.filter(s => s === state).length, latest.state), 1)
  })

  await t.test('enabling review retains the only copy of a second tab’s edits in read-only mode', async t => {
    const doc = await create('/api/pages', { space: 1, title: '双窗口' })
    const first = await open(t, { doc })
    const second = await open(t, { doc })
    let writes = 0
    for (const { page, editor, path, saving } of [first, second]) {
      await page.route('**' + path, route => {
        if (route.request().method() !== 'PUT') return route.continue()
        writes++
        return route.abort()
      })
      const sent = saving()
      await editor.fill(page === first.page ? '窗口甲' : '窗口乙')
      await sent
    }
    await second.page.locator('.page-title').fill('仅保留在窗口乙的标题')
    assert.equal((await first.draft()).text, '窗口甲')
    const policy = await request.put(first.path + '/review', {
      data: { expectedSettingsRevision: 0, enabled: true, reviewers: [1] },
    })
    assert.equal(policy.status(), 200, await policy.text())
    const copy = second.page.locator('.tiptap[contenteditable=false]')
    await copy.waitFor()
    await first.page.getByRole('region', { name: '发布状态' }).waitFor()
    const stopped = writes
    await copy.click()
    await second.page.keyboard.type('unexpected')
    await second.page.locator('.tree-link[title="下一页"]').click()
    await second.page.locator('.toast, article[data-page="' + next.id + '"]').first().waitFor()
    assert.equal(await second.page.locator('article').getAttribute('data-page'), String(doc.id))
    assert.equal(await copy.innerText(), '窗口乙')
    const title = second.page.locator('.page-title')
    assert.equal(await title.inputValue(), '仅保留在窗口乙的标题')
    assert.equal(await title.isEditable(), false)
    assert.equal(writes, stopped)
    assert.equal((await first.draft()).text, '窗口甲')
  })

  await t.test('a read-only refresh does not mistake a replaced draft for durable local changes', async t => {
    const { page, editor, path, key, draft } = await open(t)
    const current = await (await request.get(path)).json()
    await page.route('**' + path, route => route.request().method() === 'PUT'
      ? route.fulfill({ status: 404, json: { error: '不可编辑' } })
      : route.fulfill({ json: { ...current, writable: false } }))
    await editor.fill('离线文档')
    await page.locator('.page-title').fill('我的标题')
    const local = await draft()
    await page.locator('.tiptap[contenteditable=false]').waitFor()
    await page.evaluate(({ key, local }) => localStorage.setItem(key, JSON.stringify({ ...local, title: '另一窗口' })), { key, local })
    await page.locator('.tree-link[title="下一页"]').click()
    await page.locator('.toast, article[data-page="' + next.id + '"]').first().waitFor()
    assert.equal(await page.locator('.page-title').inputValue(), '我的标题')
    assert.equal(await page.locator('.save-status').textContent(), '浏览器无法保存离线草稿')
    await page.evaluate(({ key, local }) => localStorage.setItem(key, JSON.stringify(local)), { key, local })
    await page.locator('.tree-link[title="下一页"]').click()
    await page.locator(`article[data-page="${next.id}"]`).waitFor()
    assert.deepEqual(await draft(), local)
  })

  await t.test('a stale draft cannot authorize leaving after storage fills up and write access is lost', async t => {
    const { page, editor, path, key, draft } = await open(t)
    await page.route('**' + path, route => route.fulfill({ status: 404, json: { error: '不可访问' } }))
    await editor.evaluate(({ editor }, key) => {
      editor.commands.insertContent('原稿')
      const store = Storage.prototype.setItem
      Storage.prototype.setItem = function (name, value) {
        if (name === key) throw new DOMException('full', 'QuotaExceededError')
        store.call(this, name, value)
      }
      editor.commands.insertContent('最新修改')
    }, key)
    assert.equal((await draft()).text, '原稿')
    await page.locator('.tree-link[title="下一页"]').click()
    await page.locator('.toast, article[data-page="' + next.id + '"]').first().waitFor()
    assert.equal(await page.locator('.tiptap').innerText(), '原稿最新修改')
    assert.equal((await draft()).text, '原稿')
  })

  await t.test('losing access does not overwrite a different draft with the same epoch', async t => {
    const { page, editor, path, key, draft } = await open(t)
    await page.route('**' + path, route => route.fulfill({ status: 404, json: { error: '不可访问' } }))
    await editor.evaluate(({ editor }, key) => {
      editor.commands.insertContent('尚未提交')
      const draft = JSON.parse(localStorage.getItem(key))
      localStorage.setItem(key, JSON.stringify({ ...draft, title: '其他窗口的标题', titleDirty: true }))
    }, key)
    await page.locator('.tree-link[title="下一页"]').click()
    await page.locator('.toast, article[data-page="' + next.id + '"]').first().waitFor()
    assert.equal((await draft()).title, '其他窗口的标题')
    assert.equal(await page.locator('.tiptap').innerText(), '尚未提交')
  })

  for (const status of [404, 409]) {
    await t.test('a quota retry after ' + status + ' preserves both windows and blocks navigation', async t => {
      const { page, editor, path, key, draft } = await open(t)
      const latest = await (await request.get(path)).json()
      await page.route('**' + path, route => route.fulfill({
        status, json: status === 404 ? { error: '不可访问' } : { ...latest, epoch: latest.epoch + 1 },
      }))
      await editor.evaluate(({ editor }, key) => {
        editor.commands.insertContent('本页')
        const original = localStorage.getItem(key)
        const store = Storage.prototype.setItem
        Storage.prototype.setItem = function (name, value) {
          if (name === key) throw new DOMException('full', 'QuotaExceededError')
          store.call(this, name, value)
        }
        editor.commands.insertContent('新增内容')
        Storage.prototype.setItem = store
        localStorage.setItem(key, JSON.stringify({ ...JSON.parse(original), title: '另一窗口', titleDirty: true }))
      }, key)
      const response = page.waitForResponse(res => res.status() === status && res.url().endsWith(path))
      await page.locator('.tree-link[title="下一页"]').click()
      await response
      await page.getByText('草稿尚未保存，请等待同步后重试。', { exact: true }).waitFor({ timeout: 2000 })
      assert.equal((await draft()).title, '另一窗口')
      assert.equal(await page.locator('.tiptap').innerText(), '本页新增内容')
      assert.equal(await page.locator('.tiptap').getAttribute('contenteditable'), 'false')
    })
  }
})

test('an HTML-only replacement cannot merge or publish an offline edit from the previous body', async t => {
  const { create, context, request } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '旧稿保护' })
  const path = '/api/pages/' + doc.id
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  const gate = Promise.withResolvers()
  const sent = Promise.withResolvers()
  let puts = 0
  await page.route('**' + path, async route => {
    if (route.request().method() === 'PUT') {
      puts++
      sent.resolve()
      await gate.promise
    }
    await route.continue()
  })
  await page.goto('/?page=' + doc.id)
  await page.locator('.mode-switch').click()
  const editor = page.locator('.tiptap[contenteditable=true]')
  await editor.fill('仅保存在本地')
  try {
    await sent.promise
    const remote = await request.put(path, { data: { ...doc, html: '<p>正式替换</p>', body: '正式替换' } })
    assert.ok(remote.ok(), await remote.text())
  } finally {
    gate.resolve()
  }
  await editor.getByText('正式替换').waitFor()
  await page.reload()
  await page.locator('.mode-switch').click()
  await editor.getByText('正式替换').waitFor()
  await page.waitForTimeout(1200)
  assert.equal(puts, 1)
  const latest = await (await request.get(path)).json()
  assert.equal(latest.body, '正式替换')
  assert.ok(await page.evaluate(() => Object.keys(localStorage).some(key => key.startsWith('knovia-draft') &&
    JSON.parse(localStorage.getItem(key)).text === '仅保存在本地')))
})

test('offline editors that miss an HTML replacement and a new Yjs save keep their old draft for export', { timeout: 90000 }, async t => {
  const { create, context, browser, baseURL, request } = await testWorkspace(t)
  const author = await browser.newContext({ baseURL, storageState: await context.storageState() })
  const expected = []
  for (const review of [false, true]) {
    for (const collaborative of [true, false]) {
      await t.test((review ? 'review' : 'official') + (collaborative ? ' Yjs' : ' HTML'), async t => {
        const doc = await create('/api/pages', { space: 1, title: '替换保护' })
        const path = '/api/pages/' + doc.id + (review ? '/review/draft' : '')
        const current = async () => (await request.get(path)).json()
        if (review) {
          const policy = await request.put('/api/pages/' + doc.id + '/review', {
            data: { enabled: true, reviewers: [1], expectedSettingsRevision: 0 },
          })
          assert.ok(policy.ok(), await policy.text())
          await create(path)
        }
        async function open(session) {
          const page = await session.newPage()
          t.after(() => page.close())
          page.setDefaultTimeout(6500)
          await page.goto('/?page=' + doc.id)
          if (review) await page.getByRole('button', { name: '打开草稿', exact: true }).click()
          else await page.locator('.mode-switch').click()
          const editor = page.locator('.tiptap[contenteditable=true]')
          await editor.waitFor()
          return { page, editor }
        }
        async function edit(text) {
          const { page, editor } = await open(author)
          const saved = page.waitForResponse(res => res.request().method() === 'PUT' && new URL(res.url()).pathname === path)
          // Set up the other author's replacement in one editor transaction.
          // Check the actual save before releasing the offline client's request.
          assert.ok(await editor.evaluate(({ editor }, text) =>
            editor.chain().selectAll().insertContent(text).run(), text))
          const response = await saved
          assert.ok(response.ok(), await response.text())
          assert.equal(response.request().postDataJSON().body, text)
          assert.equal((await response.json()).body, text)
          await page.close()
        }
        async function replace(text) {
          const prior = await current()
          const updated = await request.put(path, { data: {
            title: prior.title, epoch: prior.epoch, revision: prior.revision, draftId: prior.draftId,
            html: '<p>' + text + '</p>', body: text,
          } })
          assert.ok(updated.ok(), await updated.text())
        }
        if (collaborative) await edit('旧内容')
        else await replace('旧内容')
        const { page, editor } = await open(context)
        await editor.getByText('旧内容').waitFor()
        // Select through the editor's keymap. A cursor update can reset
        // fill()'s DOM-only selection before the browser inserts the text.
        await editor.click()
        await page.keyboard.press('ControlOrMeta+a')
        assert.equal(await page.evaluate(() => getSelection().getRangeAt(0).toString()), '旧内容')
        const text = '未同步' + doc.id
        expected.push(text)
        const release = Promise.withResolvers()
        const sent = page.waitForRequest(req => req.method() === 'PUT' && new URL(req.url()).pathname === path)
        let writes = 0
        await page.route(url => url.pathname === path, async route => {
          if (route.request().method() === 'PUT') writes++
          await release.promise
          await route.continue()
        })
        let reloaded
        try {
          await page.keyboard.insertText(text)
          const pending = (await sent).postDataJSON()
          assert.equal(pending.body, text)
          assert.ok(pending.state)
          assert.equal(await editor.textContent(), text)
          const storageState = await context.storageState()
          const drafts = storageState.origins.find(item => item.origin === baseURL).localStorage
            .filter(item => item.name.startsWith('knovia-draft')).map(item => JSON.parse(item.value))
          assert.equal(drafts.find(draft => draft.state === pending.state)?.text, text)
          reloaded = await browser.newContext({ baseURL, storageState })
          await replace('替换之后')
          await edit('全新正文')
          assert.ok((await current()).state)
        } finally {
          release.resolve()
        }
        const restored = await open(reloaded)
        await editor.getByText('全新正文').waitFor()
        await restored.editor.getByText('全新正文').waitFor()
        await page.waitForTimeout(900)
        assert.equal(await editor.textContent(), '全新正文')
        assert.equal(await restored.editor.textContent(), '全新正文')
        assert.equal(writes, 1)
        assert.equal((await current()).body, '全新正文')
        for (const tab of [page, restored.page]) {
          assert.ok(await tab.evaluate(id => Object.keys(localStorage).some(key => key.startsWith('knovia-draft') &&
            JSON.parse(localStorage.getItem(key)).text === '未同步' + id), doc.id))
        }
      })
    }
  }
  const profile = await context.newPage()
  profile.setDefaultTimeout(6000)
  await profile.goto('/?settings=profile')
  const exporting = profile.waitForEvent('download')
  await profile.getByRole('button', { name: '导出本地草稿' }).click()
  const downloaded = JSON.parse(await readFile(await (await exporting).path(), 'utf8'))
  assert.deepEqual(downloaded.map(item => item.text).sort(), expected.sort())
})
