import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('returning to a document survives lost or ignored settings history entries', async t => {
  const { context, create } = await testWorkspace(t, { basePath: '/lab' })
  const doc = await create('/lab/api/pages', { space: 1, title: '返回原文档' })
  const page = await context.newPage()
  page.setDefaultTimeout(3500)
  await page.goto('/lab/?page=' + doc.id)
  const settings = page.locator('.sidebar-primary button').filter({ hasText: '设置' })
  for (const scenario of ['evicted', 'ignored', 'normal']) {
    await settings.click()
    await page.locator('.settings-scopes [data-scope=workspace]').click()
    await page.locator('.settings-nav [data-section="members"]').click()
    await page.getByRole('tab', { name: '用户组' }).click()
    await page.evaluate(scenario => {
      if (scenario === 'evicted') {
        const entry = history.state
        entry.settingsNavigation.workspace = history.length + 1
        history.replaceState(entry, '')
      }
      if (scenario === 'ignored') history.go = () => {}
    }, scenario)
    await page.locator('.settings-return').click()
    await settings.waitFor()
    assert.equal(new URL(page.url()).search, '?page=' + doc.id)
    assert.equal(await page.evaluate(() => history.state.settingsNavigation), undefined)
    await page.evaluate(() => { delete history.go })
  }
})

test('desktop settings keep the sidebar position when opening a section and going back', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.setViewportSize({ width: 1100, height: 420 })
  await page.goto('/?settings=profile')
  const sidebar = page.locator('.settings-sidebar')
  const link = name => sidebar.getByRole('button', { name, exact: true })
  await link('工作区').click()
  await link('快照与备份').evaluate(node => node.scrollIntoView({ block: 'center' }))
  const offset = () => sidebar.evaluate(node => node.scrollTop)
  const before = await offset()
  assert.ok(before > 0)
  async function verify(name) {
    await page.locator('.settings-main').getByRole('heading', { name, exact: true }).waitFor()
    assert.equal(await offset(), before)
    assert.ok(await link(name).evaluate(node => node === document.activeElement && node.ariaCurrent === 'page'))
    assert.equal(await page.evaluate(() => scrollY), 0)
  }
  await link('快照与备份').click()
  await verify('快照与备份')
  await page.evaluate(() => window.scrollTo(0, 90))
  await link('存储与配额').click()
  await verify('存储与配额')
  await page.goBack()
  await verify('快照与备份')
})

async function assertVisibleButton(button) {
  // Give the media query change event a chance to run after a rotation.
  await button.page().evaluate(() => new Promise(resolve => requestAnimationFrame(resolve)))
  const box = await button.boundingBox()
  assert.ok(Math.round(box.y) >= 0 && Math.round(box.y + box.height) <= button.page().viewportSize().height,
    `button out of view at ${box.y}..${box.y + box.height}`)
}

test('compact settings restore the menu position on return and browser traversal', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.setViewportSize({ width: 390, height: 568 })
  await page.goto('/?settings=home')
  const sidebar = page.locator('.settings-sidebar')
  const back = page.locator('.settings-home-back')
  const length = await page.evaluate(() => history.length)
  await sidebar.getByRole('button', { name: '工作区', exact: true }).click()
  for (const name of ['快照与备份', '邮件与 Webhook']) {
    const item = sidebar.getByRole('button', { name, exact: true })
    await item.evaluate(node => node.scrollIntoView({ block: 'center' }))
    const before = await page.evaluate(() => scrollY)
    assert.ok(before > 0)
    async function checkReturn() {
      await item.waitFor()
      assert.ok(await item.evaluate(node => document.activeElement === node))
      assert.equal(await page.evaluate(() => scrollY), before)
      await assertVisibleButton(item)
    }
    await item.click()
    await page.locator('.settings-main').getByRole('heading', { name, exact: true }).waitFor()
    assert.equal(await page.evaluate(() => scrollY), 0)
    if (name === '快照与备份') await back.click()
    else await page.goBack()
    await checkReturn()
    await page.goForward()
    await back.waitFor()
    assert.equal(await page.evaluate(() => scrollY), 0)
    await page.goBack()
    await checkReturn()
    assert.equal(await page.evaluate(() => history.length), length + 1)
  }
  await sidebar.locator('.settings-return').click()
  await page.getByRole('button', { name: '导航', exact: true }).click()
  await page.getByRole('button', { name: '设置', exact: true }).click()
  await sidebar.waitFor()
  assert.equal(await page.evaluate(() => scrollY), 0)
})

