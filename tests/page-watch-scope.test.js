import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('watch scopes show inherited sources and preserve them when a page is muted', async t => {
  const { context, create } = await testWorkspace(t)
  const parent = await create('/api/pages', { space: 1, title: '产品指南' })
  const child = await create('/api/pages', { space: 1, parent: parent.id, title: '发布步骤' })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const reads = []
  page.on('request', request => {
    if (request.url().endsWith('/watch') && request.method() === 'GET') reads.push(request.url())
  })
  const panel = page.getByRole('dialog', { name: '关注范围' })
  async function open(id) {
    await page.goto('/?page=' + id)
    await page.getByRole('button', { name: '更多', exact: true }).click()
    await page.getByRole('menuitem', { name: '关注页面', exact: true }).click()
    await panel.waitFor()
  }
  async function toggle(name, value) {
    const option = panel.getByRole('checkbox', { name, exact: true })
    assert.equal(await option.isChecked(), !value)
    const saved = page.waitForResponse(res => res.url().endsWith('/watch') && res.request().method() === 'PUT')
    await option.click()
    assert.equal((await saved).status(), 200)
    await panel.getByRole('checkbox', { name, checked: value, exact: true }).waitFor()
  }
  await open(parent.id)
  await toggle('此页及子页', true)
  await open(child.id)
  await panel.getByText(/产品指南/).waitFor()
  await toggle('整个空间', true)
  await toggle('仅此页', true)
  await toggle('仅此页', false)
  await panel.getByRole('status').filter({ hasText: /仍.*产品指南.*整个空间/ }).waitFor()
  await toggle('静音此页', true)
  await open(child.id)
  assert.equal(await panel.getByRole('checkbox', { name: '静音此页' }).isChecked(), true)
  await toggle('静音此页', false)
  await toggle('整个空间', false)
  await panel.getByRole('status').filter({ hasText: /仍.*产品指南/ }).waitFor()
  assert.equal(reads.length, 3, 'one read per opening, no double fetch')
})
