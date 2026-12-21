import { yUndoPluginKey } from '@tiptap/y-tiptap'
import { t } from './i18n.js'
import { attachmentDownloadURL } from './attachments.js'
import { button, element as e, iconButton, input } from './dom.js'
import './find-in-page.css'

// All offsets here are UTF-16 offsets, like ProseMirror and browser Ranges.
// A match spanning different marks is counted separately and never rewritten.
function scan(model, term, sensitive) {
  const hits = []
  let skipped = 0
  if (!term) return { hits, skipped }
  const pattern = new RegExp(term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), sensitive ? 'gu' : 'giu')
  function collect(text, start, spans) {
    let index = 0
    for (const match of text.matchAll(pattern)) {
      const end = match.index + match[0].length
      while (spans && spans[index].end <= match.index) index++
      if (spans && end > spans[index].end) { skipped++; continue }
      hits.push({ from: start + match.index, to: start + end, marks: spans?.[index].marks,
        before: text.slice(Math.max(0, match.index - 28), match.index), text: match[0], after: text.slice(end, end + 28) })
    }
  }
  if (typeof model === 'string') collect(model, 0)
  else model.descendants((block, pos) => {
    if (!block.isTextblock) return
    if (block.type.spec.code) return false
    let text = '', start
    let spans = []
    function flush() {
      if (text) collect(text, start, spans)
      text = ''
      spans = []
    }
    block.forEach((node, offset) => {
      if (!node.isText || node.marks.some(mark => mark.type.name === 'code' ||
          (mark.type.name === 'link' && attachmentDownloadURL(mark.attrs.href)))) {
        flush()
        return
      }
      if (!text) start = pos + 1 + offset
      text += node.text
      spans.push({ end: text.length, marks: node.marks })
    })
    flush()
    return false
  })
  return { hits, skipped }
}

function replaceRich(editor, hits, replacement) {
  const { state, view } = editor
  const transaction = state.tr
  // Descending ranges keep every earlier position valid in a single Yjs edit.
  for (let i = hits.length - 1; i >= 0; i--) {
    const { from, to, marks } = hits[i]
    if (replacement) transaction.replaceWith(from, to, state.schema.text(replacement, marks))
    else transaction.delete(from, to)
  }
  const undo = yUndoPluginKey.getState(state)?.undoManager
  undo?.stopCapturing()
  view.dispatch(transaction)
  undo?.stopCapturing()
}

let dismiss
const highlightName = 'knovia-find-current'

