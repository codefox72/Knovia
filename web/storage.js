import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, field, form, input, notice, personName } from './dom.js'
import { limitReset } from './answer-limits.js'
import { aiMeter, aiSummary, editMemberAI, memberAIColumns } from './answer-members.js'
import { icon } from './icons.js'
import { select } from './select.js'
import './storage.css'

const MiB = 1024 ** 2
const GiB = 1024 ** 3
const path = '/api/admin/storage'
const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 })
export function bytes(n) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let i = 0
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++ }
  return number.format(n) + ' ' + units[i]
}

function quotaWarning(percent, warning) {
  return percent >= 100 ? t('已达配额') : percent >= 90 ? t('存储空间即将用尽') : percent >= warning ? t('接近配额') : ''
}

const personalPath = space => '/api/account/storage' + (space ? '?space=' + space : '')
const sources = { system: t('跟随系统'), space: t('跟随空间'), member: t('单独设置') }

export async function notifyStorageWarning(space) {
  const data = await api(personalPath(space))
  const message = data.limit && quotaWarning(data.used / data.limit * 100, data.warning)
  const alerts = []
  if (message) alerts.push([t('跨空间个人总额'), message, bytes(data.used) + ' / ' + bytes(data.limit)].join(' · '))
  const m = data.member
  if (m?.limit && quotaWarning(m.used / m.limit * 100, data.warning)) alerts.push([t('本空间成员配额'), quotaWarning(m.used / m.limit * 100, data.warning), bytes(m.used) + ' / ' + bytes(m.limit)].join(' · '))
  if (alerts.length) notice(alerts.join('　'))
}

function usage({ used, limit, reserved }, warning) {
  const percent = limit ? used / limit * 100 : 0
  const warningText = quotaWarning(percent, warning)
  return e('div', { class: 'storage-usage' },
    e('span', {}, bytes(used), ' / ', limit ? bytes(limit) : t('不限')),
    limit ? e('progress', { max: limit, value: Math.min(used, limit), 'aria-label': t('存储用量') }) : null,
    limit && used > limit ? e('small', { class: 'storage-critical' }, t('已超出'), ' ', bytes(used - limit)) : null,
    reserved ? e('small', {}, t('其中上传预留'), ' ', bytes(reserved)) : null,
    warningText ? e('strong', { class: percent >= 90 ? 'storage-critical' : '', role: 'status' }, warningText) : null)
}

