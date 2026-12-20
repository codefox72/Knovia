import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, field, form, input, watchStatus } from './dom.js'
import { select } from './select.js'

const states = {
  off: t('未启用'), pending: t('待确认'), valid: t('有效'),
  soon: t('即将到期'), expired: t('已到期'), handover: t('待交接'),
}
const shortDate = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' })
const fullDate = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })
const period = days => days ? t`${days} 天` : t('不定期')
const labels = {
  assigned: t('你已成为文档负责人'), changed: t('正式内容已更新，请重新确认'),
  handover: t('文档负责人已失去资格，请改派'), soon: t('文档复核即将到期'), expired: t('文档复核已到期'),
}
export const verificationNotice = detail => labels[detail] || t('内容复核')

export function verificationLabel(v) {
  if (!v || v.status === 'off') return ''
  const date = v.confirmedAt && ['valid', 'soon'].includes(v.status) ? shortDate.format(v.confirmedAt * 1000) : ''
  return [t('内容复核'), states[v.status], date].filter(Boolean).join(' · ')
}

// Keep regular pages free of extra polling. Recheck the open drawer on
// focus even if verification was initially disabled.
watchStatus(async () => {
  const drawer = document.querySelector('.workspace-main .page-verification')
  if (drawer) return drawer.checkAccess()
  return document.querySelector('.workspace-main .verification-label:not([hidden])')?.checkAccess()
}, 30000)

// A different tab may enable an unconfigured page. Check on return only,
// never on initial render, page navigation or the periodic timer.
window.addEventListener('focus', () => {
  if (document.hidden || document.querySelector('.workspace-main .page-verification')) return
  void document.querySelector('.workspace-main .verification-label[hidden]')?.checkAccess()
})

export function verificationBadge(page, userId, toggleDetails, displayedRevision) {
  const node = button('', toggleDetails, { class: 'verification-label', hidden: true })
  let generation = 0
  function render(v) {
    generation++
    // A focus or details response can arrive before the matching page.
    // Do not put the new version's confirmation above the old content.
    if (v && v.status !== 'off' && v.current !== displayedRevision()) v = { status: 'pending' }
    node.textContent = verificationLabel(v)
    node.hidden = !node.textContent
    node.dataset.verification = v?.status || ''
  }
  node.checkAccess = async () => {
    const request = ++generation
    try {
      const v = await api(`/api/pages/${page.id}/verification?userId=${userId}`)
      if (node.isConnected && generation === request) render(v)
    } catch (error) {
      if ([401, 404].includes(error.status) && generation === request) render()
    }
  }
  render(page.verification)
  return { node, render }
}

