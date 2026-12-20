import { api, button, dialog, element as e, field, input } from './dom.js'
import { t, locale } from './i18n.js'

const kinds = { helpful: t('有帮助'), outdated: t('已过时'), incorrect: t('有错误'), unclear: t('看不懂') }
const statuses = { pending: t('待处理'), processing: t('处理中'), fixed: t('已修复'), declined: t('不采纳') }
const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })

// An open dialog is the only source of feedback requests. Recheck both
// pages and lists when a tab returns. Never let a late read or mutation
// restore notes after a newer check, navigation or loss of responsibility.
function feedbackDialog(path, active, render) {
  const status = e('div', { role: 'status' }, t('正在加载…'))
  const content = e('div', { class: 'feedback-content' })
  const modal = dialog(t('内容反馈'), [status, content])
  modal.classList.add('page-feedback')
  const events = new AbortController()
  const { signal } = events
  const cursors = []
  let generation = 0
  let snapshot
  let saving = false
  const alive = () => modal.open && active()
  function close() {
    content.replaceChildren()
    modal.close()
  }
  function fail(error) {
    if ([401, 403, 404].includes(error.status)) return close()
    snapshot = undefined
    content.replaceChildren()
    status.replaceChildren(error.message, button(t('重试'), () => load()))
  }
  async function save(endpoint, method, body) {
    if (saving || !alive()) return
    saving = true
    const current = ++generation
    content.inert = true
    status.textContent = t('正在保存')
    try {
      const saved = await api(endpoint, { method, body, signal })
      if (!alive() || generation !== current) return
      if (method === 'POST') cursors.length = 0
      await load(method === 'POST' ? t('反馈已提交') : t('处理结果已保存'), saved.id)
    } catch (error) {
      if (!alive() || generation !== current) return
      if (error.status === 409) await load(error.message)
      else if (error.status === 400) status.textContent = error.message
      else fail(error)
    } finally {
      saving = false
      content.inert = false
    }
  }
  async function load(message = '', savedID) {
    if (!alive()) return close()
    const current = ++generation
    if (document.hidden) {
      content.hidden = true
      return
    }
    const cursor = cursors.at(-1)
    try {
      const data = await api(path() + (cursor ? '&cursor=' + cursor : ''), { signal })
      if (generation !== current || !modal.open) return
      if (!active()) return close()
      const key = JSON.stringify(data)
      if (snapshot !== key || savedID) {
        snapshot = key
        const controls = []
        if (cursor) controls.push(button(t('上一页'), () => { cursors.pop(); return load() }))
        if (data.next) controls.push(button(t('下一页'), () => { cursors.push(data.next); return load() }))
        content.replaceChildren(...render(data, { save, close, reset, cursor }), ...controls)
      }
      content.hidden = false
      status.textContent = message
    } catch (error) {
      if (generation === current && modal.open) fail(error)
    }
  }
  function reset() {
    snapshot = undefined
    cursors.length = 0
    return load()
  }
  function recheck() { void load() }
  window.addEventListener('focus', recheck, { signal })
  window.addEventListener('popstate', close, { signal })
  document.addEventListener('visibilitychange', recheck, { signal })
  const timer = setInterval(recheck, 30000)
  modal.addEventListener('close', () => {
    clearInterval(timer)
    events.abort()
  }, { once: true })
  return load()
}

function actions(...items) {
  return e('div', { class: 'feedback-actions' }, items)
}

function compose(block, submit) {
  const note = e('textarea', { name: 'note', rows: 3, maxlength: 500 })
  const detail = field(t('补充说明（可选，最多 500 字）'), note)
  detail.hidden = true
  let selected
  const send = button(t('提交反馈'), () => submit({ kind: selected, block, note: selected === 'helpful' ? '' : note.value }),
    { class: 'primary', disabled: true })
  const choices = Object.entries(kinds).filter(([key]) => !block || key !== 'helpful').map(([key, label]) =>
    button(label, () => {
      selected = key
      detail.hidden = key === 'helpful'
      send.disabled = false
      for (const choice of choices) choice.setAttribute('aria-pressed', String(choice.value === key))
      if (!detail.hidden) note.focus()
    }, { 'aria-pressed': 'false', value: key }))
  return e('section', {}, e('strong', {}, block ? t('反馈此段') : t('这篇文档对你有帮助吗？')),
    actions(choices), detail, actions(send))
}

