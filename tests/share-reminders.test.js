import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('creator reminders use a local deadline and drop the title and action if the share is retired', async t => {
  const { context, create } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '临时发布清单' })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const alert = { Kind: 'shareExpiry', ID: 530, Page: doc.id, Space: 1, Title: doc.title,
    Seen: true, Created: Math.floor(Date.now() / 1000), To: Math.floor(Date.now() / 1000) + 3600 }
  let active = true
  await page.route('**/api/notifications', route => route.fulfill({ json: active ? [alert] : [] }))
  await page.route('**/api/notifications/shareExpiry/530', route =>
    route.fulfill(active ? { json: alert } : { status: 404, json: { error: '通知失效' } }))
  await page.goto('/?page=' + doc.id)
  await page.getByRole('button', { name: '通知', exact: true }).click()
  await page.getByRole('button', { name: /临时发布清单.*站外分享将在/ }).click()
  const detail = page.getByRole('dialog', { name: '通知详情' })
  const action = detail.getByRole('button', { name: '查看分享' })
  await action.waitFor()
  assert.match(await detail.innerText(), /\d{1,2}:\d{2}/)
  active = false
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await detail.getByText('这条通知已失效或你已无权查看。').waitFor()
  assert.doesNotMatch(await detail.innerText(), /临时发布清单/)
  assert.equal(await action.count(), 0)
})