export function verificationSection({ path, userId, row, refresh, onStatus, beforeConfirm, compare }) {
  const heading = t('内容复核')
  const details = e('dl')
  const actions = e('div', { class: 'verification-actions' })
  const error = e('div', { role: 'alert', class: 'page-details-status', hidden: true })
  const panel = e('section', { class: 'page-details-section page-verification', 'aria-label': heading, hidden: true },
    e('h3', {}, heading), details, actions, error)
  let modal, active, candidatesRequest, busy = false
  const endpoint = path + '/verification'
  panel.checkAccess = refresh

  function cancelCandidates() {
    candidatesRequest?.abort()
    candidatesRequest = undefined
  }

  function close() {
    cancelCandidates()
    if (modal?.open) modal.close()
  }

  function render(v) {
    cancelCandidates()
    if (modal?.open && (!v?.canManage || active?.revision !== v.revision)) close()
    if (JSON.stringify(active) === JSON.stringify(v)) return
    active = v
    onStatus(v)
    const enabled = v && v.status !== 'off'
    panel.hidden = !enabled && !v?.canManage
    actions.replaceChildren()
    details.replaceChildren()
    if (panel.hidden) return
    details.append(row(t('状态'), e('strong', { 'data-verification': v.status }, states[v.status])))
    if (enabled) {
      details.append(row(t('文档负责人'), v.ownerName || t('未记录')),
        row(t('复核周期'), v.date ? t('指定日期') : period(v.days)),
        row(t('正式版本'), t`版本 ${v.current}`))
      if (v.confirmedAt) {
        details.append(row(t('上次确认人'), v.confirmedBy || t('未记录')),
          row(t('确认时间'), fullDate.format(v.confirmedAt * 1000)),
          row(t('确认版本'), t`版本 ${v.confirmedRevision}`))
      }
      if (v.dueAt) details.append(row(t('下次复核'), v.date || fullDate.format(v.dueAt * 1000)))
      if (v.date && v.dueAt * 1000 <= Date.now()) actions.append(e('small', {}, t('指定日期已过，请空间管理员重新选择日期。')))
      if (v.status === 'pending' && v.historyId) actions.append(button(t('对比上次确认版本'), () => compare(v.historyId)))
      if (v.canConfirm) actions.append(button(t('确认内容有效'), () => change(v, { action: 'confirm', current: v.current }), { class: 'primary' }))
    }
    if (v.canManage) actions.append(button(t('设置复核'), configure, { 'aria-haspopup': 'dialog' }))
  }

  async function change(v, data, message = error) {
    if (busy) return
    busy = true
    message.hidden = true
    try {
      if (data.action === 'confirm' && !await beforeConfirm(v.current)) throw new Error(t('正式版本或复核计划已变化，请重新核对'))
      if (!panel.isConnected || (message !== error && !modal?.open)) return
      await api(endpoint, { method: 'PUT', body: { ...data, revision: v.revision, userId } })
      close()
      await refresh()
    } catch (failure) {
      if (failure.status !== 400) {
        close()
        await refresh()
        message = error
      }
      message.textContent = failure.message
      message.hidden = false
    } finally {
      busy = false
    }
  }

  async function configure() {
    if (!active?.canManage || busy) return
    error.hidden = true
    cancelCandidates()
    const request = candidatesRequest = new AbortController()
    let result
    try {
      result = await api(endpoint + '?candidates=1&userId=' + userId, { signal: request.signal })
    } catch (failure) {
      if (request.signal.aborted) return
      await refresh()
      throw failure
    }
    if (request.signal.aborted || !panel.isConnected || modal?.open || !result.canManage || !active?.canManage) return
    candidatesRequest = undefined
    const { candidates, ...v } = result
    render(v)
    const owner = select('ownerId', [['', t('选择负责人')], ...candidates.map(person => [person.id, `${person.name} (#${person.id})`])],
      { 'aria-label': t('文档负责人') })
    if (candidates.some(person => person.id === v.ownerId)) owner.value = v.ownerId
    const cycle = select('days', [...[0, 30, 90, 180, 365].map(days => [days, period(days)]), ['date', t('指定日期')]],
      { 'aria-label': t('复核周期') })
    cycle.value = v.date ? 'date' : v.days
    const date = input('date', { type: 'date', value: v.date })
    const fixed = field(t('指定日期'), date)
    function updateDate() {
      fixed.hidden = date.disabled = cycle.value !== 'date'
      date.required = !date.disabled
    }
    updateDate()
    cycle.addEventListener('change', updateDate)
    const message = e('div', { role: 'alert', hidden: true })
    const edit = form(() => {
      if (!owner.value) {
        message.textContent = t('选择负责人')
        message.hidden = false
        owner.focus()
        return
      }
      return change(v, { action: 'assign', ownerId: Number(owner.value), days: Number(cycle.value) || 0,
        date: date.disabled ? '' : date.value }, message)
    }, [field(t('文档负责人'), owner), field(t('复核周期'), cycle), fixed,
      e('small', {}, t('周期从确认时算起。指定日期按服务器当地时间零点到期。')), message], t('保存复核计划'))
    if (v.status !== 'off') edit.append(button(t('停用复核'), () => change(v, { action: 'disable' }, message)))
    modal = dialog(t('设置复核'), edit)
    modal.classList.add('verification-dialog')
  }
  return { panel, render, close, cancelCandidates }
}
