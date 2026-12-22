import assert from 'node:assert/strict'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { memberInviter } from './smtp-inbox.js'
import { chooseOption } from './select-controls.js'
import { inviteSpace } from './space-access.js'
import { testWorkspace } from './test-workspace.js'

test('attachment text shows a located excerpt, rechecks previews and manages the separate index', { timeout: 90000 }, async t => {
  const { context, request, create } = await testWorkspace(t)
  const owner = await create('/api/pages', { space: 1, title: '交付手册' })
  const path = '/api/pages/' + owner.id
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  const links = []
  async function upload(name, buffer) {
    const res = await request.post(path + '/files', { multipart: { file: { name, mimeType: 'application/octet-stream', buffer } } })
    assert.equal(res.status(), 201)
    links.push(`<a href="${(await res.json()).url}">read</a>`)
  }
  await upload('manual.txt', Buffer.from('这是一份需要逐条对照执行的仓库交接和验收流程记录说明书\n\n核对库存 <img src=x>'))
  await upload('logo.png', Buffer.from('GIF89aXyz'))
  await upload('old.txt', Buffer.from([0xff, 0x82]))
  const chromium = process.env.KNOVIA_BROWSER !== 'webkit'
  if (chromium) {
    await tab.setContent('<div style="break-after:page">One</div><div>故障转移 Fallback42</div>')
    await upload('guide.pdf', await tab.pdf())
  }
  async function save(html) {
    const page = await (await request.get(path)).json()
    const res = await request.put(path, { data: { ...page, html } })
    assert.equal(res.status(), 200)
  }
  await save('<p>库存记录</p>'.repeat(40) + '<p>' + links.join(' ') + '</p>')
  const endpoint = '/api/admin/attachment-index'
  for (let i = 0; i < 100; i++) {
    const { success, skipped, unsupported } = await (await request.get(endpoint)).json()
    if (success + skipped === links.length - 1 && unsupported === 1) break
    await delay(100)
  }
  await tab.setViewportSize({ width: 320, height: 720 })
  await tab.goto('/?space=1')
  await tab.getByRole('button', { name: '导航', exact: true }).waitFor()
  await tab.keyboard.press('Control+k')
  const search = tab.getByRole('dialog', { name: '搜索文档' })
  const term = search.getByRole('searchbox', { name: '搜索词' })
  const result = name => search.getByRole('button', { name, exact: true })
  const expand = hit => hit.locator('..').getByRole('button', { name: '附件预览', exact: true })
  const preview = search.getByRole('region', { name: '附件预览' })
  await term.fill('库存')
  const manual = result('manual.txt')
  assert.match(await manual.innerText(), /第 3 行/)
  assert.equal(await manual.locator('mark').innerText(), '库存')
  assert.equal(await manual.locator('img').count(), 0)
  assert.ok(await manual.locator('mark').evaluate(mark =>
    mark.getBoundingClientRect().bottom <= mark.parentElement.getBoundingClientRect().bottom + 1), 'hidden match on a narrow screen')
  await manual.click()
  const back = tab.getByRole('button', { name: '返回搜索结果' })
  async function checkLocation() {
    await back.waitFor({ timeout: 2500 })
    assert.equal(new URL(tab.url()).searchParams.get('page'), String(owner.id))
    assert.match(await tab.getByRole('region', { name: '搜索定位' }).innerText(), /第 1 处 \/ 共 1 处/)
    assert.ok(await tab.locator('.attachment-reference').first().evaluate(el => {
      const rect = el.getBoundingClientRect()
      const current = CSS.highlights?.get('search-current')?.values().next().value
      return rect.top > 0 && rect.bottom <= innerHeight && (!CSS.highlights || current?.toString() === 'read')
    }))
    await back.click()
    await manual.waitFor()
    assert.equal(await term.inputValue(), '库存')
  }
  await checkLocation()
  await expand(manual).click()
  await preview.getByText('库存', { exact: true }).click()
  await checkLocation()
  await expand(manual).click()
  await preview.getByText('库存', { exact: true }).waitFor()
  assert.match(await preview.innerText(), /第 3 行/)
  await preview.getByRole('button', { name: '收起预览' }).click()
  if (chromium) {
    await term.fill('Fallback42')
    const pdf = result('guide.pdf')
    assert.match(await pdf.innerText(), /第 2 页/)
    await expand(pdf).click()
    await preview.getByText('Fallback42', { exact: true }).waitFor()
    assert.match(await preview.innerText(), /第 2 页/)
    if (await tab.evaluate(() => navigator.pdfViewerEnabled !== false)) {
      assert.match(await preview.locator('iframe').getAttribute('src'), /#page=2$/)
    }
    await term.fill('库存')
    await manual.waitFor()
  }
  await expand(manual).click()
  await preview.getByText('库存', { exact: true }).waitFor()
  await preview.getByRole('button', { name: '放大预览' }).click()
  const enlarged = tab.getByRole('dialog', { name: '附件预览' })
  await enlarged.getByText('库存', { exact: true }).waitFor()
  await save('<p>' + links.slice(1).join(' ') + '</p>')
  const loads = []
  tab.on('request', event => { if (event.url().includes('/files/')) loads.push(event.url()) })
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await manual.waitFor({ state: 'detached' })
  await enlarged.waitFor({ state: 'detached' })
  assert.equal(await term.inputValue(), '库存')
  assert.deepEqual(loads, [])
  assert.doesNotMatch(await search.innerText(), /核对库存/)
  await tab.goto('/?settings=attachment-index')
  const panel = tab.getByRole('region', { name: '附件全文检索', exact: true })
  const action = name => panel.getByRole('button', { name, exact: true })
  await panel.getByText('old.txt', { exact: true }).waitFor()
  assert.match(await panel.innerText(), /无法识别编码/)
  assert.equal(await action('重试').count(), 0)
  assert.match(await panel.innerText(), /已自动忽略 1 个不支持全文提取的附件/)
  assert.doesNotMatch(await panel.innerText(), /logo\.png/)
  assert.equal(await action('已跳过 1').getAttribute('aria-pressed'), 'true')
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
  if (chromium) {
    await action('已索引 1').click()
    await panel.getByText('guide.pdf', { exact: true }).waitFor()
    await checkIndexedRow(panel, (await (await request.get(endpoint)).json()).bytes)
    assert.doesNotMatch(await panel.innerText(), /old\.txt|logo\.png/)
    await action('刷新').click()
    await panel.getByText('guide.pdf', { exact: true }).waitFor()
  }
  await action('停用全文检索').click()
  await action('启用全文检索').waitFor()
  const limit = panel.getByLabel('单个附件上限（MiB）')
  await limit.fill('4')
  await action('应用并重建').click()
  const confirm = tab.getByRole('dialog', { name: '重建附件索引' })
  await confirm.getByRole('button', { name: '确认重建' }).click()
  await action('停用全文检索').waitFor()
  assert.equal((await (await request.get(endpoint)).json()).maxMiB, 4)
  await action('清空索引').click()
  await tab.getByRole('dialog', { name: '清空附件索引' }).getByRole('button', { name: '确认清空' }).click()
  await action('启用全文检索').waitFor()
  assert.equal((await (await request.get(endpoint)).json()).bytes, 0)
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
})

test('attachment index revalidates visible jobs without replacing the administrator’s edit', { timeout: 60000 }, async t => {
  const { browser, request, create, baseURL } = await testWorkspace(t)
  const inviter = await memberInviter(t, request, baseURL)
  const account = { name: '临时管理员', email: 'index@example.test', password: 'index test password' }
  const { users } = await inviter.add(account)
  const user = users.find(entry => entry.email === account.email).id
  const role = async role => assert.ok((await request.post('/api/admin', { data: { action: 'role', user, role } })).ok())
  await role('admin')
  const context = await browser.newContext({ baseURL })
  assert.ok((await context.request.post('/api/login', { data: account })).ok())
  await inviteSpace(request, context.request, 1, user)
  const owner = await create('/api/pages', { space: 1, title: '测试来源' })
  const path = '/api/pages/' + owner.id
  const grant = async defaultRole => assert.ok((await request.put(path + '/permissions', { data: { defaultRole } })).ok())
  const file = await request.post(path + '/files', { multipart: { file: {
    name: 'restricted.txt', mimeType: 'text/plain', buffer: Buffer.from('Private material'),
  } } })
  const original = await (await request.get(path)).json()
  const html = `<a href="${(await file.json()).url}">read</a>`
  assert.ok((await request.put(path, { data: { ...original, html } })).ok())
  const endpoint = '/api/admin/attachment-index'
  for (let i = 0; i < 100; i++) {
    if ((await (await context.request.get(endpoint)).json()).success === 1) break
    await delay(100)
  }
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.goto('/?settings=attachment-index')
  const panel = tab.getByRole('region', { name: '附件全文检索', exact: true })
  const filename = panel.getByText('restricted.txt', { exact: true })
  await filename.waitFor()
  const limit = panel.getByLabel('单个附件上限（MiB）')
  await limit.fill('8')
  async function holdResponse(button) {
    const fetched = Promise.withResolvers()
    const release = Promise.withResolvers()
    const finished = Promise.withResolvers()
    t.after(release.resolve)
    await tab.route('**/api/admin/attachment-index?*', async route => {
      const response = await route.fetch()
      fetched.resolve()
      await release.promise
      await route.fulfill({ response }).finally(finished.resolve)
    }, { times: 1 })
    await panel.getByRole('button', { name: button, exact: true }).click()
    await fetched.promise
    return async () => {
      release.resolve()
      await finished.promise
      await tab.evaluate(() => new Promise(resolve => requestAnimationFrame(resolve)))
    }
  }

  const finishRead = await holdResponse('刷新')
  await limit.focus()
  await grant('none')
  assert.equal((await (await context.request.get(endpoint)).json()).success, 0)
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  assert.doesNotMatch(await panel.innerText(), /restricted\.txt|已索引 1/)
  await panel.getByText(/已索引 0/).waitFor()
  await finishRead()
  assert.equal(await filename.count(), 0)
  assert.equal(await limit.inputValue(), '8')
  assert.ok(await limit.evaluate(node => document.activeElement === node))
  await grant('view')
  await tab.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await filename.waitFor()

  // The mutation has committed but its response still includes the old
  // filename. A focus check must win without replaying the mutation.
  const finishWrite = await holdResponse('停用全文检索')
  await grant('none')
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await panel.getByText(/已索引 0/).waitFor()
  const refreshed = tab.waitForResponse(response => response.url().includes(endpoint) && response.request().method() === 'GET')
  await finishWrite()
  await refreshed
  await panel.getByText(/已索引 0/).waitFor()
  assert.equal(await filename.count(), 0)
  assert.equal(await limit.inputValue(), '8')
  await grant('view')
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await filename.waitFor()

  // Refreshing the jobs or toggling the index cannot silently rebase the
  // edited limit. The original revision must conflict on confirmation.
  const confirm = tab.getByRole('dialog', { name: '重建附件索引' })
  await panel.getByRole('button', { name: '应用并重建' }).click()
  const conflict = tab.waitForResponse(response => response.url().includes(endpoint) && response.request().method() === 'POST')
  await confirm.getByRole('button', { name: '确认重建' }).click()
  assert.equal((await conflict).status(), 409)
  await panel.getByRole('alert').waitFor()
  await panel.getByRole('button', { name: '刷新' }).click()
  await filename.waitFor()
  await panel.getByRole('button', { name: '应用并重建' }).click()
  await confirm.waitFor()
  await role('member')
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await confirm.waitFor({ state: 'detached' })
  assert.equal(await filename.count(), 0)
  assert.equal(await limit.count(), 0)
  // A role change can reload the entire workspace before the index check
  // finishes. The replacement settings view must also explain the loss.
  const denied = tab.locator('.settings-layout[data-active=profile]').getByRole('alert').filter({ hasText: '没有访问权限' })
  await panel.getByRole('alert').or(denied).first().waitFor()
})

test('readable JSON beyond the preview prefix links to the original line and obeys workspace exclusions', { timeout: 60000 }, async t => {
  const { context, request, create } = await testWorkspace(t)
  const page = await create('/api/pages', { space: 1, title: '项目配置' })
  const path = '/api/pages/' + page.id
  const data = '[\r\n' + ('"' + 'a'.repeat(72) + '",\r\n').repeat(3600) + '\r\n"配置核验 <img src=x onerror=alert(1)>",\r\n' +
    JSON.stringify({ value: 'x'.repeat(12000) + '长行定位' + 'x'.repeat(5000) }) + '\r\n]'
  const uploaded = await request.post(path + '/files', { multipart: {
    file: { name: 'plan.JSON', mimeType: 'application/octet-stream', buffer: Buffer.from(data) },
  } })
  const file = await uploaded.json()
  const original = await (await request.get(path)).json()
  assert.ok((await request.put(path, { data: { ...original, html: '<a href="' + file.url + '">版本信息</a>' } })).ok())
  const endpoint = '/api/admin/attachment-index'
  async function until(reason) {
    for (let i = 0; i < 100; i++) {
      const { jobs, excluded } = await (await request.get(endpoint)).json()
      if (reason ? excluded === 1 && jobs.length === 0 : jobs[0]?.status === 'success') return
      await delay(100)
    }
    assert.fail('index job not updated')
  }
  await until()
  const tab = await context.newPage()
  tab.setDefaultTimeout(8000)
  await tab.setViewportSize({ width: 390, height: 800 })
  await tab.goto('/?space=1')
  await tab.getByRole('button', { name: '导航', exact: true }).waitFor()
  await tab.keyboard.press('Control+k')
  const search = tab.getByRole('dialog', { name: '搜索文档' })
  await search.getByRole('searchbox', { name: '搜索词' }).fill('配置核验')
  const row = search.getByRole('button', { name: 'plan.JSON', exact: true })
  assert.match(await row.innerText(), /第 3603 行/)
  await row.locator('..').getByRole('button', { name: '附件预览', exact: true }).click()
  const hit = search.locator('.preview-line-match[data-line="3603"]')
  assert.match(await hit.innerText(), /配置核验 <img/)
  assert.equal(await hit.locator('img').count(), 0)
  assert.ok(await hit.evaluate(el => {
    const rect = el.getBoundingClientRect()
    const container = el.closest('.preview-text-scroll').getBoundingClientRect()
    return rect.top >= container.top && rect.top < container.bottom
  }))
  await search.getByRole('searchbox', { name: '搜索词' }).fill('长行定位')
  await row.getByText('长行定位', { exact: true }).waitFor()
  await row.locator('..').getByRole('button', { name: '附件预览', exact: true }).click()
  const longHit = search.locator('.preview-line-match[data-line="3604"]')
  assert.equal(await longHit.innerText(), '长行定位')
  assert.ok(await longHit.evaluate(el => {
    const rect = el.getBoundingClientRect()
    const container = el.closest('.preview-text-scroll').getBoundingClientRect()
    return rect.top >= container.top && rect.bottom <= container.bottom
  }))
  await tab.goto('/?settings=attachment-index')
  const panel = tab.getByRole('region', { name: '附件全文检索', exact: true })
  const editor = panel.getByLabel('排除的文件名')
  const defaults = await editor.inputValue()
  assert.match(defaults, /\.env/)
  const save = panel.getByRole('button', { name: '保存排除规则' })
  await editor.fill('test/*.json')
  await save.click()
  await panel.getByText(/排除规则最多/).waitFor()
  await editor.fill(defaults + '\n*.json')
  await save.click()
  await panel.getByText(/已按排除规则忽略 1 个附件/).waitFor()
  await until('excluded')
  assert.equal(await panel.getByRole('button', { name: '重试' }).count(), 0)
  assert.equal((await request.get(file.url + '?preview=1&currentText=1')).status(), 404)
  assert.equal((await request.get(file.url + '?download=1')).status(), 200)
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
  await editor.fill(defaults)
  await save.click()
  await until()
})

test('extraction shows retries only for temporary errors and keeps ignored-only results out of the list', { timeout: 60000 }, async t => {
  const { context } = await testWorkspace(t)
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  let retries = 0
  let visible = true
  const failures = [
    { name: '交付记录.pdf', reason: 'timeout', retryable: true, id: 'slow' },
    { name: '项目档案.docx', reason: 'invalid', retryable: false, id: 'broken' },
  ].map(job => ({ ...job, status: 'failed', attempts: 1 }))
  await tab.route('**/api/admin/attachment-index?*', async route => {
    const request = route.request()
    if (request.method() === 'POST') {
      assert.equal(request.postDataJSON().action, 'retry')
      assert.equal(request.postDataJSON().id, 'slow')
      retries++
    }
    const jobs = visible ? failures.slice(retries) : []
    await route.fulfill({ json: {
      enabled: true, userId: 1, revision: 1, maxMiB: 20, bytes: 0,
      pending: 0, failed: jobs.length, skipped: 0, success: 0, excluded: 12,
      unsupported: 500, jobs, filter: jobs.length ? 'failed' : 'auto', more: false,
    } })
  })
  await tab.goto('/?settings=attachment-index')
  const report = tab.locator('.attachment-index-report')
  const retry = report.getByRole('button', { name: '重试' })
  await retry.waitFor()
  assert.equal(await retry.count(), 1)
  assert.match(await report.innerText(), /需要关注 2 项/)
  for (const width of [1440, 880, 768, 390, 320]) {
    await tab.setViewportSize({ width, height: 810 })
    assert.ok(await report.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
  }
  await retry.click()
  await retry.waitFor({ state: 'detached' })
  assert.equal(retries, 1)
  assert.equal(await report.locator('li').count(), 1)
  visible = false
  await report.getByRole('button', { name: '刷新' }).click()
  await report.locator('li').waitFor({ state: 'detached' })
  assert.match(await report.innerText(), /已自动忽略 500 个不支持全文提取的附件。 已按排除规则忽略 12 个附件。/)
  assert.doesNotMatch(await report.innerText(), /需要关注|暂无记录/)
})

async function checkIndexedRow(panel, bytes) {
  const row = panel.locator('.attachment-index-jobs li')
  assert.doesNotMatch(await row.innerText(), /已索引|尝试/)
  assert.equal(await row.locator('small').textContent(), bytes.toLocaleString('zh-CN') + ' 字节')
  const fit = await row.evaluate(node => {
    const name = node.querySelector('a').getBoundingClientRect()
    const size = node.querySelector('small').getBoundingClientRect()
    return Math.abs(name.top - size.top) < 5 && name.right + 8 <= size.left &&
      size.right <= node.getBoundingClientRect().right + 1 && name.height < 26 && node.scrollWidth <= node.clientWidth + 1
  })
  assert.ok(fit, 'the filename and index size should fit on one line with a gap')
}

test('space managers inspect only their selected space, follow the file to its page and lose the report on resignation', { timeout: 65000 }, async t => {
  const { browser, request, create, baseURL } = await testWorkspace(t)
  const account = { name: '空间负责人', email: 'index-manager@example.test', password: 'manager password' }
  const inviter = await memberInviter(t, request, baseURL)
  const { users } = await inviter.add(account)
  const manager = await browser.newContext({ baseURL })
  assert.ok((await manager.request.post('/api/login', { data: account })).ok())
  const user = users.find(entry => entry.email === account.email).id
  const other = await create('/api/spaces', { name: '研发组' })
  const tab = await manager.newPage()
  tab.setDefaultTimeout(7000)
  await tab.goto('/?settings=space-attachment-index')
  await tab.locator('.settings-nav').waitFor()
  assert.equal(await tab.locator('[data-section=space-attachment-index]').count(), 0)
  const owners = []
  const longName = '研发资料'.repeat(12) + '-2.json'
  for (const space of [1, other.id]) {
    await inviteSpace(request, manager.request, space, user)
    await inviteSpace(request, manager.request, space, user, 'manager')
    const owner = await create('/api/pages', { space, title: '记录' + space })
    owners.push(owner)
    const path = '/api/pages/' + owner.id
    const upload = await request.post(path + '/files', { multipart: { file: {
      name: space === 1 ? 'notes-1.json' : longName, mimeType: 'application/json', buffer: Buffer.from('{"ok":true}'),
    } } })
    const original = await (await request.get(path)).json()
    const html = '<a href="' + (await upload.json()).url + '">notes</a>'
    assert.ok((await request.put(path, { data: { ...original, html } })).ok())
  }
  for (let i = 0; i < 100; i++) {
    if ((await (await request.get('/api/admin/attachment-index')).json()).success === 2) break
    await delay(100)
  }
  await tab.goto('/?settings=managed&settingsSpace=1')
  await tab.locator('.settings-nav [data-section=space-attachment-index]').click()
  const panel = tab.getByRole('region', { name: '全文检索', exact: true })
  const link = panel.getByRole('link', { name: 'notes-1.json' })
  await link.waitFor()
  assert.doesNotMatch(await panel.innerText(), /停用全文检索|清空索引|应用并重建|保存排除规则/)
  assert.match(await panel.innerText(), /20 MiB/)
  assert.equal(await panel.locator('.attachment-index-space input, .attachment-index-space textarea').count(), 0)
  await panel.locator('.attachment-index-space summary').click()
  await panel.getByText('.env', { exact: true }).waitFor()
  assert.equal(await link.getAttribute('href'), '/?page=' + owners[0].id)
  const opened = manager.waitForEvent('page')
  await link.click()
  const page = await opened
  await page.waitForURL('**/?page=' + owners[0].id)
  await page.close()
  const local = panel.locator('.attachment-index-local')
  await local.locator('summary').click()
  const rules = local.getByLabel('本空间排除的文件名')
  const save = local.getByRole('button', { name: '保存空间规则' })
  assert.equal(await rules.inputValue(), '')
  await rules.fill('bad/*.json')
  await save.click()
  await local.getByText(/排除规则最多/).waitFor()
  assert.equal(await rules.inputValue(), 'bad/*.json')
  await rules.fill('*.JSON\n*.json')
  await save.click()
  await panel.getByText(/已按排除规则忽略 1 个附件/).waitFor()
  assert.equal(await link.count(), 0)
  assert.equal(await rules.inputValue(), '*.json')
  assert.equal(await panel.getByText('.env', { exact: true }).count(), 1)
  await tab.reload()
  await local.locator('summary').click()
  assert.equal(await rules.inputValue(), '*.json')
  // Refresh must preserve the draft and its original policy revision.
  await rules.fill('*.draft')
  const spacePath = '/api/spaces/1/attachment-index'
  const { revision: globalRevision, spaceRevision } = await (await request.get(spacePath)).json()
  assert.ok((await request.post(spacePath, { data: {
    action: 'space-exclude', userId: 1, spaceId: 1, revision: globalRevision, spaceRevision, exclusions: '*.json\n*.log',
  } })).ok())
  await panel.getByRole('button', { name: '刷新' }).click()
  await local.getByText('本空间排除规则 (2)').waitFor()
  assert.equal(await rules.inputValue(), '*.draft')
  await save.click()
  await local.getByRole('button', { name: '放弃编辑并加载最新规则' }).click()
  await tab.waitForFunction(() => document.querySelector('.attachment-index-local textarea')?.value === '*.json\n*.log')
  await rules.fill('')
  await save.click()
  await link.waitFor()
  await chooseOption(tab.getByRole('combobox', { name: '要修改的空间' }), other.id)
  await panel.getByRole('link', { name: longName }).waitFor()
  assert.equal(await link.count(), 0)
  assert.equal(await rules.inputValue(), '')
  assert.equal(await panel.getByRole('button', { name: '已索引 1' }).getAttribute('aria-pressed'), 'true')
  const endpoint = '/api/admin/attachment-index'
  const { revision } = await (await request.get(endpoint)).json()
  assert.ok((await request.post(endpoint, { data: { action: 'disable', userId: 1, revision } })).ok())
  await panel.getByRole('button', { name: '刷新' }).click()
  await panel.getByText('已停用', { exact: true }).waitFor()
  assert.equal(await panel.getByRole('button', { name: '启用全文检索' }).count(), 0)
  await tab.setViewportSize({ width: 320, height: 720 })
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
  const indexPath = '/api/spaces/' + other.id + '/attachment-index'
  await checkIndexedRow(panel, (await (await manager.request.get(indexPath)).json()).bytes)
  assert.ok((await manager.request.post('/api/spaces/' + other.id + '/participation', { data: { action: 'resign' } })).ok())
  await tab.evaluate(() => window.dispatchEvent(new Event('focus')))
  await tab.getByText('该设置不可用或你没有访问权限，已返回个人资料。').waitFor()
  assert.equal(await panel.count(), 0)
  assert.equal((await manager.request.get(indexPath)).status(), 404)
})