export async function showPersonalUsage(panel) {
  let data, answers
  try {
    [data, answers] = await Promise.all([api('/api/account/storage?view=spaces'), api('/api/account/answers/limits')])
  } catch (error) {
    panel.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => showPersonalUsage(panel)))
    return
  }
  const aiBySpace = new Map(answers.spaces.map(item => [item.space, item]))
  const total = { usedCalls: 0, usedTokens: 0, reported: 0, supportsTokens: false }
  let other = data.used
  for (const space of data.spaces) {
    other -= space.used
    const ai = aiBySpace.get(space.space)
    if (!ai) continue
    total.usedCalls += ai.usedCalls
    total.usedTokens += ai.usedTokens
    total.reported += ai.reported
    total.supportsTokens ||= ai.supportsTokens
  }

  const storage = t('存储用量')
  const calls = t('今日 AI 调用')
  const tokens = t('今日 Token')
  const cell = (label, ...contents) => e('td', { 'data-label': label }, ...contents)
  const hint = text => text ? e('small', { class: 'usage-hint' }, text) : null
  function storageCell(item, overall) {
    const exceeded = item.limit && item.used >= item.limit
    const help = overall ? t('个人总额不足，请联系系统管理员') : t('本空间成员额度不足，请联系空间管理员')
    const remaining = item.limit && !exceeded ? t('剩余配额') + ' ' + bytes(item.limit - item.used) : ''
    const details = [sources[item.source], remaining].filter(Boolean).join(' · ')
    return cell(storage, usage(item, data.warning), hint(exceeded ? help : details))
  }
  function aiCells(ai, overall = false) {
    const state = overall ? '' : !ai ? t('AI 未开启') : !ai.enabled ? t('空间 AI 未开启') : ai.disabled ? t('已禁用 AI') : ''
    if (!overall && state && !ai?.usedCalls) return e('td', { colspan: 2, class: 'usage-off', 'data-label': 'AI' }, state)
    const limits = !overall && !state
    const source = limits ? (ai.inherited ? t('跟随空间默认') : t('单独设置')) : ''
    const note = limits && ai.spaceBlocked ? t('相关空间的今日 AI 额度已用完。') : source
    return [
      cell(calls, aiMeter(ai, 'calls', limits), overall ? null : hint(state || note)),
      cell(tokens, ai.supportsTokens || ai.reported ? aiMeter(ai, 'tokens', limits && ai.supportsTokens)
        : e('span', { class: 'usage-off' }, ai.usedCalls ? t('未返回') : '—'))
    ]
  }
  const table = e('table', { class: 'usage-table', 'aria-label': t('各空间用量') },
    e('thead', {}, e('tr', {}, [t('空间'), storage, calls, tokens].map(name => e('th', { scope: 'col' }, name)))),
    e('tbody', {},
      e('tr', { class: 'usage-total' }, e('th', { scope: 'row' }, t('全部空间')), storageCell(data, true), aiCells(total, true)),
      data.spaces.map(item => e('tr', {}, e('th', { scope: 'row' }, item.name), storageCell(item, false),
        aiCells(aiBySpace.get(item.space))))))
  panel.replaceChildren(e('div', { class: 'usage-frame' }, table),
    e('div', { class: 'usage-notes' },
      data.spaces.length ? null : e('p', {}, t('尚未加入任何空间。')),
      e('p', {}, t('存储总额包含上传文件和头像，回收站中的文件仍计入用量。'), ' ', t('单个附件上限'), ' ', bytes(data.file)),
      other > 0 ? e('p', {}, t`其中 ${bytes(other)} 来自头像或当前空间列表以外的文件。`) : null,
      aiBySpace.size ? e('p', {}, t('AI 用量按空间合计。跨空间问答在每个涉及的空间各计 1 次，Token 在空间间分摊。'), ' ', limitReset()) : null,
      aiBySpace.size ? e('p', {}, t('斜线后为个人上限。各空间的 AI 配额独立生效，同时受空间和工作区上限约束。')) : null))
}

const amount = (key, value, options = {}) => input(key, { type: 'number', min: 0, max: 1024 ** 2, step: 'any', required: true, value, ...options })
const asBytes = (n, scale = GiB) => n > 0 ? Math.max(1, Math.round(Number(n) * scale)) : 0

function quotaInput(key, value) {
  const control = amount(key, value / GiB)
  const indicator = e('small', { 'aria-hidden': 'true' }, t('不限'))
  const sync = () => { indicator.hidden = control.value === '' || Number(control.value) !== 0 }
  control.addEventListener('input', sync)
  sync()
  return e('span', { class: 'quota-input' }, control, indicator)
}

