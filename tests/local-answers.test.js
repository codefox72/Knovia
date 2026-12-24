import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chooseOption } from './select-controls.js'
import { testWorkspace } from './test-workspace.js'

test('search has no inference entry or model downloads by default', { timeout: 60000 }, async t => {
  const { context } = await testWorkspace(t)
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  const requests = []
  tab.on('request', r => requests.push(r.url()))
  await tab.goto('/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  await tab.getByRole('searchbox', { name: '搜索词' }).fill('手册')
  await tab.waitForResponse(r => r.url().includes('/api/search?') && new URL(r.url()).searchParams.get('q') === '手册')
  assert.equal(await tab.locator('.document-search-ask').count(), 0)
  assert.ok(!requests.some(url => /local-answers|search\/ask/.test(url)))
})

async function answerWorkspace(t, respond) {
  const prompts = []
  const server = createServer(async (req, res) => {
    let data = ''
    for await (const chunk of req) data += chunk
    const prompt = JSON.parse(JSON.parse(data).messages[1].content)
    if (prompt.sources[0]?.title === 'Connection test') {
      res.end(JSON.stringify({ choices: [{ message: { content: JSON.stringify({ status: 'answer', ids: [1] }) } }] }))
      return
    }
    prompts.push(prompt)
    if (prompt.question.includes('延时')) await delay(350)
    const selected = prompt.question.includes('冲突') ? { status: 'conflict', ids: [1, 2] }
      : prompt.question.includes('失效') ? { status: 'answer', ids: [1234] }
        : { status: 'answer', ids: [1] }
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({ choices: [{ message: { content: JSON.stringify(respond ? respond(prompt) : selected) } }] }))
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => server.close())
  const basePath = '/notes'
  const workspace = await testWorkspace(t, { basePath,
    localAnswers: { endpoint: 'http://127.0.0.1:' + server.address().port + '/v1/chat/completions', model: 'demo' } })
  const { request } = workspace
  const path = basePath + '/api/admin/answers'
  const { revision } = await (await request.get(path)).json()
  assert.ok((await request.post(path + '/test', { data: { mode: 'default', revision, password: 'navigation test password' } })).ok())
  async function grant(space) {
    const endpoint = basePath + '/api/spaces/' + space + '/answers'
    const { revision } = await (await request.get(endpoint)).json()
    assert.ok((await request.put(endpoint, { data: { space, revision, allowed: true } })).ok())
  }
  await grant(1)
  return { ...workspace, prompts, grant }
}

test('local questions preserve keyword search, clear stale results and locate authorized paragraphs and attachment lines', { timeout: 90000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t)
  const root = await create('/notes/api/pages', { title: '流程', space: 1 })
  const doc = await create('/notes/api/pages', { title: '回滚清单', parent: root.id, space: 1 })
  const other = await create('/notes/api/pages', { title: '回滚规定', space: 1 })
  const file = await request.post('/notes/api/pages/' + doc.id + '/files', { multipart: {
    file: { name: '仓库手册.json', mimeType: 'application/json', buffer: Buffer.from('{\n\n"流程":"库存需要清点。"\n}') },
  } })
  const quote = '回滚前要确认备份完成，并在值班记录登记编号。'
  const lead = '<p>说明</p>'.repeat(38)
  const html = lead + '<p>' + quote + '</p><p><a href="' + (await file.json()).url + '">read</a></p>'
  for (const [page, content, body] of [[doc, html, quote], [other, '<p>回滚无需确认。</p>', '回滚无需确认。']]) {
    const response = await request.put('/notes/api/pages/' + page.id, { data: { ...page, html: content, body } })
    assert.equal(response.status(), 200)
  }
  for (let i = 0; i < 90; i++) {
    if ((await (await request.get('/notes/api/admin/attachment-index')).json()).success === 1) break
    await delay(100)
  }

  const tab = await context.newPage()
  tab.setDefaultTimeout(7000)
  await tab.setViewportSize({ width: 340, height: 670 })
  const requests = []
  tab.on('request', r => requests.push(decodeURIComponent(r.url())))
  await tab.goto('/notes/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  const keyword = tab.getByRole('searchbox', { name: '搜索词' })
  await keyword.fill('清单')
  await tab.locator('.document-search-result', { hasText: doc.title }).waitFor()
  assert.ok(!requests.some(url => /local-answers/.test(url)))
  const ask = tab.getByRole('button', { name: '提问', exact: true })
  await ask.click()
  const modal = tab.getByRole('dialog', { name: '知识库问答' })
  const question = modal.getByRole('searchbox', { name: '问题' })
  const citation = modal.locator('.answer-citation')
  const send = async text => { await question.fill(text); await question.press('Enter') }
  await question.fill('回滚前要确认什么')
  await delay(220)
  assert.equal(prompts.length, 0)
  const directory = modal.getByRole('combobox', { name: '限定目录' })
  await chooseOption(directory, root.id)
  await question.press('Enter')
  await citation.getByText(quote, { exact: true }).waitFor()
  assert.equal(prompts.at(-1).sources.length, 1)
  assert.ok(await modal.evaluate(el => el.scrollWidth <= el.clientWidth))
  await tab.evaluate(() => {
    window.dispatchEvent(new Event('focus'))
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await citation.waitFor({ state: 'detached' })
  const retry = tab.waitForRequest(req => req.url().endsWith('/api/search/ask'))
  await question.press('Enter')
  assert.equal((await retry).postDataJSON().directory, root.id)
  await citation.waitFor()
  await modal.getByRole('checkbox').check()
  await citation.waitFor({ state: 'detached' })
  const expired = tab.waitForRequest(req => req.url().endsWith('/api/search/ask'))
  await question.press('Enter')
  assert.equal((await expired).postDataJSON().includeExpired, true)
  await citation.waitFor()
  await send('库存需要做什么')
  await citation.getByText(/第 3 行/).waitFor()
  await citation.click()
  const preview = modal.getByRole('region', { name: '附件预览' })
  await preview.waitFor()
  assert.match(await preview.locator('.preview-line-match[data-line="3"]').innerText(), /库存需要清点/)
  await tab.keyboard.press('Escape')
  await preview.waitFor({ state: 'detached' })
  await send('延时回滚')
  await modal.getByText('正在核对资料…').waitFor()
  await question.fill('其他问题')
  await delay(500)
  assert.equal(await citation.count(), 0)
  await send('无关术语')
  await modal.getByText('现有资料无法确认。').waitFor()
  await chooseOption(directory, 0)
  await send('回滚冲突')
  await modal.getByText('资料存在分歧，请对照原文。').waitFor()
  assert.equal(await citation.count(), 2)
  await send('回滚失效')
  await modal.getByText('问答服务不可用，仍可查看相关资料。').waitFor()
  assert.equal(await citation.count(), 0)
  assert.equal(await modal.locator('.answer-related').count(), 2)
  await modal.getByRole('button', { name: '返回搜索', exact: true }).click()
  assert.equal(await keyword.inputValue(), '清单')
  await ask.click()
  await chooseOption(directory, root.id)
  await send('回滚前要确认什么')
  await citation.waitFor()
  await question.press('ArrowDown')
  assert.ok(await citation.evaluate(el => document.activeElement === el))
  await tab.keyboard.press('Enter')
  const block = tab.locator('.tiptap .block-link-target')
  assert.equal(await block.textContent(), quote)
  assert.ok(await block.evaluate(el => el.getBoundingClientRect().top < innerHeight && scrollY > 0))
  assert.ok(tab.url().includes('/notes/?page=' + doc.id))
  assert.ok(!requests.some(url => url.includes('回滚前要确认什么')))
  assert.ok(!await tab.evaluate(() => JSON.stringify([localStorage, sessionStorage]).includes('回滚前要确认什么')))
  await tab.keyboard.press('Control+k')
  await ask.click()
  await send('回滚冲突')
  await citation.first().waitFor()
  await tab.goBack()
  await modal.waitFor({ state: 'detached' })
})

test('advanced search pins a single folder before loading and requires an explicit choice for multiple scopes', { timeout: 90000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t)
  const second = await create('/notes/api/spaces', { name: '第二空间', defaultRole: 'none' })
  const root = await create('/notes/api/pages', { title: '甲目录', space: 1 })
  const outside = await create('/notes/api/pages', { title: '乙目录', space: 1 })
  for (const [parent, body] of [[root.id, '回滚前确认编号'], [outside.id, '回滚范围以外']]) {
    const page = await create('/notes/api/pages', { title: '操作', space: 1, parent })
    assert.ok((await request.put('/notes/api/pages/' + page.id, { data: { ...page, html: '<p>' + body + '</p>', body } })).ok())
  }
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.setViewportSize({ width: 340, height: 670 })
  await tab.goto('/notes/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  const search = tab.getByRole('dialog', { name: '搜索文档' })
  const advanced = tab.getByRole('dialog', { name: '高级筛选' })
  const modal = tab.getByRole('dialog', { name: '知识库问答' })
  const question = modal.getByRole('searchbox')
  const send = modal.getByRole('button', { name: '提交问题' })
  const back = modal.getByRole('button', { name: '返回搜索' })
  const ask = search.getByRole('button', { name: '提问' })
  const changes = []
  tab.on('request', r => { if (r.url().endsWith('/api/search/ask')) changes.push(r.postDataJSON()) })
  async function toggle(group, name) {
    await search.getByRole('button', { name: '高级筛选' }).click()
    const picker = advanced.locator('details').filter({ has: tab.locator('summary', { hasText: group }) })
    await picker.locator('summary').click()
    await picker.getByRole('checkbox', { name: new RegExp(name + '$') }).click()
    await advanced.getByRole('button', { name: '应用筛选' }).click()
  }
  await search.getByRole('searchbox').fill('回滚')
  await toggle('目录及子页', root.title)
  let release
  const gate = new Promise(resolve => { release = resolve })
  t.after(release)
  await tab.route('**/notes/api/pages?space=1', async route => { await gate; await route.continue() }, { times: 1 })
  await ask.click()
  const submitted = tab.waitForRequest(r => r.url().endsWith('/api/search/ask'))
  await question.press('Enter')
  const body = (await submitted).postDataJSON()
  release()
  assert.equal(body.space, 1)
  assert.equal(body.directory, root.id)
  await modal.locator('.answer-citation').waitFor()
  assert.deepEqual(prompts.at(-1).sources.map(item => item.text), ['回滚前确认编号'])
  await back.click()
  await chooseOption(search.getByRole('combobox', { name: '空间' }), 0)
  await ask.click()
  await question.press('Enter')
  await modal.locator('.answer-citation').waitFor()
  assert.equal(changes.at(-1).space, 1)
  assert.equal(changes.at(-1).directory, root.id)
  await back.click()
  await chooseOption(search.getByRole('combobox', { name: '空间' }), 1)
  await toggle('目录及子页', outside.title)
  await ask.click()
  await modal.getByRole('alert').waitFor()
  assert.ok(await send.isDisabled())
  await question.press('Enter')
  await chooseOption(modal.getByRole('combobox', { name: '限定目录' }), root.id)
  assert.equal(changes.length, 2)
  await send.click()
  await modal.locator('.answer-citation').waitFor()
  assert.equal(changes.at(-1).directory, root.id)
  await back.click()
  await search.getByRole('button', { name: '高级筛选' }).click()
  await advanced.getByRole('button', { name: '清除筛选' }).click()
  await chooseOption(search.getByRole('combobox', { name: '空间' }), 1)
  await toggle('空间', second.name)
  await ask.click()
  await modal.getByRole('alert').waitFor()
  await question.press('Enter')
  assert.ok(await send.isDisabled())
  await chooseOption(modal.getByRole('combobox', { name: '空间' }), 1)
  assert.equal(changes.length, 3)
  await send.click()
  await modal.locator('.answer-citation').waitFor()
  assert.equal(changes.at(-1).space, 1)
  assert.equal(changes.at(-1).directory, 0)
})

test('an alternate live file reference cannot keep a changed answer citation open', { timeout: 90000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t)
  const owner = await create('/notes/api/pages', { title: '其他有效页面', space: 1 })
  const cited = await create('/notes/api/pages', { title: '原始出处', space: 1 })
  const upload = await request.post('/notes/api/pages/' + owner.id + '/files', { multipart: {
    file: { name: '库存.txt', mimeType: 'text/plain', buffer: Buffer.from('库存需要清点。') },
  } })
  const file = await upload.json()
  const link = '<p><a href="' + file.url + '">read</a></p>'
  async function save(page, title, html) {
    const response = await request.put('/notes/api/pages/' + page.id, { data: { ...page, title, html } })
    assert.equal(response.status(), 200)
    return response.json()
  }
  await save(owner, owner.title, link)
  let source = await save(cited, cited.title, link)
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.goto('/notes/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  await tab.getByRole('button', { name: '提问', exact: true }).click()
  const modal = tab.getByRole('dialog', { name: '知识库问答' })
  await chooseOption(modal.getByRole('combobox', { name: '限定目录' }), cited.id)
  const question = modal.getByRole('searchbox')
  await question.fill('库存')
  for (let i = 0; i < 90; i++) {
    if ((await (await request.get('/notes/api/admin/attachment-index')).json()).success === 1) break
    await delay(100)
  }
  const citation = modal.locator('.answer-citation')
  const stale = modal.getByText('来源或权限已变更，请重新提问。')
  const keep = async () => {
    const valid = await request.post('/notes/api/files/metadata?currentText=1', { data: [file.id] })
    assert.equal((await valid.json())[0]?.id, file.id)
  }
  await question.press('Enter')
  await citation.getByText(/原始出处/).waitFor()
  await citation.click()
  const preview = modal.getByRole('region', { name: '附件预览' })
  await preview.getByRole('region', { name: '附件正文' }).waitFor()
  source = await save(source, '新标题', link)
  await keep()
  await preview.getByRole('button', { name: '放大预览' }).click()
  await stale.waitFor()
  assert.equal(await citation.count(), 0)
  assert.equal(await tab.locator('.attachment-preview-dialog').count(), 0)
  // Publishing a new version schedules direct-link indexing. No model call
  // should occur until the new reference is current.
  for (let i = 0; i < 6; i++) {
    const next = tab.waitForResponse(r => r.url().endsWith('/api/search/ask'))
    await question.press('Enter')
    if ((await (await next).json()).status === 'answer') break
    await modal.getByText('现有资料无法确认。').waitFor()
    await delay(300)
  }
  await citation.getByText(/新标题/).waitFor()
  await save(source, source.title, '<p>已移除</p>')
  await keep()
  await citation.click()
  await stale.waitFor()
  assert.equal(await preview.count(), 0)
  assert.doesNotMatch(await modal.innerText(), /新标题|库存需要清点/)
  assert.equal(prompts.length, 2)
})

test('personal answer history is opt-in, private and manageable at compact widths in each language', { timeout: 90000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t)
  const doc = await create('/notes/api/pages', { title: 'Checklist', space: 1 })
  const quote = 'Inventory requires approval.'
  assert.ok((await request.put('/notes/api/pages/' + doc.id, { data: { ...doc, body: quote, html: '<p>' + quote + '</p>' } })).ok())
  for (const [language, ask, history, enable, stop, back, remove, empty, clear, confirm, off, on] of [
    ['zh-CN', '提问', '个人历史', '开启历史记录', '停止保存', '返回提问', '删除记录', '还没有问答记录。', '清空历史记录', '确认清空', '已关闭', '已开启'],
    ['zh-TW', '提問', '個人歷史', '開啟歷史記錄', '停止儲存', '返回提問', '刪除記錄', '還沒有問答記錄。', '清空歷史記錄', '確認清空', '已關閉', '已開啟'],
    ['en', 'Ask', 'My history', 'Enable history', 'Stop saving', 'Back to question', 'Delete entry', 'No questions saved yet.', 'Clear history', 'Confirm clearing', 'Off', 'On'],
  ]) {
    assert.ok((await request.put('/notes/api/account/preferences', { data: { language, theme: 'light' } })).ok())
    const tab = await context.newPage()
    tab.setDefaultTimeout(6000)
    await tab.setViewportSize({ width: 320, height: 500 })
    await tab.goto('/notes/?space=1')
    await tab.locator('.workspace-search').waitFor({ state: 'attached' })
    await tab.keyboard.press('Control+k')
    const click = name => tab.getByRole('button', { name, exact: true }).click()
    await click(ask)
    const modal = tab.locator('dialog.local-answers')
    const fits = async () => assert.ok(await modal.evaluate(el => [el, el.querySelector('.dialog-content'), el.querySelector('.document-search-viewport')].every(node => node.scrollWidth <= node.clientWidth)))
    const question = modal.getByRole('searchbox')
    const send = async text => {
      await question.fill(text)
      await question.press('Enter')
      await modal.getByText(quote, { exact: true }).waitFor()
    }
    await send('Inventory before opt in')
    await click(history)
    await modal.getByText(empty).waitFor()
    assert.match(await modal.innerText(), /50/)
    const status = modal.locator('.answer-history-controls strong')
    assert.equal(await status.innerText(), off)
    await fits()
    await click(enable)
    await modal.getByRole('button', { name: stop }).waitFor()
    assert.equal(await status.innerText(), on)
    await click(back)
    await send('Inventory private')
    await send('Inventory second')
    const calls = prompts.length
    await click(history)
    await click(stop)
    await modal.getByRole('button', { name: enable }).waitFor()
    const entries = modal.locator('.answer-history-open')
    assert.equal(await entries.count(), 2)
    assert.notEqual(await entries.first().innerText(), await entries.last().innerText())
    assert.doesNotMatch(await modal.innerText(), /Inventory/)
    await fits()
    await entries.last().click()
    await modal.getByText('Inventory private', { exact: true }).waitFor()
    await modal.getByText(quote, { exact: true }).waitFor()
    assert.equal(prompts.length, calls)
    assert.ok(!await tab.evaluate(() => JSON.stringify([localStorage, sessionStorage]).includes('Inventory private')))
    await fits()
    await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
    await modal.getByText(quote, { exact: true }).waitFor({ state: 'detached' })
    assert.doesNotMatch(await modal.innerText(), /Inventory private/)
    await click(history)
    await modal.getByRole('button', { name: new RegExp('^' + remove) }).first().click()
    await entries.nth(1).waitFor({ state: 'detached' })
    assert.equal(await entries.count(), 1)
    await click(clear)
    const confirmation = tab.getByRole('dialog', { name: clear })
    await confirmation.waitFor()
    await tab.keyboard.press('Escape')
    await confirmation.waitFor({ state: 'detached' })
    assert.equal(await entries.count(), 1)
    await click(clear)
    await click(confirm)
    await modal.getByText(empty).waitFor()
    await click(back)
    await send('Inventory after opt out')
    await click(history)
    await modal.getByText(empty).waitFor()
    await tab.close()
  }
})

test('open history and attachment preview disappear when an uncited related page changes', { timeout: 60000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t)
  const related = await create('/notes/api/pages', { title: 'Policy', space: 1 })
  const body = 'Inventory policy pending.'
  const policy = await (await request.put('/notes/api/pages/' + related.id, { data: { ...related, body, html: '<p>' + body + '</p>' } })).json()
  const doc = await create('/notes/api/pages', { title: 'Manual', space: 1 })
  const file = await request.post('/notes/api/pages/' + doc.id + '/files', { multipart: {
    file: { name: 'Inventory.txt', mimeType: 'text/plain', buffer: Buffer.from('Inventory required in December.') },
  } })
  const html = '<p><a href="' + (await file.json()).url + '">read</a></p>'
  assert.ok((await request.put('/notes/api/pages/' + doc.id, { data: { ...doc, html } })).ok())
  for (let i = 0; i < 90; i++) {
    if ((await (await request.get('/notes/api/admin/attachment-index')).json()).success === 1) break
    await delay(100)
  }
  const url = '/notes/api/search/ask'
  assert.ok((await request.put(url + '/history', { data: { user: 1, enabled: true } })).ok())
  assert.ok((await request.post(url, { data: { user: 1, space: 1, question: 'Inventory private' } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(10000)
  await tab.goto('/notes/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  await tab.getByRole('button', { name: '提问', exact: true }).click()
  const modal = tab.locator('.local-answers')
  const history = modal.getByRole('button', { name: '个人历史', exact: true })
  const entry = modal.locator('.answer-history-open')
  await history.click()
  await entry.click()
  await modal.locator('.answer-related').getByText(body).waitFor()
  await modal.locator('.answer-citation').click()
  await modal.getByRole('region', { name: '附件正文' }).waitFor()
  await modal.getByRole('button', { name: '放大预览' }).click()
  const enlarged = tab.locator('.attachment-preview-dialog[open]')
  await enlarged.waitFor()
  assert.ok((await request.put('/notes/api/pages/' + policy.id, { data: { ...policy, body: 'Revised', html: '<p>Revised</p>' } })).ok())
  await enlarged.waitFor({ state: 'detached' })
  const stale = modal.getByText('来源或权限已变更，请重新提问。')
  await stale.waitFor()
  assert.doesNotMatch(await modal.innerText(), /Inventory|Policy|Manual|December/)
  await history.click()
  await entry.click()
  await stale.waitFor()
  assert.doesNotMatch(await modal.innerText(), /Inventory|Policy|Manual|December/)
  await history.click()
  await modal.getByRole('button', { name: /^删除记录/ }).click()
  await modal.getByText('还没有问答记录。').waitFor()
  assert.equal(prompts.length, 1)
})

// Hold a submitted mutation before the browser receives its AbortSignal.
// Once released, the original fetch still exercises the real SQLite route.
async function holdHistoryWrite(tab, method) {
  await tab.evaluate(method => {
    const fetch = window.fetch
    let resume
    const gate = new Promise(resolve => { resume = resolve })
    window.fetch = (path, options) => {
      if (!String(path).includes('/api/search/ask/history') || options?.method !== method) return fetch(path, options)
      window.fetch = fetch
      const sent = gate.then(() => fetch(path, options))
      window.resumeWrite = async () => {
        delete window.resumeWrite
        resume()
        await sent.catch(() => {})
      }
      return sent
    }
  }, method)
  return async () => {
    await tab.waitForFunction(() => Boolean(window.resumeWrite))
    await tab.evaluate(() => window.resumeWrite())
  }
}

async function historyVisibility(tab, hidden) {
  await tab.evaluate(hidden => {
    if (hidden) Object.defineProperty(document, 'hidden', { value: true, configurable: true })
    else delete document.hidden
    document.dispatchEvent(new Event('visibilitychange'))
  }, hidden)
}

test('history paging and bulk deletion recover after the tab is hidden during a preference change', { timeout: 60000 }, async t => {
  const { context, request, prompts } = await answerWorkspace(t)
  const url = '/notes/api/search/ask'
  assert.ok((await request.put(url + '/history', { data: { user: 1, enabled: true } })).ok())
  for (let i = 1; i <= 11; i++) {
    assert.ok((await request.post(url, { data: { user: 1, question: 'Unmatched' + i } })).ok())
  }
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.setViewportSize({ width: 320, height: 520 })
  await tab.goto('/notes/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  const click = name => tab.getByRole('button', { name, exact: true }).click()
  await click('提问')
  await click('个人历史')
  const entries = tab.locator('.answer-history-open')
  await entries.nth(9).waitFor()
  assert.equal(await entries.count(), 10)
  await click('下一页')
  await entries.nth(1).waitFor({ state: 'detached' })
  assert.equal(await entries.count(), 1)
  await entries.click()
  await tab.getByText('Unmatched1', { exact: true }).waitFor()
  await click('个人历史')
  await click('上一页')
  await entries.nth(9).waitFor()
  const resume = await holdHistoryWrite(tab, 'PUT')
  await click('停止保存')
  await historyVisibility(tab, true)
  await historyVisibility(tab, false)
  await resume()
  await entries.nth(9).waitFor()
  const list = async () => (await request.get(url + '/history')).json()
  const stopped = await list()
  assert.equal(stopped.enabled, false)
  assert.ok((await request.post(url, { data: { user: 1, question: 'UnmatchedAfterStop' } })).ok())
  assert.deepEqual(await list(), stopped)
  await tab.getByRole('button', { name: '开启历史记录' }).waitFor()
  await click('下一页')
  await click('上一页')
  await click('清空历史记录')
  await click('确认清空')
  await tab.getByText('还没有问答记录。').waitFor()
  assert.deepEqual((await (await request.get(url + '/history')).json()).items, [])
  assert.equal(prompts.length, 0)
})

async function openedSavedHistory(t) {
  const { context, request } = await answerWorkspace(t)
  const url = '/notes/api/search/ask'
  assert.ok((await request.put(url + '/history', { data: { user: 1, enabled: true } })).ok())
  assert.ok((await request.post(url, { data: { user: 1, question: 'UnmatchedEntry' } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  await tab.goto('/notes/?space=1')
  await tab.locator('.workspace-search').waitFor({ state: 'attached' })
  await tab.keyboard.press('Control+k')
  const click = name => tab.getByRole('button', { name, exact: true }).click()
  await click('提问')
  await click('个人历史')
  const modal = tab.locator('dialog.local-answers')
  await modal.locator('.answer-history-open').waitFor()
  return { tab, request, url, modal, click }
}

test('history explains a failed write after visibility returns', { timeout: 60000 }, async t => {
  const { tab, click, modal } = await openedSavedHistory(t)
  await tab.route('**/api/search/ask/history', route => route.abort(), { times: 1 })
  const finishPut = await holdHistoryWrite(tab, 'PUT')
  await click('停止保存')
  await historyVisibility(tab, true)
  await finishPut()
  await historyVisibility(tab, false)
  await modal.getByRole('alert').filter({ hasText: /历史记录/ }).waitFor()
  await modal.getByRole('button', { name: '停止保存' }).waitFor()
})

test('history keeps a submitted deletion after closing the dialog', { timeout: 60000 }, async t => {
  const { tab, request, url, modal } = await openedSavedHistory(t)
  const finishDelete = await holdHistoryWrite(tab, 'DELETE')
  await modal.getByRole('button', { name: /^删除记录/ }).click()
  await tab.keyboard.press('Escape')
  await modal.waitFor({ state: 'detached' })
  await finishDelete()
  assert.deepEqual((await (await request.get(url + '/history')).json()).items, [])
})

test('knowledge answers synthesize across permitted spaces with checked sources and scoped follow-ups', { timeout: 60000 }, async t => {
  const { context, request, create, prompts, grant } = await answerWorkspace(t, prompt => ({
    status: 'answer', points: [{ text: '核对备份并登记版本。<img src=x>', ids: prompt.sources.map(s => s.id).reverse() }],
  }))
  const second = await create('/notes/api/spaces', { name: '第二空间' })
  await grant(second.id)
  const first = await create('/notes/api/pages', { title: '准备手册', space: 1 })
  const other = await create('/notes/api/pages', { title: '登记手册', space: second.id })
  for (const [page, text] of [[first, '星河发布前核对备份。'], [other, '星河发布后登记版本。']]) {
    assert.ok((await request.put('/notes/api/pages/' + page.id, { data: { ...page, html: '<p>' + text + '</p>', body: text } })).ok())
  }
  const tab = await context.newPage()
  tab.setDefaultTimeout(4000)
  await tab.goto('/notes/?space=1')
  await tab.getByRole('button', { name: '知识库问答', exact: true }).click()
  const ask = tab.getByRole('dialog', { name: '知识库问答' })
  const input = ask.getByRole('searchbox')
  const click = name => ask.getByRole('button', { name, exact: true }).click()
  const scope = ask.getByRole('combobox', { name: '空间', exact: true })
  assert.equal(await scope.textContent(), '全部空间')
  assert.equal(await ask.getByRole('combobox', { name: '限定目录' }).count(), 0)
  const send = async text => {
    await input.fill(text)
    await input.press('Enter')
    await ask.locator('.answer-synthesis').waitFor()
  }
  await send('星河发布怎么做？')
  assert.equal(prompts[0].sources.length, 2)
  assert.equal(await ask.locator('.answer-synthesis img').count(), 0)
  assert.equal(await ask.locator('.answer-synthesis button').count(), 2)
  await click('继续追问')
  await send('按时间排序')
  assert.deepEqual(prompts[1].previousQuestions, ['星河发布怎么做？'])
  assert.equal(prompts[1].sources.length, 2)
  assert.ok(!JSON.stringify(prompts[1]).includes('<img'))
  await tab.setViewportSize({ width: 320, height: 600 })
  await click('继续追问')
  await send('再精简一点')
  assert.deepEqual(prompts[2].previousQuestions, ['星河发布怎么做？', '按时间排序'])
  assert.ok(await ask.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
  await click('继续追问')
  await chooseOption(scope, second.id)
  await send('星河发布')
  assert.equal(prompts.at(-1).previousQuestions, undefined)
  assert.equal(prompts.at(-1).sources.length, 1)
  await chooseOption(scope, 0)
  await send('星河发布')
  await ask.locator('.answer-synthesis button').first().click()
  await tab.waitForURL(url => url.searchParams.get('page') === String(first.id))
})

test('a disk format answer keeps table rows together and opens the matching cell', { timeout: 60000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t, prompt => {
    const source = prompt.sources.find(item => item.text.includes('ext4 | ') && item.text.includes('BTRFS | '))
    return source ? { status: 'answer', points: [{ text: '支持 ext4 和 BTRFS。', ids: [source.id] }] }
      : { status: 'unknown', points: [] }
  })
  const page = await create('/notes/api/pages', { title: '磁盘格式化', space: 1 })
  const description = '支持大容量存储的文件格式。'
  const html = '<h2>磁盘模式说明</h2><p>RAID0</p><h2>文件系统说明</h2><table>' +
    '<tr><th><p>模式</p></th><th><p>说明</p></th></tr>' +
    '<tr><td><p>ext4</p></td><td><p>' + description + '</p></td></tr>' +
    '<tr><td><p>BTRFS</p></td><td><p>支持快照。</p></td></tr></table>'
  const body = '磁盘模式说明 RAID0 文件系统说明 模式 说明 ext4 ' + description + ' BTRFS 支持快照。'
  const saved = await request.put('/notes/api/pages/' + page.id, { data: { ...page, html, body } })
  assert.equal(saved.status(), 200)
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.goto('/notes/?space=1')
  await tab.getByRole('button', { name: '知识库问答', exact: true }).click()
  await tab.setViewportSize({ width: 375, height: 810 })
  const ask = tab.getByRole('dialog', { name: '知识库问答' })
  const question = ask.getByRole('searchbox')
  await question.fill('磁盘支持哪些格式')
  await question.press('Enter')
  await ask.locator('.answer-synthesis').getByText(/支持 ext4 和 BTRFS/).waitFor()
  const quote = ask.locator('.answer-citation .answer-quote')
  const expected = '文件系统说明\n模式 | 说明\next4 | ' + description + '\nBTRFS | 支持快照。'
  assert.equal(prompts.at(-1).sources[0].text, expected)
  assert.equal(await quote.innerText(), expected)
  assert.ok(await ask.evaluate(el => el.scrollWidth <= el.clientWidth))
  await quote.click()
  assert.equal(await tab.locator('.tiptap td .block-link-target').textContent(), description)
})

test('knowledge answers keep the question and reading area in place for long answers and follow-ups', { timeout: 75000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t, () => ({
    status: 'answer', points: Array.from({ length: 6 }, (_, index) => ({
      text: (index + 1) + ' ' + '核对发布前的备份。'.repeat(12), ids: [1],
    })),
  }))
  const doc = await create('/notes/api/pages', { title: '发布清单', space: 1 })
  const body = '发布前请完成备份。'.repeat(25)
  assert.ok((await request.put('/notes/api/pages/' + doc.id, { data: { ...doc, body, html: '<p>' + body + '</p>' } })).ok())
  const tab = await context.newPage()
  tab.setDefaultTimeout(6500)
  await tab.goto('/notes/?space=1')
  await tab.getByRole('button', { name: '知识库问答', exact: true }).click()
  const screen = tab.getByRole('dialog', { name: '知识库问答' })
  const question = screen.getByRole('searchbox')
  const click = name => screen.getByRole('button', { name, exact: true }).click()
  const pane = screen.locator('.document-search-viewport')
  const answer = screen.locator('.answer-synthesis')
  const boxes = () => screen.evaluate(el => {
    const rect = node => {
      const { x, y, width, height } = node.getBoundingClientRect()
      return [x, y, width, height]
    }
    return [el, el.querySelector('input[type=search]'), el.querySelector('.document-search-viewport')].map(rect)
  })
  await screen.getByText('未开启个人问答记录。').waitFor()
  assert.equal(await screen.locator('[name=externalConsent], .answer-consent-highlight').count(), 0)
  await screen.getByRole('button', { name: /查找步骤/ }).click()
  assert.equal(await question.inputValue(), '如何完成…？')
  assert.equal(await question.evaluate(el => el.value.slice(el.selectionStart, el.selectionEnd)), '…')
  assert.equal(prompts.length, 0)
  await click('新问题')
  for (const [width, height] of [[1440, 900], [820, 620], [390, 844], [320, 500]]) {
    await tab.setViewportSize({ width, height })
    await screen.getByText('想了解什么？').waitFor()
    const initial = await boxes()
    assert.deepEqual(initial[0], [0, 0, width, height])
    const filters = screen.locator('.answer-options')
    const position = await filters.boundingBox()
    await question.fill('延时发布前如何备份')
    await question.press('Enter')
    await screen.getByText('正在核对资料…').waitFor()
    assert.deepEqual(await boxes(), initial)
    await answer.waitFor()
    assert.deepEqual(await boxes(), initial)
    assert.ok(await pane.evaluate(el => {
      el.scrollTop = el.scrollHeight
      return el.scrollTop > 0 && el.scrollWidth <= el.clientWidth + 1
    }))
    assert.deepEqual(await boxes(), initial)
    if (width > 800) assert.deepEqual(await filters.boundingBox(), position)
    await click('继续追问')
    await question.fill('还需要检查什么')
    assert.ok(await answer.isVisible())
    assert.deepEqual(await boxes(), initial)
    await screen.locator('.answer-context summary').click()
    await screen.getByText('延时发布前如何备份', { exact: true }).waitFor()
    assert.deepEqual(await boxes(), initial)
    await click('新问题')
    assert.equal(await question.inputValue(), '')
    assert.equal(await answer.count(), 0)
    assert.deepEqual(await boxes(), initial)
  }
  assert.equal(prompts.length, 4)
})
