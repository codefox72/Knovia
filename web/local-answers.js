import { t } from './i18n.js'
import { api, button, dialog, element as e, input, sessionScope, workspaceScope } from './dom.js'
import { select } from './select.js'
import { attachmentListPreview } from './attachments.js'
import { matchLocation } from './attachment-matches.js'
import { verificationLabel } from './page-verification.js'
import './local-answers.css'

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

export function showLocalAnswers({ user, spaces, space, query, back, open }) {
  const names = new Map(spaces.map(item => [item.id, item.name]))
  const question = input('question', {
    type: 'search', value: query, 'aria-label': t('问题'), placeholder: t('向知识库提问'),
    autocomplete: 'off', spellcheck: 'false', maxlength: 512, autofocus: true,
  })
  const scope = select('space', [[0, t('全部空间')], ...names], { 'aria-label': t('空间') })
  scope.value = space
  const directory = select('directory', [], { 'aria-label': t('限定目录') })
  const expired = input('includeExpired', { type: 'checkbox' })
  const run = button(t('提交问题'), submit, { class: 'primary' })
  const goBack = button(t('返回搜索'), () => { modal.close(); back() })
  const status = e('strong', { role: 'status' })
  const output = e('div')
  const viewport = e('section', { class: 'document-search-viewport' }, status, output)
  const preview = attachmentListPreview({ viewport, onUnavailable: invalidate })
  const modal = dialog(t('知识库问答'), [
    e('div', { class: 'answer-options' },
      e('small', {}, t('仅将问题与可访问的正式资料片段交给本机模型。Knovia 不保存问答记录。')),
      e('div', { class: 'answer-scope' }, scope, directory),
      e('label', { class: 'check-line' }, expired, t('纳入已过期的资料')),
      e('div', { class: 'answer-actions' }, question, run)),
    viewport, e('footer', {}, goBack),
  ])
  modal.classList.add('document-search-dialog', 'local-answers')
  let pending, loading
  let directoryID = 0
  const events = new AbortController()
  const { signal } = events

  function clear() {
    pending?.abort()
    pending = null
    preview.close()
    output.replaceChildren()
    status.textContent = ''
    viewport.scrollTop = 0
    run.disabled = !question.value.trim()
  }

  function invalidate() {
    const hadResults = Boolean(pending || status.textContent)
    clear()
    if (hadResults) status.textContent = labels.stale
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
      directory.setChoices([[0, t('全部目录')], ...choices], directoryID)
    } catch {
      if (!request.signal.aborted && modal.open) modal.close()
    }
  }

  function sourceRow(source, primary) {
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
    const openPage = () => { modal.close(); return open(source) }
    const textMatch = file && {
      page: source.match.page,
      note: () => e('div', { class: 'attachment-match' }, e('strong', {}, location), e('span', {}, source.quote),
        e('small', {}, t('如未自动定位，请在预览中查找高亮文字。'))),
    }
    return e('li', {}, file ? preview.fileButton(file, { label, attrs, textMatch, openPage }) : button(label, openPage, attrs))
  }

  async function submit() {
    if (pending || !modal.open || !question.value.trim() || document.hidden) return
    clear()
    const request = pending = new AbortController()
    run.disabled = true
    status.textContent = t('正在核对资料…')
    const body = { user, question: question.value.trim(), space: Number(scope.value),
      directory: directoryID, includeExpired: expired.checked }
    const active = () => modal.open && !document.hidden && !request.signal.aborted
    try {
      const result = await api('/api/search/ask', { method: 'POST', body, signal: request.signal })
      if (!active()) return
      // An intervening login can replace the cookie while inference runs.
      const session = await api('/api/session', { signal: request.signal })
      if (!active()) return
      if (sessionScope(session) !== workspaceScope || !session.localAnswers) return modal.close()
      status.textContent = labels[result.status]
      if (result.citations.length) output.append(e('ol', { class: 'document-search-results' },
        result.citations.map(source => sourceRow(source, true))))
      if (result.related.length) output.append(e('h3', {}, t('相关资料')),
        e('ul', { class: 'document-search-results' }, result.related.map(source => sourceRow(source, false))))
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
  scope.addEventListener('change', () => { directoryID = 0; clear(); void directories() })
  directory.addEventListener('change', () => { directoryID = Number(directory.value); clear() })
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
      const rows = [question, ...output.querySelectorAll('.answer-citation,.answer-related')]
      const i = rows.indexOf(event.target)
      if (i < 0 || rows.length === 1) return
      event.preventDefault()
      rows[(i + (event.key === 'ArrowUp' ? -1 : 1) + rows.length) % rows.length].focus()
    }
  })
  function refresh() {
    invalidate()
    // Keep the selected ID pinned across overlapping focus/visibility
    // refreshes. A disabled picker must never widen the request scope.
    void directories()
  }
  window.addEventListener('focus', refresh, { signal })
  document.addEventListener('visibilitychange', refresh, { signal })
  for (const name of ['popstate', 'hashchange', 'pagehide']) window.addEventListener(name, () => modal.close(), { signal })
  modal.addEventListener('close', () => {
    events.abort()
    loading?.abort()
    clear()
    question.value = ''
  })
  clear()
  void directories()
  question.focus({ preventScroll: true })
}
