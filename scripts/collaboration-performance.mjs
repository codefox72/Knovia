// Two local accounts take turns writing to the same document. Invitations
// stay on a test SMTP listener. Never connect to a configured workspace.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFile } from 'node:fs/promises'
import { memberInviter } from '../tests/smtp-inbox.js'
import { testWorkspace } from '../tests/test-workspace.js'
import { inviteSpace } from '../tests/space-access.js'

const rounds = Number(process.env.KNOVIA_PERF_ROUNDS || 30)
const paragraphs = Number(process.env.KNOVIA_PERF_PARAGRAPHS || 1200)
assert.ok(Number.isSafeInteger(rounds) && rounds > 0)
assert.ok(Number.isSafeInteger(paragraphs) && paragraphs > 0)

async function openEditor(session, id) {
  const page = await session.newPage()
  const tools = await session.newCDPSession(page)
  await tools.send('Network.enable')
  await tools.send('Network.emulateNetworkConditions', {
    offline: false, latency: 80, downloadThroughput: 1250000, uploadThroughput: 625000,
  })
  await page.goto('/?page=' + id)
  await page.locator('.mode-switch').click()
  const editor = page.locator('article .tiptap[contenteditable=true]')
  await editor.waitFor()
  assert.equal(await editor.locator(':scope > p').count(), paragraphs)
  return { page, editor }
}

// Chromium omits binary Blob data from its protocol. Playwright can
// therefore report requestBodySize 0 even on a successful, nonempty PUT.
async function uploadSize(request) {
  const length = Number(await request.headerValue('content-length'))
  const measured = (await request.sizes()).requestBodySize
  if (measured > 0 && length > 0) assert.equal(measured, length)
  const size = length || measured
  assert.ok(Number.isSafeInteger(size) && size > 0, 'Cannot measure save upload')
  return size
}

function distribution(values) {
  const ordered = [...values].sort((a, b) => a - b)
  const middle = Math.floor(ordered.length / 2)
  const median = (ordered[middle] + ordered[Math.floor((ordered.length - 1) / 2)]) / 2
  return { median, p95: ordered[Math.ceil(ordered.length * 0.95) - 1] }
}

async function sampleText() {
  if (process.env.KNOVIA_PERF_TEXT !== 'mixed') {
    return Array.from({ length: paragraphs }, (_, index) =>
      '第' + (index + 1) + '段 在本地创建的性能测试样本，用于比较协作传输和保存时间。')
  }
  // Compare both versions with the same set of public documentation files.
  const names = ['workspace', 'deployment', 'architecture', 'notifications', 'development']
    .flatMap(name => [name, name + '.en'])
  const files = await Promise.all(names.map(name => readFile(new URL('../docs/' + name + '.md', import.meta.url), 'utf8')))
  const text = Array.from(files.join(' ').replace(/\s+/gu, ' ').replaceAll('&', '＆').replaceAll('<', '＜').replaceAll('>', '＞'))
  const width = Math.floor(text.length / paragraphs)
  assert.ok(width >= 12, 'Use fewer paragraphs for this collection of documents')
  return Array.from({ length: paragraphs }, (_, i) => text.slice(i * width, (i + 1) * width).join('').trim())
}

const conflict = process.env.KNOVIA_PERF_CONFLICT === '1'
const scenario = conflict ? 'two authors merge, undo and redo' : 'save and remote visibility for two alternating editors'

