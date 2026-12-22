import { channelPath, channelPreferences, notificationLabels } from './notification-channels.js'
import { api, button, dialog, element as e, field, form, input, notice, personName, sessionScope, watchStatus, workspaceScope } from './dom.js'
import { locale, t } from './i18n.js'
import { select } from './select.js'
import { webhookSwitch } from './webhook-controls.js'
import './mattermost.css'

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

function grantScope(item, directory) {
  const title = t('私信授权范围')
  const tabs = e('div', { role: 'tablist', 'aria-label': title, class: 'mm-tabs' })
  const node = e('section', { class: 'mm-grants' }, e('h3', {}, title), tabs)
  const selected = {}
  const panes = []
  const pageSize = 8

  function activate(index) {
    panes.forEach((pane, i) => {
      pane.hidden = i !== index
      tabs.children[i].tabIndex = i === index ? 0 : -1
      tabs.children[i].setAttribute('aria-selected', String(i === index))
    })
  }

  function add(name, label, heading, hint, placeholder, rows) {
    const index = panes.length
    const id = 'mm-' + item.key + '-' + name
    const ids = selected[name] = new Set(item[name])
    const badge = e('span', { 'aria-hidden': 'true' })
    function count() {
      badge.textContent = ids.size
      const summary = t`已选 ${ids.size} / ${rows.length} 项`
      tab.title = summary
      tab.setAttribute('aria-label', label + ' · ' + summary)
    }
    const tab = button([label, badge], () => activate(index), {
      role: 'tab', id: id + '-tab', 'aria-controls': id,
      onkeydown(event) {
        const n = panes.length
        const next = { ArrowLeft: (index + n - 1) % n, ArrowRight: (index + 1) % n, Home: 0, End: n - 1 }[event.key]
        if (next == null) return
        event.preventDefault()
        activate(next)
        tabs.children[next].focus()
      },
    })
    count()
    tabs.append(tab)

    let page = 0
    const search = e('input', { type: 'search', placeholder, 'aria-label': placeholder,
      oninput: filter, onkeydown(event) { if (event.key === 'Enter') event.preventDefault() } })
    const only = e('input', { type: 'checkbox', onchange: filter })
    const list = e('div', { class: 'mm-grid' })
    const previous = button(t('上一页'), () => { page--; draw() })
    const next = button(t('下一页'), () => { page++; draw() })
    const number = e('span', { role: 'status' })
    const pager = e('div', { class: 'mm-pages' }, previous, number, next)
    const pane = e('div', { role: 'tabpanel', id, 'aria-labelledby': tab.id },
      e('p', {}, hint),
      e('div', { class: 'mm-filter' }, search, e('label', { class: 'mm-option' }, only, t('仅看已选'))),
      e('fieldset', { 'aria-label': heading }, list), pager)
    panes.push(pane)
    node.append(pane)

    function filter() {
      page = 0
      draw()
    }
    function draw() {
      const query = search.value.toLowerCase().trim()
      const matches = rows.filter(row => (!only.checked || ids.has(row.id)) &&
        (!query || [row.name, row.email].some(value => value?.toLowerCase().includes(query))))
      const pages = Math.ceil(matches.length / pageSize)
      page = Math.max(0, Math.min(page, pages - 1))
      pager.hidden = pages <= 1
      number.textContent = (page + 1) + ' / ' + pages
      previous.disabled = page === 0
      next.disabled = page >= pages - 1
      list.replaceChildren()
      if (!matches.length) list.append(e('p', { role: 'status' }, t('没有匹配的结果')))
      for (const row of matches.slice(page * pageSize, (page + 1) * pageSize)) {
        const description = row.email ? [personName(row), e('small', {}, row.email)] : row.name
        const option = checkbox(name, description, ids.has(row.id), row.id)
        option.addEventListener('change', event => {
          if (event.target.checked) ids.add(row.id)
          else ids.delete(row.id)
          count()
          if (only.checked) {
            const rowIndex = [...list.children].indexOf(option)
            draw()
            const neighbor = list.children[Math.min(rowIndex, list.childElementCount - 1)]
            const focus = neighbor?.querySelector('input') || only
            focus.focus({ preventScroll: true })
          }
        })
        list.append(option)
      }
    }
    draw()
    return () => {
      activate(index)
      tab.focus()
      tab.scrollIntoView({ block: 'center' })
    }
  }

  add('members', t('成员'), t('可使用此连接的成员'), t('勾选需要单独授权的成员。已通过用户组获得授权的成员无需重复勾选。'),
    t('搜索姓名或邮箱'), directory.users)
  add('groups', t('用户组'), t('可使用此连接的用户组'), t('勾选用户组可授权组内所有成员，包括以后加入的人。重复授权不会重复发送。'),
    t('搜索用户组'), directory.groups)
  const showSpaces = add('spaces', t('空间'), t('允许转发通知的空间'), t('只转发成员在所选空间中有权收到的通知。选择空间不会授予访问权限。'),
    t('搜索空间'), directory.spaces)
  activate(0)
  node.append(e('p', {}, t('成员需在「设置 → 个人 → 通知偏好」验证收件账号、开启私信并自行选择通知类型。')))
  return { node, showSpaces, ids: name => [...selected[name]].sort((a, b) => a - b) }
}

