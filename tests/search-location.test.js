import assert from 'node:assert/strict'
import { test } from 'node:test'
import { chooseOption } from './select-controls.js'
import { testWorkspace } from './test-workspace.js'

async function save(request, page, html, body) {
  const response = await request.put('/api/pages/' + page.id, { data: { ...page, html, body } })
  assert.equal(response.status(), 200, await response.text())
  return response.json()
}

async function openSearch(context) {
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.goto('/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  const search = tab.getByRole('dialog', { name: '搜索文档' })
  const term = search.getByRole('searchbox', { name: '搜索词' })
  const bar = tab.getByRole('region', { name: '搜索定位' })
  const back = bar.getByRole('button', { name: '返回搜索结果' })
  return { tab, search, term, bar, back }
}

test('body hits use live ranges, reveal collapsed text and restore the keyboard result and filters', { timeout: 60000 }, async t => {
  const { context, request, create } = await testWorkspace(t)
  const target = await create('/api/pages', { space: 1, title: '操作手册' })
  const gap = '<p>内容</p>'.repeat(45)
  const html = gap + '<details><summary>说明</summary><p>指<strong>南</strong></p></details>' +
    gap + '<p>发布</p><p><em>清单</em></p>' + gap + '<pre><code class="language-js">const guide = "指南"</code></pre>'
  const path = '/api/pages/' + target.id
  const saved = await save(request, target, html, '说明 指南 发布\n清单 const guide = "指南"')
  for (let index = 0; index <= 10; index++) {
    const item = index === 0 ? target : await create('/api/pages', { space: 1, title: '指南 发布 清单 ' + index })
    assert.ok((await request.patch('/api/pages/' + item.id, { data: { tags: '培训' } })).ok())
  }
  assert.ok((await request.put('/api/account/preferences', { data: { theme: 'system', fullWidth: true, outline: true } })).ok())
  const { tab, search, term, bar, back } = await openSearch(context)
  await tab.setViewportSize({ width: 340, height: 630 })
  const scope = search.getByRole('combobox', { name: '空间' })
  const tag = search.getByRole('textbox', { name: '标签' })
  const result = search.getByRole('button', { name: target.title })
  const query = '指南 “发布 清单” 指南'
  await chooseOption(scope, 0)
  await tag.fill('培训')
  await term.fill(query)
  await result.waitFor()
  await term.press('ArrowUp')
  const focused = locator => locator.evaluate(el => el === document.activeElement)
  assert.ok(await focused(result))
  const scroll = () => search.locator('.document-search-viewport').evaluate(el => el.scrollTop)
  const before = await scroll()
  assert.ok(before > 0)
  await tab.keyboard.press('Enter')
  await bar.getByText('第 1 处 / 共 3 处').waitFor()
  assert.equal(new URL(tab.url()).search, '?page=' + target.id)
  assert.ok(await tab.locator('.tiptap details').evaluate(el => el.open))
  assert.equal(await tab.locator('.tiptap mark').count(), 0)
  assert.equal(await tab.locator('.side-panel .outline-panel').count(), 0)
  assert.ok(await bar.evaluate(el => el.scrollWidth <= el.clientWidth))
  const visibleMatch = () => tab.evaluate(() => {
    const [range] = CSS.highlights.get('search-current')
    const rect = range.getClientRects()[0]
    return { text: range.toString(), visible: rect.top >= document.querySelector('.page-tools').getBoundingClientRect().bottom &&
      rect.bottom <= innerHeight }
  })
  assert.deepEqual(await visibleMatch(), { text: '指南', visible: true })
  await bar.getByRole('button', { name: '下一处' }).click()
  await bar.getByText('第 2 处 / 共 3 处').waitFor()
  assert.deepEqual(await visibleMatch(), { text: '发布清单', visible: true })
  await bar.getByRole('button', { name: '下一处' }).click()
  assert.deepEqual(await visibleMatch(), { text: '指南', visible: true })
  assert.ok(await tab.evaluate(() => [...CSS.highlights.get('search-current')][0].startContainer.parentElement.closest('pre') !== null))
  await bar.getByRole('button', { name: '下一处' }).click()
  await bar.getByText('第 1 处 / 共 3 处').waitFor()
  await bar.getByRole('button', { name: '上一处' }).click()
  await bar.getByText('第 3 处 / 共 3 处').waitFor()
  const noMarks = () => tab.evaluate(() => !CSS.highlights.has('search-current') && !CSS.highlights.has('search-results'))
  await back.click()
  await result.waitFor()
  assert.ok(await noMarks())
  assert.equal(await term.inputValue(), query)
  assert.equal(await tag.inputValue(), '培训')
  assert.equal(await scope.textContent(), '全部空间')
  assert.ok(await focused(result))
  assert.equal(await scroll(), before)
  await tab.keyboard.press('Enter')
  await bar.waitFor()
  await tab.keyboard.press('Escape')
  await bar.waitFor({ state: 'detached' })
  assert.ok(await noMarks())

  // Browsers without custom highlights still navigate without changing the selection.
  await tab.evaluate(() => Object.defineProperty(window, 'Highlight', { value: undefined }))
  await tab.keyboard.press('Control+k')
  await term.fill(query)
  await result.click()
  await bar.getByText('第 1 处 / 共 3 处').waitFor()
  assert.ok(await tab.evaluate(() => scrollY > 0 && getSelection().isCollapsed))
  await tab.evaluate(() => document.dispatchEvent(new Event('knovia:find-in-page')))
  await bar.waitFor({ state: 'detached' })
  assert.ok(await tab.evaluate(() => !Object.keys(localStorage).some(key => key.startsWith('knovia-draft'))))
  const after = await (await request.get(path)).json()
  for (const key of ['html', 'body', 'state', 'revision']) assert.equal(after[key], saved[key])
})

test('only body matches jump, and changed or missing text is resolved against the opened document', { timeout: 60000 }, async t => {
  const { context, request, create } = await testWorkspace(t)
  const target = await create('/api/pages', { space: 1, title: '操作方法' })
  const saved = await save(request, target, '<p>原有内容</p>', '原有内容')
  const path = '/api/pages/' + target.id
  assert.ok((await request.put(path + '/aliases', { data: { aliases: ['常用功能'] } })).ok())
  const { tab, search, term, bar, back } = await openSearch(context)
  const result = search.getByRole('button', { name: target.title })
  for (const [query, source] of [['常用功能', '页面别名命中'], ['操作', '标题命中']]) {
    await term.fill(query)
    await result.waitFor()
    await term.press('Enter')
    await bar.getByText(source).waitFor()
    assert.ok(await tab.evaluate(() => !CSS.highlights.has('search-current') && scrollY === 0))
    assert.equal(await bar.getByRole('button', { name: '下一处' }).count(), 0)
    await back.click()
    await result.waitFor()
    assert.ok(await term.evaluate(el => document.activeElement === el))
  }
  await term.fill('原有')
  await result.waitFor()
  await save(request, saved, '<p>其他内容</p>', '其他内容')
  await result.click()
  await bar.getByText('内容已更新').waitFor()
  await bar.getByText('正文中未找到匹配内容').waitFor()
  assert.equal(await tab.locator('.tiptap').innerText(), '其他内容')
  await back.click()
  await search.getByText('没有找到匹配的文档').waitFor()
  assert.equal(await result.count(), 0)
  await term.fill('其他')
  await result.click()
  await bar.getByText('第 1 处 / 共 1 处').waitFor()
  const writer = await context.newPage()
  await writer.goto('/?page=' + target.id)
  await writer.getByRole('switch', { name: '编辑模式' }).click()
  await writer.locator('.tiptap[contenteditable=true]').click()
  await writer.keyboard.insertText('和其他记录')
  await bar.getByText('内容已更新').waitFor()
  await bar.getByText('第 1 处 / 共 2 处').waitFor()
  await bar.getByRole('button', { name: '关闭搜索定位' }).click()
  await bar.waitFor({ state: 'detached' })
  assert.ok(await tab.evaluate(() => !CSS.highlights.has('search-current')))
})
