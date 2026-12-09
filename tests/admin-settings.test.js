import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright'

test('admins can find and manage a member across workspace settings', { timeout: 60000 }, async t => {
  const dir = await mkdtemp(join(tmpdir(), 'wenku-admin-settings-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const binary = join(dir, 'wenku')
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

  const browser = await chromium.launch({ executablePath: process.env.WENKU_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: base, viewport: { width: 390, height: 740 } })
  page.setDefaultTimeout(5000)
  const request = page.request
  const password = 'initial-password'
  assert.equal((await request.post('/api/setup', { data: { name: '管理员', email: 'admin@example.test', password } })).status(), 201)
  const change = async data => {
    const response = await request.post('/api/admin', { data })
    assert.equal(response.status(), 200, await response.text())
    return response.json()
  }
  for (let i = 1; i <= 24; i++) {
    await change({ action: 'user', name: `成员 ${i}`, email: `user${i}@example.test`, password })
  }
  const { groups, users } = await change({ action: 'group', name: '编辑组' })
  const target = users.find(user => user.email === 'user24@example.test')
  const group = groups.find(group => group.name === '编辑组')
  const adminData = async () => (await request.get('/api/admin')).json()

  await page.goto(base)
  await page.getByRole('button', { name: '导航', exact: true }).click()
  await page.getByRole('button', { name: '工作区设置', exact: true }).click()
  const settings = page.getByRole('dialog', { name: '工作区设置' })
  const members = settings.getByRole('table', { name: '工作区成员' })
  await members.waitFor()
  await settings.getByRole('button', { name: '添加成员', exact: true }).click()
  const addMember = page.getByRole('dialog', { name: '添加成员', exact: true })
  await addMember.getByLabel('邮箱', { exact: true }).fill('new@example.test')
  await addMember.getByLabel('初始密码', { exact: true }).fill(password)
  assert.equal(await addMember.locator('form').evaluate(form => form.checkValidity()), false)
  await addMember.getByLabel('姓名', { exact: true }).fill('新成员姓名')
  await addMember.getByRole('button', { name: '添加成员', exact: true }).click()
  await addMember.waitFor({ state: 'hidden' })
  assert.equal((await adminData()).users.find(user => user.email === 'new@example.test').name, '新成员姓名')
  assert.ok(await members.evaluate(table => table.parentElement.scrollHeight > table.parentElement.clientHeight))
  const memberSearch = settings.getByRole('searchbox', { name: '搜索成员' })
  await memberSearch.fill('USER24@example.test')
  const memberRow = members.getByRole('row', { name: /成员 24/ })
  await memberRow.waitFor()
  assert.equal(await members.getByRole('row').count(), 2)
  assert.ok(await memberSearch.evaluate(node => node === document.activeElement))

  await memberRow.getByRole('button', { name: '管理 成员 24' }).click()
  const management = page.getByRole('dialog', { name: '管理成员' })
  await management.getByLabel('新密码').fill('replacement-password')
  await management.getByRole('button', { name: '重置密码' }).click()
  await management.waitFor({ state: 'hidden' })
  const member = await browser.newContext({ baseURL: base })
  t.after(() => member.close())
  assert.equal((await member.request.post('/api/login', { data: { email: target.email, password: 'replacement-password' } })).status(), 200)
  await memberRow.getByRole('button', { name: '管理 成员 24' }).click()
  await management.getByRole('button', { name: '停用账号' }).click()
  await page.getByRole('dialog', { name: '停用账号' }).getByRole('button', { name: '确认停用' }).click()
  await memberRow.getByText('已停用').waitFor()
  assert.equal((await member.request.get('/api/spaces')).status(), 401)
  await memberRow.getByRole('button', { name: '管理 成员 24' }).click()
  await management.getByRole('button', { name: '启用账号' }).click()
  await memberRow.getByText('正常').waitFor()

  await settings.getByRole('button', { name: '用户组', exact: true }).click()
  await settings.getByRole('searchbox', { name: '搜索用户组' }).fill('编辑')
  await settings.getByRole('button', { name: '管理 编辑组 成员' }).click()
  await settings.getByRole('button', { name: '添加组成员', exact: true }).click()
  const groupPicker = page.getByRole('dialog', { name: '添加组成员' })
  await groupPicker.getByRole('searchbox', { name: '搜索成员' }).fill(target.email)
  await groupPicker.getByRole('button', { name: '添加 成员 24' }).click()
  await groupPicker.getByText('没有匹配的成员').waitFor()
  await groupPicker.getByRole('button', { name: '关闭', exact: true }).click()
  const groupMembers = settings.getByRole('table', { name: '组成员' })
  await groupMembers.getByRole('row', { name: /成员 24/ }).waitFor()
  assert.ok((await adminData()).members.some(item => item.group_id === group.id && item.user_id === target.id))

  await settings.getByRole('button', { name: '空间与权限', exact: true }).click()
  await settings.getByLabel('空间默认权限').selectOption('view')
  await Promise.all([
    page.waitForResponse(response => response.url().endsWith('/api/admin') && response.request().postDataJSON()?.defaultRole === 'view'),
    settings.getByRole('button', { name: '更新空间', exact: true }).click(),
  ])
  assert.ok((await adminData()).spaces.some(item => item.defaultRole === 'view'))
  assert.equal(await settings.getByRole('button', { name: '添加授权', exact: true }).count(), 0)
})
