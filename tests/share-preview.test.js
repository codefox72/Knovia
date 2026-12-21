import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { selectOptions } from './select-controls.js'

test('live and fixed share confirmations preview the actual guest scope before publication', async t => {
  const basePath = '/notes'
  const { context, request, create, baseURL } = await testWorkspace(t, { basePath })
  const api = basePath + '/api'
  for (const [language, open, direct, fixed, prepare, publish, preview, chapters, files, excluded, copy, action] of [
    ['zh-CN', '分享', '创建独立分享', '固定版本分享', '生成交付清单', '确认发布', '访客预览', '公开章节', '附件', '此内容未包含在分享中', '复制本页的章节链接', '发布固定分享'],
    ['zh-TW', '分享', '建立獨立分享', '固定版本分享', '產生交付清單', '確認發布', '訪客預覽', '公開章節', '附件', '此內容未包含在分享中', '複製本頁的章節連結', '發佈固定分享'],
    ['en', 'Share', 'Create direct link', 'Fixed version share', 'Prepare manifest', 'Confirm publication', 'Visitor preview', 'Public chapters', 'Attachments', 'Content excluded from this share', 'Copy chapter link', 'Publish fixed share'],
  ]) await t.test(language, async () => {
    const page = await context.newPage()
    page.setDefaultTimeout(4500)
    const failed = []
    page.on('pageerror', error => failed.push(error.message))
    await page.addInitScript(() => {
      Object.defineProperty(navigator, 'clipboard', { value: { writeText: text => { window.copied = text } } })
    })
    assert.ok((await request.put(api + '/account/preferences', { data: { theme: 'light', language } })).ok())
    const { id: space } = await create(api + '/spaces', { name: language, sharing: true })
    const add = (title, parent = 0) => create(api + '/pages', { space, title, parent })
    const parent = await add('Handbook')
    const root = await add('Release notes', parent.id)
    const child = await add('Appendix', root.id)
    const path = api + '/pages/' + root.id
    const childPath = api + '/pages/' + child.id
    const file = await request.post(childPath + '/files', { multipart: {
      file: { name: 'manual.txt', mimeType: 'text/plain', buffer: Buffer.from('readme') },
    } })
    assert.ok(file.ok(), await file.text())
    const { url } = await file.json()
    const html = '<p>Chapter text</p><a href="' + url + '">File one</a><a href="' + url + '">Same file</a><img src="https://example.invalid/test" alt="Picture">'
    assert.ok((await request.put(childPath, { data: { title: child.title, html } })).ok())
    assert.ok((await request.put(path, { data: { title: root.title, html: '<p>Published text</p><div data-kind="sync" data-source="' + parent.id + '/b32d119a-1337-4031-a9f3-bdbb15a8c3ae"></div>' } })).ok())
    const { share } = await (await request.put(api + '/pages/' + parent.id + '/share', {
      data: { descendants: true, action: 'add', pages: [root.id] },
    })).json()
    await page.route('https://example.invalid/**', route => { failed.push('remote image requested'); return route.abort() })
    await page.goto(basePath + '/?page=' + root.id)
    const panel = page.locator('dialog.page-sharing-dialog[open]')
    await page.setViewportSize({ width: language === 'en' ? 1280 : 375, height: 760 })
    const click = name => panel.getByRole('button', { name, exact: true }).click()
    await page.getByRole('button', { name: open, exact: true }).click()
    await click(direct)
    const total = (n, f) => panel.getByText(chapters + ' ' + n + ' · ' + files + ' ' + f, { exact: true })
    const showPreview = async () => {
      await total(2, 1).waitFor()
      await click(preview)
      const guest = panel.locator('.share-preview article')
      await guest.getByText('Published text').waitFor()
      assert.ok((await guest.innerText()).includes(excluded))
      await click('Appendix')
      await guest.getByText('Chapter text').waitFor()
      assert.ok((await guest.innerText()).includes('Same file'))
      assert.equal(await guest.locator('[src],[href]').count(), 0)
      assert.equal(await panel.locator('[name=address]').count(), 0)
      assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
    }
    assert.equal(await panel.getByRole('button', { name: preview }).count(), 1, 'offer live visitor preview before creating a link')
    await total(1, 0).waitFor()
    await panel.locator('[name=scope][value=children]').check()
    await panel.getByRole('checkbox', { name: /Appendix/ }).check()
    await showPreview()
    await panel.locator('[name=scope][value=root]').check()
    await total(1, 0).waitFor()
    assert.equal(await panel.getByText('Chapter text').count(), 0)
    assert.equal((await (await request.get(path + '/share')).json()).share, null)
    await click(fixed)
    await panel.getByRole('checkbox', { name: /Appendix/ }).check()
    await click(prepare)
    await panel.getByRole('button', { name: publish }).waitFor()
    await showPreview()
    await click(copy)
    assert.equal(await page.evaluate(() => window.copied), baseURL + basePath + '/share/' + share.token + '/' + root.id)
    await click(publish)
    await panel.locator('[name=address]').waitFor()
    assert.ok(await panel.getByRole('button', { name: copy }).isVisible())
    await page.goto(basePath + '/?space=' + space + '&settings=space-audit')
    await page.locator('.audit-center summary').filter({ hasText: action }).waitFor()
    const audit = page.locator('.audit-center')
    const options = await selectOptions(audit.locator('[data-select=action] button'))
    for (const key of ['prepare', 'refresh', 'remove', 'publish', 'consent']) {
      const row = options.locator('[data-value="share.' + key + '"]')
      assert.equal(await row.count(), 1)
      assert.doesNotMatch(await row.innerText(), /share\./)
    }
    assert.deepEqual(failed, [])
    await page.close()
  })
})

test('a stale live scope or a denied fixed publication clears the visitor preview', async t => {
  const { context, request, create } = await testWorkspace(t)
  const { id: space } = await create('/api/spaces', { name: 'Publications', sharing: true })
  const tab = await context.newPage()
  tab.setDefaultTimeout(5000)
  const dialog = tab.locator('dialog.page-sharing-dialog[open]')
  const button = name => dialog.getByRole('button', { name, exact: true })
  const root = await create('/api/pages', { title: 'Manual', space })
  const path = '/api/pages/' + root.id
  assert.ok((await request.put(path, { data: { title: root.title, html: '<p>Previously visible</p>' } })).ok())
  async function open() {
    await tab.goto('/?page=' + root.id)
    await tab.getByRole('button', { name: '分享', exact: true }).click()
    await button('访客预览').click()
    await dialog.getByText('Previously visible').waitFor()
  }
  await open()
  const { share } = await (await request.put(path + '/share', { data: { descendants: false } })).json()
  await button('创建分享链接').click()
  await dialog.getByRole('alert').waitFor()
  await t.test('live selection changed in another window', async () => {
    assert.equal(await dialog.getByText('Previously visible').count(), 0)
    assert.ok(await button('创建分享链接').isDisabled())
  })
  assert.ok((await request.delete('/api/spaces/' + space + '/shares/' + share.id)).ok())
  assert.ok((await request.post(path + '/delivery', { data: { action: 'prepare' } })).ok())
  await open()
  // The publisher can lose access between preview and confirmation.
  assert.ok((await request.post('/api/logout')).ok())
  await button('确认发布').click()
  await dialog.getByRole('alert').waitFor()
  await t.test('session expired before publication', async () => {
    assert.equal(await dialog.getByText('Previously visible').count(), 0)
    assert.ok(await button('确认发布').isDisabled())
  })
})
