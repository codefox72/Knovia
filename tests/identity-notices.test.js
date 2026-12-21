import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

const provider = 'GitHub <img src=x>'
const alerts = ['identityLinked', 'identityUnlinked', 'providerDisabled', 'providerFailure'].map((Kind, i) => ({
  Kind, ID: i + 1, Title: provider, Created: 1767225600, Page: 0, Space: 0, Seen: true,
}))

test('identity alerts in the inbox follow the current language, including keyboard actions at 320px', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.route('**/api/notifications', route => route.fulfill({ json: alerts }))
  for (const item of alerts) {
    await page.route(`**/api/notifications/${item.Kind}/${item.ID}`, route => route.fulfill({ json: item }))
  }
  for (const [language, linked, unlinked, disabled, action, advice] of [
    ['en', `${provider} account linked`, `${provider} account unlinked`, `${provider} sign-in disabled`, 'Sign-in methods', /workspace administrator/],
    ['zh-TW', `已綁定 ${provider} 帳號`, `已解除 ${provider} 綁定`, `${provider} 登入已停用`, '登入方式', /工作區管理員/],
    ['zh-CN', `已绑定 ${provider} 账号`, `已解除 ${provider} 绑定`, `${provider} 登录已停用`, '登录方式', /工作区管理员/],
  ]) {
    assert.ok((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).ok())
    await page.setViewportSize({ width: 1200, height: 760 })
    await page.goto('/')
    await page.locator('[data-notification-bell]').press('Enter')
    const dialog = page.locator('.inbox-dialog')
    await dialog.locator('.inbox-body [role=status]').waitFor({ state: 'hidden' })
    await dialog.locator('.inbox-body').waitFor()
    const rows = await dialog.locator('.inbox-body [data-key]').allTextContents()
    assert.deepEqual(rows.slice(0, 3), [linked, unlinked, disabled])
    assert.equal(await dialog.locator('img').count(), 0)
    await page.setViewportSize({ width: 320, height: 660 })
    await dialog.getByRole('button', { name: unlinked }).press('Enter')
    const open = dialog.getByRole('button', { name: action, exact: true })
    await open.waitFor()
    assert.match(await dialog.innerText(), advice)
    assert.match(await dialog.innerText(), /UTC|GMT|[A-Z]{2,4}T/)
    assert.ok(await dialog.locator('.inbox-body').evaluate(body => body.scrollWidth <= body.clientWidth))
    await open.press('Enter')
    await page.getByRole('heading', { name: action, exact: true }).waitFor()
    assert.equal(new URL(page.url()).searchParams.get('settings'), 'identities')
  }
})

test('provider disabled notice offers local recovery to a signed-in member', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.route('**/api/notifications/providerDisabled/3', route => route.fulfill({ json: alerts[2] }))
  await page.goto('/?notice=providerDisabled-3')
  const dialog = page.locator('.inbox-dialog')
  await dialog.getByText(/邮箱和密码/).waitFor()
  await dialog.getByRole('link', { name: '忘记密码' }).press('Enter')
  await page.getByRole('heading', { name: '忘记密码' }).waitFor()
  await page.getByRole('button', { name: '发送重置邮件' }).waitFor()
})

test('provider failures open admin settings and drop stale content on recovery or demotion', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  let active = true
  await page.route('**/api/notifications/providerFailure/4', route => route.fulfill(active
    ? { json: alerts[3] } : { status: 404, json: { error: '通知失效' } }))
  const dialog = page.locator('.inbox-dialog')
  const action = dialog.getByRole('button', { name: '身份与登录' })
  await page.goto('/?notice=providerFailure-4')
  await action.press('Enter')
  await page.getByRole('heading', { name: '身份与登录' }).waitFor()
  assert.equal(new URL(page.url()).searchParams.get('settings'), 'providers')
  await page.goto('/?notice=providerFailure-4')
  await action.waitFor()
  assert.match(await dialog.innerText(), /GitHub .*连续失败/)
  active = false
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await dialog.getByText('这条通知已失效或你已无权查看。').waitFor()
  assert.doesNotMatch(await dialog.innerText(), /GitHub/)
  assert.equal(await action.count(), 0)
})
