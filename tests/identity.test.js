import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { memberInviter } from './smtp-inbox.js'

test('disabled identity provider is private and local sign-in and invitation still work', async t => {
  const { browser, context, request, baseURL } = await testWorkspace(t, { identityProviders: [
    { key: 'github-com', type: 'github', name: 'GitHub', client_id: 'fixture', secret_env: 'KNOVIA_UNUSED_FIXTURE_SECRET' },
  ] })
  // Model a TLS-terminating reverse proxy, including Secure cookies on WebKit.
  const site = baseURL.replace('http:', 'https:')
  const external = []
  async function localOnly(page) {
    page.setDefaultTimeout(5000)
    await page.route('**/*', async route => {
      const { origin, pathname, search } = new URL(route.request().url())
      if (origin === site) return route.fulfill({ response: await route.fetch({ url: baseURL + pathname + search }) })
      external.push(route.request().url())
      return route.abort()
    })
    await page.setViewportSize({ width: 320, height: 680 })
  }
  const admin = await context.newPage()
  await localOnly(admin)
  await admin.goto(site + '/?settings=providers')
  await admin.getByRole('heading', { name: '登录与注册' }).waitFor()
  await admin.getByRole('heading', { name: 'GitHub' }).waitFor()
  await admin.getByText(/\/auth\/callback\/github-com/).waitFor()
  assert.ok(await admin.getByRole('button', { name: '测试连接' }).isDisabled())
  assert.match(await admin.getByRole('region', { name: 'GitHub' }).innerText(), /未启用 · 未设置密钥/)
  assert.equal(await admin.evaluate(() => document.documentElement.scrollWidth), 320)

  const invite = await memberInviter(t, request, baseURL)
  const email = 'member@example.test'
  const password = 'navigation test password'
  await invite.add({ email, password, name: 'Member' })
  const page = await browser.newPage({ baseURL })
  await localOnly(page)
  await page.goto(site + '/?settings=identities')
  await page.getByRole('heading', { name: '登录 Knovia' }).waitFor()
  assert.equal(await page.getByText(/GitHub/).count(), 0)
  await page.getByLabel('邮箱').fill(email)
  await page.getByLabel('密码', { exact: true }).fill(password)
  await page.keyboard.press('Enter')
  await page.getByRole('heading', { name: '登录与安全' }).waitFor()
  await page.getByText(email, { exact: true }).waitFor()
  assert.equal(await page.getByText(/GitHub/).count(), 0)
  assert.equal(await page.getByRole('button', { name: '登录与注册' }).count(), 0)
  assert.equal((await page.request.get('/api/admin/providers')).status(), 403)
  assert.deepEqual(external, [])
})

test('login buttons render a provider name as text and preserve the original page on click', async t => {
  const { browser, baseURL } = await testWorkspace(t)
  const page = await browser.newPage({ baseURL, viewport: { width: 320, height: 680 } })
  page.setDefaultTimeout(5000)
  const requests = []
  const name = '<img src=x> Example'
  await page.route('**/*', async route => {
    const url = new URL(route.request().url())
    if (url.origin !== baseURL) { requests.push(url.origin); return route.abort() }
    if (url.pathname === '/api/session') {
      const response = await route.fetch()
      return route.fulfill({ response, json: { ...await response.json(), providers: [{ name, key: 'staff' }] } })
    }
    if (url.pathname === '/api/login/staff') {
      requests.push(route.request().postDataJSON())
      return route.fulfill({ json: { url: baseURL + '/#identity=cancelled&lang=zh-TW' } })
    }
    return route.continue()
  })
  await page.goto('/?page=7')
  const button = page.getByRole('button', { name: `使用 ${name} 登录` })
  await button.waitFor()
  assert.deepEqual(requests, [])
  assert.equal(await button.locator('img').count(), 0)
  await button.press('Enter')
  await page.getByRole('alert').filter({ hasText: /已取消授權/ }).waitFor()
  assert.deepEqual(requests, [{ returnTo: '/?page=7' }])
  assert.equal(new URL(page.url()).hash, '')
})

test('demotion while the identity provider password dialog is open removes both dialog and admin controls', async t => {
  const { browser, request, baseURL } = await testWorkspace(t)
  const invite = await memberInviter(t, request, baseURL)
  const email = 'temporary@example.test'
  const password = 'temporary password'
  const { users } = await invite.add({ email, password, name: 'Temporary' })
  const user = users.find(person => person.email === email).id
  const role = async role => assert.ok((await request.post('/api/admin', { data: { action: 'role', user, role } })).ok())
  await role('admin')
  const context = await browser.newContext({ baseURL })
  assert.ok((await context.request.post('/api/login', { data: { email, password } })).ok())
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.route('**/api/admin/providers', async route => {
    const response = await route.fetch()
    if (!response.ok()) return route.fulfill({ response })
    return route.fulfill({ response, json: [{ key: 'staff', name: 'Staff', ready: true, type: 'oidc', clientId: 'demo', callback: 'https://kb.example.test/auth/callback/staff' }] })
  })
  await page.goto('/?settings=providers')
  await page.getByRole('button', { name: '测试连接' }).click()
  const dialog = page.getByRole('dialog', { name: '测试连接' })
  await dialog.getByLabel('当前密码').fill(password)
  await role('member')
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.getByRole('heading', { name: '个人资料' }).waitFor()
  assert.equal(await dialog.count(), 0)
  assert.equal(await page.getByRole('button', { name: '登录与注册' }).count(), 0)
  assert.equal(await page.getByRole('heading', { name: 'Staff' }).count(), 0)
})

test('expired link and invalid session remove stale confirmation controls', async t => {
  const { context } = await testWorkspace(t)
  for (const [action, status] of [['确认绑定', 409], ['取消', 409], ['确认绑定', 401], ['取消', 403]]) {
    await t.test(`${action} ${status}`, async t => {
      const page = await context.newPage()
      t.after(() => page.close())
      page.setDefaultTimeout(4000)
      const method = { name: 'Staff', key: 'staff', enabled: true }
      let pending = true
      await page.route('**/api/account/identities', route => route.fulfill({ json: [
        pending ? { ...method, subject: 'staff-42', pending: 'short-lived' } : method,
      ] }))
      await page.route('**/api/account/identities/staff', route => {
        pending = false
        return route.fulfill({ status, json: { error: '已失效' } })
      })
      await page.goto('/?settings=identities')
      const navigation = status !== 409 && page.waitForEvent('framenavigated', { predicate: frame => frame === page.mainFrame() })
      await page.getByRole('button', { name: action, exact: true }).click()
      if (navigation) await navigation
      await page.getByRole('button', { name: '绑定账号', exact: true }).waitFor()
      assert.equal(await page.getByRole('button', { name: '确认绑定' }).count(), 0)
      assert.equal(await page.getByText('staff-42').count(), 0)
    })
  }
})
