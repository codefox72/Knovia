import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('group settings start empty and remain independent of personal messages in each language', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  for (const [language, approval, settings] of [
    ['zh-CN', '群推送授权', '空间群推送'],
    ['zh-TW', '群推送授權', '空間群推送'],
    ['en', 'Group delivery approvals', 'Space group delivery'],
  ]) {
    assert.equal((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).status(), 200)
    for (const [route, name] of [['group-hooks', approval], ['space-hooks', settings]]) {
      await page.goto('/?settings=' + route)
      await page.getByRole(route === 'space-hooks' ? 'region' : 'heading', { name, exact: true }).waitFor()
      assert.equal(await page.locator('input[name="enabled"],input[name="username"]').count(), 0)
    }
  }
})

test('only approved subscriptions are editable and copying leaves the new destination off', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.setViewportSize({ width: 320, height: 680 })
  const dest = { key: 'delivery', destination: 'Delivery <img>', host: 'f•••n', platform: 'feishu', revision: 42, tested: false, enabled: false, kinds: [], spaces: [], logs: [] }
  const data = { connections: [dest], kinds: ['published', 'review'], spaces: [{ id: 1, name: 'Docs' }] }
  const calls = []
  await page.route('**/api/admin/group-hooks**', route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: data })
    const body = route.request().postDataJSON()
    calls.push(body)
    if (body.action === 'test') dest.tested = true
    else Object.assign(dest, body)
    return route.fulfill({ json: null })
  })
  await page.goto('/?settings=group-hooks')
  await page.getByRole('heading', { name: dest.destination }).waitFor()
  assert.equal(await page.getByRole('switch', { name: '启用此群推送连接' }).isEnabled(), false)
  await page.getByRole('button', { name: '测试连接' }).click()
  await page.getByRole('switch', { name: '启用此群推送连接' }).check()
  await page.getByText(/所选空间的管理员.*订阅/).waitFor()
  const savedState = page.locator('.connection-heading span')
  assert.equal(await savedState.innerText(), '未启用 · 测试通过')
  await page.getByRole('checkbox', { name: 'Docs' }).check()
  await page.getByRole('checkbox', { name: '正式发布' }).check()
  await page.getByRole('button', { name: '保存', exact: true }).click()
  await page.getByRole('dialog').getByText(/事件编号/).waitFor()
  await page.getByRole('button', { name: '确认保存' }).click()
  await page.getByText('设置已保存').waitFor()
  assert.equal(await savedState.innerText(), '已启用')
  assert.deepEqual(calls, [{ action: 'test', revision: 42 }, { action: 'save', revision: 42, enabled: true, spaces: [1], kinds: ['published'] }])
  const item = { ...dest, name: '', enabled: false, kinds: [], approved: ['published'], roots: [], authorizer: 0, retries: 3, template: 'standard', language: 'zh-CN' }
  const space = { connections: [item, { ...item, key: 'other', destination: 'Other' }], managers: [{ id: 1, name: '作者' }], pages: [{ id: 9, title: 'Manual' }] }
  await page.route('**/api/spaces/1/group-hooks**', route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: space })
    const body = route.request().postDataJSON()
    calls.push(body)
    Object.assign(space.connections.find(c => route.request().url().endsWith('/' + c.key)), body)
    return route.fulfill({ json: null })
  })
  await page.goto('/?settings=space-hooks')
  const first = page.getByRole('region', { name: dest.destination, exact: true })
  await first.getByLabel('连接名称').fill('Alerts')
  assert.equal(await first.getByRole('checkbox', { name: '审阅结果' }).count(), 0)
  await first.getByRole('checkbox', { name: '正式发布' }).check()
  await first.getByRole('checkbox', { name: /Manual/ }).check()
  await first.getByRole('switch', { name: '启用本空间的群推送' }).check()
  await first.getByRole('button', { name: '保存', exact: true }).click()
  await page.getByRole('button', { name: '确认保存' }).click()
  await page.getByText('设置已保存').waitFor()
  assert.deepEqual(calls[2], { action: 'save', revision: 42, name: 'Alerts', authorizer: 1, language: 'zh-CN', template: 'standard', retries: 3, enabled: true, kinds: ['published'], roots: [9] })
  const other = page.getByRole('region', { name: 'Other', exact: true })
  await other.getByRole('button', { name: '复制配置' }).click()
  assert.equal(await other.getByLabel('连接名称').inputValue(), 'Alerts')
  assert.equal(await other.getByRole('switch', { name: '启用本空间的群推送' }).isChecked(), false)
  assert.equal(await other.getByRole('checkbox', { name: /Manual/ }).isChecked(), true)
  assert.equal(await page.locator('[name="url"],[name="secret"],[name="username"],[name="channel"]').count(), 0)
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
  assert.equal(calls.length, 3)
})

