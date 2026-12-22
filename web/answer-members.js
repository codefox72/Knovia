import { api, button, dialog, element as e, field, form, notice, personName } from './dom.js'
import { t, locale } from './i18n.js'
import { select } from './select.js'
import { limitInput, limitReset } from './answer-limits.js'
import './answer-members.css'

const format = n => n.toLocaleString(locale)
const cap = n => n ? format(n) : t('不限')
const tokenCount = item => item.usedCalls && !item.reported ? t('未返回') : format(item.usedTokens)
const used = (item, tokens) => [format(item.usedCalls) + ' ' + t('次'), tokens ? tokenCount(item) + ' token' : ''].filter(Boolean).join(' · ')

export function aiMeter(item, key) {
  const tokens = key === 'tokens'
  const n = tokens ? item.usedTokens : item.usedCalls
  const limit = item[key]
  const full = limit > 0 && n >= limit
  const near = limit > 0 && n >= limit * 0.8
  const missing = tokens && item.usedCalls > item.reported
  return e('div', { class: 'member-ai-meter' },
    e('span', { class: full ? 'ai-full' : near ? 'ai-near' : '' }, (tokens ? tokenCount(item) : format(n)) + ' / ' + cap(limit)),
    full ? e('small', { class: 'ai-full' }, t('已达上限')) : near ? e('small', { class: 'ai-near' }, t('接近上限')) : null,
    missing ? e('small', {}, t`有 ${item.usedCalls - item.reported} 次未返回用量`) : null)
}

export function memberAIColumns(item, tokens) {
  if (item.disabled) return e('td', { colspan: tokens ? 2 : 1, class: 'member-ai-disabled' },
    t('已禁用 AI'), item.usedCalls ? e('small', {}, t('今日已用'), ' ', used(item, tokens)) : null)
  const source = item.inherited ? t('跟随空间') : t('单独设置')
  const cell = (label, key) => e('td', { class: 'member-ai-cell', 'data-label': label }, aiMeter(item, key),
    e('small', { class: 'member-source' }, source))
  return [cell(t('今日 AI 调用'), 'calls'), tokens ? cell(t('今日 token'), 'tokens') : null]
}

export function aiSummary(ai, edit) {
  const { space, default: defaults } = ai
  const label = space.inherited ? t('使用工作区默认上限') : t('此空间单独设置了上限')
  const line = (text, value) => e('div', { class: 'member-ai-line' }, e('span', {}, text), value)
  return [
    e('div', { class: 'quota-ai' },
      e('b', {}, t('空间今日 AI 用量')), !ai.enabled ? e('small', {}, t('空间 AI 未开启')) : null,
      line(t('调用次数'), aiMeter(space, 'calls')),
      space.supportsTokens ? line('Token', aiMeter(space, 'tokens')) : null,
      e('small', {}, label)),
    e('div', { class: 'quota-ai' }, e('b', {}, t('成员默认 AI 配额')),
      button(t('设置'), edit, { 'aria-label': t('设置成员默认 AI 配额'), disabled: !ai.enabled }),
      line(t('每日调用上限'), cap(defaults.calls)),
      space.supportsTokens ? line(t('每日 token 上限'), cap(defaults.tokens)) : null)
  ]
}

