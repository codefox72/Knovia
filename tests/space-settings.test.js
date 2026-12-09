import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'

async function openWorkspace(t) {
  const dir = await mkdtemp(join(tmpdir(), 'wenku-space-settings-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const binary = join(dir, 'wenku')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listener = createServer()
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve))
  const listen = `127.0.0.1:${listener.address().port}`
  await new Promise(resolve => listener.close(resolve))
  const baseURL = `http://${listen}`
  const child = spawn(binary, ['-listen', listen, '-data', dir])
  t.after(() => child.exitCode !== null || child.signalCode !== null ? undefined : new Promise(resolve => {
    child.once('exit', resolve)
    child.kill()
  }))
  for (let attempt = 0; attempt < 50; attempt++) {
    if (await fetch(`${baseURL}/api/session`).then(res => res.ok).catch(() => false)) break
    await delay(100)
  }

  const browser = process.env.WENKU_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.WENKU_CHROME || undefined })
  t.after(() => browser.close())
  const workspace = await browser.newPage({ baseURL })
  const manager = await browser.newPage({ baseURL })
  workspace.setDefaultTimeout(5000)
  manager.setDefaultTimeout(5000)
  return { workspace, manager }
}

test('a workspace admin delegates one space and its manager edits the space default', { timeout: 60000 }, async t => {
  const { workspace, manager } = await openWorkspace(t)
  const request = workspace.request
  const password = 'initial-password'
  const setup = await request.post('/api/setup', { data: { name: '周凡', email: 'admin@example.test', password } })
  assert.equal(setup.status(), 201, await setup.text())
  const change = async data => {
    const response = await request.post('/api/admin', { data })
    assert.equal(response.status(), 200, await response.text())
    return response.json()
  }
  const addUser = (name, email) => change({ action: 'user', name, email, password })
  await addUser('许岚', 'manager@example.test')
  await addUser('张琳', 'successor@example.test')
  const { users } = await addUser('陈东', 'inactive@example.test')
  const delegate = users.find(user => user.email === 'manager@example.test')
  const successor = users.find(user => user.email === 'successor@example.test')
  const inactive = users.find(user => user.email === 'inactive@example.test')
  await change({ action: 'status', user: inactive.id, suspended: true })
  const createSpace = async (name, open) => {
    const response = await request.post('/api/spaces', { data: { name, open } })
    assert.equal(response.status(), 201, await response.text())
    return response.json()
  }
  const managed = await createSpace('项目空间', false)
  const other = await createSpace('另一个空间', true)
  await change({ action: 'spaceAdmin', space: managed.id, user: 0 })

  await workspace.goto(`/?space=${managed.id}`)
  await workspace.getByRole('button', { name: '工作区设置', exact: true }).click()
  const settings = workspace.getByRole('dialog', { name: '工作区设置' })
  await settings.getByRole('button', { name: '空间与权限', exact: true }).click()
  const assignment = settings.getByRole('region', { name: '空间管理员' })
  await assignment.getByText('未设置', { exact: true }).waitFor()
  await assignment.getByRole('button', { name: '设置空间管理员' }).click()
  const picker = workspace.getByRole('dialog', { name: '设置空间管理员' })
  await picker.getByRole('columnheader', { name: '姓名', exact: true }).waitFor()
  const search = picker.getByRole('searchbox', { name: '搜索成员' })
  await search.fill(inactive.email)
  await picker.getByText('没有匹配的成员').waitFor()
  await search.fill('许岚')
  await picker.getByRole('button', { name: '设为管理员 许岚' }).click()
  await picker.waitFor({ state: 'hidden' })
  await assignment.getByText('许岚', { exact: true }).waitFor()

  const login = await manager.request.post('/api/login', { data: { email: delegate.email, password } })
  assert.equal(login.status(), 200, await login.text())
  await manager.goto(`/?space=${managed.id}`)
  const sidebar = manager.locator('#workspace-sidebar')
  const openScope = sidebar.getByRole('button', { name: '空间设置', exact: true })
  await openScope.click()
  const scoped = manager.getByRole('dialog', { name: '空间设置' })
  await scoped.getByRole('heading', { name: '空间与权限' }).waitFor()
  assert.equal(await scoped.getByRole('button', { name: /^(成员|用户组|系统设置|删除空间)/ }).count(), 0)
  assert.equal(await scoped.getByRole('region', { name: '空间管理员' }).count(), 0)
  assert.equal(await scoped.getByRole('combobox', { name: '要修改的空间' }).count(), 0)
  assert.equal(await sidebar.getByRole('button', { name: '工作区设置', exact: true, includeHidden: true }).count(), 0)

  await scoped.getByLabel('名称', { exact: true }).fill('项目知识库')
  await scoped.getByLabel('空间默认权限').selectOption('view')
  await Promise.all([
    manager.waitForResponse(response => response.url().endsWith(`/api/spaces/${managed.id}/settings`) && response.request().postDataJSON()?.defaultRole === 'view'),
    scoped.getByRole('button', { name: '更新空间' }).click(),
  ])
  const saved = await (await request.get('/api/admin')).json()
  assert.equal(saved.spaces.find(space => space.id === managed.id).defaultRole, 'view')
  assert.equal(await scoped.getByRole('button', { name: '添加授权' }).count(), 0)
  assert.equal(saved.spaces.find(space => space.id === managed.id).name, '项目知识库')
  await scoped.getByRole('button', { name: '关闭', exact: true }).click()
  await manager.getByRole('heading', { name: '项目知识库', exact: true }).waitFor()
  const switcher = sidebar.getByRole('combobox', { name: '选择空间' })
  assert.equal(await switcher.locator('option:checked').textContent(), '项目知识库')
  await switcher.selectOption(String(other.id))
  await manager.getByRole('heading', { name: other.name, exact: true }).waitFor()
  assert.equal(await openScope.count(), 0)

  await sidebar.getByRole('button', { name: '新建空间', exact: true }).click()
  const creation = manager.getByRole('dialog', { name: '新建空间' })
  await creation.getByLabel('空间名称').fill('成员创建的空间')
  await creation.getByLabel('空间默认权限').selectOption('none')
  const [created] = await Promise.all([
    manager.waitForResponse(response => response.url().endsWith('/api/spaces') && response.request().method() === 'POST'),
    creation.getByRole('button', { name: '创建空间' }).click(),
  ])
  assert.equal(created.status(), 201, await created.text())
  await manager.getByRole('heading', { name: '成员创建的空间', exact: true }).waitFor()
  await openScope.click()
  await scoped.getByRole('heading', { name: '空间与权限' }).waitFor()
  await scoped.getByRole('button', { name: '关闭', exact: true }).click()
  const spaces = (await (await request.get('/api/admin')).json()).spaces
  assert.equal(spaces.find(space => space.name === '成员创建的空间').admin_id, delegate.id)

  await assignment.getByRole('button', { name: '更换空间管理员' }).click()
  const replace = workspace.getByRole('dialog', { name: '更换空间管理员' })
  await replace.getByRole('searchbox', { name: '搜索成员' }).fill(successor.email)
  await replace.getByRole('button', { name: '设为管理员 张琳' }).click()
  await replace.waitFor({ state: 'hidden' })
  await assignment.getByText('张琳', { exact: true }).waitFor()
  await manager.goto(`/?space=${managed.id}`)
  await manager.getByRole('heading', { name: '项目知识库', exact: true }).waitFor()
  assert.equal(await openScope.count(), 0)
  await assignment.getByRole('button', { name: '移除空间管理员' }).click()
  await assignment.getByText('未设置', { exact: true }).waitFor()
  const after = await (await request.get('/api/admin')).json()
  assert.equal(after.spaces.find(space => space.id === managed.id).admin_id, 0)
})

