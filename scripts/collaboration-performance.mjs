// Two local accounts take turns writing to the same document. Invitations
// stay on a test SMTP listener. Never connect to a configured workspace.
import assert from 'node:assert/strict'
import { test } from 'node:test'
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

function distribution(values) {
  const ordered = [...values].sort((a, b) => a - b)
  const middle = Math.floor(ordered.length / 2)
  const median = (ordered[middle] + ordered[Math.floor((ordered.length - 1) / 2)]) / 2
  return { median, p95: ordered[Math.ceil(ordered.length * 0.95) - 1] }
}

test('save and remote visibility for two alternating editors', async t => {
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
  const body = Array.from({ length: paragraphs }, (_, index) =>
    '第' + (index + 1) + '段 在本地创建的性能测试样本，用于比较协作传输和保存时间。')
  const path = '/api/pages/' + doc.id
  const seed = await request.put(path, {
    data: { title: doc.title, html: body.map(p => '<p>' + p + '</p>').join(''), body: body.join('\n') },
  })
  assert.ok(seed.ok())
  const editors = await Promise.all([context, second].map(session => openEditor(session, doc.id)))
  await editors[0].page.locator('.presence').getByText(/作者乙/).waitFor({ timeout: 10000 })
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
    const { requestBodySize: sent, responseBodySize: received } = await echoed.request().sizes()
    // The first change creates the collaborative state from HTML.
    if (i > 0) samples.push({ saveMs, peerMs, sent, received })
  }
  const current = await (await request.get(path)).json()
  assert.ok(current.body === [body[0] + markers, ...body.slice(1)].join('\n'), 'The saved body differs from the inputs')
  for (const { editor } of editors) {
    assert.equal(await editor.evaluate(({ editor }) => editor.state.doc.firstChild.textContent), body[0] + markers)
  }
  console.log(browser.version(), { paragraphs, rounds })
  console.table(Object.fromEntries(Object.keys(samples[0]).map(key => [key, distribution(samples.map(s => s[key]))])))
})
