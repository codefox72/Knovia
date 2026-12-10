import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import { chromium } from 'playwright'

test('a populated comments panel keeps the composer and displays no placeholder text', async t => {
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({ viewport: { width: 1200, height: 800 } })
  const thread = {
    ID: 1, ReplyTo: 0, User: 9, Created: 1796806800, Name: '作者', Quote: '选中文字',
    Body: '已有讨论', Anchor: 'saved-anchor', Resolved: false,
  }
  const peer = { ...thread, ID: 2, User: 10, Name: '同事', Body: '同事新发的评论', Quote: '', Anchor: '' }
  const requests = []
  await page.route('http://comments.test/**', async route => {
    const { pathname } = new URL(route.request().url())
    if (pathname === '/') return route.fulfill({ contentType: 'text/html', body: '<main></main>' })
    if (pathname === '/api/pages/7/comments') {
      const body = route.request().postDataJSON()
      requests.push(body)
      return route.fulfill({ json: [{ ...thread, Resolved: body.resolved }, peer] })
    }
    const source = await readFile(new URL(`../web${pathname}`, import.meta.url), 'utf8').catch(() => null)
    if (source === null) return route.fulfill({ status: 404 })
    return route.fulfill({ contentType: 'text/javascript', body: source })
  })
  await page.goto('http://comments.test/')
  await page.evaluate(async ([comment, peerComment]) => {
    const { showCommentsPanel } = await import('/comments.js')
    showCommentsPanel({
      page: { id: 7, writable: false }, user: { id: 9 }, host: document.querySelector('main'), comments: [comment],
      controller: { commentSelection: () => ({ anchor: 'new-anchor', quote: '阅读选区' }) },
      onComments: next => { window.updatedComments = next },
      locate: selected => { window.located = selected.Anchor; return window.allowLocate === true },
      refresh: () => new Promise(resolve => {
        window.refreshComments = () => resolve([comment, peerComment])
      }),
    })
  }, [thread, peer])

  const panel = page.getByRole('dialog', { name: '评论' })
  assert.ok(await panel.getByRole('heading', { name: '评论' }).evaluate(node => node === document.activeElement))
  assert.doesNotMatch(await panel.innerText(), /\bnull\b/)
  assert.match(await panel.innerText(), /已有讨论/)
  assert.match(await panel.innerText(), /阅读选区/)
  await panel.getByRole('textbox', { name: '评论内容' }).fill('尚未发送的讨论')
  await panel.getByRole('button', { name: '定位', exact: true }).focus()
  await page.evaluate(() => window.refreshComments?.())
  await panel.getByText('同事新发的评论', { exact: true }).waitFor({ timeout: 1500 })
  assert.equal(await page.evaluate(() => document.activeElement.textContent), '定位')
  await panel.getByRole('button', { name: '定位', exact: true }).click()
  assert.equal(await page.evaluate(() => window.located), 'saved-anchor')
  assert.equal(await panel.isVisible(), true)
  await panel.getByRole('button', { name: '标记解决', exact: true }).click()
  await panel.getByRole('button', { name: '已解决 1', exact: true }).click()
  await panel.getByRole('button', { name: '重新打开', exact: true }).waitFor()
  assert.equal(await panel.getByRole('textbox', { name: '评论内容' }).inputValue(), '尚未发送的讨论')
  assert.deepEqual(requests, [{ id: 1, resolved: true }])
  assert.equal(await page.evaluate(() => window.updatedComments[0].Resolved), true)
  await page.evaluate(() => { window.allowLocate = true })
  await panel.getByRole('button', { name: '定位', exact: true }).click()
  await panel.waitFor({ state: 'hidden', timeout: 1500 })
})
