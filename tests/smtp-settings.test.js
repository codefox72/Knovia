import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { chooseOption } from './select-controls.js'
import { smtpInbox } from './smtp-inbox.js'

test('SMTP can be checked before saving, independently from test delivery', async t => {
  const { context, request } = await testWorkspace(t)
  const relay = await smtpInbox(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const read = async () => (await request.get('/api/admin/smtp')).json()
  const before = await read()
  const button = name => page.getByRole('button', { name, exact: true })
  const input = name => page.getByLabel(name, { exact: true })
  await page.goto('/?settings=mail')
  const check = button('测试连接')
  const send = button('发送测试邮件')
  async function checkButtonStyle() {
    const style = await check.evaluate(node => {
      const css = getComputedStyle(node)
      return [css.borderColor, css.backgroundColor, node.getBoundingClientRect().height, !!node.querySelector('svg')]
    })
    assert.ok(style[0] !== 'rgba(0, 0, 0, 0)' && style[1] !== 'rgba(0, 0, 0, 0)' && style[2] >= 38 && style[3])
    return style
  }
  assert.ok(await check.isDisabled())
  const disabledStyle = await checkButtonStyle()
  await input('SMTP 主机').fill('127.0.0.1')
  await input('端口').fill(String(relay.port))
  assert.ok(await check.isDisabled())
  await input('发件人地址').fill('knovia@example.test')
  await input('SMTP 用户名').fill('mailer')
  assert.ok(await check.isDisabled())
  await input('SMTP 密码').fill('test password')
  assert.ok(await check.isEnabled())
  await chooseOption(page.getByRole('combobox', { name: '连接加密', exact: true }), 'none')
  assert.ok(await check.isDisabled())
  await input('SMTP 用户名').fill('')
  await input('SMTP 密码').fill('')
  assert.ok(await check.isEnabled())
  assert.ok(await send.isDisabled())
  assert.notDeepEqual(await checkButtonStyle(), disabledStyle)
  await check.click()
  const connected = page.getByText('SMTP 连接成功，未使用身份验证。')
  await connected.waitFor()
  assert.deepEqual(await read(), before)
  assert.deepEqual(relay.messages, [])
  await input('端口').fill('65536')
  assert.ok(await check.isDisabled())
  assert.ok(await connected.isHidden())
  await input('端口').fill(String(relay.port))
  await button('保存邮件设置').click()
  await page.getByText('邮件设置已保存').waitFor()
  await send.click()
  await page.getByText('SMTP 服务器已接受测试邮件，请检查收件箱。').waitFor()
  assert.equal(relay.messages.length, 1)
  await page.setViewportSize({ width: 320, height: 680 })
  await check.scrollIntoViewIfNeeded()
  const { gap, overflow } = await check.evaluate(node => {
    const a = node.getBoundingClientRect()
    const b = node.parentNode.querySelector('button[type=submit]').getBoundingClientRect()
    return { gap: Math.max(b.x - a.right, b.y - a.bottom), overflow: document.documentElement.scrollWidth - innerWidth }
  })
  assert.ok(gap >= 8)
  assert.equal(overflow, 0)
})

test('SMTP check keeps stored credentials tied to the original login and clears stale results', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const config = { host: 'localhost', port: 465, security: 'tls', username: 'user', from: 'user@example.test' }
  assert.equal((await request.put('/api/admin/smtp', { data: { ...config, password: 'stored' } })).status(), 200)
  let calls = 0
  await page.route('**/api/admin/smtp/check', async route => {
    const body = route.request().postDataJSON()
    assert.deepEqual(body, calls ? { ...config, port: 587, baseURL: '', password: 'new' } : { ...config, baseURL: '' })
    if (++calls === 1) return route.fulfill({ json: null })
    return route.fulfill({ status: 502, json: { error: 'SMTP 身份验证失败，请检查用户名和密码' } })
  })
  await page.goto('/?settings=mail')
  const check = page.getByRole('button', { name: '测试连接', exact: true })
  await check.click()
  const success = page.getByText('SMTP 连接成功，身份验证已通过。')
  await success.waitFor()
  await page.getByLabel('端口', { exact: true }).fill('587')
  assert.ok(await success.isHidden())
  assert.ok(await check.isDisabled())
  await page.getByText('更改 SMTP 主机、端口、加密方式或用户名后，请重新输入密码').waitFor()
  await page.getByLabel('SMTP 密码', { exact: true }).fill('new')
  await check.click()
  await page.getByText('SMTP 身份验证失败，请检查用户名和密码').waitFor()
  assert.equal(calls, 2)
  assert.ok(await check.isEnabled())
})