test(scenario, { timeout: conflict ? 90000 : (rounds + 2) * 60000 }, async t => {
  const { browser, context, request, create, baseURL } = await testWorkspace(t)
  const second = await browser.newContext({ baseURL })
  const credentials = { email: 'second@example.test', password: 'second password' }
  const inviter = await memberInviter(t, request, baseURL)
  const { users } = await inviter.add({ ...credentials, name: '作者乙' })
  assert.ok((await second.request.post('/api/login', { data: credentials })).ok())
  await inviteSpace(request, second.request, 1, users.find(u => u.email === credentials.email).id)
  assert.ok((await request.post('/api/spaces/1/settings', {
    data: { action: 'space', name: '知识库', defaultRole: 'edit' },
  })).ok())
  const doc = await create('/api/pages', { space: 1, title: '协作测试' })
  const body = await sampleText()
  const path = '/api/pages/' + doc.id
  const seed = await request.put(path, {
    data: { title: doc.title, html: body.map(p => '<p>' + p + '</p>').join(''), body: body.join('\n') },
  })
  assert.ok(seed.ok())
  const editors = await Promise.all([context, second].map(session => openEditor(session, doc.id)))
  await editors[0].page.locator('.presence').getByText(/作者乙/).waitFor({ timeout: 10000 })
  if (conflict) {
    assert.ok(paragraphs >= 6, 'The conflict test requires at least six paragraphs')
    return checkConflict(editors, path, request, body)
  }
  const samples = []
  let markers = ''
  for (let i = 0; i <= rounds; i++) {
    const { page, editor } = editors[i % 2]
    const peer = editors[1 - i % 2]
    const mark = '【' + i + '】'
    markers += mark
    await page.bringToFront()
    await editor.locator(':scope > p').first().click()
    // End follows the last visual line and can land in the middle of a
    // wrapped paragraph. Choose the end of the first text block explicitly.
    await editor.evaluate(({ editor }) => editor.commands.setTextSelection(1 + editor.state.doc.firstChild.content.size))
    const saved = page.waitForResponse(r => r.request().method() === 'PUT' && new URL(r.url()).pathname === path)
    const start = performance.now()
    await page.keyboard.insertText(mark)
    const elapsed = () => Math.round(performance.now() - start)
    const visible = peer.page.waitForFunction(mark =>
      document.querySelector('article .tiptap[contenteditable=true] > p')?.textContent.includes(mark),
    mark, { polling: 20, timeout: 15000 }).then(elapsed)
    const echoed = await saved
    assert.ok(echoed.ok())
    const confirmed = echoed.finished().then(elapsed)
    const [saveMs, peerMs] = await Promise.all([confirmed, visible])
    const sent = await uploadSize(echoed.request())
    const { responseBodySize: received } = await echoed.request().sizes()
    // The first change creates the collaborative state from HTML.
    if (i > 0) samples.push({ saveMs, peerMs, sent, received })
  }
  const current = await (await request.get(path)).json()
  assert.ok(current.body === [body[0] + markers, ...body.slice(1)].join('\n'), 'The saved body differs from the inputs')
  for (const { editor } of editors) {
    assert.equal(await editor.evaluate(({ editor }) => editor.state.doc.firstChild.textContent), body[0] + markers)
  }
  console.log(browser.version(), { paragraphs, rounds, distinct: new Set(body).size })
  console.table(Object.fromEntries(Object.keys(samples[0]).map(key => [key, distribution(samples.map(s => s[key]))])))
})

async function checkConflict(editors, path, request, body) {
  // Start from a persisted collaborative state, hold the first author's PUT,
  // then have the other author save a distinct paragraph first.
  const [a, b] = editors
  const target = r => r.request().method() === 'PUT' && new URL(r.url()).pathname === path
  const accepted = user => user.page.waitForResponse(r => target(r) && r.ok())
  async function add({ editor }, n, mark) {
    await editor.evaluate(({ editor }, { n, mark }) => {
      const state = editor.state
      let target
      state.doc.forEach((node, pos, index) => {
        if (index === n) target = pos + 1 + node.content.size
      })
      if (!target) throw Error('missing paragraph')
      editor.commands.setTextSelection(target)
      editor.commands.insertContent(mark)
    }, { n, mark })
  }
  const waitForMark = (peer, mark, present = true) => peer.page.waitForFunction(({ mark, present }) =>
    document.querySelector('article .tiptap[contenteditable=true]')?.editor?.state.doc.textContent.includes(mark) === present,
  { mark, present }, { polling: 35, timeout: 16000 })
  const warm = accepted(a)
  await add(a, 2, '【起始】')
  await (await warm).finished()
  await waitForMark(b, '【起始】')
  // Separate the warmup from edits grouped by the undo manager.
  await new Promise(resolve => setTimeout(resolve, 750))
  const release = Promise.withResolvers()
  const blocked = Promise.withResolvers()
  let sent = false
  await a.page.route('**' + path, async route => {
    if (!sent && route.request().method() === 'PUT') {
      sent = true
      blocked.resolve()
      await release.promise
    }
    await route.continue()
  })
  const rejected = a.page.waitForResponse(r => target(r) && r.status() === 409)
  const merged = accepted(a)
  try {
    await add(a, 0, '【甲改】')
    await blocked.promise
    await add(a, 1, '【甲续】')
    const other = accepted(b)
    await add(b, 5, '【乙改】')
    await (await other).finished()
  } finally {
    release.resolve()
  }
  await rejected
  const save = await merged
  await save.finished()
  console.log('Retried PUT', save.request().headers()['content-encoding'] || 'plain', await uploadSize(save.request()), 'bytes')
  await waitForMark(b, '【甲续】')
  await waitForMark(a, '【乙改】')
  body[0] += '【甲改】'
  body[1] += '【甲续】'
  body[2] += '【起始】'
  body[5] += '【乙改】'
  async function check() {
    const current = await (await request.get(path)).json()
    assert.ok(current.body === body.join('\n'), 'persisted content')
    for (const { editor } of editors) {
      const doc = await editor.evaluate(({ editor }) => editor.state.doc.textContent)
      assert.ok(doc === body.join(''), 'visible content')
    }
  }
  await check()
  const undo = accepted(b)
  assert.ok(await b.editor.evaluate(({ editor }) => editor.commands.undo()))
  await (await undo).finished()
  await waitForMark(a, '【乙改】', false)
  body[5] = body[5].replace('【乙改】', '')
  await check()
  const redo = accepted(b)
  assert.ok(await b.editor.evaluate(({ editor }) => editor.commands.redo()))
  await (await redo).finished()
  await waitForMark(a, '【乙改】')
  body[5] += '【乙改】'
  await check()
  console.log('Conflict, merge, per-user undo/redo and persistence passed')
}
