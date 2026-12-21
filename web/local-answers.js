import { t } from './i18n.js'
import { api, button, dialog, element as e, input, notice, sessionScope, workspaceScope } from './dom.js'
import { select } from './select.js'
import { attachmentListPreview } from './attachments.js'
import { matchLocation } from './attachment-matches.js'
import { verificationLabel } from './page-verification.js'
import { displayedAnswer, historyList, historyPath } from './answer-history.js'
import './local-answers.css'

// A submitted preference change or deletion outlives the dialog. A newly
// opened question in this tab must also wait for that write to settle.
let historyWrite

const labels = {
  answer: t('根据以下原文回答'),
  conflict: t('资料存在分歧，请对照原文。'),
  unknown: t('现有资料无法确认。'),
  stale: t('来源或权限已变更，请重新提问。'),
  unavailable: t('本地模型不可用，仍可查看相关资料。'),
  timeout: t('本地模型响应超时，仍可查看相关资料。'),
}

function directoryChoices(pages) {
  const tree = new Map(pages.filter(page => !page.archivedAt && !page.deleted).map(page => [page.id, page]))
  return [...tree.values()].map(page => {
    const path = [page.title]
    const seen = new Set([page.id])
    for (let p = tree.get(page.parent); p && !seen.has(p.id); p = tree.get(p.parent)) {
      path.unshift(p.title)
      seen.add(p.id)
    }
    return [page.id, path.join(' › ')]
  })
}