test('the workspace admin can revoke or approve a space manager’s deletion request', { timeout: 60000 }, async t => {
  const { workspace, manager } = await openWorkspace(t)
  const password = 'initial-password'
  const post = async (request, path, data, status) => {
    const result = await request.post(path, { data })
    assert.equal(result.status(), status, await result.text())
    return result.json()
  }
  await post(workspace.request, '/api/setup', { name: '周凡', email: 'admin@example.test', password }, 201)
  await post(workspace.request, '/api/admin', { action: 'user', name: '许岚', email: 'manager@example.test', password }, 200)
  await post(manager.request, '/api/login', { email: 'manager@example.test', password }, 200)
  const space = await post(manager.request, '/api/spaces', { name: '项目归档', open: true }, 201)
  const page = await post(manager.request, '/api/pages', { space: space.id, title: '会议记录' }, 201)

  await manager.goto(`/?space=${space.id}`)
  await manager.getByRole('button', { name: '空间设置', exact: true }).click()
  const scoped = manager.getByRole('dialog', { name: '空间设置' })
  const deletion = scoped.getByRole('region', { name: '删除空间' })
  const apply = deletion.getByRole('button', { name: '申请删除空间', exact: true })
  const submit = async () => {
    await apply.click()
    const confirmation = manager.getByRole('dialog', { name: '申请删除空间' })
    await confirmation.getByRole('button', { name: '提交删除申请' }).click()
    await confirmation.waitFor({ state: 'hidden' })
    await deletion.getByText('等待系统管理员确认', { exact: false }).waitFor()
  }
  await submit()
  assert.equal(await apply.count(), 0)
  assert.equal((await manager.request.get(`/api/pages/${page.id}`)).status(), 200)

  await workspace.goto(`/?space=${space.id}`)
  await workspace.getByRole('button', { name: '工作区设置', exact: true }).click()
  const settings = workspace.getByRole('dialog', { name: '工作区设置' })
  await settings.getByRole('button', { name: '空间与权限', exact: true }).click()
  const queue = settings.getByRole('region', { name: '空间删除申请' })
  const approval = queue.getByRole('button', { name: '查看并确认删除 项目归档' })
  await approval.waitFor()
  await queue.getByRole('button', { name: '撤销删除申请 项目归档' }).click()
  await queue.getByText('暂无删除申请').waitFor()
  assert.equal((await workspace.request.get(`/api/pages/${page.id}`)).status(), 200)

  await deletion.getByRole('button', { name: '刷新申请状态' }).click()
  await submit()
  await queue.getByRole('button', { name: '刷新申请状态' }).click()
  await approval.click()
  const confirmation = workspace.getByRole('dialog', { name: '永久删除空间' })
  await confirmation.getByText('许岚', { exact: false }).waitFor()
  const queued = await (await workspace.request.get('/api/admin')).json()
  const request = queued.spaceDeletions.find(entry => entry.space_id === space.id)
  const cancelled = await workspace.request.delete(`/api/spaces/${space.id}/deletion/${request.id}`)
  assert.equal(cancelled.status(), 200, await cancelled.text())
  await deletion.getByRole('button', { name: '刷新申请状态' }).click()
  await submit()
  await confirmation.getByRole('button', { name: '确认删除空间' }).click()
  await confirmation.getByRole('alert').getByText('删除申请或空间状态已变更', { exact: false }).waitFor()
  assert.equal((await manager.request.get(`/api/pages/${page.id}`)).status(), 200)
  await confirmation.getByRole('button', { name: '刷新申请状态' }).click()
  await confirmation.waitFor({ state: 'hidden' })

  await approval.click()
  await confirmation.getByRole('button', { name: '确认删除空间' }).click()
  await confirmation.waitFor({ state: 'hidden' })
  assert.equal((await workspace.request.get(`/api/pages/${page.id}`)).status(), 404)
  assert.equal((await manager.request.get(`/api/spaces/${space.id}/settings`)).status(), 404)
})

