import { chineseInterface } from './language.js'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

test('page link picker preserves the caret, stores only automatic IDs and honors current title access', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-page-links-'))
  const server = await createServer({ plugins: [chineseInterface], configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => { await server.close(); await rm(cacheDir, { recursive: true, force: true }) })
  await server.listen()
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: `http://127.0.0.1:${server.httpServer.address().port}` })
  page.setDefaultTimeout(7000)
  const space = { id: 3, name: '工程空间' }
  let source = { id: 1, space: 3, title: '说明', writable: true, revision: 1, epoch: 1, html: '<p>前后</p>' }
  const targets = [2, 3].map((id, i) => ({ id, space: 3, title: '计划', path: [space.name, ['北区', '南区'][i]] }))
  let titles = { 2: '计划', 3: '计划' }
  let draft = { ...source, draftId: 8, title: '审阅草稿', html: '<p>一二</p>' }
  const checkedInSource = '前[作者说明](/?page=3)后[](/?page=2)'
  let search, saved = 0
  await page.route('**/api/**', async route => {
    const { pathname, searchParams } = new URL(route.request().url())
    let json = []
    if (pathname === '/api/session') json = { ready: true, user: { id: 1, name: '作者' } }
    if (pathname === '/api/spaces') json = [space]
    if (pathname === '/api/pages') json = [source, ...targets]
    if (pathname === '/api/account/preferences') json = { editMode: true }
    if (pathname === '/api/pages/1') {
      if (route.request().method() === 'PUT') { source = { ...source, ...route.request().postDataJSON(), revision: source.revision + 1 }; saved++ }
      json = source
    }
    if (pathname === '/api/pages/1/export') return route.fulfill({ body: checkedInSource })
    if (pathname === '/api/pages/1/review') json = { enabled: true, hasDraft: true, draft: { id: 8, canEdit: true, state: 'draft', author: { id: 1, name: '作者' } } }
    if (pathname === '/api/pages/1/review/draft') {
      if (route.request().method() === 'PUT') draft = { ...draft, ...route.request().postDataJSON(), revision: draft.revision + 1 }
      json = draft
    }
    if (pathname === '/api/search') { search = searchParams; json = targets.filter(row => row.title.includes(search.get('q'))) }
    if (pathname === '/api/page-link-titles') json = titles
    await route.fulfill({ json })
  })
  await page.goto('/?page=1')
  const body = page.locator('.document .tiptap')
  await body.waitFor()
  async function fromMenu() {
    await page.getByRole('button', { name: '更多', exact: true }).click()
    await page.getByRole('menuitem', { name: '插入页面链接', exact: true }).click()
  }
  const picker = page.getByRole('dialog', { name: '插入页面链接', exact: true })
  const query = picker.getByRole('combobox')
  await fromMenu()
  await picker.getByRole('option', { name: /计划.*北区/ }).click()
  await body.getByRole('link', { name: '计划', exact: true }).waitFor()
  assert.equal((await body.innerText()).trim(), '前后计划')
  await body.evaluate(node => { node.focus(); getSelection().collapse(node.querySelector('p').firstChild, 1) })
  await page.keyboard.type('[[')
  assert.equal((await body.innerText()).trim(), '前[[后计划')
  await query.fill('计划')
  await picker.getByRole('option', { name: /计划.*北区/ }).waitFor()
  assert.equal(search.get('space'), '3')
  assert.equal(search.get('titleOnly'), '1')
  await query.press('ArrowDown')
  await query.dispatchEvent('keydown', { key: 'Enter', isComposing: true })
  assert.equal(await picker.isVisible(), true)
  await picker.getByLabel('显示文字（可选）').fill('作者说明')
  const saveCustomLink = page.waitForResponse(response => response.request().method() === 'PUT' && response.url().endsWith('/api/pages/1') && response.request().postDataJSON().html.includes('作者说明'))
  await picker.getByLabel('显示文字（可选）').press('Enter')
  await body.getByRole('link', { name: '作者说明' }).waitFor()
  assert.equal((await body.innerText()).trim(), '前作者说明后计划')
  assert.equal(await body.getByRole('link', { name: '作者说明' }).getAttribute('href'), '/?page=3')
  for (const name of ['作者说明', '计划']) {
    assert.equal(await body.getByRole('link', { name, exact: true }).getAttribute('target'), null)
  }
  await saveCustomLink
  assert.ok(saved > 0)
  assert.match(source.html, /<span data-page-ref="2"><\/span>/)
  assert.doesNotMatch(source.html + source.body, /计划/)
  titles = { 2: '已改名' }
  await page.reload()
  await body.getByRole('link', { name: '已改名' }).waitFor()
  assert.equal(await body.getByText('作者说明', { exact: true }).getAttribute('href'), null)
  titles = {}
  await page.reload()
  await body.getByText('页面不可访问', { exact: true }).waitFor()
  assert.equal(await body.getByRole('link').count(), 0)

  await page.getByRole('button', { name: '源码模式' }).click()
  const sourceText = page.getByRole('textbox', { name: 'Markdown 源码' })
  await sourceText.waitFor()
  assert.equal(await sourceText.getAttribute('aria-readonly'), 'false')
  const saveSource = page.waitForResponse(response => response.request().method() === 'PUT' && response.url().endsWith('/api/pages/1'))
  await sourceText.fill('新增' + checkedInSource)
  await saveSource
  assert.match(source.html, /新增前/)
  assert.match(source.html, /<span data-page-ref="2"><\/span>/)

  source.reviewEnabled = true
  titles = { 3: '目标' }
  await page.reload()
  await page.getByRole('button', { name: '打开草稿' }).click()
  const draftDialog = page.getByRole('dialog', { name: '页面审阅' })
  const draftBody = draftDialog.locator('.tiptap')
  await draftBody.evaluate(node => { node.focus(); getSelection().collapse(node.querySelector('p').firstChild, 1) })
  await draftDialog.getByRole('button', { name: '更多', exact: true }).click()
  await draftDialog.getByRole('menuitem', { name: '插入页面链接' }).click()
  const saveDraft = page.waitForResponse(response => response.request().method() === 'PUT' && response.url().includes('/review/draft'))
  await picker.getByRole('option', { name: /南区/ }).click()
  await draftBody.getByRole('link', { name: '目标' }).waitFor()
  assert.equal((await draftBody.innerText()).trim(), '一目标二')
  const closeDraft = draftDialog.getByRole('button', { name: '返回正式页' })
  await closeDraft.click()
  await saveDraft
  assert.match(draft.html, /一<span data-page-ref="3"><\/span>二/)
  assert.doesNotMatch(source.html, /data-page-ref="3"/)

  await page.route('**/page-link-prefix', route => route.fulfill({ contentType: 'text/html', body: '<html lang="zh-CN"><base href="/notes/">' }))
  await page.goto('/page-link-prefix')
  const urls = await page.evaluate(async () => {
    const { internalPageLink, configurePageLinkOrigin } = await import('/web/page-link-routes.js')
    configurePageLinkOrigin('https://kb.example.test')
    return [location.origin + '/notes/?page=2#section', 'https://kb.example.test:443/notes?page=2',
      'https://elsewhere.test/notes/?page=2', 'https://kb.example.test/?page=2', 'http://kb.example.test/notes/?page=2'].map(internalPageLink)
  })
  assert.deepEqual(urls, [{ id: '2', href: '/notes/?page=2#section' }, { id: '2', href: '/notes/?page=2' }, null, null, null])

})
