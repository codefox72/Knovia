import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

const sizes = [[1366, 768], [1024, 700], [701, 650], [390, 740], [320, 600], [820, 390]]
async function resize(page, [width, height]) {
  await page.setViewportSize({ width, height })
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
}

test('settings tables keep short labels together and fit their own container', async t => {
  const { context, request } = await testWorkspace(t)
  const admin = await request.post('/api/admin', { data: { action: 'group', name: '内容编辑组' } })
  assert.equal(admin.status(), 200)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  for (const section of ['groups', 'members', 'storage', 'managed', 'email']) {
    await page.goto('/?settings=' + section)
    await page.locator(section === 'email' ? '.email-group legend' : 'table tbody td').first().waitFor()
    for (const size of sizes) {
      await resize(page, size)
      const issues = await page.evaluate(() => {
        const errors = []
        if (document.documentElement.scrollWidth > innerWidth + 1) errors.push('page')
        for (const table of document.querySelectorAll('table')) {
          if (table.scrollWidth > table.parentElement.clientWidth + 1) errors.push(table.ariaLabel)
          for (const cell of table.querySelectorAll('tbody td, tbody button, .workspace-settings-state')) {
            for (const node of cell.childNodes) {
              if (node.nodeType !== 3 || !node.textContent.trim()) continue
              const range = document.createRange()
              range.selectNodeContents(node)
              const rects = [...range.getClientRects()]
              if (rects.length > 1 || rects.some(r => r.right > cell.getBoundingClientRect().right + 1)) errors.push(node.textContent)
            }
          }
        }
        return errors
      })
      assert.deepEqual(issues, [], section + ' ' + size)
    }
  }
  await request.put('/api/account/preferences', { data: { theme: 'light', language: 'en' } })
  await page.goto('/?settings=members')
  const creation = page.getByText('Always allowed', { exact: false })
  await resize(page, [320, 600])
  assert.equal(await creation.evaluate(node => {
    const range = document.createRange()
    range.selectNodeContents(node.lastChild)
    return range.getClientRects().length
  }), 1)
})

test('settings editors fit without scrolling the dialog or an inner form', async t => {
  const { context } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  for (const [key, title] of [['webhooks', '新增 Webhook'], ['providers', '新增提供方'], ['managed', '新建权限集合']]) {
    await page.goto('/?settings=' + key)
    const trigger = page.getByRole('button', { name: title, exact: true })
    await trigger.scrollIntoViewIfNeeded()
    const original = await page.evaluate(() => scrollY)
    await trigger.click()
    const modal = page.getByRole('dialog', { name: title })
    if (key === 'providers') {
      await modal.getByRole('combobox', { name: '平台' }).click()
      await page.getByRole('option', { name: 'OpenID Connect' }).click()
    }
    await modal.locator('input[name=name]').fill('保留输入')
    for (const size of sizes) {
      await resize(page, size)
      const issues = await modal.evaluate(dialog => {
        const errors = []
        for (const node of [dialog, ...dialog.querySelectorAll('*')]) {
          if (!node.clientWidth || node.matches('input, textarea')) continue
          const style = getComputedStyle(node)
          if ((node.scrollHeight > node.clientHeight + 1 && /auto|scroll/.test(style.overflowY)) ||
              (node.scrollWidth > node.clientWidth + 1 && /auto|scroll/.test(style.overflowX))) {
            errors.push(node.className || node.tagName)
          }
        }
        if (dialog.scrollWidth > dialog.clientWidth + 1) errors.push('width')
        return errors
      })
      assert.deepEqual(issues, [], title + ' ' + size)
      const save = await modal.locator('[type=submit]').boundingBox()
      assert.ok(save.y >= 0 && save.y + save.height <= size[1] + 1, title + ' ' + size)
      if (size[0] === 320 && key === 'managed') {
        await modal.getByRole('button', { name: '页面管理' }).click()
        await modal.getByRole('checkbox', { name: '排序', exact: true }).check()
        await modal.getByRole('button', { name: '阅读与导出' }).click()
        await modal.getByRole('button', { name: '页面管理' }).click()
        assert.ok(await modal.getByRole('checkbox', { name: '排序', exact: true }).isChecked())
      }
    }
    assert.equal(await modal.locator('input[name=name]').inputValue(), '保留输入')
    if (key === 'providers') {
      await resize(page, [320, 600])
      await modal.getByRole('button', { name: '服务端点' }).click()
      const issuer = modal.locator('input[name=issuer]')
      await issuer.fill('https://login.example.test')
      await modal.locator('[type=submit]').click()
      await modal.locator('input[name=key]').waitFor()
      for (const [key, value] of Object.entries({ key: 'work', clientId: 'client', secret: 'test', password: 'test' })) {
        await modal.locator('input[name=' + key + ']').fill(value)
      }
      await modal.locator('[type=submit]').click()
      await issuer.waitFor()
      assert.equal(await issuer.inputValue(), 'https://login.example.test')
    }
    await resize(page, sizes[0])
    await page.keyboard.press('Escape')
    await modal.waitFor({ state: 'hidden' })
    await page.waitForFunction(top => Math.abs(scrollY - top) < 2, original)
  }
})
