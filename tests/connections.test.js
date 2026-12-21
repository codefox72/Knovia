import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

const password = 'navigation test password'
const byButton = (host, name) => host.getByRole('button', { name, exact: true })
const fill = async (host, values) => {
  for (const [key, value] of Object.entries(values)) await host.locator('input[name="' + key + '"]').fill(value)
}

test('admin can register a login provider on a subpath and rotate it without exposing credentials', async t => {
  const { context } = await testWorkspace(t, { basePath: '/kb' })
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.setViewportSize({ width: 320, height: 690 })
  await page.goto('/kb/?settings=providers')
  await byButton(page, '新增提供方').click()
  const modal = page.getByRole('dialog')
  await fill(modal, { key: 'staff', name: 'Staff GitHub', site: 'https://wiki.example.test/kb', clientId: 'test-app', secret: 'test-secret', password })
  await byButton(modal, '保存配置').click()
  await page.getByText('https://wiki.example.test/kb/auth/callback/staff', { exact: true }).waitFor()
  await byButton(page, '编辑配置').click()
  assert.equal(await modal.locator('input[name=secret]').inputValue(), '')
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
  await fill(modal, { name: 'New GitHub', secret: 'second-secret', password })
  await byButton(modal, '保存配置').click()
  await page.getByRole('heading', { name: 'New GitHub' }).waitFor()
  assert.ok(await byButton(page, '启用登录').isDisabled())
})

test('unified webhook list supports Mattermost in both roles and generic hooks, across recovery', async t => {
  const { context, backup } = await testWorkspace(t, { backupTarget: true })
  const page = await context.newPage()
  page.setDefaultTimeout(6500)
  await page.goto('/?settings=webhooks')
  await page.getByRole('heading', { name: 'Webhook', exact: true }).waitFor()
  assert.equal(await page.locator('.settings-nav [data-section="group-hooks"],.settings-nav [data-section="integrations"]').count(), 0)
  const modal = page.getByRole('dialog')
  for (const [key, name] of [['direct', 'Inbox'], ['group', 'Team'], ['generic', 'Issues']]) {
    await byButton(page, '新增 Webhook').click()
    if (key !== 'generic') {
      await modal.getByRole('combobox', { name: '平台' }).click()
      await page.getByRole('option', { name: 'Mattermost' }).click()
      if (key === 'direct') {
        await modal.getByRole('combobox', { name: '用途' }).click()
        await page.getByRole('option', { name: '个人私信' }).click()
      }
      await fill(modal, { url: 'https://chat.example.test/hooks/private-token-' + key })
    } else {
      await fill(modal, { url: 'https://api.example.test/events', secret: 'a'.repeat(32) })
    }
    await fill(modal, { name, key, password })
    await byButton(modal, '保存配置').click()
    await page.getByRole('heading', { name, exact: true }).first().waitFor()
  }
  await page.reload()
  for (const name of ['Inbox', 'Team', 'Issues']) await page.getByRole('heading', { name, exact: true }).first().waitFor()
  assert.ok(!(await page.content()).includes('private-token-'))
  await page.setViewportSize({ width: 320, height: 670 })
  const card = page.getByRole('region', { name: 'Team', exact: true })
  await byButton(card, '编辑配置').click()
  assert.equal(await modal.locator('[name=url]').inputValue(), '')
  await fill(modal, { name: 'Development', password })
  await byButton(modal, '保存配置').click()
  await page.getByRole('heading', { name: 'Development', exact: true }).waitFor()
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
  await byButton(page.getByRole('region', { name: 'Development', exact: true }), '删除连接').click()
  await fill(modal, { password })
  await byButton(modal, '确认删除').click()
  await page.getByRole('heading', { name: 'Development', exact: true }).waitFor({ state: 'detached' })
  const restore = await backup()
  await page.reload()
  await page.getByRole('heading', { name: 'Inbox', exact: true }).waitFor()
  await restore()
  await context.request.post('/api/login', { data: { email: 'author@example.test', password } })
  await page.reload()
  await byButton(page, '新增 Webhook').waitFor()
  await page.getByText('尚未添加 Webhook。').waitFor()
})

