import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('document find and replace', { timeout: 60000 }, async t => {
  const { browser, baseURL, context, create, request } = await testWorkspace(t)
  async function open(t, html, edit = true) {
    const doc = await create('/api/pages', { title: '查找测试', space: 1 })
    const path = '/api/pages/' + doc.id
    const saved = await request.put(path, { data: { ...doc, html, body: '查找测试' } })
    assert.ok(saved.ok(), await saved.text())
    const page = await context.newPage()
    t.after(() => page.close())
    page.setDefaultTimeout(5000)
    await page.goto('/?page=' + doc.id)
    if (edit) await page.locator('.mode-switch').click()
    const body = page.locator('.tiptap')
    await body.waitFor()
    const panel = page.getByRole('search', { name: '页内查找' })
    const find = async query => {
      await page.locator('.desktop-document-more').click()
      await page.getByRole('menuitem', { name: '页内查找', exact: true }).click({ timeout: 1800 })
      await panel.getByLabel('查找内容').fill(query)
    }
    const button = name => panel.getByRole('button', { name, exact: true })
    return { page, panel, body, find, button, path }
  }

  await t.test('focused search, count and replacement controls have room at desktop and phone widths', async t => {
    const { page, panel, find } = await open(t, '<p>' + 'match '.repeat(120) + '</p>')
    await find('missing')
    for (const width of [1280, 375, 320]) {
      await page.setViewportSize({ width, height: 640 })
      for (const [text, value] of [['none', '0 / 0'], ['match', '1 / 120']]) {
        await panel.getByLabel('查找内容').fill(text)
        await panel.getByText(value, { exact: true }).waitFor()
        const rects = await panel.evaluate(node => {
          const rect = s => node.querySelector(s).getBoundingClientRect().toJSON()
          return { box: node.getBoundingClientRect().toJSON(), input: rect('[name=find]'), count: rect('[role=status]'),
            replace: rect('[name=replacement]'), close: rect('.icon-button'), next: rect('.find-row button') }
        })
        const { box, input, count, replace, close, next } = rects
        assert.ok(count.left - input.right >= 12, 'focus ring needs room before the count')
        assert.ok(Math.max(next.left - count.right, next.top - count.bottom) >= 8)
        assert.ok(input.width >= 100 && replace.width >= 100)
        assert.ok(input.left - box.left >= 12 && box.right - close.right >= 12)
        assert.ok(box.left >= 0 && box.right <= width)
      }
    }
  })

  await t.test('read mode finds literal text without exposing replacement or editing the document', async t => {
    const { page, panel, body, find, button } = await open(t, '<p>a+b A+B</p><p>甲</p>'.repeat(2), false)
    const before = await body.innerHTML()
    await find('a+b')
    await panel.getByText('1 / 4', { exact: true }).waitFor()
    await button('下一个匹配项').click()
    await panel.getByText('2 / 4', { exact: true }).waitFor()
    await panel.getByLabel('区分大小写').check()
    await panel.getByText('1 / 2', { exact: true }).waitFor()
    assert.equal(await panel.getByLabel('替换为').isVisible(), false)
    await page.keyboard.press('Escape')
    await panel.waitFor({ state: 'hidden' })
    assert.equal(await body.innerHTML(), before)
  })

  await t.test('replace all is one undo, retaining marks, code, link URLs and prior concurrent edits', async t => {
    const { page, panel, body, find, button } = await open(t,
      '<p><strong>原词</strong></p>'.repeat(9) + '<p><a href="https://example.test/原词">原词</a></p>' +
      '<p>原<strong>词</strong></p><pre><code>原词</code></pre><p><code>原词</code></p>')
    const href = await body.locator('a').first().getAttribute('href')
    await find('原词')
    await panel.getByLabel('替换为').fill('新词')
    await panel.getByText('1 / 10', { exact: true }).waitFor()
    await panel.getByText(/跳过.*1/).waitFor()
    await button('预览替换').click()
    await button('全部替换').waitFor()
    const other = await browser.newContext({ baseURL, storageState: await context.storageState() })
    t.after(() => other.close())
    const peer = await other.newPage()
    await peer.goto(page.url())
    await peer.locator('.mode-switch').click()
    await peer.locator('.tiptap[contenteditable=true]').evaluate(({ editor }) =>
      editor.commands.insertContentAt(editor.state.doc.content.size, '<p>协作新增</p>'))
    await body.getByText('协作新增').waitFor()
    await button('预览替换').waitFor()
    await button('预览替换').click()
    await button('全部替换').click()
    await body.locator('strong').filter({ hasText: '新词' }).first().waitFor()
    assert.equal(await body.locator('strong').filter({ hasText: '新词' }).count(), 9)
    assert.equal(await body.locator('a').first().getAttribute('href'), href)
    assert.equal(await body.locator('a').first().textContent(), '新词')
    assert.equal(await body.locator('code').filter({ hasText: '原词' }).count(), 2)
    await page.keyboard.press('Escape')
    await body.evaluate(({ editor }) => editor.commands.undo())
    assert.equal(await body.locator('strong').filter({ hasText: '原词' }).count(), 9)
    assert.ok((await body.innerText()).includes('协作新增'))
  })

  await t.test('draft replacements never change the published page', async t => {
    const { page, path, panel, button } = await open(t, '<p>正式说明</p>', false)
    const response = await request.put(path + '/review', { data: { expectedSettingsRevision: 0, enabled: true, reviewers: [1] } })
    assert.ok(response.ok(), await response.text())
    await page.reload()
    await page.getByRole('button', { name: '创建草稿', exact: true }).click()
    const draft = page.getByRole('dialog', { name: '页面审阅', exact: true })
    const body = draft.locator('.review-editor .tiptap')
    await body.waitFor()
    await draft.getByRole('button', { name: '更多', exact: true }).click()
    await page.getByRole('menuitem', { name: '页内查找' }).click()
    await panel.getByLabel('查找内容').fill('正式')
    await panel.getByLabel('替换为').fill('暂存')
    await button('替换当前').click()
    await body.filter({ hasText: '暂存说明' }).waitFor()
    await page.keyboard.press('Escape')
    await draft.getByText('已保存', { exact: true }).first().waitFor()
    assert.match((await (await request.get(path)).json()).html, /正式说明/)
  })

  await t.test('single replace continues past the replacement itself', async t => {
    const { panel, find, button, body } = await open(t, '<p>foo foo foo</p>')
    await find('foo')
    await panel.getByLabel('替换为').fill('foobar')
    await button('替换当前').click()
    await button('替换当前').click()
    assert.equal(await body.innerText(), 'foobar foobar foo')
  })

  await t.test('external file paths keep searchable labels and nested details open locally', async t => {
    const { body, panel, find, button } = await open(t,
      '<p><a href="https://example.test/files/guide">说明</a></p><details><summary>更多</summary><p>说明</p></details>', false)
    await find('说明')
    await panel.getByText('1 / 2', { exact: true }).waitFor({ timeout: 1500 })
    await button('下一个匹配项').click()
    assert.equal(await body.locator('details').evaluate(el => el.open), true)
  })

  await t.test('a single native undo restores ten changes across multiple source lines', async t => {
    const { page, panel, find, button } = await open(t, '<p>原词</p>'.repeat(10))
    await page.locator('.source-toggle').click()
    const source = page.locator('.source-text')
    await source.waitFor()
    await find('原词')
    await panel.getByLabel('替换为').fill('新词')
    await button('预览替换').click()
    await button('全部替换').click()
    assert.equal((await source.innerText()).match(/新词/g)?.length, 10)
    await page.keyboard.press('Escape')
    await source.focus()
    await source.evaluate(() => document.execCommand('undo'))
    assert.equal((await source.innerText()).match(/原词/g)?.length, 10)
  })

  await t.test('source replacement edits the Markdown buffer and saves through existing validation', async t => {
    const { page, panel, find, button, path } = await open(t, '<p>甲方与甲方</p>')
    const gate = Promise.withResolvers()
    t.after(gate.resolve)
    await page.route('**' + path, async route => {
      if (route.request().method() === 'PUT') await gate.promise
      await route.continue()
    })
    await page.locator('.source-toggle').click()
    const source = page.locator('.source-text')
    await source.waitFor()
    await find('甲方')
    await panel.getByLabel('替换为').fill('甲方代表')
    await button('替换当前').click()
    await source.filter({ hasText: '甲方代表与甲方' }).waitFor()
    await page.getByText('正在保存源码…', { exact: true }).waitFor()
    if (await button('替换当前').isEnabled()) await button('替换当前').click()
    gate.resolve()
    await page.getByText('源码已保存', { exact: true }).waitFor()
    await button('替换当前').click({ timeout: 2000 })
    assert.equal((await source.innerText()).trim(), '甲方代表与甲方代表')
    await page.keyboard.press('Escape')
  })
})
