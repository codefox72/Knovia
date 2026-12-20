import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { enableSharing } from './space-access.js'

async function scriptBytes(page) {
  return page.evaluate(() => performance.getEntriesByType('resource')
    .filter(item => item.name.endsWith('.js')).reduce((sum, item) => sum + item.decodedBodySize, 0))
}

test('login, public reading and workspace load only the components they need', async t => {
  const { browser, context, baseURL, request, create } = await testWorkspace(t)
  const doc = await create('/api/pages', { title: '首屏样本', space: 1 })
  const url = '/api/pages/' + doc.id
  const html = '<p>可读正文</p>'.repeat(180) +
    '<div data-kind="math" data-source="x^2"></div><div data-kind="mermaid" data-source="graph TD;A--&gt;B"></div>'
  const saved = await request.put(url, { data: { ...doc, html, body: '可读正文' } })
  assert.ok(saved.ok(), await saved.text())
  await enableSharing(request)
  const published = await request.put(url + '/share', { data: { descendants: false } })
  assert.ok(published.ok(), await published.text())
  const publicURL = '/share/' + (await published.json()).share.token
  const errors = []
  async function freshPage(t) {
    const page = await browser.newPage({ baseURL })
    t.after(() => page.close())
    page.setDefaultTimeout(12000)
    page.on('pageerror', error => errors.push(error.message))
    return page
  }
  for (const [language, title] of [['en', 'Sign in to Knovia'], ['zh-TW', '登入 Knovia'], ['zh-CN', '登录 Knovia']]) {
    await t.test('login loads only the requested language ' + language, async t => {
      const page = await freshPage(t)
      const response = await request.put('/api/admin/language', { data: { defaultLanguage: language } })
      assert.ok(response.ok(), await response.text())
      await page.goto('/')
      await page.getByRole('heading', { name: title, exact: true }).waitFor()
      const size = await scriptBytes(page)
      t.diagnostic(language + ' login JS bytes ' + size)
      assert.ok(size > 0 && size < (language === 'zh-CN' ? 90000 : 150000), 'login JS bytes ' + size)
    })
  }
  for (const path of [publicURL, '/?page=' + doc.id]) {
    await t.test(path === publicURL ? 'public reading' : 'workspace reading', async t => {
      const page = await freshPage(t)
      if (path !== publicURL) await page.context().addCookies(await context.cookies())
      await page.goto(path)
      await page.getByText('可读正文', { exact: true }).first().waitFor()
      const math = page.locator('.block-math').first()
      await math.waitFor({ state: 'attached' })
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
      const size = await scriptBytes(page)
      t.diagnostic((path === publicURL ? 'public' : 'workspace') + ' JS bytes ' + size)
      if (path === publicURL) assert.ok(size > 0 && size < 600000, 'share JS bytes ' + size)
      assert.equal(await page.locator('.katex').count(), 0)
      assert.equal(await page.evaluate(() => performance.getEntriesByType('resource')
        .some(entry => /\/(?:mermaid|katex|admin-settings|licenses)[.-]/i.test(entry.name))), false)
      await math.scrollIntoViewIfNeeded()
      await page.locator('.katex').first().waitFor()
      await page.locator('img[alt="Mermaid 图表"]').first().waitFor()
      assert.match(await page.locator('.katex').first().evaluate(el => getComputedStyle(el).fontFamily), /KaTeX/)
    })
  }
  assert.deepEqual(errors, [])
})
