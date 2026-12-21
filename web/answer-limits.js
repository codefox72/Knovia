import { api, button, element as e, field, form, input } from './dom.js'
import { t, locale } from './i18n.js'
import { switchIndicator, switchState } from './switch.js'
import { select } from './select.js'
import './answer-settings.css'

const note = text => e('p', { class: 'ai-note' }, text)
const format = value => value.toLocaleString(locale)
const ceiling = value => value ? format(value) : t('不限')
const reset = () => t('每天 UTC 00:00（北京时间 08:00）重置。')
const unsupported = () => t('当前模型未返回 token 用量，只能限制调用次数。已保存的 token 上限暂停生效。')
const path = '/api/admin/answers/limits'

export function limitInput(name, value, max = Number.MAX_SAFE_INTEGER) {
  return input(name, { type: 'number', min: 0, max, step: 1, value: value || '', placeholder: t('不限') })
}

function meter(label, used, limit) {
  return e('div', { class: 'ai-meter' }, e('span', {}, label),
    e('strong', {}, used, limit == null ? '' : ' / ' + ceiling(limit)))
}

function usage({ calls, reported, total, supportsTokens, callLimit, tokenLimit, detail }) {
  const count = reported || !calls ? format(total) : t('未返回')
  const box = e('div', { class: 'ai-usage' },
    meter(t('今日调用'), format(calls), callLimit),
    supportsTokens || reported ? meter(t('今日 token'), count, supportsTokens ? tokenLimit : null) : null)
  if (detail?.detailed) box.append(meter(t('输入 / 输出'), format(detail.input) + ' / ' + format(detail.output)))
  if (calls > reported && (supportsTokens || reported)) {
    box.append(note(t`有 ${calls - reported} 次调用未返回用量，token 只统计已返回的部分。`))
  }
  if (detail && detail.detailed < reported) box.append(note(t('输入与输出仅统计提供明细的请求。')))
  return box
}

export function workspaceUsage(data) {
  const external = (data.mode === 'default' ? data.serverMode : data.mode) === 'external'
  const title = external ? t('工作区外部模型用量') : t('工作区本机模型用量')
  return e('section', { class: 'ai-summary' }, e('h3', {}, title),
    usage({ ...data.usage, detail: data.usage, supportsTokens: data.supportsTokens, callLimit: external ? data.dailyCalls : null }),
    note(data.tested ? data.supportsTokens ? t('已通过连接测试，支持 token 统计。') : unsupported() : t('尚未通过连接测试，请先测试或保存设置。')),
    note(t('每次发起模型请求记 1 次，失败和超时也计入。没有匹配资料、获取模型列表和连接测试不计入。') + ' ' + reset()))
}

function spaceUsage(item) {
  return e('div', { class: 'ai-summary' },
    e('strong', {}, item.inherited ? t('使用工作区默认上限') : t('此空间单独设置了上限')),
    usage({ calls: item.usedCalls, total: item.usedTokens, reported: item.reported, callLimit: item.calls,
      tokenLimit: item.tokens, supportsTokens: item.supportsTokens }))
}

export function spaceAISettings(space) {
  const url = '/api/spaces/' + space + '/answers'
  let data
  const label = t('允许此空间使用 AI')
  const toggle = button([], () => load({ space, revision: data.revision, allowed: !data.spaceAllowed }),
    { class: 'mode-switch', role: 'switch', 'aria-label': label, hidden: true })
  const details = e('div', { class: 'space-ai-details' }, note(t('正在加载设置…')))
  const host = e('div', { class: 'space-ai' }, toggle, details)
  async function load(body) {
    if (toggle.hasAttribute('aria-busy')) return
    toggle.setAttribute('aria-busy', 'true')
    if (body) {
      toggle.setAttribute('aria-disabled', 'true')
      toggle.replaceChildren(label, switchIndicator(t('正在保存…')))
    }
    try {
      if (body) await api(url, { method: 'PUT', body })
      data = await api(url)
      const external = data.mode === 'external'
      toggle.setAttribute('aria-checked', String(data.spaceAllowed))
      toggle.replaceChildren(label, switchIndicator(switchState(data.spaceAllowed)))
      toggle.disabled = !data.workspaceAllowed
      toggle.hidden = false
      details.replaceChildren()
      if (toggle.disabled) {
        const reason = data.mode === 'off' || !data.tested
          ? t('默认关闭。请先由工作区管理员配置模型并通过连接测试。') : t('工作区尚未允许向此模型外发资料。')
        details.append(e('p', { class: 'ai-note', id: 'space-ai-reason' }, reason))
        toggle.setAttribute('aria-describedby', 'space-ai-reason')
      } else toggle.removeAttribute('aria-describedby')
      if (data.mode !== 'off' && data.tested) {
        const address = (data.plainHTTP ? 'http://' : 'https://') + data.host
        details.append(e('strong', {}, external ? [t('外部模型'), data.name === data.host ? '' : data.name, address].filter(Boolean).join(' · ')
          : t('本机模型') + ' · ' + data.name))
        if (data.plainHTTP) details.append(e('p', { class: 'ai-warning' }, t('HTTP 明文传输，问题、文档片段和密钥均未加密。')))
        details.append(note(t('开启时不会上传整个空间。成员提问时，系统会把问题、追问带入的先前问题、标题或文件名、复核状态和匹配的原文片段发送给上方模型。附件只发送已提取的相关文字，不会上传附件原文件。')),
          note(external ? t('仅使用提问者可导出的资料，附件还需下载权限。每次外发前须由本人确认，服务方可能留存收到的内容。')
            : t('本机问答只检索提问者有权访问的资料，跨空间提问也可能使用本空间内容。')),
          note(t('关闭后，新的问答不再使用此空间的资料。已发送的内容无法撤回。')))
        if (!data.limit.supportsTokens) details.append(note(unsupported()))
      }
      details.append(spaceUsage(data.limit), note(reset()))
    } catch (error) {
      const hadFocus = document.activeElement === toggle
      toggle.hidden = true
      const retry = button(t('重试'), () => load())
      details.replaceChildren(e('p', { role: 'alert' }, t('暂时无法确认此空间的 AI 状态。请重试以读取最新设置。'), ' ', error.message), retry)
      if (hadFocus) retry.focus({ preventScroll: true })
    } finally {
      toggle.removeAttribute('aria-busy')
      toggle.removeAttribute('aria-disabled')
    }
  }
  void load()
  return host
}

