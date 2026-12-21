import { api, appPath, button, downloadFile, element as e, field, form, input, watchStatus } from './dom.js'
import { locale, t } from './i18n.js'
import { apiActions } from './api-activity.js'
import { select } from './select.js'
import './audit-center.css'

const groupActions = {
  'groupHook.test': t('测试群推送'), 'groupHook.pause': t('暂停群推送'), 'groupHook.export': t('导出群推送记录'),
}
const commonActions = {
  'quota.update': t('调整存储配额'),
  'space.deletion.request': t('申请删除空间'),
  'space.deletion.cancel': t('取消空间删除申请'),
  'space.trash': t('空间移入回收站'),
  'space.restore': t('从回收站恢复空间'),
  'space.purge': t('永久删除空间'),
}
const workspaceActions = {
  'space.empty': t('清空空间回收站'),
  'account.password': t('修改账号密码'),
  'account.reset': t('重置账号密码'),
  'account.resetLink': t('签发密码重置链接'),
  'mattermost.delivery': t('投递通知私信'),
  'mattermost.test': t('请求发送测试私信'),
  ...commonActions,
  'account.login': t('登录异常'),
  'account.status': t('修改账号状态'),
  'account.role': t('修改工作区角色'),
  'account.spaceCreation': t('修改个人建空间权限'),
  'invitation.issue': t('发出成员邀请'),
  'invitation.approve': t('审批成员邀请'),
  'invitation.revoke': t('撤销成员邀请'),
  'invitation.accept': t('接受成员邀请'),
  'signup.request': t('提交注册申请'),
  'signup.approve': t('通过注册申请'),
  'signup.decline': t('拒绝注册申请'),
  'signup.create': t('自助注册'),
  'group.create': t('创建用户组'),
  'group.add': t('添加用户组成员'),
  'group.remove': t('移除用户组成员'),
  'settings.spaceCreation': t('修改空间创建策略'),
  'settings.spaceRetention': t('修改空间删除策略'),
  'settings.language': t('修改默认语言'),
  'settings.history': t('修改快照间隔'),
  'settings.signup': t('修改注册设置'),
  'settings.smtp': t('修改邮件设置'),
  'smtp.test': t('发送测试邮件'),
  'mattermost.verify': t('验证私信连接'),
  'mattermost.save': t('保存私信设置'),
  'mattermost.retry': t('重试私信'),
  'mattermost.unbind': t('解绑私信账号'),
  'answers.settings': t('更新 AI 设置'), 'answers.limits': t('更新空间 AI 上限'), 'answers.memberLimits': t('更新成员 AI 配额'),
  'answers.destination.configure': t('配置外部问答模型'), 'answers.destination.remove': t('移除外部问答模型'),
  'answers.allow': t('允许工作区外发'), 'answers.revoke': t('停止工作区外发'),
  'templateSubmission.approve': t('通过模板副本'), 'templateSubmission.reject': t('拒绝模板副本'),
  'spaceTemplate.draft': t('保存空间模板草稿'), 'spaceTemplate.publish': t('发布空间模板'), 'spaceTemplate.disable': t('停用空间模板'),
  'api.enable': t('启用开放 API'), 'api.disable': t('停用开放 API'), 'api.create': t('创建凭证'), 'api.rotate': t('轮换凭证'), 'api.revoke': t('撤销凭证'),
  ...apiActions,
  ...groupActions, 'groupHook.save': t('保存群推送授权'), 'groupHook.delete': t('删除群推送授权'),
  'connection.create': t('新增连接配置'), 'connection.update': t('修改连接配置'), 'connection.delete': t('删除连接配置'),
  'identity.test': t('测试连接'), 'identity.enable': t('启用登录'), 'identity.disable': t('停用登录'),
  'identity.login': t('第三方登录'), 'identity.link': t('绑定账号'), 'identity.unlink': t('解除绑定'),
  'backup.restore': t('恢复工作区备份'), 'backup.mail.resume': t('继续投递恢复前的邮件'), 'backup.mail.discard': t('丢弃恢复前的邮件'),
  'backup.settings': t('修改备份计划'), 'backup.request': t('请求立即备份'), 'backup.run': t('执行备份'),
  'attachment.index.enable': t('启用全文检索'), 'attachment.index.disable': t('停用全文检索'),
  'attachment.index.clear': t('清空附件索引'), 'attachment.index.rebuild': t('重建附件索引'),
  'attachment.index.exclude': t('修改附件索引排除规则'),
  'attachment.index.retry': t('重试附件提取'),
  'audit.retention': t('调整审计保留期'),
}
const spaceActions = {
  'groupHook.delivery': t('投递群通知'),
  'share.page': t('分享页面变更'),
  'share.settings': t('修改分享设置'),
  'answers.reserve': t('预留外部模型调用额度'),
  'review.settings': t('修改页面审阅设置'),
  'review.disable': t('停用页面审阅'),
  'review.approve': t('同意发布（待其他人审阅）'),
  'review.return': t('退回审阅草稿'),
  'review.publish': t('审阅通过并发布'),
  'review.transfer': t('转交审阅草稿'),
  'share.scope': t('修改分享范围'),
  'share.chapters': t('加入分享章节'),
  'share.decision': t('答复章节分享邀请'),
  'share.withdraw': t('撤回章节分享授权'),
  'page.reparent': t('更改上级页面'),
  'space.member.apply': t('申请加入空间'),
  'space.member.invite': t('邀请加入空间'),
  'space.member.withdraw': t('撤回加入申请'),
  'space.member.reject': t('拒绝加入申请'),
  'space.member.decline': t('拒绝加入邀请'),
  'space.member.cancel': t('取消加入邀请'),
  'space.member.join': t('加入空间'),
  'space.member.leave': t('退出空间'),
  'space.member.remove': t('移除空间成员'),
  'space.member.ban': t('禁止加入空间'),
  'space.member.unban': t('解除空间封禁'),
  'space.manager.invite': t('邀请共同管理空间'),
  'space.manager.accept': t('接受管理邀请'),
  'space.manager.decline': t('拒绝管理邀请'),
  'space.manager.cancel': t('取消管理邀请'),
  'space.manager.resign': t('退出空间管理'),
  'space.profile': t('修改空间开放设置'),
  'space.settings': t('修改空间设置'),
  'permissionSet.create': t('创建权限集合'),
  'permissionSet.update': t('修改权限集合'),
  'permissionSet.delete': t('删除权限集合'),
  'page.permissions': t('修改页面权限'),
  'page.trash': t('页面移入回收站'),
  'page.restore': t('从回收站恢复页面'),
  'page.purge': t('永久删除页面'),
  'page.export': t('导出页面'),
  'space.export': t('导出空间'),
  ...commonActions,
  'answers.allow': t('开启空间 AI 问答'), 'answers.revoke': t('关闭空间 AI 问答'),
  'answers.limits': t('更新空间 AI 上限'), 'answers.memberLimits': t('更新成员 AI 配额'),
  'templateSubmission.submit': t('提交模板副本'),
  'directoryTemplate.draft': t('保存目录模板草稿'), 'directoryTemplate.publish': t('发布目录模板'), 'directoryTemplate.disable': t('停用目录模板'),
  ...groupActions, 'groupHook.save': t('保存群推送订阅'), 'groupHook.delete': t('删除群推送订阅'), 'groupHook.retry': t('重试群推送'),
  'space.sharePolicy.update': t('修改站外分享规则'),
  'share.prepare': t('生成交付清单'), 'share.refresh': t('更新交付版本'), 'share.remove': t('移除交付分支'),
  'share.publish': t('发布固定分享'), 'share.consent': t('答复固定版本邀请'),
  'share.password': t('修改分享密码设置'),
  'share.create': t('创建分享链接'), 'share.expiry': t('修改链接有效期'), 'share.replace': t('换发分享链接'), 'share.revoke': t('取消分享'),
  'space.templates.draft': t('保存模板草稿'), 'space.templates.publish': t('发布页面模板'), 'space.templates.disable': t('停用页面模板'),
  'space.shortcuts.update': t('修改快捷入口'), 'template.create': t('从模板创建'),
  'space.tags.update': t('管理标签'), 'space.tags.rename': t('重命名标签'),
  'space.tags.merge': t('合并标签'), 'space.tags.remove': t('移除标签关联'),
  'page.archive.relocate': t('选择归档恢复位置'), 'share.exclude': t('阻止自动加入个人分享'),
  'page.archive.purge': t('永久删除归档页面'),
  'page.archive': t('归档页面'), 'page.unarchive': t('恢复归档'), 'share.trim': t('移除分享章节'),
  'page.move': t('批量移动'),
  'page.tags.add': t('批量添加标签'), 'page.tags.remove': t('批量移除标签'),
  'access.request': t('提交访问申请'), 'access.withdraw': t('撤回访问申请'),
  'access.approve': t('同意访问申请'), 'access.decline': t('拒绝访问申请'),
  'task.assign': t('指派任务'), 'task.reassign': t('改派任务'), 'task.remove': t('取消指派'),
  'task.reschedule': t('调整任务提醒'), 'task.complete': t('完成任务'), 'task.reopen': t('重开任务'),
  'task.feedback': t('提交完成反馈'),
  'feedback.handle': t('处理内容反馈'),
  'verification.handover': t('批量交接'),
  'verification.assign': t('设置复核'), 'verification.disable': t('停用复核'), 'verification.confirm': t('确认内容有效'),
  'history.label.update': t('修改版本信息'),
}
const results = { success: t('成功'), rejected: t('已拒绝'), failed: t('失败'), attempted: t('已尝试投递'), unknown: t('投递结果未知') }
const sharedObjects = { user: t('账号'), space: t('空间'), templateSubmission: t('模板副本') }
const workspaceObjects = {
  ...sharedObjects, workspace: t('工作区'), group: t('用户组'), signup: t('注册申请'),
  invitation: t('成员邀请'), backup: t('备份'), api: t('开放 API'), spaceTemplate: t('空间模板'),
}
const spaceObjects = {
  ...sharedObjects, permissionSet: t('权限集合'), share: t('站外分享'), page: t('页面'),
  history: t('版本'), template: t('页面模板'), directoryTemplate: t('目录模板'),
}
const backupStates = {
  verified: t('校验通过'), failed: t('备份失败，请检查存储空间和数据完整性'),
  rotation: t('校验通过，清理旧备份失败'), destination: t('备份目录不可用，请检查路径、权限和剩余空间'),
  interrupted: t('备份中断'),
}
const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'medium' })
const stamp = seconds => when.format(seconds * 1000)
const dateInput = date => new Date(date - date.getTimezoneOffset() * 60000).toISOString().slice(0, 10)
const start = (date, offset) => {
  const local = new Date(date + 'T00:00:00')
  return local.setDate(local.getDate() + offset) / 1000
}
const options = values => [['', t('全部')], ...Object.entries(values)]

