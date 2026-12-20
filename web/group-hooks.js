import { api, appPath, button, dialog, downloadFile, element as e, field, form, input, notice, sessionScope, watchStatus, workspaceScope } from './dom.js'
import { languages, locale, t } from './i18n.js'
import { select } from './select.js'
import './group-hooks.css'

const kinds = {
  published: t('正式发布'), review: t('审阅结果'), version: t('命名版本'), comment: t('评论动态'), test: t('测试连接'),
}
const results = {
  sent: t('已发送'), retry: t('等待重试'), failed: t('重试已用尽'),
  connection: t('连接被拒绝，请检查并重新测试。'), unknown: t('接收结果未知，重试时可能重复。'),
}
const platforms = { feishu: t('飞书'), mattermost: 'Mattermost', generic: t('通用 HTTPS') }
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

export async function showGroupHooks(host, spaces, current) {
  const admin = !spaces
  const title = admin ? t('群推送授权') : t('空间群推送')
  const list = e('div', { class: 'hook-cards' })
  const panel = e('section', { class: 'settings-panel group-settings', 'aria-label': title, 'data-admin': admin },
    e('h1', {}, title), e('p', {}, admin ? t('仅可批准服务器预设的群目标。测试通过后，选择允许的空间和事件。')
      : t('每个目标独立订阅。测试使用虚构事件，启用后仅推送新事件。')), e('p', {}, disclosure))
  const space = spaces && picker('space', spaces.map(row => [row.id, row.name]), current)
  if (space) {
    space.addEventListener('change', load)
    panel.append(field(t('空间'), space))
  }
  host.append(panel)
  panel.append(button(t('刷新'), load), list)

  let request = 0
  async function load() {
    const token = ++request
    const path = admin ? '/api/admin/group-hooks' : '/api/spaces/' + space.value + '/group-hooks'
    if (space) panel.dataset.space = space.value
    list.replaceChildren()
    try {
      const data = await api(path)
      if (token !== request || !panel.isConnected) return
      if (data.pages) data.byID = new Map(data.pages.map(row => [row.id, row]))
      if (!data.connections.length) list.append(e('p', {}, admin ? t('服务器尚未配置群推送目标。') : t('本空间暂无获批的群推送目标。')))
      for (const item of data.connections) list.append(card(item, data, path, token))
    } catch (error) {
      if (token === request) list.replaceChildren(e('p', { role: 'alert' }, error.message))
    }
  }

  function card(item, data, path, token) {
    const section = e('section', { class: 'settings-card', 'aria-label': item.destination },
      e('h2', {}, item.destination),
      e('p', {}, [platforms[item.platform], item.host, item.enabled ? t('已启用') : t('未启用')].join(' · ')),
      !admin ? e('p', {}, t`待发送 ${item.pending || 0}，失败 ${item.failed || 0}`) : null,
      results[item.result] ? e('p', {}, results[item.result], ' · ', when(item.updated)) : null,
      item.cooldown * 1000 > Date.now() ? e('p', {}, t`已限流，最早可在 ${when(item.cooldown)} 重试。`) : null)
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
        if (token === request) {
          await load()
          notice(action === 'test' ? t('测试通过') : t('设置已保存'))
        }
      } catch (error) {
        if (token === request && [401, 403, 404, 409, 502].includes(error.status)) await load()
        throw error
      }
    }
    const actions = e('div', { class: 'hook-actions' }, button(t('测试连接'), () => submit('test')))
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
      const settings = form((values, fields) => {
        const ids = name => fields.getAll(name).map(Number)
        const body = { enabled: !!values.enabled, kinds: fields.getAll('kinds') }
        if (admin) body.spaces = ids('spaces')
        else Object.assign(body, {
          name: values.name, authorizer: Number(values.authorizer), template: values.template,
          language: values.language, retries: Number(values.retries), roots: ids('roots'),
        })
        const scope = !admin && !body.roots.length ? t('将订阅整个空间。') : ''
        confirm(item.destination, scope + cancellation, () => submit('save', body))
      }, [
        admin ? choices(t('空间'), data.spaces.map(row => check('spaces', row.name, item.spaces.includes(row.id), row.id)))
          : subscriptionFields(values, data),
        choices(t('通知事件'), options.map(key => check('kinds', kinds[key], values.kinds.includes(key), key))),
        check('enabled', t('启用连接'), values.enabled, 'on', !item.tested),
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
    return section
  }
  await load()
}

function rootChoices(item, data) {
  const label = t('目录及子页（不选则为全空间）')
  const option = (id, selected) => {
    const row = data.byID.get(id)
    return check('roots', row ? row.title + ' #' + id : t`页面 #${id} 已不可用，请重新选择。`, selected, id)
  }
  if (data.pages.length <= 100 && item.roots.every(id => data.byID.has(id))) {
    return choices(label, data.pages.map(row => option(row.id, item.roots.includes(row.id))))
  }

  // Selected pages stay in the form, including unavailable pages. Silently
  // dropping the last root would turn a scoped rule into a space-wide rule.
  const selected = new Set(item.roots)
  const search = input('search', { type: 'search', 'aria-label': t('查找页面'), placeholder: t('查找页面') })
  const status = e('small', { role: 'status' })
  const options = e('div', { class: 'hook-options' })
  function render() {
    const query = search.value.trim().toLocaleLowerCase(locale)
    const nodes = Array.from(selected, id => option(id, true))
    const limit = nodes.length + 50
    for (const row of data.pages) {
      if (nodes.length >= limit) break
      if (selected.has(row.id) || !(row.title + ' #' + row.id).toLocaleLowerCase(locale).includes(query)) continue
      const label = option(row.id, false)
      label.querySelector('input').disabled = selected.size >= 100
      nodes.push(label)
    }
    status.textContent = t`已选 ${selected.size}/100，另显示前 50 项匹配结果。`
    options.replaceChildren(...nodes)
  }
  search.addEventListener('input', render)
  options.addEventListener('change', event => {
    const id = Number(event.target.value)
    if (event.target.checked) selected.add(id)
    else selected.delete(id)
    render()
    options.querySelector('[value="' + id + '"]')?.focus({ preventScroll: true })
  })
  render()
  return e('fieldset', {}, e('legend', {}, label), search, status, options)
}

function subscriptionFields(item, data) {
  return [
    field(t('连接名称'), input('name', { required: true, maxlength: 80, value: item.name || item.destination })),
    field(t('授权人'), picker('authorizer', data.managers.map(row => [row.id, row.name]), item.authorizer)),
    rootChoices(item, data),
    field(t('推送语言'), picker('language', languages, item.name ? item.language : locale)),
    field(t('消息模板'), picker('template', [['standard', t('标准（含已配置的登录入口）')], ['compact', t('精简（不含入口）')]], item.template)),
    field(t('重试策略'), picker('retries', [[0, t('不自动重试')], [1, t('1 分钟')], [2, t('1、5 分钟')], [3, t('1、5、30 分钟')]], item.retries)),
  ]
}