test('delivery export checks current approval and never downloads stale details after access loss', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.setViewportSize({ width: 320, height: 680 })
  const entry = { event: 'old', status: 'sent', kind: 'test', duration: 52, attempt: 1, created: 1700000000 }
  const item = { destination: 'X'.repeat(125), key: 'ops', revision: 14, host: 'a•••t', platform: 'generic', logs: [entry], spaces: [], kinds: [] }
  let denied = false
  const calls = []
  await page.route('**/api/admin/group-hooks**', route => {
    if (route.request().method() === 'POST') calls.push(route.request().postDataJSON())
    if (denied) return route.fulfill({ status: 403, json: { error: '已失去权限' } })
    if (route.request().method() === 'POST') return route.fulfill({ json: [{ ...entry, event: 'new', diagnostic: 'private' }] })
    return route.fulfill({ json: { connections: [item], spaces: [], kinds: ['published'] } })
  })
  const downloads = []
  page.on('download', download => downloads.push(download))
  await page.goto('/?settings=group-hooks')
  await page.getByText('投递记录').click()
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
  const save = page.getByRole('button', { name: '导出记录' })
  const result = page.waitForEvent('download')
  await save.click()
  const stream = await (await result).createReadStream()
  let raw = ''
  for await (const data of stream) raw += data
  assert.deepEqual(JSON.parse(raw), [{ ...entry, event: 'new' }])
  assert.deepEqual(calls, [{ action: 'export', revision: 14 }])
  denied = true
  await save.click()
  await page.getByText('已失去权限').first().waitFor()
  assert.equal(downloads.length, 1)
  assert.equal(await page.getByText('old').count(), 0)
})

test('large directories keep selected scopes through bounded searches and use desktop columns', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  await page.setViewportSize({ width: 1400, height: 900 })
  page.setDefaultTimeout(5000)
  const item = { destination: 'Group A', key: 'alpha', revision: 9, host: 'a•••t', platform: 'generic', logs: [], approved: ['published'], kinds: ['published'], roots: [752], name: 'Team', template: 'standard', retries: 3, tested: true, enabled: true }
  const data = {
    connections: [item, { ...item, destination: 'Group B', key: 'beta' }],
    pages: Array.from({ length: 50 }, (_, i) => ({ id: i + 1, title: 'Topic ' + (i + 1) })),
    selectedPages: [{ id: 752, title: 'Topic 752' }], next: 50,
    managers: [{ id: 1, name: 'Author' }],
  }
  let saved
  await page.route('**/api/spaces/1/group-hooks**', route => {
    const query = new URL(route.request().url()).searchParams
    if (query.has('picker')) {
      const id = Number(query.get('query'))
      return route.fulfill({ json: { rows: [{ id, title: 'Topic ' + id }], next: 0 } })
    }
    if (route.request().method() === 'GET') return route.fulfill({ json: data })
    saved = route.request().postDataJSON()
    return route.fulfill({ json: null })
  })
  await page.goto('/?settings=space-hooks')
  const card = page.getByRole('region', { name: 'Group A', exact: true })
  await card.waitFor()
  assert.ok((await card.locator('[name=roots]').count()) <= 101)
  assert.equal((await card.boundingBox()).y, (await page.getByRole('region', { name: 'Group B', exact: true }).boundingBox()).y)
  await card.getByRole('searchbox').fill('1498')
  await card.getByLabel(/Topic 1498/).check()
  await card.getByRole('searchbox').fill('1444')
  await card.getByRole('button', { name: '保存', exact: true }).click()
  await page.getByRole('button', { name: '确认保存' }).click()
  await page.getByText('设置已保存').waitFor()
  assert.deepEqual(saved.roots, [752, 1498])
})

test('a delayed export rechecks the live role before download and audit filters separate group actions', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const item = { destination: 'Ops', key: 'ops', revision: 14, host: 'a•••t', platform: 'generic', spaces: [], kinds: [],
    logs: [{ event: 'old', status: 'sent', kind: 'test', duration: 52, attempt: 1, created: 1700000000 }] }
  let denied = false
  await page.route('**/api/admin/group-hooks**', route => {
    if (route.request().method() === 'POST') {
      denied = true
      return route.fulfill({ json: item.logs })
    }
    if (denied) return route.fulfill({ status: 403, json: { error: '已失去权限' } })
    return route.fulfill({ json: { connections: [item], spaces: [], kinds: ['published'] } })
  })
  const downloads = []
  page.on('download', d => downloads.push(d))
  await page.goto('/?settings=group-hooks')
  await page.getByText('投递记录').click()
  await page.getByRole('button', { name: '导出记录' }).click()
  await page.getByText('已失去权限').first().waitFor()
  assert.equal(downloads.length, 0)
  for (const [name, route] of [['保存群推送授权', 'audit'], ['保存群推送订阅', 'space-audit']]) {
    await page.goto('/?settings=' + route)
    await page.getByRole('combobox', { name: '动作', exact: true }).click()
    await page.getByRole('option', { name, exact: true }).waitFor()
  }
})

