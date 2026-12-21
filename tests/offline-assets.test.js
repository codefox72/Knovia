import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { enableSharing } from './space-access.js'

for (const basePath of ['', '/wiki']) {
  test('embedded release opens documents, previews and drawings offline at ' + (basePath || '/'),
    { timeout: 90000 }, t => checkOfflineAssets(t, basePath))
}

async function checkOfflineAssets(t, basePath) {
  const { browser, baseURL, context, request, create } = await testWorkspace(t, { basePath })
  const doc = await create(basePath + '/api/pages', { title: '本机预览', space: 1 })
  const url = basePath + '/api/pages/' + doc.id
  const samples = { docx: '文档预览样本', xls: '年度汇总', xlsx: '季度明细', pptx: '演示文稿样本' }
  const links = []
  for (const ext of Object.keys(samples)) {
    const name = 'sample.' + ext
    const buffer = await readFile(new URL('./fixtures/office/' + name, import.meta.url))
    const response = await request.post(url + '/files', {
      multipart: { file: { name, mimeType: 'application/octet-stream', buffer } },
    })
    assert.ok(response.ok(), await response.text())
    links.push(`<a href="${(await response.json()).url}">${name}</a>`)
  }
  const html = '<p>示例文档</p><p>' + links.join(' ') + '</p>' +
    '<div data-kind="math" data-source="x^2"></div><div data-kind="mermaid" data-source="graph TD;A--&gt;B"></div>'
  const saved = await request.put(url, { data: { ...doc, html, body: '示例文档' } })
  assert.ok(saved.ok(), await saved.text())
  await enableSharing(request, basePath)
  const published = await request.put(url + '/share', { data: { descendants: false } })
  assert.ok(published.ok(), await published.text())
  const external = new Set()
  const offline = await browser.newContext({ baseURL, serviceWorkers: 'block', locale: 'zh-CN' })
  // CSP can reject a font before Playwright's request routing sees it.
  await offline.addInitScript(() => {
    window.blockedFontSources = new Set()
    document.addEventListener('securitypolicyviolation', event => {
      if (event.effectiveDirective === 'font-src') window.blockedFontSources.add(new URL(event.blockedURI, location.href).origin)
    })
  })
  offline.on('requestfailed', request => {
    const target = new URL(request.url())
    if (/^https?:$/.test(target.protocol) && target.origin !== baseURL) external.add(target.origin)
  })
  await offline.route('**/*', route => {
    const target = new URL(route.request().url())
    if (!/^https?:$/.test(target.protocol) || target.origin === baseURL) return route.continue()
    external.add(target.origin)
    return route.abort()
  })
  const page = await offline.newPage()
  page.on('websocket', socket => {
    const target = new URL(socket.url())
    if (target.host !== new URL(baseURL).host) external.add(target.origin)
  })
  await page.goto(basePath + '/')
  await page.locator('input[type=password]').first().waitFor()
  await page.goto(basePath + '/share/' + (await published.json()).share.token)
  await page.getByText('示例文档', { exact: true }).first().waitFor()
  await offline.addCookies(await context.cookies())
  await page.goto(basePath + '/?page=' + doc.id)
  await page.locator('.katex').first().waitFor()
  await page.locator('img[alt="Mermaid 图表"]').first().waitFor()

  for (const [ext, text] of Object.entries(samples)) {
    const modal = page.getByRole('dialog', { name: '附件预览' })
    await page.getByRole('link', { name: 'sample.' + ext, exact: true }).click()
    await modal.frameLocator('iframe').getByText(text, { exact: true }).filter({ visible: true }).first().waitFor()
    await modal.getByRole('button', { name: '关闭' }).click()
  }

  const fonts = []
  page.on('response', response => {
    const target = new URL(response.url())
    if (target.pathname.includes('/excalidraw/fonts/') && response.ok()) fonts.push(target.pathname)
  })
  for (const name of ['Draw.io', 'Excalidraw']) {
    await page.goto(basePath + '/?page=' + doc.id)
    await page.locator('.mode-switch').click()
    await page.locator('.prose[contenteditable=true] p').first().click()
    await page.getByRole('button', { name: '插入与排版', exact: true }).click()
    assert.deepEqual(fonts, [], 'drawing fonts stay lazy')
    await page.getByRole('menuitem', { name, exact: true }).click()
    if (name === 'Draw.io') {
      await page.frameLocator('iframe[title="Draw.io 编辑器"]').getByLabel('Rectangle', { exact: true }).first().waitFor()
    } else {
      await page.locator('canvas.interactive').waitFor()
      const counts = await page.evaluate(async () => [
        (await document.fonts.load('16px Excalifont', 'Knovia')).length,
        (await document.fonts.load('16px Xiaolai', '知识')).length,
      ])
      assert.ok(counts.every(Boolean), 'local drawing fonts')
      await page.evaluate(() => document.fonts.ready)
      assert.ok(fonts.some(path => path.startsWith(basePath + '/assets/excalidraw/fonts/Excalifont/')))
      assert.ok(fonts.some(path => path.startsWith(basePath + '/assets/excalidraw/fonts/Xiaolai/')))
      assert.deepEqual(await page.evaluate(() => [...window.blockedFontSources]), [])
    }
  }
  await offline.close()
  assert.deepEqual([...external], [])
}
