import assert from 'node:assert/strict'
import { test } from 'node:test'
import { settingsCatalog } from '../web/settings-catalog.js'
import { testWorkspace } from './test-workspace.js'

const sizes = [[1366, 850], [768, 760], [375, 812], [320, 600]]
async function resize(page, [width, height]) {
  await page.setViewportSize({ width, height })
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))))
}

// Check rendered geometry, including multiline values. Checking just the
// declared gap misses controls that fall back to inline layout on first load.
async function checkMeters(page) {
  const positions = await page.locator('.storage-usage progress, .space-metrics progress').evaluateAll(nodes =>
    nodes.map(node => {
      const bar = node.getBoundingClientRect()
      const row = node.parentElement.getBoundingClientRect()
      const label = node.previousElementSibling.getBoundingClientRect()
      const help = node.nextElementSibling?.getBoundingClientRect()
      return [bar.top - label.bottom, help ? help.top - bar.bottom : null, row.width - bar.width]
    }))
  assert.ok(positions.length)
  for (const [before, after, inset] of positions) {
    assert.ok(before >= 8, 'value to progress bar gap ' + before)
    if (after != null) assert.ok(after >= 8, 'progress bar to hint gap ' + after)
    assert.ok(Math.abs(inset) <= 1, 'bar should fill its own column')
  }
}

test('personal storage and AI spacing is independent of the settings visited first', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(4500)
  await page.route('**/api/account/storage*', route => route.fulfill({ json: {
    used: 350000, limit: 800000, file: 40000, warning: 85,
    spaces: [
      { space: 1, name: '工作组 1', used: 92000, limit: 90000, source: 'system', reserved: 2048 },
      { space: 2, name: '工作组 2', used: 258000, limit: 0, source: 'space' },
    ],
  } }))
  await page.route('**/api/account/answers/limits', route => route.fulfill({ json: {
    spaces: [1, 2].map(space => ({ space, name: '工作组 ' + space, enabled: true, inherited: true,
      calls: 5, usedCalls: 5, tokens: 15000, usedTokens: 14000, supportsTokens: true, reported: 4 })),
  } }))
  await page.goto('/?settings=usage')
  const table = page.getByRole('table', { name: '各空间用量' })
  const verify = async () => {
    await table.locator('.storage-critical').first().waitFor()
    const rows = table.locator('tbody tr')
    assert.equal(await rows.count(), 3)
    assert.match(await rows.first().innerText(), /全部空间/)
    await rows.first().getByText('10', { exact: true }).waitFor()
    await rows.first().getByText('28,000', { exact: true }).waitFor()
    await rows.first().getByText('有 2 次未返回用量').waitFor()
    assert.equal(await table.locator('progress').count(), 2)
    assert.equal(await page.getByRole('combobox', { name: '空间' }).count(), 0)
    await checkMeters(page)
    const gaps = await table.evaluate(node => {
      const rect = el => el.getBoundingClientRect()
      const label = node.querySelector('tbody tr:nth-child(2) .member-ai-meter span')
      const bar = node.querySelector('progress')
      const next = node.querySelector('tbody tr:nth-child(2) .storage-usage')
      return [rect(label.nextElementSibling).top - rect(label).bottom,
        rect(next).top - rect(bar).bottom, document.documentElement.scrollWidth - innerWidth]
    })
    assert.ok(gaps[0] >= 5 && gaps[1] >= 12 && gaps[2] <= 0, 'AI status gap, usage row gap, overflow ' + gaps)
  }
  for (const size of sizes) { await resize(page, size); await verify() }
  await resize(page, sizes[0])
  await page.goto('/?settings=storage')
  await page.locator('.storage-card progress').first().waitFor()
  await checkMeters(page)
  await page.locator('.settings-scopes [data-scope=personal]').click()
  await page.locator('.settings-nav [data-section=usage]').click()
  await verify()
})

