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

async function answerWorkspace(t) {
  const prompts = []
  const server = createServer(async (req, res) => {
    let data = ''
    for await (const chunk of req) data += chunk
    const prompt = JSON.parse(JSON.parse(data).messages[1].content)
    prompts.push(prompt)
    if (prompt.question.includes('延时')) await delay(350)
    const selected = prompt.question.includes('冲突') ? { status: 'conflict', ids: [1, 2] }
      : prompt.question.includes('失效') ? { status: 'answer', ids: [1234] }
        : { status: 'answer', ids: [1] }
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({ choices: [{ message: { content: JSON.stringify(selected) } }] }))
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => server.close())
  const basePath = '/notes'
  const workspace = await testWorkspace(t, { basePath,
    localAnswers: { endpoint: 'http://127.0.0.1:' + server.address().port + '/v1/chat/completions', model: 'demo' } })
  return { ...workspace, prompts }
}

test('local questions preserve keyword search, clear stale results and locate authorized paragraphs and attachment lines', { timeout: 90000 }, async t => {
  const { context, request, create, prompts } = await answerWorkspace(t)
  const root = await create('/notes/api/pages', { title: '流程', space: 1 })
  const doc = await create('/notes/api/pages', { title: '回滚清单', parent: root.id, space: 1 })
  const other = await create('/notes/api/pages', { title: '回滚规定', space: 1 })
  const file = await request.post('/notes/api/pages/' + doc.id + '/files', { multipart: {
    file: { name: '仓库手册.txt', mimeType: 'text/plain', buffer: Buffer.from('第一行\n\n库存需要清点。') },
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
  await modal.getByText('本地模型不可用，仍可查看相关资料。').waitFor()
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
