import { api, appPath, workspaceScope, button, dialog, element as e, field, input, pageTitle } from './dom.js'
import { can } from './space-access.js'
import { t } from './i18n.js'
import { batchActions } from './batch-actions.js'

// Work from the live authorized tree, including collapsed rows. Never infer
// permissions from writability or display a hidden ancestor in the picker.
function treeRows(pages, manager) {
  const children = new Map()
  for (const page of pages) {
    if (!children.has(page.parent)) children.set(page.parent, [])
    children.get(page.parent).push(page)
  }
  const rows = []
  const stack = [...(children.get(0) || [])].reverse().map(page => ({ page, depth: 0 }))
  while (stack.length) {
    const { page, depth } = stack.pop()
    const properties = can(page, 'properties')
    const move = can(page, 'move') && (manager || page.canMove)
    const create = !page.archivedAt && !page.restricted && can(page, 'create')
    const eligible = !page.archivedAt && can(page, 'read') && (properties || move)
    // A destination can be writable even if it belongs to someone else.
    // Recheck it on focus without including it among selectable sources.
    if (eligible || create) rows.push({ id: page.id, title: page.title, depth, properties, move, create, eligible })
    const nested = children.get(page.id) || []
    for (let i = nested.length - 1; i >= 0; i--) stack.push({ page: nested[i], depth: eligible ? depth + 1 : depth })
  }
  return rows
}

export function showTreeBatch(space, userId, initial, reload) {
  const events = new AbortController()
  const { signal } = events
  const selected = new Set([initial])
  let pages = [], matches = [], offset = 0, dirty = false, checking = false
  const limit = 50
  const search = input('filter', { type: 'search', oninput: () => {
    selected.clear()
    filter(0)
  } })
  const status = e('p', { role: 'status' })
  const rows = e('ul')
  const previous = button(t('上一页'), () => render(offset - limit))
  const next = button(t('下一页'), () => render(offset + limit))
  function select(rows) {
    selected.clear()
    for (const page of rows) selected.add(page.id)
    render(offset)
  }
  const scope = e('div', { class: 'handover-tools' },
    button(t('全选本页'), () => select(matches.slice(offset, offset + limit))),
    button(t('选择全部匹配项'), () => select(matches)), button(t('清除选择'), () => select([])))
  const listing = e('div', {}, field(t('搜索页面标题'), search), status, scope, rows, previous, next)
  function changed(action, items) {
    dirty = true
    if (action === 'archive') {
      // A focus check during the next batch must compare against the tree
      // after our own successful write, including expanded descendants.
      const archived = new Set(items.map(item => item.id))
      pages = pages.filter(page => !archived.has(page.id))
    }
  }
  const actions = batchActions({ space, userId, selected, listing, signal, refresh: load, changed })
  rows.before(actions.toolbar)
  const modal = dialog(t('批量操作'), [e('strong', {}, space.name), actions.receipts, listing, actions.panel])
  modal.classList.add('maintenance')

  function updateActions() {
    const checked = pages.filter(page => page.eligible && (!selected.size || selected.has(page.id)))
    const mayTag = selected.size ? checked.every(page => page.properties) : checked.some(page => page.properties)
    const mayMove = selected.size ? checked.every(page => page.move) : checked.some(page => page.move)
    actions.update({ mayTag, mayMove })
  }
  function render(start) {
    offset = Math.max(0, start)
    previous.hidden = offset === 0
    next.hidden = offset + limit >= matches.length
    status.textContent = matches.length ? t`页面数 ${matches.length}` : t('没有符合条件的页面')
    updateActions()
    rows.replaceChildren(...matches.slice(offset, offset + limit).map(item => {
      const title = pageTitle(item.title) + ' #' + item.id
      const box = input('page', { type: 'checkbox', value: item.id, checked: selected.has(item.id), onchange: () => {
        if (box.checked) selected.add(item.id)
        else selected.delete(item.id)
        updateActions()
      } })
      return e('li', {}, e('label', { class: 'batch-tree-row', style: 'padding-inline-start:' + Math.min(item.depth, 6) * 10 + 'px' }, box, title))
    }))
  }
  function filter(start) {
    const query = search.value.toLowerCase().trim()
    matches = pages.filter(p => p.eligible && (!query || pageTitle(p.title).toLowerCase().includes(query) || '#' + p.id === query))
    render(start)
  }
  async function read() {
    if (space.manageable) {
      const response = await fetch(appPath('/api/spaces/' + space.id + '/maintenance?userId=' + userId),
        { method: 'HEAD', headers: { 'X-Knovia-Workspace': workspaceScope }, cache: 'no-store', signal })
      if (!response.ok) throw new Error()
    }
    return treeRows(await api('/api/pages?space=' + space.id + '&trash=0&batch=1', { signal }), space.manageable)
  }
  async function load(message, conflict) {
    listing.inert = true
    rows.replaceChildren()
    status.textContent = t('正在检查页面…')
    try {
      pages = await read()
      if (signal.aborted) return
      const live = new Set(pages.filter(p => p.eligible).map(p => p.id))
      for (const id of selected) if (!live.has(id)) selected.delete(id)
      const index = pages.filter(p => p.eligible).findIndex(p => selected.has(p.id))
      filter(search.value || index < 0 ? 0 : Math.floor(index / limit) * limit)
      if (conflict) status.textContent = message + ' · ' + status.textContent
      listing.inert = false
      if (conflict || message) (actions.toolbar.querySelector('button:not([hidden]):enabled') || search).focus()
    } catch {
      if (!signal.aborted) modal.close()
    }
  }
  async function check() {
    if (!modal.open || document.hidden || checking || listing.inert) return
    checking = true
    const previous = pages
    try {
      const live = await read()
      if (pages !== previous || listing.inert || actions.panel.inert) return
      // Ignore new matches. A stale title or permission must leave the
      // preview, but still-authorized selected IDs can be kept on refresh.
      const byId = new Map(live.map(p => [p.id, p]))
      if (pages.some(p => {
        const current = byId.get(p.id)
        return !current || current.title !== p.title || current.properties !== p.properties ||
          current.move !== p.move || current.create !== p.create
      })) {
        actions.panel.replaceChildren()
        actions.panel.hidden = true
        listing.hidden = false
        await load(t('页面或目录已变更，请刷新后重试'), true)
      }
    } catch {
      if (!signal.aborted) modal.close()
    } finally {
      checking = false
    }
  }
  const timer = setInterval(check, 30000)
  document.addEventListener('visibilitychange', check, { signal })
  window.addEventListener('focus', check, { signal })
  modal.addEventListener('close', () => {
    clearInterval(timer)
    events.abort()
    if (dirty) reload()
  }, { once: true })
  return load()
}
