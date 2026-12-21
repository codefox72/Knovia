import { chineseInterface } from './language.js'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

test('attachment drawers follow the displayed version and dropped files survive remote edits and retry', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-attachments-'))
  const server = await createServer({ plugins: [chineseInterface], configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => { await server.close(); await rm(cacheDir, { recursive: true, force: true }) })
  await server.listen()
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const context = await browser.newContext({ baseURL: server.resolvedUrls.local[0], viewport: { width: 1440, height: 900 } })
  const first = await context.newPage()
  const second = await context.newPage()
  const limit = 256 * 1024
  const files = ['first.png', 'retry.txt', 'last.pdf', 'old.markdown', '归档.zip', '归档.7z', '归档.rar'].map((name, i) => ({
    id: String(i + 1).repeat(64), name, mime: ['image/png', 'text/plain', 'application/pdf', 'text/markdown', 'application/zip', 'application/x-7z-compressed', 'application/x-rar-compressed'][i],
    preview: ['image', 'text', 'pdf', 'markdown', 'zip', 'archive', 'archive'][i], size: i === 3 ? limit + 2 : 100,
  }))
  const imageSource = new URL('../public/assets/knovia-512.png', import.meta.url)
  await context.route('**/files/' + files[0].id + '*', route => route.fulfill({ path: imageSource.pathname, contentType: 'image/png' }))
  await context.route('**/files/' + files[1].id + '?preview=1', route => route.fulfill({
    body: Buffer.concat([Buffer.from([0xd6, 0xd0, 0xce, 0xc4]), Buffer.from('\n  <b>TXT</b>')]), contentType: 'text/plain',
  }))
  const markdown = Buffer.from('# 历史说明\n\n- **待办**\n\n[参考资料](https://example.org/docs) [站内文档](/?page=2)\n\n<script>throw Error("不应执行")</script>\n\n')
  await context.route('**/files/' + files[3].id + '?preview=1', async route => {
    assert.equal(route.request().headers().range, `bytes=0-${limit - 1}`)
    await route.fulfill({ status: 206, contentType: 'text/plain', body: Buffer.concat([
      markdown, Buffer.alloc(limit - markdown.length - 1, 0x61), Buffer.from([0xe4]),
    ]) })
  })
  let current = { id: 1, title: '附件版本', space: 1, writable: true, abilities: ['history','upload','edit'], revision: 1, epoch: 0, html: '<h2>标题</h2><p>LEFT RIGHT</p><p>末段</p>' }
  const old = { ID: 8, Revision: 0, Created: 1, Title: current.title,
    HTML: `<p><a href="/files/${files[3].id}">历史附件</a><a href="/files/${files[3].id}">同一文件</a>${files.slice(4).map(file => `<a href="/files/${file.id}">${file.name}</a>`).join('')}</p>` }
  let releaseFirst, releaseLast
  const firstUpload = new Promise(resolve => { releaseFirst = resolve })
  const lastUpload = new Promise(resolve => { releaseLast = resolve })
  let failed = false
  let directory = [
    { name: '交付/文档/说明.txt', size: 1024 },
    { name: '交付/', directory: true, size: 0 },
    { name: '空目录/', directory: true, size: 0 },
    { name: '子包.zip', size: 500 },
    { rawName: Buffer.from([0xd6, 0xd0, 0xce, 0xc4, 0x2e, 0x6d, 0x64]).toString('base64'), size: 0 },
  ]
  await context.route('**/api/**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    let json = []
    if (path === '/api/session') json = { ready: true, user: { id: 1, name: '作者' } }
    if (path === '/api/spaces') json = [{ id: 1, name: '项目' }]
    if (path === '/api/pages') json = [current]
    if (path === '/api/account/preferences') json = { theme: 'system', fullWidth: true, editMode: true, outline: true }
    if (path === '/api/pages/1') {
      if (req.method() === 'PUT') current = { ...current, ...req.postDataJSON(), revision: current.revision + 1 }
      json = current
    }
    if (path === '/api/pages/1/history') json = { current, versions: [old] }
    if (path === '/api/files/metadata') json = req.postDataJSON().map(id => files.find(item => item.id === id)).filter(Boolean)
    if (files.slice(4).some(file => path === `/api/files/${file.id}/archive`)) {
      if (!directory) return route.fulfill({ status: 422, json: { error: '无法读取 ZIP 目录，文件可能不完整或格式不受支持。' } })
      json = directory
    }
    if (path === '/api/pages/1/files') {
      const file = files.find(item => req.postDataBuffer().includes(Buffer.from(item.name)))
      if (file.name === 'retry.txt' && !failed) {
        failed = true
        return route.fulfill({ status: 503, json: { error: '网络中断' } })
      }
      if (file.name === 'first.png') await firstUpload
      if (file.name === 'last.pdf') await lastUpload
      json = { ...file, url: `/files/${file.id}` }
    }
    await route.fulfill({ json })
  })
  const errors = []
  first.on('pageerror', error => errors.push(error.message))
  await Promise.all([first, second].map(page => page.goto('/?page=1')))
  const editor = first.locator('.tiptap')
  const outline = first.getByRole('dialog', { name: '页面目录' })
  await outline.waitFor()
  await editor.locator('p').first().evaluate(paragraph => {
    const range = document.createRange()
    range.setStart(paragraph.firstChild, 4)
    range.collapse(true)
    const point = range.getBoundingClientRect()
    const dataTransfer = new DataTransfer()
    for (const name of ['first.png', 'retry.txt', 'last.pdf']) dataTransfer.items.add(new File([name], name))
    const args = { bubbles: true, cancelable: true, dataTransfer, clientX: point.left, clientY: point.top + point.height / 2 }
    paragraph.dispatchEvent(new DragEvent('dragover', args))
    if (!document.querySelector('.attachment-drop-caret')) throw Error('missing drop indicator')
    paragraph.dispatchEvent(new DragEvent('drop', args))
  })
  await first.getByRole('button', { name: '重试 retry.txt' }).waitFor()
  await editor.locator('p').last().click()
  await editor.press('End')
  // Both editors use their ordinary save and polling paths to exchange Yjs state.
  const peer = second.locator('.tiptap')
  await peer.locator('p').first().click()
  await peer.press('Home')
  await second.keyboard.insertText('REMOTE ')
  await editor.getByText('REMOTE LEFT', { exact: false }).first().waitFor()
  releaseLast()
  await editor.getByRole('link', { name: 'last.pdf', exact: true }).waitFor()
  releaseFirst()
  await editor.locator('img[alt="first.png"]').waitFor({ state: 'attached' })
  await first.getByRole('button', { name: '重试 retry.txt' }).click()
  await editor.getByRole('link', { name: 'retry.txt', exact: true }).waitFor()
  assert.equal(await editor.evaluate(node => node.lastElementChild.contains(getSelection().focusNode)), true)
  assert.equal(await editor.evaluate(node => {
    const clone = node.cloneNode(true)
    clone.querySelectorAll('[download],.remote-cursor').forEach(item => item.remove())
    clone.querySelector('img').replaceWith('first.png')
    return clone.textContent.replaceAll(/\s/g, '')
  }), '标题REMOTELEFTfirst.pngretry.txtlast.pdfRIGHT末段')

  async function openPDF(trigger, container, enabled) {
    // Chromium's headless shell and desktop Chrome differ. Override only the missing case.
    await first.evaluate(value => {
      if (navigator.pdfViewerEnabled !== value) Object.defineProperty(navigator, 'pdfViewerEnabled', { configurable: true, value })
    }, enabled)
    await trigger.click()
    const frame = container.locator('iframe[title="last.pdf"]')
    if (enabled) {
      await frame.waitFor()
      assert.equal(await frame.getAttribute('src'), `/files/${files[2].id}?preview=1`)
    } else {
      await container.getByRole('status').getByText('此浏览器无法预览该格式，可下载原文件查看。').waitFor()
      assert.equal(await container.locator('iframe').count(), 0)
    }
    await first.evaluate(() => { delete navigator.pdfViewerEnabled })
    return frame
  }
  const preview = first.getByRole('dialog', { name: '附件预览' })
  const pdfLink = editor.getByRole('link', { name: 'last.pdf', exact: true })
  await openPDF(pdfLink, preview, false)
  assert.equal(await preview.getByRole('link', { name: '下载原文件' }).getAttribute('href'), `/files/${files[2].id}?download=1`)
  await preview.getByRole('button', { name: '关闭', exact: true }).click()
  const pdf = await openPDF(pdfLink, preview, true)
  for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 740 }]) {
    await first.setViewportSize(viewport)
    const bounds = await preview.boundingBox()
    const media = await pdf.boundingBox()
    assert.ok(bounds.width >= viewport.width * 0.94 && bounds.height >= viewport.height * 0.94)
    assert.ok(media.width >= viewport.width * 0.86 && media.height >= viewport.height * 0.72)
    assert.ok(media.x >= bounds.x && media.x + media.width <= bounds.x + bounds.width)
    assert.ok(media.y >= bounds.y && media.y + media.height <= bounds.y + bounds.height)
  }
  await first.setViewportSize({ width: 1440, height: 900 })
  await preview.getByRole('button', { name: '关闭', exact: true }).click()
  const show = first.getByRole('button', { name: '附件', exact: true })
  const panel = first.getByRole('dialog', { name: '附件', exact: true })
  await show.click()
  await panel.getByRole('button', { name: 'last.pdf' }).waitFor()
  const insert = first.getByRole('button', { name: '插入与排版' })
  for (const viewport of [{ width: 1440, height: 900 }, { width: 800, height: 700 }, { width: 320, height: 650 }]) {
    await first.setViewportSize(viewport)
    const bounds = await insert.boundingBox()
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= (await panel.boundingBox()).x)
    await insert.click({ timeout: 2500 })
    await first.getByRole('menu', { name: '插入与排版' }).waitFor()
    await first.keyboard.press('Escape')
  }
  await first.setViewportSize({ width: 1440, height: 900 })
  assert.equal(await first.locator('dialog.side-panel[open]').count(), 1)
  await panel.getByRole('tab', { name: '目录' }).click()
  await outline.getByRole('button', { name: '标题', exact: true }).waitFor()
  await show.click()
  await panel.getByRole('tab', { name: '附件', selected: true }).waitFor()
  assert.deepEqual(await panel.locator('.attachment-list li button').allTextContents(), ['first.png', 'retry.txt', 'last.pdf'])
  await panel.getByRole('button', { name: 'first.png' }).click()
  const picture = panel.getByRole('img', { name: 'first.png' })
  await picture.waitFor()
  assert.equal(await preview.count(), 0)
  assert.ok((await picture.boundingBox()).height <= 240)
  const [original] = await Promise.all([first.waitForEvent('popup'), panel.getByRole('link', { name: '显示原图' }).click()])
  assert.equal(new URL(original.url()).pathname, '/files/' + files[0].id)
  await original.close()
  await panel.getByRole('button', { name: 'first.png' }).click()
  assert.equal(await picture.count(), 0)
  const inline = panel.getByRole('region', { name: '附件预览' })
  const pdfButton = panel.getByRole('button', { name: 'last.pdf' })
  await openPDF(pdfButton, inline, false)
  assert.equal(await panel.getByRole('link', { name: '下载 last.pdf' }).getAttribute('href'), `/files/${files[2].id}?download=1`)
  await inline.getByRole('button', { name: '收起预览' }).click()
  await openPDF(pdfButton, inline, true)
  assert.equal(await preview.count(), 0)
  await panel.getByRole('button', { name: 'retry.txt' }).click()
  assert.equal(await inline.locator('pre').textContent(), '中文\n  <b>TXT</b>')
  assert.equal(await inline.locator('b').count(), 0)
  await inline.getByRole('button', { name: '放大预览' }).click()
  assert.equal(await preview.locator('pre').textContent(), '中文\n  <b>TXT</b>')
  assert.match(await preview.getByRole('link', { name: '下载原文件' }).getAttribute('href'), /\?download=1$/)
  await preview.getByRole('button', { name: '关闭', exact: true }).click()
  await panel.getByRole('button', { name: '关闭', exact: true }).click()
  await outline.waitFor()

  await first.getByRole('button', { name: '更多', exact: true }).click()
  await first.getByRole('menuitem', { name: '附件', exact: true }).click()
  await panel.getByRole('link', { name: '下载 retry.txt' }).waitFor()
  await panel.getByRole('button', { name: '关闭', exact: true }).click()
  await first.getByRole('button', { name: '更多', exact: true }).click()
  await first.getByRole('menuitem', { name: '版本历史' }).click()
  const history = first.getByRole('dialog', { name: '版本历史' })
  await history.getByRole('button', { name: '附件', exact: true }).click()
  await panel.getByRole('button', { name: 'old.markdown' }).waitFor()
  assert.deepEqual(await panel.locator('.attachment-list li button').allTextContents(), ['old.markdown', '归档.zip', '归档.7z', '归档.rar'])
  await panel.getByRole('button', { name: '归档.zip' }).click()
  assert.equal(await preview.count(), 0)
  const tree = inline.getByRole('region', { name: 'ZIP 文件结构' })
  await tree.getByText('3 个文件夹 · 3 个文件').waitFor()
  await tree.getByText('中文.md', { exact: true }).waitFor()
  await tree.getByText('子包.zip', { exact: true }).waitFor()
  await tree.getByText('空文件夹', { exact: true }).waitFor()
  await tree.getByText('交付', { exact: true }).click()
  await tree.getByText('文档', { exact: true }).click()
  await tree.getByText('说明.txt', { exact: true }).waitFor()
  await tree.getByText('1.0 KiB', { exact: true }).waitFor()
  await first.setViewportSize({ width: 375, height: 667 })
  assert.ok(await tree.evaluate(el => el.scrollWidth === el.clientWidth))
  await tree.getByText('交付', { exact: true }).click()
  await tree.getByText('说明.txt', { exact: true }).waitFor({ state: 'hidden' })
  assert.match(await panel.getByRole('link', { name: '下载 归档.zip' }).getAttribute('href'), /\?download=1$/)
  await inline.getByRole('button', { name: '收起预览', exact: true }).click()
  for (const ext of ['7z', 'rar']) {
    await panel.getByRole('button', { name: `归档.${ext}` }).click()
    const listing = inline.getByRole('region', { name: `${ext.toUpperCase()} 文件结构` })
    await listing.getByText('交付', { exact: true }).click()
    await listing.getByText('文档', { exact: true }).click()
    await listing.getByText('说明.txt', { exact: true }).waitFor()
    await inline.getByRole('button', { name: '收起预览', exact: true }).click()
  }
  directory = []
  await panel.getByRole('button', { name: '归档.zip' }).click()
  await inline.getByText('这个 ZIP 压缩包是空的。').waitFor()
  await inline.getByRole('button', { name: '收起预览', exact: true }).click()
  await panel.getByRole('button', { name: 'old.markdown' }).click()
  await inline.getByRole('heading', { name: '历史说明' }).waitFor()
  assert.equal(await inline.locator('script').count(), 0)
  directory = null
  await panel.getByRole('button', { name: '归档.zip' }).click()
  await inline.getByText(/无法读取 ZIP 目录/).waitFor()
  await inline.getByRole('button', { name: '收起预览', exact: true }).click()
  await first.setViewportSize({ width: 1440, height: 900 })
  await panel.getByRole('button', { name: '关闭', exact: true }).click()
  await history.getByRole('button', { name: '格式对照' }).click()
  await history.getByRole('link', { name: '历史附件', exact: true }).click()
  await preview.getByRole('heading', { name: '历史说明' }).waitFor()
  assert.equal(await preview.locator('li strong').textContent(), '待办')
  assert.equal(await preview.getByRole('link', { name: '参考资料' }).getAttribute('href'), 'https://example.org/docs')
  assert.equal(await preview.getByRole('link', { name: '站内文档' }).getAttribute('target'), '_blank')
  await preview.getByText(/仅预览前 256 KiB/).waitFor()
  assert.equal(await preview.locator('script').count(), 0)
  assert.deepEqual(errors, [])
})
