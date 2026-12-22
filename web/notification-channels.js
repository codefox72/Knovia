import { api, button, element as e, input, notice } from './dom.js'
import { t } from './i18n.js'
import { icon } from './icons.js'
import { switchIndicator } from './switch.js'
import './notification-channels.css'

export const channelPath = '/api/account/notification-channels'

// Use the same event names in connection permissions and personal preferences.
export const notificationLabels = {
  mention: t('正文提及我'), commentReply: t('有人回复我的评论'), commentResolved: t('评论已解决'),
  commentReopened: t('评论重新打开'), pageWatch: t('关注更新摘要'),
  reviewRequest: t('收到审阅邀请'), reviewInvite: t('草稿转交给我'), reviewBlocked: t('审阅中断，需要处理'),
  reviewResult: t('我的草稿被退回或已发布'), reviewComment: t('收到审阅意见'), draftMember: t('被加入草稿'),
  pageTask: t('任务指派、提醒和完成反馈'), pageVerification: t('文档负责人和复核提醒'), pageFeedback: t('内容反馈和处理结果'),
  pageAccessRequest: t('页面访问申请待审批'), pageAccessResult: t('我的页面访问申请有结果'),
  shareInvite: t('收到站外分享邀请'), pageShared: t('我创建的页面被他人对外分享'), shareResult: t('分享授权处理结果'),
  shareExpiry: t('我的站外分享即将到期'), shareRevoked: t('我的分享链接或授权被撤销'),
  spaceMember: t('我加入了空间'), spaceUpdate: t('空间动态'), personalQuota: t('跨空间个人总额'),
  memberQuota: t('本空间成员配额'), spaceQuota: t('空间总配额'),
  spaceTrashed: t('申请删除的空间已移入回收站'), spacePurged: t('申请删除的空间已永久删除'),
  spaceDeletionCancelled: t('我的空间删除申请已撤销'),
  signupApproval: t('新用户注册申请（待审批）'), spaceDeletion: t('空间删除申请（待审批）'),
  backupFailure: t('自动备份异常'), providerFailure: t('身份源故障'), groupHookFailure: t('空间群推送失败'),
  mattermostFailure: t('私信连接已停用'),
}

const groups = [
  ['collaboration', t('协作'), ['mention', 'commentReply', 'commentResolved', 'commentReopened', 'pageWatch']],
  ['review', t('审阅'), ['reviewRequest', 'reviewInvite', 'reviewBlocked', 'reviewResult', 'reviewComment', 'draftMember']],
  ['tasks', t('任务与复核'), ['pageTask', 'pageVerification', 'pageFeedback', 'pageAccessRequest', 'pageAccessResult']],
  ['sharing', t('分享'), ['shareInvite', 'pageShared', 'shareResult', 'shareExpiry', 'shareRevoked']],
  ['spaces', t('空间与存储'), ['spaceMember', 'spaceUpdate', 'personalQuota', 'memberQuota', 'spaceQuota',
    'spaceTrashed', 'spacePurged', 'spaceDeletionCancelled']],
  ['management', t('管理提醒'), ['signupApproval', 'spaceDeletion', 'backupFailure', 'providerFailure', 'groupHookFailure', 'mattermostFailure']],
]

const serviceNames = { slack: 'Slack', rocketchat: 'Rocket.Chat', mattermost: 'Mattermost' }
const channels = ['mail', 'direct']
const names = { mail: t('邮件'), direct: t('私信') }