test('page permissions grant inherited read access without enabling public sharing', { timeout: 60000 }, async t => {
  const { workspace, manager } = await openWorkspace(t)
  const password = 'initial-password'
  const request = workspace.request
  assert.equal((await request.post('/api/setup', { data: { name: '管理员', email: 'admin@example.test', password } })).status(), 201)
  assert.equal((await request.post('/api/admin', { data: { action: 'user', name: '成员', email: 'member@example.test', password } })).status(), 200)
  assert.equal((await manager.request.post('/api/login', { data: { email: 'member@example.test', password } })).status(), 200)
  for (let index = 1; index <= 8; index++) {
    const added = await request.post('/api/admin', { data: { action: 'user', name: `测试成员 ${index}`, email: `test${index}@example.test`, password } })
    assert.equal(added.status(), 200)
  }
  const rootResponse = await request.post('/api/pages', { data: { space: 1, title: '授权目录' } })
  assert.equal(rootResponse.status(), 201)
  const root = await rootResponse.json()
  const childResponse = await request.post('/api/pages', { data: { space: 1, parent: root.id, title: '继承页面' } })
  assert.equal(childResponse.status(), 201)
  const child = await childResponse.json()
  await workspace.goto(`/?page=${root.id}`)
  await workspace.getByRole('button', { name: '更多', exact: true }).click()
  await workspace.getByRole('menuitem', { name: '页面权限', exact: true }).click()
  const dialog = workspace.getByRole('dialog', { name: '页面权限' })
  const table = dialog.getByRole('table', { name: '页面授权' })
  await table.getByRole('columnheader', { name: '授权对象' }).waitFor()
  await table.getByText('暂无单独授权').waitFor()
  await dialog.getByRole('button', { name: '添加授权' }).click()
  const picker = workspace.getByRole('dialog', { name: '添加授权' })
  await picker.getByRole('button', { name: '下一页' }).click()
  await picker.getByRole('status').getByText(/9–10/).waitFor()
  await picker.getByRole('searchbox', { name: '搜索用户或用户组' }).fill('member@example.test')
  await picker.getByRole('button', { name: /成员/ }).click()
  await table.getByText('可查看', { exact: true }).waitFor()
  await table.getByRole('button', { name: '编辑', exact: true }).click()
  await table.getByLabel('权限', { exact: true }).selectOption('none')
  await table.getByRole('button', { name: '完成', exact: true }).click()
  await table.getByText('不可查看', { exact: true }).waitFor()
  await dialog.getByRole('button', { name: '保存权限' }).click()
  await dialog.waitFor({ state: 'hidden' })
  assert.equal((await manager.request.get(`/api/pages/${child.id}`)).status(), 404)
  await workspace.getByRole('button', { name: '更多', exact: true }).click()
  await workspace.getByRole('menuitem', { name: '页面权限', exact: true }).click()
  await table.getByRole('row', { name: /成员/ }).waitFor()
  await table.getByRole('button', { name: '编辑', exact: true }).click()
  await table.getByLabel('权限', { exact: true }).selectOption('view')
  await dialog.getByRole('button', { name: '保存权限' }).click()
  await dialog.waitFor({ state: 'hidden' })
  const permitted = await manager.request.get(`/api/pages/${child.id}`)
  assert.equal(permitted.status(), 200)
  assert.equal((await permitted.json()).writable, false)
  assert.equal((await manager.request.get(`/api/public/${child.shareId}`)).status(), 404)
  await workspace.getByRole('button', { name: '更多', exact: true }).click()
  await workspace.getByRole('menuitem', { name: '页面权限', exact: true }).click()
  await table.getByRole('row', { name: /成员/ }).getByRole('button', { name: '移除授权' }).click()
  await table.getByText('暂无单独授权').waitFor()
  await dialog.getByRole('button', { name: '保存权限' }).click()
  await dialog.waitFor({ state: 'hidden' })
  assert.equal((await (await manager.request.get(`/api/pages/${child.id}`)).json()).writable, true)
  const all = await (await request.get('/api/admin')).json()
  const seeded = await request.put(`/api/pages/${root.id}/permissions`, { data: {
    restricted: true, grants: all.users.map(user => ({ user: user.id, role: 'view' })),
  } })
  assert.equal(seeded.status(), 200, await seeded.text())
  await workspace.getByRole('button', { name: '更多', exact: true }).click()
  await workspace.getByRole('menuitem', { name: '页面权限', exact: true }).click()
  await dialog.getByRole('button', { name: '下一页' }).click()
  await dialog.getByRole('status').getByText(/9–10/).waitFor()
  await dialog.getByRole('searchbox', { name: '搜索已授权对象' }).fill('member@example.test')
  assert.equal(await table.getByRole('row').count(), 2)
  assert.equal(await table.getByRole('combobox').count(), 0)
  await dialog.getByRole('button', { name: '保存权限' }).click()
  await dialog.waitFor({ state: 'hidden' })
  const saved = await (await request.get(`/api/pages/${root.id}/permissions`)).json()
  assert.equal(saved.grants.length, 10)


})