test('space tiles, expanded space picker and per-space usage stay separated', async t => {
  const { context, create } = await testWorkspace(t)
  for (const name of ['产品资料', '工作记录', '项目归档']) await create('/api/spaces', { name })
  const page = await context.newPage()
  page.setDefaultTimeout(4500)
  await page.goto('/?space=1')
  await page.locator('.joined-more').click()
  await page.locator('.space-metrics progress').waitFor()
  for (const size of sizes) {
    await resize(page, size)
    await checkMeters(page)
    for (const list of ['.space-strip', '.joined-list']) {
      const gap = await page.locator(list + ' .space-option').evaluateAll(items => {
        const boxes = items.map(node => node.getBoundingClientRect())
        return boxes.flatMap((a, i) => boxes.slice(i + 1).map(b =>
          Math.max(b.left - a.right, b.top - a.bottom, a.left - b.right, a.top - b.bottom)))
      })
      assert.ok(gap.length && Math.min(...gap) >= 12, list + ' ' + size + ' gaps ' + gap)
    }
  }
  await page.goto('/?space=1&settings=space-members')
  await page.locator('.quota-summary progress').waitFor()
  for (const size of sizes) { await resize(page, size); await checkMeters(page) }
  await page.goto('/?settings=spaces')
  await page.locator('.access-row').first().waitFor()
  const gap = await page.locator('.access-row > div:first-child strong').first().evaluate(el =>
    el.nextElementSibling.getBoundingClientRect().top - el.getBoundingClientRect().bottom)
  assert.ok(gap >= 6, 'space name to description gap ' + gap)
})

test('every settings page loads directly without overflow or crowded input labels', async t => {
  const { context } = await testWorkspace(t, { backupTarget: true })
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const { scopes, about } = settingsCatalog(true, true)
  const entries = [...scopes.flatMap(scope => scope.entries), about]
  for (const [key] of entries.flatMap(entry => entry.pages)) {
    await page.goto('/?settings=' + key)
    await page.locator('.settings-view:not([data-loading]) > .settings-panel').first().waitFor()
    for (const size of [sizes[0], sizes.at(-1)]) {
      await resize(page, size)
      const problems = await page.evaluate(() => {
        const errors = []
        for (const node of document.querySelector('.settings-main').childNodes) {
          if (node.nodeType === Node.TEXT_NODE && node.textContent.trim()) errors.push(['unexpected text', node.textContent])
        }
        if (document.documentElement.scrollWidth > innerWidth + 1) errors.push('overflow')
        for (const label of document.querySelectorAll('.settings-view .field > span:first-child')) {
          const control = label.nextElementSibling
          if (!control || !control.clientHeight || !label.clientHeight) continue
          const a = label.getBoundingClientRect(), b = control.getBoundingClientRect()
          const gap = Math.max(b.top - a.bottom, b.left - a.right)
          if (gap < 8) errors.push([label.textContent, gap])
        }
        return errors
      })
      assert.deepEqual(problems, [], key + ' ' + size + ' ' + JSON.stringify(problems))
    }
  }
})

test('maintenance actions and their filters have room when the toolbar wraps', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.goto('/?space=1')
  await page.getByRole('button', { name: '维护中心', exact: true }).first().click()
  const dialog = page.getByRole('dialog', { name: '维护中心' })
  await dialog.getByText('没有符合条件的页面').waitFor()
  for (const size of sizes) {
    await resize(page, size)
    const [between, below, after] = await dialog.evaluate(root => {
      const find = label => [...root.querySelectorAll('button')].find(node => node.textContent === label).getBoundingClientRect()
      const a = find('失效链接巡检'), b = find('内容反馈')
      const form = root.querySelector('form')
      const hint = form.nextElementSibling.getBoundingClientRect()
      const bounds = form.getBoundingClientRect()
      return [Math.max(b.left - a.right, b.top - a.bottom), bounds.top - Math.max(a.bottom, b.bottom), hint.top - bounds.bottom]
    })
    assert.ok(Math.min(between, below, after) >= 8, size + ' gaps ' + [between, below, after])
  }
})
