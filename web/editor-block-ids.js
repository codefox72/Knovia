import { Extension } from '@tiptap/core'
import { isChangeOrigin } from '@tiptap/extension-collaboration'
import { Plugin } from '@tiptap/pm/state'
import { Fragment } from '@tiptap/pm/model'
import { Mapping, Step, StepResult } from '@tiptap/pm/transform'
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
    const group = blockGroup(node.type.name === 'heading', parent.type.name, node.content.size === 0)
    const id = isBlockID(node.attrs.blockID) ? node.attrs.blockID : null
    list.push({ node, pos, group, id, aliases: id ? mergedIDs(node.attrs.mergedIDs) : [] })
    return false
  })
  return legacyBlockIDs(list, seed)
}

export function editorBlocks(editor, seed) {
  return blocks(editor.state.doc, seed).map(({ node, pos, id, aliases }) => ({
    pos, id, aliases, heading: node.type.name === 'heading',
    get element() { return editor.view.nodeDOM(pos) },
  }))
}

// A block identity changes attributes only. One step with an empty position
// map keeps selections, comment decorations and all text offsets intact.
// Rebuild just the changed ancestors, even for a whole legacy document.
function withIDs(doc, changes) {
  if (!changes.size) return doc
  function update(node, pos) {
    const attrs = changes.get(pos)
    if (attrs && types.includes(node.type.name)) return node.type.create({ ...node.attrs, ...attrs }, node.content, node.marks)
    if (node.isLeaf || node.isTextblock) return node
    let different = false
    const children = []
    node.forEach((child, offset) => {
      const next = update(child, pos + 1 + offset)
      different ||= child !== next
      children.push(next)
    })
    return different ? node.copy(Fragment.fromArray(children)) : node
  }
  return update(doc, -1)
}

class BlockIDStep extends Step {
  constructor(changes) {
    super()
    this.changes = changes
  }
  apply(doc) { return StepResult.ok(withIDs(doc, this.changes)) }
  invert(doc) {
    const previous = new Map()
    doc.descendants((node, pos) => {
      if (this.changes.has(pos)) previous.set(pos, { blockID: node.attrs.blockID, mergedIDs: node.attrs.mergedIDs })
      return !node.isTextblock
    })
    return new BlockIDStep(previous)
  }
  map(mapping) {
    const next = new Map()
    for (const [pos, attrs] of this.changes) {
      const point = mapping.mapResult(pos, 1)
      if (!point.deleted) next.set(point.pos, attrs)
    }
    return next.size ? new BlockIDStep(next) : null
  }
  toJSON() { return { stepType: 'knoviaBlockIDs', changes: [...this.changes] } }
  static fromJSON(_schema, json) { return new BlockIDStep(new Map(json.changes)) }
}
Step.jsonID('knoviaBlockIDs', BlockIDStep)

function assign(changes, { node, pos }, id, aliases = []) {
  const merged = aliases.length ? [...new Set(aliases)].filter(alias => alias !== id).slice(-8).join(' ') || null : null
  if (node.attrs.blockID !== id || node.attrs.mergedIDs !== merged) {
    changes.set(pos, { blockID: id, mergedIDs: merged })
  }
}

// Positions increase with document order. Resolving each one through
// doc.resolve() would repeatedly scan all preceding siblings.
function containingBlock(list, position) {
  let low = 0, high = list.length
  while (low < high) {
    const mid = (low + high) >>> 1
    if (list[mid].pos < position) low = mid + 1
    else high = mid
  }
  const found = list[low - 1]
  if (found && position < found.pos + found.node.nodeSize) return found
}

export function editBlockIDs(transactions, before, after, seed) {
  const mapping = new Mapping()
  for (const transaction of transactions) mapping.appendMapping(transaction.mapping)
  const drop = transactions.some(tr => tr.getMeta('uiEvent') === 'drop')
  const paste = transactions.some(tr => tr.getMeta('paste'))
  const previous = blocks(before.doc, seed)
  const next = blocks(after.doc)
  const mapped = new Map()
  const moved = new Map()
  const transferred = new Map()
  const retained = new Set()
  const key = node => JSON.stringify([node.type.name, node.content.toJSON()])
  for (const block of previous) {
    if (!block.id) continue
    // At an open-slice insertion, follow the original text on the right.
    // For an ordinary split it is the first half that keeps the link.
    const result = mapping.mapResult(block.pos + 1, paste || drop ? 1 : -1)
    if (result.deletedAcross || ((paste || drop) && result.deletedAfter &&
        mapping.mapResult(block.pos + 1 + block.node.content.size, -1).deletedBefore)) {
      if (!paste) moved.set(block.node, block)
      if (drop) {
        const signature = key(block.node)
        transferred.set(signature, transferred.has(signature) ? null : block)
      }
      continue
    }
    const target = containingBlock(next, result.pos)
    if (!target) continue
    const first = mapped.get(target.pos)
    if (!first) mapped.set(target.pos, block)
    else first.aliases.push(block.id, ...block.aliases)
    retained.add(block.id)
  }
  const changes = new Map()
  for (const block of next) {
    const original = mapped.get(block.pos) || moved.get(block.node) || (drop && transferred.get(key(block.node)))
    if (original && (mapped.has(block.pos) || !retained.has(original.id))) {
      assign(changes, block, original.id, original.aliases)
      retained.add(original.id)
    } else assign(changes, block, newID())
  }
  return changes.size ? after.tr.step(new BlockIDStep(changes)) : null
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
  const changes = new Map()
  for (const block of blocks(doc)) {
    if (block.id || block.aliases.length) assign(changes, block, null)
  }
  return withIDs(doc, changes)
}

export function sourceBlockIDs(before, after, seed) {
  if (!after.type.schema.nodes.paragraph.spec.attrs?.blockID) return after
  const plain = withoutBlockIDs(before)
  const next = withoutBlockIDs(after)
  if (plain.eq(next)) return before
  const unique = new Map()
  const key = node => JSON.stringify(node.toJSON())
  const originals = blocks(before, seed)
  for (const [index, entry] of blocks(plain).entries()) {
    const block = originals[index]
    const value = key(entry.node)
    unique.set(value, unique.has(value) ? null : block)
  }
  const targets = blocks(next)
  const counts = new Map()
  for (const { node } of targets) {
    const value = key(node)
    counts.set(value, (counts.get(value) || 0) + 1)
  }
  const changes = new Map()
  for (const block of targets) {
    const value = key(block.node)
    const old = counts.get(value) === 1 && unique.get(value)
    assign(changes, block, old?.id || newID(), old?.aliases)
  }
  return withIDs(next, changes)
}