test('workspace approvals page through spaces and keep existing and new selections across searches', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(4500)
  const item = { destination: 'Group A', key: 'alpha', revision: 9, host: 'a•••t', platform: 'generic', logs: [], kinds: ['published'], spaces: [1001], tested: true, enabled: true }
  const rows = first => Array.from({ length: 50 }, (_, i) => ({ id: i + first, name: 'Team ' + (i + first) }))
  const data = { connections: [item, { ...item, destination: 'Group B', key: 'beta' }], spaces: rows(1), next: 50, kinds: ['published'] }
  let saved
  await page.route('**/api/admin/group-hooks**', route => {
    const q = new URL(route.request().url()).searchParams
    if (q.has('picker')) {
      if (q.get('query') === 'Team 123') return route.fulfill({ json: { rows: [{ id: 123, name: 'Team 123' }], next: 0 } })
      assert.equal(q.get('after'), '50')
      return route.fulfill({ json: { rows: rows(51), next: 100 } })
    }
    if (route.request().method() === 'GET') return route.fulfill({ json: data })
    saved = route.request().postDataJSON()
    return route.fulfill({ json: null })
  })
  await page.goto('/?settings=group-hooks')
  const card = page.getByRole('region', { name: 'Group A', exact: true })
  const other = page.getByRole('region', { name: 'Group B', exact: true })
  await card.getByRole('button', { name: '下一页' }).click()
  await card.getByLabel(/Team 99/).check()
  await card.getByRole('searchbox').fill('Team 123')
  await card.getByLabel(/Team 123/).check()
  assert.equal(await other.getByRole('searchbox').inputValue(), '')
  assert.equal(await other.locator('[name=spaces]:checked').count(), 1)
  await card.getByRole('button', { name: '保存', exact: true }).click()
  await page.getByRole('button', { name: '确认保存' }).click()
  await page.getByText('设置已保存').waitFor()
  assert.deepEqual(saved.spaces, [1001, 99, 123])
})

test('a workspace receiver refusal opens the workspace approval screen', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(4500)
  const alert = { ID: 7, Title: 'Delivery', Kind: 'groupHookFailure', Space: 0, Seen: true, Detail: 'batch' }
  await page.route('**/api/notifications', route => route.fulfill({ json: [alert] }))
  await page.route('**/api/notifications/groupHookFailure/7', route => route.fulfill({ json: alert }))
  await page.goto('/?notifications=1')
  const dialog = page.locator('.inbox-dialog')
  await dialog.getByRole('button', { name: /Delivery/ }).click()
  await dialog.getByRole('button', { name: '群推送授权' }).click()
  await page.getByRole('heading', { name: '群推送授权' }).waitFor()
})

test('space push channels show the effective destination, preview a draft and clear back to defaults', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.setViewportSize({ width: 320, height: 640 })
  const item = { key: 'chat', name: 'Ops', destination: 'Ops', host: 'm•••t', platform: 'mattermost', revision: 42, tested: true,
    enabled: true, kinds: ['published'], approved: ['published'], channel: '', defaultChannel: 'team', roots: [], authorizer: 1,
    retries: 3, template: 'standard', language: 'zh-CN', logs: [] }
  const calls = []
  await page.route('**/api/spaces/1/group-hooks**', route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { connections: [item], managers: [{ id: 1, name: '作者' }], pages: [] } })
    const body = route.request().postDataJSON()
    calls.push(body)
    if (body.action === 'save') item.channel = body.channel
    return route.fulfill({ json: null })
  })
  await page.goto('/?settings=space-hooks')
  const channel = page.getByLabel('空间推送频道（选填）')
  await page.getByText(/工作区默认频道.*#team/).first().waitFor()
  await channel.fill('#deploy')
  await page.getByRole('button', { name: '测试连接' }).click()
  await page.getByText(/请在目标频道核对/).first().waitFor()
  assert.equal(calls[0].channel, '#deploy')
  assert.equal(await channel.inputValue(), '#deploy')
  async function save() {
    await page.getByRole('button', { name: '保存', exact: true }).click()
    await page.getByRole('button', { name: '确认保存' }).click()
    await page.getByRole('dialog').waitFor({ state: 'detached' })
  }
  await save()
  assert.equal(calls[1].channel, '#deploy')
  await channel.fill('')
  await save()
  assert.equal(calls[2].channel, '')
  assert.equal(calls[2].expectedDefault, 'team')
  item.defaultChannel = ''
  await page.reload()
  await page.getByText(/使用 Webhook 自带频道/).first().waitFor()
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
})
