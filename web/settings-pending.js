import { api, button, element as e, watchStatus } from './dom.js'
import { icon } from './icons.js'
import { t } from './i18n.js'

let user, snapshot = {}, request

export function watchPending(id) {
  user = id
  watchStatus(refreshPending, 30000)
  void refreshPending()
}

export async function refreshPending() {
  if (!user || document.hidden) return
  request?.abort()
  const current = request = new AbortController()
  try {
    const data = await api('/api/dashboard?summary=1&userId=' + user, { signal: current.signal })
    if (request !== current) return
    snapshot = data
    for (const node of document.querySelectorAll('[data-work-status]')) node.updatePending?.(snapshot)
  } catch (error) {
    if (error.status === 401 || error.status === 403) location.reload()
  } finally {
    if (current === request) request = null
  }
}

export function withPending(node, render) {
  let previous
  node.dataset.workStatus = ''
  node.updatePending = data => {
    if (previous !== data) render(data, previous)
    previous = data
  }
  node.updatePending(snapshot)
  return node
}

function count(key, data, space) {
  if (key === 'space') return Object.values(data.applications || {}).reduce((a, b) => a + b, 0)
  if (key === 'space-requests') return data.applications?.[space] || 0
  return data[({ dashboard: 'count', signups: 'signups', templates: 'templates', 'space-deletions': 'deletions' })[key]] || 0
}

const warnings = { webhooks: 'webhookFailure', providers: 'providerFailure', backups: 'backupFailure' }
export function pendingMarker(keys, numeric = false, space) {
  const marker = e('span', { class: 'pending-marker' })
  return withPending(marker, data => {
    const n = keys.reduce((sum, key) => sum + count(key, data, space), 0)
    const warning = keys.some(key => data[warnings[key]])
    marker.hidden = !n && !warning
    marker.dataset.type = n ? numeric ? 'number' : 'dot' : 'warning'
    marker.textContent = n ? numeric ? String(n) : '' : warning ? '!' : ''
    marker.title = n ? t`${n} 项待处理` : t('服务异常，请检查设置')
    marker.setAttribute('aria-label', marker.title)
  })
}

export function pendingOverview(spaces, visit, dashboard) {
  const host = e('section', { class: 'pending-overview', 'aria-label': t('待我处理') })
  let signature
  return withPending(host, data => {
    const entries = []
    function add(key, label, space) {
      const total = count(key, data, space?.id)
      if (total) entries.push({ key, label, total, space })
    }
    add('signups', t('注册申请'))
    for (const space of spaces) if (space.manageable) add('space-requests', t('加入空间申请'), space)
    add('templates', t('审核模板副本'))
    add('space-deletions', t('空间删除申请'))
    const next = JSON.stringify(entries.map(row => [row.key, row.total, row.space?.id, row.space?.name]))
    if (next === signature) return
    signature = next
    host.hidden = !entries.length
    host.replaceChildren(e('header', {}, e('h2', {}, t('待我处理')),
      button([t('查看全部'), icon('chevronRight')], dashboard, { class: 'has-icon' })),
      ...entries.slice(0, 5).map(({ key, label, total, space }) =>
        button([icon(space ? 'folder' : 'list'), e('span', {}, label), e('small', {}, space?.name || t('工作区')),
          e('strong', {}, total), icon('chevronRight')], () => visit(key, 0, space?.id), { class: 'pending-row' })))
  })
}
