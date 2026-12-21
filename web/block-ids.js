export const isBlockID = id => typeof id === 'string' && /^kb-[0-9a-f]{32}$/.test(id)
export const mergedIDs = value => typeof value === 'string' ? value.split(' ', 8).filter(isBlockID) : []

// Older HTML can omit the paragraphs synthesized inside list items, tables
// and quotes by the editor. Keep their sequences separate. Include the size
// of each group so disagreement between projections results in a missing
// target, never a jump to the same ordinal in a different sequence.
export function blockGroup(heading, parent, empty = false) {
  // The editor may synthesize an empty trailing paragraph after a heading.
  if (!heading && parent === 'doc' && empty) return 12
  const group = {
    doc: 0, blockquote: 1, details: 2, listItem: 3, taskItem: 3, tableCell: 4, tableHeader: 4,
    BLOCKQUOTE: 1, DETAILS: 2, LI: 3, TD: 4, TH: 4,
  }[parent] ?? 5
  return group * 2 + Number(heading)
}

export function legacyBlockIDs(blocks, seed) {
  if (!/^[0-9a-f]{24}$/.test(seed)) return blocks
  const sizes = new Map()
  for (const { group } of blocks) sizes.set(group, (sizes.get(group) || 0) + 1)
  const indexes = new Map()
  for (const block of blocks) {
    const { group } = block
    const index = indexes.get(group) || 0
    indexes.set(group, index + 1)
    if (block.id) continue
    const size = sizes.get(group).toString(16).padStart(7, '0')
    block.id = 'kb-' + seed.slice(0, 16) + group.toString(16) + size + index.toString(16).padStart(8, '0')
  }
  return blocks
}
