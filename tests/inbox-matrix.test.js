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
  }
  const events = kinds.flatMap(Kind => Kind === 'pageTask'
    ? Object.keys(taskLabels).map((Detail, i) => ({ Kind, Detail, Request: i + 1, Block: 'kb-' + String(i + 1).padStart(32, '0') }))
    : [{ Kind, Detail: detail[Kind] || '' }])
  const fixture = events.map((event, i) => ({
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
      assert.ok(text.trim() && !/undefined|null|\[object |NaN|Invalid Date/.test(text), Kind + ' in ' + language)
      if (language === 'en') assert.doesNotMatch(text, /\p{Script=Han}/u, Kind + ' in English')
      else assert.match(text, /\p{Script=Han}/u, Kind + ' in ' + language)
    }
    assert.ok(await body.evaluate(node => node.scrollWidth <= node.clientWidth))
    assert.deepEqual(errors, [])
  }
})
