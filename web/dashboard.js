import { refreshPending } from './settings-pending.js'
import { t } from './i18n.js'
import { api, button, dialog, element as e, iconButton, workspaceScope, pageTitle } from './dom.js'
import { icon } from './icons.js'
import { notificationLabel, showNotifications } from './notifications.js'
import { reportTaskCompletion, taskRow } from './page-tasks.js'
import { verificationLabel } from './page-verification.js'
import './dashboard.css'

const title = t('我的工作台')
const tabs = { pending: t('待我处理'), initiated: t('我发起的'), unread: t('未读'), recent: t('最近访问') }
const empty = {
  pending: t('暂无待处理事项'), initiated: t('暂无进行中的事项'),
  unread: t('暂无未读通知'), recent: t('暂无访问记录'),
}
const labels = {
  review: t('待我审阅'), reviewBlocked: t('审阅中断'),
  task: t('我的任务'), feedback: t('内容反馈'), shareInvite: t('站外分享邀请'),
  invite: t('邀请你加入空间', 'notification'), manager: t('邀请你共同管理空间', 'notification'),
  apply: t('申请加入'), signupApproval: t('查看注册申请'), spaceDeletion: t('查看删除申请'),
  templateSubmission: t('审核模板副本'), recent: t('最近访问'), notice: t('未读'),
}
const batch = 40
const key = item => [item.kind, item.id, item.pageId, item.spaceId, item.roundId, item.alert?.Kind].join('-')

function category(item) {
  if (item.kind === 'revision') return item.status === 'returned' ? t('已退回，待修改') : t('待我修改')
  if (item.kind === 'verification') return verificationLabel(item)
  if (item.kind === 'pageAccessRequest') return item.status === 'edit' ? t('申请编辑') : t('申请阅读')
  if (item.kind === 'draft') return item.status === 'draft' ? t('编写中') :
    item.status === 'approved' ? t('我已同意，等待其他人') : t('待审阅')
  return labels[item.kind]
}

