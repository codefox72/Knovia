import { t } from './i18n.js'
import { button, dialog, element, iconButton, input, notice, popoverMenu } from './dom.js'
import { blockGroup, isBlockID, legacyBlockIDs, mergedIDs } from './block-ids.js'
import './block-links.css'

const selector = 'p,h1,h2,h3,h4,h5,h6'
const changed = () => notice(t('原段落已变更'))

// The public rendering has already been projected through the share scope.
export function sharedBlocks(root, seed) {
  const list = [...root.querySelectorAll(selector)].filter(node => !node.closest('[data-kind]')).map(element => {
    const parent = element.parentElement === root ? 'doc' : element.parentElement.closest('li,blockquote,details,td,th')?.tagName
    const group = blockGroup(element.tagName !== 'P', parent, !element.hasChildNodes())
    const id = isBlockID(element.dataset.knoviaBlock) ? element.dataset.knoviaBlock : null
    return { element, group, id, aliases: id ? mergedIDs(element.dataset.knoviaMerged) : [] }
  })
  return legacyBlockIDs(list, seed)
}

export function resolveBlock(blocks, id) {
  if (!isBlockID(id)) return
  const found = blocks.filter(block => block.id === id || block.aliases.includes(id))
  if (found.length === 1) return found[0].element
}

function highlightSharedBlock(target) {
  target.classList.add('block-link-target')
  setTimeout(() => target.classList.remove('block-link-target'), 2400)
  return target
}

export function mountBlockLinks(root, path, blocks, highlight = highlightSharedBlock, feedback) {
  let selected
  let hovered
  const host = root.parentElement
  const trigger = iconButton('more', t('段落操作'), () => {
    const target = hovered
    const actions = [button(t('复制定位链接'), () => copy(target))]
    if (feedback) actions.push(button(t('反馈此段'), () => {
      const id = targetId(target)
      return id ? feedback(id) : changed()
    }))
    popoverMenu(trigger, t('段落操作'), actions)
  }, { class: 'icon-button block-link-trigger', 'aria-haspopup': 'menu', 'aria-expanded': 'false', hidden: true })
  host.append(trigger)

  function point(event) {
    const target = event.target.closest(selector)
    if (!target || !root.contains(target) || target.closest('[data-kind]')) return
    if (event.type === 'pointerdown') selected = target
    if (hovered === target && !trigger.hidden) return
    hovered = target
    trigger.hidden = false
    align()
  }
  function align() {
    if (trigger.hidden) return
    if (!root.contains(hovered)) { trigger.hidden = true; return }
    const bounds = host.getBoundingClientRect()
    const cell = hovered.closest('td, th')
    let offset = 0
    let clipped = false
    if (cell) {
      const left = cell.getBoundingClientRect().left
      const start = left + parseFloat(getComputedStyle(cell).paddingLeft)
      offset = start - bounds.left
      // The trigger lives outside the table's horizontal scroll container.
      const frame = cell.closest('.tableWrapper')?.getBoundingClientRect()
      if (frame) clipped = left < frame.left || start > frame.right
    }
    trigger.toggleAttribute('data-clipped', clipped)
    trigger.style.setProperty('--block-offset', offset + 'px')
    trigger.style.top = hovered.getBoundingClientRect().top - bounds.top + 'px'
  }
  new ResizeObserver(align).observe(host)
  root.addEventListener('scroll', align, true)
  root.addEventListener('pointerover', point)
  root.addEventListener('pointerdown', point)
  host.addEventListener('pointerleave', () => {
    if (trigger.getAttribute('aria-expanded') !== 'true') trigger.hidden = true
  })

  function targetId(target) {
    if (!root.isConnected) return
    const list = blocks()
    const id = list.find(block => block.element === target)?.id
    if (id && resolveBlock(list, id) === target) return id
  }

  async function copy(target) {
    const id = targetId(target)
    if (!id) return changed()
    const url = new URL(path, location.origin)
    url.searchParams.set('block', id)
    try {
      await navigator.clipboard.writeText(url.href)
      trigger.dataset.copied = ''
      setTimeout(() => delete trigger.dataset.copied, 1500)
    } catch {
      const field = input('link', { readonly: true, value: url.href, 'aria-label': t('复制定位链接') })
      dialog(t('复制定位链接'), field)
      field.select()
    }
  }

  function copySelected() {
    if (selected && root.contains(selected)) return copy(selected)
    const choices = blocks().filter(({ element }) => element?.textContent.trim())
    if (!choices.length) return notice(t('暂无可定位的段落'))
    const list = element('div', { class: 'block-link-picker' }, choices.map(({ element }, index) =>
      button((index + 1) + '. ' + element.textContent, () => { modal.close(); return copy(element) })))
    const modal = dialog(t('选择要定位的段落'), list)
  }

  function follow(params) {
    const ids = params.getAll('block')
    if (!ids.length) return
    // Wait for the sticky toolbar measurement and history scroll restoration.
    requestAnimationFrame(() => requestAnimationFrame(() => {
      if (!root.isConnected || !root.getClientRects().length) return
      const target = ids.length === 1 && resolveBlock(blocks(), ids[0])
      if (!target) return changed()
      for (let parent = target.parentElement; parent && parent !== root; parent = parent.parentElement) {
        if (parent.tagName === 'DETAILS') parent.open = true
      }
      highlight(target).scrollIntoView({ block: 'start' })
    }))
  }

  return { follow, copySelected }
}