test('compact settings reveal the focused section when returning from a direct link', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.setViewportSize({ width: 390, height: 568 })
  await page.goto('/?settings=mail')
  await page.locator('.settings-home-back').click()
  const item = page.locator('.settings-sidebar [data-section="mail"]')
  await item.waitFor()
  assert.ok(await item.evaluate(node => document.activeElement === node))
  await assertVisibleButton(item)
})

test('rotating a compact section reveals the desktop selection and preserves the menu position', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  const compact = { width: 390, height: 746 }
  await page.setViewportSize(compact)
  await page.goto('/?settings=home')
  await page.locator('.settings-scopes [data-scope=workspace]').click()
  const item = page.locator('.settings-sidebar [data-section="mail"]')
  await item.evaluate(node => node.scrollIntoView({ block: 'center' }))
  const before = await page.evaluate(() => scrollY)
  assert.ok(before > 0)
  await item.click()
  await page.locator('.settings-home-back').waitFor()
  await page.setViewportSize({ width: 823, height: 390 })
  await item.waitFor()
  await assertVisibleButton(item)
  await page.setViewportSize(compact)
  await page.locator('.settings-home-back').click()
  await item.waitFor()
  assert.equal(await page.evaluate(() => scrollY), before)
  await page.goForward()
  await page.locator('.settings-home-back').waitFor()
  await page.setViewportSize({ width: 390, height: 300 })
  await page.goBack()
  await item.waitFor()
  await assertVisibleButton(item)
})

test('settings search opens authorized tabs and badges follow the current queue and space', async t => {
  const { context, create } = await testWorkspace(t)
  const other = await create('/api/spaces', { name: '产品组' })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  let summary = { count: 3, signups: 1, applications: { [other.id]: 2 }, backupFailure: true }
  await page.route('**/api/dashboard?summary=1*', route => route.fulfill({ json: summary }))
  await page.goto('/?space=1')
  await page.locator('[data-dashboard] .pending-marker').getByText('3').waitFor()
  await page.locator('.pending-row').filter({ hasText: '产品组' }).waitFor()
  await page.locator('.sidebar-primary').getByRole('button', { name: '设置', exact: true }).click()
  await page.locator('.settings-scopes [data-scope=space]').click()
  await page.locator('.settings-sidebar .settings-other-queue').getByRole('button', { name: /产品组/ }).click()
  const picker = page.getByRole('combobox', { name: '要修改的空间' })
  assert.equal(await picker.textContent(), '产品组')
  await page.getByRole('tab', { name: /申请与邀请/, selected: true }).getByText('2').waitFor()
  await page.locator('.settings-nav [data-section=space-permissions]').click()
  assert.equal(await picker.textContent(), '产品组')
  await page.locator('.settings-nav [data-section=space-members] [data-type=dot]').waitFor()
  const search = page.getByRole('searchbox', { name: '搜索设置' })
  for (const [word, key] of [['SMTP', 'mail'], ['OIDC', 'providers'], ['注册申请', 'signups']]) {
    await search.fill(word)
    await search.press('Enter')
    await page.locator(`.settings-tabs [data-tab="${key}"][aria-selected=true]`).waitFor()
  }
  await page.locator('.settings-tabs [data-tab=signups] .pending-marker').getByText('1').waitFor()
  await page.locator('.settings-nav [data-section=snapshots] [data-type=warning]').waitFor()
  assert.equal(await page.locator('.settings-nav [aria-current] .pending-marker:visible').count(), 0)
  summary = { count: 0, signups: 0, applications: {} }
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.locator('.pending-marker:visible').first().waitFor({ state: 'hidden' })
  await page.locator('.settings-return').click()
  await page.locator('.home-view').waitFor()
  assert.equal(new URL(page.url()).search, '?space=1')
  assert.equal(await page.locator('.pending-overview:visible').count(), 0)
})
