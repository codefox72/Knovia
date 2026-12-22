import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'
import { chooseOption, selectOptions } from './select-controls.js'

test('space managers preview link changes separately from the sharing switch', async t => {
  const { context, request } = await testWorkspace(t)
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: text => { window.copied = text } } })
  })
  const failures = []
  page.on('pageerror', error => failures.push(error.message))
  for (const [language, rules, preview, confirm, share, warning, width] of [
    ['zh-CN', '站外分享规则', '预览影响', '确认保存', '分享', '撤销', 360],
    ['zh-TW', '站外分享規則', '預覽影響', '確認儲存', '分享', '撤銷', 375],
    ['en', 'External sharing rules', 'Preview impact', 'Confirm changes', 'Share', 'Revoke', 1280],
  ]) {
    await t.test(language, async () => {
      await page.setViewportSize({ width, height: 720 })
      assert.equal((await request.put('/api/account/preferences', { data: { theme: 'light', language } })).status(), 200)
      const { id } = await (await request.post('/api/spaces', { data: { name: language, sharing: true } })).json()
      const root = await (await request.post('/api/pages', { data: { space: id, title: 'Manual' } })).json()
      const path = '/api/pages/' + root.id + '/share'
      const link = (await (await request.put(path, { data: { expiresAt: 0 } })).json()).share
      const settings = '/?space=' + id + '&settings=space-permissions'
      const section = page.getByRole('region', { name: rules })
      const days = section.locator('[name=maxDays]')
      const password = section.locator('[name=requirePassword]')
      const existing = section.locator('[name=applyExisting]')
      const impact = section.getByRole('button', { name: preview })
      const commit = page.getByRole('button', { name: confirm, exact: true })
      const accept = page.locator('[name=confirmRevocation]')
      async function save() {
        const [response] = await Promise.all([
          page.waitForResponse(r => r.url().endsWith('/share-policy')),
          commit.click(),
        ])
        assert.equal(response.status(), 200, await response.text())
        await commit.waitFor({ state: 'hidden' })
      }
      await page.goto(settings)
      await page.locator('[name=sharing]').waitFor()
      assert.equal(await section.count(), 1)
      assert.equal(await days.inputValue(), '0')
      assert.ok(!await password.isChecked() && !await existing.isChecked())
      await days.fill('3')
      await impact.click()
      await save()
      assert.equal((await (await request.get(path)).json()).share.expiresAt, 0)
      await page.goto('/?page=' + root.id)
      await page.getByRole('button', { name: share, exact: true }).click()
      const panel = page.locator('dialog.page-sharing-dialog')
      assert.match(await panel.locator('[name=address]').inputValue(), new RegExp('/share/' + link.token + '$'))
      const choices = panel.locator('[data-select=expiry] button')
      const options = await selectOptions(choices)
      assert.equal(await options.locator('[data-value="30"], [data-value="7"], [data-value=permanent]').count(), 0)
      await options.locator('[data-value=custom]').click()
      const submit = panel.locator('[type=submit]')
      await panel.locator('[name=deadline]').fill((new Date().getFullYear() + 1) + '-02-01T12:00')
      assert.ok(await submit.isDisabled())
      await chooseOption(choices, '1')
      assert.ok(await submit.isEnabled())
      await page.goto(settings)
      assert.equal(await days.inputValue(), '3')
      await password.check()
      await impact.click()
      await save()
      await page.goto('/?page=' + root.id)
      await page.getByRole('button', { name: share, exact: true }).click()
      await panel.getByText(/HTTPS/).first().waitFor()
      await chooseOption(choices, '1')
      assert.ok(await submit.isDisabled())
      assert.equal(await panel.locator('input[type=password]:visible').count(), 0)
      assert.ok(await panel.locator('.share-revoke').isEnabled())
      await panel.locator('.share-link-bar button').click()
      const copied = await page.evaluate(() => window.copied)
      assert.equal(copied, new URL('/share/' + link.token, page.url()).href)
      assert.equal((await request.get('/api/public/' + link.token)).status(), 200)
      await page.goto(settings)
      assert.ok(await password.isChecked())
      await existing.check()
      await impact.click()
      await accept.waitFor()
      assert.ok((await accept.locator('..').innerText()).includes(warning))
      assert.ok(await commit.isDisabled())
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      await accept.check()
      await save()
      assert.ok(!await existing.isChecked())
      assert.equal((await request.get('/api/public/' + link.token)).status(), 404)
      assert.equal((await (await request.get(path)).json()).share, null)
      assert.ok(await page.locator('[name=sharing]').isChecked())
    })
  }
  assert.deepEqual(failures, [])
})
