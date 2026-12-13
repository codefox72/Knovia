import { $, api, button, dialog, element as e, form, input } from './dom.js'
import { icon } from './icons.js'

let unread = false
let refreshVersion = 0

function showBadge(bell) {
  bell.toggleAttribute('data-unread', unread)
  bell.setAttribute('aria-description', unread ? '有未读通知' : '')
}

export function notificationButton(openAlert, openShareInvitations) {
  const bell = button([e('span', { class: 'notification-bell' }, icon('bell')), '通知'],
    () => showNotifications(openAlert, openShareInvitations), { class: 'sidebar-item has-icon', 'data-notification-bell': true, 'aria-haspopup': 'dialog' })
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

async function showNotifications(openAlert, openShareInvitations) {
  const alerts = await api('/api/notifications')
  const list = alerts.length ? e('div', { class: 'menu notification-list' },
    alerts.map(alert => {
      const label = notificationLabel(alert)
      if (!label) return e('p', {}, '此版本无法显示这条通知，请刷新页面后查看。')
      const glyph = { spaceDeletion: 'folder', shareInvite: 'link' }[alert.Kind] || 'bell'
      return button([icon(glyph), e('span', {}, label)],
        async () => {
          if (!alert.Seen) await api(`/api/notifications/${alert.Kind}/${alert.ID}/read`, { method: 'POST' })
          void refreshNotifications()
          modal.close()
          await openAlert(alert)
        }, { 'data-unread': !alert.Seen, 'aria-description': alert.Seen ? null : '未读' })
    }), alerts.some(alert => !alert.Seen) ? button([icon('check'), '全部标为已读'], async () => {
      await api('/api/notifications', { method: 'POST' })
      void refreshNotifications()
      modal.close()
    }) : null) : e('p', {}, '暂无通知')
  const modal = dialog('通知', [list, button([icon('link'), '收到的分享邀请'], () => {
    modal.close()
    openShareInvitations()
  }, { class: 'has-icon', 'aria-haspopup': 'dialog' })])
}

export function renderNotificationPreferences(admin) {
  const path = '/api/account/notification-preferences'
  const title = e('h2', { id: 'notification-preferences-title' }, '邮件通知')
  const loading = e('p', { role: 'status' }, '正在加载通知偏好…')
  const card = e('section', { class: 'settings-card', 'aria-labelledby': title.id },
    title, e('p', {}, '在工作区配置邮件服务后，按需接收以下事件的邮件。'), loading)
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
