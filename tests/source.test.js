import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium, webkit } from 'playwright'
import { createServer } from 'vite'

test('source mode autosaves without losing newer input and protects stale revisions and rich content', async t => {
  const dependencies = '/source-fixture-deps.js'
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-source-vite-'))
  const server = await createServer({ cacheDir, server: { host: '127.0.0.1', port: 0 }, plugins: [{
    name: 'source-fixture-deps',
    resolveId: id => id === dependencies ? id : null,
    load: id => id === dependencies ? `
      export { getSchema } from '@tiptap/core'
      export { default as StarterKit } from '@tiptap/starter-kit'
    ` : null,
  }] })
  await server.listen()
  t.after(async () => {
    await server.close()
    await rm(cacheDir, { recursive: true, force: true })
  })
  const browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: server.resolvedUrls.local[0] })
  await page.route('**/source-fixture', route => route.fulfill({ contentType: 'text/html', body: '<html lang="zh-CN"><base href="/"><main></main>' }))
  const code = '```python\nprint("你好")\n```'
  const listSeparator = '<!--THE END-->'
  let exported = `## 初稿\n\n**段落**\n\n${listSeparator}\n\n${code}`
  await page.route('**/api/pages/7/export?format=markdown&source=1', route => route.fulfill({ body: exported }))
  await page.goto('/source-fixture')
  await page.evaluate(async () => {
    const [{ getSchema, StarterKit }, { mountSource }] = await Promise.all([
      import('/source-fixture-deps.js'),
      import('/web/source.js'),
    ])
    const schema = getSchema([StarterKit])
    const doc = value => schema.node('doc', null, value)
    const p = str => schema.node('paragraph', null, schema.text(str))
    const heading = schema.node('heading', { level: 2 }, schema.text('初稿'))
    const paragraph = schema.node('paragraph', null, schema.text('段落', [schema.mark('bold')]))
    const codeBlock = schema.node('codeBlock', { language: 'python' }, schema.text('print("你好")'))
    window.sourceTest = {
      state: { revision: 5, epoch: 1, writable: true, pending: false, document: doc([heading, paragraph, codeBlock, schema.node('paragraph')]) },
      saves: [],
      externalEdit() {
        this.state = { ...this.state, revision: this.state.revision + 1, document: doc([p('远程内容')]) }
        this.source.refresh()
      },
      useRichText() {
        this.state = { ...this.state, revision: this.state.revision + 1, document: doc([
          schema.node('paragraph', null, schema.text('带下划线', [schema.mark('underline')])),
        ]) }
      },
      useMixedText() {
        this.useRichText()
        this.state.document = doc([p('普通段落'), ...this.state.document.children, p('结尾')])
      },
    }
    const fixture = window.sourceTest
    fixture.source = mountSource({ path: '/api/pages/7', onToggle() {}, controller: {
      sync() {},
      sourceState: () => fixture.state,
      async saveSource(nextDocument, baseline, isActive) {
        if (!isActive() || baseline.revision !== fixture.state.revision) throw new Error('版本过期')
        if (fixture.holdSave) {
          await fixture.holdSave
          fixture.holdSave = undefined
        }
        fixture.saves.push(nextDocument.toJSON())
        fixture.state = { ...fixture.state, revision: fixture.state.revision + 1, document: nextDocument }
      },
    } })
    document.querySelector('main').append(fixture.source.toggle, fixture.source.panel)
  })

  const toggle = page.getByRole('button', { name: '源码模式' })
  const markdown = page.getByRole('textbox', { name: 'Markdown 源码' })
  const save = page.getByRole('button', { name: '保存源码' })
  await toggle.click()
  await markdown.waitFor()
  assert.equal(await markdown.innerText(), exported)
  assert.equal(await markdown.isEditable(), true)
  assert.equal(await page.locator('.source-editor textarea').count(), 0)
  assert.equal(await save.count(), 0)
  await markdown.fill(`## 初稿\n\n__段落__\n\n${listSeparator}\n\n${code}`)
  await page.getByText('页面内容没有变化。', { exact: true }).waitFor()
  assert.equal(await page.evaluate(() => window.sourceTest.saves.length), 0)

  await markdown.fill(`### 改稿\n\n- 第一项\n- 第二项\n\n${code}`)
  await page.getByText('源码已保存', { exact: true }).waitFor()
  const [saved] = await page.evaluate(() => window.sourceTest.saves)
  assert.deepEqual(saved.content.map(node => node.type), ['heading', 'bulletList', 'codeBlock', 'paragraph'])
  assert.equal(saved.content[2].attrs.language, 'python')
  assert.equal(saved.content[2].content[0].text, 'print("你好")')

  await markdown.fill('<u>不支持的 HTML</u>')
  await page.getByText('源码编辑支持 Markdown 语法，请移除 HTML 标签。', { exact: true }).waitFor()
  assert.equal(await page.evaluate(() => window.sourceTest.saves.length), 1)

  await markdown.fill('尚未保存的改动')
  await page.evaluate(() => window.sourceTest.externalEdit())
  assert.equal(await markdown.isEditable(), false)
  assert.equal(await markdown.innerText(), '尚未保存的改动')
  assert.equal(await page.evaluate(() => window.sourceTest.source.hasChanges()), true)
  exported = '远程内容'
  page.once('dialog', dialog => dialog.accept())
  await page.getByRole('button', { name: '重新加载' }).click()
  await page.waitForFunction(() => document.querySelector('.source-text').innerText === '远程内容')
  assert.equal(await markdown.innerText(), exported)

  await page.evaluate(() => {
    window.sourceTest.state.localDraft = true
    window.sourceTest.source.refresh()
  })
  assert.equal(await markdown.isEditable(), false)
  await page.evaluate(() => {
    window.sourceTest.state.localDraft = false
    window.sourceTest.state.writable = false
    window.sourceTest.source.refresh()
  })
  assert.equal(await markdown.isEditable(), false)

  await toggle.click()
  exported = '带下划线'
  await page.evaluate(() => {
    window.sourceTest.useRichText()
    window.sourceTest.state.writable = true
  })
  await toggle.click()
  await markdown.waitFor()
  assert.equal(await markdown.innerText(), '带下划线')
  assert.equal(await markdown.isEditable(), false)

  await toggle.click()
  exported = '普通段落\n\n带下划线\n\n结尾'
  await page.evaluate(() => window.sourceTest.useMixedText())
  await toggle.click()
  await markdown.waitFor()
  assert.equal(await markdown.isEditable(), true)
  await markdown.fill('修改普通段落\n\n带下划线\n\n修改结尾')
  await page.getByText('源码已保存', { exact: true }).waitFor()
  const mixed = await page.evaluate(() => window.sourceTest.saves.at(-1))
  assert.equal(mixed.content[0].content[0].text, '修改普通段落')
  assert.deepEqual(mixed.content[1].content[0].marks, [{ type: 'underline' }])
  assert.equal(mixed.content[2].content[0].text, '修改结尾')

  await markdown.fill('修改普通段落\n\n修改下划线内容\n\n修改结尾')
  await page.getByText('此处包含 Markdown 无法完整保留的内容，请在正文编辑模式修改。', { exact: true }).waitFor()
  assert.equal(await page.evaluate(() => window.sourceTest.saves.length), 2)

  await page.evaluate(() => {
    window.sourceTest.holdSave = new Promise(resolve => { window.sourceTest.releaseSave = resolve })
  })
  await markdown.fill('第一批修改\n\n带下划线\n\n修改结尾')
  await page.getByText('正在保存源码…', { exact: true }).waitFor()
  assert.equal(await markdown.isEditable(), true)
  await markdown.fill('第二批修改\n\n带下划线\n\n修改结尾')
  const typed = await markdown.innerText()
  await page.evaluate(() => window.sourceTest.releaseSave())
  await page.getByText('源码已保存', { exact: true }).waitFor()
  assert.deepEqual(await page.evaluate(() => window.sourceTest.saves.slice(-2).map(doc => doc.content[0].content[0].text)),
    ['第一批修改', '第二批修改'])
  assert.equal(await markdown.innerText(), typed)

  await markdown.fill('切换模式前的改动\n\n带下划线\n\n修改结尾')
  await toggle.click()
  await markdown.waitFor({ state: 'hidden' })
  assert.equal(await page.evaluate(() => window.sourceTest.saves.at(-1).content[0].content[0].text), '切换模式前的改动')
  await page.evaluate(() => window.sourceTest.source.destroy())
  assert.ok(await toggle.isDisabled())
})
