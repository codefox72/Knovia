import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { enableSharing } from './space-access.js'

test('paragraph links survive edits, identify repeated headings, and stay inside the authorized view', { timeout: 55000 }, async t => {
  const { browser, context, request, create, baseURL } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '定位' })
  const path = '/api/pages/' + doc.id
  const body = '<h2>重复</h2><p>开头</p>' + '<p>前文</p>'.repeat(18) +
    '<h2>重复</h2><p>原始段落</p><p>待删除</p>' + '<p>下文</p>'.repeat(20)
  const stored = await (await request.put(path, { data: { title: doc.title, html: body } })).json()
  await enableSharing(request)
  const { share } = await (await request.put(path + '/share', { data: { descendants: false } })).json()
  const page = await context.newPage()
  const guest = await browser.newPage({ baseURL })
  const errors = []
  for (const tab of [page, guest]) {
    tab.setDefaultTimeout(6000)
    tab.on('pageerror', error => errors.push(error.message))
    await tab.addInitScript(() => Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: text => { window.copied = text } },
    }))
  }
  async function copy(tab, block) {
    await tab.evaluate(() => { window.copied = null })
    await block.hover()
    await tab.locator('.block-link-trigger').click()
    await tab.getByRole('menuitem', { name: '复制定位链接' }).click()
    await tab.waitForFunction(() => window.copied)
    const link = new URL(await tab.evaluate(() => window.copied))
    assert.match(link.searchParams.get('block'), /^kb-[a-f0-9]{32}$/)
    return link.href
  }
  async function verify(tab, href, text, selector = '.tiptap') {
    await tab.goto(href)
    const highlighted = tab.locator(selector + ' .block-link-target')
    await highlighted.waitFor()
    assert.equal(await highlighted.textContent(), text)
    assert.equal(await highlighted.evaluate(el => {
      const rect = el.getBoundingClientRect()
      const bottom = document.querySelector('.page-tools')?.getBoundingClientRect().bottom || 0
      return rect.top >= bottom && rect.top < innerHeight
    }), true)
  }
  const url = '/?page=' + doc.id
  await page.goto(url)
  const editor = page.locator('.tiptap')
  const heading = await copy(page, editor.locator('h2').last())
  const first = await copy(page, editor.locator('h2').first())
  const paragraph = await copy(page, editor.getByText('原始段落'))
  const deleted = await copy(page, editor.getByText('待删除'))
  assert.notEqual(first, heading)
  assert.ok(heading.startsWith(baseURL + url + '&block='))
  await verify(page, heading, '重复')
  assert.equal(await editor.locator('h2').last().evaluate(x => x.classList.contains('block-link-target')), true)
  await page.locator('.tree-link[aria-current]').click()
  await page.waitForURL(url)
  await page.goBack()
  await editor.locator('h2.block-link-target').waitFor()
  const shareURL = baseURL + '/share/' + share.token
  await guest.goto(paragraph)
  await guest.getByRole('button', { name: '登录', exact: true }).waitFor()
  assert.equal(await guest.locator('.tiptap').count(), 0)
  await guest.goto(shareURL)
  const scoped = await copy(guest, guest.getByText('原始段落'))
  assert.equal(scoped, shareURL + '?block=' + new URL(paragraph).searchParams.get('block'))
  await verify(guest, scoped, '原始段落', '.public-document')
  await guest.setViewportSize({ width: 390, height: 780 })
  await guest.getByText('原始段落').click()
  await guest.getByRole('button', { name: '更多', exact: true }).click()
  await guest.getByRole('menuitem', { name: '复制定位链接' }).click()
  assert.equal(await guest.evaluate(() => window.copied), scoped)
  const read = await (await request.get(path)).json()
  assert.deepEqual([read.revision, read.html, read.state], [stored.revision, body, stored.state])

  await page.locator('.mode-switch').click()
  await page.locator('.tiptap[contenteditable=true]').waitFor()
  const saved = async action => {
    const response = page.waitForResponse(r => r.url().endsWith(path) && r.request().method() === 'PUT' && r.ok())
    await action()
    await response
    await page.locator('.save-status').filter({ hasText: '已保存' }).waitFor()
  }
  await saved(() => page.locator('.page-title').fill('只改页名'))
  assert.equal(await editor.locator('h2').last().getAttribute('data-knovia-block'), new URL(heading).searchParams.get('block'))
  await saved(() => editor.evaluate(({ editor }) => {
    editor.commands.insertContentAt(editor.state.doc.children.slice(0, 20).reduce((pos, node) => pos + node.nodeSize, 1), '修改')
  }))
  const blockID = node => node.getAttribute('data-knovia-block')
  const modified = editor.getByText('修改重复')
  assert.equal(await blockID(modified), new URL(heading).searchParams.get('block'))
  const original = new URL(paragraph).searchParams.get('block')
  assert.equal(await blockID(editor.getByText('原始段落')), original)
  await saved(() => editor.evaluate(({ editor }) => {
    let pos
    editor.state.doc.descendants((node, n) => { if (node.isTextblock && node.textContent === '原始段落') pos = n })
    editor.chain().setTextSelection(pos + 3).splitBlock().run()
  }))
  const split = await copy(page, editor.getByText('段落', { exact: true }))
  assert.notEqual(split, paragraph)
  assert.equal(await blockID(editor.getByText('原始', { exact: true })), original)
  await saved(() => editor.evaluate(({ editor }) => {
    let pos
    editor.state.doc.descendants((node, n) => { if (node.isTextblock && node.textContent === '段落') pos = n })
    editor.view.dispatch(editor.state.tr.join(pos))
  }))
  await saved(() => editor.evaluate(({ editor }) => {
    let pos
    editor.state.doc.descendants((node, n) => { if (node.isTextblock && node.textContent === '待删除') pos = n })
    editor.view.dispatch(editor.state.tr.delete(pos, pos + editor.state.doc.nodeAt(pos).nodeSize))
  }))
  await verify(page, heading, '修改重复')
  await verify(page, split, '原始段落')
  await verify(guest, scoped, '原始段落', '.public-document')
  await page.goto(deleted)
  await page.getByText('原段落已变更', { exact: true }).waitFor()
  assert.equal(await editor.locator('.block-link-target').count(), 0)
  await page.setViewportSize({ width: 390, height: 780 })
  await editor.getByText('原始段落').click()
  await page.locator('.mobile-document-more').click()
  await page.getByRole('button', { name: '阅读与收藏' }).click()
  await page.getByRole('button', { name: '复制定位链接' }).click()
  assert.equal(await page.evaluate(() => window.copied), paragraph)
  assert.ok((await request.put('/api/account/preferences', { data: { theme: 'system', editMode: true, toolbar: true, outline: true } })).ok())
  await verify(page, paragraph, '原始段落')
  assert.equal(await page.locator('.side-panel .outline-panel').count(), 0)
  assert.ok(await page.evaluate(() => !Object.keys(localStorage).some(key => key.startsWith('knovia-draft'))))
  await page.setViewportSize({ width: 1250, height: 800 })
  await page.locator('.source-toggle').click()
  const markdown = page.locator('.source-text')
  await markdown.waitFor()
  assert.equal(await markdown.getAttribute('aria-readonly'), 'false')
  await markdown.fill('原始段落\n\n改写正文')
  await page.getByText('源码已保存', { exact: true }).waitFor()
  await verify(page, paragraph, '原始段落')
  await page.goto(heading)
  await page.getByText('原段落已变更', { exact: true }).waitFor()
  assert.equal((await request.delete('/api/spaces/1/shares/' + share.id)).ok(), true)
  await guest.goto(scoped)
  assert.equal(await guest.locator('.block-link-target').count(), 0)
  assert.deepEqual(errors, [])
})

