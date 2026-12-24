import { t } from './i18n.js'
import { api, button, dialog, element as e, input, notice, sessionScope, workspaceScope, pageTitle } from './dom.js'
import { select } from './select.js'
import { icon } from './icons.js'
import { attachmentListPreview } from './attachments.js'
import { matchLocation } from './attachment-matches.js'
import { verificationLabel } from './page-verification.js'
import { displayedAnswer, historyList, historyPath } from './answer-history.js'
import { externalDisclosure } from './external-answers.js'
import './local-answers.css'

// A submitted preference change or deletion outlives the dialog. A newly
// opened question in this tab must also wait for that write to settle.
let historyWrite

const labels = {
  memberDisabled: t('空间管理员已禁用你在相关空间的 AI 问答。'),
  memberBudget: t('你在相关空间的今日 AI 额度已用完。'),
  spaceBudget: t('相关空间的今日 AI 额度已用完。'),
  budget: t('工作区今日 AI 额度已用完，仍可查看相关资料。'),
  answer: t('根据以下原文回答'),
  conflict: t('资料存在分歧，请对照原文。'),
  unknown: t('现有资料无法确认。'),
  stale: t('来源或权限已变更，请重新提问。'),
  unavailable: t('问答服务不可用，仍可查看相关资料。'),
  timeout: t('问答服务响应超时，仍可查看相关资料。'),
}

function directoryChoices(pages) {
  const tree = new Map(pages.filter(page => !page.archivedAt && !page.deleted).map(page => [page.id, page]))
  return [...tree.values()].map(page => {
    const path = [pageTitle(page.title)]
    const seen = new Set([page.id])
    for (let p = tree.get(page.parent); p && !seen.has(p.id); p = tree.get(p.parent)) {
      path.unshift(pageTitle(p.title))
      seen.add(p.id)
    }
    return [page.id, path.join(' › ')]
  })
}

