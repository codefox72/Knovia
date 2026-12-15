import assert from 'node:assert/strict'
import { chooseOption } from './select-controls.js'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright'
import { memberInviter, readAccountLink } from './smtp-inbox.js'

test('admins can find and manage a member across workspace settings', { timeout: 60000 }, async t => {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-admin-settings-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listener = createServer()
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve))
  const listen = `127.0.0.1:${listener.address().port}`
  await new Promise(resolve => listener.close(resolve))
  const base = `http://${listen}`
  const child = spawn(binary, ['-listen', listen, '-data', dir])
  t.after(() => child.exitCode !== null || child.signalCode !== null ? undefined : new Promise(resolve => {
    child.once('exit', resolve)
    child.kill()
  }))
  for (let attempt = 0; attempt < 50; attempt++) {
    if (await fetch(`${base}/api/session`).then(res => res.ok).catch(() => false)) break
    await delay(100)
  }

  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: base, viewport: { width: 390, height: 740 } })
  page.setDefaultTimeout(5000)
  const request = page.request
  const password = 'initial-password'
  assert.equal((await request.post('/api/setup', { data: { defaultLanguage: 'zh-CN', name: '管理员', email: 'admin@example.test', password } })).status(), 201)
  const change = async data => {
    const response = await request.post('/api/admin', { data })
    assert.equal(response.status(), 200, await response.text())
    return response.json()
  }
  const inviter = await memberInviter(t, request, base)
  for (let i = 1; i <= 24; i++) {
    await inviter.add({ name: `成员 ${i}`, email: `user${i}@example.test`, password })
  }
  const { groups, users } = await change({ action: 'group', name: '编辑组' })
  const target = users.find(user => user.email === 'user24@example.test')
  const group = groups.find(group => group.name === '编辑组')
  const adminData = async () => (await request.get('/api/admin')).json()

  await page.goto(base)
  await page.getByRole('button', { name: '导航', exact: true }).click()
  await page.getByRole('button', { name: '设置', exact: true }).click()
  const settings = page.locator('.settings-layout')
  await settings.getByRole('button', { name: '成员', exact: true }).click()
  assert.equal(await page.getByRole('dialog').count(), 0)
  const members = settings.getByRole('table', { name: '工作区成员' })
  await members.waitFor()
  await settings.getByRole('button', { name: '邀请成员', exact: true }).click()
  const invitation = page.getByRole('region', { name: '邀请成员', exact: true })
  await invitation.getByLabel('邮箱', { exact: true }).fill('new@example.test')
  assert.equal(await invitation.getByLabel('角色').textContent(), '成员')
  await invitation.getByText('编辑组', { exact: true }).click()
  await invitation.getByRole('button', { name: '发送邀请' }).click()
  await invitation.waitFor({ state: 'hidden' })
  const pending = settings.getByRole('region', { name: '待接受邀请' })
  await pending.getByText('new@example.test').waitFor()
  const link = readAccountLink(inviter.relay, 'invite')
  const invitee = await browser.newPage()
  t.after(() => invitee.close())
  await invitee.goto(link.href)
  await invitee.getByLabel('姓名', { exact: true }).fill('新成员姓名')
  await invitee.getByLabel('新密码', { exact: true }).fill(password)
  await invitee.getByLabel('确认密码', { exact: true }).fill(password)
  await invitee.getByRole('button', { name: '加入工作区' }).click()
  await invitee.getByRole('heading', { name: '已加入工作区' }).waitFor()
  const onboarded = await adminData()
  const newMember = onboarded.users.find(user => user.email === 'new@example.test')
  assert.equal(newMember.name, '新成员姓名')
  assert.ok(onboarded.members.some(item => item.group_id === group.id && item.user_id === newMember.id))
  await settings.getByRole('button', { name: '邀请成员', exact: true }).click()
  await invitation.getByLabel('邮箱', { exact: true }).fill('manual@example.test')
  await invitation.getByRole('button', { name: '发送邀请' }).click()
  await invitation.waitFor({ state: 'hidden' })
  const manualLink = readAccountLink(inviter.relay, 'invite')
  const manual = pending.getByRole('listitem').filter({ hasText: 'manual@example.test' })
  await manual.getByRole('button', { name: '审批通过' }).click()
  const approval = page.getByRole('region', { name: '审批邀请', exact: true })
  await approval.getByLabel('姓名', { exact: true }).fill('手动审批成员')
  await approval.getByRole('button', { name: '确认通过' }).click()
  const approvedPassword = page.getByRole('region', { name: '随机密码', exact: true })
  const manualPassword = await approvedPassword.getByLabel('生成的密码').inputValue()
  assert.match(manualPassword, /^[ACDEFHJKMNPQRTUVWXYacdefhjkmnpqrtuvwxy3479]{20}$/)
  await approvedPassword.getByRole('button', { name: '完成' }).click()
  await manual.waitFor({ state: 'hidden' })
  const manualToken = new URLSearchParams(manualLink.hash.slice(1)).get('invite')
  assert.equal((await invitee.request.post(base + '/api/account/invitation', { data: {
    token: manualToken, name: '重复账号', password,
  } })).status(), 400)
  assert.equal((await invitee.request.post(base + '/api/login', { data: {
    email: 'manual@example.test', password: manualPassword,
  } })).status(), 200)
  assert.equal(await members.getByRole('row').count(), 11)
  assert.ok(await members.evaluate(table => table.parentElement.scrollHeight <= table.parentElement.clientHeight))
  await settings.getByRole('button', { name: '下一页' }).click()
  await settings.getByText('2 / 3').waitFor()
  const memberSearch = settings.getByRole('searchbox', { name: '搜索成员' })
  await memberSearch.fill('USER24@example.test')
  const memberRow = members.getByRole('row', { name: /成员 24/ })
  await memberRow.waitFor()
  assert.equal(await members.getByRole('row').count(), 2)
  assert.ok(await memberSearch.evaluate(node => node === document.activeElement))

  await memberRow.getByRole('button', { name: '管理 成员 24' }).click()
  const management = page.getByRole('region', { name: '管理成员' })
  await chooseOption(management.getByRole('combobox', { name: '角色', exact: true }), 'admin')
  await management.getByRole('button', { name: '保存角色' }).click()
  await memberRow.getByText('管理员', { exact: true }).waitFor()
  await memberRow.getByRole('button', { name: '管理 成员 24' }).click()
  await management.getByRole('button', { name: '重置密码', exact: true }).click()
  await page.getByRole('region', { name: '重置密码', exact: true }).getByRole('button', { name: '确认重置' }).click()
  const generated = page.getByRole('region', { name: '随机密码', exact: true })
  const passwordValue = await generated.getByLabel('生成的密码').inputValue()
  assert.match(passwordValue, /^[ACDEFHJKMNPQRTUVWXYacdefhjkmnpqrtuvwxy3479]{20}$/)
  for (let attempt = 0; attempt < 50 && !inviter.relay.messages.length; attempt++) await delay(50)
  assert.equal(inviter.relay.messages.length, 1)
  const resetNotice = inviter.relay.messages.shift().replaceAll('=\r\n', '')
  assert.ok(resetNotice.includes('To: ' + target.email))
  assert.ok(!resetNotice.includes(passwordValue))
  await generated.getByRole('button', { name: '完成' }).click()
  const member = await browser.newContext({ baseURL: base })
  t.after(() => member.close())
  assert.equal((await member.request.post('/api/login', { data: { email: target.email, password: passwordValue } })).status(), 200)
  await memberRow.getByRole('button', { name: '管理 成员 24' }).click()
  await management.getByRole('button', { name: '停用账号' }).click()
  await page.getByRole('region', { name: '停用账号' }).getByRole('button', { name: '确认停用' }).click()
  await memberRow.getByText('已停用').waitFor()
  assert.equal((await member.request.get('/api/spaces')).status(), 401)
  await memberRow.getByRole('button', { name: '管理 成员 24' }).click()
  await management.getByRole('button', { name: '启用账号' }).click()
  await memberRow.getByText('正常').waitFor()

  await settings.getByRole('button', { name: '返回设置首页' }).click()
  await settings.getByRole('button', { name: '用户组', exact: true }).click()
  await settings.getByRole('button', { name: '创建用户组', exact: true }).click()
  const createGroup = settings.getByRole('region', { name: '创建用户组' })
  assert.ok((await createGroup.getByRole('heading').boundingBox()).y < 120)
  assert.equal(await settings.getByRole('navigation', { name: '设置导航' }).isVisible(), false)
  const stackLength = await page.evaluate(() => history.length)
  await page.goBack()
  await createGroup.waitFor({ state: 'hidden' })
  const create = settings.getByRole('button', { name: '创建用户组', exact: true })
  assert.equal(await create.evaluate(node => node === document.activeElement), true)
  await page.goForward()
  await createGroup.waitFor()
  await createGroup.getByRole('button', { name: '返回', exact: true }).click()
  await createGroup.waitFor({ state: 'hidden' })
  await settings.getByRole('button', { name: '返回设置首页' }).click()
  const groupsHome = settings.getByRole('button', { name: '用户组', exact: true })
  await groupsHome.waitFor()
  assert.equal(await groupsHome.evaluate(node => node === document.activeElement), true)
  assert.equal(await page.evaluate(() => history.length), stackLength)
  await page.setViewportSize({ width: 1024, height: 740 })
  const profile = settings.getByRole('button', { name: '个人资料', exact: true })
  await profile.and(settings.locator('[aria-current="page"]')).waitFor()
  // A responsive layout change can arrive after the URL changed but before the workspace renders.
  const resumeWorkspace = Promise.withResolvers()
  await page.route('**/api/spaces', async route => {
    await resumeWorkspace.promise
    await route.continue()
  }, { times: 1 })
  try {
    await page.goBack()
    await page.setViewportSize({ width: 390, height: 740 })
    await profile.and(settings.locator('[aria-current="page"]')).waitFor({ state: 'hidden' })
  } finally {
    resumeWorkspace.resolve()
  }
  await settings.waitFor({ state: 'hidden' })
  await page.goForward()
  await groupsHome.click()
  await settings.getByRole('searchbox', { name: '搜索用户组' }).fill('编辑')
  await settings.getByRole('button', { name: '管理 编辑组 成员' }).click()
  await settings.getByRole('button', { name: '添加组成员', exact: true }).click()
  const groupPicker = page.getByRole('region', { name: '添加组成员' })
  await groupPicker.getByRole('searchbox', { name: '搜索成员' }).fill(target.email)
  await groupPicker.getByRole('button', { name: '添加 成员 24' }).click()
  await groupPicker.getByText('没有匹配的成员').waitFor()
  await groupPicker.getByRole('button', { name: '返回', exact: true }).click()
  const groupMembers = settings.getByRole('table', { name: '组成员' })
  await groupMembers.getByRole('row', { name: /成员 24/ }).waitFor()
  assert.ok((await adminData()).members.some(item => item.group_id === group.id && item.user_id === target.id))

  await settings.getByRole('button', { name: '返回用户组' }).click()
  await settings.getByRole('button', { name: '返回设置首页' }).click()
  await settings.getByRole('button', { name: '空间', exact: true }).click()
  await chooseOption(settings.getByRole('combobox', { name: '页面默认权限', exact: true }), 'view')
  await Promise.all([
    page.waitForResponse(response => response.url().endsWith('/api/admin') && response.request().postDataJSON()?.defaultRole === 'view'),
    settings.getByRole('button', { name: '更新空间', exact: true }).click(),
  ])
  assert.ok((await adminData()).spaces.some(item => item.defaultRole === 'view'))
  assert.equal(await settings.getByRole('button', { name: '添加授权', exact: true }).count(), 0)

  await page.goto('/?settings=groups')
  await create.click()
  await page.reload()
  await createGroup.getByLabel('组名').waitFor()
  await page.goBack()
  await create.waitFor()
  await page.goBack()
  await groupsHome.waitFor()
  assert.equal(new URL(page.url()).searchParams.get('settings'), 'home')
  await page.setViewportSize({ width: 1024, height: 740 })
  await settings.getByRole('button', { name: '修改密码' }).click()
  await page.setViewportSize({ width: 390, height: 740 })
  await settings.getByRole('region', { name: '修改密码' }).waitFor()
  await page.goBack()
  await settings.getByRole('region', { name: '个人资料' }).waitFor()
  await page.goBack()
  await groupsHome.waitFor()

})
