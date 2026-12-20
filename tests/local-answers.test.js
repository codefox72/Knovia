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

test('local questions preserve keyword search, clear stale results and locate authorized paragraphs and attachment lines', { timeout: 90000 }, async t => {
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
  const { context, request, create } = await testWorkspace(t, { basePath,
    localAnswers: { endpoint: 'http://127.0.0.1:' + server.address().port + '/v1/chat/completions', model: 'demo' } })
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