export function showLocalAnswers({ user, spaces, space, directory: initialDirectory, query, fromSearch, search, open, external, externalEmbeddings }) {
  const currentSession = session => sessionScope(session) === workspaceScope && (external ? session.externalAnswers : session.localAnswers)
  if (external && !space) space = null
  const names = new Map(spaces.map(item => [item.id, item.name]))
  const question = input('question', {
    type: 'search', value: query, 'aria-label': t('问题'), placeholder: t('向知识库提问'),
    autocomplete: 'off', spellcheck: 'false', maxlength: 512, autofocus: true,
  })
  const spaceChoices = external ? [...names] : [[0, t('全部空间')], ...names]
  if (space === null) spaceChoices.unshift(['', t('选择空间')])
  const scope = select('space', spaceChoices, { 'aria-label': t('空间') })
  scope.value = space ?? ''
  const rangeHint = e('small', { role: 'alert', hidden: true }, t('原搜索范围包含多项，请重新选择提问范围。'))
  const directory = select('directory', [], { 'aria-label': t('限定目录') })
  const expired = input('includeExpired', { type: 'checkbox' })
  const run = button([e('span', {}, t('提交问题')), icon('forward')], submit,
    { class: 'primary', 'aria-label': t('提交问题'), title: t('提交问题') })
  const status = e('strong', { class: 'answer-status', role: 'status' })
  const output = e('div', { class: 'answer-output' })
  const context = e('div', { class: 'answer-context', hidden: true })
  const viewport = e('section', { class: 'document-search-viewport', 'aria-label': t('问答内容') },
    context, status, output, welcome())
  const preview = attachmentListPreview({ viewport, onUnavailable: invalidate })
  const saving = e('span')
  let synthesize = true
  let draftingFollowUp = false
  let previousQuestions = []
  const synthesis = button(t('综合回答'), () => setMode(true), { 'aria-pressed': 'true' })
  const excerpts = button(t('原文摘录'), () => setMode(false), { 'aria-pressed': 'false' })
  const selection = () => ({ user, space: Number(scope.value), directory: directoryID, includeExpired: expired.checked })
  const delivery = external ? externalDisclosure({ selection, updateSubmit, clear() { resetContext(); clear() } }) : null
  const composer = e('div', { class: 'answer-composer' },
    e('div', { class: 'answer-actions' }, icon('ask'), question, run))
  const options = e('aside', { class: 'answer-options', 'aria-label': t('问答设置') },
    e('section', { class: 'answer-scope' },
      e('h3', {}, icon('layers'), t('检索范围')), scope, directory, rangeHint,
      e('label', { class: 'check-line' }, expired, t('纳入已过期的资料'))),
    e('section', { class: 'answer-settings' },
      e('h3', {}, icon('settings'), t('回答方式')),
      e('div', { class: 'answer-mode' }, synthesis, excerpts),
      e('small', { class: 'answer-mode-hint' }, t('综合回答会整理要点并标注出处。原文摘录只显示匹配的文档片段。'))),
    e('section', { class: 'answer-privacy' },
      e('small', {}, icon('shield'), e('span', {}, external ? t('提问时，下方服务会收到问题、追问带入的先前问题，以及可导出的正式资料标题、匹配片段和复核状态。附件另需下载权限。') : t('仅检索已允许 AI 的空间。问题和可访问的资料片段将发送给工作区信任的问答服务。'))),
      delivery?.panel, e('small', {}, icon('clock'), saving)))
  const action = (glyph, label, handler) => button([icon(glyph), e('span', {}, label)], handler, { 'aria-label': label, title: label })
  const openSearch = () => { modal.close(); search() }
  const goBack = action('back', fromSearch ? t('返回搜索') : t('返回'), fromSearch ? openSearch : () => modal.close())
  const history = action('clock', t('个人历史'), () => loadHistory())
  const start = action('plus', t('新问题'), () => {
    resetContext()
    question.value = ''
    clear()
    question.focus({ preventScroll: true })
  })
  const ask = action('back', t('返回提问'), () => {
    changeView('ask')
    question.focus({ preventScroll: true })
    void directories()
    void refreshSaving()
  })
  const actions = [start, history]
  if (!fromSearch) actions.push(action('search', t('搜索文档'), openSearch))
  const navigation = e('nav', { class: 'answer-navigation' }, actions)
  viewport.prepend(options)
  const modal = dialog(t('知识库问答'), [composer, viewport])
  modal.classList.add('document-search-dialog', 'local-answers')
  const header = modal.querySelector('header')
  const title = header.querySelector('h2')
  header.replaceChildren(goBack, title, navigation)
  modal.dataset.view = 'ask'
  let pending, loading, checking, displayed, writeError
  let view = 'ask'
  const cursors = []
  let directoryID = initialDirectory
  const events = new AbortController()
  const { signal } = events

  function welcome() {
    const example = (glyph, label, text) => button([
      icon(glyph), e('strong', {}, label), e('span', {}, text),
    ], () => {
      const slot = text.indexOf('…')
      const topic = question.value.trim() || '…'
      const draft = text.replace('…', () => topic)
      if (draft.length <= question.maxLength) {
        question.value = draft
        question.dispatchEvent(new Event('input'))
        if (slot >= 0) question.setSelectionRange(slot, slot + topic.length)
      }
      question.focus({ preventScroll: true })
    })
    return e('section', { class: 'answer-welcome' },
      e('div', { class: 'answer-art', 'aria-hidden': 'true' }),
      e('h3', {}, t('想了解什么？')),
      e('p', {}, t('输入问题，或选择一种提问方式补充内容。')),
      e('div', { class: 'answer-starters' },
        example('list', t('查找步骤'), t('如何完成…？')),
        example('table', t('对比方案'), t('…有哪些区别？')),
        example('layers', t('总结要点'), t('请总结…的要点。'))))
  }

  function resetContext() {
    previousQuestions = []
    context.hidden = true
    context.replaceChildren()
    question.placeholder = t('向知识库提问')
  }

  function setMode(enabled) {
    if (synthesize === enabled) return
    synthesize = enabled
    synthesis.setAttribute('aria-pressed', String(enabled))
    excerpts.setAttribute('aria-pressed', String(!enabled))
    resetContext()
    clear()
  }

  function thread(questions) {
    return e('details', {}, e('summary', {}, t`本次带入 ${questions.length} 个先前问题`),
      e('ol', {}, questions.map(text => e('li', {}, text))))
  }

  function followUp() {
    previousQuestions = [...previousQuestions, question.value.trim()].slice(-3)
    question.value = ''
    question.placeholder = t('继续追问')
    // The previous answer remains readable and permission-checked while
    // drafting. Submission clears it and retrieves fresh evidence.
    draftingFollowUp = true
    preview.close()
    output.querySelector('.answer-follow')?.remove()
    context.hidden = false
    context.replaceChildren(thread(previousQuestions))
    viewport.scrollTop = 0
    updateSubmit()
    question.focus({ preventScroll: true })
  }

  function clear() {
    draftingFollowUp = false
    pending?.abort()
    pending = null
    ask.disabled = Boolean(historyWrite)
    displayed?.close()
    displayed = null
    preview.close()
    output.replaceChildren()
    status.textContent = ''
    status.classList.remove('checking')
    viewport.scrollTop = 0
    rangeHint.hidden = Boolean(scope.value) && directoryID !== null
    updateSubmit()
  }

  function updateSubmit() {
    run.disabled = Boolean(pending || historyWrite || !rangeHint.hidden || !question.value.trim() || delivery && !delivery.disclosure)
  }

  function invalidate(checkPolicy = true) {
    const hadResults = Boolean(pending || status.textContent)
    resetContext()
    clear()
    if (hadResults) status.textContent = labels.stale
    if (view === 'ask' && checkPolicy) void delivery?.load()
  }

  function changeView(next) {
    resetContext()
    clear()
    checking?.abort()
    loading?.abort()
    delivery?.suspend()
    view = next
    modal.dataset.view = view
    header.replaceChildren(view === 'ask' ? goBack : ask, title, navigation)
    if (view === 'ask') {
      viewport.before(composer)
      viewport.prepend(options)
      navigation.replaceChildren(...actions)
      cursors.length = 0
    } else {
      options.remove()
      composer.remove()
      navigation.replaceChildren()
      if (view === 'entry') navigation.append(history)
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
    checkingSources()
    try {
      const entry = await api(historyPath + '/' + id, { signal })
      if (!modal.open || document.hidden || signal.aborted) return
      if (entry.stale || entry.scope?.user !== user) return invalidate()
      const session = await api('/api/session', { signal })
      if (!modal.open || document.hidden || signal.aborted) return
      if (!currentSession(session)) return modal.close()
      displayed = displayedAnswer(entry.result, entry.scope, invalidate)
      const ok = await displayed.check()
      if (!modal.open || document.hidden || signal.aborted) return
      if (!ok) return invalidate()
      if (entry.previousQuestions?.length) output.append(thread(entry.previousQuestions))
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
    void delivery?.load()
    const id = Number(scope.value)
    directory.hidden = !id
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

  function sourceRow(source, primary, range, number) {
    const file = source.attachment
    const location = matchLocation(source.match)
    const label = [
      e('span', { class: 'answer-source-title' },
        number ? e('span', { class: 'answer-number' }, number) : icon(file ? 'clip' : 'file'),
        e('strong', {}, file?.name || pageTitle(source.title)), icon('chevronRight')),
      e('span', { class: 'answer-quote' }, source.quote),
      e('span', { class: 'answer-reference' },
        [names.get(source.space), file && pageTitle(source.title), t`版本 ${source.revision}`, location].filter(Boolean).join(' · ')),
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
      page: source.match.page, line: source.match.line, quote: source.quote,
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

  function checkingSources() {
    status.classList.add('checking')
    status.textContent = t('正在核对资料…')
  }

  function render(result, range) {
    status.classList.remove('checking')
    status.textContent = labels[result.status]
    const generated = result.points?.length > 0
    const rows = result.citations.map((source, index) => sourceRow(source, true, range, generated ? index + 1 : null))
    if (generated) {
      if (result.status === 'answer') status.textContent = t('AI 综合回答')
      const answer = e('div', { class: 'answer-synthesis' })
      for (const point of result.points) {
        const links = point.ids.map(id => {
          const source = result.citations[id - 1]
          return button(`[${id}]`, () => rows[id - 1].querySelector('.answer-citation').click(),
            { title: source.attachment?.name || pageTitle(source.title), 'aria-label': t`查看出处 ${id}` })
        })
        answer.append(e('p', {}, point.text, ' ', links))
      }
      output.append(answer, e('small', { class: 'answer-caution' }, t('AI 生成的内容可能有误，请对照原文。')))
    }
    if (view === 'ask' && synthesize && rows.length) {
      output.append(button([icon('comment'), t('继续追问')], followUp, { class: 'answer-follow' }))
    }
    if (generated) output.append(e('h3', {}, t('原文出处')))
    if (rows.length) output.append(e('ol', { class: 'document-search-results' }, rows))
    if (result.related.length) output.append(e('h3', {}, t('相关资料')),
      e('ul', { class: 'document-search-results' }, result.related.map(source => sourceRow(source, false, range))))
    displayed.schedule()
  }

  function confirmQuery(service, signal) {
    return new Promise(resolve => {
      const address = (service.plainHTTP ? 'http://' : 'https://') + service.host
      const popup = dialog(t('确认问题接收方'), e('section', { class: 'answer-external' },
        e('strong', {}, service.name === service.host ? address : service.name + ' · ' + address),
        e('p', {}, t('为查找相关资料，可将本次问题及带入的先前问题发送给上述服务。此步骤不发送文档。')),
        service.plainHTTP ? e('strong', {}, t('HTTP 明文传输，问题未加密。')) : null,
        external ? t('已确认的问答服务仍会在找到资料后收到问题和匹配片段。') : null,
        e('div', { class: 'answer-permissions' },
          button(t('允许本次发送'), () => { resolve(true); popup.close() }, { class: 'primary' }),
          button(t('跳过此服务并继续提问'), () => { resolve(false); popup.close() }))))
      const cancel = () => popup.close()
      signal.addEventListener('abort', cancel, { once: true })
      popup.addEventListener('close', () => {
        signal.removeEventListener('abort', cancel)
        resolve(null)
      })
    })
  }

  async function submit() {
    if (view !== 'ask' || pending || historyWrite || delivery && !delivery.disclosure || !modal.open || !scope.value || directoryID === null || !question.value.trim() || document.hidden) return
    clear()
    const request = pending = new AbortController()
    run.disabled = true
    checkingSources()
    const range = selection()
    if (delivery) range.disclosure = delivery.disclosure
    const body = { ...range, question: question.value.trim() }
    if (synthesize) body.synthesize = true
    if (previousQuestions.length) body.previousQuestions = previousQuestions
    const active = () => modal.open && !document.hidden && !request.signal.aborted
    try {
      if (externalEmbeddings && body.space) {
        const preview = await api('/api/search/ask/embeddings', { method: 'POST', body, signal: request.signal }).catch(() => null)
        if (!active()) return
        if (preview?.consent) {
          const allowed = await confirmQuery(preview, request.signal)
          if (!active() || allowed === null) {
            if (active()) status.textContent = ''
            return
          }
          if (allowed) body.vectorConsent = preview.consent
        }
      }
      const result = await api('/api/search/ask', { method: 'POST', body, signal: request.signal })
      if (!active()) return
      // An intervening login can replace the cookie while inference runs.
      const session = await api('/api/session', { signal: request.signal })
      if (!active()) return
      if (!currentSession(session)) return modal.close()
      displayed = displayedAnswer(result, range, invalidate)
      render(result, range)
      if (result.status === 'stale') void delivery?.load()
    } catch (error) {
      if (!active()) return
      if (error.status === 401 || error.status === 404) return modal.close()
      status.textContent = error.status === 429 ? t('请求过于频繁，请稍后重试') : labels.unavailable
    } finally {
      if (pending === request) {
        status.classList.remove('checking')
        pending = null
        updateSubmit()
      }
    }
  }

  question.addEventListener('input', () => draftingFollowUp ? updateSubmit() : clear())
  scope.addEventListener('change', () => {
    resetContext()
    directoryID = Number(scope.value) && initialDirectory === null ? null : 0
    clear()
    void directories()
  })
  directory.addEventListener('change', () => {
    resetContext()
    directoryID = directory.value === '' ? null : Number(directory.value)
    clear()
    void delivery?.load()
  })
  expired.addEventListener('change', () => {
    resetContext()
    clear()
    void delivery?.load()
  })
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
    invalidate(false)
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
    delivery?.reset()
    clear()
    question.value = ''
  })
  clear()
  void refreshSaving()
  void directories()
  question.focus({ preventScroll: true })
}
