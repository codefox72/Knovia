import { element as e } from './dom.js'

// Only expanded rows participate in scrolling. Keep actual nodes for focus,
// open menus and a drag's source even if they leave the painted window.
export function directoryWindow(tree, children, expanded, current, render) {
  const height = 36
  const padding = 12
  const list = e('div', { role: 'list', style: 'position:relative;overflow-anchor:none' })
  tree.append(list)
  const mounted = new Map()
  let entries, positions, selected = current, dragging, edge
  function rebuild() {
    entries = []
    positions = new Map()
    const pending = [{ level: 0, pages: children.get(0) || [], index: 0 }]
    while (pending.length) {
      const group = pending.at(-1)
      if (group.index === group.pages.length) {
        if (group.owner) group.owner.last = entries.length - 1
        pending.pop()
        continue
      }
      const page = group.pages[group.index++]
      const entry = { page, level: group.level, index: entries.length }
      entries.push(entry)
      positions.set(page.id, entry)
      if (expanded.has(page.id) && children.has(page.id)) {
        pending.push({ level: group.level + 1, pages: children.get(page.id), index: 0, owner: entry })
      }
    }
    list.style.height = entries.length * height + 'px'
    paint()
  }

  function paint() {
    const top = tree.scrollTop
    const first = Math.max(0, Math.floor(top / height) - padding)
    const last = Math.min(entries.length, Math.ceil((top + tree.clientHeight) / height) + padding)
    const wanted = new Set(entries.slice(first, last))
    if (positions.has(selected)) wanted.add(positions.get(selected))
    if (positions.has(edge)) wanted.add(positions.get(edge))
    for (const [id, row] of mounted) {
      const entry = positions.get(id)
      if (entry && (row === dragging || row.contains(document.activeElement) || row.querySelector('.tree-actions[aria-expanded=true]'))) wanted.add(entry)
      if (!wanted.has(entry)) {
        row.remove()
        mounted.delete(id)
      }
    }
    // Keep DOM order equal to visual order for Tab and assistive technology.
    let before = list.firstElementChild
    for (const { page, level, index } of [...wanted].sort((a, b) => a.index - b.index)) {
      let row = mounted.get(page.id)
      if (!row) {
        row = render(page, level)
        Object.assign(row.style, { position: 'absolute', insetInline: '0', height: height + 'px' })
        row.setAttribute('role', 'listitem')
        list.insertBefore(row, before)
        mounted.set(page.id, row)
      }
      before = row.nextElementSibling
      row.style.top = index * height + 'px'
      row.setAttribute('aria-posinset', String(index + 1))
      row.setAttribute('aria-setsize', String(entries.length))
    }
  }
  function keydown(event) {
    if (!event.target.matches('.tree-link') || event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return
    const entry = positions.get(Number(event.target.dataset.page))
    if (!entry) return
    const next = { ArrowDown: entry.index + 1, ArrowUp: entry.index - 1, Home: 0, End: entries.length - 1 }[event.key]
    if (next == null) return
    event.preventDefault()
    if (!entries[next]) return
    if (next * height < tree.scrollTop) tree.scrollTop = next * height
    if ((next + 1) * height > tree.scrollTop + tree.clientHeight) tree.scrollTop = (next + 1) * height - tree.clientHeight
    paint()
    mounted.get(entries[next].page.id).querySelector('.tree-link').focus({ preventScroll: true })
  }

  tree.selectPage = id => { selected = id; paint() }
  tree.paintRows = paint
  tree.addEventListener('scroll', paint, { passive: true })
  tree.addEventListener('keydown', keydown)
  tree.addEventListener('dragstart', event => { dragging = event.target.closest('.tree-row') })
  tree.addEventListener('dragend', () => { dragging = edge = null; paint() })
  new ResizeObserver(paint).observe(tree)
  rebuild()
  return {
    rebuild,
    lastChild(id) {
      const last = positions.get(id)?.last
      if (last == null) return null
      edge = entries[last].page.id
      if (!mounted.has(edge)) paint()
      return mounted.get(edge)
    },
  }
}
