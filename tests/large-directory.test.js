import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('large directories keep a bounded set of rows and reveal current pages across desktop and mobile', async t => {
  const { context, request, create } = await testWorkspace(t)
  const root = await create('/api/pages', { title: '项目目录', space: 1 })
  const first = await create('/api/pages', { title: '概述', space: 1, parent: root.id })
  const last = await create('/api/pages', { title: '交付清单', space: 1 })
  const data = await (await request.get('/api/pages?space=1&trash=0')).json()
  const get = id => data.find(row => row.id === id)
  const rows = [get(root.id), get(first.id)]
  for (let i = 0; i < 1000; i++) rows.push({ ...get(last.id), id: i + 10000, title: '操作手册' + i })
  rows.push(get(last.id))
  const tab = await context.newPage()
  tab.setDefaultTimeout(8000)
  const errors = []
  tab.on('pageerror', error => errors.push(error.message))
  await tab.route('**/api/pages?space=1&trash=0', route => route.fulfill({ json: rows, headers: { ETag: '"large"' } }))
  const tree = tab.locator('.page-tree')
  const link = id => tree.locator('[data-page="' + id + '"]')
  const visible = id => tab.waitForFunction(id => {
    const view = document.querySelector('.page-tree')
    const current = view?.querySelector('.tree-link[aria-current]')
    if (Number(current?.dataset.page) !== id) return false
    const item = current.getBoundingClientRect()
    const box = view.getBoundingClientRect()
    return item.height > 0 && item.top >= box.top - 1 && item.bottom <= box.bottom + 1 && !window.scrollY
  }, id)
  await tab.goto('/?page=' + first.id)
  await visible(first.id)
  const count = await tree.locator('.tree-row').count()
  t.diagnostic('rendered rows out of 1003: ' + count)
  assert.ok(count < 100)
  const expand = tree.locator('button.tree-toggle').first()
  await expand.click()
  assert.equal(await link(first.id).count(), 0)
  await expand.click()
  await link(first.id).waitFor()
  await link(first.id).focus()
  await tab.keyboard.press('ArrowDown')
  assert.equal(await link(10000).evaluate(n => n === document.activeElement), true)
  await tab.keyboard.press('End')
  await link(last.id).waitFor()
  assert.equal(await link(last.id).evaluate(n => n === document.activeElement), true)
  await tab.keyboard.press('Home')
  assert.equal(await link(root.id).evaluate(n => n === document.activeElement), true)
  await tree.evaluate(n => n.scrollTop = n.scrollHeight / 2)
  await link(10500).waitFor()
  assert.ok(await tree.locator('.tree-row').count() < 100)
  // A browser must still dispatch dragend to the original node after
  // auto-scrolling it out of the painted range.
  await link(10500).evaluate(node => {
    const source = node.closest('.tree-row')
    const tree = node.closest('.page-tree')
    window.drag = new DataTransfer()
    source.dispatchEvent(new DragEvent('dragstart', { bubbles: true, dataTransfer: window.drag }))
    tree.scrollTop = tree.scrollHeight
  })
  await link(last.id).waitFor()
  assert.equal(await link(10500).count(), 1)
  await link(last.id).evaluate(node => {
    const row = node.closest('.tree-row')
    row.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: window.drag, clientY: row.getBoundingClientRect().top + 1 }))
  })
  assert.equal(await tree.locator('[data-drop-placement=before]').count(), 1)
  await link(10500).evaluate(node => node.dispatchEvent(new DragEvent('dragend', { bubbles: true, dataTransfer: window.drag })))
  assert.equal(await link(10500).count(), 0)
  assert.equal(await tree.locator('[data-drop-placement]').count(), 0)
  await link(last.id).click()
  await tab.locator('.document[data-page="' + last.id + '"]').waitFor()
  await visible(last.id)
  // The refreshed directory no longer grants access to the former end row.
  rows.pop()
  rows[2] = { ...rows[2], title: '已刷新' }
  await tab.goBack()
  await visible(first.id)
  await tree.locator('.tree-link[title="已刷新"]').waitFor()
  assert.equal(await tree.locator('.tree-link[aria-current]').count(), 1)
  await tree.evaluate(n => n.scrollTop = n.scrollHeight)
  await link(10999).waitFor()
  assert.equal(await link(last.id).count(), 0)
  rows.push(get(last.id))
  await tab.setViewportSize({ width: 390, height: 720 })
  await tab.goto('/?page=' + last.id)
  await tab.getByRole('button', { name: '导航', exact: true }).click()
  await visible(last.id)
  assert.ok(await tree.locator('.tree-row').count() < 100)
  assert.deepEqual(errors, [])
})

