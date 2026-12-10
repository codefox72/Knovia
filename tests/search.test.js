import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

test('document search shows paths and matches and opens the keyboard-selected result', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-search-vite-'))
  const server = await createServer({ configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => {
    await server.close()
    await rm(cacheDir, { recursive: true, force: true })
  })
  await server.listen()
  const base = `http://127.0.0.1:${server.httpServer.address().port}`
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: base, viewport: { width: 390, height: 740 } })
  page.setDefaultTimeout(5000)

  const updated = 1796806800
  const first = { id: 2, space: 1, parent: 1, updated, title: '发布 [指南]', body: '正文 '.repeat(28) + '包含 [指南] 和 <img src=x> 示例。' }
  const second = { id: 3, space: 2, parent: 0, updated, title: '发布清单', body: '补充 [指南] 的验收列表。', tags: '发布' }
  const spaces = [{ id: 1, name: '工程文档', writable: true }, { id: 2, name: '项目归档', writable: true }]
  let releaseEarlier
  const earlier = new Promise(resolve => { releaseEarlier = resolve })
  let finishEarlier
  const earlierFinished = new Promise(resolve => { finishEarlier = resolve })
  t.after(releaseEarlier)
  const requests = []
  await page.route('**/api/**', async route => {
    const { pathname, searchParams } = new URL(route.request().url())
    let json
    if (pathname === '/api/session') json = { ready: true, user: { id: 1, name: '作者', admin: true } }
    else if (pathname === '/api/spaces') json = spaces
    else if (pathname === '/api/pages') json = searchParams.get('space') === '1' ? [{ id: 1, title: '操作手册', space: 1, updated }, first] : [second]
    else if (pathname === '/api/pages/3') json = { ...second, html: '<p>已打开页面</p>', revision: 0 }
    else if (pathname === '/api/search') {
      const q = searchParams.get('q')
      requests.push(Object.fromEntries(searchParams))
      if (q === '过期请求') {
        await earlier
        return route.fulfill({ json: [{ ...first, title: '过期页面' }] }).catch(() => {}).finally(finishEarlier)
      }
      json = q === '[指南]' ? (searchParams.get('space') === '0' ? [first, second] : [first]) : []
    } else json = []
    return route.fulfill({ json })
  })

  await page.goto('/')
  await page.getByRole('heading', { name: '工程文档', exact: true }).waitFor()
  await page.getByRole('button', { name: '导航', exact: true }).click()
  const menu = page.getByRole('navigation', { name: 'Knovia 菜单', exact: true })
  await menu.getByRole('button', { name: '搜索文档', exact: true }).click()
  const search = page.getByRole('dialog', { name: '搜索文档' })
  const term = search.getByRole('searchbox', { name: '搜索词' })
  await term.waitFor()
  await Promise.all([
    page.waitForRequest(request => new URL(request.url()).searchParams.get('q') === '过期请求'), term.fill('过期请求'),
  ])
  await term.fill('[指南]')
  const results = search.getByRole('list', { name: '文档结果' })
  const firstResult = results.getByRole('button', { name: first.title, exact: true })
  await firstResult.waitFor()
  releaseEarlier()
  await earlierFinished
  assert.match(await firstResult.innerText(), /工程文档\s*[›/]\s*操作手册/)
  assert.deepEqual(await firstResult.locator('mark').allTextContents(), ['[指南]', '[指南]'])
  assert.equal(await firstResult.locator('img').count(), 0)
  assert.equal(await results.getByRole('button', { name: '过期页面' }).count(), 0)

  const scope = search.getByRole('combobox', { name: '空间', exact: true })
  await scope.press('ArrowDown')
  const options = search.getByRole('listbox', { name: '空间', exact: true })
  await options.getByRole('option', { name: '全部空间', exact: true }).waitFor()
  await scope.press('Escape')
  await options.waitFor({ state: 'detached' })
  await search.waitFor()
  await scope.press('ArrowDown')
  await scope.press('Home')
  await scope.press('Enter')
  assert.equal(await scope.textContent(), '全部空间')
  await search.getByRole('textbox', { name: '标签', exact: true }).fill('发布')
  const secondResult = results.getByRole('button', { name: second.title, exact: true })
  await secondResult.waitFor()
  assert.deepEqual(requests.at(-1), { q: '[指南]', space: '0', tag: '发布' })
  assert.match(await secondResult.innerText(), /项目归档/)
  const bounds = await search.boundingBox()
  assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 390)
  await term.press('ArrowDown')
  assert.ok(await firstResult.evaluate(node => node === document.activeElement))
  await page.keyboard.press('ArrowDown')
  assert.ok(await secondResult.evaluate(node => node === document.activeElement))
  await page.keyboard.press('Enter')
  await page.waitForURL(url => url.searchParams.get('page') === '3')
  await search.waitFor({ state: 'hidden' })
  const title = page.getByRole('textbox', { name: '页面标题', exact: true })
  await title.waitFor()
  assert.equal(await title.inputValue(), second.title)
  await page.keyboard.press('Control+k')
  await search.waitFor()
  await term.fill('清空前的搜索')
  await search.getByRole('button', { name: '清空搜索词' }).click()
  assert.equal(await term.inputValue(), '')
  await term.fill('退出前的搜索')
  await page.keyboard.press('Escape')
  await search.waitFor({ state: 'hidden' })
})
