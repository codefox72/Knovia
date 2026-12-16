import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parseSync } from 'vite'
import { locale, t } from '../web/i18n.js'
import english, { singular } from '../web/locales/en.js'
import traditional from '../web/locales/zh-TW.js'

test('UI translation calls have entries even when both dictionaries would fall back to Chinese', () => {
  const root = new URL('../web/', import.meta.url)
  const missing = new Set()
  for (const file of readdirSync(root, { recursive: true })) {
    if (!file.endsWith('.js') || file.startsWith('locales/')) continue
    const { program, errors } = parseSync(file, readFileSync(new URL(file, root), 'utf8'))
    assert.deepEqual(errors, [], file)
    function check(key) {
      if (!english[key] || !traditional[key]) missing.add(file + ' — ' + key)
    }
    function visit(node) {
      if (!node || typeof node !== 'object') return
      if (node.type === 'CallExpression' && node.callee.name === 't') {
        const [source, context] = node.arguments
        const options = source.type === 'ConditionalExpression' ? [source.consequent, source.alternate] : [source]
        for (const option of options) {
          if (option.type === 'Literal') check(option.value + (context ? '|' + context.value : ''))
        }
      } else if (node.type === 'TaggedTemplateExpression' && node.tag.name === 't') {
        check(node.quasi.quasis.map(q => q.value.cooked).reduce((key, part, i) => key + '{' + (i - 1) + '}' + part))
      }
      for (const child of Object.values(node)) visit(child)
    }
    visit(program)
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
  assert.equal(t('成员', 'role'), 'Member')
  assert.equal(t`${1} 位成员`, '1 member')
  assert.equal(t`${2} 位成员`, '2 members')
  assert.equal(t`${'设置'} 在「${'{0}'}」中提及你`, '设置 mentioned you on “{0}”')
})