function kindOptions(allowed, selected) {
  const nodes = allowed.filter(key => key !== 'personalQuota' && Object.hasOwn(notificationLabels, key))
    .map(key => checkbox('kinds', notificationLabels[key], selected.includes(key), key))
  const status = e('span', { 'aria-live': 'polite' })
  const list = choices(t('成员可选的空间通知类型'), nodes, button(t('全部开放'), () => {
    for (const box of boxes) box.checked = true
    refresh()
  }, { class: 'mm-all' }))
  const boxes = [...list.querySelectorAll('input')]
  function refresh() {
    const count = boxes.filter(box => box.checked).length
    status.textContent = count === boxes.length ? t('全部开放，由成员自选') : t`已开放 ${count} / ${boxes.length} 类`
  }
  list.addEventListener('change', refresh)
  refresh()
  return e('details', { class: 'mm-types' },
    e('summary', {}, t('高级设置 · 限制空间通知类型'), status),
    e('p', {}, t('仅在需要禁止某类通知发往此服务时取消勾选。保存后会取消该类型已有的私信订阅和待发消息。')),
    list)
}

function lastResult(item) {
  if (!results[item.result]) return null
  return e('p', {}, results[item.result], item.updated ? ' · ' + new Date(item.updated * 1000).toLocaleString(locale) : '')
}

function confirmAction(title, text, action, { submitLabel = t('确认保存'), back } = {}) {
  const error = e('p', { role: 'alert', class: 'account-form-error' })
  const modal = dialog(title, form(async () => {
    try { await action(); modal.close() } catch (failure) { error.textContent = failure.message }
  }, [e('p', {}, text), error,
    back ? button(back.label, () => { modal.close(); back.run() }) : null], submitLabel))
}

