import assert from 'node:assert/strict'
import { test } from 'node:test'
import { settingsCatalog } from '../web/settings-catalog.js'
import english from '../web/locales/en.js'
import traditional from '../web/locales/zh-TW.js'
import { launchWorkspace } from './test-workspace.js'

// Use neutral test data so interface labels can be checked without translating
// account names, space names or any document content.
test('all settings screens use the selected language, including labels and server errors', { timeout: 150000 }, async t => {
  const { browser, baseURL } = await launchWorkspace(t, { backupTarget: true })
  const context = await browser.newContext({ baseURL, locale: 'de-DE' })
  const request = context.request
  const setup = await request.post('/api/setup', { data: {
    name: 'Alex', email: 'alex@example.test', password: 'navigation test password', defaultLanguage: 'en',
  } })
  assert.equal(setup.status(), 201)
  const { scopes, about } = settingsCatalog(true, true)
  const entries = [...scopes.flatMap(scope => scope.entries), about]
  const page = await context.newPage()
  page.setDefaultTimeout(7000)
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  const translated = new Set(Object.values(traditional))
  const ruleError = '排除规则最多 64 条，每条最多 128 个字符，仅支持文件名和通配符 *、?'
  for (const [language, messages] of [['en', english], ['zh-TW', traditional], ['zh-CN', {}]]) {
    const saved = await request.put('/api/account/preferences', { data: { language, theme: 'light' } })
    assert.ok(saved.ok())
    for (const [key] of entries.flatMap(entry => entry.pages)) {
      await page.goto('/?settings=' + key)
      await page.locator('.settings-view:not([data-loading]) > .settings-panel').first().waitFor()
      assert.equal(await page.locator('html').getAttribute('lang'), language)
      assert.equal(await page.locator('.settings-layout').getAttribute('data-active'), key)
      if (key === 'licenses') {
        const repository = page.getByRole('link', { name: messages['GitHub 仓库'] || 'GitHub 仓库', exact: true })
        assert.equal(await repository.count(), 1)
        assert.equal(await repository.getAttribute('href'), 'https://github.com/codefox72/Knovia')
        assert.equal(await repository.getAttribute('target'), '_blank')
        assert.equal(await repository.getAttribute('rel'), 'noopener noreferrer')
      }
      if (key.endsWith('attachment-index')) {
        await page.locator('.attachment-index-report').waitFor()
        if (key === 'space-attachment-index') {
          await page.locator('.attachment-index-space summary').click()
          await page.locator('.attachment-index-local summary').click()
          await page.locator('.attachment-index-local textarea').fill('invalid/*.json')
          await page.locator('.attachment-index-local .primary').click()
          await page.getByText(messages[ruleError] || ruleError, { exact: true }).waitFor()
        } else {
          await page.locator('textarea[name=exclusions]').fill('invalid/*.json')
          await page.locator('.attachment-index-policy .primary').click()
          await page.getByText(messages[ruleError] || ruleError, { exact: true }).waitFor()
        }
      }
      if (language === 'zh-CN') continue
      const labels = await page.locator('.settings-layout').evaluate(root => {
        const text = [document.title, ...root.innerText.split('\n')]
        for (const node of root.querySelectorAll('[aria-label],[placeholder],[title],[alt]')) {
          for (const name of ['aria-label', 'placeholder', 'title', 'alt']) {
            if (node.hasAttribute(name)) text.push(node.getAttribute(name))
          }
        }
        return Array.from(new Set(text.map(s => s.trim()).filter(Boolean)))
      })
      for (const label of labels) {
        if (label === '简体中文' || label === '繁體中文') continue
        if (language === 'en') assert.doesNotMatch(label, /\p{Script=Han}/u, key + ' — ' + label)
        if (language === 'zh-TW' && Object.hasOwn(traditional, label)) {
          assert.ok(translated.has(label), key + ' — ' + label)
        }
      }
    }
  }
  assert.deepEqual(errors, [])
})