test('undo of the first edit retains the link of a legacy paragraph ending before a heading', async t => {
  const { context, request, create } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '初次编辑' })
  const path = '/api/pages/' + doc.id
  const initial = await (await request.put(path, { data: { title: doc.title, html: '<p>开头</p><h2>末尾</h2>' } })).json()
  const { blockSeed } = await (await request.get(path)).json()
  const id = 'kb-' + blockSeed.slice(0, 16) + '0000000100000000'
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  const url = '/?page=' + doc.id + '&block=' + id
  await page.goto(url)
  const editor = page.locator('.tiptap')
  await editor.waitFor()
  await page.locator('.mode-switch').click()
  await page.locator('.tiptap[contenteditable=true]').waitFor()
  assert.equal((await (await request.get(path)).json()).revision, initial.revision)
  const save = async action => {
    const saved = page.waitForResponse(r => r.request().method() === 'PUT' && r.url().endsWith(path) && r.ok())
    await editor.evaluate(action)
    await saved
  }
  await save(({ editor }) => editor.commands.insertContentAt(1, '新'))
  await save(({ editor }) => editor.commands.undo())
  assert.equal(await editor.locator('p').first().textContent(), '开头')
  await page.goto('/?space=1')
  await page.goto(url)
  assert.equal(await page.locator('.tiptap .block-link-target').textContent(), '开头')
})

