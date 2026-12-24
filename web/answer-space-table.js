import { api, button, element as e, field, form } from './dom.js'
import { t } from './i18n.js'
import { limitInput, limitReset } from './answer-limits.js'
import { aiMeter } from './answer-members.js'
import { embeddingUsage } from './embedding-settings.js'
import { directory } from './settings-directory.js'
import './answer-space-table.css'

const path = '/api/admin/answers/limits'
const note = text => e('p', { class: 'ai-note' }, text)

export async function showSpaceLimits(host, memberSettings, filterState = { query: '' }) {
  let data
  const retry = () => showSpaceLimits(host, memberSettings, filterState)
  try {
    data = await api(path)
  } catch (failure) {
    host.replaceChildren(e('p', { role: 'alert' }, failure.message), button(t('重试'), retry))
    return
  }
  renderSpaceLimits(host, data, { memberSettings, filterState, retry, update: body => api(path, { method: 'PUT', body }) })
}

export function embeddingSummary(data, retry) {
  const host = e('section', { class: 'settings-card ai-settings answer-limits embedding-limits' })
  const background = e('section', { class: 'embedding-background' })
  function limits(settings) {
    background.replaceChildren(e('h2', {}, t('后台建库用量')), embeddingUsage(settings.indexUsage, settings.reports))
    return {
      enabled: true, revision: settings.revision, supportsTokens: settings.reports,
      spaces: (settings.spaces || []).map(({ id, name, enabled, inherited, meter }) => ({
        space: id, name, enabled, inherited, calls: meter.calls, tokens: meter.tokens,
        usedCalls: meter.used, usedTokens: meter.consumed, reported: meter.reported,
      })),
    }
  }
  const update = async body => limits(await api('/api/admin/embeddings/limits', { method: 'PUT', body }))
  renderSpaceLimits(host, limits(data), { vector: true, retry, update })
  host.prepend(background)
  return host
}