export function showDashboard({ user, recent, updateContinueReading, open, openReview, openAccess, openNotification }, restore = {}) {
  let scope = Object.hasOwn(tabs, restore.scope) ? restore.scope : 'pending'
  let space = restore.space || 0
  let limit = restore.limit || batch
  let top = restore.top || 0
  let pending, snapshot, busy = false
  const events = new AbortController()
  const { signal } = events
  const picker = e('select', { name: 'dashboardSpace', 'aria-label': t('空间') })
  const nav = e('nav', { 'aria-label': title })
  const message = e('div', { role: 'status' }, t('正在加载…'))
  const list = e('div', { class: 'dashboard-items my-tasks' })
  const controls = e('div', { class: 'dashboard-controls' }, picker,
    button([icon('refresh'), t('刷新')], () => refresh(), { class: 'has-icon', 'data-dashboard-refresh': true }))
  const modal = dialog(title, [controls, nav, message, list])
  modal.classList.add('personal-dashboard')
  modal.addEventListener('close', refreshPending, { once: true })
  for (const [id, label] of Object.entries(tabs)) {
    nav.append(button([label, e('span', { 'data-dashboard-count': id === 'pending' })], () => {
      scope = id
      return change()
    }, { 'data-scope': id }))
  }
  picker.addEventListener('change', () => {
    space = Number(picker.value)
    void change()
  })
  function change() {
    top = 0
    limit = batch
    return refresh()
  }

  // Store no titles or rows. Going Back resolves a fresh authorized list
  // under the original account and restore generation.
  async function leave(action) {
    if (!modal.open) return
    const dashboard = { workspaceScope, scope, space, limit, top: list.scrollTop }
    const position = history.state?.position
    history.replaceState({ ...history.state, dashboard }, '')
    modal.close()
    try {
      return await action()
    } finally {
      // A pending editor can cancel navigation. Don't reopen the dashboard
      // unexpectedly when the user later leaves that page and returns.
      if (position === history.state?.position && history.state?.dashboard) {
        const entry = { ...history.state }
        delete entry.dashboard
        history.replaceState(entry, '')
      }
    }
  }

  function row(item, today, spaces) {
    const line = e('small', { class: 'dashboard-context' }, [category(item), spaces.get(item.spaceId)].filter(Boolean).join(' · '))
    const locate = () => activate(item)
    let node
    if (item.kind === 'task') {
      node = taskRow(item, today, locate, () => activate(item, true), line)
    } else {
      node = e('article', {}, button([line,
        e('strong', {}, item.alert ? notificationLabel(item.alert) : pageTitle(item.title)),
        item.text ? e('small', {}, item.text) : null], locate))
    }
    if (item.kind === 'recent') node.append(iconButton('close', t`移除记录 ${pageTitle(item.title)}`, () => {
      recent.remove(item.id)
      updateContinueReading()
      return refresh()
    }))
    node.dataset.kind = item.kind
    node.dataset.key = key(item)
    return node
  }

  function render(data, visits) {
    const names = new Map()
    for (const { name } of data.spaces) names.set(name, (names.get(name) || 0) + 1)
    const spaces = new Map(data.spaces.map(({ id, name }) => [id, names.get(name) > 1 ? name + ' #' + id : name]))
    const lost = space && !spaces.has(space)
    if (lost) space = 0
    const filter = rows => space ? rows.filter(item => item.spaceId === space) : rows
    const groups = {
      pending: filter(data.items), initiated: filter(data.initiated),
      unread: filter(data.unread.map(alert => ({ kind: 'notice', id: alert.ID, spaceId: alert.Space, alert }))),
      recent: filter(visits),
    }
    const items = groups[scope]
    const fingerprint = JSON.stringify([scope, space, limit, data.spaces, data.today, items,
      groups.pending.length, groups.initiated.length, groups.unread.length, data.unread.length])
    if (snapshot !== fingerprint) {
      const focused = document.activeElement.closest('[data-key]')?.dataset.key
      const position = top ?? list.scrollTop
      top = undefined
      picker.replaceChildren(e('option', { value: 0 }, t('全部空间')),
        ...Array.from(spaces, ([id, name]) => e('option', { value: id }, name)))
      picker.value = String(space)
      for (const tab of nav.children) {
        const id = tab.dataset.scope
        tab.setAttribute('aria-pressed', String(id === scope))
        tab.lastChild.textContent = id === 'recent' ? '' : groups[id].length
      }
      const rows = items.slice(0, limit).map(item => row(item, data.today, spaces))
      if (items.length > limit) rows.push(button(t('加载更多'), () => {
        limit += batch
        return refresh()
      }))
      list.replaceChildren(...rows)
      list.scrollTop = position
      if (focused) list.querySelector('[data-key="' + CSS.escape(focused) + '"] button')?.focus({ preventScroll: true })
      snapshot = fingerprint
    }
    message.textContent = lost ? t('访问权限已变更') : !items.length ? empty[scope] : ''
    if (scope === 'unread' && data.unread.length === 100) message.append(e('p', {}, t('仅显示最近 100 条未读通知。')))
    return items
  }

  async function refresh() {
    if (!modal.open) return
    pending?.abort()
    const request = pending = new AbortController()
    const active = () => modal.open && pending === request && !request.signal.aborted
    if (document.hidden) {
      list.hidden = controls.hidden = nav.hidden = true
      return
    }
    try {
      const requested = scope === 'recent' ? recent.entries() : []
      const [data, resolved] = await Promise.all([
        api('/api/dashboard?userId=' + user, { signal: request.signal }),
        requested.length ? api('/api/recent-pages/resolve', {
          method: 'POST', body: { user, ids: requested.map(entry => entry.id) }, signal: request.signal,
        }) : [],
      ])
      if (!active()) return
      if (requested.length) {
        recent.prune(requested, new Set(resolved.map(item => item.id)))
        updateContinueReading()
      }
      const current = new Set(recent.entries().map(item => item.id))
      const visits = resolved.filter(item => current.has(item.id)).map(item => ({
        kind: 'recent', id: item.id, title: item.title, spaceId: item.space,
      }))
      const items = render(data, visits)
      list.hidden = controls.hidden = nav.hidden = false
      return items
    } catch (error) {
      if (!active()) return
      snapshot = undefined
      picker.replaceChildren()
      list.replaceChildren()
      nav.hidden = true
      message.replaceChildren(error.message, button(t('重试'), () => refresh()))
    }
  }

  async function activate(previous, report = false) {
    if (busy) return
    busy = true
    try {
      const rows = await refresh()
      if (!rows) return
      const item = rows.find(row => key(row) === key(previous))
      if (!item || report && (!item.canFeedback || item.feedback || item.revision !== previous.revision || item.epoch !== previous.epoch)) {
        message.textContent = t('事项已处理或权限已变化。')
        return
      }
      if (report) {
        await reportTaskCompletion(item)
        return await refresh()
      }
      if (item.kind === 'notice' || item.kind === 'shareInvite') {
        const path = item.alert ? item.alert.Kind + '/' + item.id : 'shareInvite/' + item.roundId
        const alert = await api('/api/notifications/' + path, { signal })
        if (!modal.open) return
        if (item.kind === 'shareInvite' && (item.roundId !== alert.ID || item.id !== alert.Request)) {
          message.textContent = t('事项已处理或权限已变化。')
          return
        }
        showNotifications(next => leave(() => openNotification(next)), { initialAlert: alert, dashboard: true })
        return
      }
      if (item.kind === 'pageAccessRequest') return await openAccess({ id: item.id })
      if (['review', 'revision', 'draft', 'reviewBlocked'].includes(item.kind)) return await openReview(item, modal)
      return await leave(() => open(item, scope))
    } catch (error) {
      if (!modal.open) {
        if (error.name !== 'AbortError') throw error
        return
      }
      await refresh()
      message.textContent = [403, 404, 409].includes(error.status) ? t('事项已处理或权限已变化。') : error.message
    } finally {
      busy = false
    }
  }

  modal.refreshDashboard = () => {
    list.hidden = controls.hidden = nav.hidden = true
    void refresh()
  }
  const update = () => { if (!busy || document.hidden || list.hidden) void refresh() }
  window.addEventListener('focus', update, { signal })
  document.addEventListener('visibilitychange', update, { signal })
  document.addEventListener('close', event => {
    if (event.target !== modal && event.target instanceof HTMLDialogElement) void refresh()
  }, { capture: true, signal })
  window.addEventListener('popstate', () => modal.close(), { signal })
  const timer = setInterval(() => { if (!document.hidden) update() }, 30000)
  modal.addEventListener('close', () => {
    events.abort()
    pending?.abort()
    clearInterval(timer)
  }, { once: true })
  void refresh()
}
