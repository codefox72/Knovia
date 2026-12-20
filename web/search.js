import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, iconButton, input, notice } from './dom.js'
import { select } from './select.js'
import { icon } from './icons.js'
import { attachmentListPreview } from './attachments.js'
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

function excerpt(body, pattern) {
  const text = (body || '').replace(/\s+/gu, ' ').trim()
  const index = pattern ? text.search(pattern) : -1
  const start = index > 32 ? Math.max(0, Array.from(text.slice(0, index)).length - 32) : 0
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
    labels.push(parent.title)
    id = parent.parent
  }
  const space = spaces.get(hit.space)
  if (space) labels.push(space)
  return labels.reverse().join(' › ')
}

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
  recent, user, continueReading, updateContinueReading, showRecent = false, restore }) {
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
  const scope = select('space', [[0, t('全部空间')], ...spaceNames])
  scope.value = String(!showRecent && spaceNames.has(activeSpace) ? activeSpace : 0)
  const tag = input('tag', { value: restore?.tag ?? initialTag, placeholder: t('任意标签'), autocomplete: 'off' })
  const searchBox = e('div', { class: 'document-search-input' }, icon('search'), term, clear)
  const filters = e('div', { class: 'document-search-filters' }, filter(t('空间'), scope), filter(t('标签'), tag))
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
  const escapeLabel = e('span', {}, t('退出搜索'))
  const attachments = attachmentListPreview({
    viewport, onChange: open => { escapeLabel.textContent = open ? t('收起预览') : t('退出搜索') },
    onUnavailable: () => update(0),
  })
  const keyboard = e('footer', { class: 'document-search-keyboard', 'aria-hidden': 'true' },
    e('span', {}, e('kbd', {}, '↑'), e('kbd', {}, '↓'), t('切换结果')),
    e('span', {}, e('kbd', {}, 'Enter'), t('打开结果')), e('span', {}, e('kbd', {}, 'Esc'), escapeLabel))
  const modal = dialog(t('搜索文档'), [filters, statusBar, viewport, keyboard])
  modal.classList.add('document-search-dialog')
  modal.querySelector('header').prepend(searchBox)
  term.focus({ preventScroll: true })
  let rows = []
  let pending
  let timer
  function selectRecent(value) {
    showRecent = value
    if (value) scope.value = '0'
    update(0)
  }

  function refreshHistory() {
    updateContinueReading()
    update(0)
  }

  function storageChanged(event) {
    if (showRecent && recent.owns(event.key)) refreshHistory()
  }
  window.addEventListener('storage', storageChanged)

  function update(delay = 160) {
    clearTimeout(timer)
    pending?.abort()
    if (results.contains(document.activeElement)) term.focus()
    attachments.close()
    results.replaceChildren()
    results.hidden = true
    rows = []
    clear.hidden = !term.value
    viewport.scrollTop = 0
    const hasQuery = Boolean(term.value.trim() || tag.value.trim())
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
    const values = new URLSearchParams({ q: term.value.trim(), space: scope.value, tag: tag.value.trim() })
    if (initialTag) {
      values.set('exactTag', '1')
      values.set('titleOnly', '1')
    }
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
        hits = await api(`/api/search?${values}`, { signal: request.signal })
      }
    } catch (error) {
      if (!active()) return
      status.textContent = t('搜索失败')
      message.replaceChildren(e('p', {}, error.message), button(t('重试'), () => update(0)))
      return
    }
    if (!active()) return

    const keyword = values.get('q')
    const pattern = searchPattern(keyword)
    const currentPages = new Map(knownPages)
    for (const hit of hits) currentPages.set(hit.id, hit)
    rows = hits.map(hit => {
      const file = hit.attachment
      const title = file?.name || hit.title
      const path = [hit.path?.join(' › ') || resultPath(hit, currentPages, spaceNames), file && hit.title].filter(Boolean).join(' › ')
      const key = `${hit.id}${file ? `-${file.id}` : ''}`
      const pathID = path ? `document-search-path-${key}` : null
      const preview = excerpt(hit.body, pattern)
      const updated = !file && hit.updated ? new Date(hit.updated * 1000) : null
      const alias = hit.match?.source === 'pageAlias' || hit.match?.source === 'attachmentAlias' ? hit.match.text : ''
      const aliasID = alias ? `document-search-alias-${key}` : null
      const descriptionIDs = [pathID, aliasID].filter(Boolean).join(' ')
      const label = [
        e('span', { class: 'document-search-page-icon' }, icon(file ? 'clip' : 'file')),
        e('span', { class: 'document-search-copy' },
          path ? e('span', { class: 'document-search-path', id: pathID, title: path }, path) : null,
          e('strong', { class: 'document-search-title', title }, highlight(title, pattern)),
          alias ? e('span', { class: 'document-search-excerpt', id: aliasID }, file ? t('附件别名 · ') : t('页面别名 · '), highlight(alias, pattern)) : null,
          preview ? e('span', { class: 'document-search-excerpt' }, highlight(preview, pattern)) : null),
        e('span', { class: 'document-search-meta' },
          hit.entry ? e('span', {}, visitTime(hit.entry)) : null,
          updated ? e('time', { datetime: updated.toISOString() }, updatedDate.format(updated)) : null,
          e('span', { class: 'document-search-open', 'aria-hidden': 'true' }, icon(file ? 'chevron' : 'forward'))),
      ]
      const attrs = { class: 'document-search-result', 'aria-label': title, 'aria-describedby': descriptionIDs || null }
      const visit = () => {
        const target = !file && !hit.entry && (keyword || values.get('tag')) ? {
          query: term.value, tag: tag.value, space: Number(scope.value), initialTag,
          scrollTop: viewport.scrollTop, focusID: document.activeElement === term ? null : hit.id,
          pattern, revision: hit.revision,
          source: !initialTag && pattern?.test(hit.body || '') ? 'body' : hit.match?.source,
        } : null
        modal.close()
        return hit.entry ? continueReading(hit.id) : openPage(hit.id, target)
      }
      return file ? attachments.fileButton(file, { label, attrs, openPage: visit }) : button(label, visit, attrs)
    })
    results.replaceChildren(...rows.map((row, index) => {
      const hit = hits[index]
      if (!hit.entry) return e('li', {}, row)
      const remove = iconButton('close', t`移除记录 ${hit.title}`, () => {
        recent.remove(hit.id)
        refreshHistory()
      })
      return e('li', { class: 'recent-page-row' }, row, remove)
    }))
    status.textContent = hits.length === 100 ? t('显示前 100 项') : t`${hits.length} 项`
    results.hidden = !hits.length
    message.hidden = Boolean(hits.length)
    message.replaceChildren(...(hits.length ? [] : [
      e('span', { class: 'document-search-empty-icon' }, icon('search')),
      e('strong', {}, showRecent ? t('暂无访问记录') : keyword || values.get('tag') ? t('没有找到匹配的文档') : t('这里还没有可搜索的文档')),
      keyword || values.get('tag') ? e('p', {}, t('试试更短的关键词，或调整搜索范围。')) : null,
    ].filter(Boolean)))
    if (position && document.activeElement === term) {
      viewport.scrollTop = position.scrollTop
      const row = rows[hits.findIndex(hit => hit.id === position.focusID && !hit.attachment)]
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
  scope.addEventListener('change', () => update(0))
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
    const index = rows.indexOf(event.target)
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
    window.removeEventListener('storage', storageChanged)
    clearTimeout(timer)
    pending?.abort()
    attachments.close()
  })
  update(0)
  return modal
}
