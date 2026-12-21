import { api, appPath, button, downloadFile, element as e, field, form, input, watchStatus } from './dom.js'
import { locale, t } from './i18n.js'
import { apiActions } from './api-activity.js'
import { select } from './select.js'
import './audit-center.css'

const groupActions = {
  'groupHook.test': t('测试群推送'), 'groupHook.pause': t('暂停群推送'), 'groupHook.export': t('导出群推送记录'),
}
const workspaceActions = {
  'answers.destination.configure': t('配置外部问答模型'), 'answers.destination.remove': t('移除外部问答模型'),
  'answers.allow': t('允许工作区外发'), 'answers.revoke': t('停止工作区外发'),
  'templateSubmission.approve': t('通过模板副本'), 'templateSubmission.reject': t('拒绝模板副本'),
  'spaceTemplate.draft': t('保存空间模板草稿'), 'spaceTemplate.publish': t('发布空间模板'), 'spaceTemplate.disable': t('停用空间模板'),
  'api.enable': t('启用开放 API'), 'api.disable': t('停用开放 API'), 'api.create': t('创建凭证'), 'api.rotate': t('轮换凭证'), 'api.revoke': t('撤销凭证'),
  ...apiActions,
  ...groupActions, 'groupHook.save': t('保存群推送授权'), 'groupHook.delete': t('删除群推送授权'),
  'identity.test': t('测试连接'), 'identity.enable': t('启用登录'), 'identity.disable': t('停用登录'),
  'identity.login': t('第三方登录'), 'identity.link': t('绑定账号'), 'identity.unlink': t('解除绑定'),
  'backup.restore': t('恢复工作区备份'), 'backup.mail.resume': t('继续投递恢复前的邮件'), 'backup.mail.discard': t('丢弃恢复前的邮件'),
  'backup.settings': t('修改备份计划'), 'backup.request': t('请求立即备份'), 'backup.run': t('执行备份'),
  'attachment.index.enable': t('启用全文检索'), 'attachment.index.disable': t('停用全文检索'),
  'attachment.index.clear': t('清空附件索引'), 'attachment.index.rebuild': t('重建附件索引'),
  'attachment.index.retry': t('重试附件提取'),
  'audit.retention': t('调整审计保留期'),
}
const spaceActions = {
  'answers.allow': t('允许此空间外发'), 'answers.revoke': t('停止此空间外发'),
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
const results = { success: t('成功'), rejected: t('已拒绝'), failed: t('失败') }
const objects = { templateSubmission: t('模板副本'), api: t('开放 API'), share: t('站外分享'), workspace: t('工作区'), space: t('空间'), backup: t('备份'), history: t('版本'), page: t('页面'), template: t('页面模板'), directoryTemplate: t('目录模板'), spaceTemplate: t('空间模板') }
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
  const object = select('objectType', options(scope
    ? { templateSubmission: objects.templateSubmission, space: objects.space, share: objects.share, page: objects.page, history: objects.history, template: objects.template, directoryTemplate: objects.directoryTemplate }
    : { templateSubmission: objects.templateSubmission, workspace: objects.workspace, backup: objects.backup, api: objects.api, spaceTemplate: objects.spaceTemplate }))
  const actor = input('actorId', { type: 'number', min: 0 })
  const target = input('objectId', { type: 'number', min: 0 })
  const request = input('requestId', { maxlength: 256 })
  const batch = input('batchId', { maxlength: 256 })
  const fields = e('div', { class: 'audit-filters' },
    scope ? field(t('空间'), scope) : null, field(t('开始日期'), from), field(t('结束日期'), until),
    field(t('动作'), action), field(t('结果'), result))
  const extra = e('div', { id: 'audit-extra', class: 'audit-filters', hidden: true }, field(t('操作人编号'), actor),
    field(t('对象类型'), object), field(t('对象编号'), target), field(t('请求编号'), request), field(t('批次编号'), batch))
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
    const detail = (label, value) => [e('dt', {}, label), e('dd', {}, value)]
    return e('details', {},
      e('summary', {}, e('time', {}, stamp(item.created)), e('strong', {}, actions[item.action] || item.action),
        e('span', { 'data-result': item.result }, results[item.result] || item.result),
        e('span', {}, item.actorId ? t`操作人 #${item.actorId}` : t('系统')),
        e('span', {}, objects[item.objectType] || item.objectType, ' #', item.objectId)),
      item.backupState ? e('p', {}, backupStates[item.backupState]) : null,
      e('dl', {}, detail(t('事件编号'), item.eventId), detail(t('动作'), item.action),
        detail(t('来源'), item.source), detail(t('变更字段'), item.fields || '—'),
        detail(t('请求编号'), item.requestId), detail(t('批次编号'), item.batchId || '—')),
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
