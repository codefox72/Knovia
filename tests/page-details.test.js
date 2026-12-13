import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

test('page details, keyboard tag picker and heading indentation', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-page-details-'))
  const server = await createServer({ configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  t.after(async () => {
    await server.close()
    await rm(cacheDir, { recursive: true, force: true })
  })
  await server.listen()
  const browser = await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const page = await browser.newPage({
    baseURL: `http://127.0.0.1:${server.httpServer.address().port}`, viewport: { width: 1440, height: 900 },
  })
  page.setDefaultTimeout(5000)
  const space = { id: 1, name: '工程空间' }
  const current = {
    id: 1, title: '发布手册', creator: '作者甲', space: 1, writable: true, revision: 1,
    html: '<h2>部署</h2><h3>准备</h3><h4>依赖</h4><h2>回滚</h2>',
  }
  const related = { id: 2, title: '发布记录', space: 1, spaceName: space.name, revision: 1 }
  let tags = ['旧标签']
  let search
  await page.route('**/api/**', async route => {
    const { pathname, searchParams } = new URL(route.request().url())
    let json = []
    if (pathname === '/api/session') json = { ready: true, user: { id: 1, name: '作者甲' } }
    if (pathname === '/api/spaces') json = [space]
    if (pathname === '/api/pages') json = [current, related]
    if (pathname === '/api/pages/1') json = { ...current, tags: tags.join(', ') }
    if (pathname === '/api/pages/2') json = related
    if (pathname === '/api/pages/1/details') json = {
      creator: { name: '作者甲' }, lastUpdatedBy: { name: '编辑乙' },
      created: 1796806800, updated: 1796810400, tags, writable: current.writable, incoming: [], outgoing: [related],
    }
    if (pathname === '/api/pages/1/tags') {
      if (route.request().method() === 'PATCH') {
        const { name: raw, remove } = route.request().postDataJSON()
        const name = raw.trim().toLowerCase().replace(/\s+/gu, '-')
        tags = remove ? tags.filter(tag => tag !== name) : [...tags, name]
        json = tags
      } else json = ['release-notes'].filter(tag => tag.includes(searchParams.get('q').toLowerCase()) && !tags.includes(tag))
    }
    if (pathname === '/api/search') {
      search = searchParams
      json = [related]
    }
    return route.fulfill({ json })
  })
  await page.goto('/?page=1')
  await page.locator('.document').getByText('作者甲', { exact: false }).waitFor()
  const trigger = page.getByRole('button', { name: '页面详情', exact: true })
  await trigger.click()
  const details = page.getByRole('dialog', { name: '页面详情' })
  assert.ok(await details.getByRole('heading', { name: '页面详情' }).evaluate(node => node === document.activeElement))
  await details.getByText('编辑乙', { exact: true }).waitFor()
  await details.getByText('字符数', { exact: true }).waitFor()
  const panelBounds = await details.boundingBox()
  const documentBounds = await page.locator('.document').boundingBox()
  assert.ok(documentBounds.x + documentBounds.width <= panelBounds.x)
  await details.getByRole('button', { name: /传出链接/ }).click()
  const links = page.getByRole('dialog', { name: '反向链接' })
  await links.getByRole('link', { name: /发布记录/ }).waitFor()
  await page.keyboard.press('Escape')
  await details.getByRole('button', { name: '添加标签' }).click()
  const picker = page.getByRole('combobox', { name: '搜索或创建标签' })
  await picker.fill('Rel')
  await page.getByRole('option', { name: 'release-notes', exact: true }).waitFor()
  await picker.press('Enter')
  await details.getByRole('button', { name: '查看标签 release-notes' }).waitFor()
  assert.equal(await picker.inputValue(), '')
  await picker.fill('新 标签')
  await page.getByRole('option', { name: /新-标签/ }).waitFor()
  await picker.press('Enter')
  await details.getByRole('button', { name: '查看标签 新-标签' }).waitFor()
  await picker.press('Escape')
  await details.getByRole('button', { name: '移除标签 旧标签' }).press('Enter')
  await details.getByRole('button', { name: '查看标签 旧标签' }).waitFor({ state: 'detached' })
  assert.ok(await details.getByRole('button', { name: '添加标签' }).evaluate(node => node === document.activeElement))
  await details.getByRole('button', { name: '查看标签 release-notes' }).click()
  const results = page.getByRole('dialog', { name: '搜索文档' })
  await results.getByRole('button', { name: '发布记录' }).waitFor()
  assert.equal(search.get('tag'), 'release-notes')
  assert.equal(search.get('exactTag'), '1')
  await results.getByRole('button', { name: '关闭', exact: true }).click()
  await page.getByRole('button', { name: '评论', exact: true }).click()
  const comments = page.getByRole('dialog', { name: '评论', exact: true })
  await details.waitFor({ state: 'hidden' })
  await comments.getByRole('textbox', { name: '评论内容' }).fill('切换标签后继续写')
  assert.deepEqual(await comments.boundingBox(), panelBounds)
  assert.ok((await page.locator('.document').boundingBox()).width <= documentBounds.width)
  await page.getByRole('button', { name: '目录', exact: true }).click()
  await comments.waitFor({ state: 'hidden' })
  const outline = page.getByRole('dialog', { name: '页面目录' })
  assert.deepEqual(await outline.boundingBox(), panelBounds)
  const outlineHeading = outline.getByRole('heading', { name: '页面目录' })
  assert.ok(await outlineHeading.evaluate(node => node === document.activeElement))
  assert.equal(await outlineHeading.evaluate(node => getComputedStyle(node).outlineStyle), 'none')
  const indents = await outline.locator('li').evaluateAll(items => items.map(item => parseFloat(getComputedStyle(item).paddingInlineStart)))
  assert.equal(indents.length, 4)
  assert.ok(indents[0] < indents[1] && indents[1] < indents[2])
  assert.equal(indents[0], indents[3])
  await page.keyboard.press('Tab')
  assert.ok(await outline.getByRole('button', { name: '关闭', exact: true }).evaluate(node => node === document.activeElement))
  await page.keyboard.press('Escape')
  await outline.waitFor({ state: 'hidden' })
  assert.equal(await comments.getByRole('textbox', { name: '评论内容' }).inputValue(), '切换标签后继续写')
  const tabs = comments.getByRole('tablist', { name: '页面工具' })
  await tabs.getByRole('tab', { name: '评论', selected: true }).press('ArrowLeft')
  await details.getByRole('tab', { name: '详情', selected: true }).waitFor()
  await details.getByRole('button', { name: '关闭「评论」标签页' }).click()
  assert.equal(await page.locator('dialog.side-panel[open]').count(), 1)
  await details.getByRole('button', { name: '关闭', exact: true }).click()
  assert.equal(await page.locator('dialog.side-panel[open]').count(), 0)

  await page.setViewportSize({ width: 390, height: 740 })
  current.writable = false
  await page.reload()
  const share = page.getByRole('button', { name: '分享', exact: true })
  const settings = page.getByRole('dialog', { name: '页面分享' })
  await share.click()
  await settings.getByText('需要此页面的编辑权限才能生成站外分享链接。').waitFor()
  assert.equal(await settings.getByRole('button', { name: '生成分享链接' }).count(), 0)
  await settings.getByRole('button', { name: '关闭' }).click()
  await trigger.click()
  await details.getByRole('button', { name: '查看标签 新-标签' }).waitFor()
  assert.equal(await details.getByRole('button', { name: '添加标签' }).count(), 0)
  const narrowBounds = await details.boundingBox()
  assert.ok(narrowBounds.width <= 390)
  await details.getByRole('button', { name: '关闭', exact: true }).click()
  assert.ok(await trigger.evaluate(node => node === document.activeElement))
  await page.getByRole('button', { name: '评论', exact: true }).click()
  assert.deepEqual(await comments.boundingBox(), narrowBounds)
  await comments.getByRole('button', { name: '关闭', exact: true }).click()
  await page.getByRole('button', { name: '目录', exact: true }).click()
  assert.deepEqual(await outline.boundingBox(), narrowBounds)
  await page.getByRole('button', { name: '附件', exact: true }).click()
  await page.getByRole('tab', { name: '目录' }).click()
  await outline.getByRole('button', { name: '部署', exact: true }).waitFor()

  current.writable = true
  current.restricted = true
  await page.reload()
  await page.getByRole('button', { name: '更多', exact: true }).click()
  await page.getByRole('menuitem', { name: '站外分享', exact: true }).click()
  await settings.getByText('此页面或其上级页面设置了访问限制，无法生成站外分享链接。').waitFor()
  assert.equal(await settings.getByRole('button', { name: '生成分享链接' }).count(), 0)
})
