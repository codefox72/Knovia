import { resolveBlock } from './block-links.js'

function toolbarBottom() {
  return document.querySelector('.page-tools')?.getBoundingClientRect().bottom || 0
}

// Identify the first readable line without measuring every block in a long page.
export function readingPosition(controller) {
  if (!controller || controller.editor.isDestroyed || window.scrollY <= 0) return
  const root = controller.editor.view.dom
  const box = root.getBoundingClientRect()
  const top = toolbarBottom()
  let element
  for (const margin of [4, 18, 32]) {
    element = document.elementsFromPoint(box.left + box.width / 2, top + margin)
      .map(node => node.closest('p,h1,h2,h3,h4,h5,h6')).find(node => node && root.contains(node))
    if (element) break
  }
  if (!element) return
  const pos = controller.editor.view.posAtDOM(element, 0) - 1
  let heading
  for (const block of controller.blocks()) {
    if (!block.id) continue
    if (block.pos === pos) {
      const bounds = element.getBoundingClientRect()
      return { block: block.id, heading, inset: Math.round(top - bounds.top) }
    }
    if (block.heading) heading = block.id
  }
}

export function resumeReadingPosition(controller, record) {
  if (!record.block) {
    const range = Math.max(0, document.documentElement.scrollHeight - window.innerHeight)
    window.scrollTo(0, range * (record.offset || 0))
    return
  }
  const blocks = controller.blocks()
  const block = resolveBlock(blocks, record.block)
  const target = block || resolveBlock(blocks, record.heading)
  if (!target) return window.scrollTo(0, 0)
  for (let parent = target.parentElement; parent; parent = parent.parentElement) {
    if (parent.matches('details')) parent.open = true
  }
  const bounds = target.getBoundingClientRect()
  const inset = block ? Math.min(record.inset, Math.max(0, bounds.height - 8)) : -8
  window.scrollBy(0, bounds.top - toolbarBottom() + inset)
}