// Only the mounted audit panel polls. In particular, a rejected check must
// invalidate a delayed query, export or retention preview for the old panel.
watchStatus(async () => document.querySelector('.settings-view > .audit-center')?.checkAccess?.(), 30000)

export function showAuditCenter(host, userId, spaces, current) {
  const title = spaces ? t('空间审计') : t('操作审计')
  const panel = e('section', { class: 'settings-panel audit-center', 'aria-label': title }, e('h1', {}, title))
  const actions = { ...(spaces ? spaceActions : workspaceActions), 'audit.export': t('导出审计记录') }
  const scope = spaces && select('space', spaces.map(space => [space.id, space.name]), { 'aria-label': t('空间') })
  if (scope && spaces.some(space => space.id === current)) scope.value = current
  const path = scope ? `/api/spaces/${scope.value}/audit` : '/api/admin/audit'
  scope?.addEventListener('change', () => showAuditCenter(host, userId, spaces, Number(scope.value)))
  const error = e('p', { role: 'alert' })
  const status = e('p', { role: 'status' })
  const earliest = e('p', { class: 'audit-earliest' })
  const rows = e('div', { class: 'audit-rows' })
  const policy = e('div')
  const more = button(t('加载更多'), () => load(next), { hidden: true })
  const save = button(t('导出 CSV'), exportCSV, { disabled: true })
  const from = input('from', { type: 'date', required: true })
  const until = input('until', { type: 'date', required: true })
  const action = select('action', options(actions))
  const result = select('result', options(results))
  const objects = scope ? spaceObjects : workspaceObjects
  const object = select('objectType', options(objects))
  const actor = input('actorId', { type: 'number', min: 0 })
  const target = input('objectId', { type: 'number', min: 0 })
  const request = input('requestId', { maxlength: 256 })
  const batch = input('batchId', { maxlength: 256 })
  const fields = e('div', { class: 'audit-filters' },
    scope ? field(t('空间'), scope) : null, field(t('开始日期'), from), field(t('结束日期'), until),
    field(t('动作'), action), field(t('结果'), result))
  const extra = e('div', { id: 'audit-extra', class: 'audit-filters', hidden: true }, field(t('操作人编号'), actor),
    field(t('对象类型'), object), field(t('对象编号'), target), field(t('请求编号'), request), field(t('批次或连接编号'), batch))
  const toggle = button(t('更多筛选条件'), () => expand(extra.hidden), { 'aria-expanded': 'false', 'aria-controls': 'audit-extra' })
  function expand(visible) {
    extra.hidden = !visible
    toggle.setAttribute('aria-expanded', String(visible))
    toggle.textContent = visible ? t('收起筛选条件') : t('更多筛选条件')
  }
  const filters = form(() => load(), [fields, extra, toggle], t('查询'))
  filters.append(button(t('重置'), () => { reset(); return load() }), save)
  const summary = e('p', { role: 'status' })
  panel.append(e('section', { class: 'settings-card' },
    e('h2', {}, scope ? t('当前空间的管理和页面操作') : t('工作区的系统操作')), earliest, filters,
    e('p', {}, t('按本地日期筛选。CSV 最多导出 5000 条记录，时间为 UTC。'))),
    status, error, summary, rows, more, policy)
  host.replaceChildren(panel)

  let next, query, firstDate, generation = 0, exporting = false
  function reset() {
    const today = new Date()
    until.value = dateInput(today)
    today.setDate(today.getDate() - 6)
    from.value = dateInput(today)
    action.value = result.value = object.value = actor.value = target.value = request.value = batch.value = ''
    expand(false)
  }
  function clear() {
    generation++
    save.disabled = true
    more.hidden = true
    rows.replaceChildren()
    summary.textContent = ''
    error.textContent = ''
    status.textContent = ''
  }
  filters.addEventListener('input', clear)

  function deny() {
    if (panel.isConnected) host.replaceChildren(e('p', { role: 'alert' }, t('无法确认审计权限，请刷新页面')))
  }
  function failure(reason) {
    if ([401, 403, 404].includes(reason.status)) deny()
    else error.textContent = reason.message
  }
  async function checkAccess() {
    if (!panel.isConnected) return false
    try {
      const response = await fetch(appPath(path + '?userId=' + userId), { method: 'HEAD' })
      if (response.ok) return panel.isConnected
    } catch {}
    deny()
    return false
  }
  panel.checkAccess = checkAccess
  async function authorized(data) {
    if (data.userId !== userId) { deny(); return false }
    return checkAccess()
  }

  function eventRow(item) {
    const connection = item.action.startsWith('groupHook.') || item.action.startsWith('mattermost.')
    const detail = (label, value) => [e('dt', {}, label), e('dd', {}, value)]
    return e('details', {},
      e('summary', {}, e('time', {}, stamp(item.created)), e('strong', {}, actions[item.action] || item.action),
        e('span', { 'data-result': item.result }, results[item.result] || item.result),
        e('span', {}, item.actorId ? t`操作人 #${item.actorId}` : t('系统')),
        e('span', {}, objects[item.objectType] || item.objectType, ' #', item.objectId)),
      item.backupState ? e('p', {}, backupStates[item.backupState]) : null,
      e('dl', {}, detail(t('事件编号'), item.eventId), detail(t('动作'), item.action),
        detail(t('来源'), item.source), detail(t('变更字段'), item.fields || '—'),
        detail(t('请求编号'), item.requestId), detail(connection ? t('连接编号') : t('批次编号'), item.batchId || '—')),
      button(t('查看同一请求'), () => {
        reset()
        expand(true)
        from.value = firstDate
        request.value = item.requestId
        return load()
      }))
  }
  async function load(cursor) {
    if (!panel.isConnected) return
    if (!cursor) {
      clear()
      query = new URLSearchParams({ userId, from: start(from.value, 0), until: start(until.value, 1) })
      for (const [name, value] of new FormData(filters)) {
        if (value.trim() && !['space', 'from', 'until'].includes(name)) query.set(name, value.trim())
      }
    }
    const current = generation
    more.disabled = true
    const params = new URLSearchParams(query)
    if (cursor) params.set('cursor', cursor)
    try {
      const page = await api(path + '?' + params)
      if (!(await authorized(page)) || current !== generation) return
      earliest.textContent = page.earliest ? t`最早保留的记录来自 ${stamp(page.earliest)}` : t('此范围内还没有审计记录')
      firstDate = dateInput(new Date(page.earliest * 1000))
      rows.append(...page.items.map(eventRow))
      summary.textContent = rows.childElementCount ? t`已显示 ${rows.childElementCount} 条记录` : t('没有符合条件的记录')
      next = page.next
      more.hidden = !next
      save.disabled = exporting || !rows.childElementCount
      if (page.days && !policy.childElementCount) showRetention(page.days)
    } catch (reason) {
      if (current === generation || [401, 403, 404].includes(reason.status)) failure(reason)
    } finally {
      if (current === generation) more.disabled = false
    }
  }

  async function exportCSV() {
    if (exporting) return
    exporting = true
    const current = generation
    save.disabled = true
    error.textContent = ''
    try {
      const response = await fetch(appPath(path + '/export?' + query), { method: 'POST' })
      if (!response.ok) {
        if ([401, 403, 404].includes(response.status)) return deny()
        throw new Error((await response.json()).error)
      }
      const csv = await response.blob()
      if (await checkAccess() && current === generation) downloadFile('audit.csv', csv, 'text/csv;charset=utf-8')
    } catch (reason) {
      if (current === generation || [401, 403, 404].includes(reason.status)) failure(reason)
    } finally {
      exporting = false
      save.disabled = !rows.childElementCount
    }
  }

  function showRetention(days) {
    const duration = input('days', { type: 'number', min: 1, max: 3650, required: true, value: days })
    const preview = e('div', { role: 'status' })
    const settings = form(() => change(), [field(t('保留天数'), duration)], t('预览清理'))
    const submit = settings.querySelector('[type=submit]')
    duration.addEventListener('input', () => { preview.replaceChildren(); status.textContent = '' })
    async function change(token) {
      const days = Number(duration.value)
      const body = { userId, days, token }
      preview.replaceChildren()
      error.textContent = status.textContent = ''
      duration.disabled = submit.disabled = true
      try {
        const data = await api(path + '/retention', { method: token ? 'PUT' : 'POST', body })
        if (!(await authorized(data))) return
        if (!token) {
          preview.append(e('p', {}, t`将永久删除 ${data.affected} 条审计记录。`),
            button(t('确认保留并清理'), () => change(data.token), { class: 'primary' }))
        } else {
          reset()
          await load()
          status.textContent = t('保留期已更新')
        }
      } catch (reason) {
        failure(reason)
      } finally {
        duration.disabled = submit.disabled = false
      }
    }
    policy.append(e('section', { class: 'settings-card' }, e('h2', {}, t('审计保留期')),
      e('p', {}, t('适用于工作区和所有空间。确认后立即清理过期记录，备份副本按独立策略保留。')), settings, preview))
  }
  reset()
  return load()
}
