import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { enableSharing } from './space-access.js'
import { memberInviter } from './smtp-inbox.js'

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
  await t.test('a fast session error still uses the selected language', async t => {
    const page = await freshPage(t)
    const response = await request.put('/api/admin/language', { data: { defaultLanguage: 'en' } })
    assert.ok(response.ok(), await response.text())
    t.after(() => request.put('/api/admin/language', { data: { defaultLanguage: 'zh-CN' } }))
    await page.route(/\/en-[\w-]+\.js$/, async route => {
      await new Promise(resolve => setTimeout(resolve, 150))
      await route.continue()
    })
    await page.route('**/api/session', route => route.fulfill({ status: 503, json: {} }))
    await page.goto('/')
    assert.equal(await page.locator('main h1').innerText(), 'Unable to open Knovia')
    assert.equal(await page.locator('main p').innerText(), 'Request failed (503)')
  })
  await t.test('an expired session never starts downloading the editor', async t => {
    const page = await freshPage(t)
    await page.context().addCookies((await context.cookies()).map(c => ({ ...c, value: '0'.repeat(c.value.length) })))
    const requests = []
    page.on('request', req => requests.push(new URL(req.url()).pathname))
    await page.goto('/')
    await page.getByRole('heading', { name: '登录 Knovia' }).waitFor()
    assert.equal(requests.some(path => /\/main-.*\.js$/.test(path)), false)
  })
  await t.test('session starts ahead of workspace downloads and gates private requests', async t => {
    const page = await freshPage(t)
    await page.context().addCookies(await context.cookies())
    const requests = []
    const workspace = /\/main-.*\.js$/
    const gate = Promise.withResolvers()
    t.after(() => gate.resolve())
    await page.route('**/api/session', async route => {
      await gate.promise
      await route.continue()
    })
    page.on('request', req => {
      const path = new URL(req.url()).pathname
      if (path.startsWith('/api/')) requests.push(path)
      if (workspace.test(path)) requests.push('workspace')
    })
    const download = page.waitForResponse(workspace)
    await page.goto('/?page=' + doc.id, { waitUntil: 'commit' })
    await download
    assert.deepEqual(requests, ['/api/session', 'workspace'])
    gate.resolve()
    await page.getByText('可读正文', { exact: true }).first().waitFor()
    for (const path of ['/api/session', '/api/account/preferences', '/api/account/details']) {
      assert.equal(requests.filter(item => item === path).length, 1, path)
    }
  })
  for (const action of ['button', 'shortcut']) {
    await t.test('first print includes offscreen blocks via ' + action, async t => {
      const page = await freshPage(t)
      await page.route(/\/(?:math|mermaid)-.*\.js$/, async route => {
        await new Promise(resolve => setTimeout(resolve, 100))
        await route.continue()
      })
      await page.goto(publicURL)
      await page.locator('.block-mermaid').first().waitFor({ state: 'attached' })
      await page.evaluate(() => {
        window.print = () => { window.printed = !!document.querySelector('.katex') && !!document.querySelector('.block-mermaid img') }
      })
      if (action === 'button') await page.getByRole('button', { name: '打印为 PDF' }).click({ timeout: 2000 })
      else await page.keyboard.press('Control+p')
      await page.waitForFunction(() => window.printed !== undefined, null, { timeout: 3000 })
      assert.equal(await page.evaluate(() => window.printed), true)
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

test('account screens stay small and the protected destination gets full translations without a workspace hint', async t => {
  const { browser, request, baseURL } = await testWorkspace(t)
  await memberInviter(t, request, baseURL)
  const signup = await request.put('/api/admin/signup', { data: { signupEnabled: true } })
  assert.ok(signup.ok(), await signup.text())
  for (const [language, register, code, callback, error, invite, member] of [
    ['en', 'Register for Knovia', 'Email verification code', 'zh-TW', '已取消授權。', 'Invite member', 'Member'],
    ['zh-TW', '註冊 Knovia', '電子郵件驗證碼', 'en', 'Authorization cancelled.', '邀請成員', '成員'],
    ['zh-CN', '注册 Knovia', '邮箱验证码', 'zh-CN', '已取消授权。', '邀请成员', '成员'],
  ]) {
    await t.test(language, async t => {
      const response = await request.put('/api/admin/language', { data: { defaultLanguage: language } })
      assert.ok(response.ok(), await response.text())
      const page = await browser.newPage({ baseURL })
      t.after(() => page.close())
      page.setDefaultTimeout(8000)
      await page.goto('/?register=1')
      await page.getByRole('heading', { name: register }).waitFor()
      await page.locator('input[name=email]').fill('applicant-' + language + '@example.test')
      await page.locator('form [type=submit]').click()
      await page.getByLabel(code, { exact: true }).waitFor()
      const registration = await scriptBytes(page)
      t.diagnostic('registration JS bytes ' + registration)
      assert.ok(registration > 0 && registration < 90000, 'registration JS bytes ' + registration)

      // Keep the real session and remove only the optional HTML download hint.
      await page.route('**/?settings=members', async route => {
        const response = await route.fetch()
        await route.fulfill({ response, body: (await response.text()).replace(' data-workspace', '') })
      })
      await page.goto('/?settings=members#identity=cancelled&lang=' + callback)
      assert.equal(await page.getByRole('alert').innerText(), error)
      const login = await scriptBytes(page)
      t.diagnostic('sign-in callback JS bytes ' + login)
      assert.ok(login > 0 && login < 90000, 'sign-in callback JS bytes ' + login)
      await page.locator('input[name=email]').fill('author@example.test')
      await page.locator('input[name=password]').fill('navigation test password')
      await page.locator('form [type=submit]').click()
      await page.getByRole('button', { name: invite, exact: true }).click()
      assert.equal(await page.locator('[data-select=role] .select-value').innerText(), member)
    })
  }
})
