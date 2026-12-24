import { api, button, element as e, input } from './dom.js'
import { t, locale } from './i18n.js'
import { icon } from './icons.js'
import { switchIndicator, switchState } from './switch.js'
import './answer-settings.css'

const note = text => e('p', { class: 'ai-note' }, text)
const format = value => value.toLocaleString(locale)
const ceiling = value => value ? format(value) : t('不限')
export const limitReset = () => t('每天 UTC 00:00（北京时间 08:00）重置。')
const unsupported = () => t('当前模型未返回 token 用量，只能限制调用次数。已保存的 token 上限暂停生效。')

export function limitInput(name, value, max = Number.MAX_SAFE_INTEGER) {
  return input(name, { type: 'number', min: 0, max, step: 1, value: value || '', placeholder: t('不限') })
}

function meter(label, used, limit, value) {
  const bar = limit && value != null ? e('progress', { value, max: limit, 'aria-label': label,
    class: value >= limit ? 'full' : value >= 0.8 * limit ? 'near' : '' }) : null
  return e('div', { class: 'ai-meter' }, e('span', {}, label),
    e('strong', {}, used, limit == null ? '' : ' / ' + ceiling(limit)), bar)
}

export function usage({ calls, reported, total, supportsTokens, callLimit, tokenLimit, detail }) {
  const count = reported || !calls ? format(total) : t('未返回')
  // A note spanning an auto-fit grid would keep otherwise empty columns open.
  const meters = e('div', { class: 'ai-meters' },
    meter(t('今日调用'), format(calls), callLimit, calls),
    supportsTokens || reported ? meter(t('今日 token'), count, supportsTokens ? tokenLimit : null, reported || !calls ? total : null) : null)
  if (detail?.detailed) meters.append(meter(t('输入 / 输出'), format(detail.input) + ' / ' + format(detail.output)))
  const box = e('div', { class: 'ai-usage' }, meters)
  if (supportsTokens || reported) {
    // Calls are counted before inference and tokens after the response.
    box.append(note(t`token 用量 · 已返回 ${format(reported)} 次 · 未返回 ${format(calls - reported)} 次`))
  }
  if (detail?.detailed) box.append(note(t('输入与输出仅统计提供明细的请求。')))
  return box
}

export function workspaceUsage(data, vector) {
  const title = vector ? t('今日向量用量') : t('工作区问答用量')
  const limits = vector ? { calls: data.total.used, reported: data.total.reported, total: data.total.consumed,
    supportsTokens: data.reports, callLimit: data.total.calls, tokenLimit: data.total.tokens }
    : { ...data.usage, detail: data.usage, supportsTokens: data.supportsTokens, callLimit: data.dailyCalls, tokenLimit: data.dailyTokens }
  const status = !data.tested ? t('尚未通过连接测试，请先测试或保存设置。') : !limits.supportsTokens ? unsupported() : ''
  return e('section', { class: 'ai-summary' },
    e('h3', { class: 'ai-heading' }, icon('chart'), title, vector ? e('small', {}, t`${data.dimensions} 维`) : null),
    usage(limits), status ? note(status) : null,
    note(limitReset()),
    e('details', { class: 'ai-counting' }, e('summary', {}, t('用量说明'), icon('chevron')),
      note(vector ? t('失败和超时也计入次数。token 按服务返回的用量累计，最后一批可能超出上限。')
        : t('每次发起模型请求记 1 次，失败和超时也计入。没有匹配资料、获取模型列表和连接测试不计入。'))))
}

export function spaceAISettings(space, onChange) {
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
        details.append(e('strong', {}, external ? [t('需成员确认'), data.name === data.host ? '' : data.name, address].filter(Boolean).join(' · ')
          : t('已信任') + ' · ' + data.name))
        if (data.plainHTTP) details.append(e('p', { class: 'ai-warning' }, t('HTTP 明文传输，问题、文档片段和密钥均未加密。')))
        details.append(note(t('开启时不会上传整个空间。成员提问时，系统会把问题、追问带入的先前问题、标题或文件名、复核状态和匹配的原文片段发送给上方模型。附件只发送已提取的相关文字，不会上传附件原文件。')),
          note(external ? t('仅使用提问者可导出的资料，附件还需下载权限。提问者每次进入问答页只需确认一次。服务方可能留存收到的内容。')
            : t('工作区已信任此服务。成员无需确认，跨空间提问也可能发送有权阅读但无法导出的资料。')),
          note(t('关闭后，新的问答不再使用此空间的资料。已发送的内容无法撤回。')),
          note(t('文档向量化单独管理。关闭问答不会停止已授权的建库任务。')))
        if (!data.limit.supportsTokens) details.append(note(unsupported()))
      }
      if (body) onChange?.()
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
