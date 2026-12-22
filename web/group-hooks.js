import { api, appPath, button, dialog, downloadFile, element as e, field, form, input, notice, sessionScope, watchStatus, workspaceScope, pageTitle } from './dom.js'
import { languages, locale, t } from './i18n.js'
import { select } from './select.js'
import { webhookSwitch } from './webhook-controls.js'
import './group-hooks.css'

const kinds = {
  published: t('正式发布'), review: t('审阅结果'), version: t('命名版本'), comment: t('评论动态'), test: t('测试连接'),
}
const results = {
  sent: t('已发送'), retry: t('等待重试'), failed: t('重试已用尽'),
  connection: t('连接被拒绝，请检查并重新测试。'), unknown: t('接收结果未知，重试时可能重复。'),
}
const platforms = { feishu: t('飞书'), mattermost: 'Mattermost', generic: t('通用 HTTPS'), slack: 'Slack', rocketchat: 'Rocket.Chat' }
const disclosure = t('仅发送事件类别、时间、事件编号和可选的登录入口。不会发送标题、正文、评论、草稿、附件或公开链接。')

watchStatus(async () => {
  const panel = document.querySelector('.group-settings')
  if (!panel) return
  try {
    const session = await api('/api/session')
    if (panel.isConnected && (sessionScope(session) !== workspaceScope || (panel.hasAttribute('data-admin') && !session.user.admin))) location.reload()
    if (panel.dataset.space) {
      const spaces = await api('/api/spaces')
      if (panel.isConnected && !spaces.some(row => row.id === Number(panel.dataset.space) && row.manageable)) location.reload()
    }
  } catch { /* Session and roles are checked again on each request. */ }
})

function check(name, label, checked, value = 'on', disabled = false) {
  return e('label', { class: 'hook-check' }, input(name, { type: 'checkbox', checked, value, disabled }), e('span', {}, label))
}

function choices(label, items) {
  return e('fieldset', {}, e('legend', {}, label), e('div', { class: 'hook-options' }, items))
}

function picker(name, options, value) {
  const node = select(name, options)
  if (options.some(([key]) => key === value)) node.value = value
  return node
}

function confirm(title, message, action) {
  const error = e('p', { role: 'alert' })
  const modal = dialog(title, form(async () => {
    try { await action(); modal.close() } catch (failure) { error.textContent = failure.message }
  }, [e('p', {}, disclosure), e('p', {}, message), error], t('确认保存')))
}

const when = seconds => new Date(seconds * 1000).toLocaleString(locale)

function safeRows(logs) {
  return logs.map(log => ({
    event: log.event, kind: log.kind, created: log.created, status: log.status, duration: log.duration, attempt: log.attempt,
  }))
}

function logs(item, submit) {
  const rows = safeRows(item.logs)
  return e('details', {}, e('summary', {}, t('投递记录')),
    rows.length ? [
      button(t('导出记录'), async () => {
        const fresh = await submit('export')
        if (fresh) downloadFile('deliveries.json', JSON.stringify(safeRows(fresh), null, 2), 'application/json')
      }),
      e('ol', {}, rows.map(row => e('li', {},
        [when(row.created), kinds[row.kind], results[row.status], t`第 ${row.attempt} 次尝试`, row.duration + ' ms'].join(' · '),
        e('br'), e('code', {}, row.event)))),
    ] : e('p', {}, t('暂无投递记录')))
}

