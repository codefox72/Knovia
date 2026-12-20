import { t, locale } from './i18n.js'
import { element as e, input } from './dom.js'
import { select } from './select.js'

const stamp = new Intl.DateTimeFormat(locale, {
  year: 'numeric', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit', second: '2-digit', timeZoneName: 'shortOffset',
})

export const expiryTime = seconds => stamp.format(seconds * 1000)
export const expiryLabel = seconds => seconds ? t`${expiryTime(seconds)} 到期` : t('永久有效')

// Deadlines can exceed the signed 32-bit timeout limit. Only wake a mounted
// panel when its status can change, with no periodic network requests.
export function atExpiry(seconds, refresh) {
  let timer
  function schedule() {
    const left = seconds * 1000 - Date.now()
    if (left > 0) timer = setTimeout(schedule, Math.min(left, 2147483647))
    else refresh()
  }
  if (seconds && seconds * 1000 > Date.now()) schedule()
  return () => clearTimeout(timer)
}

// The server resolves relative durations when saving. Show an estimate here
// and the exact absolute deadline returned by the server after the save.
export function expiryPicker(record) {
  const choices = [['1', t('1 天')], ['7', t('7 天')], ['30', t('30 天')],
    ['custom', t('指定日期时间')], ['permanent', t('永久有效')]]
  if (record?.expiresAt) choices.unshift(['keep', t('保持当前期限')])
  const mode = select('expiry', choices, { 'aria-label': t('链接有效期') })
  mode.value = record ? (record.expiresAt ? 'keep' : 'permanent') : '7'
  const local = input('deadline', { type: 'datetime-local', 'aria-label': t('截止时间'), hidden: true })
  const summary = e('span', { class: 'share-help', 'aria-live': 'polite' })
  const node = e('div', { class: 'share-expiry' }, e('strong', {}, t('链接有效期')), mode, local, summary)
  function read() {
    const custom = mode.value === 'custom'
    local.hidden = local.disabled = !custom
    local.required = custom
    let at = record?.expiresAt || 0
    let options = {}
    const relative = Number(mode.value)
    if (relative) {
      at = Math.floor(Date.now() / 1000) + relative * 86400
      options = { expiresInDays: relative }
    } else if (mode.value === 'permanent') {
      at = 0
      if (!record || record.expiresAt) options = { expiresAt: 0 }
    } else if (custom) {
      const date = new Date(local.value)
      // Reject a missing local hour at the start of daylight saving time.
      if (!Number.isFinite(date.valueOf()) || date <= Date.now() ||
          new Date(date - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16) !== local.value) {
        summary.textContent = t`请选择未来时间（${stamp.resolvedOptions().timeZone}）`
        return { valid: false }
      }
      at = date.valueOf() / 1000
      options = { expiresAt: at }
    }
    summary.textContent = relative ? t`预计 ${expiryLabel(at)}` : expiryLabel(at)
    return { valid: true, changed: !!relative || at !== (record?.expiresAt || 0), options }
  }
  return { node, read }
}

export function shareStatusFilter() {
  return select('shareStatus', [['all', t('全部')], ['active', t('生效中')], ['pending', t('待授权')],
    ['soon', t('24 小时内到期')], ['expired', t('已到期')], ['paused', t('已暂停')]], { 'aria-label': t('分享状态') })
}

export function shareStatuses(record) {
  if (record.expired || (record.expiresAt && record.expiresAt * 1000 <= Date.now())) return { expired: t('已到期') }
  if (record.paused) return { paused: t('已暂停') }
  const statuses = { active: t('生效中') }
  if (record.pending) statuses.pending = t('待授权')
  if (record.expiresAt && record.expiresAt * 1000 <= Date.now() + 86400000) statuses.soon = t('24 小时内到期')
  return statuses
}
