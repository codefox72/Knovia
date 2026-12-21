import { chineseInterface } from './language.js'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { createServer } from 'vite'

test('page details, keyboard tag picker, heading indentation and sharing controls', async t => {
  const cacheDir = await mkdtemp(join(tmpdir(), 'knovia-page-details-'))
  const server = await createServer({ plugins: [chineseInterface], configFile: false, cacheDir, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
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
  const space = { id: 1, sharing: true, name: '工程空间' }
  const current = {
    id: 1, title: '发布手册', creator: '作者甲', space: 1, writable: true, abilities: ['read', 'properties', 'share', 'comment', 'edit'], revision: 1,
    html: '<h2>部署</h2><h3>准备</h3><h4>依赖</h4><h2>回滚</h2>',
  }
  const related = { id: 2, title: '发布记录', space: 1, spaceName: space.name, revision: 1 }
  let tags = ['旧标签']
  let canShare = true
  let shareSettings
  const shareWrites = []
  let search
  await page.route('**/api/**', async route => {
    const { pathname, searchParams } = new URL(route.request().url())
    let json = []
    if (pathname === '/api/session') json = { ready: true, user: { id: 1, name: '作者甲' } }
    if (pathname === '/api/spaces') json = [space]
    if (pathname === '/api/pages') json = [current, related]
    if (pathname === '/api/pages/1') json = { ...current, tags: tags.join(', ') }
    if (pathname === '/api/pages/2') json = related
    if (pathname === '/api/pages/1/share-status') json = { shared: Boolean(shareSettings) }
    if (pathname === '/api/pages/1/share') {
      if (route.request().method() === 'PUT') {
        const body = route.request().postDataJSON()
        shareWrites.push(body)
        if ((body.expectedAbsent && shareSettings) || (body.expected &&
            body.expected.descendants !== shareSettings?.descendants)) {
          return route.fulfill({ status: 409, json: { error: '分享设置已变更' } })
        }
        shareSettings = { id: 7, token: 'test-link', descendants: body.descendants, indexable: false }
      }
      json = { share: shareSettings || null, canShare }
    }
    if (pathname === '/api/pages/1/share' && searchParams.has('candidates')) json.pages = [
      { id: 2, parent: 1, author: '编辑乙', title: related.title, state: 'approved' },
      { id: 3, parent: 1, author: '编辑乙', title: '部署记录', state: 'available' },
      { id: 4, parent: 1, author: '编辑乙', title: '部署记录', state: 'available' },
    ]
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
  await page.route('**/api/pages/1/share/preview', route => route.fulfill({ json: { chapterCount: 1, fileCount: 0 } }))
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
  current.abilities = ['read', 'share']
  await page.reload()
  const share = page.getByRole('button', { name: '分享', exact: true })
  const shareBadge = page.getByText('已对外分享', { exact: true })
  const settings = page.getByRole('dialog', { name: '页面分享' })
  const checkShareAppearance = async () => {
    await page.mouse.move(0, 0)
    const background = node => getComputedStyle(node).backgroundColor
    const comment = page.getByRole('button', { name: '评论', exact: true })
    assert.equal(await share.evaluate(background), await comment.evaluate(background))
  }
  await checkShareAppearance()
  await shareBadge.waitFor({ state: 'hidden' })
  await share.click()
  await settings.getByRole('button', { name: '创建分享链接' }).click()
  assert.equal(await settings.getByRole('link', { name: '打开公开页' }).getAttribute('target'), '_blank')
  assert.deepEqual(shareWrites[0], { expectedAbsent: true, expiresInDays: 7, descendants: false })
  await settings.getByRole('button', { name: '关闭' }).click()
  await checkShareAppearance()
  await shareBadge.waitFor()
  const badgeBounds = await shareBadge.boundingBox()
  assert.ok(badgeBounds.x >= 0 && badgeBounds.x + badgeBounds.width <= 390)
  await t.test('a long source path scrolls inside the mobile popover and can be retried', async () => {
    const endpoint = '**/api/pages/1/share-status?details=1'
    const trail = Array.from({ length: 32 }, (_, i) => ({ title: '章节' + i, sharedHere: i % 4 === 0 }))
    trail.at(-1).title = current.title
    let attempts = 0
    await page.route(endpoint, route => ++attempts === 1
      ? route.fulfill({ status: 503, json: { error: '暂时不可用' } })
      : route.fulfill({ json: { shared: true, sources: { trail } } }))
    await shareBadge.click()
    const origin = page.getByRole('dialog', { name: '分享来源' })
    await origin.getByRole('button', { name: '重试' }).click()
    await origin.getByText(current.title, { exact: true }).waitFor({ state: 'attached' })
    const scroller = origin.locator('.share-origin-body')
    assert.ok(await scroller.evaluate(el => el.tabIndex === 0 && el.scrollHeight > el.clientHeight))
    await scroller.focus()
    await page.keyboard.press('End')
    await origin.getByText(current.title, { exact: true }).scrollIntoViewIfNeeded()
    assert.ok(await scroller.evaluate(el => el.scrollTop > 0))
    await page.keyboard.press('Escape')
    await origin.waitFor({ state: 'hidden' })
    await page.unroute(endpoint)
  })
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
  const openMobileTool = async action => {
    await page.getByRole('button', { name: '更多', exact: true }).click()
    const tools = page.getByRole('dialog', { name: '更多工具' })
    assert.equal(await tools.getByRole('button', { name: '页面管理' }).count(), 0)
    await tools.getByRole('button', { name: '目录、详情与附件' }).click()
    await page.getByRole('dialog', { name: '目录、详情与附件' }).getByRole('button', { name: action, exact: true }).click()
  }
  await openMobileTool('目录')
  assert.deepEqual(await outline.boundingBox(), narrowBounds)
  await openMobileTool('附件')
  await page.getByRole('tab', { name: '目录' }).click()
  await outline.getByRole('button', { name: '部署', exact: true }).waitFor()

  current.restricted = true
  await page.reload()
  await share.click()
  await settings.getByRole('link', { name: '打开公开页' }).waitFor()
  const descendants = settings.getByRole('radio', { name: '包含子页面' })
  assert.equal(await descendants.isChecked(), false)
  await descendants.check()
  await settings.getByRole('button', { name: '保存更改' }).click()
  const candidates = settings.getByRole('region', { name: '邀请其他作者的子页面' })
  await candidates.getByText('编辑乙 · 已同意').waitFor()
  assert.deepEqual(shareWrites[1], { id: 7, expected: { descendants: false, autoNewChildren: false }, descendants: true, action: 'invite', pages: [] })
  for (const id of [3, 4]) {
    const label = `部署记录（#${id}）`
    await candidates.getByText(label, { exact: true }).waitFor()
    assert.equal(await candidates.getByRole('checkbox', { name: `邀请《${label}》的作者` }).inputValue(), String(id))
  }
  const warning = settings.getByText(/现有子页面邀请和授权都会清除/)
  await settings.getByRole('radio', { name: '仅当前页面' }).check()
  await warning.waitFor()
  await candidates.waitFor({ state: 'hidden' })
  await descendants.check()
  await warning.waitFor({ state: 'hidden' })
  await candidates.waitFor()
  await settings.getByRole('radio', { name: '仅当前页面' }).check()
  shareSettings.descendants = false
  await settings.getByRole('button', { name: '保存更改' }).click()
  await settings.getByRole('alert').filter({ hasText: '分享设置已变更' }).waitFor()
  await settings.getByRole('button', { name: '重新加载' }).click()
  assert.equal(await descendants.isChecked(), false)
  assert.equal(await settings.getByRole('checkbox', { name: /搜索引擎/ }).count(), 0)
  await settings.getByRole('button', { name: '关闭' }).click()

  await t.test('large chapter trees use document scrolling and keep branch selections for managers and authors', async () => {
    const pages = Array.from({ length: 120 }, (_, i) => ({
      id: i + 2, parent: 1, depth: 1, title: '章节' + i, author: '编辑乙', state: 'available',
    }))
    pages.push({ id: 122, parent: 2, depth: 2, title: '附录', author: '编辑乙', state: 'available' },
      { id: 123, parent: 122, depth: 3, title: '明细', author: '编辑乙', state: 'available' },
      { id: 124, parent: 122, depth: 3, title: '检查项', author: '编辑乙', state: 'available' },
      { id: 125, parent: 2, depth: 2, title: '等待中的邀请', author: '编辑乙', state: 'pending' },
      { id: 126, parent: 125, depth: 3, title: '后续讨论', author: '编辑丙', state: 'available' },
      { id: 127, parent: 2, depth: 2, title: '作者已授权', author: '编辑丙', state: 'approved' })
    pages[2].title = 'Word'.repeat(90)
    let manager = true
    let submitted
    const ownPath = '**/api/pages/1/share*'
    await page.route(ownPath, route => {
      if (route.request().method() === 'PUT') submitted = route.request().postDataJSON().pages
      return route.fulfill({ json: { canShare: true, canAddChapters: manager,
        share: { id: 7, token: 'test-link', descendants: true, selectedOnly: manager, indexable: false },
        pages: new URL(route.request().url()).searchParams.has('candidates') ? pages : undefined } })
    })
    try {
      for (const direct of [true, false]) {
        manager = direct
        await page.setViewportSize(direct ? { width: 1440, height: 900 } : { width: 360, height: 550 })
        await share.click()
        const tree = settings.getByRole('list', { name: '子页面层级' })
        await tree.waitFor()
        assert.equal(await tree.getByRole('listitem').count(), pages.length)
        const label = title => direct ? `选择《${title}》` : `邀请《${title}》的作者`
        const choice = title => tree.getByRole('checkbox', { name: label(title), exact: true })
        const mixed = target => target.evaluate(input => input.indeterminate)
        assert.equal(await choice('等待中的邀请').count(), 0)
        assert.equal(await choice('作者已授权').count(), 0)
        assert.equal(await choice('后续讨论').isDisabled(), direct)
        await choice('明细').check()
        assert.ok(await mixed(choice('章节0')))
        assert.ok(await mixed(choice('附录')))
        const toggle = tree.getByRole('button', { name: '收起《章节0》的子页面' })
        await toggle.click()
        await choice('章节0').focus()
        await page.keyboard.press('Space')
        assert.ok(await choice('章节0').isChecked())
        await tree.getByRole('button', { name: '展开《章节0》的子页面' }).click()
        assert.ok(await choice('检查项').isChecked())
        await tree.getByRole('button', { name: '仅选本页：章节0' }).click()
        assert.ok(await mixed(choice('章节0')))
        assert.equal(await choice('明细').isChecked(), false)
        await choice('章节0').click()
        await choice('章节0').uncheck()
        assert.equal(await mixed(choice('章节0')), false)
        assert.equal(await choice('检查项').isChecked(), false)
        assert.equal(await choice('附录').isChecked(), false)
        await choice('明细').check()
        const geometry = await tree.evaluate(node => ({
          fits: node.clientHeight >= node.scrollHeight - 1 && node.clientWidth >= node.scrollWidth - 1,
          indents: [...node.querySelectorAll('.share-tree-row')].slice(0, 3).map(row => parseFloat(getComputedStyle(row).paddingInlineStart)),
        }))
        assert.ok(geometry.fits)
        assert.ok(geometry.indents[0] < geometry.indents[1] && geometry.indents[1] < geometry.indents[2])
        await tree.getByRole('button', { name: '收起《章节0》的子页面' }).click()
        await choice('明细').waitFor({ state: 'hidden' })
        await choice('章节119').check()
        assert.ok(await tree.evaluate(node => window.scrollY > 0 && node.scrollTop === 0))
        const submit = settings.getByRole('button', { name: direct ? '保存更改' : '保存并发送邀请' })
        assert.ok(await submit.evaluate(button => {
          const before = button.getBoundingClientRect()
          window.scrollBy(0, -200)
          const after = button.getBoundingClientRect()
          return Math.abs(before.top - after.top) < 1 && after.top >= 0 && after.bottom <= innerHeight + 1
        }))
        assert.ok(await settings.evaluate(node => {
          const box = node.getBoundingClientRect()
          return node.classList.contains('dialog-page') && box.height > innerHeight &&
            node.scrollHeight <= node.clientHeight + 1 && box.left >= 0 && box.right <= innerWidth &&
            node.querySelector('.dialog-content').scrollWidth <= node.querySelector('.dialog-content').clientWidth
        }))
        const [response] = await Promise.all([
          page.waitForResponse(res => res.url().endsWith('/share') && res.request().method() === 'PUT'),
          submit.click(),
        ])
        assert.equal(response.status(), 200)
        assert.deepEqual(submitted.sort((a, b) => a - b), direct ? [2, 121, 122, 123] : [121, 123])
        await settings.getByRole('button', { name: '关闭', exact: true }).click()
      }
    } finally {
      await page.unroute(ownPath)
    }
  })

  current.creator = '创建者丙'
  current.writable = true
  current.abilities = ['read', 'edit', 'share']
  current.restricted = false
  canShare = false
  shareSettings = null
  await page.reload()
  await share.click()
  await settings.getByText('站外分享未开启或你没有分享权限。').waitFor()
  assert.equal(await settings.getByRole('button', { name: '创建分享链接' }).count(), 0)
  await settings.getByRole('button', { name: '关闭' }).click()

  await t.test('changing an invitation requires reviewing its new scope before resubmission', async () => {
    let invitationId = 36
    const submitted = []
    await page.route('**/api/notifications', route => route.fulfill({ json: [
      { Kind: 'shareInvite', ID: 36, Request: 9, Actor: '创建者丙', Title: '项目文档', Seen: true },
      { Kind: 'mention', ID: 8, Page: 2, Actor: '作者甲', Title: '真实提及', Seen: true },
      { Kind: 'unknown', ID: 11, Page: 0, Seen: true },
    ] }))
    await page.route('**/api/shares/9/invitation', route => {
      const request = route.request()
      if (request.method() === 'PATCH') {
        const decision = request.postDataJSON()
        submitted.push(decision)
        if (decision.invitationId !== invitationId) {
          return route.fulfill({ status: 409, json: { error: '分享邀请已更新，请刷新后再试' } })
        }
      }
      return route.fulfill({ json: { shareId: 9, invitationId, title: '项目文档', sharer: '创建者丙',
        pages: [
          { id: 2, title: related.title, state: 'pending' }, { id: 3, title: related.title, state: 'pending' },
          { id: 4, title: '已无权查看的页面', state: 'approved', unreadable: true },
          ...(invitationId === 37 ? [{ id: 5, title: '补充章节', state: 'pending' }] : []),
        ] } })
    })
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.getByRole('button', { name: '通知', exact: true }).click()
    const alerts = page.getByRole('dialog', { name: '通知', exact: true })
    await alerts.getByRole('button', { name: /提及你/ }).waitFor()
    assert.equal(await alerts.getByRole('button', { name: /提及你/ }).count(), 1)
    await alerts.getByText('此版本无法显示这条通知，请刷新页面后查看。').waitFor()
    const originalURL = page.url()
    const inboxNode = await alerts.elementHandle()
    await alerts.getByRole('button', { name: /站外分享邀请.*创建者丙.*项目文档/ }).click()
    assert.equal(page.url(), originalURL)
    const invite = page.getByRole('dialog', { name: '站外分享邀请' })
    assert.equal(await invite.evaluate((node, previous) => node === previous, inboxNode), true)
    await inboxNode.dispose()
    for (const id of [2, 3]) {
      const label = `发布记录（#${id}）`
      const published = invite.getByRole('link', { name: label, exact: true })
      assert.equal(await published.getAttribute('href'), `/?page=${id}`)
      assert.equal(await published.getAttribute('target'), '_blank')
      await invite.getByRole('radiogroup', { name: `《${label}》的授权决定` }).waitFor()
    }
    await invite.getByRole('radiogroup', { name: '《已无权查看的页面》的授权决定' }).waitFor()
    assert.equal(await invite.getByRole('link', { name: '已无权查看的页面' }).count(), 0)
    const choice = invite.getByRole('radiogroup', { name: '《发布记录（#2）》的授权决定' })
    await choice.getByRole('radio', { name: '同意分享' }).check()
    invitationId++
    await invite.getByRole('button', { name: '保存授权决定' }).click()
    await invite.getByRole('alert').filter({ hasText: '分享邀请已更新，请刷新后再试' }).waitFor()
    await invite.getByRole('button', { name: '重新加载' }).click()
    await invite.getByRole('link', { name: '补充章节' }).waitFor()
    assert.equal(await choice.getByRole('radio', { name: '暂不处理' }).isChecked(), true)
    assert.equal(await invite.getByRole('button', { name: '保存授权决定' }).isDisabled(), true)
    assert.deepEqual(submitted, [{ invitationId: 36, decisions: [{ pageId: 2, state: 'approved' }] }])
  })

  await t.test('an author without a space can revisit an approval from their profile', async () => {
    await page.route('**/api/spaces', route => route.fulfill({ json: [] }))
    await page.route('**/api/notifications', route => route.fulfill({ json: [] }))
    await page.route('**/api/share-invitations', route => route.fulfill({ json: { invitations: [
      { shareId: 9, title: '站外分享', sharer: '创建者丙', pages: [{ id: 4, state: 'approved' }] },
    ] } }))
    await page.goto('/?settings=profile')
    await page.getByRole('button', { name: '收到的分享邀请' }).click()
    await page.getByRole('dialog', { name: '通知', exact: true }).getByRole('button', { name: /站外分享.*创建者丙/ }).click()
    const invite = page.getByRole('dialog', { name: '站外分享邀请' })
    await invite.getByRole('radiogroup', { name: '《已无权查看的页面》的授权决定' }).getByRole('radio', { name: '撤回授权' }).check()
    const decision = page.waitForRequest(request => request.url().endsWith('/api/shares/9/invitation') && request.method() === 'PATCH')
    await invite.getByRole('button', { name: '保存授权决定' }).click()
    assert.deepEqual((await decision).postDataJSON().decisions, [{ pageId: 4, state: 'withdrawn' }])
  })
})
