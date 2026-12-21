import { switchState } from './switch.js'
import { api, button, dialog, element as e, field, form, input, notice, sessionScope, watchStatus, workspaceScope } from './dom.js'
import { locale, t } from './i18n.js'
import { select } from './select.js'
import './mattermost.css'

const kinds = {
  mention: t('正文提及'), commentReply: t('评论回复'), commentResolved: t('评论已解决'), commentReopened: t('评论重新打开'),
  reviewRequest: t('审阅请求'), reviewInvite: t('草稿转交'), reviewBlocked: t('审阅中断'), reviewResult: t('审阅结果'),
  reviewComment: t('审阅意见'), draftMember: t('加入草稿'), shareInvite: t('分享邀请'), pageShared: t('页面已分享'),
  shareResult: t('分享处理结果'), shareRevoked: t('分享撤销'), pageWatch: t('关注更新摘要'), personalQuota: t('跨空间个人总额'),
  memberQuota: t('本空间成员配额'), spaceQuota: t('空间总配额'), spaceMember: t('加入空间'), spaceUpdate: t('空间动态'),
}

const results = {
  tested: t('测试通过'), sent: t('已发送'), retry: t('等待重试'), failed: t('重试已用尽'),
  revoked: t('授权已撤销或连接已停用，恢复授权后请重新验证。'),
  expired: t('验证已到期，请重新验证。'), recipient: t('收件账号不可用，已暂停转发。请检查并重新验证。'),
  connection: t('连接被拒绝，已停用。请检查配置并重新测试。'),
  unknown: t('接收结果未知，重试时可能重复。'),
}

watchStatus(async () => {
  const panel = document.querySelector('.mattermost-settings')
  if (!panel) return
  try {
    const session = await api('/api/session')
    if (panel.isConnected && (sessionScope(session) !== workspaceScope || (panel.hasAttribute('data-admin') && !session.user.admin))) location.reload()
  } catch { /* All writes also verify the current session. */ }
})

function checkbox(name, label, checked, value = 'on') {
  return e('label', { class: 'mm-option' }, input(name, { type: 'checkbox', value, checked }), e('span', {}, label))
}

function choices(label, nodes, action) {
  return e('fieldset', {}, e('legend', {}, label), action, e('div', { class: 'mm-grid' }, nodes))
}

function kindOptions(allowed, selected) {
  const nodes = allowed.filter(key => Object.hasOwn(kinds, key)).map(key => checkbox('kinds', kinds[key], selected.includes(key), key))
  return choices(t('通知类型'), nodes, button(t('全部允许的类型'), () => {
    for (const node of nodes) {
      const type = node.querySelector('input')
      if (!type.disabled) type.checked = true
    }
  }, { class: 'mm-all' }))
}

function lastResult(item) {
  if (!results[item.result]) return null
  return e('p', {}, results[item.result], item.updated ? ' · ' + new Date(item.updated * 1000).toLocaleString(locale) : '')
}

function confirmAction(title, text, action) {
  const error = e('p', { role: 'alert', class: 'account-form-error' })
  const modal = dialog(title, form(async () => {
    try { await action(); modal.close() } catch (failure) { error.textContent = failure.message }
  }, [e('p', {}, text), error], t('确认保存')))
}

