import { switchState } from './switch.js'
import { locale, t } from './i18n.js'
import { api, button, dialog, element as e, form } from './dom.js'

export const historyPath = '/api/search/ask/history'
const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' })

export function historyList({ enabled, items, next }, { user, previous, load, change, open, signal }) {
  const toggle = button(enabled ? t('停止保存') : t('开启历史记录'), () =>
    change({ method: 'PUT', body: { user, enabled: !enabled } }), { class: enabled ? '' : 'primary' })
  function clearAll() {
    const confirm = dialog(t('清空历史记录'), form(() => {
      confirm.close()
      return change({ method: 'DELETE' })
    }, [e('p', {}, t('将删除所有分页中的个人问答记录，无法撤销。'))], t('确认清空')))
    const close = () => confirm.close()
    signal.addEventListener('abort', close, { once: true })
    confirm.addEventListener('close', () => signal.removeEventListener('abort', close))
  }
  const intro = e('div', { class: 'answer-history-controls' },
    e('p', {}, t('个人历史'), ' · ', e('strong', {}, switchState(enabled))),
    e('p', {}, t('开启后，Knovia 仅为你保存最近 50 次提问的问题、范围、回答选段编号和来源标识。重开时会核对原文，无需再调用模型。停止保存会保留已有记录。')),
    e('p', {}, t('追问会一并保存带入的问题。重开记录时只显示核对后的原文，不保存 AI 生成的文字。')),
    toggle, items.length ? button(t('清空历史记录'), clearAll) : null)
  const list = e('ul', { class: 'answer-history-list' }, items.map(({ id, created }) => {
    const label = '#' + id + ' · ' + dateTime.format(created * 1000)
    return e('li', {},
      button(label, () => open(id), { class: 'answer-history-open', 'aria-label': t`打开记录 ${label}` }),
      button(t('删除记录'), () => change({ method: 'DELETE', id }), { 'aria-label': t`删除记录 ${label}` }))
  }))
  const pages = e('div', { class: 'answer-history-pages' },
    previous ? button(t('上一页'), () => load({ previous: true })) : null,
    next ? button(t('下一页'), () => load({ next })) : null)
  return e('div', { class: 'answer-history' }, intro, items.length ? list : e('p', {}, t('还没有问答记录。')), pages)
}

// Only opaque source references and identifiers travel back to Knovia.
// In particular, rechecking a visible answer never calls the model.
export function displayedAnswer(result, scope, invalidate) {
  const sources = new Map()
  for (const { id, attachment, reference } of [...result.citations, ...result.related]) {
    sources.set(reference, { id, file: attachment?.id, reference })
  }
  const body = result.historyId ? { scope, historyId: result.historyId } : { scope, sources: [...sources.values()] }
  const controller = new AbortController()
  const { signal } = controller
  let timer
  function close() {
    clearTimeout(timer)
    controller.abort()
  }
  async function check() {
    if (signal.aborted || document.hidden) return false
    const deadline = setTimeout(() => { if (!signal.aborted) invalidate() }, 6000)
    try {
      const { current } = await api('/api/search/ask/current', { method: 'POST', body, signal })
      return current === true && !signal.aborted && !document.hidden
    } catch {
      return false
    } finally {
      clearTimeout(deadline)
    }
  }
  async function poll() {
    const ok = await check()
    if (signal.aborted) return
    if (!ok) return invalidate()
    schedule()
  }
  function schedule() {
    if (!signal.aborted && (sources.size || result.historyId)) timer = setTimeout(poll, 5000)
  }
  return { check, close, schedule, signal }
}