export async function showGroupHooks(host, spaces, current, manager) {
  const admin = !spaces
  const title = admin ? t('群推送授权') : t('空间群推送')
  const list = e('div', { class: 'hook-cards' })
  const panel = admin ? e('div', { class: 'group-settings', 'data-admin': true }) : e('section', { class: 'settings-panel group-settings', 'aria-label': title },
    e('h1', {}, title), e('p', {}, t('每个目标独立订阅。测试使用虚构事件，启用后仅推送新事件。')), e('p', {}, disclosure))
  const space = spaces && picker('space', spaces.map(row => [row.id, row.name]), current)
  if (space) {
    space.addEventListener('change', load)
    panel.append(field(t('空间'), space))
  }
  host.append(panel)
  if (!admin) panel.append(button(t('刷新'), load))
  panel.append(list)

  let request = 0
  async function load() {
    const token = ++request
    const path = admin ? '/api/admin/group-hooks' : '/api/spaces/' + space.value + '/group-hooks'
    if (space) panel.dataset.space = space.value
    list.replaceChildren()
    try {
      const data = await api(path)
      if (token !== request || !panel.isConnected) return
      const rows = admin ? data.spaces : data.pages
      data.byID = new Map([...(rows || []), ...(data.selectedPages || [])].map(row => [row.id, row]))
      if (!admin && !data.connections.length) list.append(e('p', {}, t('本空间暂无获批的群推送目标。')))
      for (const item of data.connections) list.append(card(item, data, path, token))
    } catch (error) {
      if (token === request) list.replaceChildren(e('p', { role: 'alert' }, error.message))
    } finally {
      manager?.update()
    }
  }

  function card(item, data, path, token) {
    const status = [
      results[item.result] ? e('p', {}, results[item.result], ' · ', when(item.updated)) : null,
      item.cooldown * 1000 > Date.now() ? e('p', {}, t`已限流，最早可在 ${when(item.cooldown)} 重试。`) : null,
    ]
    const section = admin ? e('div', {}, e('p', {}, disclosure)) : e('section', { class: 'settings-card', 'aria-label': item.destination },
      e('h2', {}, item.destination),
      e('p', {}, [platforms[item.platform], item.host, item.enabled ? t('已启用') : t('未启用')].join(' · ')),
      e('p', {}, t`待发送 ${item.pending || 0}，失败 ${item.failed || 0}`), status)
    const canRoute = ['mattermost', 'rocketchat'].includes(item.platform)
    const savedChannel = (admin ? item.defaultChannel : item.channel) || ''
    const channel = canRoute && (!admin || !item.configVersion)
      ? input('channel', { maxlength: 129, autocomplete: 'off', value: savedChannel,
        placeholder: !admin && item.defaultChannel ? '#' + item.defaultChannel : t('使用 Webhook 自带频道') }) : null
    const channelData = () => {
      if (!channel) return {}
      const value = channel.value.trim()
      if (admin || value) return { channel: value }
      return { channel: '', expectedDefault: item.defaultChannel || '' }
    }
    const target = () => {
      const name = (channel?.value ?? savedChannel).trim().replace(/^#/, '')
      if (name) return t('推送到') + ' #' + name
      return !admin && item.defaultChannel ? t('使用工作区默认频道') + ' #' + item.defaultChannel : t('使用 Webhook 自带频道')
    }
    if (canRoute) {
      const hint = e('strong', { 'aria-live': 'polite' }, target())
      channel?.addEventListener('input', () => { hint.textContent = target() })
      section.append(e('div', { class: 'hook-channel' },
        channel ? field(admin ? t('默认推送频道（选填）') : t('空间推送频道（选填）'), channel) : null,
        hint, channel ? e('span', {}, t('填写频道名，可带 #。空间可单独指定，两处都留空时使用 Webhook 自带频道。')) : null,
        e('span', {}, item.platform === 'rocketchat'
          ? t('指定频道需在 Rocket.Chat 允许覆盖目标频道。请试发并在目标频道核对。')
          : t('使用频道网址末尾的名称。请确认 Mattermost 允许覆盖频道，并在目标频道核对测试消息。'))))
    }
    async function submit(action, values = {}) {
      if (!section.isConnected || token !== request) return
      try {
        const url = path + '/' + encodeURIComponent(item.key)
        const result = await api(url, { method: 'POST', body: { revision: item.revision, action, ...values } })
        if (action === 'export') {
          const access = await fetch(appPath(url + '?revision=' + item.revision), {
            method: 'HEAD', headers: { 'X-Knovia-Workspace': workspaceScope },
          })
          if (!access.ok && token === request) await load()
          return access.ok && token === request && section.isConnected ? result : null
        }
        if (action === 'test' && values.channel !== undefined) {
          if (token === request) notice(t('测试请求成功，请在目标频道核对。频道修改尚未保存。'))
          return
        }
        if (token === request) {
          await load()
          notice(action === 'test' ? t('测试通过') : t('设置已保存'))
        }
      } catch (error) {
        if (token === request && ([401, 403, 404, 409].includes(error.status) || (error.status === 502 && values.channel === undefined))) await load()
        throw error
      }
    }
    const actions = e('div', { class: 'hook-actions' }, button(t('测试连接'), () => {
      const draft = channel?.value.trim()
      const changed = channel && draft !== savedChannel && !(savedChannel && draft === '#' + savedChannel)
      return submit('test', changed ? channelData() : {})
    }))
    const cancellation = t('停用、删除或更改订阅会取消相关的待发和失败任务。外部已收到的消息无法撤回。')
    if (item.enabled) actions.append(button(t('暂停'), () => confirm(item.destination, cancellation, () => submit('pause'))))
    if (!admin && item.enabled && item.failed) actions.append(button(t('重试失败的投递'), () =>
      confirm(item.destination, t('接收结果未知，重试时可能重复。'), () => submit('retry'))))
    if (admin ? item.tested || item.spaces.length : item.name) {
      actions.append(button(admin ? t('删除授权') : t('删除订阅'), () =>
        confirm(item.destination, cancellation, () => submit('delete')), { class: 'danger' }))
    }
    section.append(actions, logs(item, submit))
    const fields = e('div')
    section.append(fields)
    function edit(values) {
      const options = admin ? data.kinds : item.approved
      const scope = scopeChoices(values, data, admin, path, load)
      const settings = form((values, fields) => {
        const ids = name => fields.getAll(name).map(Number)
        const body = { enabled: !!values.enabled, kinds: fields.getAll('kinds') }
        Object.assign(body, channelData())
        if (admin) body.spaces = scope.selected ? [...scope.selected] : ids('spaces')
        else Object.assign(body, {
          name: values.name, authorizer: Number(values.authorizer), template: values.template,
          language: values.language, retries: Number(values.retries), roots: ids('roots'),
        })
        const warning = !admin && !body.roots.length ? t('将订阅整个空间。') : ''
        confirm(item.destination, (canRoute ? target() + ' · ' : '') + warning + cancellation, () => submit('save', body))
      }, [
        admin ? scope : subscriptionFields(values, data, scope),
        choices(admin ? t('允许空间订阅的事件') : t('本空间订阅的事件'), options.map(key => check('kinds', kinds[key], values.kinds.includes(key), key))),
        admin ? webhookSwitch(t('启用此群推送连接'), values.enabled,
          t('启用后，所选空间的管理员可在「空间群推送」中订阅事件。停用会暂停所有空间在此连接上的订阅。'), !item.tested)
          : webhookSwitch(t('启用本空间的群推送'), values.enabled,
            t('只影响本空间向此目标推送的新事件。停用会取消本空间在此目标的待发消息。'), !item.tested),
      ], t('保存'))
      fields.replaceChildren(settings)
    }
    if (!admin) {
      const sources = data.connections.filter(c => c.key !== item.key && c.name)
      if (sources.length) {
        const source = picker('source', sources.map(c => [c.key, c.name + ' · ' + c.destination]))
        section.insertBefore(e('div', { class: 'hook-actions' }, field(t('复制来源'), source), button(t('复制配置'), () => {
          const original = sources.find(c => c.key === source.value)
          edit({ ...original, enabled: false })
        })), fields)
      }
    }
    edit(item)
    return admin ? manager.card('group', item, section, status) : section
  }
  await load()
}

function scopeChoices(item, data, admin, path, reload) {
  const name = admin ? 'spaces' : 'roots'
  const label = admin ? t('可使用此连接的空间') : t('目录及子页（不选则为全空间）')
  const initial = admin ? data.spaces : data.pages
  const selected = new Set(item[name])
  const option = (id, checked) => {
    const row = data.byID.get(id)
    const text = admin ? row?.name || '#' + id : row ? pageTitle(row.title) + ' #' + id : t`页面 #${id} 已不可用，请重新选择。`
    return check(name, text, checked, id, !admin && !checked && selected.size >= 100)
  }
  if (!data.next && item[name].every(id => data.byID.has(id))) {
    return choices(label, initial.map(row => check(name, admin ? row.name : pageTitle(row.title) + ' #' + row.id, selected.has(row.id), row.id)))
  }

  // Keep the selected IDs separate from the current results. In particular,
  // losing the last root during a search would broaden a rule to all pages.
  const find = admin ? t('查找空间') : t('查找页面')
  const search = input('search', { type: 'search', maxlength: 128, 'aria-label': find, placeholder: find })
  const status = e('small', { role: 'status' })
  const options = e('div', { class: 'hook-options' })
  const pager = e('div', { class: 'hook-actions' })
  const scope = e('fieldset', {}, e('legend', {}, label), search, status, options, pager)
  scope.selected = selected
  let rows = initial
  let next = data.next
  let cursors = [0]
  let generation = 0
  let timer
  function render() {
    const ids = new Set(Array.from(selected).slice(0, 100))
    for (const row of rows) ids.add(row.id)
    options.replaceChildren(...Array.from(ids, id => option(id, selected.has(id))))
    status.textContent = admin ? t`已选 ${selected.size} 个空间，可按名称或编号查找。` : t`已选 ${selected.size} / 100 页`
    pager.replaceChildren()
    if (cursors.length > 1) pager.append(button(t('上一页'), () => fetchRows(cursors.slice(0, -1))))
    if (next) pager.append(button(t('下一页'), () => fetchRows([...cursors, next])))
  }
  async function fetchRows(stack) {
    if (!scope.isConnected) return
    const token = ++generation
    const params = new URLSearchParams({ picker: '1', query: search.value.trim(), after: stack.at(-1) })
    try {
      const result = await api(path + '?' + params)
      if (token !== generation || !scope.isConnected) return
      cursors = stack
      rows = result.rows
      next = result.next
      for (const row of rows) data.byID.set(row.id, row)
      render()
    } catch (error) {
      if (token !== generation || !scope.isConnected) return
      if ([401, 403, 404].includes(error.status)) return reload()
      status.textContent = error.message
    }
  }
  search.addEventListener('input', () => {
    ++generation
    clearTimeout(timer)
    pager.replaceChildren()
    status.textContent = t('正在加载…')
    timer = setTimeout(() => fetchRows([0]), 150)
  })
  options.addEventListener('change', event => {
    const id = Number(event.target.value)
    if (event.target.checked) selected.add(id)
    else selected.delete(id)
    render()
    options.querySelector('[value="' + id + '"]')?.focus({ preventScroll: true })
  })
  render()
  return scope
}

function subscriptionFields(item, data, scope) {
  return [
    field(t('连接名称'), input('name', { required: true, maxlength: 80, value: item.name || item.destination })),
    field(t('授权人'), picker('authorizer', data.managers.map(row => [row.id, row.name]), item.authorizer)),
    scope,
    field(t('推送语言'), picker('language', languages, item.name ? item.language : locale)),
    field(t('消息模板'), picker('template', [['standard', t('标准（含已配置的登录入口）')], ['compact', t('精简（不含入口）')]], item.template)),
    field(t('重试策略'), picker('retries', [[0, t('不自动重试')], [1, t('1 分钟')], [2, t('1、5 分钟')], [3, t('1、5、30 分钟')]], item.retries)),
  ]
}
