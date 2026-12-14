import { $, api, button, dialog, element as e, form, input } from './dom.js'
import { icon } from './icons.js'
import { shareInvitationDetails } from './external-shares.js'
import './notifications.css'

let unread = false
let refreshVersion = 0

function showBadge(bell) {
  bell.toggleAttribute('data-unread', unread)
  bell.setAttribute('aria-description', unread ? '有未读通知' : '')
}

export function notificationButton(openAlert) {
  const bell = button([e('span', { class: 'notification-bell' }, icon('bell')), '通知'],
    () => showNotifications(openAlert), { class: 'sidebar-item has-icon', 'data-notification-bell': true, 'aria-haspopup': 'dialog' })
  showBadge(bell)
  return bell
}

export async function refreshNotifications() {
  if (document.hidden || !$('[data-notification-bell]')) return
  const version = ++refreshVersion
  try {
    const result = await api('/api/notifications/unread')
    if (version !== refreshVersion) return
    unread = result.unread
    const bell = $('[data-notification-bell]')
    if (bell) showBadge(bell)
  } catch {
    // Preserve the last known state through a temporary connection failure.
  }
}

export function watchNotifications() {
  window.addEventListener('focus', refreshNotifications)
  document.addEventListener('visibilitychange', refreshNotifications)
  window.setInterval(refreshNotifications, 15000)
}

function notificationLabel(alert) {
  switch (alert.Kind) {
    case 'spaceDeletion': return `${alert.Actor} 申请删除空间「${alert.Title}」`
    case 'shareInvite': return `站外分享邀请 · ${alert.Actor} 邀请你将页面加入「${alert.Title}」`
    case 'pageWatch': return `「${alert.Title}」的更新摘要（${alert.Day}）`
    case 'reviewInvite': return `${alert.Actor} 请你处理「${alert.Title}」的草稿`
    case 'reviewRequest': return `${alert.Actor} 请你审阅「${alert.Title}」`
    case 'reviewResult': return `${alert.Actor} 更新了「${alert.Title}」的审阅结果`
    case 'mention': return `${alert.Actor} 在「${alert.Title}」中提及你`
  }
}

const notificationActions = {
  spaceDeletion: '查看删除申请', pageWatch: '查看版本对比', reviewInvite: '打开草稿',
  reviewRequest: '打开审阅', reviewResult: '查看审阅结果', mention: '打开页面',
}