export async function loadStorage(section, directory, filters = { user: { query: '' }, space: { query: '' } }) {
  let report
  try {
    report = await api(path)
  } catch (error) {
    section.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => loadStorage(section, directory, filters)))
    return
  }
  const c = report.settings
  const card = (title, ...children) => e('section', { class: 'settings-card storage-card', 'aria-label': title }, e('h2', {}, title), children)
  const summary = card(t('工作区用量'), usage({ ...report, limit: c.workspace }, c.warning),
    e('dl', { class: 'storage-breakdown' }, [
      [t('附件'), report.uploads], [t('当前文档'), report.documents], [t('历史版本'), report.history],
      [t('等待清理的版本'), report.retired], [t('数据库和日志'), report.database], [t('其中回收站占用'), report.trash], [t('其中上传者未知'), report.unknown],
      [t('磁盘可用空间'), report.free], [t('磁盘保留空间'), report.reserve],
    ].map(([label, value]) => e('div', {}, e('dt', {}, label), e('dd', {}, bytes(value))))),
    report.free <= report.reserve * 2 ? e('strong', { role: 'alert', class: 'storage-critical' }, t('服务器磁盘剩余空间不足')) : null)
  async function save(change) {
    try {
      if (!await saveQuota(path, { ...change, revision: report.revision })) return false
    } catch (error) {
      if (error.status === 409) {
        await loadStorage(section, directory, filters)
        notice(error.message)
        return false
      }
      throw error
    }
    notice(t('存储设置已保存'))
    await loadStorage(section, directory, filters)
    return true
  }
  const defaults = form(async values => {
    const historyDays = Number(values.historyDays)
    if (historyDays && (!c.historyDays || historyDays < c.historyDays) &&
      !window.confirm(t('超期历史版本将被永久删除。请先备份。确定启用此保留期限吗？'))) return
    await save({ settings: {
      workspace: asBytes(values.workspace), member: asBytes(values.member), user: asBytes(values.user), space: asBytes(values.space),
      file: asBytes(values.file, MiB), warning: Number(values.warning), historyDays,
    } })
  }, [e('div', { class: 'storage-fields' },
    field(t('工作区配额（GiB）'), quotaInput('workspace', c.workspace)),
    field(t('默认空间配额（GiB）'), quotaInput('space', c.space)),
    field(t('跨空间个人总额缺省（GiB）'), quotaInput('user', c.user)),
    field(t('本空间成员配额缺省（GiB）'), quotaInput('member', c.member)),
    field(t('单个附件上限（MiB）'), amount('file', c.file / MiB, { min: 1 / MiB, max: 20 })),
    field(t('提醒阈值（%）'), amount('warning', c.warning, { min: 1, max: 90, step: 1 })),
    field(t('历史保留天数'), amount('historyDays', c.historyDays, { max: 36500, step: 1 }))),
  e('p', {}, t('配额填 0 表示不限。历史保留天数填 0 表示永久保留。降低配额不会删除已有内容。'))], t('保存存储设置'))
  function edit(scope, item) {
    const update = async limit => {
      if (await save({ scope, id: item.id, limit }) || !summary.isConnected) modal.close()
    }
    const modal = dialog(t('设置配额'), form(({ limit }) => update(asBytes(limit)), [
      e('strong', {}, personName(item)), item.email, usage(item, c.warning),
      field(t('单独配额（GiB，0 表示不限）'), quotaInput('limit', item.limit)),
      item.custom ? button(t('恢复默认配额'), () => update(-1)) : null,
    ], t('保存')))
  }
  function ranking(scope, title, entries) {
    const list = directory({
      label: title, search: scope === 'user' ? t('搜索成员') : t('搜索空间'), entries, filterState: filters[scope],
      columns: [[scope === 'user' ? t('成员') : t('空间')], [t('存储用量')], [t('配额'), 'action']],
      empty: t('暂无记录'), noMatches: t('没有匹配的结果'),
      row: item => e('tr', {}, e('th', { scope: 'row' }, personName(item), item.email ? e('small', {}, item.email) : null),
        e('td', {}, usage(item, c.warning)), e('td', {}, button(item.custom ? t('单独设置') : t('默认'),
          () => edit(scope, item), { class: 'workspace-settings-row-button' }))),
    })
    return card(title, list.node)
  }
  section.replaceChildren(summary, card(t('配额与保留期限'), defaults),
    ranking('user', t('成员用量'), report.users), ranking('space', t('空间用量'), report.spaces))
}

async function saveQuota(endpoint, change) {
  const send = body => api(endpoint, { method: 'PUT', body })
  const impact = await send({ ...change, preview: true })
  const confirmed = await new Promise(resolve => {
    const modal = dialog(t('确认配额变更'), [
      e('p', {}, t('受影响的配额'), ' ', impact.affected, ' · ', t('预计超额'), ' ', impact.over),
      e('p', { class: 'access-hint' }, t('降低配额不会删除已有内容。超额时将暂停增加用量。')),
      e('div', { class: 'actions' }, button(t('取消'), () => modal.close()),
        button(t('确认保存'), () => modal.close('save'), { class: 'primary' })),
    ])
    modal.addEventListener('close', () => resolve(modal.returnValue === 'save'), { once: true })
  })
  if (!confirmed) return false
  await send({ ...change, token: impact.token })
  return true
}

