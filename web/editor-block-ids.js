import { Extension } from '@tiptap/core'
import { isChangeOrigin } from '@tiptap/extension-collaboration'
import { Plugin } from '@tiptap/pm/state'
import { Mapping, Transform } from '@tiptap/pm/transform'
import { blockGroup, isBlockID, legacyBlockIDs, mergedIDs } from './block-ids.js'

function newID() {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  return 'kb-' + Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
}

const types = ['paragraph', 'heading']
export const BlockAttributes = Extension.create({
  name: 'blockAttributes',
  addGlobalAttributes() {
    return [{ types, attributes: {
      blockID: {
        default: null, keepOnSplit: false,
        parseHTML: el => isBlockID(el.dataset.knoviaBlock) ? el.dataset.knoviaBlock : null,
        renderHTML: attrs => isBlockID(attrs.blockID) ? { 'data-knovia-block': attrs.blockID } : {},
      },
      mergedIDs: {
        default: null, keepOnSplit: false,
        parseHTML: el => mergedIDs(el.dataset.knoviaMerged).join(' ') || null,
        renderHTML: attrs => {
          const value = mergedIDs(attrs.mergedIDs).join(' ')
          return value ? { 'data-knovia-merged': value } : {}
        },
      },
    } }]
  },
})

function blocks(doc, seed) {
  const list = []
  doc.descendants((node, pos, parent) => {
    if (!types.includes(node.type.name)) return !node.isTextblock
    const group = blockGroup(node.type.name === 'heading', parent.type.name)
    const id = isBlockID(node.attrs.blockID) ? node.attrs.blockID : null
    list.push({ node, pos, group, id, aliases: id ? mergedIDs(node.attrs.mergedIDs) : [] })
    return false
  })
  return legacyBlockIDs(list, seed)
}

export function editorBlocks(editor, seed) {
  return blocks(editor.state.doc, seed).map(({ pos, id, aliases }) => ({
    element: editor.view.nodeDOM(pos), id, aliases,
  }))
}

function assign(tr, { node, pos }, id, aliases = []) {
  const merged = [...new Set(aliases)].filter(alias => alias !== id).slice(-8).join(' ') || null
  if (node.attrs.blockID !== id || node.attrs.mergedIDs !== merged) {
    tr.setNodeMarkup(pos, null, { ...node.attrs, blockID: id, mergedIDs: merged })
  }
}

// Only local document edits may write IDs into the collaborative state.
// Mapped starts identify the first half of a split and the survivor of a
// join. Completely deleted blocks must never retarget their neighbours.
export function editBlockIDs(transactions, before, after, seed) {
  const mapping = new Mapping()
  for (const transaction of transactions) mapping.appendMapping(transaction.mapping)
  const paste = transactions.some(tr => tr.getMeta('paste'))
  const previous = blocks(before.doc, seed)
  const mapped = new Map()
  const moved = new Map()
  const retained = new Set()
  for (const block of previous) {
    if (!block.id) continue
    const result = mapping.mapResult(block.pos + 1, -1)
    if (result.deletedAcross) {
      if (!paste) moved.set(block.node, block)
      continue
    }
    const point = after.doc.resolve(result.pos)
    if (!types.includes(point.parent.type.name)) continue
    const pos = point.before()
    const first = mapped.get(pos)
    if (!first) mapped.set(pos, block)
    else first.aliases.push(block.id, ...block.aliases)
    retained.add(block.id)
  }
  const tr = after.tr
  for (const block of blocks(after.doc)) {
    const original = mapped.get(block.pos) || moved.get(block.node)
    if (original && (mapped.has(block.pos) || !retained.has(original.id))) {
      assign(tr, block, original.id, original.aliases)
      retained.add(original.id)
    } else assign(tr, block, newID())
  }
  return tr.docChanged ? tr : null
}

export const BlockIdentities = Extension.create({
  name: 'blockIdentities',
  addProseMirrorPlugins() {
    const editor = this.editor
    return [new Plugin({
      appendTransaction: (transactions, before, after) => {
        if (!editor.isEditable || transactions.some(tr => isChangeOrigin(tr.getMeta('appendedTransaction') || tr)) ||
            !transactions.some(tr => tr.docChanged) || before.doc.eq(after.doc)) return
        return editBlockIDs(transactions, before, after, this.options.seed())
      },
    })]
  },
})

// Markdown does not contain block identities. Compare content without
// them, then carry over only exact, unambiguous matches on source saves.
export function withoutBlockIDs(doc) {
  const tr = new Transform(doc)
  for (const block of blocks(doc)) {
    if (block.id || block.aliases.length) assign(tr, block, null)
  }
  return tr.doc
}

export function sourceBlockIDs(before, after, seed) {
  if (!after.type.schema.nodes.paragraph.spec.attrs?.blockID) return after
  const plain = withoutBlockIDs(before)
  const next = withoutBlockIDs(after)
  if (plain.eq(next)) return before
  const unique = new Map()
  const key = node => JSON.stringify(node.toJSON())
  for (const block of blocks(before, seed)) {
    const value = key(plain.nodeAt(block.pos))
    unique.set(value, unique.has(value) ? null : block)
  }
  const targets = blocks(next)
  const counts = new Map()
  for (const { node } of targets) {
    const value = key(node)
    counts.set(value, (counts.get(value) || 0) + 1)
  }
  const tr = new Transform(next)
  for (const block of targets) {
    const value = key(block.node)
    const old = counts.get(value) === 1 && unique.get(value)
    assign(tr, block, old?.id || newID(), old?.aliases)
  }
  return tr.doc
}
