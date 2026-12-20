import { t, locale } from './i18n.js'
import { $, api, appPath, button, dialog, element as e, form, input, userName, watchStatus } from './dom.js'
import { apiFailureDetail } from './api-activity.js'
import { icon } from './icons.js'
import { shareInvitationDetails } from './external-shares.js'
import { expiryTime } from './share-expiry.js'
import { verificationNotice } from './page-verification.js'
import './notifications.css'

let unread = false
let refreshVersion = 0

function showBadge(bell) {
  bell.toggleAttribute('data-unread', unread)
  bell.setAttribute('aria-description', unread ? t('有未读通知') : '')
}

export function notificationButton(openAlert) {
  const bell = button([e('span', { class: 'notification-bell' }, icon('bell')), t('通知')],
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
  watchStatus(refreshNotifications)
}

const closedReviewLabels = {
  published: t('草稿已发布'), returned: t('草稿已退回修改'), withdrawn: t('已撤回送审'), transferred: t('草稿已转交'),
}

function spaceUpdateDetail(detail) {
  if (!detail) return ''
  // The inbox shows the space name, while the home page names the inviter.
  if (detail === '邀请你加入空间') return t('邀请你加入空间', 'notification')
  if (detail === '邀请你共同管理空间') return t('邀请你共同管理空间', 'notification')
  if (detail.startsWith('加入申请未通过')) return t('加入申请未通过') + detail.slice('加入申请未通过'.length)
  return t(detail)
}

export function notificationLabel(alert) {
  const { Title: title, Detail: detail } = alert
  const actor = userName(alert.Actor, alert.actorSuspended)
  switch (alert.Kind) {
    case 'apiCreated': return t`已创建 API 凭证 #${alert.Request}，${expiryTime(alert.To)} 到期`
    case 'apiRotated': return t`已轮换 API 凭证 #${alert.Request}，${expiryTime(alert.To)} 到期`
    case 'apiRevoked': return t`已撤销 API 凭证 #${alert.Request}，原到期时间为 ${expiryTime(alert.To)}`
    case 'apiFailure': return t`API 凭证 #${alert.Request} 调用失败（${apiFailureDetail(detail)}），${expiryTime(alert.To)} 到期`
    case 'identityLinked': return t`已绑定 ${title} 账号`
    case 'identityUnlinked': return t`已解除 ${title} 绑定`
    case 'providerDisabled': return t`${title} 登录已停用`
    case 'groupHookFailure': return t`${title} 群推送失败，请检查投递记录。`
    case 'mattermostFailure': return t`${title} 私信连接已停用，请重新测试。`
    case 'providerFailure': return t`${title} 身份验证连续失败，请检查提供方连接`
    case 'signupApproval': return t`${title}（${detail}）申请加入工作区`
    case 'backupFailure': return detail === 'repeated' ? t('备份连续出现异常，请检查最近一次执行结果') : t('备份出现异常，请检查执行结果')
    case 'personalQuota': return [t('跨空间个人总额'), t(detail)].join(' · ')
    case 'spaceQuota': return [title, t('空间总配额'), t(detail)].join(' · ')
    case 'memberQuota': return [title, t('本空间成员配额'), t(detail)].join(' · ')
    case 'spaceUpdate': return [title, spaceUpdateDetail(detail)].filter(Boolean).join(' · ')
    case 'spaceMember': return t`${actor} 将你加入空间「${title}」`
    case 'spaceDeletionCancelled': return t`${actor} 已撤销你对空间「${title}」的删除申请`
    case 'spacePurged': return t`${actor} 已永久删除空间「${title}」`
    case 'spaceTrashed': return t`${actor} 已将空间「${title}」移入回收站`
    case 'commentReply': return t`${actor} 回复了你在「${title}」中的评论`
    case 'commentResolved': return t`${actor} 将你在「${title}」中的评论标记为已解决`
    case 'commentReopened': return t`${actor} 重新打开了你在「${title}」中的评论`
    case 'reviewComment': return t`${actor} 在「${title}」的草稿中添加了审阅意见`
    case 'draftMember': return t`${actor} 将你添加为「${title}」的草稿成员`
    case 'pageAccessRequest': return [title, detail === 'edit' ? t('申请编辑') : t('申请阅读')].join(' · ')
    case 'pageAccessResult': return [title, {
      approved: t('已同意'), declined: t('已拒绝'), expired: t('已到期'),
    }[detail]].join(' · ')
    case 'pageTask': return [title, {
      assigned: t('有任务指派给你'), reassigned: t('有任务改派给你'), soon: t('任务明天到期'),
      overdue: t('任务已逾期'), feedback: t('任务已收到完成反馈'),
    }[detail]].join(' · ')
    case 'pageFeedback': return [title, {
      pending: t('有新的内容反馈'), fixed: t('你反馈的问题已修复'), declined: t('你的内容反馈未被采纳'),
    }[detail]].join(' · ')
    case 'pageVerification': return detail === 'batch'
      ? t`你已接手 ${alert.Updates} 页` : [title, verificationNotice(detail)].join(' · ')
    case 'reviewBlocked': return alert.Request ? t`「${title}」的审阅人资格已变化，需要重新送审` : t`「${title}」的负责人已无法参与，需要转交草稿`
    case 'shareExpiry': return t`「${title}」的站外分享将在 ${expiryTime(alert.To)} 到期`
    case 'pageShared': return t`${actor} 对外分享了你创建的「${title}」${detail ? t('等页面，') + detail : ''}`
    case 'shareResult': return t`${actor} 处理了「${title}」的分享邀请 · ${detail}`
    case 'shareRevoked': return t`「${title}」的站外分享已变更 · ${actor} · ${detail}`
    case 'spaceDeletion': return t`${actor} 申请删除空间「${alert.Title}」`
    case 'shareInvite': return t`站外分享邀请 · ${actor} 邀请你将页面加入「${alert.Title}」`
    case 'pageWatch': {
      if (detail === 'import') return t`「${title}」导入了 ${alert.Request} 个页面（${alert.Day}）`
      if (detail === 'added') return t`新增「${title}」（${alert.Day}）`
      const digest = t`「${alert.Title}」的更新摘要（${alert.Day}）`
      return alert.Updates > 1 ? digest + ' · ' + t`${alert.Updates} 次更新` : digest
    }
    case 'reviewInvite': return t`${actor} 请你处理「${alert.Title}」的草稿`
    case 'reviewRequest': return closedReviewLabels[detail]
      ? t`「${title}」本轮审阅已结束 · ${closedReviewLabels[detail]}` : t`${actor} 请你审阅「${title}」`
    case 'reviewResult': {
      const outcome = { returned: t('退回修改', 'status'), published: t('已发布') }[detail] || t('已更新')
      return t`「${title}」的审阅结果 · ${outcome}${actor ? e('span', {}, ' · ', actor) : ''}`
    }
    case 'mention': return t`${actor} 在「${alert.Title}」中提及你`
  }
}

const identityNotices = new Set(['identityLinked', 'identityUnlinked', 'providerDisabled', 'providerFailure'])
const requiresRefresh = alert => alert.Kind === 'pageAccessRequest' || alert.Kind === 'pageAccessResult' ||
  alert.Kind === 'pageTask' || alert.Kind === 'pageFeedback' || alert.Kind === 'groupHookFailure' || alert.Kind === 'pageVerification' || alert.Kind === 'shareExpiry' || identityNotices.has(alert.Kind)

function identityDetail(item) {
  const when = new Date(item.Created * 1000)
  const detail = e('div', {}, e('time', { datetime: when.toISOString() },
    when.toLocaleString(locale, { dateStyle: 'medium', timeStyle: 'long' })))
  if (item.Kind === 'providerDisabled') {
    detail.append(e('p', {}, t('请使用本地邮箱和密码登录。'), ' ', e('a', { href: appPath('/?forgot=1') }, t('忘记密码'))))
  } else if (item.Kind !== 'providerFailure') {
    detail.append(e('p', {}, t('如非本人操作，请立即修改密码并联系工作区管理员。')))
  }
  return detail
}

const notificationActions = {
  apiCreated: t('API 凭证'), apiRotated: t('API 凭证'), apiRevoked: t('API 凭证'), apiFailure: t('API 凭证'),
  identityLinked: t('登录方式'), identityUnlinked: t('登录方式'), providerDisabled: t('登录方式'), providerFailure: t('身份与登录'),
  groupHookFailure: t('空间群推送'), mattermostFailure: t('私信集成'), backupFailure: t('自动备份'), personalQuota: t('个人资料'), memberQuota: t('个人资料'), spaceQuota: t('首页'),
  signupApproval: t('查看注册申请'), spaceUpdate: t('首页'), spaceMember: t('打开空间'), draftMember: t('打开页面'),
  commentReply: t('查看评论'), commentResolved: t('查看评论'), commentReopened: t('查看评论'),
  pageAccessRequest: t('访问申请'), pageAccessResult: t('访问申请'),
  pageTask: t('定位任务'), pageFeedback: t('内容反馈'), pageVerification: t('内容复核'), reviewComment: t('查看审阅意见'), reviewBlocked: t('打开草稿'),
  shareExpiry: t('查看分享'), shareResult: t('查看分享'), shareRevoked: t('打开页面'), pageShared: t('查看分享来源'),
  spaceDeletion: t('查看删除申请'), pageWatch: t('查看版本对比'), reviewInvite: t('打开草稿'),
  reviewRequest: t('打开审阅'), reviewResult: t('查看审阅结果'), mention: t('打开页面'),
}

function notificationAction(alert) {
  if (!requiresRefresh(alert) && !alert.Page && !alert.Space &&
      !['apiCreated', 'apiRotated', 'apiRevoked', 'apiFailure', 'signupApproval', 'personalQuota', 'mattermostFailure', 'backupFailure'].includes(alert.Kind)) return
  if (alert.Kind === 'pageWatch' && !(alert.From && alert.To)) return alert.Detail === 'import' ? t('打开空间') : t('打开页面')
  if (alert.Kind === 'reviewResult' && !alert.Draft) return t('打开正式页')
  if (alert.Kind === 'reviewRequest' && closedReviewLabels[alert.Detail]) return t('查看审阅记录')
  return notificationActions[alert.Kind]
}

export function showNotifications(openAlert, { filter = 'all', space, initialAlert, dashboard = false } = {}) {
  const filters = e('nav', { class: 'inbox-filters', 'aria-label': t('筛选通知') })
  const body = e('div', { class: 'inbox-body' })
  const footer = e('div', { class: 'inbox-footer' })
  const modal = dialog(t('通知'), [filters, body, footer])
  modal.classList.add('inbox-dialog')
  const title = modal.querySelector('header h2')
  let request = 0
  let stopLiveRefresh
  for (const [key, label] of [['all', t('全部')], ['invitations', t('分享邀请')]]) {
    filters.append(button(label, () => showList(key), { 'data-filter': key }))
  }

  function markRead(current, status, mutate, done, retryLabel) {
    const active = () => modal.open && current === request
    async function submit() {
      status.replaceChildren(e('span', { role: 'status' }, t('正在标为已读…')))
      try {
        await mutate()
        void refreshNotifications()
      } catch (error) {
        if (active()) status.replaceChildren(e('span', { role: 'alert' }, t`标为已读失败。${error.message}`),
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

  function watchLiveNotice(refresh) {
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    const timer = setInterval(() => { if (!document.hidden) refresh() }, 30000)
    stopLiveRefresh = () => {
      clearInterval(timer)
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
      stopLiveRefresh = null
    }
  }
  modal.addEventListener('close', () => stopLiveRefresh?.(), { once: true })

  function showLiveNotice(alert, current) {
    const heading = body.querySelector('h3')
    const details = e('div')
    heading.after(details)
    const links = e('div', { class: 'menu notification-list' })
    body.append(links)
    let version = 0
    async function refresh(initial) {
      if (!modal.open || current !== request) return
      const generation = ++version
      const active = () => modal.open && current === request && version === generation
      heading.textContent = t('正在加载…')
      details.replaceChildren()
      links.replaceChildren()
      footer.replaceChildren()
      if (document.hidden) return
      try {
        const item = initial || await api('/api/notifications/' + alert.Kind + '/' + alert.ID)
        if (!active()) return
        heading.replaceChildren(...[notificationLabel(item)].flat(Infinity))
        if (identityNotices.has(item.Kind)) details.append(identityDetail(item))
        function open(page, feedback = false) {
          if (!active()) return
          modal.close()
          return openAlert({ ...item, Page: page, feedback })
        }
        if (item.Kind === 'groupHookFailure' && !item.Space) {
          footer.append(button(t('群推送授权'), () => open(0), { class: 'primary' }))
        } else if (item.Kind === 'pageVerification' && item.Detail === 'batch') {
          for (const page of item.Handover) {
            links.append(button(e('span', {}, page.title + ' #' + page.id), () => open(page.id)))
            if (page.feedback) links.append(button(t`未解决的反馈 ${page.feedback} 条`, () => open(page.id, true)))
          }
        } else {
          const action = notificationAction(item)
          if (action) footer.append(button(action, () => open(item.Page), { class: 'primary' }))
        }
      } catch (error) {
        if (active()) heading.textContent = error.status === 404 ? t('这条通知已失效或你已无权查看。') : error.message
      }
    }
    watchLiveNotice(() => refresh())
    // The dashboard already fetched this exact notification on activation.
    void refresh(dashboard && alert === initialAlert ? alert : null)
  }

  function detail(key, alert, invitation) {
    stopLiveRefresh?.()
    const current = ++request
    const isShare = invitation || alert.Kind === 'shareInvite'
    title.textContent = isShare ? t('站外分享邀请') : t('通知详情')
    filters.hidden = true
    footer.replaceChildren()
    const back = button([icon('back'), t('返回列表')], () => showList(filter, key), { class: 'has-icon inbox-back' })
    const status = e('div', { class: 'inbox-read-status' })
    if (isShare) {
      const expected = dashboard ? invitation?.invitationId || alert.ID : undefined
      const details = shareInvitationDetails(invitation?.shareId || alert.Request, expected)
      body.replaceChildren(back, status, details)
      if (expected) watchLiveNotice(details.refresh)
    } else {
      const live = dashboard || requiresRefresh(alert)
      body.replaceChildren(back, status, e('article', { class: 'inbox-detail' }, e('h3', {}, live ? '' : notificationLabel(alert)),
        alert.Kind === 'spaceTrashed' ? e('p', {}, t('空间在回收站保留 30 天。如需恢复，请联系工作区管理员。')) : null,
        alert.Created && !identityNotices.has(alert.Kind) ? e('p', {}, new Date(alert.Created * 1000).toLocaleString(locale)) : null))
      if (live) showLiveNotice(alert, current)
      const action = !live && notificationAction(alert)
      if (action) footer.append(button(action, async () => {
        modal.close()
        await openAlert(alert)
      }, { class: 'primary' }))
    }
    body.scrollTop = 0
    back.focus({ preventScroll: true })
    if (alert && !alert.Seen) {
      void markRead(current, status, () => api(`/api/notifications/${alert.Kind}/${alert.ID}/read`, { method: 'POST' }),
        () => { alert.Seen = true }, t('重试标为已读'))
    }
  }

  function alertRow(alert) {
    const label = notificationLabel(alert)
    if (!label) return e('p', {}, t('此版本无法显示这条通知，请刷新页面后查看。'))
    const glyph = { spaceDeletion: 'folder', shareInvite: 'link' }[alert.Kind] || 'bell'
    const key = `${alert.Kind}-${alert.ID}`
    return button([icon(glyph), e('span', {}, label)], () => detail(key, alert), {
      'data-key': key, 'data-unread': !alert.Seen, 'aria-description': alert.Seen ? null : t('未读'),
    })
  }

  function invitationRow(item, alert) {
    const pending = item.pages.filter(page => page.state === 'pending').length
    const key = `share-${item.shareId}`
    return button([icon('link'), e('span', {}, e('strong', {}, item.title), e('small', {},
      `${item.sharer} · ${pending ? t`${pending} 个页面待处理` : t`${item.pages.length} 个页面`}`)), icon('chevronRight')],
    () => detail(key, alert, item), { 'data-key': key, 'data-unread': alert && !alert.Seen, 'aria-description': alert && !alert.Seen ? t('未读') : null })
  }

  async function showList(key, restore) {
    stopLiveRefresh?.()
    filter = key
    const current = ++request
    title.textContent = t('通知')
    filters.hidden = false
    for (const option of filters.children) option.setAttribute('aria-pressed', String(option.dataset.filter === key))
    if (restore) filters.querySelector('[aria-pressed=true]').focus({ preventScroll: true })
    body.replaceChildren(e('p', { role: 'status' }, t('正在加载…')))
    footer.replaceChildren()
    try {
      const invitationsOnly = key === 'invitations'
      if (!invitationsOnly) {
        // Invalidate pending list responses on a visibility change too.
        watchLiveNotice(() => {
          if (modal.open && current === request) void showList(key, document.activeElement?.dataset.key)
        })
        if (document.hidden) return
      }
      const invitationPath = '/api/share-invitations' + (invitationsOnly && space ? `?space=${space.id}` : '')
      const [notifications, received] = await Promise.allSettled([api('/api/notifications'), api(invitationPath)])
      if (!modal.open || current !== request) return
      const alerts = notifications.status === 'fulfilled' ? notifications.value : []
      if (!alerts.some(requiresRefresh)) stopLiveRefresh?.()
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
      if (failure) body.append(e('p', { role: 'alert' }, failure.reason.message), button(t('重试'), () => showList(key)))
      else if (!rows.length) body.append(e('p', { class: 'inbox-empty' }, invitationsOnly ? t('暂无收到的分享邀请') : t('暂无通知')))
      if (!invitationsOnly && alerts.some(alert => !alert.Seen)) {
        const status = e('div', { class: 'inbox-read-status' })
        const mark = button([icon('check'), t('全部标为已读')], () => {
          mark.remove()
          return markRead(current, status, () => api('/api/notifications', { method: 'POST' }),
            () => showList(key), t('重试全部标为已读'))
        }, { class: 'has-icon' })
        footer.append(status, mark)
      }
      if (restore) body.querySelector(`[data-key="${CSS.escape(restore)}"]`)?.focus()
    } catch (error) {
      if (modal.open && current === request) body.replaceChildren(e('p', { role: 'alert' }, error.message),
        button(t('重试'), () => showList(key)))
    }
  }
  if (initialAlert) detail(`${initialAlert.Kind}-${initialAlert.ID}`, initialAlert)
  else void showList(filter)
  return modal
}

const emailGroups = [
  [t('协作'), [['emailMentions', t('正文提及我')], ['emailCommentReplies', t('有人回复我的评论')]]],
  [t('审阅'), [
    ['emailReviewRequests', t('需要我审阅或接手草稿'), t('也会提醒你处理因成员权限变化而中断的审阅。')],
    ['emailReviewResults', t('我的草稿被退回或已发布')],
    ['emailPageVerification', t('文档负责人和复核提醒')],
    ['emailPageAccessRequests', t('页面访问申请待审批')],
    ['emailPageTask', t('任务指派、提醒和完成反馈')],
    ['emailPageFeedback', t('内容反馈和处理结果')],
  ]],
  [t('分享'), [
    ['emailShareInvites', t('收到站外分享邀请')],
    ['emailPageShared', t('我创建的页面被他人对外分享')],
    ['emailShareExpiry', t('我的站外分享即将到期')],
    ['emailShareRevoked', t('我的分享链接或授权被撤销')],
  ]],
  [t('关注'), [['emailPageWatch', t('我关注的页面有更新'), t('每日汇总为一封邮件，无更新时不发送。')]]],
  [t('空间'), [['emailSpaceDeletionResults', t('我的空间删除申请有处理结果')]]],
  [t('工作区管理'), [['emailSignupApproval', t('新用户注册申请（待审批）')], ['emailSpaceDeletion', t('空间删除申请（待审批）')]]],
]

export function renderNotificationPreferences(admin) {
  const path = '/api/account/notification-preferences'
  const title = e('h1', { id: 'notification-preferences-title' }, t('邮件通知'))
  const loading = e('p', { role: 'status' }, t('正在加载通知偏好…'))
  const card = e('section', { class: 'settings-panel', 'aria-labelledby': title.id },
    title, e('div', { class: 'settings-card email-options' }, e('p', {}, t('选择希望通过邮件收到的提醒。取消勾选不会影响站内通知和账号安全邮件。')), loading))
  api(path).then(preferences => {
    const keys = []
    const groups = (admin ? emailGroups : emailGroups.slice(0, -1)).map(([group, options]) =>
      e('fieldset', { class: 'email-group' }, e('legend', {}, group), options.map(([name, label, hint]) => {
        keys.push(name)
        return e('div', {}, e('label', { class: 'check-line' }, input(name, { type: 'checkbox', checked: preferences[name] }), label),
          hint ? e('small', {}, hint) : null)
      })))
    const status = e('p', { class: 'workspace-settings-saved', role: 'status' })
    loading.replaceWith(form(async values => {
      status.textContent = ''
      await api(path, { method: 'PUT', body: Object.fromEntries(keys.map(key => [key, Boolean(values[key])])) })
      status.textContent = t('通知偏好已保存')
    }, [preferences.mailConfigured === false ? e('p', { class: 'email-disabled' }, t('工作区尚未配置邮件服务。可以先保存偏好，配置后开始接收邮件。')) : null,
      e('div', { class: 'email-groups' }, groups), status], t('保存通知偏好')))
  }).catch(error => { loading.textContent = error.message })
  return card
}
