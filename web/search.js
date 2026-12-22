import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, iconButton, input, notice, pageTitle } from './dom.js'
import { select } from './select.js'
import { icon } from './icons.js'
import { filterCount, searchValues, showSearchFilters } from './search-filters.js'
import { attachmentListPreview } from './attachments.js'
import { verificationLabel } from './page-verification.js'
import { attachmentReason, matchLocation } from './attachment-matches.js'
import './search.css'

const updatedDate = new Intl.DateTimeFormat(locale, { month: 'short', day: 'numeric' })

function highlight(text, pattern) {
  if (!pattern) return text
  return text.split(pattern).map((part, index) => index % 2 ? e('mark', {}, part) : part)
}

function searchPattern(query) {
  const terms = Array.from(query.matchAll(/"([^"]*)"?|“([^”]*)”?|([^\s"“]+)/gu), match =>
    (match[1] ?? match[2] ?? match[3]).trim().replace(/\s+/gu, ' ')).filter(Boolean)
  const escaped = [...new Set(terms)].sort((a, b) => b.length - a.length)
    .map(term => term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/ /g, '\\s+'))
  return escaped.length ? new RegExp(`(${escaped.join('|')})`, 'iu') : null
}

function excerpt(body, pattern, lead = 32) {
  const text = (body || '').replace(/\s+/gu, ' ').trim()
  const index = pattern ? text.search(pattern) : -1
  const start = index > lead ? Math.max(0, Array.from(text.slice(0, index)).length - lead) : 0
  const characters = Array.from(text)
  const end = start + 125
  return `${start ? '…' : ''}${characters.slice(start, end).join('')}${end < characters.length ? '…' : ''}`
}

function resultPath(hit, pages, spaces) {
  const labels = []
  const seen = new Set([hit.id])
  for (let id = hit.parent; id && !seen.has(id);) {
    const parent = pages.get(id)
    if (!parent || parent.space !== hit.space) break
    seen.add(id)
    labels.push(pageTitle(parent.title))
    id = parent.parent
  }
  const space = spaces.get(hit.space)
  if (space) labels.push(space)
  return labels.reverse().join(' › ')
}

const resultKey = hit => hit.attachment ? `${hit.id}-${hit.attachment.id}` : String(hit.id)

const filter = (label, control) => e('label', { class: 'document-search-filter' }, e('span', {}, label), control)

function visitTime(entry) {
  if (entry.legacy) return t('未记录')
  const minutes = Math.min(0, Math.round((entry.at - Date.now()) / 60000))
  const format = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
  if (!minutes) return format.format(0, 'second')
  if (minutes > -60) return format.format(minutes, 'minute')
  if (minutes > -1440) return format.format(Math.ceil(minutes / 60), 'hour')
  return format.format(Math.ceil(minutes / 1440), 'day')
}

