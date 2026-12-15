import { t } from './i18n.js'
import { Node as TiptapNode } from '@tiptap/core'
import { Selection } from '@tiptap/pm/state'
import { absolutePositionToRelativePosition, relativePositionToAbsolutePosition, ySyncPluginKey } from '@tiptap/y-tiptap'
import { api, appPath, button, dialog, element, field, input } from './dom.js'
import './page-links.css'

// Resolve all references in a rendering pass together. Each editor has its own
// subscriptions so switching documents or accounts cannot reuse another reader's titles.
const directories = new WeakMap()
function observeTitle(editor, id, render) {
  let directory = directories.get(editor)
  if (!directory) {
    const subscriptions = new Map()
    const pending = new Set()
    let scheduled = false
    let generation = 0
    async function resolve() {
      scheduled = false
      const ids = [...pending]
      pending.clear()
      const current = generation
      for (let offset = 0; offset < ids.length && !editor.isDestroyed; offset += 256) {
        const batch = ids.slice(offset, offset + 256)
        const titles = await api('/api/page-link-titles', { method: 'POST', body: batch.map(Number) }).catch(() => ({}))
        if (editor.isDestroyed || generation !== current) return
        for (const key of batch) {
          for (const callback of subscriptions.get(key) ?? []) callback(titles[key] || '')
        }
      }
    }
    function enqueue(key) {
      pending.add(key)
      if (scheduled) return
      scheduled = true
      queueMicrotask(resolve)
    }
    const refresh = () => {
      if (document.hidden) return
      generation++
      for (const key of subscriptions.keys()) enqueue(key)
    }
    window.addEventListener('focus', refresh)
    const interval = setInterval(refresh, 15000)
    editor.on('destroy', () => {
      clearInterval(interval)
      window.removeEventListener('focus', refresh)
      subscriptions.clear()
    })
    directory = { subscriptions, enqueue }
    directories.set(editor, directory)
  }
  const { subscriptions, enqueue } = directory
  const callbacks = subscriptions.get(id) ?? new Set()
  subscriptions.set(id, callbacks)
  callbacks.add(render)
  enqueue(id)
  return () => {
    callbacks.delete(render)
    if (!callbacks.size) subscriptions.delete(id)
  }
}

export function pageLinkView(editor, id, href, automatic, target) {
  const dom = element('a', { class: 'page-reference', target, rel: target ? 'noopener noreferrer' : null, contenteditable: automatic ? 'false' : null }, automatic ? t('页面不可访问') : null)
  const destroy = observeTitle(editor, String(id), title => {
    if (title) dom.setAttribute('href', href)
    else dom.removeAttribute('href')
    if (automatic && dom.textContent !== (title || t('页面不可访问'))) dom.textContent = title || t('页面不可访问')
  })
  return { dom, contentDOM: automatic ? undefined : dom, destroy,
    ignoreMutation: mutation => automatic || mutation.type === 'attributes' && mutation.target === dom }
}

export const PageReference = TiptapNode.create({
  name: 'pageReference', group: 'inline', inline: true, atom: true,
  addAttributes() { return { id: { parseHTML: node => node.dataset.pageRef, rendered: false } } },
  parseHTML() { return [{ tag: 'span[data-page-ref]', getAttrs: node => /^[1-9][0-9]*$/.test(node.dataset.pageRef) ? {} : false }] },
  renderHTML({ node }) { return ['span', { 'data-page-ref': node.attrs.id }] },
  addNodeView() {
    return ({ editor, node }) => pageLinkView(editor, node.attrs.id, appPath(`/?page=${node.attrs.id}`), true)
  },
})

const settings = new WeakMap()
export function configurePageLinks(editor, space) {
  const state = { space, visited: false }
  settings.set(editor, state)
  editor.on('focus', () => { state.visited = true })
}

// Resolve against the current Yjs document on confirmation. A concurrent edit can
// insert or remove text before the selection while the picker holds keyboard focus.
export function pageLinkBookmark(editor, range) {
  const { doc } = editor.state
  const { from, to } = range ?? (settings.get(editor)?.visited ? editor.state.selection : Selection.atEnd(doc))
  const binding = ySyncPluginKey.getState(editor.state)?.binding
  const quote = doc.textBetween(from, to, ' ')
  if (!binding) return { quote, resolve: () => ({ from, to }) }
  const relative = pos => absolutePositionToRelativePosition(pos, binding.type, binding.mapping)
  const start = relative(from)
  const end = relative(to)
  return { quote, resolve() {
    const absolute = pos => relativePositionToAbsolutePosition(binding.doc, binding.type, pos, binding.mapping)
    const from = absolute(start), to = absolute(end)
    return from == null || to == null ? null : { from, to }
  } }
}

