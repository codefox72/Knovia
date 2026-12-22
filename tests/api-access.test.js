import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { memberInviter } from './smtp-inbox.js'

test('settings issue, rotate and revoke a one-time credential in a prefixed workspace', async t => {
  const { context, request } = await testWorkspace(t, { basePath: '/wiki' })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/wiki/?settings=api-access')
  const action = name => page.getByRole('button', { name, exact: true })
  await action('启用开放 API').click()
  await action('停用开放 API').waitFor()
  await action('个人').click()
  await action('API 凭证').click()
  const spec = await request.get('/wiki/assets/openapi.json')
  assert.equal(spec.status(), 200)
  const { paths, security } = await spec.json()
  assert.deepEqual(Object.fromEntries(Object.entries(paths).map(([path, ops]) => [path, Object.keys(ops).sort()])), {
    '/api/v1/files/{id}': ['get'], '/api/v1/search': ['get'], '/api/v1/spaces': ['get'],
    '/api/v1/pages': ['post'], '/api/v1/pages/{id}': ['get', 'put'],
    '/api/v1/pages/{id}/drafts': ['post'], '/api/v1/pages/{id}/files': ['post'],
  })
  assert.ok(paths['/api/v1/pages/{id}'].get.responses[200].headers.ETag)
  for (const [operation, header] of [
    [paths['/api/v1/pages'].post, 'Idempotency-Key'], [paths['/api/v1/pages/{id}'].put, 'If-Match'],
    [paths['/api/v1/pages/{id}/drafts'].post, 'If-Match'],
  ]) {
    assert.ok(operation.parameters.some(p => p.in === 'header' && p.name === header && p.required))
    assert.ok(operation.requestBody.content['application/json'])
  }
  assert.ok(paths['/api/v1/pages/{id}/files'].post.requestBody.content['multipart/form-data'])
  assert.ok(security.length > 0)
  await page.setViewportSize({ width: 320, height: 680 })
  await page.getByLabel('用途', { exact: true }).fill('Nightly sync')
  await page.locator('input[name=space]').first().check()
  assert.equal(await page.locator('input[name=download]').isChecked(), false)
  assert.equal(await page.locator('input[name=export]').isChecked(), false)
  await action('创建凭证').click()
  const secret = page.getByLabel('完整凭证', { exact: true })
  const once = async () => {
    const value = await secret.inputValue()
    assert.ok(value.length >= 48)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
    assert.ok(await page.evaluate(value => ![localStorage, sessionStorage, history.state, location.href].some(item => JSON.stringify(item).includes(value)), value))
    await action('已保存').click()
    await secret.waitFor({ state: 'detached' })
    return value
  }
  const first = await once()
  const access = value => page.evaluate(async value => (await fetch('/wiki/api/v1/spaces', { headers: { Authorization: 'Bearer ' + value } })).status, value)
  assert.equal(await access(first), 200)
  await page.reload()
  await action('轮换').waitFor()
  assert.equal(await secret.count(), 0)
  assert.ok(await page.evaluate(value => !document.body.innerText.includes(value), first))
  await action('轮换').click()
  await action('确认轮换').click()
  const second = await once()
  assert.ok(first !== second)
  assert.equal(await access(first), 401)
  assert.equal(await access(second), 200)
  await action('撤销').click()
  await action('确认撤销').click()
  await action('撤销').waitFor({ state: 'detached' })
  assert.equal(await access(second), 401)
  for (const [language, title] of [['en', 'API credentials'], ['zh-TW', 'API 憑證']]) {
    const response = await request.put('/wiki/api/account/preferences', { data: { theme: 'dark', language } })
    assert.ok(response.ok())
    await page.reload()
    await page.getByRole('heading', { name: title, exact: true }).waitFor()
  }
})

test('credential usage refresh keeps the new form and account changes clear the previous owner', async t => {
  const { context, request, baseURL } = await testWorkspace(t)
  const invite = await memberInviter(t, request, baseURL)
  const member = { email: 'apiowner@example.test', password: 'navigation test password' }
  await invite.add({ ...member, name: 'Other member' })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const action = name => page.getByRole('button', { name, exact: true })
  await page.goto('/?settings=api-access')
  await action('启用开放 API').click()
  await action('停用开放 API').waitFor()
  await action('个人').click()
  await action('API 凭证').click()
  const purpose = page.getByLabel('用途', { exact: true })
  const space = page.locator('input[name=space]').first()
  const download = page.locator('input[name=download]')
  await purpose.fill('First client')
  await space.check()
  await action('创建凭证').click()
  const secret = page.getByLabel('完整凭证', { exact: true })
  const value = await secret.inputValue()
  await action('已保存').click()
  await purpose.fill('Second client')
  await space.check()
  await download.check()
  await purpose.focus()
  assert.equal(await page.evaluate(async value => (await fetch('/api/v1/spaces', { headers: { Authorization: 'Bearer ' + value } })).status, value), 200)
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.getByText(/最后使用/).waitFor()
  assert.equal(await purpose.inputValue(), 'Second client')
  assert.equal(await space.isChecked(), true)
  assert.equal(await download.isChecked(), true)
  assert.ok(await purpose.evaluate(node => node === document.activeElement))
  await action('创建凭证').click()
  await secret.waitFor()
  const login = await request.post('/api/login', { data: member })
  assert.ok(login.ok())
  const reload = page.waitForEvent('framenavigated', { predicate: frame => frame === page.mainFrame() })
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await reload
  await page.getByText('加入空间后即可创建凭证。').waitFor()
  assert.equal(await secret.count(), 0)
  assert.equal(await page.getByText(/First client|Second client/).count(), 0)
  assert.equal(await action('开放 API').count(), 0)
})

