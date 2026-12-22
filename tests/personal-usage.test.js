import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('my usage lists every joined space with or without AI and preserves the personal total', async t => {
  const { context, create, request } = await testWorkspace(t)
  const team = await create('/api/spaces', { name: '产品工作组' })
  for (const [space, text] of [[1, 'abcdef'], [team.id, '12345']]) {
    const doc = await create('/api/pages', { space, title: '用量验证' })
    const response = await request.post('/api/pages/' + doc.id + '/files', {
      multipart: { file: { name: 'text.txt', mimeType: 'text/plain', buffer: Buffer.from(text) } },
    })
    assert.equal(response.status(), 201)
  }
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?space=' + team.id + '&settings=usage')
  const table = page.getByRole('table', { name: '各空间用量' })
  const row = name => table.locator('tbody tr').filter({ hasText: name })
  await row('全部空间').getByText('11 B / 5 GiB').waitFor()
  assert.doesNotMatch(await page.locator('.personal-usage').innerText(), /\b(?:null|undefined)\b/)
  await row('知识库').getByText('6 B / 不限').waitFor()
  await row('产品工作组').getByText('5 B / 不限').waitFor()
  await row('产品工作组').getByText('AI 未开启', { exact: true }).waitFor()
  await page.route('**/api/account/answers/limits', route => route.fulfill({ json: { spaces: [
    { space: team.id, enabled: false, usedCalls: 1, usedTokens: 0, reported: 0, supportsTokens: false },
    { space: 1, enabled: true, inherited: false, calls: 8, usedCalls: 2, supportsTokens: false, reported: 0, usedTokens: 0 },
  ] } }))
  await page.reload()
  await row('知识库').getByText('2 / 8').waitFor()
  await row('全部空间').getByText('3', { exact: true }).waitFor()
  await row('全部空间').getByText('未返回', { exact: true }).waitFor()
  await row('产品工作组').getByText('空间 AI 未开启').waitFor()
  assert.equal(await table.locator('tbody tr').count(), 3)
})
