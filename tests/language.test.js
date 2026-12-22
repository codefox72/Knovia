import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import { createServer } from 'vite'
import { translationKeys } from '../scripts/translation-keys.mjs'
import config from '../vite.config.js'
import { locale, originalLabel, t } from '../web/i18n.js'
import english, { singular } from '../web/locales/en.js'
import traditional from '../web/locales/zh-TW.js'

test('UI translation calls have entries even when both dictionaries would fall back to Chinese', () => {
  const root = new URL('../web/', import.meta.url)
  const missing = new Set()
  for (const file of readdirSync(root, { recursive: true })) {
    if (!file.endsWith('.js') || file.startsWith('locales/')) continue
    const { keys } = translationKeys(file, readFileSync(new URL(file, root), 'utf8'))
    for (const key of keys) {
      if (!english[key] || !traditional[key]) missing.add(file + ' — ' + key)
    }
  }
  assert.deepEqual([...missing], [])
})

test('translations have matching keys and preserve placeholders and literal user input', () => {
  assert.equal(locale, 'en')
  assert.deepEqual(Object.keys(english).sort(), Object.keys(traditional).sort())
  const slots = text => (text.match(/\{\d+\}/g) || []).sort()
  for (const [source, translation] of Object.entries(english)) {
    assert.doesNotMatch(translation, /\p{Script=Han}/u)
    assert.deepEqual(slots(translation), slots(source), source)
    assert.deepEqual(slots(traditional[source]), slots(source), source)
  }
  for (const [source, translation] of Object.entries(singular)) {
    assert.ok(source in english)
    assert.deepEqual(slots(translation), slots(source), source)
  }
  assert.equal(originalLabel('Print to PDF'), '打印为 PDF')
  assert.equal(t('成员', 'role'), 'Member')
  assert.equal(t`${1} 位成员`, '1 member')
  assert.equal(t`${2} 位成员`, '2 members')
  assert.equal(t`${1} 页`, '1 page')
  assert.equal(t`${1} 个附件`, '1 attachment')
  assert.equal(t`${1} 名成员`, '1 member')
  assert.equal(t`${1} 天`, '1 day')
  assert.equal(t`${'1'} 字节`, '1 byte')
  assert.equal(t`${'1,234'} 字节`, '1,234 bytes')
  assert.equal(t`将取消 ${1} 条投递。`, '1 delivery will be canceled.')
  assert.equal(t`将取消 ${2} 条投递。`, '2 deliveries will be canceled.')
  assert.equal(t`${'设置'} 在「${'{0}'}」中提及你`, '设置 mentioned you on “{0}”')
})

test('Vite entry dictionaries cover identity errors, templates and locked shares without workspace messages', async t => {
  const server = await createServer({
    configFile: false, plugins: config.plugins, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, hmr: false, watch: null },
  })
  t.after(() => server.close())
  for (const [language, dictionary] of [['en', english], ['zh-TW', traditional]]) {
    const { default: entry } = await server.ssrLoadModule('/web/locales/' + language + '.js?entry')
    for (const key of ['创建工作区', '已取消授权。', '使用 {0} 登录', '请求失败 ({0})', '访问密码', '验证码', '申请阅读']) {
      assert.equal(entry[key], dictionary[key], language + ' ' + key)
    }
    assert.equal(entry['恢复归档'], undefined, language)
  }
})
