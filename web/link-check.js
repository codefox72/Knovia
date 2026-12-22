import { api, appPath, button, element as e, pageTitle } from './dom.js'
import { t, locale } from './i18n.js'
import './link-check.css'

const reasons = {
  trash: t('页面已移入回收站'), deleted: t('页面已删除'),
  missingAnchor: t('目标段落已移除'), missingAttachment: t('附件缺失'),
  unavailable: t('目标暂不可用'), invalidURL: t('网页地址格式有误'),
  unreadable: t('无法检查正文'), archived: t('目标已归档，仍可阅读'),
}
const kinds = { page: t('页面链接'), anchor: t('段落链接'), attachment: t('附件'), web: t('网页链接') }
const date = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })

function render(item) {
  const params = new URLSearchParams({ page: item.id })
  if (item.block) params.set('block', item.block)
  const link = e('a', { href: appPath('/?' + params), target: '_blank', rel: 'noopener' }, pageTitle(item.title) + ' #' + item.id)
  const info = [t`正式版本 ${item.revision}`, kinds[item.kind], item.position ? t`第 ${item.position} 处引用` : '']
  return e('li', {}, link, e('span', {}, reasons[item.reason]), e('small', {}, info.filter(Boolean).join(' · ')))
}

// Keep only the current batch in the DOM. Previous batches are revisited
// by cursor so permissions, formal versions and target states are checked again.
export function linkCheck(space, userId, modal, listing, signal, refresh) {
  const path = '/api/spaces/' + space.id + '/link-check?userId=' + userId
  const launch = button(t('失效链接巡检'), () => open())
  let scope = ''
  function open(source) {
    scope = source ? '&source=' + source : ''
    listing.hidden = true
    panel.hidden = false
    heading.focus()
    return load([''])
  }
  const back = button(t('返回列表'), () => {
    request?.abort()
    stopPolling()
    panel.hidden = true
    listing.hidden = false
    rows.replaceChildren()
    status.textContent = ''
    launch.focus()
    return refresh()
  })
  const heading = e('h3', { tabindex: -1 }, t('失效链接巡检'))
  const status = e('p', { role: 'status' })
  const rows = e('ul')
  const previous = button(t('上一批'), () => load(cursors.slice(0, -1)))
  const retry = button(t('复查本批'), () => load(cursors))
  const next = button(t('继续检查'), () => load([...cursors, more]), { class: 'primary' })
  const start = button(t('从头检查'), () => load(['']))
  const actions = e('div', { class: 'link-check-actions' }, previous, retry, next, start)
  const schedule = button(t('后台复查全空间'), () => updateJob(true))
  const progress = e('span', { 'aria-live': 'polite' })
  const panel = e('section', { class: 'link-check', hidden: true, 'aria-label': t('失效链接巡检') },
    e('div', { class: 'link-check-actions' }, heading, back),
    e('p', {}, t('仅检查正式内容。网页只校验地址格式，不访问外站。点击来源在新标签页编辑，保存或发布后复查。')),
    e('div', { class: 'link-check-actions' }, schedule, progress),
    status, actions, rows)
  let cursors, more, request
  let poll, job
  function stopPolling() {
    clearTimeout(poll)
    job?.abort()
    job = null
    progress.textContent = ''
    schedule.disabled = false
  }
  function showJob(data) {
    clearTimeout(poll)
    const active = ['queued', 'running'].includes(data?.status)
    schedule.disabled = active
    if (data?.status === 'incomplete') {
      progress.textContent = t('部分正文暂时无法读取，后台将自动重试。')
      poll = setTimeout(() => updateJob(false), 5000)
    } else if (active) {
      progress.textContent = t('将在空闲时分批复查，可以关闭此窗口。')
      poll = setTimeout(() => updateJob(false), 1500)
    } else {
      progress.textContent = data?.status === 'done' ? t('全空间复查完成') + ' · ' + date.format(data.checkedAt * 1000) : ''
    }
  }
  async function updateJob(start) {
    stopPolling()
    const current = job = new AbortController()
    schedule.disabled = true
    try {
      const data = await api(path + (start ? '' : '&status=1'), {
        ...(start ? { method: 'POST', body: {} } : {}), signal: current.signal,
      })
      if (modal.open && !current.signal.aborted) showJob(data)
    } catch (error) {
      if (current.signal.aborted) return
      if ([401, 403, 404].includes(error.status)) modal.close()
      else {
        schedule.disabled = false
        progress.textContent = error.message
      }
    }
  }
  signal.addEventListener('abort', () => {
    request?.abort()
    stopPolling()
  }, { once: true })
  async function load(stack) {
    request?.abort()
    const current = request = new AbortController()
    const active = () => modal.open && !current.signal.aborted
    cursors = stack
    const cursor = cursors.at(-1)
    rows.replaceChildren()
    status.textContent = t('正在检查页面…')
    previous.hidden = start.hidden = !cursor
    next.hidden = true
    actions.inert = true
    try {
      const result = await api(path + scope + (cursor ? '&cursor=' + encodeURIComponent(cursor) : ''), { signal: current.signal })
      if (!active()) return
      if (!job) showJob(result.progress)
      more = result.next
      next.hidden = !more
      const info = t`第 ${cursors.length} 批 · 完成页数 ${result.pages} · 已查引用 ${result.references}`
      status.textContent = [info, date.format(result.checkedAt * 1000), more ? t('仍有内容待检查') : t('已检查至末尾')].join(' · ')
      rows.replaceChildren(...result.items.map(render))
      if (!result.items.length) status.append(e('strong', {}, t('本批未发现链接问题')))
    } catch (error) {
      if (!active()) return
      if ([401, 403, 404].includes(error.status)) modal.close()
      else status.textContent = error.message
    } finally {
      if (active()) actions.inert = false
    }
  }
  return { launch, panel, open }
}
