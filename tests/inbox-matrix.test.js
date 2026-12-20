import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFile } from 'node:fs/promises'
import { testWorkspace } from './test-workspace.js'

async function publishedKinds(doc) {
  const text = await readFile(new URL('../docs/' + doc, import.meta.url), 'utf8')
  return Array.from(text.matchAll(/^\| [^|]+ \| [^|]+?`(\w+)`/gm), hit => hit[1])
}

test('all documented inbox events render in three languages on a narrow screen', async t => {
  const kinds = await publishedKinds('notifications.md')
  const en = await publishedKinds('notifications.en.md')
  assert.ok(kinds.length)
  assert.equal(new Set(kinds).size, kinds.length)
  assert.deepEqual(en.sort(), [...kinds].sort())
  assert.ok(kinds.includes('pageTask'))
  const taskLabels = {
    assigned: { en: 'A task was assigned to you', 'zh-CN': '有任务指派给你', 'zh-TW': '有任務指派給你' },
    reassigned: { en: 'A task was reassigned to you', 'zh-CN': '有任务改派给你', 'zh-TW': '有任務改派給你' },
    soon: { en: 'Task due tomorrow', 'zh-CN': '任务明天到期', 'zh-TW': '任務明天到期' },
    overdue: { en: 'Task overdue', 'zh-CN': '任务已逾期', 'zh-TW': '任務已逾期' },
    feedback: { en: 'Completion reported', 'zh-CN': '任务已收到完成反馈', 'zh-TW': '任務已收到完成回饋' },
  }
  const detail = {
    spaceUpdate: '邀请你加入空间', pageVerification: 'assigned', pageFeedback: 'pending', reviewResult: 'published',
    personalQuota: '80%', spaceQuota: '85%', memberQuota: '95%', shareResult: '2', shareRevoked: '3',
    pageAccessRequest: 'read', pageAccessResult: 'approved', signupApproval: 'demo@example.test',
    apiFailure: 'api.page 404',
  }
  const events = kinds.flatMap(Kind => Kind === 'pageTask'
    ? Object.keys(taskLabels).map((Detail, i) => ({ Kind, Detail, Request: i + 1, Block: 'kb-' + String(i + 1).padStart(32, '0') }))
    : [{ Kind, Detail: detail[Kind] || '' }])
  const fixture = events.map((event, i) => ({
    Request: event.Kind.startsWith('api') ? 37 : 0,
    ...event, ID: i + 1, Title: 'Demo <img src=x>', Actor: 'Editor',
    Created: 1767225600, Day: '2026-12-20', To: 1799107200, Updates: 2, Page: 1, Space: 1, Seen: true,
  }))
  const { context, request } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(10000)
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/api/notifications', route => route.fulfill({ json: fixture }))
  await page.setViewportSize({ width: 360, height: 760 })
  for (const language of ['en', 'zh-CN', 'zh-TW']) {
    assert.ok((await request.put('/api/account/preferences', { data: { language, theme: 'light' } })).ok())
    await page.goto('/')
    await page.locator('.workspace-nav-controls button:visible').first().click()
    await page.locator('[data-notification-bell]').click()
    const body = page.locator('.inbox-dialog .inbox-body')
    const labels = body.locator('[data-key]')
    await labels.first().waitFor()
    const rows = await labels.allTextContents()
    assert.equal(rows.length, fixture.length)
    assert.equal(await body.locator('img').count(), 0)
    for (const [i, text] of rows.entries()) {
      const { Kind, Detail, Title } = fixture[i]
      if (Kind === 'pageTask') assert.equal(text, Title + ' · ' + taskLabels[Detail][language], Detail + ' in ' + language)
      if (Kind.startsWith('api')) assert.match(text, /#37\b/)
      if (Kind === 'apiFailure') assert.match(text, /api\.page 404/)
      assert.ok(text.trim() && !/undefined|null|\[object |NaN|Invalid Date/.test(text), Kind + ' in ' + language)
      if (language === 'en') assert.doesNotMatch(text, /\p{Script=Han}/u, Kind + ' in English')
      else assert.match(text, /\p{Script=Han}/u, Kind + ' in ' + language)
    }
    assert.ok(await body.evaluate(node => node.scrollWidth <= node.clientWidth))
    assert.deepEqual(errors, [])
  }
})

test('API credential activity stays in the owner inbox in all three languages', async t => {
  const { context, request } = await testWorkspace(t)
  const { user, workspaceGeneration } = await (await request.get('/api/session')).json()
  const headers = { 'X-Knovia-Workspace': `knovia.${user.id}.${workspaceGeneration || ''}` }
  const enabled = await request.put('/api/admin/integrations', { headers, data: { enabled: true, revision: 0 } })
  assert.ok(enabled.ok())
  const created = await request.post('/api/account/tokens', { headers, data: {
    purpose: 'confidential purpose', actions: ['read'], spaces: [1], expiresAt: Math.floor(Date.now() / 1000) + 7200,
  } })
  assert.equal(created.status(), 201)
  const { id, revision } = await created.json()
  const path = '/api/account/tokens/' + id
  const rotated = await request.post(path, { headers, data: { revision, action: 'rotate' } })
  assert.ok(rotated.ok())
  const current = await rotated.json()
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/')
  const status = await page.evaluate(async value => (await fetch('/api/v1/pages/9999', { headers: { Authorization: 'Bearer ' + value } })).status, current.token)
  assert.equal(status, 404)
  const revoked = await request.post(path, { headers, data: { revision: current.revision, action: 'revoke' } })
  assert.ok(revoked.ok())
  const alerts = await (await request.get('/api/notifications')).json()
  assert.deepEqual(alerts.map(a => a.Kind).sort(), ['apiCreated', 'apiFailure', 'apiRevoked', 'apiRotated'])
  assert.ok(!JSON.stringify(alerts).includes('confidential purpose') && !JSON.stringify(alerts).includes(current.token))
  await page.setViewportSize({ width: 360, height: 740 })
  for (const [language, action, expires] of [['en', 'API credentials', /expires/i], ['zh-CN', 'API 凭证', /到期/], ['zh-TW', 'API 憑證', /到期/]]) {
    assert.ok((await request.put('/api/account/preferences', { data: { language, theme: 'light' } })).ok())
    await page.goto('/')
    await page.locator('.workspace-nav-controls button:visible').first().click()
    await page.locator('[data-notification-bell]').click()
    const body = page.locator('.inbox-dialog .inbox-body')
    await body.locator('[data-key^=api]').first().waitFor()
    const labels = await body.locator('[data-key^=api]').allTextContents()
    assert.equal(labels.length, 4)
    for (const label of labels) {
      assert.match(label, expires)
      if (language === 'en') assert.doesNotMatch(label, /\p{Script=Han}/u)
    }
    const failure = body.locator('[data-key^=apiFailure]')
    assert.match(await failure.textContent(), /404/)
    await failure.click()
    await page.locator('.inbox-dialog').getByRole('button', { name: action, exact: true }).click()
    await page.getByRole('heading', { name: action, exact: true }).waitFor()
  }
})