export function findInPage(controller, source) {
  const editor = controller?.editor
  if (!editor || editor.isDestroyed) return
  dismiss?.()
  document.dispatchEvent(new Event('knovia:find-in-page'))
  const buffer = source && !source.panel.hidden ? source.buffer : null
  const target = buffer?.element ?? editor.view.dom
  if (!target.isConnected) return
  const getModel = () => buffer ? buffer.read() : editor.state.doc
  const writable = () => buffer ? buffer.writable() : editor.isEditable && controller.sourceState()?.writable
  const query = input('find', { 'aria-label': t('查找内容'), placeholder: t('查找内容'), autocomplete: 'off', maxlength: 512 })
  const replacement = input('replacement', { 'aria-label': t('替换为'), placeholder: t('替换为'), autocomplete: 'off' })
  const sensitive = input('sensitive', { type: 'checkbox' })
  const count = e('span', { role: 'status' })
  const info = e('small')
  const preview = e('div', { class: 'find-preview' })
  const previous = button('↑', () => move(-1), { 'aria-label': t('上一个匹配项') })
  const next = button('↓', () => move(1), { 'aria-label': t('下一个匹配项') })
  const single = button(t('替换当前'), () => apply(false))
  const batch = button(t('预览替换'), () => {
    if (confirming) apply(true)
    else {
      confirming = true
      draw()
    }
  }, { class: 'primary' })
  const actions = e('div', { class: 'find-row' }, replacement, single, batch)
  const panel = e('section', { class: 'find-panel', role: 'search', 'aria-label': t('页内查找') },
    e('div', { class: 'find-row' }, query, count, previous, next, iconButton('close', t('关闭'), close)),
    e('div', { class: 'find-row' }, e('label', {}, sensitive, t('区分大小写')), info), actions, preview)
  const host = target.closest('dialog') || document.body
  host.append(panel)
  let model, hits, skipped, current = 0, confirming = false, updating = false
  const events = new AbortController()
  const { signal } = events

  function close() {
    if (signal.aborted) return
    events.abort()
    observer.disconnect()
    editor.off('update', changed)
    editor.off('destroy', close)
    CSS.highlights?.delete(highlightName)
    panel.remove()
    dismiss = null
  }
  dismiss = close

  function reveal(hit) {
    CSS.highlights?.delete(highlightName)
    if (!hit) return
    const range = document.createRange()
    if (buffer) {
      if (!buffer.locate(range, hit.from, hit.to)) return
    } else {
      const start = editor.view.domAtPos(hit.from)
      const end = editor.view.domAtPos(hit.to)
      range.setStart(start.node, start.offset)
      range.setEnd(end.node, end.offset)
    }
    if (CSS.highlights && globalThis.Highlight) CSS.highlights.set(highlightName, new Highlight(range))
    for (let node = range.startContainer.parentElement; node && node !== target; node = node.parentElement) {
      if (node.matches('details')) node.open = true
    }
    const rect = range.getBoundingClientRect()
    const table = range.startContainer.parentElement.closest('.tableWrapper')
    if (table && table.scrollWidth > table.clientWidth) {
      const box = table.getBoundingClientRect()
      if (rect.left < box.left || rect.right > box.right) table.scrollLeft += rect.left - box.left - 16
    }
    const container = target.closest('.review-canvas')
    if (container) {
      const bounds = container.getBoundingClientRect()
      container.scrollBy(0, rect.top - bounds.top - bounds.height / 2)
    } else {
      const top = panel.getBoundingClientRect().bottom
      if (rect.top < top || rect.bottom > innerHeight) window.scrollBy(0, rect.top - (top + innerHeight) / 2)
    }
  }

  function draw() {
    actions.hidden = buffer ? !target.isContentEditable : !writable()
    if (actions.hidden) confirming = false
    count.textContent = hits.length ? `${current + 1} / ${hits.length}` : '0 / 0'
    info.textContent = skipped ? t`跳过 ${skipped} 处跨格式匹配` : ''
    previous.disabled = next.disabled = !hits.length
    single.disabled = batch.disabled = !hits.length || !writable()
    batch.textContent = confirming ? t('全部替换') : t('预览替换')
    preview.replaceChildren()
    if (confirming) {
      preview.append(e('strong', {}, t`将替换 ${hits.length} 处`))
      for (const hit of hits.slice(0, 10)) {
        preview.append(e('p', {}, hit.before, e('del', {}, hit.text), e('ins', {}, replacement.value), hit.after))
      }
    }
    reveal(hits[current])
  }

  function refresh(resumeFrom = 0) {
    confirming = false
    model = getModel()
    const result = scan(model, query.value, sensitive.checked)
    hits = result.hits
    skipped = result.skipped
    current = Math.max(0, hits.findIndex(hit => hit.from >= resumeFrom))
    draw()
  }

  function move(delta) {
    if (!hits.length) return
    current = (current + delta + hits.length) % hits.length
    draw()
  }

  function apply(all) {
    if (editor.isDestroyed || !target.isConnected) return close()
    if (!writable() || !hits.length || model !== getModel() || editor.view.composing) return refresh()
    const selected = all ? hits : [hits[current]]
    const value = replacement.value
    updating = true
    try {
      if (buffer) {
        let offset = 0
        const parts = []
        for (const hit of selected) {
          parts.push(model.slice(offset, hit.from), value)
          offset = hit.to
        }
        buffer.replace(parts.join('') + model.slice(offset))
      } else replaceRich(editor, selected, value)
    } finally { updating = false }
    refresh(all ? 0 : selected[0].from + value.length)
    replacement.focus({ preventScroll: true })
  }

  function changed() {
    if (!updating) refresh()
  }
  const observer = new MutationObserver(() => {
    if (!target.isConnected || target.closest('[hidden]')) close()
    else if (model === getModel()) draw()
    else refresh()
  })
  observer.observe(target, { attributes: true, attributeFilter: ['contenteditable', 'hidden', 'data-saving'] })
  if (source) observer.observe(source.panel, { attributes: true, attributeFilter: ['hidden'] })
  if (buffer) target.addEventListener('input', changed, { signal })
  else editor.on('update', changed)
  editor.on('destroy', close)
  query.addEventListener('input', changed, { signal })
  sensitive.addEventListener('change', changed, { signal })
  replacement.addEventListener('input', () => { confirming = false; draw() }, { signal })
  panel.addEventListener('keydown', event => {
    if (event.key !== 'Enter' || event.isComposing || event.target.tagName !== 'INPUT') return
    event.preventDefault()
    move(event.shiftKey ? -1 : 1)
  }, { signal })
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !event.isComposing && !event.defaultPrevented) {
      event.preventDefault()
      close()
      if (target.isConnected) target.focus({ preventScroll: true })
    }
  }, { signal })
  refresh()
  query.focus({ preventScroll: true })
}
