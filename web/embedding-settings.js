import { element as e, field, input } from './dom.js'
import { t } from './i18n.js'
import { icon } from './icons.js'
import { limitInput, usage } from './answer-limits.js'

const note = text => e('p', { class: 'ai-note' }, text)

export function embeddingApproval(fields, trusted, saved, warning) {
  const status = e('div', { 'aria-live': 'polite' })
  const approved = e('p', { class: 'ai-index-approved' }, icon('tick'), t('已允许空间管理员选择文档并开启向量化。'))
  const approve = input('approve', { type: 'checkbox' })
  const confirm = e('label', { class: 'check-line' }, approve, t('我同意将空间管理员选定的文档文字及后续更新发送给此服务。'))
  const section = e('section', { class: 'ai-index-permission' }, status,
    note(t('无论是否信任，建库都要由空间管理员确认范围。此后系统会自动发送所选页面、勾选的附件文字及后续更新，可能消耗大量向量额度。')))

  // Only connection inputs and trust affect approval. Never submit an
  // automatic confirmation on behalf of the administrator.
  const controls = [...fields.querySelectorAll('input'), trusted]
  const changed = control => control.type === 'checkbox'
    ? control.checked !== control.defaultChecked
    : control.value.trim() !== control.defaultValue.trim()
  const matchesSaved = () => saved && !controls.some(changed)
  let reviewRequired = false
  function refresh() {
    approve.checked = false
    approve.removeAttribute('aria-invalid')
    const current = !reviewRequired && matchesSaved()
    warning.hidden = !saved || current
    const message = current ? approved : confirm
    if (status.firstChild !== message) status.replaceChildren(message)
  }
  refresh()
  // A service may change its output dimensions without changing its URL or model ID.
  function requireConfirmation() {
    if (!reviewRequired && matchesSaved()) {
      reviewRequired = true
      refresh()
    }
  }
  return { section, matchesSaved, refresh, requireConfirmation }
}

export function embeddingFields(data) {
  function pair(name, label, tokenLabel) {
    const token = field(tokenLabel, limitInput(name + 'Tokens', data[name]?.tokens))
    token.classList.add('embedding-token')
    return e('div', { class: 'ai-workspace-limits' }, field(label, limitInput(name + 'Calls', data[name]?.calls, 1000000)), token)
  }
  return [
    pair('background', t('后台建库每日调用上限'), t('后台建库每日 token 上限')),
    pair('default', t('每个空间默认每日调用上限'), t('每个空间默认每日 token 上限')),
    field(t('每批片段数（1–32）'), input('batch', { type: 'number', min: 1, max: 32, required: true, value: data.batch || 8 })),
    note(t('后台建库和成员提问共用向量额度。降低建库上限可为提问预留额度。')),
  ]
}

export function embeddingBody(body) {
  for (const name of ['background', 'default']) {
    body[name] = { calls: Number(body[name + 'Calls']), tokens: Number(body[name + 'Tokens'] || 0) }
    delete body[name + 'Calls']
    delete body[name + 'Tokens']
  }
  body.batch = Number(body.batch)
  body.approve = Boolean(body.approve)
}

export function embeddingUsage(m, reports) {
  return usage({ calls: m.used, reported: m.reported, total: m.consumed, supportsTokens: reports, callLimit: m.calls, tokenLimit: m.tokens })
}
