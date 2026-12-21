import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('restoring a backup isolates both open editors and saved drafts when IDs are reused', { timeout: 90000 }, async t => {
  const { context, request, create, backup } = await testWorkspace(t, { backupTarget: true })
  const restore = await backup()
  async function addPages(title) {
    const doc = await create('/api/pages', { space: 1, title })
    const reviewed = await create('/api/pages', { space: 1, title })
    const path = '/api/pages/' + reviewed.id + '/review'
    const policy = await request.put(path, { data: { enabled: true, reviewers: [1], expectedSettingsRevision: 0 } })
    assert.equal(policy.status(), 200, await policy.text())
    const { draft } = await create(path + '/draft')
    return [doc.id, reviewed.id, draft.id]
  }
  const ids = await addPages('原页面')
  const paths = ['/api/pages/' + ids[0], '/api/pages/' + ids[1] + '/review/draft']
  async function open(index) {
    const page = await context.newPage()
    page.setDefaultTimeout(8000)
    await page.goto('/?page=' + ids[index])
    if (index) await page.getByRole('button', { name: '打开草稿', exact: true }).click()
    else await page.locator('.mode-switch').click()
    const editor = page.locator('.tiptap[contenteditable=true]')
    await editor.waitFor()
    return { page, editor }
  }
  async function localEdit(index, text) {
    const { page, editor } = await open(index)
    const path = paths[index]
    assert.equal(await editor.textContent(), '')
    const block = route => route.request().method() === 'PUT' ? route.abort() : route.continue()
    await page.route(url => url.pathname === path, block)
    const sent = page.waitForRequest(req => req.method() === 'PUT' && new URL(req.url()).pathname === path)
    await editor.fill(text)
    await sent
    return page
  }
  async function recover() {
    await restore()
    const response = await request.post('/api/login', { data: { email: 'author@example.test', password: 'navigation test password' } })
    assert.equal(response.status(), 200)
    assert.deepEqual(await addPages('恢复后新页面'), ids)
  }
  const drafts = page => page.evaluate(() => Object.keys(localStorage)
    .filter(key => key.startsWith('knovia-draft')).map(key => JSON.parse(localStorage[key]).text).sort())

  const old = await localEdit(0, 'private')
  const review = await localEdit(1, 'review')
  await review.close()
  // Keep the old tab alive while a second tab signs into the restored workspace.
  await old.route('**/api/session', route => route.abort())
  await recover()
  const retry = old.waitForResponse(res => res.request().method() === 'PUT' && new URL(res.url()).pathname === paths[0])
  await old.unrouteAll()
  const retried = await retry
  assert.equal(retried.status(), 404, 'the old tab must not publish after the login cookie changes')
  await old.locator('.tiptap[contenteditable=false]').waitFor()
  assert.equal((await (await request.get(paths[0])).json()).revision, 0)
  assert.deepEqual(await drafts(old), ['private', 'review'])
  await old.close()

  for (const index of [0, 1]) {
    const page = await localEdit(index, 'first' + index)
    await page.close()
  }
  await recover()
  const profile = await context.newPage()
  profile.setDefaultTimeout(8000)
  await profile.goto('/?settings=profile')
  await profile.getByRole('button', { name: '导出本地草稿' }).click()
  await profile.getByText('此浏览器没有未提交的草稿').waitFor()
  await profile.close()
  for (const index of [0, 1]) {
    const { page, editor } = await open(index)
    assert.equal(await editor.textContent(), '')
    const saved = page.waitForResponse(res => res.request().method() === 'PUT' && new URL(res.url()).pathname === paths[index])
    await editor.fill('current')
    assert.equal((await saved).status(), 200)
    assert.equal((await (await request.get(paths[index])).json()).body, 'current')
    await page.reload()
    assert.deepEqual(await drafts(page), ['first0', 'first1', 'private', 'review'])
    await page.close()
  }
})