export async function showMattermost(host, admin, manager) {
  const path = admin ? '/api/admin/mattermost' : '/api/account/mattermost'
  const title = t('私信通知')
  const entries = e('div')
  const error = e('p', { class: 'account-form-error', role: 'alert' })
  const panel = admin ? e('div', { class: 'mattermost-settings', 'data-admin': true }, error, entries) : e('section', { class: 'settings-panel mattermost-settings', 'aria-label': title },
    e('h1', {}, title),
    e('p', {}, t('站内通知会保留，邮件设置独立生效。开启后仅转发新通知。')),
    e('p', {}, t('只向已验证的用户名发送通用提醒和已配置的通知中心入口，不包含页面内容。')),
    error, entries)
  host.append(panel)

  async function load() {
    try {
      const data = await api(path)
      const directory = admin && data.connections.length ? await api('/api/admin') : null
      if (!panel.isConnected) return
      error.textContent = ''
      entries.replaceChildren()
      if (admin) {
        for (const item of data.connections) {
          const status = [lastResult(item), e('p', {}, t`待发送 ${item.pending}，失败 ${item.failed}`)]
          entries.append(manager.card('direct', { platform: 'mattermost', ...item }, adminEntry(item, data.kinds, directory), status))
        }
      } else entries.append(memberEntry(data))
    } catch (failure) {
      if ([401, 403].includes(failure.status)) return location.reload()
      entries.replaceChildren()
      error.textContent = failure.message
    } finally {
      manager?.update()
    }
  }

  async function submit(item, body) {
    const url = admin ? path + '/' + encodeURIComponent(item.key) : path
    const details = admin ? { revision: item.revision } : { key: item?.key }
    try {
      const result = await api(url, { method: 'POST', body: { ...details, ...body } })
      if (body.action === 'test' || body.action === 'preview') return result
      await load()
      notice(body.action === 'verify' ? t('测试通过') : t('设置已保存'))
    } catch (failure) {
      if ([401, 403].includes(failure.status)) return location.reload()
      if ([404, 409, 502].includes(failure.status)) await load()
      throw failure
    }
  }

  function challenge(item, data, onEdit) {
    const area = e('div', { class: 'mm-check' })
    const slack = item.platform === 'slack'
    const rocket = item.platform === 'rocketchat'
    const label = slack ? t('Slack 成员 ID') : rocket ? t('Rocket.Chat 用户名') : t('Mattermost 用户名')
    const username = input('username', { required: true, maxlength: slack ? 32 : rocket ? 65 : 23, autocomplete: 'off',
      placeholder: slack ? 'U0123456789' : '@alice', value: data?.key === item.key ? data.username : '' })
    function normalize(value) {
      if (slack) return value.trim().toUpperCase()
      const handle = value.trim().replace(/^@/, '')
      return rocket ? handle : handle.toLowerCase()
    }
    const changed = () => data?.username && (data.key !== item.key || normalize(username.value) !== normalize(data.username))
    if (onEdit) username.addEventListener('input', () => onEdit(changed()))
    async function send() {
      const target = username.value
      await submit(item, { action: 'test', username: target })
      if (!area.isConnected) return
      if (changed()) onEdit?.(true)
      const code = input('code', { required: true, inputmode: 'numeric', autocomplete: 'one-time-code', pattern: '[0-9]{6}', maxlength: 6 })
      area.replaceChildren(form(async values => {
        code.value = ''
        await submit(item, { action: 'verify', username: target, code: values.code })
      }, [e('p', {}, t`请在 5 分钟内输入发给 ${target} 的验证码。`), field(t('私信验证码'), code),
        button(t('返回'), load)], t('验证账号')))
      code.focus()
    }
    area.append(form(() => {
      if (changed()) return confirmAction(t('更换收件账号'), t('将停止原账号的转发并取消排队中的私信。新账号需要重新验证。'), send)
      return send()
    }, [field(label, username)], data?.verified && data.key === item.key ? t('再次测试') : t('发送测试私信')))
    return area
  }

  function adminEntry(item, allowed, directory) {
    const card = e('div', {}, item.platform === 'rocketchat' ? e('p', {}, t('请先在 Rocket.Chat 中允许覆盖目标频道，否则私信可能发到默认频道。')) : null,
      e('p', {}, t('请先用本人账号确认验证码到达私信。')), challenge(item))
    if (item.failed && item.enabled) card.append(button(t('重试失败的投递'), () => submit(item, { action: 'retry' })))
    if (!item.tested) return card
    const scope = (label, name, rows) => choices(label, rows.map(row =>
      checkbox(name, row.email ? row.name + ' · ' + row.email : row.name, item[name].includes(row.id), row.id)))
    const settings = form(async (values, data) => {
      const ids = name => data.getAll(name).map(Number)
      const body = { members: ids('members'), groups: ids('groups'), spaces: ids('spaces'), enabled: !!values.enabled,
        kinds: data.getAll('kinds'), personal: !!values.personal }
      const impact = await submit(item, { action: 'preview', ...body })
      if (!settings.isConnected) return
      confirmAction(t('预览授权'), t`保存后有 ${impact.members} 位成员可使用此连接，将取消 ${impact.cancelled} 条投递。`, () => submit(item, { action: 'save', ...body }))
    }, [scope(t('成员'), 'members', directory.users), directory.groups.length ? scope(t('用户组'), 'groups', directory.groups) : null,
      scope(t('空间'), 'spaces', directory.spaces), checkbox('personal', t('允许无空间归属的个人总额提醒'), item.personal),
      kindOptions(allowed, item.kinds), checkbox('enabled', t('启用连接'), item.enabled)], t('预览授权'))
    settings.classList.add('mm-scope')
    const personal = settings.querySelector('[name=personal]')
    const quota = settings.querySelector('[value=personalQuota]')
    if (quota) {
      function allowQuota() {
        quota.disabled = !personal.checked
        if (quota.disabled) quota.checked = false
      }
      personal.addEventListener('change', allowQuota)
      allowQuota()
    }
    card.append(settings)
    return card
  }

  function memberEntry(data) {
    const card = e('section', { class: 'settings-card' }, lastResult(data))
    if (data.connections.length) {
      const selector = select('connection', data.connections.map(item => [item.key, item.name]), { 'aria-label': t('私信连接') })
      if (data.connections.some(item => item.key === data.key)) selector.value = data.key
      const controls = e('div')
      function choose() {
        const item = data.connections.find(row => row.key === selector.value)
        const forward = item.platform === 'slack' ? t('同时发到 Slack') : item.platform === 'rocketchat' ? t('同时发到 Rocket.Chat') : t('同时发到 Mattermost')
        const prefs = form((values, fields) => submit(item, { action: 'save', username: data.username, enabled: !!values.enabled, kinds: fields.getAll('kinds') }),
          [checkbox('enabled', forward, data.enabled), kindOptions(item.kinds, data.kinds)], t('保存'))
        prefs.classList.add('mm-scope')
        const bound = data.verified && data.key === item.key
        const info = bound ? e('p', {}, t('已验证'), ' · ', data.username, ' · ', t('私信转发'), ' · ', switchState(data.enabled),
          data.expires ? ' · ' + t`请于 ${new Date(data.expires * 1000).toLocaleDateString(locale)} 前重新验证` : '') : null
        controls.replaceChildren(challenge(item, data, edited => { prefs.hidden = edited }))
        if (bound) controls.append(info, prefs)
      }
      selector.addEventListener('change', choose)
      choose()
      card.append(field(t('私信连接'), selector), controls)
    } else card.append(e('p', {}, t('暂无获授权的连接，请联系工作区管理员。')))
    if (data.key || data.result === 'revoked') card.append(button(t('解除绑定'), () =>
      confirmAction(t('解除绑定'), t('将清除收件账号并取消排队中的私信。'), () => submit(null, { action: 'unbind' })), { class: 'danger' }))
    return card
  }

  await load()
}