const localPath = space => '/api/spaces/' + space.id + '/storage'
const cap = n => n ? bytes(n) : t('不限')
const pager = (offset, more, load) => !offset && !more ? null : e('div', { class: 'quota-pager' },
  button(t('上一页'), () => load(Math.max(0, offset - 20)), { disabled: !offset }),
  button(t('下一页'), () => load(offset + 20), { disabled: !more }))

export function spaceMemberSettings(space, { members, managers, pending, memberActions, filter }) {
  const endpoint = localPath(space)
  const title = t('成员与用量')
  const section = e('section', { class: 'space-section member-quotas', 'aria-label': title },
    e('div', { class: 'member-heading' }, e('h2', {}, title), e('span', {}, t`${members.length} 位成员`)),
    managers.length === 1 ? e('p', { class: 'access-hint' }, t('目前只有一名管理员。建议邀请另一名成员共同管理。')) : null)
  const summary = e('div', { class: 'quota-summary' })
  const list = e('div', { class: 'quota-list', 'aria-live': 'polite' })
  let request = 0
  const search = input('member-filter', { type: 'search', value: filter.query, placeholder: t('搜索成员'), 'aria-label': t('搜索成员'),
    oninput: () => { filter.query = search.value; load(0) } })
  section.append(summary, e('div', { class: 'member-toolbar' },
    e('div', { class: 'workspace-settings-search' }, icon('search'), search),
    e('p', { class: 'access-hint' }, t('成员存储配额仅约束本空间。个人存储总额由工作区管理员设置。'))), list)

  function edit(report, item, offset) {
    const inherit = item ? t('跟随空间') : t('跟随系统')
    const fallback = item ? report.default : report.system
    const custom = item ? item.source === 'member' : report.custom
    const current = item ? item.limit : report.default
    const mode = select('mode', [['inherit', inherit + ' · ' + cap(fallback)], ['limit', t('指定额度')], ['unlimited', t('本空间不限')]])
    mode.value = !custom ? 'inherit' : current ? 'limit' : 'unlimited'
    const number = amount('limit', current / GiB, { min: 1 / GiB })
    const value = field(t('额度（GiB）'), number)
    function sync() {
      value.hidden = number.disabled = mode.value !== 'limit'
      if (!number.disabled && !Number(number.value)) number.value = ''
    }
    mode.addEventListener('change', sync)
    sync()
    const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
    const modal = dialog(item ? t('设置成员配额') : t('成员配额缺省'), form(async values => {
      const limit = values.mode === 'inherit' ? -1 : values.mode === 'unlimited' ? 0 : asBytes(values.limit)
      if (!section.isConnected) return modal.close()
      try {
        if (!await saveQuota(endpoint, { user: item?.id || 0, limit, revision: report.revision, system: report.system })) return
        modal.close()
        notice(t('存储设置已保存'))
        await load(offset)
      } catch (err) {
        error.textContent = err.message
        if (err.status === 409 || err.status === 404) {
          error.append(button(t('重新加载'), () => { modal.close(); return load(0) }))
          modal.querySelector('[type=submit]').disabled = true
        }
      }
    }, [e('strong', {}, space.name, item ? [' · ', personName(item)] : ''), item ? usage(item, report.warning) : null,
      field(t('配额来源'), mode), value, error], t('保存')))
  }
  const reload = () => load(filter.offset)
  section.addEventListener('refresh-usage', reload)
  const aiNote = e('p', { class: 'access-hint', hidden: true })
  summary.after(aiNote)
  function renderTable(items, more, offset, report) {
    const ai = report?.ai
    const tokens = ai?.space.supportsTokens
    const columns = [['storage', t('存储用量')]]
    if (ai) columns.push(['calls', t('今日 AI 调用')])
    if (tokens) columns.push(['tokens', t('今日 token')])
    const sort = columns.some(([key]) => key === filter.sort) ? filter.sort : 'storage'
    function order(key) {
      filter.asc = key === sort && !filter.asc
      filter.sort = key
      return load(0)
    }
    const headings = columns.map(([key, label]) => {
      const active = key === sort
      return e('th', { scope: 'col', 'data-sort': key, 'aria-sort': active ? filter.asc ? 'ascending' : 'descending' : null },
        button([label, e('span', { 'aria-hidden': 'true' }, active ? filter.asc ? '↑' : '↓' : '↕')], () => order(key)))
    })
    const short = { storage: t('存储'), calls: t('调用'), tokens: 'Token' }
    const mobileSort = e('div', { class: 'member-mobile-sort' }, columns.map(([key, label]) =>
      button(short[key] + (key === sort ? filter.asc ? ' ↑' : ' ↓' : ' ↕'), () => order(key),
        { 'aria-label': label, 'aria-pressed': String(key === sort) })))
    const table = e('table', { class: 'space-members-table', 'aria-label': t('空间成员') },
      e('thead', {}, e('tr', {}, e('th', { scope: 'col' }, t('成员')), headings, e('th', { scope: 'col' }, t('操作')))),
      e('tbody', {}, items.map(item => {
        const role = item.suspended ? t('已停用') : managers.includes(item.id) ? t('空间管理员') : t('空间成员')
        const actions = []
        if (report) actions.push(button(t('设置存储配额'), () => edit(report, item, offset)))
        if (ai?.enabled) actions.push(button(t('设置 AI 配额'), () => editMemberAI(space, ai, item, reload)))
        return e('tr', { class: 'quota-member' },
          e('th', { scope: 'row' }, e('span', {}, personName(item)), e('small', { class: 'member-role' }, role),
            pending(item.id) ? e('small', {}, t('管理员邀请待接受')) : null),
          e('td', { class: 'member-usage', 'data-label': t('存储用量') }, report ?
            [usage(item, report.warning), e('small', { class: 'member-source' }, sources[item.source])] : '—'),
          ai ? memberAIColumns(item.ai, tokens) : null,
          e('td', { class: 'member-controls' }, e('div', {}, memberActions(item, actions))))
      })))
    list.replaceChildren(mobileSort, items.length ? table : e('p', {}, t('没有匹配的结果')))
    const pages = pager(offset, more, load)
    if (pages) list.append(pages)
  }

  async function load(offset) {
    filter.offset = offset
    const seq = ++request
    try {
      const params = new URLSearchParams({ view: 'members', offset, q: search.value, sort: filter.sort || 'storage', dir: filter.asc ? 'asc' : 'desc' })
      const report = await api(endpoint + '?' + params)
      if (!section.isConnected || seq !== request) return
      if (!report.members?.length && offset) return load(0)
      const ai = report.ai
      if (!ai || (!ai.space.supportsTokens && filter.sort === 'tokens')) filter.sort = 'storage'
      const [totalAI, defaultAI] = ai ? aiSummary(ai, () => editMemberAI(space, ai, null, reload)) : []
      const totals = e('div', {}, e('b', {}, t('空间存储用量')), usage(report, report.warning))
      const defaults = e('div', {}, e('b', {}, t('成员默认存储配额')),
        button(t('设置'), () => edit(report, null, offset), { 'aria-label': t('设置缺省') }),
        e('span', {}, report.custom ? t('单独设置') : t('跟随系统'), ' · ', cap(report.default)))
      summary.replaceChildren(...(ai ? [totals, totalAI, defaults, defaultAI] : [totals, defaults]))
      aiNote.hidden = false
      if (!ai) aiNote.textContent = t('工作区 AI 未启用或模型尚未通过连接测试，暂时无法设置成员配额。')
      else if (!ai.enabled) aiNote.textContent = t('请先前往「AI 问答」。开启空间 AI 后才能设置成员默认配额和个人配额。')
      else aiNote.textContent = t('在成员行选择「管理 → 设置 AI 配额」，可单独限制或禁用该成员的 AI。') + ' ' +
        t('成员共用空间 AI 额度，任一上限用尽即暂停相应调用。') + ' ' + t('每天 UTC 00:00（北京时间 08:00）重置。')
      renderTable(report.members || [], report.more, offset, report)
    } catch (err) {
      if (!section.isConnected || seq !== request) return
      summary.replaceChildren(e('p', { role: 'alert' }, err.message), button(t('重试'), () => load(offset)))
      if ([401, 403, 404].includes(err.status)) return list.replaceChildren()
      // A failed usage report should not block membership management.
      const term = search.value.trim().toLocaleLowerCase()
      const matches = members.filter(item => item.name.toLocaleLowerCase().includes(term))
      renderTable(matches.slice(offset, offset + 20), matches.length > offset + 20, offset)
    }
  }
  void load(filter.offset)
  return section
}