test('a long expanded branch keeps its true drop edge and the current title across remounts', async t => {
  const { context, request, create } = await testWorkspace(t)
  const source = await create('/api/pages', { space: 1, title: '平级页' })
  const folder = await create('/api/pages', { space: 1, title: '全部章节' })
  const first = await create('/api/pages', { space: 1, parent: folder.id, title: '原始标题' })
  const list = await (await request.get('/api/pages?space=1&trash=0')).json()
  const item = page => list.find(row => row.id === page.id)
  const rows = [item(source), item(folder), item(first)]
  for (let i = 0; i < 400; i++) rows.push({ ...item(first), id: i + 20000, title: '分节' + i })
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.route('**/api/pages?space=1&trash=0', route => route.fulfill({ json: rows }))
  await tab.goto('/?page=' + first.id)
  const tree = tab.locator('.page-tree')
  const toggle = tree.locator('button.tree-toggle')
  const current = tree.locator('.tree-link[aria-current]')
  await current.waitFor()
  const dropped = await tree.evaluate(node => {
    const transfer = new DataTransfer()
    const [src, parent] = node.querySelectorAll('.tree-row')
    src.dispatchEvent(new DragEvent('dragstart', { bubbles: true, dataTransfer: transfer }))
    parent.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: transfer, clientY: parent.getBoundingClientRect().bottom - 1 }))
    const title = node.querySelector('[data-drop-placement=after] .tree-link')?.title
    src.dispatchEvent(new DragEvent('dragend', { bubbles: true, dataTransfer: transfer }))
    return title
  })
  assert.equal(dropped, '分节399')
  await tab.getByRole('switch', { name: '编辑模式' }).click()
  const rename = async name => {
    const done = tab.waitForResponse(r => r.request().method() === 'PUT' && new URL(r.url()).pathname === '/api/pages/' + first.id)
    await tab.locator('.page-title').fill(name)
    assert.ok((await done).ok())
    await tab.waitForFunction(name => document.title.startsWith(name), name)
  }
  await rename('展开时改名')
  await toggle.click()
  await toggle.click()
  assert.equal(await current.textContent(), '展开时改名')
  await toggle.click()
  await rename('折叠时改名')
  await toggle.click()
  assert.equal(await current.textContent(), '折叠时改名')
  assert.equal(await tree.locator('.tree-actions[aria-label*="折叠时改名"]').count(), 1)
  const pending = Promise.withResolvers()
  await tab.route('**/api/pages/20000', async route => {
    await pending.promise
    await route.fulfill({ status: 404, json: { error: '不可访问' } })
  })
  try {
    await tree.locator('.tree-link[data-page="20000"]').click()
    const feedback = tree.locator('.tree-link[data-page="20000"].active + [role=status]')
    await feedback.waitFor()
    await toggle.click()
    await toggle.click()
    await feedback.waitFor()
  } finally {
    pending.resolve()
  }
  await tree.locator('[role=status]').waitFor({ state: 'detached' })
  assert.ok(await current.evaluate(link => link.classList.contains('active')))
})

test('opening a branch during delayed search navigation has only one highlighted row even on failure', async t => {
  const { context, create, request } = await testWorkspace(t)
  const current = await create('/api/pages', { title: '正在阅读', space: 1 })
  const folder = await create('/api/pages', { title: '折叠章节', space: 1 })
  const target = await create('/api/pages', { title: '目标文档', space: 1, parent: folder.id })
  const list = await (await request.get('/api/pages?space=1&trash=0')).json()
  const rows = [current, folder, target].map(p => list.find(row => row.id === p.id))
  for (let i = 0; i < 350; i++) rows.push({ ...rows[0], title: '条目' + i, id: i + 30000 })
  const tab = await context.newPage()
  tab.setDefaultTimeout(6000)
  await tab.route('**/api/pages?space=1&trash=0', route => route.fulfill({ json: rows }))
  await tab.goto('/?page=' + current.id)
  const tree = tab.locator('.page-tree')
  const toggle = tree.locator('button.tree-toggle')
  await toggle.waitFor()
  const release = Promise.withResolvers()
  const received = Promise.withResolvers()
  await tab.route('**/api/pages/' + target.id, async route => {
    received.resolve()
    await release.promise
    await route.fulfill({ status: 503, json: { error: '稍后重试' } })
  })
  await tab.keyboard.press('Control+k')
  const search = tab.getByRole('dialog', { name: '搜索文档' })
  await search.getByRole('searchbox', { name: '搜索词' }).fill(target.title)
  await search.getByRole('button', { name: target.title, exact: true }).click()
  try {
    await received.promise
    await tab.waitForTimeout(230) // Expand after the 150 ms loading indicator timer has fired.
    await toggle.click()
    await tree.locator('[role=status]').waitFor()
    assert.deepEqual(await tree.locator('.tree-link.active').allTextContents(), [target.title])
  } finally {
    release.resolve()
  }
  await tree.locator('[role=status]').waitFor({ state: 'detached' })
  assert.deepEqual(await tree.locator('.tree-link.active').allTextContents(), [current.title])
})
