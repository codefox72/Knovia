import assert from 'node:assert/strict'
import { test } from 'node:test'
import { locale, t } from '../web/i18n.js'
import english, { singular } from '../web/locales/en.js'
import traditional from '../web/locales/zh-TW.js'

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