export async function showMattermost(host, admin, manager) {
  const path = admin ? '/api/admin/mattermost' : '/api/account/mattermost'
  const title = t('通知偏好')
  const entries = e('div')
  const error = e('p', { class: 'account-form-error', role: 'alert' })
  const panel = admin ? e('div', { class: 'mattermost-settings', 'data-admin': true }, error, entries) : e('section', { class: 'settings-panel mattermost-settings', 'aria-label': title },
    e('h1', {}, title),
    e('p', { class: 'channel-intro' }, t('站内通知始终保留。邮件和私信可以同时选择，也可以都不选。账号安全邮件不受影响。')),
    error, entries)
  if (!admin) entries.append(e('p', { role: 'status' }, t('正在加载通知偏好…')))
  host.append(panel)

  async function load() {
    try {
      const data = await api(admin ? path : channelPath)
      const directory = admin && data.connections.length ? await api('/api/admin') : null
      if (!panel.isConnected) return
      error.textContent = ''
      entries.replaceChildren()
      if (admin) {
        for (const item of data.connections) {
          const status = [lastResult(item), e('p', {}, t`待发送 ${item.pending}，失败 ${item.failed}`)]
          entries.append(manager.card('direct', { platform: 'mattermost', ...item }, adminEntry(item, data.kinds, directory), status))
        }
      } else entries.append(channelPreferences(data, memberEntry(data.direct), load, lastResult(data.direct)))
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

  function challenge(item, data) {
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
    async function send() {
      const target = username.value
      await submit(item, { action: 'test', username: target })
      if (!area.isConnected) return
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
    const { node, ids, showSpaces } = grantScope(item, directory)
    const stopWarning = t('停用会取消此连接的待发私信。重新启用后，成员需要重新验证收件账号。')
    const types = kindOptions(allowed, item.kinds)
    const enable = webhookSwitch(t('启用此私信连接'), item.enabled, item.enabled ? stopWarning : t('启用并保存后，获得授权的成员才能绑定此连接。'))
    const chooseSpace = t('请选择允许转发通知的空间，或单独允许跨空间个人存储用量提醒。')
    const disabledHint = t('连接未启用。保存设置后，名单中的成员仍无法绑定。')
    const hint = e('p', { class: 'mm-grant-hint', role: 'status' })
    const toggle = enable.querySelector('input')
    function refreshHint() {
      hint.hidden = toggle.checked
      hint.textContent = item.enabled ? stopWarning : disabledHint
    }
    toggle.addEventListener('change', refreshHint)
    refreshHint()
    const settings = form(async (values, data) => {
      const body = { members: ids('members'), groups: ids('groups'), spaces: ids('spaces'), enabled: !!values.enabled,
        kinds: data.getAll('kinds'), personal: !!values.personal }
      if (body.enabled && !body.members.length && !body.groups.length) return notice(t('请至少选择一位成员或一个用户组。'))
      if (body.enabled && !body.spaces.length) {
        if (!body.personal) {
          showSpaces()
          return notice(chooseSpace)
        }
        body.kinds = []
      }
      if (body.personal) body.kinds.push('personalQuota')
      if (body.enabled && !body.kinds.length) {
        types.open = true
        return notice(t('请在高级设置中至少开放一种通知类型。'))
      }
      const impact = await submit(item, { action: 'preview', ...body })
      if (!settings.isConnected) return
      const save = () => submit(item, { action: 'save', ...body })
      if (!body.enabled) {
        const missingSpace = !body.spaces.length && !body.personal
        const summary = t`授权名单包含 ${impact.grantedMembers} 位有效成员（已去重）。`
        const warning = item.enabled ? t`停用将取消 ${impact.cancelled} 条待发私信。重新启用后，成员需要重新验证收件账号。` : disabledHint
        const guide = missingSpace ? chooseSpace : t('如需让成员绑定，请打开「启用此私信连接」并保存。')
        confirmAction(t('预览授权'), [summary, ' ', warning, ' ', guide], save, {
          submitLabel: item.enabled ? t('确认停用') : t('仅保存设置'),
          back: missingSpace ? { label: t('返回选择空间'), run: showSpaces } : {
            label: t('返回启用连接'), run() {
              toggle.focus()
              enable.scrollIntoView({ block: 'center' })
            },
          },
        })
        return
      }
      const summary = [t`保存后有 ${impact.members} 位成员可使用此连接。`, t`将取消 ${impact.cancelled} 条投递。`].join(locale === 'en' ? ' ' : '')
      const warning = !body.spaces.length ? t('此连接只允许跨空间个人存储用量提醒。') : ''
      confirmAction(t('预览授权'), [summary, ' ', warning], save)
    }, [
      enable,
      node,
      e('section', { class: 'mm-grants' },
        checkbox('personal', t('允许跨空间个人存储用量提醒'), item.personal && item.kinds.includes('personalQuota')),
        e('p', {}, t('此提醒汇总成员在所有空间的存储用量，不受上方空间选择限制。'))),
      types, hint,
    ], t('预览授权'))
    settings.classList.add('mm-scope')
    card.append(settings)
    return card
  }

  function memberEntry(data) {
    const card = e('section', { class: 'settings-card channel-manage', 'aria-label': t('管理私信账号') },
      e('div', { class: 'channel-heading' }, e('h2', {}, t('管理私信账号')), button(t('取消'), load)),
      data.connections.length ? e('p', {}, t('仅显示工作区管理员已授权给你的可用连接。')) : lastResult(data),
      data.verified ? e('p', {}, t('更换账号会停止原账号的转发并清空订阅。新账号验证后，请重新选择通知类型。')) : null,
      data.verified && data.expires ? e('p', {}, t`请于 ${new Date(data.expires * 1000).toLocaleDateString(locale)} 前重新验证`) : null)
    if (data.connections.length) {
      const selector = select('connection', data.connections.map(item => [item.key, item.name]), { 'aria-label': t('私信连接') })
      if (data.connections.some(item => item.key === data.key)) selector.value = data.key
      const controls = e('div')
      function choose() {
        const item = data.connections.find(row => row.key === selector.value)
        controls.replaceChildren(challenge(item, data))
      }
      selector.addEventListener('change', choose)
      choose()
      card.append(field(t('私信连接'), selector), controls)
    }
    if (data.key || data.result === 'revoked') card.append(button(t('解除绑定'), () =>
      confirmAction(t('解除绑定'), t('将清除收件账号并取消排队中的私信。'), () => submit(null, { action: 'unbind' })), { class: 'danger' }))
    return card
  }

  await load()
}
