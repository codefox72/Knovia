import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { test } from 'node:test'
import { chooseOption } from './select-controls.js'
import { testWorkspace } from './test-workspace.js'

test('AI settings test a sample, switch providers live and never show a saved key', { timeout: 90000 }, async t => {
  const { context } = await testWorkspace(t)
  const prompts = []
  const server = createServer(async (req, res) => {
    let body = ''
    for await (const chunk of req) body += chunk
    prompts.push(JSON.parse(JSON.parse(body).messages[1].content))
    const answer = { status: 'answer', points: [{ text: 'OK', ids: [1] }] }
    res.end(JSON.stringify({ choices: [{ message: { content: JSON.stringify(answer) } }] }))
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => server.close())
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  const click = name => tab.getByRole('button', { name, exact: true }).click()
  const mode = tab.getByRole('combobox', { name: '问答模式' })
  const fill = (name, text) => tab.locator('input[name="' + name + '"]').fill(text)
  const save = async () => {
    await fill('password', 'navigation test password')
    await click('保存 AI 设置')
    await tab.getByText('AI 设置已保存', { exact: true }).waitFor()
    assert.equal(await tab.locator('input[name=password]').inputValue(), '')
  }
  await tab.goto('/?settings=ai')
  assert.equal(await mode.textContent(), '关闭')
  await chooseOption(mode, 'local')
  await fill('endpoint', 'http://127.0.0.1:' + server.address().port + '/v1/chat/completions')
  await fill('model', 'reader')
  await fill('password', 'navigation test password')
  await click('测试连接')
  await tab.getByText('连接成功，支持综合回答。').waitFor()
  assert.equal(prompts[0].sources[0].title, 'Connection test')
  await save()
  await click('返回 Knovia')
  await click('知识库问答')
  await tab.getByRole('button', { name: '综合回答' }).waitFor()
  await tab.keyboard.press('Escape')
  await tab.setViewportSize({ width: 320, height: 600 })
  await tab.goto('/?settings=ai')
  await chooseOption(mode, 'external')
  await fill('endpoint', 'https://model.example.org/v1/')
  await fill('model', 'studio')
  await fill('name', 'Studio')
  await fill('secret', 'synthetic-key')
  await save()
  assert.equal(await tab.locator('input[name=secret]').inputValue(), '')
  assert.equal(await tab.locator('input[name=endpoint]').inputValue(), 'https://model.example.org/v1/chat/completions')
  await fill('endpoint', 'https://model.example.org')
  await save()
  assert.equal(await tab.locator('input[name=endpoint]').inputValue(), 'https://model.example.org/v1/chat/completions')
  assert.ok(await tab.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1))
  await click('允许工作区外发')
  await tab.getByRole('button', { name: '停止工作区外发' }).waitFor()
  await chooseOption(mode, 'off')
  await save()
  await tab.setViewportSize({ width: 1280, height: 850 })
  await click('返回 Knovia')
  await tab.locator('.workspace-search').waitFor()
  assert.equal(await tab.getByRole('button', { name: '知识库问答' }).count(), 0)
  assert.equal(prompts.length, 1)
})