// Each card owns its requests. A late detail response cannot repopulate a
// different space or replace a newer selection.
export function storageCard(space, manage, denied) {
  const card = e('section', { class: 'space-storage', 'aria-label': t('空间存储') })
  const metrics = e('div', { class: 'space-metrics' })
  const content = e('div', { class: 'storage-detail' })
  let active = '', request = 0
  const toggle = (view, label) => button([label, icon('chevron')], () => load(active === view ? '' : view),
    { 'data-view': view, 'aria-expanded': 'false', class: 'has-icon' })
  const controls = e('div', { class: 'storage-switches' }, toggle('details', t('用量明细')), toggle('usage', t('用户明细')))
  card.append(e('header', {}, e('strong', {}, icon('folder'), t('空间存储')), controls), metrics, content)
  async function load(view, offset = 0) {
    const seq = ++request
    active = view
    for (const b of controls.children) b.setAttribute('aria-expanded', String(view === b.dataset.view))
    content.replaceChildren()
    card.setAttribute('aria-busy', 'true')
    try {
      const data = await api(localPath(space) + '?view=' + view + '&offset=' + offset)
      if (seq !== request || !card.isConnected) return
      const { used, limit, warning, details } = data
      const percent = n => number.format(used ? n / used * 100 : 0) + '%'
      const ratio = limit ? used / limit * 100 : 0
      const alert = quotaWarning(ratio, warning)
      metrics.replaceChildren(e('div', {}, e('span', {}, t('已用'), ' ', e('b', {}, bytes(used)), limit ? ' / ' + bytes(limit) : ''),
        e('strong', {}, limit ? number.format(ratio) + '%' : '')),
        ...(limit ? [e('progress', { max: limit, value: Math.min(limit, used), 'aria-label': t('存储用量') }),
          e('small', {}, used > limit ? t('已超出') : t('剩余配额'), ' ', bytes(Math.abs(limit - used)))] :
          [e('small', {}, t('未设置空间配额上限'))]),
        ...(alert ? [e('strong', { class: ratio >= 90 ? 'storage-critical' : '', role: 'status' }, alert)] : []))
      const row = (name, n) => e('div', { class: 'storage-line' }, e('span', {}, name), e('b', {}, bytes(n)), e('small', {}, percent(n)))
      if (view === 'details') {
        content.append(row(t('附件'), details.uploads), row(t('当前文档'), details.documents),
          row(t('历史版本'), details.history), row(t('审阅草稿与记录'), details.reviews))
        if (details.reserved) content.append(row(t('上传预留'), details.reserved))
        content.append(e('small', {}, t('其中回收站占用'), ' ', bytes(details.trash)))
      } else if (view === 'usage') {
        for (const item of data.members || []) content.append(row([personName(item), item.left ? ' · ' + t('已退出') : ''], item.used))
        content.append(row(t('共享及未归属'), data.shared))
        const pages = pager(offset, data.more, n => load(view, n))
        if (pages) content.append(pages)
        content.append(button([t('存储管理'), icon('chevronRight')], manage, { class: 'has-icon' }))
      }
    } catch (err) {
      if (seq !== request || !card.isConnected) return
      if ([401,403,404].includes(err.status)) {
        card.remove()
        return denied()
      }
      content.replaceChildren(button(t('重试'), () => load(view, offset)))
    } finally {
      if (seq === request) card.removeAttribute('aria-busy')
    }
  }
  void load('')
  return card
}