export function showNotifications(openAlert, { filter = 'all', space } = {}) {
  const filters = e('nav', { class: 'inbox-filters', 'aria-label': '筛选通知' })
  const body = e('div', { class: 'inbox-body' })
  const footer = e('div', { class: 'inbox-footer' })
  const modal = dialog('通知', [filters, body, footer])
  modal.classList.add('inbox-dialog')
  const title = modal.querySelector('header h2')
  let request = 0
  for (const [key, label] of [['all', '全部'], ['invitations', '分享邀请']]) {
    filters.append(button(label, () => showList(key), { 'data-filter': key }))
  }

  function markRead(current, status, mutate, done, retryLabel) {
    const active = () => modal.open && current === request
    async function submit() {
      status.replaceChildren(e('span', { role: 'status' }, '正在标为已读…'))
      try {
        await mutate()
        void refreshNotifications()
      } catch (error) {
        if (active()) status.replaceChildren(e('span', { role: 'alert' }, `标为已读失败。${error.message}`),
          button(retryLabel, submit))
        return
      }
      if (active()) {
        status.replaceChildren()
        await done?.()
      }
    }
    return submit()
  }

  function detail(key, alert, invitation) {
    const current = ++request
    const isShare = invitation || alert.Kind === 'shareInvite'
    title.textContent = isShare ? '站外分享邀请' : '通知详情'
    filters.hidden = true
    footer.replaceChildren()
    const back = button([icon('back'), '返回列表'], () => showList(filter, key), { class: 'has-icon inbox-back' })
    const status = e('div', { class: 'inbox-read-status' })
    if (isShare) {
      body.replaceChildren(back, status, shareInvitationDetails(invitation?.shareId || alert.Request))
    } else {
      body.replaceChildren(back, status, e('article', { class: 'inbox-detail' }, e('h3', {}, notificationLabel(alert)),
        alert.Created ? e('p', {}, new Date(alert.Created * 1000).toLocaleString('zh-CN')) : null))
      footer.append(button(notificationActions[alert.Kind], async () => {
        modal.close()
        await openAlert(alert)
      }, { class: 'primary' }))
    }
    body.scrollTop = 0
    back.focus({ preventScroll: true })
    if (alert && !alert.Seen) {
      void markRead(current, status, () => api(`/api/notifications/${alert.Kind}/${alert.ID}/read`, { method: 'POST' }),
        () => { alert.Seen = true }, '重试标为已读')
    }
  }

  function alertRow(alert) {
    const label = notificationLabel(alert)
    if (!label) return e('p', {}, '此版本无法显示这条通知，请刷新页面后查看。')
    const glyph = { spaceDeletion: 'folder', shareInvite: 'link' }[alert.Kind] || 'bell'
    const key = `${alert.Kind}-${alert.ID}`
    return button([icon(glyph), e('span', {}, label)], () => detail(key, alert), {
      'data-key': key, 'data-unread': !alert.Seen, 'aria-description': alert.Seen ? null : '未读',
    })
  }

  function invitationRow(item, alert) {
    const pending = item.pages.filter(page => page.state === 'pending').length
    const key = `share-${item.shareId}`
    return button([icon('link'), e('span', {}, e('strong', {}, item.title), e('small', {},
      `${item.sharer} · ${pending ? `${pending} 个页面待处理` : `${item.pages.length} 个页面`}`)), icon('chevronRight')],
    () => detail(key, alert, item), { 'data-key': key, 'data-unread': alert && !alert.Seen, 'aria-description': alert && !alert.Seen ? '未读' : null })
  }

  async function showList(key, restore) {
    filter = key
    const current = ++request
    title.textContent = '通知'
    filters.hidden = false
    for (const option of filters.children) option.setAttribute('aria-pressed', String(option.dataset.filter === key))
    if (restore) filters.querySelector('[aria-pressed=true]').focus({ preventScroll: true })
    body.replaceChildren(e('p', { role: 'status' }, '正在加载…'))
    footer.replaceChildren()
    try {
      const invitationsOnly = key === 'invitations'
      const invitationPath = '/api/share-invitations' + (invitationsOnly && space ? `?space=${space.id}` : '')
      const [notifications, received] = await Promise.allSettled([api('/api/notifications'), api(invitationPath)])
      if (!modal.open || current !== request) return
      const alerts = notifications.status === 'fulfilled' ? notifications.value : []
      const invitations = received.status === 'fulfilled' ? received.value.invitations || [] : []
      const inviteAlerts = new Map()
      for (const alert of alerts) {
        if (alert.Kind === 'shareInvite' && !inviteAlerts.has(alert.Request)) inviteAlerts.set(alert.Request, alert)
      }
      const rows = invitationsOnly ? invitations.map(item => invitationRow(item, inviteAlerts.get(item.shareId))) :
        [...alerts.map(alertRow), ...invitations.filter(item => !inviteAlerts.has(item.shareId)).map(item => invitationRow(item))]
      body.replaceChildren()
      if (invitationsOnly && space) body.append(e('p', { class: 'inbox-space' }, space.name))
      if (rows.length) body.append(e('div', { class: 'menu notification-list' }, rows))
      const failure = received.status === 'rejected' ? received : !invitationsOnly && notifications.status === 'rejected' ? notifications : null
      if (failure) body.append(e('p', { role: 'alert' }, failure.reason.message), button('重试', () => showList(key)))
      else if (!rows.length) body.append(e('p', { class: 'inbox-empty' }, invitationsOnly ? '暂无收到的分享邀请' : '暂无通知'))
      if (!invitationsOnly && alerts.some(alert => !alert.Seen)) {
        const status = e('div', { class: 'inbox-read-status' })
        const mark = button([icon('check'), '全部标为已读'], () => {
          mark.remove()
          return markRead(current, status, () => api('/api/notifications', { method: 'POST' }),
            () => showList(key), '重试全部标为已读')
        }, { class: 'has-icon' })
        footer.append(status, mark)
      }
      if (restore) body.querySelector(`[data-key="${CSS.escape(restore)}"]`)?.focus()
    } catch (error) {
      if (modal.open && current === request) body.replaceChildren(e('p', { role: 'alert' }, error.message),
        button('重试', () => showList(key)))
    }
  }
  void showList(filter)
  return modal
}

export function renderNotificationPreferences(admin) {
  const path = '/api/account/notification-preferences'
  const title = e('h1', { id: 'notification-preferences-title' }, '邮件通知')
  const loading = e('p', { role: 'status' }, '正在加载通知偏好…')
  const card = e('section', { class: 'settings-panel', 'aria-labelledby': title.id },
    title, e('div', { class: 'settings-card' }, e('p', {}, '工作区启用邮件服务后，以下事件可以通过邮件通知你。'), loading))
  api(path).then(preferences => {
    const mentions = input('emailMentions', { type: 'checkbox', checked: preferences.emailMentions })
    const deletions = admin ? input('emailSpaceDeletion', { type: 'checkbox', checked: preferences.emailSpaceDeletion }) : null
    const status = e('p', { class: 'workspace-settings-saved', role: 'status' })
    loading.replaceWith(form(async values => {
      status.textContent = ''
      await api(path, { method: 'PUT', body: {
        emailMentions: Boolean(values.emailMentions), emailSpaceDeletion: Boolean(values.emailSpaceDeletion),
      } })
      status.textContent = '通知偏好已保存'
    }, [e('label', { class: 'check-line' }, mentions, '正文提及我'),
      deletions ? e('label', { class: 'check-line' }, deletions, '空间删除申请（待审批）') : null, status], '保存通知偏好'))
  }).catch(error => { loading.textContent = error.message })
  return card
}
