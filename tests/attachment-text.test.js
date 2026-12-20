import assert from 'node:assert/strict'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { testWorkspace } from './test-workspace.js'

test('attachment text shows a located excerpt, rechecks previews and manages the separate index', { timeout: 90000 }, async t => {
  const { context, request, create } = await testWorkspace(t)
  const owner = await create('/api/pages', { space: 1, title: '交付手册' })
  const path = '/api/pages/' + owner.id
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  const links = []
  async function upload(name, buffer) {
    const res = await request.post(path + '/files', { multipart: { file: { name, mimeType: 'application/octet-stream', buffer } } })
    assert.equal(res.status(), 201)
    links.push(`<a href="${(await res.json()).url}">read</a>`)
  }
  await upload('manual.txt', Buffer.from('这是一份需要逐条对照执行的仓库交接和验收流程记录说明书\n\n核对库存 <img src=x>'))
  await upload('old.txt', Buffer.from([0xff, 0x82]))
  const chromium = process.env.KNOVIA_BROWSER !== 'webkit'
  if (chromium) {
    await tab.setContent('<div style="break-after:page">One</div><div>故障转移 Fallback42</div>')
    await upload('guide.pdf', await tab.pdf())
  }
  async function save(html) {
    const page = await (await request.get(path)).json()
    const res = await request.put(path, { data: { ...page, html } })
    assert.equal(res.status(), 200)
  }
  await save('<p>' + links.join(' ') + '</p>')
  const endpoint = '/api/admin/attachment-index'
  for (let i = 0; i < 100; i++) {
    const { success, skipped } = await (await request.get(endpoint)).json()
    if (success + skipped === links.length) break
    await delay(100)
  }
  await tab.setViewportSize({ width: 320, height: 720 })
  await tab.goto('/?space=1')
  await tab.getByRole('button', { name: '导航', exact: true }).waitFor()
  await tab.keyboard.press('Control+k')
  const search = tab.getByRole('dialog', { name: '搜索文档' })
  const term = search.getByRole('searchbox', { name: '搜索词' })
  const result = name => search.getByRole('button', { name, exact: true })
  const preview = search.getByRole('region', { name: '附件预览' })
  await term.fill('库存')
  const manual = result('manual.txt')
  assert.match(await manual.innerText(), /第 3 行/)
  assert.equal(await manual.locator('mark').innerText(), '库存')
  assert.equal(await manual.locator('img').count(), 0)
  assert.ok(await manual.locator('mark').evaluate(mark =>
    mark.getBoundingClientRect().bottom <= mark.parentElement.getBoundingClientRect().bottom + 1), 'hidden match on a narrow screen')
  await manual.click()
  await preview.getByText('库存', { exact: true }).waitFor()
  assert.match(await preview.innerText(), /第 3 行/)
  await preview.getByRole('button', { name: '收起预览' }).click()
  if (chromium) {
    await term.fill('Fallback42')
    const pdf = result('guide.pdf')
    assert.match(await pdf.innerText(), /第 2 页/)
    await pdf.click()
    await preview.getByText('Fallback42', { exact: true }).waitFor()
    assert.match(await preview.innerText(), /第 2 页/)
    if (await tab.evaluate(() => navigator.pdfViewerEnabled !== false)) {
      assert.match(await preview.locator('iframe').getAttribute('src'), /#page=2$/)
    }
    await term.fill('库存')
    await manual.waitFor()
  }
  await manual.click()
  await preview.getByText('库存', { exact: true }).waitFor()
  await preview.getByRole('button', { name: '放大预览' }).click()
  const enlarged = tab.getByRole('dialog', { name: '附件预览' })
  await enlarged.getByText('库存', { exact: true }).waitFor()
  await save('<p>' + links.slice(1).join(' ') + '</p>')
  const loads = []
  tab.on('request', event => { if (event.url().includes('/files/')) loads.push(event.url()) })
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await manual.waitFor({ state: 'detached' })
  await enlarged.waitFor({ state: 'detached' })
  assert.equal(await term.inputValue(), '库存')
  assert.deepEqual(loads, [])
  assert.doesNotMatch(await search.innerText(), /核对库存/)
  await tab.goto('/?settings=attachment-index')
  const panel = tab.getByRole('region', { name: '附件全文检索', exact: true })
  const action = name => panel.getByRole('button', { name, exact: true })
  await panel.getByText('old.txt', { exact: true }).waitFor()
  assert.match(await panel.innerText(), /无法识别编码/)
  await action('重试').click()
  await action('停用全文检索').click()
  await action('启用全文检索').waitFor()
  const limit = panel.getByLabel('单个附件上限（MiB）')
  await limit.fill('4')
  await action('应用并重建').click()
  const confirm = tab.getByRole('dialog', { name: '重建附件索引' })
  await confirm.getByRole('button', { name: '确认重建' }).click()
  await action('停用全文检索').waitFor()
  assert.equal((await (await request.get(endpoint)).json()).maxMiB, 4)
  await action('清空索引').click()
  await tab.getByRole('dialog', { name: '清空附件索引' }).getByRole('button', { name: '确认清空' }).click()
  await action('启用全文检索').waitFor()
  assert.equal((await (await request.get(endpoint)).json()).bytes, 0)
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
})
