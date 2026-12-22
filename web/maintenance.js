import { api, appPath, workspaceScope, button, dialog, element as e, field, input, pageTitle } from './dom.js'
import { t, locale } from './i18n.js'
import { select } from './select.js'
import { linkCheck } from './link-check.js'
import { batchActions } from './batch-actions.js'
import './maintenance.css'

const reasons = {
  attention: t('待交接、已到期或待核对链接'), links: t('待核对链接'), all: t('所有维护原因'), handover: t('待交接'),
  owned: t('已启用复核'), expired: t('已到期'), soon: t('即将到期'), pending: t('待确认'),
  archived: t('已归档'), missing: t('未设负责人'), stale: t('180 天未更新'), empty: t('正文为空'),
}
const states = { ...reasons, valid: t('有效') }
const date = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' })

export function showMaintenance(space, userId, pages, openPage, feedback, reload, initialArchive) {
  const path = '/api/spaces/' + space.id + '/maintenance?userId=' + userId
  const reason = select('reason', Object.entries(reasons), { 'aria-label': t('维护原因') })
  if (initialArchive) reason.setChoices(Object.entries(reasons), 'archived')
  const directory = select('directory', [], { 'aria-label': t('所在目录') })
  const parents = new Set(pages.map(page => page.parent))
  const branches = pages.filter(page => !page.archivedAt && parents.has(page.id))
  const hint = input('hint', { type: 'search', placeholder: t('目录名称或 #编号'), 'aria-label': t('搜索目录') })
  const updateChoices = () => {
    const query = hint.value.trim().toLowerCase()
    const number = /^#([1-9]\d*)$/.exec(query)
    const matches = branches.filter(branch => number ? String(branch.id) === number[1] : pageTitle(branch.title).toLowerCase().includes(query)).slice(0, 50)
    directory.setChoices([['', t('全部')], ...matches.map(branch => [branch.id, pageTitle(branch.title) + ' #' + branch.id])])
  }
  hint.addEventListener('input', updateChoices)
  updateChoices()
  const owner = input('owner', { type: 'search' })
  const tag = input('tag', { type: 'search' })
  const before = input('before', { type: 'date' })
  const submit = e('button', { class: 'primary', type: 'submit' }, t('查询'))
  const filters = e('form', { onsubmit: event => {
    event.preventDefault()
    void load()
  } }, field(t('维护原因'), reason), field(t('文档负责人'), owner),
  field(t('所在目录'), directory), field(t('标签'), tag), field(t('更新早于'), before),
  branches.length > 50 ? field(t('搜索目录'), hint) : null, submit)
  const status = e('p', { role: 'status' })
  const rows = e('ul')
  const more = button(t('继续检查'), () => load(true), { hidden: true })
  const selected = new Set()
  const unowned = new Set()
  const events = new AbortController()
  const currentPage = button(t('全选本页'), () => {
    selected.clear()
    for (const id of results) selected.add(id)
    reflect()
  })
  const all = button(t('选择全部匹配项'), selectAll)
  const clear = button(t('清除选择'), () => { selected.clear(); reflect() })
  const selection = e('div', { class: 'handover-tools' }, currentPage, all, clear)
  const listing = e('div', { class: 'maintenance-listing' }, filters, e('small', {}, t('正式版的链接在后台分批核对。保存或升级后，列表可能稍有延迟。')), status, selection, rows, more)
  let dirty = false
  const actions = batchActions({
    space, userId, selected, listing, signal: events.signal, changed: () => { dirty = true },
    refresh(message, conflict, action) {
      const eligible = action === 'handover' ? item => !item.reasons.includes('missing') : () => true
      return load(false, conflict ? message : '', selected.size ? eligible : null)
    },
  })
  rows.before(actions.toolbar)
  const modal = dialog(t('维护中心'), [e('strong', {}, space.name), actions.receipts, listing, actions.panel])
  modal.classList.add('maintenance')
  const links = linkCheck(space, userId, modal, listing, events.signal, () => load())
  listing.prepend(e('div', { class: 'actions maintenance-tools' }, links.launch,
    button(t('内容反馈'), () => { modal.close(); return feedback() })))
  listing.after(links.panel)
  const results = new Set()
  let unavailable = 0
  let matches = 0
  let next = 0
  let pendingSelection = initialArchive ? { ids: new Set([initialArchive]) } : null
  let filtersAtSearch = parameters()
  let generation = 0
  const alive = () => modal.open && !events.signal.aborted
  function parameters() {
    const params = new URLSearchParams({ reason: reason.value })
    if (owner.value.trim()) params.set('owner', owner.value.trim())
    if (tag.value.trim()) params.set('tag', tag.value.trim())
    if (directory.value) params.set('directory', directory.value)
    if (before.value) params.set('before', Math.floor(new Date(before.value + 'T00:00:00').getTime() / 1000))
    return params.toString()
  }
  function updateSelection() {
    const busy = submit.disabled || filtersAtSearch !== parameters()
    const archived = reason.value === 'archived'
    selection.hidden = actions.toolbar.hidden = !next && !results.size && !selected.size
    all.disabled = busy
    currentPage.disabled = busy || !results.size
    clear.disabled = busy || !selected.size
    rows.inert = submit.disabled
    actions.update({ archived, busy, unowned: [...selected].some(id => unowned.has(id)) })
  }
  filters.addEventListener('input', updateSelection)
  filters.addEventListener('change', updateSelection)
  function reflect() {
    for (const box of rows.querySelectorAll('input[name=page]')) box.checked = selected.has(Number(box.value))
    updateSelection()
  }
  function selectPage(item) {
    if (item.reasons.includes('missing')) unowned.add(item.id)
    const box = input('page', { type: 'checkbox', value: item.id, 'aria-label': t`选择「${pageTitle(item.title)}」` + ' #' + item.id })
    box.checked = selected.has(item.id)
    box.addEventListener('change', () => {
      if (box.checked) selected.add(item.id)
      else selected.delete(item.id)
      updateSelection()
    })
    return e('label', { class: 'handover-check' }, box)
  }
  // Descending immutable page numbers exclude later creations. Keep only
  // matched IDs from each bounded scan. A failed scan never selects a prefix.
  async function selectAll() {
    clearTimeout(retry)
    const current = ++generation
    const params = filtersAtSearch
    const ids = new Set()
    const missing = new Set()
    const dataReason = reason.value
    let cursor = 0
    submit.disabled = more.disabled = true
    updateSelection()
    try {
      do {
        status.textContent = t`已找到 ${ids.size} 页，仍有页面待检查`
        const data = await api(path + '&' + params + (cursor ? '&cursor=' + cursor : ''), { signal: events.signal })
        if (!alive() || generation !== current) return
        if (params !== parameters()) return load()
        for (const item of data.items) {
          if (item.reasons.includes('unavailable') && (dataReason === 'empty' || item.reasons.length === 1)) continue
          ids.add(item.id)
          if (item.reasons.includes('missing')) missing.add(item.id)
        }
        cursor = data.next
      } while (cursor)
      selected.clear()
      for (const id of ids) {
        selected.add(id)
        if (missing.has(id)) unowned.add(id)
        else unowned.delete(id)
      }
      status.textContent = t`页面数 ${ids.size}`
    } catch (error) {
      if (!alive() || generation !== current) return
      if ([401, 403, 404].includes(error.status)) modal.close()
      else status.textContent = error.message
    } finally {
      if (generation === current) {
        submit.disabled = more.disabled = false
        reflect()
      }
    }
  }
  function render(item) {
    const action = item.reasons.includes('handover') || item.reasons.includes('missing')
      ? t('在页面详情设置负责人') : t('打开页面核对内容')
    const details = [item.owner, date.format(item.updated * 1000), action].filter(Boolean)
    return e('li', {}, e('div', { class: 'maintenance-page' }, selectPage(item), button(pageTitle(item.title), () => {
      dirty = false
      modal.close()
      return openPage(item.id)
    })), e('span', {}, item.reasons.map(key => key === 'unavailable' ? t('无法检查正文') : states[key]).join(' · ')), e('small', {}, details.join(' · ')),
    item.reasons.includes('links') ? button(t('查看链接问题'), () => links.open(item.id)) : null)
  }
  let retry
  async function load(append = false, receipt = '', retain = null) {
    clearTimeout(retry)
    const current = ++generation
    const params = parameters()
    const dataReason = reason.value
    if (!append || params !== filtersAtSearch) {
      // A failed refresh leaves no stale rows on screen. Keep only IDs and
      // the operation's eligibility check until all reads have succeeded.
      if (params !== filtersAtSearch || (receipt && !retain)) pendingSelection = null
      else if (selected.size) pendingSelection = { ids: new Set(selected), eligible: retain }
      next = 0
      filtersAtSearch = params
      results.clear()
      selected.clear()
      unowned.clear()
      selection.hidden = actions.toolbar.hidden = true
      matches = 0
      unavailable = 0
      rows.replaceChildren()
    }
    const keep = pendingSelection
    status.textContent = t('正在检查页面…')
    more.hidden = true
    submit.disabled = true
    more.disabled = false
    updateSelection()
    try {
      const data = await api(path + '&' + params + (next ? '&cursor=' + next : ''), { signal: events.signal })
      if (!alive() || generation !== current) return
      // Keep checked rows from later scans without walking the space again.
      // Each supplemental request checks up to 50 IDs against the live filters.
      if (data.next && keep) {
        const later = [...keep.ids].filter(id => id < data.next)
        const retained = new Map()
        for (let start = 0; start < later.length; start += 50) {
          const ids = later.slice(start, start + 50)
          const extra = await api(path + '&' + params + '&selected=' + ids.join(','), { signal: events.signal })
          if (!alive() || generation !== current) return
          for (const item of extra.items) {
            if (data.items.length < 100) data.items.push(item)
            else if (!keep.eligible || keep.eligible(item)) retained.set(item.id, item.reasons.includes('missing'))
          }
        }
        // Preserve offscreen IDs without materializing the entire result
        // set in the DOM. A later scan will display their checked boxes.
        for (const [id, missing] of retained) {
          selected.add(id)
          if (missing) unowned.add(id)
        }
      }
      for (const item of data.items) {
        if (results.has(item.id)) continue
        results.add(item.id)
        if (keep?.ids.has(item.id) && (!keep.eligible || keep.eligible(item))) selected.add(item.id)
        const unknown = item.reasons.includes('unavailable')
        if (unknown) unavailable++
        if (!unknown || (dataReason === 'all' && item.reasons.length > 1)) matches++
        rows.append(render(item))
      }
      if (!append && data.linkPending && ['attention', 'links'].includes(dataReason)) {
        retry = setTimeout(() => {
          if (alive() && !listing.hidden && !selected.size && parameters() === params) void load()
        }, 1500)
      }
      pendingSelection = null
      next = data.next
      more.hidden = !next
      status.textContent = next ? t`已找到 ${matches} 页，仍有页面待检查`
        : matches ? t`页面数 ${matches}` : t('没有符合条件的页面')
      if (unavailable) status.textContent += ' · ' + t`无法检查正文 ${unavailable} 页`
    } catch (error) {
      if (!alive() || generation !== current) return
      if ([401, 403, 404].includes(error.status)) modal.close()
      else {
        status.textContent = error.message
        more.hidden = !next
      }
    } finally {
      if (generation === current) {
        submit.disabled = false
        updateSelection()
        if (receipt) status.textContent = receipt + ' · ' + status.textContent
        if (keep?.eligible && alive()) (actions.toolbar.querySelector('button:not([hidden]):enabled') || submit).focus()
      }
    }
  }
  async function checkAccess() {
    if (!alive() || document.hidden) return
    try {
      const response = await fetch(appPath(path), { method: 'HEAD', headers: { 'X-Knovia-Workspace': workspaceScope }, cache: 'no-store', signal: events.signal })
      if (alive() && !response.ok) modal.close()
    } catch {
      if (alive()) modal.close()
    }
  }
  window.addEventListener('focus', checkAccess, { signal: events.signal })
  document.addEventListener('visibilitychange', checkAccess, { signal: events.signal })
  const timer = setInterval(checkAccess, 30000)
  modal.addEventListener('close', () => {
    clearInterval(timer)
    clearTimeout(retry)
    events.abort()
    if (dirty) reload?.()
  }, { once: true })
  return load()
}
