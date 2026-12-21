import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { test } from 'node:test'
import { chooseOption } from './select-controls.js'
import { testWorkspace } from './test-workspace.js'

const languages = [
  ['zh-CN', '提问', '允许工作区外发', '允许此空间外发', '同意本次外发', '提交问题', '返回搜索', '停止此空间外发', '停止工作区外发',
    '外部模型不可用，仍可查看相关资料。', '今日外部问答额度已用完，仍可查看相关资料。', '现有资料无法确认。', '来源或权限已变更，请重新提问。', '重新加载'],
  ['zh-TW', '提問', '允許工作區外發', '允許此空間外發', '同意本次外發', '提交問題', '返回搜尋', '停止此空間外發', '停止工作區外發',
    '外部模型無法使用，仍可查看相關資料。', '今日外部問答額度已用完，仍可查看相關資料。', '現有資料無法確認。', '來源或權限已變更，請重新提問。', '重新載入'],
  ['en', 'Ask', 'Allow workspace sharing', 'Allow this space', 'Send this question externally', 'Submit question', 'Back to search', 'Stop this space', 'Stop workspace sharing',
    'The external model is unavailable. You can still review related sources.', 'Daily limit reached. You can still review related sources.', 'The available sources cannot confirm this.', 'Sources or permissions may have changed. Ask again to check.', 'Reload'],
]

for (const [language, ask, workspace, space, consent, submit, back, stopSpace, stopWorkspace, failure, budget, unknown, stale, reload] of languages) {
  test('external questions require two approvals and per-request scope confirmation on desktop and mobile · ' + language, { timeout: 90000 }, async t => {
    // The connection check succeeds. Subsequent questions simulate an outage.
    let connections = 0
    const server = createServer((req, res) => {
      if (req.headers.authorization !== 'Bearer synthetic-fixture-token') return res.writeHead(401).end()
      if (connections++ === 0) {
        res.end(JSON.stringify({ choices: [{ message: { content: JSON.stringify({ status: 'answer', ids: [1] }) } }] }))
      } else res.destroy()
    })
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
    t.after(() => server.close())
    const host = '127.0.0.1:' + server.address().port
    const { context, request, create } = await testWorkspace(t, { basePath: '/notes' })
    const settings = '/notes/api/admin/answers'
    const { revision } = await (await request.get(settings)).json()
    const data = { revision, password: 'navigation test password', mode: 'external', endpoint: 'http://' + host,
      name: 'Reader Fixture', model: 'reader', dailyCalls: 1, timeoutSeconds: 2, secret: 'synthetic-fixture-token' }
    assert.ok((await request.put(settings, { data })).ok())
    assert.equal(connections, 1)
    assert.ok((await request.put('/notes/api/account/preferences', { data: { language, theme: 'light' } })).ok())
    const root = await create('/notes/api/pages', { title: 'Operations', space: 1 })
    const doc = await create('/notes/api/pages', { title: 'Release checklist', space: 1, parent: root.id })
    const quote = 'Deploy requires review.'
    assert.ok((await request.put('/notes/api/pages/' + doc.id, { data: { ...doc, html: '<p>' + quote + '</p>', body: quote } })).ok())
    const policy = '/notes/api/search/ask/external'
    for (const width of [1200, 320]) {
      const tab = await context.newPage()
      tab.setDefaultTimeout(6000)
      await tab.setViewportSize({ width, height: width === 320 ? 568 : 850 })
      const submissions = []
      tab.on('request', req => { if (req.url().endsWith('/api/search/ask')) submissions.push(req.postDataJSON()) })
      await tab.goto('/notes/?space=1')
      await tab.locator('.workspace-search').waitFor({ state: 'attached' })
      await tab.keyboard.press('Control+k')
      const keyword = tab.getByRole('searchbox')
      await keyword.fill('checklist')
      await tab.locator('.document-search-result', { hasText: doc.title }).waitFor()
      const askButton = tab.getByRole('button', { name: ask, exact: true })
      assert.equal(await askButton.count(), 1, 'provider-configured sessions must expose Ask')
      await askButton.click()
      const modal = tab.locator('dialog.local-answers')
      const question = modal.getByRole('searchbox')
      const action = name => modal.getByRole('button', { name, exact: true })
      const checkbox = modal.getByRole('checkbox', { name: consent })
      await action(workspace).waitFor()
      assert.ok(await action(submit).isDisabled())
      assert.equal(await action(space).count(), 0)
      await modal.getByText('Reader Fixture', { exact: false }).first().waitFor()
      assert.ok((await modal.innerText()).includes(host))
      assert.doesNotMatch(await modal.innerText(), /synthetic-fixture-token|completions/)
      if (width === 1200) {
        await tab.route('**' + policy, route => route.fulfill({ status: 503, json: { error: 'unavailable' } }), { times: 1 })
        await action(workspace).click()
        await modal.getByRole('alert').waitFor()
        assert.ok(await action(submit).isDisabled())
        await action(reload).click()
      }
      await action(workspace).click()
      await action(space).click()
      await question.fill('Deploy')
      await question.press('Enter')
      await checkbox.check()
      await chooseOption(modal.locator('[data-select=directory] [role=combobox]'), root.id)
      await checkbox.waitFor()
      assert.ok(!(await checkbox.isChecked()))
      assert.ok(await action(submit).isDisabled())
      assert.equal(submissions.length, 0)
      assert.ok((await modal.innerText()).includes(root.title))
      await question.fill('absentkeyword')
      await checkbox.check()
      await question.press('Enter')
      await modal.getByText(unknown).waitFor()
      assert.equal(connections, width === 320 ? 2 : 1)
      assert.ok(!(await checkbox.isChecked()))
      await question.fill('Deploy')
      await checkbox.check()
      await action(submit).click()
      await modal.getByText(width === 320 ? budget : failure).waitFor()
      await modal.locator('.answer-related').getByText(quote).waitFor()
      assert.equal(connections, 2)
      assert.equal(submissions.length, 2)
      assert.equal(submissions[1].space, 1)
      assert.equal(submissions[1].directory, root.id)
      assert.ok(submissions[1].disclosure)
      assert.ok(await modal.evaluate(el => [el, el.querySelector('.dialog-content'), el.querySelector('.answer-options')].every(node => node.scrollWidth <= node.clientWidth)))
      await checkbox.check()
      const { revision } = await (await request.get(policy + '?space=1')).json()
      assert.ok((await request.put(policy, { data: { space: 1, allowed: false, revision } })).ok())
      await action(submit).click()
      await modal.getByText(stale).waitFor()
      await action(space).click()
      await action(stopSpace).click()
      await action(space).waitFor()
      await action(stopWorkspace).click()
      await action(workspace).waitFor()
      assert.ok(await action(submit).isDisabled())
      await action(back).click()
      assert.equal(await keyword.inputValue(), 'checklist')
      await tab.locator('.document-search-result', { hasText: doc.title }).waitFor()
      if (width === 1200) {
        await tab.goto('/notes/?settings=audit')
        const rows = tab.locator('.audit-center summary strong')
        await rows.first().waitFor()
        const actions = await rows.allTextContents()
        assert.ok(actions.includes(workspace) && actions.includes(stopWorkspace), actions.join(', '))
        assert.ok(!actions.some(action => action.startsWith('answers.')))
      }
      await tab.close()
    }
  })
}