export function showDocumentSearch({ query, initialTag = '', activeSpace, spaces, pages, openPage,
  recent, user, continueReading, updateContinueReading, showRecent = false, restore, ask }) {
  const spaceNames = new Map(spaces.map(space => [space.id, space.name]))
  const knownPages = new Map(pages.filter(page => !page.deleted).map(page => [page.id, page]))
  const term = input('q', {
    type: 'search', value: query, 'aria-label': t('搜索词'), placeholder: initialTag ? t('搜索标题') : t('搜索标题、正文、别名或附件'),
    'aria-description': t('多个词须同时匹配，使用双引号搜索短语。'),
    autocomplete: 'off', spellcheck: 'false', autofocus: true,
  })
  const clear = iconButton('close', t('清空搜索词'), () => {
    term.value = ''
    term.focus()
    update(0)
  }, { class: 'icon-button document-search-clear', hidden: !query })
  let state = restore?.filters || {
    spaces: !showRecent && spaceNames.has(activeSpace) ? [activeSpace] : [],
    tag: initialTag, exactTag: !!initialTag, titleOnly: !!initialTag, kind: initialTag ? 'page' : '',
  }
  let cursors = restore?.cursors || []
  let nextCursor
  const scope = select('space', [])
  const tag = input('tag', { value: state.tag, placeholder: t('任意标签'), autocomplete: 'off' })
  const count = e('span')
  const advanced = button([icon('settings'), e('span', {}, t('高级筛选')), count], () => {
    showSearchFilters(state, spaceNames, filters => {
      state = filters
      tag.value = state.tag
      renderScope()
      term.focus()
      update(0)
    })
  }, { class: 'search-filter-trigger', 'aria-haspopup': 'dialog', 'aria-label': t('高级筛选') })
  function renderScope() {
    const options = [[0, t('全部空间')], ...spaceNames]
    const multi = state.spaces.length > 1
    if (multi) options.push(['multi', t`${state.spaces.length} 个空间`])
    scope.setChoices(options, multi ? 'multi' : state.spaces[0] || 0)
  }
  renderScope()
  const searchBox = e('div', { class: 'document-search-input' }, icon('search'), term, clear)
  const filters = e('div', { class: 'document-search-filters' }, filter(t('空间'), scope), filter(t('标签'), tag), advanced)
  const description = e('h3')
  const status = e('span', { role: 'status' })
  const updates = button(t('最近更新'), () => selectRecent(false))
  const visits = button(t('最近访问'), () => selectRecent(true))
  const tabs = e('div', { class: 'search-history-tabs' }, updates, visits)
  const clearHistory = button(t('清空全部空间记录'), () => { recent.clear(); refreshHistory() })
  const toggleHistory = button('', () => {
    if (!recent.setEnabled(!recent.enabled())) notice(t('当前标签页已暂停记录，浏览器无法保存此设置。'))
    refreshHistory()
  })
  const actions = e('div', { class: 'search-history-controls' }, clearHistory, toggleHistory)
  const statusBar = e('div', { class: 'document-search-summary' }, description, tabs, actions, status)
  const message = e('div', { class: 'document-search-message' })
  const results = e('ul', { class: 'document-search-results', 'aria-label': t('文档结果'), role: 'list', hidden: true })
  const viewport = e('div', { class: 'document-search-viewport' }, message, results)
  const previous = button(t('上一页'), () => {
    cursors.pop()
    update(0, true)
  })
  const next = button(t('下一页'), () => {
    cursors.push(nextCursor)
    update(0, true)
  })
  const pageNumber = e('span')
  const pagination = e('div', { class: 'search-pagination', hidden: true }, previous, pageNumber, next)
  const escapeLabel = e('span', {}, t('退出搜索'))
  const attachments = attachmentListPreview({
    viewport, onChange: open => { escapeLabel.textContent = open ? t('收起预览') : t('退出搜索') },
    onUnavailable: () => update(0),
  })
  const keyboard = e('footer', { class: 'document-search-keyboard', 'aria-hidden': 'true' },
    e('span', {}, e('kbd', {}, '↑'), e('kbd', {}, '↓'), t('切换结果')),
    e('span', {}, e('kbd', {}, 'Enter'), t('打开结果')), e('span', {}, e('kbd', {}, 'Esc'), escapeLabel))
  const modal = dialog(t('搜索文档'), [filters, statusBar, viewport, pagination, keyboard])
  modal.classList.add('document-search-dialog')
  modal.querySelector('header').prepend(searchBox)
  if (ask) searchBox.after(button(t('提问'), async () => {
    // A blank choice requires confirmation. Zero explicitly means all.
    const selected = state.directories || []
    let space = state.spaces.length > 1 ? null : state.spaces[0] || 0
    const directory = selected.length > 1 || (space === null && selected.length) ? null : selected[0] || 0
    if (space === 0 && directory === null) space = null
    if (space === 0 && directory) {
      const [page] = await api('/api/recent-pages/resolve', { method: 'POST', body: { user, ids: [directory] } })
      if (!modal.open) return
      if (!page || !spaceNames.has(page.space)) return notice(t('来源或权限已变更，请重新提问。'))
      space = page.space
    }
    return ask({
      modal, query: term.value, space, directory,
      restore: { filters: state, cursors, scrollTop: viewport.scrollTop },
    })
  }, { class: 'document-search-ask search-filter-trigger', 'aria-haspopup': 'dialog' }))
  term.focus({ preventScroll: true })
  let rows = []
  let pending
  let timer
  function selectRecent(value) {
    showRecent = value
    if (value) {
      state.spaces = []
      renderScope()
    }
    update(0)
  }

  function refreshHistory() {
    updateContinueReading()
    update(0)
  }

  function storageChanged(event) {
    if (showRecent && recent.owns(event.key)) refreshHistory()
  }
  let hasTextResult = false
  function recheckMatches(event) {
    if (modal.open && hasTextResult && (event.type === 'focus' || !document.hidden)) update(0, true)
  }
  window.addEventListener('focus', recheckMatches)
  document.addEventListener('visibilitychange', recheckMatches)
  window.addEventListener('storage', storageChanged)

  function update(delay = 160, pageChange = false) {
    hasTextResult = false
    if (!restore && !pageChange) cursors = []
    if (pageChange) term.focus()
    pagination.hidden = true
    nextCursor = null
    clearTimeout(timer)
    pending?.abort()
    if (results.contains(document.activeElement)) term.focus()
    attachments.close()
    results.replaceChildren()
    results.hidden = true
    rows = []
    clear.hidden = !term.value
    viewport.scrollTop = 0
    const active = filterCount(state)
    count.textContent = active || ''
    advanced.classList.toggle('active', !!active)
    state.tag = tag.value
    term.placeholder = state.titleOnly ? t('仅标题或文件名') : t('搜索标题、正文、别名或附件')
    const hasQuery = Boolean(term.value.trim() || tag.value.trim() || active)
    if (hasQuery) showRecent = false
    tabs.hidden = !recent || hasQuery || !!initialTag
    updates.setAttribute('aria-pressed', String(!showRecent))
    visits.setAttribute('aria-pressed', String(showRecent))
    description.hidden = !tabs.hidden
    description.textContent = hasQuery ? t('搜索结果') : t('最近更新')
    actions.hidden = !showRecent
    if (showRecent) {
      toggleHistory.textContent = recent.enabled() ? t('关闭记录') : t('开启记录')
      clearHistory.hidden = !recent.entries().length
    }
    status.textContent = t('正在搜索…')
    message.hidden = false
    message.textContent = ''
    if (delay) timer = setTimeout(find, delay)
    else void find(restore)
    restore = null
  }

  async function find(position) {
    if (!modal.open) return
    const request = new AbortController()
    pending = request
    const active = () => modal.open && pending === request && !request.signal.aborted
    const values = searchValues(term.value.trim(), state)
    if (cursors.length) values.set('cursor', cursors.at(-1))
    let hits
    try {
      if (showRecent) {
        const requested = recent.entries()
        const ids = requested.map(item => item.id)
        const labels = ids.length ? await api('/api/recent-pages/resolve', {
          method: 'POST', body: { user, ids }, signal: request.signal,
        }) : []
        if (!active()) return
        recent.prune(requested, new Set(labels.map(item => item.id)))
        updateContinueReading()
        const current = new Map(recent.entries().map(item => [item.id, item]))
        hits = labels.filter(item => current.has(item.id) && (!Number(scope.value) || item.space === Number(scope.value)))
          .map(item => ({ ...item, path: [item.spaceName], entry: current.get(item.id) }))
      } else {
        const page = await api(`/api/search?${values}`, { signal: request.signal })
        if (!active()) return
        hits = page.results ?? page
        nextCursor = page.nextCursor
      }
    } catch (error) {
      if (!active()) return
      status.textContent = t('搜索失败')
      message.replaceChildren(e('p', {}, error.message), button(t('重试'), () => update(0)))
      return
    }
    if (!active()) return

    hasTextResult = hits.some(hit => hit.match?.source === 'attachmentContent')
    const keyword = values.get('q')
    const filtered = Boolean(keyword || values.get('tag') || filterCount(state))
    const pattern = searchPattern(keyword)
    const currentPages = new Map(knownPages)
    for (const hit of hits) currentPages.set(hit.id, hit)
    rows = []
    const items = hits.map(hit => {
      const file = hit.attachment
      const title = file?.name || pageTitle(hit.title)
      const path = [hit.path?.map(pageTitle).join(' › ') || resultPath(hit, currentPages, spaceNames), file && pageTitle(hit.title)].filter(Boolean).join(' › ')
      const key = resultKey(hit)
      const pathID = path ? `document-search-path-${key}` : null
      const location = file && matchLocation(hit.match)
      const preview = excerpt(hit.body, pattern, location && viewport.clientWidth < 520 ? 6 : 32)
      const detail = location || (file && attachmentReason(file.reason))
      const detailID = detail ? `document-search-file-${key}` : null
      const updated = hit.updated ? new Date(hit.updated * 1000) : null
      const time = updated ? e('time', { datetime: updated.toISOString() }, updatedDate.format(updated)) : null
      const alias = hit.match?.source === 'pageAlias' || hit.match?.source === 'attachmentAlias' ? hit.match.text : ''
      const aliasID = alias ? `document-search-alias-${key}` : null
      const descriptionIDs = [pathID, aliasID, detailID].filter(Boolean).join(' ')
      const label = [
        e('span', { class: 'document-search-page-icon' }, icon(file ? 'clip' : 'file')),
        e('span', { class: 'document-search-copy' },
          path ? e('span', { class: 'document-search-path', id: pathID, title: path }, path) : null,
          e('strong', { class: 'document-search-title', title, id: file ? `document-search-title-${key}` : null }, highlight(title, pattern)),
          alias ? e('span', { class: 'document-search-excerpt', id: aliasID }, file ? t('附件别名 · ') : t('页面别名 · '), highlight(alias, pattern)) : null,
          detail ? e('span', { class: 'document-search-path', id: detailID, title: detail }, detail) : null,
          preview ? e('span', { class: 'document-search-excerpt' }, highlight(preview, state.titleOnly ? null : pattern)) : null,
          hit.verification ? e('span', { class: 'document-search-path' }, verificationLabel(hit.verification)) : null,
          file ? e('span', { class: 'document-search-path' }, t`上传者 · ${hit.creator || t('未记录')}`) : null),
        file ? null : e('span', { class: 'document-search-meta' },
          hit.entry ? e('span', {}, visitTime(hit.entry)) : null,
          time, e('span', { class: 'document-search-open', 'aria-hidden': 'true' }, icon('forward'))),
      ]
      const attrs = { class: 'document-search-result', 'aria-label': title, 'aria-describedby': descriptionIDs || null }
      const visit = () => {
        const target = !hit.entry && (filtered || state.spaces.length || cursors.length) ? {
          query: term.value, filters: state, cursors, initialTag,
          scrollTop: viewport.scrollTop, focusID: document.activeElement === term ? null : key,
          pattern, revision: hit.revision, attachmentID: file?.id,
          source: !state.titleOnly && !file && pattern?.test(hit.body || '') ? 'body' : hit.match?.source,
        } : null
        modal.close()
        return hit.entry ? continueReading(hit.id) : openPage(hit.id, target)
      }
      const row = button(label, visit, attrs)
      rows.push(row)
      if (file) {
        const textMatch = location && {
          page: hit.match.page, line: hit.match.line, pattern,
          note: openPage => {
            const heading = e('strong', {}, location)
            const snippet = e('span', {}, highlight(hit.body, pattern))
            if (openPage) return button([heading, snippet, icon('forward')], openPage,
              { class: 'attachment-match', title: t('打开所属页面') })
            return e('div', { class: 'attachment-match' }, heading, snippet,
              e('small', {}, t('如未自动定位，请在预览中查找高亮文字。')))
          },
        }
        const toggle = attachments.fileButton(file, {
          label: [t('预览'), icon('chevron')], openPage: visit, textMatch,
          attrs: { class: 'search-attachment-preview', title: t('附件预览'), 'aria-label': t('附件预览'),
            'aria-describedby': `document-search-title-${key}` },
        })
        row.title = t('打开所属页面')
        row.addEventListener('keydown', event => {
          if (event.key !== 'ArrowRight' || event.isComposing) return
          event.preventDefault()
          toggle.click()
        })
        return e('li', { class: 'search-attachment' }, row, e('div', { class: 'document-search-meta' }, time, toggle))
      }
      if (!hit.entry) return e('li', {}, row)
      const remove = iconButton('close', t`移除记录 ${pageTitle(hit.title)}`, () => {
        recent.remove(hit.id)
        refreshHistory()
      })
      return e('li', { class: 'recent-page-row' }, row, remove)
    })
    results.replaceChildren(...items)
    status.textContent = t`${hits.length} 项`
    previous.disabled = !cursors.length
    next.disabled = !nextCursor
    pageNumber.textContent = t`第 ${cursors.length + 1} 页`
    pagination.hidden = !nextCursor && !cursors.length
    results.hidden = !hits.length
    message.hidden = Boolean(hits.length)
    message.replaceChildren(...(hits.length ? [] : [
      e('span', { class: 'document-search-empty-icon' }, icon('search')),
      e('strong', {}, showRecent ? t('暂无访问记录') : filtered ? t('没有找到匹配的文档') : t('这里还没有可搜索的文档')),
      filtered ? e('p', {}, t('试试更短的关键词，或调整搜索范围。')) : null,
    ].filter(Boolean)))
    if (position && document.activeElement === term) {
      viewport.scrollTop = position.scrollTop
      const row = rows[hits.findIndex(hit => resultKey(hit) === position.focusID)]
      if (row) {
        row.focus({ preventScroll: true })
        row.scrollIntoView({ block: 'nearest' })
      }
    }
  }

  for (const control of [term, tag]) {
    control.addEventListener('input', event => { if (!event.isComposing) update() })
    control.addEventListener('compositionend', () => update())
  }
  scope.addEventListener('change', () => {
    state.spaces = Number(scope.value) ? [Number(scope.value)] : []
    renderScope()
    update(0)
  })
  tag.addEventListener('input', () => { state.exactTag = !!initialTag })
  tag.addEventListener('keydown', event => {
    if (event.isComposing || event.key !== 'Enter') return
    event.preventDefault()
    update(0)
  })
  term.addEventListener('keydown', event => {
    if (event.isComposing) return
    if (event.key === 'Enter') {
      event.preventDefault()
      if (rows.length) rows[0].click()
      else update(0)
    } else if (rows.length && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
      event.preventDefault()
      rows[event.key === 'ArrowDown' ? 0 : rows.length - 1].focus()
    }
  })
  results.addEventListener('keydown', event => {
    const index = rows.indexOf(event.target.matches('.search-attachment-preview')
      ? event.target.closest('li').querySelector('.document-search-result') : event.target)
    if (index < 0 || (event.key !== 'ArrowDown' && event.key !== 'ArrowUp')) return
    event.preventDefault()
    if (event.key === 'ArrowUp') (rows[index - 1] || term).focus()
    else rows[index + 1]?.focus()
  })
  modal.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !event.isComposing) {
      event.preventDefault()
      if (!attachments.close(true)) modal.close()
    }
  })
  modal.addEventListener('close', () => {
    window.removeEventListener('focus', recheckMatches)
    document.removeEventListener('visibilitychange', recheckMatches)
    window.removeEventListener('storage', storageChanged)
    clearTimeout(timer)
    pending?.abort()
    attachments.close()
  })
  update(0)
  return modal
}
