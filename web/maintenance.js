import { api, appPath, button, dialog, element as e, field, input } from './dom.js'
import { t, locale } from './i18n.js'
import { select } from './select.js'
import { linkCheck } from './link-check.js'
import { editBatchTags } from './batch-tags.js'
import './maintenance.css'

const reasons = {
  attention: t('待交接、已到期或待核对链接'), links: t('待核对链接'), all: t('所有维护原因'), handover: t('待交接'),
  owned: t('已启用复核'), expired: t('已到期'), soon: t('即将到期'), pending: t('待确认'),
  archived: t('已归档'), missing: t('未设负责人'), stale: t('180 天未更新'), empty: t('正文为空'),
}
const states = { ...reasons, valid: t('有效') }
const date = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' })

export function showMaintenance(space, userId, pages, openPage, feedback) {
  const path = '/api/spaces/' + space.id + '/maintenance?userId=' + userId
  const reason = select('reason', Object.entries(reasons), { 'aria-label': t('维护原因') })
  const directory = select('directory', [], { 'aria-label': t('所在目录') })
  const parents = new Set(pages.map(page => page.parent))
  const branches = pages.filter(page => !page.archivedAt && parents.has(page.id))
  const hint = input('hint', { type: 'search', placeholder: t('目录名称或 #编号'), 'aria-label': t('搜索目录') })
  const updateChoices = () => {
    const query = hint.value.trim().toLowerCase()
    const number = /^#([1-9]\d*)$/.exec(query)
    const matches = branches.filter(branch => number ? String(branch.id) === number[1] : branch.title.toLowerCase().includes(query)).slice(0, 50)
    directory.setChoices([['', t('全部')], ...matches.map(branch => [branch.id, branch.title + ' #' + branch.id])])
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
  const batchTags = button(t('批量标签'), changeTags, { disabled: true })
  const handover = button(t('批量交接'), chooseOwner, { disabled: true })
  const selection = e('span', { 'aria-live': 'polite' })
  const toolbar = e('div', { class: 'handover-tools', hidden: true }, handover, batchTags, selection)
  const listing = e('div', {}, filters, e('small', {}, t('正式版的链接在后台分批核对。保存或升级后，列表可能稍有延迟。')), status, toolbar, rows, more)
  const panel = e('section', { hidden: true, 'aria-label': t('批量交接') })
  const modal = dialog(t('维护中心'), [e('strong', {}, space.name), listing, panel])
  modal.classList.add('maintenance')
  const events = new AbortController()
  const links = linkCheck(space, userId, modal, listing, events.signal, () => load())
  listing.prepend(links.launch, button(t('内容反馈'), () => { modal.close(); return feedback() }))
  listing.after(links.panel)
  const results = new Set()
  let unavailable = 0
  let matches = 0
  let next = 0
  let pendingSelection = null
  let filtersAtSearch = ''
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
    batchTags.disabled = !selected.size || submit.disabled
    handover.disabled = batchTags.disabled || [...selected].some(id => unowned.has(id))
    selection.textContent = t`已选 ${selected.size} / 100 页`
  }
  function selectPage(item) {
    if (item.reasons.includes('archived')) return null
    if (item.reasons.includes('missing')) unowned.add(item.id)
    toolbar.hidden = false
    const box = input('page', { type: 'checkbox', value: item.id, 'aria-label': t`选择「${item.title}」` + ' #' + item.id })
    box.checked = selected.has(item.id)
    box.addEventListener('change', () => {
      if (box.checked && selected.size >= 100) {
        box.checked = false
        selection.textContent = t('每批最多选择 100 页，请分批操作。')
        return
      }
      if (box.checked) selected.add(item.id)
      else selected.delete(item.id)
      updateSelection()
    })
    return e('label', { class: 'handover-check' }, box)
  }
  function showList(message) {
    panel.replaceChildren()
    panel.hidden = true
    listing.hidden = false
    if (message) status.textContent = message
    if (handover.disabled) batchTags.focus()
    else handover.focus()
  }
  function refreshSelection(message, eligible = item => !item.reasons.includes('missing')) {
    showList()
    return load(false, message, eligible)
  }
  function changeTags() {
    panel.setAttribute('aria-label', t('批量标签'))
    listing.hidden = true
    panel.hidden = false
    editBatchTags({
      panel, space, userId, pageIds: [...selected], signal: events.signal, back: () => showList(),
      refresh: message => refreshSelection(message, () => true),
      done(message) {
        showList()
        void load(false, message)
      },
    })
  }
  function chooseOwner() {
    panel.setAttribute('aria-label', t('批量交接'))
    const pageIds = [...selected]
    const request = { userId, pageIds }
    const endpoint = '/api/spaces/' + space.id + '/handover'
    listing.hidden = true
    panel.hidden = false
    const back = button(t('返回列表'), () => showList())
    const message = e('p', { role: 'status' })
    const tools = (...buttons) => e('div', { class: 'handover-tools' }, back, buttons)
    async function send(path, body, done) {
      if (!alive() || panel.hidden || panel.inert) return
      panel.inert = true
      message.textContent = t('正在检查页面…')
      try {
        const result = await api(endpoint + path, { method: 'POST', body, signal: events.signal })
        if (alive()) {
          panel.inert = false
          message.textContent = ''
          done(result)
        }
      } catch (error) {
        if (!alive()) return
        panel.inert = false
        if ([401, 403, 404].includes(error.status)) modal.close()
        else if (error.status === 409) await refreshSelection(error.message)
        else message.textContent = error.message
      }
    }
    function preview(data) {
      const rows = data.items.map(item => {
        const due = item.date || (item.dueAt ? date.format(item.dueAt * 1000) : '')
        const owner = item.owner ? item.owner + ' #' + item.ownerId : t('未设负责人')
        return e('li', {}, e('strong', {}, item.title + ' #' + item.id),
          e('span', {}, states[item.status]),
          e('small', {}, [owner, due && t('下次复核') + ' ' + due, item.feedback && t`未解决的反馈 ${item.feedback} 条`].filter(Boolean).join(' · ')))
      })
      const drafts = data.items.filter(item => item.draft)
      const submit = button(t('确认交接'), () => send('', { ...request, preview: data.preview, expires: data.expires }, result => {
        showList()
        void load(false, t`已交接 ${result.count} 页`)
      }), { class: 'primary' })
      const summary = e('h3', { tabindex: -1 }, t`将 ${data.items.length} 页交接给 ${data.target}` + ' #' + request.ownerId)
      panel.replaceChildren(summary,
        e('p', {}, t('仅交接勾选的页面。保留确认记录和复核日期，作者和权限不变。预览 5 分钟内有效。')),
        e('ul', {}, rows),
        drafts.length ? e('p', {}, t('以下页面的审阅草稿须另行处理'), ' · ',
          drafts.map(item => item.title + ' #' + item.id).join(t('、'))) : '',
        message, tools(submit))
      summary.focus()
    }
    panel.replaceChildren(message, back)
    return send('/candidates', request, people => {
      if (!people.length) {
        message.textContent = t('没有其他成员能读写全部所选页面，请调整选择。')
        panel.append(back)
        back.focus()
        return
      }
      const target = select('ownerId', [['', t('选择负责人')], ...people.map(p => [p.id, p.name + ' #' + p.id])],
        { 'aria-label': t('新负责人') })
      const next = button(t('预览交接'), () => {
        request.ownerId = Number(target.value)
        return send('/preview', request, preview)
      }, { disabled: true, class: 'primary' })
      target.addEventListener('change', () => { next.disabled = !target.value })
      panel.replaceChildren(e('p', {}, t`已选 ${pageIds.length} / 100 页`), field(t('新负责人'), target), message, tools(next))
      target.focus()
    })
  }
  function render(item) {
    const action = item.reasons.includes('handover') || item.reasons.includes('missing')
      ? t('在页面详情设置负责人') : t('打开页面核对内容')
    const details = [item.owner, date.format(item.updated * 1000), action].filter(Boolean)
    return e('li', {}, e('div', { class: 'maintenance-page' }, selectPage(item), button(item.title, () => {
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
      toolbar.hidden = true
      matches = 0
      unavailable = 0
      rows.replaceChildren()
    }
    const keep = pendingSelection
    status.textContent = t('正在检查页面…')
    more.hidden = true
    submit.disabled = true
    updateSelection()
    try {
      const data = await api(path + '&' + params + (next ? '&cursor=' + next : ''), { signal: events.signal })
      if (!alive() || generation !== current) return
      // Keep checked rows from later scans without walking the space again.
      // Each supplemental request checks up to 50 IDs against the live filters.
      if (data.next && keep) {
        const later = [...keep.ids].filter(id => id < data.next)
        while (later.length) {
          const ids = later.splice(0, 50)
          const extra = await api(path + '&' + params + '&selected=' + ids.join(','), { signal: events.signal })
          if (!alive() || generation !== current) return
          data.items.push(...extra.items)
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
        if (keep?.eligible && alive()) (selected.size ? (handover.disabled ? batchTags : handover) : submit).focus()
      }
    }
  }
  async function checkAccess() {
    if (!alive() || document.hidden) return
    try {
      const response = await fetch(appPath(path), { method: 'HEAD', cache: 'no-store', signal: events.signal })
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
  }, { once: true })
  return load()
}