function renderSpaceLimits(host, data, { memberSettings, filterState, retry, update, vector = false }) {
  const title = vector ? t('空间向量额度') : t('空间每日 AI 上限')
  const callsLabel = t('今日调用 / 上限')
  const tokensLabel = t('今日 token / 上限')
  const columns = [[t('空间')], [callsLabel]]
  const showTokens = data.supportsTokens || (!data.enabled && (data.tokens > 0 || data.spaces.some(s => s.tokens > 0)))
  if (showTokens) columns.push([tokensLabel])
  if (data.enabled) columns.push([t('操作')])
  const saved = e('p', { role: 'status', class: 'workspace-settings-saved' })
  // Embedding defaults are part of the password-protected service settings.
  const defaults = vector ? null : editor()
  const list = directory({
    label: title, search: t('搜索空间'), columns, entries: data.spaces, row, filterState,
    empty: t('暂无记录'), noMatches: t('没有匹配的结果'),
  })
  host.replaceChildren(e('h2', {}, title),
    note(data.enabled ? t('留空或填 0 表示不限。两项可同时生效，先达到任一上限即暂停调用。工作区总上限仍然有效。')
      : t('工作区 AI 已关闭或模型尚未通过连接测试。已保存的上限会保留，启用并通过测试后可修改。')))
  if (data.enabled && !data.supportsTokens) host.append(note(t('模型通过连接测试并返回用量后，才能设置 token 上限。')))
  if (defaults) host.append(defaults)
  if (vector) host.append(note(t('默认上限在上方「每日额度」中设置。修改空间额度不会开启向量化。')))
  host.append(saved, e('section', { class: 'space-limit-list' }, list.node))
  if (vector) host.append(note(limitReset()))
  else if (data.enabled) host.append(
    note(t('空间上限不受空间 AI 开关影响。开启空间 AI 后，空间管理员才能设置成员默认配额和个人配额。')),
    note(limitReset() + ' ' + t('跨空间提问时，每个提供资料的空间记 1 次调用，token 在这些空间之间均分。')),
    note(t('服务在回答后才返回用量，最后一次可能超过 token 上限，下一次请求会被拦截。')))

  function row(item) {
    const actions = data.enabled ? rowActions(item) : null
    return e('tr', {},
      e('th', { scope: 'row' }, item.name, e('small', {}, item.inherited ? t('工作区默认') : t('单独设置')),
        data.enabled && !item.enabled ? e('small', {}, vector ? t('空间向量化未开启') : t('空间 AI 未开启')) : null),
      e('td', { 'data-label': callsLabel }, aiMeter(item, 'calls')),
      showTokens ? e('td', { 'data-label': tokensLabel }, aiMeter(item, 'tokens')) : null,
      actions)
  }

  function rowActions(item) {
    const edit = button(t('设置上限'), () => open(item, edit.closest('tr')), { 'data-row-action': item.space })
    return e('td', {}, e('div', { class: 'space-limit-actions' }, edit, vector ? null : memberAction(item)))
  }

  function memberAction(item) {
    const manage = memberSettings.get(item.space)
    const restricted = () => e('small', {}, t('成员配额仅限空间管理员'))
    const members = manage ? button(t('成员配额'), async () => {
      members.disabled = true
      try {
        const initial = await api('/api/spaces/' + item.space + '/settings')
        if (members.isConnected) await manage(initial)
      } catch (error) {
        if (![403, 404].includes(error.status)) throw error
        memberSettings.delete(item.space)
        members.replaceWith(restricted())
      } finally { members.disabled = false }
    }, { disabled: !item.enabled, title: item.enabled ? null : t('空间 AI 未开启') }) : restricted()
    return members
  }

  // Keep the row and its usage visible. Paging or another save would replace
  // the form and discard its draft, so finish this one edit before moving on.
  function open(item, row) {
    saved.textContent = ''
    const fields = editor(item)
    row.after(e('tr', { class: 'space-limit-edit' }, e('td', { colspan: columns.length }, fields)))
    lockList(true)
    fields.querySelector('input').focus()
  }

  function lockList(locked) {
    if (defaults) defaults.inert = locked
    for (const el of list.node.querySelectorAll('.workspace-settings-toolbar, .workspace-settings-pages, .space-limit-actions')) {
      el.inert = locked
    }
  }

  function close(item) {
    lockList(false)
    list.update(data.spaces)
    list.focusRow(String(item.space))
  }

  function editor(item) {
    const selected = item || data
    const calls = limitInput('calls', selected.calls, vector ? 1000000 : Number.MAX_SAFE_INTEGER)
    const tokens = limitInput('tokens', selected.tokens)
    calls.disabled = !data.enabled
    tokens.disabled = !data.enabled || !data.supportsTokens
    if (!showTokens) {
      tokens.value = ''
      tokens.placeholder = t('暂不可用')
    }
    const error = e('p', { role: 'alert', class: 'workspace-settings-error' })
    const actions = e('div', { class: 'ai-actions' })
    const name = item ? item.name : t('工作区默认')
    const settings = form(() => save(false), [
      e('h3', {}, name),
      item ? null : note(t('默认上限对每个空间分别计数。新空间和未单独设置的空间都会继承。')),
      e('div', { class: 'ai-fields' }, field(t('每日调用上限'), calls), field(t('每日 token 上限'), tokens)),
      actions, error,
    ], item ? t('保存') : t('保存默认上限'))
    settings.setAttribute('aria-label', name)
    const submit = settings.querySelector('button[type=submit]')
    submit.disabled = !data.enabled
    actions.append(submit)
    if (item) {
      actions.append(button(t('取消'), () => close(item)))
      if (!item.inherited) actions.append(button(t('恢复工作区默认'), () => save(true)))
    }
    settings.addEventListener('input', () => { saved.textContent = error.textContent = '' })
    async function save(inherit) {
      if (!data.enabled || host.hidden || host.inert || settings.inert) return
      host.inert = true
      const body = { space: item?.space || 0, revision: data.revision, inherit, calls: Number(calls.value) }
      if (!tokens.disabled) body.tokens = Number(tokens.value)
      try {
        data = await update(body)
      } catch (failure) {
        error.replaceChildren(failure.message, button(t('刷新'), retry))
        return
      } finally { host.inert = false }
      if (item) close(item)
      else {
        calls.value = data.calls || ''
        tokens.value = tokens.disabled ? '' : data.tokens || ''
        list.update(data.spaces)
      }
      saved.textContent = inherit ? t('已恢复工作区默认') : t('空间上限已保存')
    }
    return settings
  }
}
