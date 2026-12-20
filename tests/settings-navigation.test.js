import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('desktop settings keep the sidebar position when opening a section and going back', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.setViewportSize({ width: 1100, height: 420 })
  await page.goto('/?settings=profile')
  const sidebar = page.locator('.settings-sidebar')
  const link = name => sidebar.getByRole('button', { name, exact: true })
  await link('自动备份').evaluate(node => node.scrollIntoView({ block: 'center' }))
  const offset = () => sidebar.evaluate(node => node.scrollTop)
  const before = await offset()
  assert.ok(before > 0)
  async function verify(name) {
    await page.locator('.settings-main').getByRole('heading', { name, exact: true }).waitFor()
    assert.equal(await offset(), before)
    assert.ok(await link(name).evaluate(node => node === document.activeElement && node.ariaCurrent === 'page'))
    assert.equal(await page.evaluate(() => scrollY), 0)
  }
  await link('自动备份').click()
  await verify('自动备份')
  await page.evaluate(() => window.scrollTo(0, 90))
  await link('快照设置').click()
  await verify('快照设置')
  await page.goBack()
  await verify('自动备份')
})
