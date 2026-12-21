import { t } from './i18n.js'
import { button, element as e, iconButton } from './dom.js'
import { icon } from './icons.js'
import { closeDrawerPane } from './page-drawer.js'
import { attachmentID } from './attachments.js'

// A file's display name can be edited independently of the original name.
function matchAttachment(root, id) {
  const ranges = []
  for (const node of root.querySelectorAll('.attachment-reference > a:not(.attachment-download), .document-image > img')) {
    if (attachmentID(node.getAttribute('href') || node.getAttribute('src')) !== id) continue
    const range = new Range()
    if (node.matches('img')) range.selectNode(node)
    else range.selectNodeContents(node)
    ranges.push(range)
  }
  return { text: ranges.map(range => range.toString()).join('\n'), ranges }
}

// Index rendered text, preserving offsets in the original text nodes. Block
// boundaries and hard breaks act like spaces in a quoted search phrase.
function matchBody(root, pattern) {
  let text = ''
  const spans = []
  function visit(node) {
    if (node.nodeType === Node.TEXT_NODE) {
      spans.push({ node, start: text.length })
      text += node.data
      return
    }
    if (!(node instanceof Element) || node.matches(
      '[hidden], [aria-hidden=true], button, input, textarea, header, .ProseMirror-widget, .attachment-download, .image-download, .website-preview-holder'
    )) return
    const block = node.matches('br, p, h1, h2, h3, h4, h5, h6, pre, summary, li, td, th, hr, .document-block')
    if (block) text += '\n'
    for (const child of node.childNodes) visit(child)
    if (block) text += '\n'
  }
  visit(root)

  const ranges = []
  let cursor = 0
  function point(offset) {
    while (cursor + 1 < spans.length && spans[cursor + 1].start <= offset) cursor++
    return spans[cursor]
  }
  for (const match of text.matchAll(new RegExp(pattern, 'giu'))) {
    const start = match.index
    const end = start + match[0].length
    const first = point(start)
    const last = point(end - 1)
    const range = new Range()
    range.setStart(first.node, start - first.start)
    range.setEnd(last.node, end - last.start)
    ranges.push(range)
  }
  return { text, ranges }
}

function reveal(range, tools) {
  for (const node of [range.startContainer, range.endContainer]) {
    // The details node view ignores changes to the local open state.
    for (let parent = node.parentElement; parent; parent = parent.parentElement) {
      if (parent.matches('details')) parent.open = true
    }
  }
  const rect = range.getClientRects()[0]
  if (!rect) return
  const scroller = range.startContainer.parentElement.closest('pre, .tableWrapper')
  if (scroller && scroller.scrollWidth > scroller.clientWidth) {
    const box = scroller.getBoundingClientRect()
    if (rect.left < box.left || rect.right > box.right) scroller.scrollLeft += rect.left - box.left - 16
  }
  window.scrollBy(0, rect.top + rect.height / 2 - (innerHeight + tools.offsetHeight) / 2)
}

const openLocations = new WeakMap()

export function searchBeforeRestore(editor) {
  return openLocations.get(editor)
}

export function showSearchLocation(editor, target, revision, reopen) {
  openLocations.set(editor, (next, version) => showSearchLocation(next, target, version, reopen))
  const root = editor.view.dom
  const tools = root.closest('.workspace-page').querySelector('.page-tools')
  const query = e('span', { class: 'search-location-query', title: target.query }, target.query)
  const back = button([icon('back'), t('返回搜索结果')], () => {
    close()
    reopen()
  }, { class: 'has-icon', 'aria-haspopup': 'dialog' })
  const updated = e('span', { hidden: target.revision == null || target.revision === revision }, t('内容已更新'))
  const count = e('span')
  const status = e('span', { role: 'status' }, updated, count)
  const previous = iconButton('chevron', t('上一处'), () => move(-1))
  const next = iconButton('chevron', t('下一处'), () => move(1))
  const bar = e('section', { class: 'search-location', 'aria-label': t('搜索定位') },
    back, query, status, previous, next, iconButton('close', t('关闭搜索定位'), close))
  tools.append(bar)
  const highlights = typeof Highlight === 'function' ? CSS.highlights : null
  const locate = target.attachmentID || (target.source === 'body' && target.pattern)
  let body
  let model = editor.state.doc
  let index = 0
  let frame

  function move(step, scroll = true) {
    const { ranges } = body
    if (!ranges.length) return
    index = (index + step + ranges.length) % ranges.length
    count.textContent = t`第 ${index + 1} 处 / 共 ${ranges.length} 处`
    highlights?.set('search-current', new Highlight(ranges[index]))
    if (scroll) reveal(ranges[index], tools)
  }

  function refresh() {
    const current = target.attachmentID ? matchAttachment(root, target.attachmentID) : matchBody(root, target.pattern)
    // Late link labels and formatting widgets also replace DOM text. Only a
    // document change should interrupt reading or announce a new version.
    const changed = body && model !== editor.state.doc && current.text !== body.text
    model = editor.state.doc
    const scroll = !body || (changed && !editor.isFocused)
    if (changed) updated.hidden = false
    body = current
    if (highlights) {
      const results = new Highlight()
      for (const range of body.ranges) results.add(range)
      highlights.set('search-results', results)
      highlights.delete('search-current')
    }
    previous.disabled = next.disabled = body.ranges.length < 2
    if (!body.ranges.length) {
      count.textContent = target.attachmentID ? t('正文中未找到附件引用') : t('正文中未找到匹配内容')
      return
    }
    index = Math.min(index, body.ranges.length - 1)
    move(0, scroll)
  }

  // Comments, code formatting and remote edits can all replace text nodes
  // without changing the term. Remap on the next frame after DOM updates.
  const observer = new MutationObserver(() => {
    if (root.parentElement?.hidden) return close()
    if (!locate) return
    cancelAnimationFrame(frame)
    frame = requestAnimationFrame(refresh)
  })
  observer.observe(root.parentElement, { attributes: true, attributeFilter: ['hidden'] })
  if (locate) {
    // The automatic outline overlays the text only on narrow screens.
    const outline = root.closest('.workspace-main').querySelector('.outline-panel')
    if (outline && getComputedStyle(outline.closest('.side-panel')).position === 'fixed') closeDrawerPane(outline)
    refresh()
    observer.observe(root, { childList: true, subtree: true, characterData: true })
  } else {
    previous.remove()
    next.remove()
    count.textContent = target.source === 'pageAlias' ? t('页面别名命中') : target.source === 'title' ? t('标题命中') : ''
    window.scrollTo(0, 0)
  }
  back.focus({ preventScroll: true })

  function escape(event) {
    if (event.key !== 'Escape' || event.isComposing || event.defaultPrevented ||
      document.querySelector('dialog[open]:not(.side-panel), .insert-menu, .action-popover, .select-popup')) return
    event.preventDefault()
    close()
  }

  function close() {
    openLocations.delete(editor)
    observer.disconnect()
    cancelAnimationFrame(frame)
    editor.off('destroy', close)
    document.removeEventListener('keydown', escape)
    document.removeEventListener('knovia:find-in-page', close)
    highlights?.delete('search-current')
    highlights?.delete('search-results')
    bar.remove()
  }
  editor.on('destroy', close)
  document.addEventListener('keydown', escape)
  document.addEventListener('knovia:find-in-page', close)
}