export function showLocalAnswers({ user, spaces, space, directory: initialDirectory, query, back, open }) {
  const names = new Map(spaces.map(item => [item.id, item.name]))
  const question = input('question', {
    type: 'search', value: query, 'aria-label': t('问题'), placeholder: t('向知识库提问'),
    autocomplete: 'off', spellcheck: 'false', maxlength: 512, autofocus: true,
  })
  const spaceChoices = [[0, t('全部空间')], ...names]
  if (space === null) spaceChoices.unshift(['', t('选择空间')])
  const scope = select('space', spaceChoices, { 'aria-label': t('空间') })
  scope.value = space ?? ''
  const rangeHint = e('small', { role: 'alert', hidden: true }, t('原搜索范围包含多项，请重新选择提问范围。'))
  const directory = select('directory', [], { 'aria-label': t('限定目录') })
  const expired = input('includeExpired', { type: 'checkbox' })
  const run = button(t('提交问题'), submit, { class: 'primary' })
  const goBack = button(t('返回搜索'), () => { modal.close(); back() })
  const status = e('strong', { role: 'status' })
  const output = e('div')
  const viewport = e('section', { class: 'document-search-viewport' }, status, output)
  const preview = attachmentListPreview({ viewport, onUnavailable: invalidate })
  const saving = e('small')
  const options = e('div', { class: 'answer-options' },
    e('small', {}, t('仅将问题与可访问的正式资料片段交给本机模型。'), ' ', saving),
    e('div', { class: 'answer-scope' }, scope, directory), rangeHint,
    e('label', { class: 'check-line' }, expired, t('纳入已过期的资料')),
    e('div', { class: 'answer-actions' }, question, run))
  const history = button(t('个人历史'), () => loadHistory())
  const ask = button(t('返回提问'), () => {
    changeView('ask')
    question.focus({ preventScroll: true })
    void directories()
    void refreshSaving()
  })
  const footer = e('footer', {}, goBack, history)
  const modal = dialog(t('知识库问答'), [options, viewport, footer])
  modal.classList.add('document-search-dialog', 'local-answers')
  let pending, loading, checking, displayed, writeError
  let view = 'ask'
  const cursors = []
  let directoryID = initialDirectory
  const events = new AbortController()
  const { signal } = events

  function clear() {
    pending?.abort()
    pending = null
    ask.disabled = Boolean(historyWrite)
    displayed?.close()
    displayed = null
    preview.close()
    output.replaceChildren()
    status.textContent = ''
    viewport.scrollTop = 0
    rangeHint.hidden = Boolean(scope.value) && directoryID !== null
    updateSubmit()
  }

  function updateSubmit() {
    run.disabled = Boolean(historyWrite) || !rangeHint.hidden || !question.value.trim()
  }

  function invalidate() {
    const hadResults = Boolean(pending || status.textContent)
    clear()
    if (hadResults) status.textContent = labels.stale
  }

  function changeView(next) {
    clear()
    checking?.abort()
    loading?.abort()
    view = next
    if (view === 'ask') {
      viewport.before(options)
      footer.replaceChildren(goBack, history)
      cursors.length = 0
    } else {
      options.remove()
      footer.replaceChildren(ask)
      if (view === 'entry') footer.append(history)
    }
  }

  function showSaving(enabled) {
    saving.textContent = enabled ? t('正在保存个人问答记录。') : t('未开启个人问答记录。')
  }

  async function refreshSaving() {
    checking?.abort()
    if (document.hidden || view !== 'ask') return
    const request = checking = new AbortController()
    try {
      if (historyWrite) await historyWrite
      if (request.signal.aborted || !modal.open || document.hidden) return
      const data = await api(historyPath, { signal: request.signal })
      if (request.signal.aborted || !modal.open) return
      showSaving(data.enabled)
    } catch {
      if (!request.signal.aborted) saving.textContent = t('暂时无法确认历史记录设置。')
    } finally {
      if (!request.signal.aborted && !pending) updateSubmit()
    }
  }

  function changeHistory({ method, id, body }) {
    if (historyWrite) return
    writeError = ''
    historyWrite = api(historyPath + (id ? '/' + id : ''), { method, body })
      .then(() => {
        if (method === 'DELETE' && !id) cursors.length = 0
      })
      .catch(() => {
        writeError = t('无法确认历史记录是否已更改，请核对设置和记录后重试。')
        if (!modal.open) notice(writeError)
      })
      .finally(() => { historyWrite = null })
    return loadHistory()
  }

  async function loadHistory({ next, previous } = {}) {
    if (!modal.open || document.hidden) return
    if (view !== 'history') changeView('history')
    pending?.abort()
    const request = pending = new AbortController()
    const { signal } = request
    status.textContent = t('个人历史')
    if (next) cursors.push(next)
    if (previous) cursors.pop()
    for (const button of output.querySelectorAll('button')) button.disabled = true
    ask.disabled = Boolean(historyWrite)
    try {
      if (historyWrite) await historyWrite
      if (!modal.open || signal.aborted || document.hidden) return
      const before = cursors.at(-1)
      const data = await api(historyPath + (before ? '?before=' + before : ''), { signal })
      if (!modal.open || signal.aborted || document.hidden) return
      if (before && !data.items.length) return loadHistory({ previous: true })
      showSaving(data.enabled)
      const list = historyList(data, { user, previous: Boolean(before), load: loadHistory, change: changeHistory, open: openEntry, signal })
      if (writeError) list.prepend(e('p', { role: 'alert' }, writeError))
      output.replaceChildren(list)
      viewport.scrollTop = 0
    } catch (error) {
      if (signal.aborted || !modal.open) return
      if (error.status === 401) return modal.close()
      output.replaceChildren(e('p', { role: 'alert' }, writeError || t('暂时无法完成操作，请稍后重试。')),
        button(t('重新加载'), () => loadHistory()))
    } finally {
      if (!signal.aborted) ask.disabled = false
    }
  }

  async function openEntry(id) {
    if (!modal.open || document.hidden) return
    changeView('entry')
    const request = pending = new AbortController()
    const { signal } = request
    status.textContent = t('正在核对资料…')
    try {
      const entry = await api(historyPath + '/' + id, { signal })
      if (!modal.open || document.hidden || signal.aborted) return
      if (entry.stale || entry.scope?.user !== user) return invalidate()
      const session = await api('/api/session', { signal })
      if (!modal.open || document.hidden || signal.aborted) return
      if (sessionScope(session) !== workspaceScope || !session.localAnswers) return modal.close()
      displayed = displayedAnswer(entry.result, entry.scope, invalidate)
      const ok = await displayed.check()
      if (!modal.open || document.hidden || signal.aborted) return
      if (!ok) return invalidate()
      output.append(e('h3', { class: 'answer-history-question' }, entry.question))
      render(entry.result, entry.scope)
    } catch (error) {
      if (signal.aborted || !modal.open) return
      if (error.status === 401) return modal.close()
      invalidate()
    }
  }

  async function directories() {
    loading?.abort()
    directory.setChoices([])
    const id = Number(scope.value)
    if (!id || document.hidden) return
    const request = loading = new AbortController()
    try {
      const pages = await api('/api/pages?space=' + id, { signal: request.signal })
      if (!modal.open || request.signal.aborted) return
      const choices = directoryChoices(pages)
      if (directoryID && !choices.some(([key]) => key === directoryID)) return modal.close()
      choices.unshift([0, t('全部目录')])
      if (directoryID === null) choices.unshift(['', t('选择目录')])
      directory.setChoices(choices, directoryID ?? '')
    } catch {
      if (!request.signal.aborted && modal.open) modal.close()
    }
  }

  function sourceRow(source, primary, range) {
    const file = source.attachment
    const location = matchLocation(source.match)
    const label = [
      e('span', { class: 'answer-quote' }, source.quote),
      e('span', { class: 'answer-reference' },
        [names.get(source.space), source.title, t`版本 ${source.revision}`, file?.name, location].filter(Boolean).join(' · ')),
      source.expired ? e('strong', {}, t('复核已过期，请谨慎使用。'))
        : source.verification !== 'off' ? e('small', {}, verificationLabel({ status: source.verification })) : null,
    ]
    const attrs = { class: primary ? 'answer-citation' : 'answer-related' }
    const current = displayed
    const openPage = async () => {
      const ok = await current.check()
      if (!modal.open || current.signal.aborted) return
      if (!ok) return invalidate()
      modal.close()
      return open(source)
    }
    const textMatch = file && {
      page: source.match.page,
      async recheck(signal) {
        if (!await current.check()) return false
        const body = { ...range, page: source.id, file: file.id, version: source.version, reference: source.reference }
        const result = await api('/api/search/ask/attachment', { method: 'POST', body, signal })
        return result.current === true
      },
      note: () => e('div', { class: 'attachment-match' }, e('strong', {}, location), e('span', {}, source.quote),
        e('small', {}, t('如未自动定位，请在预览中查找高亮文字。'))),
    }
    return e('li', {}, file ? preview.fileButton(file, { label, attrs, textMatch, openPage }) : button(label, openPage, attrs))
  }

  function render(result, range) {
    status.textContent = labels[result.status]
    if (result.citations.length) output.append(e('ol', { class: 'document-search-results' },
      result.citations.map(source => sourceRow(source, true, range))))
    if (result.related.length) output.append(e('h3', {}, t('相关资料')),
      e('ul', { class: 'document-search-results' }, result.related.map(source => sourceRow(source, false, range))))
    displayed.schedule()
  }

  async function submit() {
    if (view !== 'ask' || pending || historyWrite || !modal.open || !scope.value || directoryID === null || !question.value.trim() || document.hidden) return
    clear()
    const request = pending = new AbortController()
    run.disabled = true
    status.textContent = t('正在核对资料…')
    const range = { user, space: Number(scope.value), directory: directoryID, includeExpired: expired.checked }
    const body = { ...range, question: question.value.trim() }
    const active = () => modal.open && !document.hidden && !request.signal.aborted
    try {
      const result = await api('/api/search/ask', { method: 'POST', body, signal: request.signal })
      if (!active()) return
      // An intervening login can replace the cookie while inference runs.
      const session = await api('/api/session', { signal: request.signal })
      if (!active()) return
      if (sessionScope(session) !== workspaceScope || !session.localAnswers) return modal.close()
      displayed = displayedAnswer(result, range, invalidate)
      render(result, range)
    } catch (error) {
      if (!active()) return
      if (error.status === 401 || error.status === 404) return modal.close()
      status.textContent = error.status === 429 ? t('请求过于频繁，请稍后重试') : labels.unavailable
    } finally {
      if (pending === request) {
        pending = null
        run.disabled = false
      }
    }
  }

  question.addEventListener('input', clear)
  scope.addEventListener('change', () => {
    directoryID = Number(scope.value) && initialDirectory === null ? null : 0
    clear()
    void directories()
  })
  directory.addEventListener('change', () => {
    directoryID = directory.value === '' ? null : Number(directory.value)
    clear()
  })
  expired.addEventListener('change', clear)
  modal.addEventListener('keydown', event => {
    if (event.isComposing || event.defaultPrevented) return
    if (event.key === 'Escape') {
      event.preventDefault()
      if (!preview.close(true)) modal.close()
    } else if (event.target === question && event.key === 'Enter') {
      event.preventDefault()
      void submit()
    } else if (['ArrowUp', 'ArrowDown'].includes(event.key)) {
      const rows = [...output.querySelectorAll('.answer-citation,.answer-related,.answer-history-open')]
      if (view === 'ask') rows.unshift(question)
      const i = rows.indexOf(event.target)
      if (i < 0 || rows.length === 1) return
      event.preventDefault()
      rows[(i + (event.key === 'ArrowUp' ? -1 : 1) + rows.length) % rows.length].focus()
    }
  })
  function refresh() {
    if (view === 'history') {
      if (document.hidden) clear()
      else void loadHistory()
      return
    }
    invalidate()
    if (view === 'entry') return
    void refreshSaving()
    // Keep the selected ID pinned across overlapping focus/visibility
    // refreshes. A disabled picker must never widen the request scope.
    void directories()
  }
  window.addEventListener('focus', refresh, { signal })
  document.addEventListener('visibilitychange', refresh, { signal })
  for (const name of ['popstate', 'hashchange', 'pagehide']) window.addEventListener(name, () => modal.close(), { signal })
  modal.addEventListener('close', () => {
    events.abort()
    checking?.abort()
    loading?.abort()
    clear()
    question.value = ''
  })
  clear()
  void refreshSaving()
  void directories()
  question.focus({ preventScroll: true })
}