function summary(item) {
  return e('div', { class: 'feedback-summary' },
    e('strong', {}, kinds[item.kind]),
    item.status === 'helpful' ? null : e('span', {}, statuses[item.status]),
    e('small', {}, t`版本 ${item.source}`, item.changed ? ' · ' + t('原文已变更') : ''),
    e('small', {}, when.format(item.created * 1000)))
}

function handle(item, current, update) {
  const result = e('textarea', { name: 'result', rows: 2, maxlength: 500 }, item.result || '')
  const link = input('link', { type: 'checkbox' })
  const submit = status => update({ id: item.id, revision: item.revision, result: result.value, status, link: status !== 'processing' && link.checked })
  return e('section', {}, field(t('处理说明（可选，最多 500 字）'), result),
    e('label', { class: 'check-line' }, link, t`关联当前正式版本 ${current}`),
    actions(item.status === 'pending' ? button(t('开始处理'), () => submit('processing')) : null,
      button(t('不采纳'), () => submit('declined')),
      button(t('标为已修复'), () => submit('fixed'), { class: 'primary' })))
}

export function showPageFeedback({ page, userId, block, id, active, locate, history }) {
  const endpoint = '/api/pages/' + page.id + '/feedback'
  const path = () => endpoint + '?userId=' + userId + (id ? '&id=' + id : '')
  return feedbackDialog(path, active, ({ items, current, epoch, canSubmit }, { save, close, cursor }) => {
    const matches = current === page.revision && epoch === page.epoch
    const send = (method, data) => save(endpoint, method, { ...data, userId, current, epoch })
    const nodes = [e('strong', {}, page.title, ' · ', t`版本 ${current}`)]
    if (!matches) nodes.push(e('p', { role: 'alert' }, t('正式版本已变化，请重新打开页面。')))
    else if (!id && !cursor && canSubmit) nodes.push(compose(block, data => send('POST', data)))
    for (const item of items) {
      const report = e('section', { class: 'feedback-item' }, summary(item),
        item.note ? e('p', {}, item.note) : null,
        actions(item.block ? button(t('定位段落'), () => { close(); locate(item.block) }) : null,
          item.historyId ? button(t('查看历史'), () => { close(); return history(item.historyId) }) : null))
      if (item.canHandle && matches) report.append(handle(item, current, data => send('PUT', data)))
      else if (item.result) report.append(e('strong', {}, t('处理说明')), e('p', {}, item.result))
      if (item.published != null) report.append(e('small', {}, t`关联正式版本 ${item.published}`))
      nodes.push(report)
    }
    return nodes
  })
}

export function showFeedbackWork(space, userId, active, open) {
  let status = ''
  const path = () => '/api/spaces/' + space.id + '/feedback?userId=' + userId + '&status=' + status
  return feedbackDialog(path, active, ({ items }, { reset, close }) => {
    const filters = Object.entries({ '': t('未解决'), ...statuses }).map(([value, name]) =>
      button(name, () => { status = value; return reset() }, { 'aria-pressed': String(status === value) }))
    const rows = items.map(item => e('section', { class: 'feedback-item' },
      button(item.title, () => { close(); return open(item) }, { class: 'feedback-page' }),
      summary(item), item.note ? e('p', {}, item.note) : null))
    return [e('strong', {}, space.name), actions(filters), ...(rows.length ? rows : [e('p', {}, t('暂无符合条件的反馈'))])]
  })
}