test('a new webhook follows the selected purpose and offers save on short screens', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.setViewportSize({ width: 320, height: 600 })
  await page.goto('/?settings=webhooks')
  await byButton(page, '个人私信').click()
  await byButton(page, '新增 Webhook').click()
  const modal = page.getByRole('dialog')
  assert.equal(await modal.locator('[name=platform]').inputValue(), 'mattermost')
  assert.equal(await modal.locator('[name=kind]').inputValue(), 'direct')
  const box = await byButton(modal, '保存配置').boundingBox()
  assert.ok(box.y >= 0 && box.y + box.height <= 600)
  await fill(modal, { name: '运维私信', url: 'https://chat.example.test/hooks/only-personal', password })
  await byButton(modal, '保存配置').click()
  await page.getByRole('heading', { name: '运维私信', exact: true }).waitFor()
  await byButton(page, '群推送').click()
  assert.equal(await page.getByRole('heading', { name: '运维私信', exact: true }).count(), 0)
  await byButton(page, '新增 Webhook').click()
  await modal.getByRole('combobox', { name: '平台' }).click()
  await page.getByRole('option', { name: 'Mattermost' }).click()
  await modal.getByRole('combobox', { name: '地址来源' }).click()
  await page.getByRole('option', { name: /运维私信/ }).click()
  assert.equal(await modal.locator('[name=url]').count(), 0)
  assert.ok(!(await page.content()).includes('only-personal'))
  await fill(modal, { name: '运维频道', password })
  await byButton(modal, '保存配置').click()
  await page.getByRole('heading', { name: '运维频道', exact: true }).waitFor()
  await byButton(page, '新增 Webhook').click()
  await modal.getByRole('combobox', { name: '平台' }).click()
  await page.getByRole('option', { name: 'Mattermost' }).click()
  await fill(modal, { name: '其他频道', url: 'https://chat.example.test/hooks/only-personal', password })
  await byButton(modal, '保存配置').click()
  const error = modal.getByRole('alert')
  await modal.locator('[role=alert]:not(:empty)').waitFor()
  assert.match(await error.innerText(), /已用于群推送/)
  assert.doesNotMatch(await error.innerText(), /only-personal|上限/)
  const bounds = await error.boundingBox()
  assert.ok(bounds.y + bounds.height <= (await byButton(modal, '保存配置').boundingBox()).y)
  assert.equal(await modal.locator('[name=password]').inputValue(), '')
  await fill(modal, { url: 'https://chat.example.test/hooks/only-channel', password })
  await byButton(modal, '保存配置').click()
  await page.getByRole('heading', { name: '其他频道', exact: true }).waitFor()
})

test('connection controls have distinct label and action spacing without covering the password', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.setViewportSize({ width: 320, height: 640 })
  await page.goto('/?settings=providers')
  await byButton(page, '新增提供方').click()
  const modal = page.getByRole('dialog')
  const field = modal.locator('label.field').filter({ has: page.locator('[name=password]') })
  await field.scrollIntoViewIfNeeded()
  const label = await field.locator('span').boundingBox()
  const input = await field.locator('input').boundingBox()
  const save = await byButton(modal, '保存配置').boundingBox()
  assert.ok(input.y - label.y - label.height >= 6)
  assert.ok(save.y - input.y - input.height >= 12)
})

test('Slack and Rocket.Chat keep channel webhooks and private recipients distinct', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.setViewportSize({ width: 320, height: 630 })
  await page.goto('/?settings=webhooks')
  const modal = page.getByRole('dialog')
  const choose = async (label, option) => {
    await modal.getByRole('combobox', { name: label }).click()
    await page.getByRole('option', { name: option, exact: typeof option === 'string' }).click()
  }
  for (const [platform, name, kind, value] of [
    ['Slack', 'Slack 频道', '群推送', 'https://hooks.slack.com/services/T00000000/B00000000/tokenForTestSlack'],
    ['Slack', 'Slack 收件箱', '个人私信', 'xoxb-0000000-test-only-bot'],
    ['Rocket.Chat', '火箭频道', '群推送', 'https://chat.example.test/hooks/integration/rocketOnlyToken'],
    ['Rocket.Chat', '火箭收件箱', '个人私信', ''],
  ]) {
    await byButton(page, kind).click()
    await byButton(page, '新增 Webhook').click()
    await choose('平台', platform)
    assert.equal(await modal.locator('[name=kind]').inputValue(), kind === '群推送' ? 'group' : 'direct')
    if (kind === '个人私信' && platform === 'Slack') {
      assert.equal(await modal.locator('[name=url]').count(), 0)
      await modal.getByLabel('Slack Bot Token').fill(value)
    } else if (!value) {
      await choose('地址来源', /火箭频道/)
      assert.equal(await modal.locator('[name=url]').count(), 0)
    } else await fill(modal, { url: value })
    await fill(modal, { name, password })
    await byButton(modal, '保存配置').click()
    await page.getByRole('heading', { name, exact: true }).waitFor()
  }
  await page.reload()
  for (const [name, label] of [['Slack 收件箱', 'Slack 成员 ID'], ['火箭收件箱', 'Rocket.Chat 用户名']]) {
    const region = page.getByRole('region', {name, exact: true})
    await region.locator('summary').first().click()
    await region.getByLabel(label).waitFor()
    await byButton(region, '编辑配置').click()
    assert.equal(await modal.locator('input[type=password]').first().inputValue(), '')
    await byButton(modal, '关闭').click()
  }
  assert.doesNotMatch(await page.content(), /test-only-bot|rocketOnlyToken|tokenForTestSlack/)
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
})