export function editMemberAI(space, ai, member, reload) {
  if (!ai.enabled) return
  const item = member?.ai || ai.default
  const supported = ai.space.supportsTokens
  const options = [['limit', t('单独设置')], ['unlimited', t('不限')]]
  if (member) {
    options.unshift(['inherit', t('跟随空间默认')])
    options.push(['disabled', t('禁用 AI')])
  }
  const mode = select('mode', options)
  mode.value = item.inherited ? 'inherit' : item.disabled ? 'disabled' : item.calls || item.tokens ? 'limit' : 'unlimited'
  const calls = limitInput('calls', item.calls)
  const tokens = supported ? limitInput('tokens', item.tokens) : null
  const fields = e('div', { class: 'member-ai-fields' }, field(t('每日调用上限'), calls), tokens ? field(t('每日 token 上限'), tokens) : null)
  const tip = e('p', { class: 'member-ai-tip' })
  function update() {
    fields.hidden = mode.value !== 'limit'
    calls.disabled = fields.hidden
    if (tokens) tokens.disabled = fields.hidden
    if (mode.value === 'inherit') tip.textContent = [t('成员默认 AI 配额'), t('调用次数') + ' ' + cap(ai.default.calls),
      supported ? 'Token ' + cap(ai.default.tokens) : ''].filter(Boolean).join(' · ')
    if (mode.value === 'unlimited') tip.textContent = t('不设成员上限，仍受空间和工作区上限约束。')
    if (mode.value === 'disabled') tip.textContent = t('该成员无法使用本空间的资料进行 AI 问答。')
    if (mode.value === 'limit') tip.textContent = supported
      ? t('留空或填 0 表示不限。任一项用尽即暂停调用，空间和工作区上限仍生效。')
      : t('留空或填 0 表示不限。模型未返回 token 用量，当前仅限制次数。')
  }
  update()
  mode.addEventListener('change', update)
  const error = e('p', { role: 'alert', class: 'workspace-settings-error' })
  const summary = e('div', { class: 'member-ai-who' },
    e('strong', {}, space.name, member ? [' · ', personName(member)] : null),
    member ? e('span', {}, t('今日已用'), ' ', used(item, supported)) : e('span', {}, t('仅适用于跟随空间默认的成员。')))
  const actions = e('div', { class: 'actions' })
  const editor = form(async () => {
    if (!modal.open) return
    editor.inert = true
    const body = { user: member?.id || 0, revision: ai.revision, mode: mode.value }
    if (mode.value === 'limit') {
      body.calls = Number(calls.value)
      if (tokens) body.tokens = Number(tokens.value)
    }
    try {
      await api('/api/spaces/' + space.id + '/answers/members', { method: 'PUT', body })
      modal.close()
      notice(t('AI 配额已保存'))
      await reload()
    } catch (failure) {
      error.textContent = failure.message
      if ([403, 404, 409].includes(failure.status)) {
        save.disabled = true
        error.append(button(t('刷新'), () => { modal.close(); return reload() }))
      }
    } finally { editor.inert = false }
  }, [summary, field(t('配额方式'), mode), fields, tip, error, actions], t('保存'))
  const save = editor.querySelector('[type=submit]')
  actions.append(button(t('取消'), () => modal.close()), save)
  const modal = dialog(member ? t('设置 AI 配额') : t('设置成员默认 AI 配额'), editor)
  modal.classList.add('member-ai-dialog')
}

export function personalAI() {
  const title = t('我的 AI 用量')
  const host = e('section', { class: 'settings-card personal-ai', 'aria-label': title, hidden: true })
  async function load() {
    try {
      const { spaces } = await api('/api/account/answers/limits')
      if (!spaces.length) { host.hidden = true; return }
      const picker = select('usageSpace', spaces.map(row => [row.space, row.name]), { 'aria-label': t('空间') })
      const detail = e('div')
      function render() {
        const row = spaces.find(s => s.space === Number(picker.value))
        const state = !row.enabled ? t('空间 AI 未开启') : row.disabled ? t('已禁用 AI') : row.spaceBlocked ? t('相关空间的今日 AI 额度已用完。') :
          row.inherited ? t('跟随空间默认') : t('单独设置')
        const meter = (label, key) => e('div', { class: 'ai-meter' }, label, aiMeter(row, key))
        detail.replaceChildren(e('p', {}, state), row.disabled ? e('p', {}, t('今日已用'), ' ', used(row, row.supportsTokens)) :
          e('div', { class: 'ai-usage' }, meter(t('今日 AI 调用'), 'calls'), row.supportsTokens ? meter(t('今日 token'), 'tokens') : null))
      }
      picker.addEventListener('change', render)
      render()
      host.replaceChildren(e('h2', {}, title), spaces.length > 1 ? picker : e('strong', {}, spaces[0].name), detail,
        e('small', {}, t('空间和工作区上限仍生效。'), limitReset()))
    } catch (failure) {
      host.replaceChildren(e('h2', {}, title), e('p', { role: 'alert' }, failure.message), button(t('重试'), load))
    }
    host.hidden = false
  }
  void load()
  return host
}