test('rotating after leaving one space reveals a new credential without reloading', async t => {
  const { browser, request, baseURL, create } = await testWorkspace(t)
  const invite = await memberInviter(t, request, baseURL)
  const member = { email: 'rotating@example.test', password: 'navigation test password' }
  await invite.add({ ...member, name: 'API member' })
  const { user, workspaceGeneration } = await (await request.get('/api/session')).json()
  const headers = { 'X-Knovia-Workspace': `knovia.${user.id}.${workspaceGeneration || ''}` }
  assert.ok((await request.put('/api/admin/integrations', { headers, data: { enabled: true, revision: 0 } })).ok())
  const page = await browser.newPage({ baseURL })
  page.setDefaultTimeout(5000)
  assert.ok((await page.request.post('/api/login', { data: member })).ok())
  async function join(name) {
    const space = await create('/api/spaces', { name, defaultRole: 'view', visibility: 'open' })
    assert.ok((await page.request.post(`/api/spaces/${space.id}/participation`, { data: { action: 'join' } })).ok())
    return space.id
  }
  const retained = await join('Remaining space')
  const former = await join('Former space')
  const action = name => page.getByRole('button', { name, exact: true })
  await page.goto('/?settings=tokens')
  await page.getByLabel('用途', { exact: true }).fill('Two spaces')
  for (const id of [retained, former]) await page.locator(`input[name=space][value="${id}"]`).check()
  await action('创建凭证').click()
  const secret = page.getByLabel('完整凭证', { exact: true })
  const first = await secret.inputValue()
  await action('已保存').click()
  await secret.waitFor({ state: 'detached' })
  assert.ok((await page.request.post(`/api/spaces/${former}/participation`, { data: { action: 'leave' } })).ok())
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.getByText(/不可访问的空间/).waitFor()
  let navigations = 0
  page.on('framenavigated', frame => { if (frame === page.mainFrame()) navigations++ })
  await action('轮换').click()
  const response = page.waitForResponse(res => res.request().method() === 'POST' && res.url().includes('/api/account/tokens/'))
  await action('确认轮换').click()
  assert.equal((await response).status(), 200)
  const next = await secret.inputValue()
  assert.ok(next.length >= 48 && next !== first)
  const access = value => page.evaluate(async value => {
    const response = await fetch('/api/v1/spaces', { headers: { Authorization: 'Bearer ' + value } })
    return response.ok ? (await response.json()).spaces.map(space => space.id) : response.status
  }, value)
  assert.equal(await access(first), 401)
  assert.deepEqual(await access(next), [retained])
  assert.equal(navigations, 0)
})

test('explicit API write scopes, audit and failure alerts are localized on mobile', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.setViewportSize({ width: 360, height: 740 })
  await page.goto('/?settings=api-access')
  const button = name => page.getByRole('button', { name, exact: true })
  await button('启用开放 API').click()
  await button('停用开放 API').waitFor()
  await page.goto('/?settings=tokens')
  const labels = {
    'zh-CN': ['新建纯文本页面', '更新纯文本页面', '编辑和提交审阅草稿', '上传附件'],
    'zh-TW': ['新增純文字頁面', '更新純文字頁面', '編輯和提交審閱草稿', '上傳附件'],
    en: ['Create plain text pages', 'Update plain text pages', 'Edit and submit review drafts', 'Upload attachment'],
  }
  for (const label of labels['zh-CN']) {
    const control = page.getByRole('checkbox', { name: label, exact: true })
    assert.equal(await control.isChecked(), false)
    await control.check()
  }
  await page.getByLabel('用途', { exact: true }).fill('Synthetic writer')
  await page.locator('input[name=space]').first().check()
  await button('创建凭证').click()
  const token = await page.getByLabel('完整凭证', { exact: true }).inputValue()
  await button('已保存').click()
  const headers = { Authorization: 'Bearer ' + token, 'Idempotency-Key': 'sample-123' }
  const created = await request.post('/api/v1/pages', { headers, data: { space: 1, title: 'Sample' } })
  assert.equal(created.status(), 201)
  const { id } = await created.json()
  const url = '/api/v1/pages/' + id
  const stale = await request.put(url, { headers: { Authorization: headers.Authorization, 'If-Match': '"stale"' }, data: { body: 'unsaved' } })
  assert.equal(stale.status(), 412)
  for (const [language, action] of [['en', 'Update page via API'], ['zh-CN', 'API 更新页面'], ['zh-TW', 'API 更新頁面']]) {
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    await page.goto('/?settings=tokens')
    for (const name of labels[language]) {
      assert.equal(await page.getByRole('checkbox', { name, exact: true }).isChecked(), false)
      await page.locator('.api-access article').getByText(name, { exact: false }).waitFor()
    }
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    await page.goto('/?settings=audit')
    await page.locator('.audit-center summary').filter({ hasText: action }).first().waitFor()
    await page.goto('/')
    await page.locator('.workspace-nav-controls button:visible').first().click()
    await page.locator('[data-notification-bell]').click()
    const failure = page.locator('.inbox-body [data-key^=apiFailure]')
    const text = await failure.textContent()
    assert.ok(text.includes(action) && text.includes('412'))
    assert.ok(!text.includes('unsaved') && !text.includes('sample-123'))
  }
})
