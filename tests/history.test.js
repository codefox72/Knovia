import assert from 'node:assert/strict'
import { chooseOption, selectOptions } from './select-controls.js'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

async function historyTab(t) {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-history-vite-'))
  let server
  t.after(async () => {
    await server?.close()
    await rm(cacheDir, { recursive: true, force: true })
  })
  server = await createServer({ configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  await server.listen()
  const url = `http://127.0.0.1:${server.httpServer.address().port}/history-test`
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const tab = await browser.newPage({ viewport: { width: 1280, height: 800 } })
  await tab.route(url, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html lang="zh-CN"></html>' }))
  await tab.goto(url)
  return tab
}

test('version history compares snapshots and restores the selected snapshot', async t => {
  const tab = await historyTab(t)
  await tab.evaluate(async () => {
    await import('/web/style.css')
    const { htmlView } = await import('/web/dom.js')
    const { showVersionHistory } = await import('/web/history.js')
    const filler = '<p>中间保留的段落。</p>'.repeat(90)
    const current = { title: '发布说明', html: `<p>状态已发布。👨‍💻 &lt;img src=broken&gt;</p>${filler}<p>结尾新增</p>`, revision: 9 }
    const versions = [
      { ID: 42, Revision: 7, Created: 1760000000, Author: '作者甲', Title: '发布说明', HTML: `<p><strong>状态待审阅。</strong>👩‍💻</p>${filler}<p>结尾删去</p>` },
      { ID: 35, Revision: 5, Created: 1750000000, Author: '作者乙', Title: '发布草稿', HTML: `<p>状态待修订。👩‍💻</p>${filler}<p>结尾删去</p>` },
    ]
    await showVersionHistory({ page: { writable: true }, current, versions, renderContent: htmlView, onRestore: async id => { window.restoredVersion = id } })
  })

  const history = tab.getByRole('dialog', { name: '版本历史', exact: true })
  const compare = history.getByRole('combobox', { name: '比较版本', exact: true })
  const view = history.getByRole('region', { name: '版本内容' })
  assert.ok((await history.boundingBox()).width >= 1000)
  assert.deepEqual(await history.locator('del').allTextContents(), ['待审阅', '👩‍💻', '删去'])
  assert.deepEqual(await history.locator('ins').allTextContents(), ['已发布', '👨‍💻 <img src=broken>', '新增'])
  assert.equal(await history.locator('img').count(), 0)
  assert.deepEqual(await view.evaluate(node => [...node.childNodes].filter(child => child.nodeType === Node.TEXT_NODE).map(child => child.nodeValue)), [])

  const previousDifference = history.getByRole('button', { name: '上一个差异', exact: true })
  const nextDifference = history.getByRole('button', { name: '下一个差异', exact: true })
  const activeDifference = history.locator('.history-text [aria-current="true"]')
  assert.ok(await previousDifference.isDisabled())
  assert.equal(await nextDifference.textContent(), '')
  await nextDifference.click()
  assert.match(await activeDifference.textContent(), /待审阅已发布/)
  await nextDifference.press('Enter')
  assert.match(await activeDifference.textContent(), /删去新增/)
  assert.equal(await history.getByRole('status').textContent(), '差异 2 / 2')
  assert.ok(await nextDifference.isDisabled())
  assert.ok(await view.evaluate(node => node.scrollTop > 500))
  await previousDifference.click()
  assert.match(await activeDifference.textContent(), /待审阅已发布/)
  assert.ok(await previousDifference.isDisabled())

  await chooseOption(compare, '35')
  assert.equal(await activeDifference.count(), 0)
  assert.ok((await history.locator('del').allTextContents()).join('').includes('草稿'))
  assert.ok((await history.locator('ins').allTextContents()).join('').includes('审阅'))
  await history.getByRole('button', { name: '格式对照', exact: true }).click()
  assert.ok(await nextDifference.isVisible())
  await history.locator('.readonly strong').filter({ hasText: '状态待审阅。' }).waitFor()
  assert.equal(await history.locator('.readonly').count(), 2)

  await tab.setViewportSize({ width: 390, height: 720 })
  const mobile = await history.boundingBox()
  assert.ok(mobile.x >= 0 && mobile.x + mobile.width <= 390)
  await history.getByRole('button', { name: /作者乙/ }).click()
  const olderTargets = await selectOptions(compare)
  assert.equal(await olderTargets.locator('[data-value="35"]').count(), 0)
  await compare.press('Escape')
  await olderTargets.waitFor({ state: 'detached' })
  await history.waitFor()
  await history.getByRole('button', { name: '恢复这个版本', exact: true }).click()
  await history.waitFor({ state: 'hidden' })
  assert.equal(await tab.evaluate(() => window.restoredVersion), 35)
})

test('formatted history marks structural changes and navigates rendered blocks', async t => {
  const tab = await historyTab(t)
  await tab.evaluate(async () => {
    await import('/web/style.css')
    const { htmlView } = await import('/web/dom.js')
    const { highlightCode } = await import('/web/code-highlight.js')
    const { showVersionHistory } = await import('/web/history.js')
    const filler = '<p>保留的段落。</p>'.repeat(90)
    const before = '<p><strong>相同文字</strong></p><p><a href="#old">链接</a></p><p>保留的链接后段落。</p>'
      + '<p>旧段落</p><p>保留的图像前段落。</p><p><img src="/old.png" alt="示意图"></p>'
      + filler + '<table><tr><td>单元格</td></tr></table><p>保留的表后段落。</p>'
      + '<pre><code class="language-plaintext">null</code></pre><p>保留的代码后段落。</p>'
    const after = '<p><em>相同文字</em></p><p><a href="#new">链接</a></p><p>保留的链接后段落。</p>'
      + '<p>保留的图像前段落。</p><p><img src="/new.png" alt="示意图"></p>'
      + filler + '<table><tr><th scope="col">单元格</th></tr></table><p>保留的表后段落。</p>'
      + '<pre><code class="language-json">null</code></pre><p>保留的代码后段落。</p><p>新段落</p>'
    const current = { title: '发布说明', html: after, revision: 9 }
    const versions = [
      { ID: 42, Revision: 7, Created: 1760000000, Author: '作者甲', Title: '发布说明', HTML: before },
      { ID: 38, Revision: 6, Created: 1751000000, Author: '作者乙', Title: '发布说明', HTML: before.replace('language-plaintext', 'language-json') },
      { ID: 35, Revision: 5, Created: 1750000000, Author: '作者乙', Title: '发布说明', HTML: before },
      { ID: 30, Revision: 4, Created: 1740000000, Author: null, Title: null, HTML: null, Body: null },
    ]
    await showVersionHistory({ page: {}, current, versions, renderContent(html) {
      const root = htmlView(html)
      highlightCode(root)
      return root
    } })
  })
  const history = tab.getByRole('dialog', { name: '版本历史', exact: true })
  const compare = history.getByRole('combobox', { name: '比较版本', exact: true })
  await history.getByRole('button', { name: '格式对照', exact: true }).click()

  const before = history.locator('.history-format-change.history-format-before')
  const after = history.locator('.history-format-change.history-format-after')
  assert.deepEqual(await before.allTextContents(), ['相同文字', '链接', '旧段落', '', '单元格', 'null'])
  assert.deepEqual(await after.allTextContents(), ['相同文字', '链接', '', '单元格', 'null', '新段落'])
  assert.equal(await before.locator('strong').textContent(), '相同文字')
  assert.equal(await after.locator('em').textContent(), '相同文字')
  assert.equal(await before.locator('a').getAttribute('href'), '#old')
  assert.equal(await after.locator('a').getAttribute('href'), '#new')
  assert.equal(await before.locator('img').getAttribute('src'), '/old.png')
  assert.equal(await after.locator('img').getAttribute('src'), '/new.png')
  assert.equal(await before.locator('td').textContent(), '单元格')
  assert.equal(await after.locator('th').textContent(), '单元格')
  assert.deepEqual(await history.locator('.history-format-language').allTextContents(), ['纯文本', 'JSON'])
  assert.equal(await before.locator('code').textContent(), 'null')
  assert.equal(await after.locator('code').textContent(), 'null')
  assert.equal(await after.locator('code .hljs-literal').textContent(), 'null')

  const next = history.getByRole('button', { name: '下一个差异', exact: true })
  const previous = history.getByRole('button', { name: '上一个差异', exact: true })
  const active = history.locator('.history-format-change[aria-current="true"]')
  assert.equal(await history.getByRole('status').textContent(), '共 7 处差异')
  await next.click()
  assert.deepEqual(await active.allTextContents(), ['相同文字', '相同文字'])
  for (let i = 0; i < 4; i++) await next.click()
  assert.deepEqual(await active.allTextContents(), ['单元格', '单元格'])
  assert.ok((await history.locator('.history-formatted > section').evaluateAll(panes => panes.map(pane => pane.scrollTop))).every(top => top > 500))
  await next.click()
  assert.deepEqual(await active.allTextContents(), ['null', 'null'])
  await next.click()
  assert.deepEqual(await active.allTextContents(), ['新段落'])
  assert.ok(await next.isDisabled())
  await previous.press('Enter')
  assert.deepEqual(await active.allTextContents(), ['null', 'null'])

  await tab.setViewportSize({ width: 390, height: 720 })
  await history.getByText('共 12 处差异', { exact: true }).waitFor()
  await next.click()
  assert.deepEqual(await active.allTextContents(), ['相同文字'])
  for (let i = 0; i < 6; i++) await next.click()
  assert.equal(await active.locator('em').textContent(), '相同文字')
  await chooseOption(compare, 'preview')
  assert.equal(await next.isVisible(), false)
  assert.equal(await before.count() + await after.count(), 0)
  await history.locator('.readonly strong').waitFor()
  await chooseOption(compare, '35')
  assert.equal(await next.isVisible(), false)
  assert.equal(await before.count() + await after.count(), 0)
  await chooseOption(compare, '30')
  const empty = history.locator('.history-formatted > section').first()
  assert.match(await empty.textContent(), /正文为空/)
  assert.doesNotMatch(await empty.textContent(), /null/)
  await history.getByRole('button', { name: '文字差异', exact: true }).click()
  assert.match(await history.locator('.history-diff-section').first().textContent(), /发布说明/)
  await chooseOption(compare, '38')
  await history.getByText(/文字相同/).waitFor()
  assert.equal(await history.locator('.history-diff-section').count(), 0)
  const view = history.getByRole('region', { name: '版本内容' })
  assert.deepEqual(await view.evaluate(node => [...node.childNodes].filter(child => child.nodeType === Node.TEXT_NODE).map(child => child.nodeValue)), [])
})

test('history attributes the selected comparison interval without assigning individual edits to multiple editors', async t => {
  const tab = await historyTab(t)
  await tab.evaluate(async () => {
    await import('/web/style.css')
    const { htmlView } = await import('/web/dom.js')
    const { showVersionHistory } = await import('/web/history.js')
    const editor = { id: 1, name: '李编辑' }
    const colleague = { id: 2, name: '王编辑' }
    const currentEditors = [{ id: 3, name: '周编辑' }]
    const versions = [
      { ID: 44, Revision: 4, Author: '新版记录人', HTML: '<p>第四版</p>', Editors: [editor, colleague], EditorsComplete: true },
      { ID: 43, Revision: 3, Author: '新版记录人', HTML: '<p>第三版</p>', Editors: [colleague], EditorsComplete: true },
      { ID: 42, Revision: 2, Author: '旧版记录人', HTML: '<p>第二版</p>' },
      { ID: 41, Revision: 1, Author: '基础版记录人', HTML: '<p>第一版</p>' },
    ].map(version => ({ Title: '页名', Created: 1760000000, ...version }))
    const current = { title: '页名', html: '<p>当前版</p>' }
    window.openHistory = options => showVersionHistory({ page: {}, current, versions, currentEditors, currentEditorsComplete: true, renderContent: htmlView, ...options })
    await window.openHistory()
  })

  const history = tab.getByRole('dialog', { name: '版本历史', exact: true })
  const compare = history.getByRole('combobox', { name: '比较版本', exact: true })
  const summary = history.locator('.history-attribution')
  assert.equal(await summary.count(), 1)
  assert.match(await summary.textContent(), /修改者 周编辑/)
  assert.doesNotMatch(await summary.textContent(), /李编辑|王编辑|新版记录人/)
  assert.deepEqual(await history.locator('.history-change').evaluateAll(nodes => nodes.map(node => node.title)), ['修改者 周编辑'])
  await history.getByRole('button', { name: '格式对照' }).click()
  assert.deepEqual(await history.locator('.history-format-change').evaluateAll(nodes => nodes.map(node => node.title)), ['修改者 周编辑', '修改者 周编辑'])

  await chooseOption(compare, '42')
  assert.match(await summary.textContent(), /李编辑、王编辑/)
  assert.doesNotMatch(await summary.textContent(), /周编辑|旧版记录人/)
  assert.match(await summary.textContent(), /无法逐处归属/)
  assert.equal(await history.locator('.history-format-change[title]').count(), 0)
  await chooseOption(compare, '41')
  assert.match(await summary.textContent(), /旧版本记录人 旧版记录人/)
  assert.doesNotMatch(await summary.textContent(), /基础版记录人/)
  assert.match(await summary.textContent(), /部分编辑缺少记录/)

  await chooseOption(compare, 'preview')
  assert.equal(await summary.isVisible(), false)
  await history.getByRole('button', { name: /版本 3/ }).click()
  await chooseOption(compare, 'current')
  assert.match(await summary.textContent(), /李编辑、王编辑、周编辑/)
  await history.getByRole('button', { name: '关闭', exact: true }).click()

  await tab.evaluate(() => window.openHistory({ currentEditorsComplete: false }))
  assert.match(await summary.textContent(), /参与编辑者 周编辑/)
  assert.match(await summary.textContent(), /部分编辑缺少记录/)
  assert.equal(await history.locator('.history-change[title]').count(), 0)
  await history.getByRole('button', { name: '关闭', exact: true }).click()

  await tab.evaluate(() => window.openHistory({ versions: [] }))
  assert.match(await summary.textContent(), /当前参与编辑者 周编辑/)
  await history.getByText(/暂无历史版本/).waitFor()
  assert.equal(await history.getByLabel('比较版本').count(), 0)
})