test('paragraph menu stays outside the text and remains reachable across the gutter', async t => {
  const { browser, context, request, create, baseURL } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '段落边距' })
  const path = '/api/pages/' + doc.id
  const html = '<h2>标题</h2><p>正文</p><ul><li><p>列表</p></li></ul><blockquote><p>引用</p></blockquote>' +
    '<table><tbody><tr><td><p>前一列</p></td><td><p>后一列</p></td></tr></tbody></table>'
  assert.ok((await request.put(path, { data: { title: doc.title, html } })).ok())
  await enableSharing(request)
  const { share } = await (await request.put(path + '/share', { data: { descendants: false } })).json()
  const page = await context.newPage()
  const guest = await browser.newPage({ baseURL })
  async function check(tab, selector) {
    const prose = tab.locator(selector)
    const trigger = tab.locator('.block-link-trigger')
    const edge = await tab.evaluate(() => document.querySelector('.sidebar-resizer')?.getBoundingClientRect().right || 0)
    for (const text of ['标题', '正文', '列表', '引用', '后一列']) {
      const block = prose.getByText(text, { exact: true })
      await block.hover()
      const cell = text === '后一列' ? await block.locator('..').boundingBox() : null
      const bounds = await (cell ? block : prose).boundingBox()
      const menu = await trigger.boundingBox()
      assert.ok(menu && menu.x >= (cell ? cell.x + 1 : edge) && menu.x + menu.width < bounds.x,
        text + ' ' + JSON.stringify({ menu, bounds, cell }))
      assert.ok(await block.evaluate(node => {
        const range = document.createRange()
        range.setStart(node.firstChild, 0)
        range.setEnd(node.firstChild, 1)
        const box = range.getBoundingClientRect()
        return node.contains(document.elementFromPoint(box.left + 1, box.top + box.height / 2))
      }))
    }
    await prose.getByText('正文', { exact: true }).hover()
    const menu = await trigger.boundingBox()
    const y = menu.y + menu.height / 2
    const left = (await prose.boundingBox()).x
    await tab.mouse.move(left + 1, y)
    assert.equal(await trigger.evaluate(node => node.matches(':hover')), false)
    await tab.mouse.move(left - 1, y)
    assert.ok(await trigger.isVisible())
    await tab.mouse.move(menu.x + menu.width / 2, y)
    assert.ok(await trigger.evaluate(node => node.matches(':hover')))
    await tab.mouse.down()
    await tab.mouse.up()
    await tab.getByRole('menuitem', { name: '复制定位链接' }).waitFor()
    await tab.keyboard.press('Escape')
  }
  for (const tab of [page, guest]) tab.setDefaultTimeout(6000)
  await page.goto('/?page=' + doc.id)
  await check(page, '.tiptap')
  await page.locator('.mode-switch').click()
  await page.locator('.tiptap[contenteditable=true]').waitFor()
  await page.setViewportSize({ width: 501, height: 900 })
  await check(page, '.tiptap')
  await guest.setViewportSize({ width: 501, height: 900 })
  await guest.goto('/share/' + share.token)
  await check(guest, '.public-document .prose')
})