export async function showSpaceLimits(host) {
  const error = e('p', { role: 'alert', class: 'workspace-settings-error' })
  const saved = e('p', { role: 'status', class: 'workspace-settings-saved' })
  const target = select('limitSpace', [], { 'aria-label': t('适用范围') })
  const calls = limitInput('calls')
  const tokens = limitInput('tokens')
  const status = e('section')
  const restore = button(t('恢复工作区默认'), () => save(true))
  const actions = e('div', { class: 'ai-actions' })
  const settings = form(() => save(false), [
    field(t('适用范围'), target), status,
    e('div', { class: 'ai-fields' }, field(t('每日调用上限'), calls), field(t('每日 token 上限'), tokens)),
    note(t('留空或填 0 表示不限。两项可同时生效，先达到任一上限即暂停调用。工作区总上限仍然有效。')),
    actions, saved, error,
  ], t('保存空间上限'))
  actions.append(settings.querySelector('button[type=submit]'), restore)
  let data
  function render() {
    const item = data.spaces.find(item => item.space === Number(target.value))
    const selected = item || data
    calls.value = selected.calls || ''
    tokens.disabled = !data.supportsTokens
    tokens.value = tokens.disabled ? '' : selected.tokens || ''
    tokens.placeholder = tokens.disabled ? t('暂不可用') : t('不限')
    restore.hidden = !item || item.inherited
    status.replaceChildren(item ? spaceUsage(item) : note(t('默认上限对每个空间分别计数。新空间和未单独设置的空间都会继承。')))
    if (!data.supportsTokens) status.append(note(t('模型通过连接测试并返回用量后，才能设置 token 上限。')))
    error.textContent = saved.textContent = ''
  }
  async function save(inherit) {
    if (settings.inert) return
    settings.inert = true
    const body = { space: Number(target.value), revision: data.revision, inherit, calls: Number(calls.value) }
    if (!tokens.disabled) body.tokens = Number(tokens.value)
    try {
      data = await api(path, { method: 'PUT', body })
      render()
      saved.textContent = inherit ? t('已恢复工作区默认') : t('空间上限已保存')
    } catch (failure) {
      saved.textContent = ''
      error.replaceChildren(failure.message, button(t('刷新'), () => showSpaceLimits(host)))
    } finally { settings.inert = false }
  }
  target.addEventListener('change', render)
  settings.addEventListener('input', () => { saved.textContent = error.textContent = '' })
  try {
    data = await api(path)
    target.setChoices([[0, t('工作区默认')], ...data.spaces.map(s => [s.space, s.name])])
    render()
    host.replaceChildren(e('h2', {}, t('空间每日 AI 上限')), settings,
      note(reset() + ' ' + t('本机跨空间提问时，每个提供资料的空间记 1 次调用，token 在这些空间之间均分。')),
      note(t('服务在回答后才返回用量，最后一次可能超过 token 上限，下一次请求会被拦截。')))
  } catch (failure) {
    host.replaceChildren(e('p', { role: 'alert' }, failure.message), button(t('重试'), () => showSpaceLimits(host)))
  }
}