export function channelPreferences(data, account, reload, result) {
  const binding = data.direct
  const verified = binding.verified && binding.connections.find(item => item.key === binding.key)
  const bound = Boolean(verified)
  const connection = verified || (binding.connections.length === 1 ? binding.connections[0] : null)
  const inactive = binding.inactiveGrant && !binding.connections.length
  const directState = inactive ? t('未启用') : !binding.connections.length ? t('未授权') : !connection ? t('待绑定') : t('受限')
  const mailHint = t('工作区尚未配置邮件服务。请联系工作区管理员。')
  const directHint = inactive ? t('请联系工作区管理员启用私信连接，启用后即可绑定收件账号。')
    : !binding.connections.length ? t('暂无获授权的连接，请联系工作区管理员。')
    : !connection ? t('有多个可用连接，请先绑定一个，再选择该连接允许的通知类型。')
      : t('管理员未向此连接开放标为“受限”的通知类型。')
  const provider = serviceNames[connection?.platform] || 'Mattermost'
  const choices = { mail: new Set(data.mailKinds), direct: new Set(data.directKinds) }
  const available = { mail: data.mailConfigured ? data.availableMail : [], direct: connection ? data.availableDirect : [] }
  const restricted = connection && data.kinds.some(kind => !data.mailOnly.includes(kind) && !available.direct.includes(kind))
  const toggles = {}, counts = {}, states = {}
  const status = e('span', { role: 'status' })
  const outcome = e('div', { class: 'channel-outcome', 'aria-live': 'polite' })
  const categories = e('div', { class: 'channel-groups', role: 'group', 'aria-label': t('通知分类') })
  const table = e('table', { 'aria-label': t('按通知类型选择接收渠道') })
  const help = e('p', { class: 'channel-help' })
  const undo = button(t('撤销更改'), () => restore(false))
  const reset = button(t('恢复默认'), () => restore(true))
  const save = button(t('保存通知偏好'), persist, { class: 'primary' })
  reset.disabled = !data.mailConfigured && !available.direct.length && !bound
  const manage = button(bound || !binding.connections.length ? t('管理') : t('绑定私信'), openAccount, { class: 'channel-link' })
  const editor = e('div', { class: 'channel-editor' })
  let active, current, dirty = false

  function channelCard(key, glyph, name, detail) {
    const mail = key === 'mail'
    toggles[key] = input(key + 'Enabled', { type: 'checkbox', role: 'switch', checked: data[key + 'Enabled'],
      'aria-label': mail ? t('启用邮件通知') : t('启用私信通知'), disabled: mail ? !data.mailConfigured : !bound, onchange: () => update() })
    states[key] = e('span')
    counts[key] = e('small')
    return e('section', { class: 'channel-card', 'aria-label': names[key] },
      e('div', { class: 'channel-heading' }, e('h2', {}, icon(glyph), names[key]),
        e('label', {}, switchIndicator(states[key], toggles[key]))),
      e('div', { class: 'channel-account' }, e('span', {}, name),
        !mail && (binding.connections.length || binding.key || binding.result) ? manage : null),
      counts[key], !mail && restricted ? e('small', {}, directHint) : null, detail)
  }

  function openAccount() {
    if (dirty) return notice(t('请先保存或撤销通知偏好的更改。'))
    editor.hidden = true
    account.hidden = false
    account.querySelector('input, .select-trigger, button.danger')?.focus()
  }

  function restore(defaults) {
    for (const key of channels) {
      choices[key] = new Set(defaults ? [] : data[key + 'Kinds'])
      toggles[key].checked = defaults ? key === 'mail' && data.mailConfigured : data[key + 'Enabled']
    }
    draw(active)
  }

  function update(message) {
    const via = [t('站内')]
    dirty = false
    for (const key of channels) {
      const selected = choices[key]
      const on = toggles[key].checked
      const ready = key === 'mail' ? data.mailConfigured : bound
      const saved = data[key + 'Kinds']
      dirty ||= on !== data[key + 'Enabled'] || saved.length !== selected.size || saved.some(k => !selected.has(k))
      states[key].textContent = ready ? (on ? t('已开启') : t('已暂停'))
        : key === 'mail' ? t('未配置') : binding.connections.length ? t('未绑定') : directState
      const count = t`已选 ${selected.size} 项通知`
      counts[key].textContent = !ready && key === 'mail' ? mailHint
        : !ready && !connection ? directHint
          : !ready ? count + ' · ' + t('验证账号并开启私信后生效。')
            : (key === 'direct' ? t('已验证') + ' · ' : '') + count + (on ? '' : ' · ' + t('恢复后生效'))
      if (ready && on && selected.has(current)) via.push(key === 'mail' ? names.mail : provider + ' ' + names.direct)
      const items = [...table.querySelectorAll(`tbody input[name="${key}"]:enabled`)]
      const bulk = table.querySelector(`thead input[name="${key}"]`)
      for (const item of items) item.checked = selected.has(item.value)
      const n = items.filter(item => item.checked).length
      bulk.disabled = !items.length
      bulk.checked = n > 0 && n === items.length
      bulk.indeterminate = n > 0 && n < items.length
    }
    for (const row of table.tBodies[0].rows) row.toggleAttribute('data-current', row.dataset.kind === current)
    outcome.replaceChildren(icon('bell'), e('span', {}, notificationLabels[current]), '→', e('strong', {}, via.join(' ＋ ')))
    editor.toggleAttribute('data-dirty', dirty)
    status.textContent = message || (dirty ? t('有未保存的更改') : t('仅对新通知生效'))
    undo.disabled = save.disabled = !dirty
  }

  function draw(group) {
    // A shorter table can shrink the scroll range and move the tabs under the
    // pointer. Keep just enough height to preserve the current scroll position.
    const scroll = window.scrollY
    if (editor.isConnected) {
      const below = document.documentElement.scrollHeight - window.innerHeight - scroll
      const height = editor.getBoundingClientRect().height
      editor.style.minHeight = scroll > 0 ? Math.ceil(Math.max(0, height - below)) + 'px' : ''
    }
    active = group
    const [id, , events] = group
    current = events[0]
    for (const tab of categories.children) tab.setAttribute('aria-pressed', String(tab.dataset.category === id))
    const head = channels.map(key => {
      const kinds = events.filter(k => available[key].includes(k))
      const all = input(key, { type: 'checkbox', 'aria-label': key === 'mail' ? t('全选本组邮件') : t('全选本组私信'),
        onchange() {
          for (const k of kinds) this.checked ? choices[key].add(k) : choices[key].delete(k)
          current = kinds[0]
          update()
        } })
      return e('th', { scope: 'col' }, e('label', { title: all.getAttribute('aria-label') }, all, names[key]))
    })
    const management = id === 'management'
    const rows = events.map(kind => {
      const label = notificationLabels[kind]
      const preview = () => { current = kind; update() }
      const cells = channels.map(key => {
        if (key === 'direct' && data.mailOnly.includes(kind)) return e('td', {}, e('small', {}, t('仅邮件')))
        const disabled = !available[key].includes(kind)
        const reason = key === 'mail' ? mailHint : directHint
        const box = input(key, { type: 'checkbox', value: kind, 'aria-label': label + ' · ' + names[key],
          disabled, 'aria-description': disabled ? reason : null,
          onchange() {
            this.checked ? choices[key].add(kind) : choices[key].delete(kind)
            preview()
          } })
        const hint = disabled ? e('small', {}, key === 'mail' ? t('未配置') : directState) : null
        return e('td', {}, e('label', { title: disabled ? reason : null }, box, hint))
      })
      return e('tr', { 'data-kind': kind }, e('th', { scope: 'row' }, button(label, preview),
        kind === 'pageWatch' ? e('small', {}, t('每日汇总为一封邮件，无更新时不发送。')) : null), cells)
    })
    table.replaceChildren(e('thead', {}, e('tr', {}, e('th', { scope: 'col' }, t('通知类型')), head)), e('tbody', {}, rows))
    help.textContent = management ? t('审批和故障提醒可能涉及整个工作区，当前只发到站内和邮件。')
      : id === 'spaces' ? t('私信只转发部分空间动态。空间删除后无法核对原有授权，删除申请的处理结果只发到站内和邮件。')
        : t('私信只向已验证的账号发送授权范围内的通用提醒，不含页面内容。')
    update()
    // WebKit can reset the viewport during table replacement even if the new table is taller.
    if (editor.isConnected && scroll !== window.scrollY) window.scrollTo(window.scrollX, scroll)
  }

  async function persist() {
    if (!dirty || editor.inert) return
    editor.inert = true
    const body = { revision: data.revision }
    for (const key of channels) {
      body[key + 'Enabled'] = toggles[key].checked
      body[key + 'Kinds'] = [...choices[key]]
    }
    try {
      data = await api(channelPath, { method: 'PUT', body })
      update(t('通知偏好已保存'))
    } catch (error) {
      if ([401, 403].includes(error.status)) return location.reload()
      status.replaceChildren(error.message)
      if (error.status === 409) status.append(button(t('重新加载'), reload))
    } finally {
      editor.inert = false
    }
  }

  const accountName = connection
    ? [provider, connection.name, bound ? binding.username : null].filter((part, i, all) => part && all.indexOf(part) === i).join(' · ')
    : inactive ? t('你已在授权名单中') : t('尚未绑定收件账号')
  editor.append(e('div', { class: 'channel-cards' }, channelCard('mail', 'mail', data.email),
    channelCard('direct', 'comment', accountName, result)), categories,
    e('div', { class: 'channel-matrix' }, table, outcome), help,
    e('div', { class: 'channel-actions' }, reset, status, undo, save))
  for (const [id, title, kinds] of groups) {
    const events = kinds.filter(kind => data.kinds.includes(kind))
    if (!events.length) continue
    const group = [id, title, events]
    categories.append(button(title, () => draw(group), { 'data-category': id }))
    active ??= group
  }
  draw(active)
  account.hidden = true
  return e('div', { class: 'channel-preferences' }, editor, account)
}