test('crossing from a second table cell to the paragraph menu copies that cell', async t => {
  const { browser, context, request, create, baseURL } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '单元格定位' })
  const path = '/api/pages/' + doc.id
  const html = '<table><tbody><tr><td><p>第一列</p></td><td><p>第二列</p></td></tr></tbody></table>'
  assert.ok((await request.put(path, { data: { title: doc.title, html } })).ok())
  await enableSharing(request)
  const { share } = await (await request.put(path + '/share', { data: { descendants: false } })).json()
  const page = await context.newPage()
  const guest = await browser.newPage({ baseURL })
  for (const tab of [page, guest]) {
    tab.setDefaultTimeout(6000)
    await tab.addInitScript(() => Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: text => { window.copied = text } },
    }))
    await tab.goto(tab === page ? '/?page=' + doc.id : '/share/' + share.token)
    await tab.locator('.prose td p').filter({ hasText: '第二列' }).hover()
    const menu = await tab.locator('.block-link-trigger').boundingBox()
    await tab.mouse.move(menu.x + menu.width / 2, menu.y + menu.height / 2, { steps: 24 })
    await tab.mouse.down()
    await tab.mouse.up()
    await tab.getByRole('menuitem', { name: '复制定位链接' }).click()
    await tab.waitForFunction(() => window.copied)
    await tab.goto(await tab.evaluate(() => window.copied))
    assert.equal(await tab.locator('.prose td .block-link-target').textContent(), '第二列')
  }
})

test('a table header menu follows its cell during horizontal scrolling in edit mode', async t => {
  const { context, request, create } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '宽表格' })
  const html = '<table><tbody><tr><th><p>第一列</p></th><th><p>第二列多行内容</p></th>' +
    '<th><p>其余列</p></th>'.repeat(8) + '</tr></tbody></table>'
  assert.ok((await request.put('/api/pages/' + doc.id, { data: { title: doc.title, html } })).ok())
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.setViewportSize({ width: 501, height: 900 })
  await page.goto('/?page=' + doc.id)
  await page.locator('.mode-switch').click()
  await page.locator('.tiptap[contenteditable=true]').waitFor()
  const cell = page.locator('.tiptap th').nth(1)
  const block = cell.locator('p')
  const before = await block.boundingBox()
  await block.hover()
  const trigger = page.locator('.block-link-trigger')
  const menu = await trigger.boundingBox()
  assert.deepEqual(await block.boundingBox(), before)
  assert.ok(before.height > menu.height * 2)
  const frame = page.locator('.tiptap .tableWrapper')
  const scroll = x => frame.evaluate((node, offset) => new Promise(resolve => {
    node.scrollLeft = offset
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()))
  }), x)
  await scroll(12)
  const after = await trigger.boundingBox()
  assert.equal(after.x, menu.x - 12)
  assert.ok(after.x > (await cell.boundingBox()).x)
  assert.ok(after.x + after.width < (await block.boundingBox()).x)
  // Stay over the cell padding, away from paragraphs moving under the cursor.
  const bounds = await cell.boundingBox()
  await page.mouse.move(bounds.x + 5, bounds.y + 2)
  await scroll(12 + bounds.x - (await frame.boundingBox()).x + 15)
  assert.equal(await trigger.isVisible(), false)
  await scroll(0)
  assert.deepEqual(await trigger.boundingBox(), menu)
})
