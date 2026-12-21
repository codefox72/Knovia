import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('slash commands follow the active paragraph during scrolling', async t => {
  const { context, request, create } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '插入命令' })
  const html = '<p>前文</p>'.repeat(7) + '<p></p>' +
    '<table><tbody><tr><td><p>第一列</p></td><td><p></p></td>' +
    '<td><p>其余列</p></td>'.repeat(20) + '</tr></tbody></table>' + '<p>后文</p>'.repeat(24)
  assert.ok((await request.put('/api/pages/' + doc.id, { data: { title: doc.title, html } })).ok())

  async function open(t) {
    const page = await context.newPage()
    t.after(() => page.close())
    page.setDefaultTimeout(6000)
    await page.goto('/?page=' + doc.id)
    await page.locator('.mode-switch').click()
    const editor = page.locator('.tiptap[contenteditable=true]')
    const menu = page.getByRole('dialog', { name: '插入内容' })
    const query = menu.getByRole('searchbox', { name: '搜索插入命令' })
    await editor.waitFor()
    return { page, editor, menu, query }
  }

  await t.test('pending page scroll keeps the filtered command beside the caret and clickable', async t => {
    const { page, editor, menu, query } = await open(t)
    const paragraph = editor.locator(':scope > p').nth(7)
    await paragraph.click()
    // Start the automatic scroll before the editor handles the real slash key.
    await editor.evaluate(node => node.addEventListener('keydown', () => {
      window.scrollTo({ top: 72, behavior: 'smooth' })
    }, { capture: true, once: true }))
    await page.keyboard.press('/')
    await page.keyboard.insertText('内容块')
    await page.waitForFunction(() => scrollY === 72)
    await page.evaluate(() => new Promise(requestAnimationFrame))
    assert.ok(await query.isVisible(), 'automatic scroll dismissed the command search')
    assert.equal(await query.inputValue(), '内容块')
    const box = await menu.boundingBox()
    const caret = await paragraph.boundingBox()
    const { width, height } = page.viewportSize()
    assert.ok(box.x >= 0 && box.x + box.width <= width && box.y >= 0 && box.y + box.height <= height)
    assert.ok(Math.abs(box.y + box.height - caret.y) < 16 || Math.abs(box.y - caret.y - caret.height) < 16)
    await menu.getByRole('button', { name: '内容块', exact: true }).click()
    await page.getByRole('dialog', { name: '内容块', exact: true }).waitFor()
    assert.equal(await menu.count(), 0)
  })

  await t.test('horizontal table scrolling moves the menu and dismisses it when the caret is clipped', async t => {
    const { page, editor, menu, query } = await open(t)
    const paragraph = editor.locator('td p').nth(1)
    await paragraph.click()
    await page.keyboard.press('/')
    await query.fill('二级标题')
    const frame = editor.locator('.tableWrapper')
    const scroll = x => frame.evaluate((node, offset) => new Promise(resolve => {
      node.addEventListener('scroll', () => requestAnimationFrame(() => resolve()), { once: true })
      node.scrollLeft = offset
    }), x)
    await scroll(24)
    assert.ok(await menu.isVisible(), 'horizontal scroll dismissed the command search')
    assert.ok(Math.abs((await menu.boundingBox()).x - (await paragraph.boundingBox()).x) < 1)
    await scroll(180)
    await menu.waitFor({ state: 'detached' })
  })

  await t.test('a command cannot run on a different paragraph after the selection changes', async t => {
    const { page, editor, menu, query } = await open(t)
    await editor.locator(':scope > p').nth(7).click()
    await page.keyboard.press('/')
    await query.fill('二级标题')
    await editor.evaluate(({ editor }) => editor.commands.setTextSelection(1))
    await page.keyboard.press('Enter')
    assert.equal(await editor.locator('h2').count(), 0)
    assert.equal(await menu.count(), 0)
  })
})