export function pageLinkShortcut(editor, from, to, text) {
  if (!editor.isEditable || editor.view.composing || !text.endsWith('[') || from !== to) return false
  const $from = editor.state.doc.resolve(from)
  if (!$from.parent.inlineContent || $from.parent.type.spec.code || $from.marks().some(mark => mark.type.spec.code)) return false
  const preceding = $from.parent.textBetween(Math.max(0, $from.parentOffset - 1), $from.parentOffset, '', '\ufffc')
  if (!(preceding + text).endsWith('[[')) return false
  const end = from + text.length
  editor.view.dispatch(editor.state.tr.insertText(text, from, to))
  const bookmark = pageLinkBookmark(editor, { from: end - 2, to: end })
  bookmark.quote = ''
  queueMicrotask(() => insertPageLink(editor, bookmark))
  return true
}

export function insertPageLink(editor, bookmark = pageLinkBookmark(editor)) {
  if (editor.isDestroyed || !editor.isEditable) return
  const space = settings.get(editor)?.space
  const query = input('page-title', { type: 'search', role: 'combobox', 'aria-label': t('搜索页面标题'), 'aria-autocomplete': 'list', 'aria-expanded': 'true', 'aria-controls': 'page-link-results', autocomplete: 'off' })
  const label = input('page-label', { value: bookmark.quote, placeholder: t('使用当前页面标题') })
  const results = element('div', { id: 'page-link-results', class: 'page-link-results', role: 'listbox', 'aria-label': t('可引用的页面') })
  const status = element('p', { class: 'muted', role: 'status' })
  const modal = dialog(t('插入页面链接'), [field(t('搜索页面标题'), query), results, status, field(t('显示文字（可选）'), label)])
  modal.classList.add('page-link-picker')
  let request, pages = [], active = 0
  function choose(page) {
    if (!page || !modal.open || editor.isDestroyed || !editor.isEditable) return
    const range = bookmark.resolve()
    modal.close()
    if (!range) return
    if (label.value && label.value === bookmark.quote) {
      editor.chain().focus().setTextSelection(range).setLink({ href: `/?page=${page.id}` }).setTextSelection(range.to).run()
      return
    }
    const content = label.value ? { type: 'text', text: label.value, marks: [{ type: 'link', attrs: { href: `/?page=${page.id}` } }] }
      : { type: 'pageReference', attrs: { id: String(page.id) } }
    editor.chain().focus().insertContentAt(range, content).run()
  }
  function select(index) {
    active = Math.max(0, Math.min(index, pages.length - 1))
    for (const [i, option] of [...results.children].entries()) option.setAttribute('aria-selected', String(i === active))
    const option = results.children[active]
    if (option) { query.setAttribute('aria-activedescendant', option.id); option.scrollIntoView({ block: 'nearest' }) }
    else query.removeAttribute('aria-activedescendant')
  }
  async function search() {
    request?.abort()
    const current = request = new AbortController()
    results.replaceChildren()
    pages = []
    status.textContent = t('正在搜索…')
    try {
      const params = new URLSearchParams({ space, titleOnly: '1', kind: 'page', q: query.value })
      const matches = await api(`/api/search?${params}`, { signal: current.signal })
      if (current.signal.aborted) return
      pages = matches
      results.replaceChildren(...pages.map((page, index) => button([
        element('span', {}, page.title), element('small', {}, (page.path || []).join(' / ')),
      ], () => choose(page), { id: `page-link-option-${index}`, role: 'option', tabindex: -1 })))
      status.textContent = pages.length ? '' : t('没有匹配的页面')
      select(0)
    } catch (error) { if (!current.signal.aborted) status.textContent = error.message }
  }
  query.addEventListener('input', search)
  modal.addEventListener('keydown', event => {
    if (event.isComposing || event.keyCode === 229 || (event.target !== query && event.target !== label)) return
    if (event.key === 'Enter') { event.preventDefault(); choose(pages[active]) }
    else if (event.target === query && ['ArrowUp', 'ArrowDown'].includes(event.key)) {
      event.preventDefault()
      select(active + (event.key === 'ArrowUp' ? -1 : 1))
    }
  })
  const close = () => modal.close()
  editor.on('destroy', close)
  modal.addEventListener('close', () => { request?.abort(); editor.off('destroy', close) }, { once: true })
  query.focus()
  void search()
}
