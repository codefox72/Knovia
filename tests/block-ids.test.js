import assert from 'node:assert/strict'
import { test } from 'node:test'
import { getSchema } from '@tiptap/core'
import StarterKit from '@tiptap/starter-kit'
import { dropPoint } from '@tiptap/pm/transform'
import { EditorState, TextSelection } from '@tiptap/pm/state'
import { BlockAttributes, editBlockIDs, sourceBlockIDs, withoutBlockIDs } from '../web/editor-block-ids.js'
import { legacyBlockIDs } from '../web/block-ids.js'

const schema = getSchema([StarterKit, BlockAttributes])
const seed = '0123456789abcdefabcdef01'
const firstOf = size => legacyBlockIDs(Array.from({ length: size }, () => ({ group: 0 })), seed)[0].id
const p = (text, id) => schema.node('paragraph', { blockID: id || null }, text && schema.text(text))
const doc = (...nodes) => schema.node('doc', null, nodes)
const id = node => node.attrs.blockID
const ids = doc => doc.children.map(id)

function edit(before, action) {
  const state = EditorState.create({ doc: before })
  const tr = action(state.tr)
  const after = state.apply(tr)
  return editBlockIDs([tr], state, after, seed)?.doc || after.doc
}

test('moves retain identity while split, duplicate and paste cannot claim existing IDs', () => {
  const first = firstOf(2)
  const initial = doc(p('a'), p('b'))
  const reordered = edit(initial, tr => tr.delete(0, 3).insert(3, initial.firstChild))
  assert.equal(id(reordered.lastChild), first)
  const duplicate = edit(reordered, tr => tr.insert(0, reordered.lastChild))
  assert.equal(id(duplicate.lastChild), first)
  assert.equal(new Set(ids(duplicate)).size, 3)
  const split = edit(duplicate, tr => tr.split(7))
  assert.equal(id(split.child(2)), first)
  assert.equal(new Set(ids(split)).size, 4)
  const paste = edit(reordered, tr => tr.replaceWith(3, 6, p('pasted', first)).setMeta('paste', true))
  assert.notEqual(id(paste.lastChild), first)
})

test('source rewrites retain exact unique matches only and no-op round trips keep existing IDs', () => {
  const first = firstOf(4)
  const before = edit(doc(p('a'), p('x'), p('x'), p('z')), tr => tr.insertText('b', 2))
  assert.equal(id(before.firstChild), first)
  const plain = withoutBlockIDs(before)
  assert.equal(sourceBlockIDs(before, plain, seed), before)
  const next = sourceBlockIDs(before, doc(p('x'), p('ab'), p('changed')), seed)
  assert.equal(id(next.child(1)), first)
  for (const index of [0, 2]) assert.ok(!ids(before).includes(id(next.child(index))))
})

test('a legacy list that acquires an implicit paragraph cannot steal a following quote link', () => {
  const quote = schema.node('blockquote', null, [p('quote')])
  const list = schema.node('bulletList', null, [schema.node('listItem', null, [p('implicit')])])
  const html = edit(doc(quote), tr => tr.insertText('x', 2))
  const model = edit(doc(list, quote), tr => tr.insertText('x', 3))
  assert.notEqual(id(html.firstChild.firstChild), id(model.firstChild.firstChild.firstChild))
  assert.equal(id(html.firstChild.firstChild), id(model.lastChild.firstChild))
})

test('a pasted open slice or a drag must follow the original paragraphs', () => {
  const original = doc(p('A', 'kb-' + 'a'.repeat(32)), p('B', 'kb-' + 'b'.repeat(32)), p('C', 'kb-' + 'c'.repeat(32)))
  const [a, b, c] = ids(original)
  const slice = original.slice(1, 4)
  const paste = edit(original, tr =>
    tr.setSelection(TextSelection.create(original, 4)).replaceSelection(slice).setMeta('paste', true))
  assert.deepEqual(paste.children.map(node => node.textContent), ['A', 'A', 'B', 'C'])
  assert.deepEqual(ids(paste).slice(2), [b, c])
  assert.ok(![a, b, c].includes(ids(paste)[1]))
  const moved = edit(original, tr => {
    tr.setSelection(TextSelection.create(original, 1, 4)).deleteSelection()
    const pos = tr.mapping.map(dropPoint(original, 7, slice))
    return tr.replaceRange(pos, pos, slice).setMeta('uiEvent', 'drop')
  })
  assert.deepEqual(moved.children.map(node => node.textContent), ['B', 'A', 'C'])
  assert.deepEqual(ids(moved), [b, a, c])
})

test('legacy IDs can be attached in one operation without changing the insertion point', () => {
  const original = doc(...Array.from({ length: 1000 }, () => p('A')))
  const before = EditorState.create({ doc: original })
  const edit = before.tr.insertText('X', 2401)
  const after = before.apply(edit)
  const identities = editBlockIDs([edit], before, after, seed)
  assert.equal(identities.steps.length, 1)
  assert.equal(identities.selection.from, after.selection.from)
  assert.equal(new Set(ids(identities.doc)).size, 1000)
})
