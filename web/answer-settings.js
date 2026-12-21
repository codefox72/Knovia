import { api, button, element as e, field, form, input } from './dom.js'
import { t } from './i18n.js'
import { select } from './select.js'
import './answer-settings.css'

const path = '/api/admin/answers'
const policy = '/api/search/ask/external'
const labels = { off: t('关闭', 'mode'), local: t('本机模型'), external: t('外部模型'), default: t('使用服务器配置') }
const note = text => e('p', { class: 'ai-note' }, text)
const number = (name, value, min, max) => input(name, { type: 'number', value, min, max, required: true })

export async function showAnswerSettings(host, onMode) {
  const card = e('section', { class: 'settings-card ai-settings' }, t('正在加载设置…'))
  const panel = e('section', { class: 'settings-panel' }, e('h1', {}, t('AI 设置')), card)
  host.replaceChildren(panel)
  const retry = () => showAnswerSettings(host, onMode)
  try {
    render(await api(path))
  } catch (error) {
    card.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), retry))
  }

  function render(data, message = '') {
    if (!panel.isConnected) return
    const active = data.mode === 'default' ? data.serverMode : data.mode
    onMode(active === 'off' ? null : active)
    const modes = Object.entries(labels).filter(([key]) => key !== 'default' || data.serverMode)
    const mode = select('mode', modes, { 'aria-label': t('问答模式') })
    mode.value = data.mode
    const fields = e('div', { class: 'ai-fields' })
    const password = input('password', { type: 'password', autocomplete: 'current-password', required: true })
    const saved = e('p', { class: 'workspace-settings-saved', role: 'status' }, message)
    const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
    const test = button(t('测试连接'), () => { if (settings.reportValidity()) return submit(true) })
    const testHint = note(t('测试仅发送固定样例，不会发送文档或保存设置。外部服务可能收费。'))
    const settings = form(() => submit(false), [
      field(t('问答模式'), mode), fields,
      field(t('当前密码'), password),
      e('div', { class: 'ai-actions' }, testHint, test), error, saved,
    ], t('保存 AI 设置'))
    const save = settings.querySelector('button[type=submit]')
    settings.querySelector('.ai-actions').append(save)
    const approvals = e('div')
    card.replaceChildren(e('h2', {}, t('知识库问答')),
      note(t('启用后，成员可从侧栏提问。系统按当前权限检索正式文档和已索引的附件，无需预先向量化。')),
      settings, approvals)
    let busy = false

    function changeMode() {
      const selected = mode.value
      testHint.hidden = test.hidden = selected === 'off'
      approvals.hidden = selected !== data.mode
      fields.replaceChildren()
      if (selected === 'off' || selected === 'default') {
        if (selected === 'default') fields.append(note(t`服务器当前使用${labels[data.serverMode]}。`))
        if (['local', 'external'].includes(data.mode)) fields.append(note(t('保存将清除界面中配置的模型和密钥。')))
        return
      }
      const external = selected === 'external'
      const draft = data.mode === selected ? data : {}
      const endpoint = input('endpoint', { type: 'url', required: true, autocomplete: 'off', spellcheck: 'false',
        value: draft.endpoint || '', placeholder: external ? 'https://api.example.com/v1/chat/completions' : 'http://127.0.0.1:11434/v1/chat/completions' })
      fields.append(note(external
        ? t('使用公网 HTTPS 地址。更换模型或连接参数后，工作区和空间需要重新授权。每次提问前还需本人确认。')
        : t('使用 Knovia 服务器上的 HTTP 回环地址，填写端口及完整的 Chat Completions 路径。请确认服务不会转发资料。')),
        field(t('服务地址'), endpoint),
        field(t('模型名称'), input('model', { required: true, value: draft.model || '', autocomplete: 'off', maxlength: 256 })))
      if (external) {
        const secret = input('secret', { type: 'password', autocomplete: 'new-password', required: !draft.hasSecret, maxlength: 4096,
          placeholder: draft.hasSecret ? t('留空保留原密钥') : '' })
        endpoint.addEventListener('input', () => { secret.required = !draft.hasSecret || endpoint.value.trim() !== draft.endpoint })
        fields.append(field(t('服务名称'), input('name', { required: true, value: draft.name || '', maxlength: 128 })),
          field(t('API 密钥'), secret), note(t('更换服务地址后请重新填写密钥。')),
          field(t('每日调用上限'), number('dailyCalls', draft.dailyCalls || 100, 1, 1000000)),
          field(t('每次估算费用（微美元）'), number('costMicros', draft.costMicros || 0, 0, 1000000000)))
      }
      fields.append(field(t('超时秒数（1–30）'), number('timeoutSeconds', draft.timeoutSeconds || 30, 1, 30)))
    }

    mode.addEventListener('change', changeMode)
    settings.addEventListener('input', resetMessage)
    settings.addEventListener('change', resetMessage)
    function resetMessage() { saved.textContent = error.textContent = '' }
    changeMode()
    if (active === 'external') void workspaceApproval(approvals)

    async function submit(check) {
      if (busy) return
      const body = { ...Object.fromEntries(new FormData(settings)), revision: data.revision }
      for (const key of ['timeoutSeconds', 'dailyCalls', 'costMicros']) if (key in body) body[key] = Number(body[key])
      for (const key of ['name', 'model', 'endpoint']) if (key in body) body[key] = body[key].trim()
      busy = true
      settings.inert = true
      resetMessage()
      saved.textContent = check ? t('正在测试连接…') : t('正在保存…')
      try {
        const result = await api(check ? path + '/test' : path, { method: check ? 'POST' : 'PUT', body })
        if (check) saved.textContent = result.synthesis ? t('连接成功，支持综合回答。') : t('连接成功，模型返回了原文摘录。')
        else render(result, t('AI 设置已保存'))
      } catch (failure) {
        saved.textContent = ''
        error.replaceChildren(failure.message, failure.status === 409 ? button(t('刷新'), retry) : '')
      } finally {
        settings.inert = busy = false
      }
    }
  }
}

async function workspaceApproval(host) {
  try {
    const data = await api(policy + '?space=0')
    const toggle = button(data.workspaceAllowed ? t('停止工作区外发') : t('允许工作区外发'), async () => {
      toggle.disabled = true
      try {
        await api(policy, { method: 'PUT', body: { space: 0, allowed: !data.workspaceAllowed, revision: data.workspaceRevision } })
        await workspaceApproval(host)
      } catch (error) {
        host.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => workspaceApproval(host)))
      }
    })
    host.replaceChildren(e('h3', {}, t('工作区外发授权')), note(data.name + ' · ' + data.host),
      note(t('授权后，空间管理员可在「知识库问答」中允许此空间外发。')), toggle)
  } catch (error) {
    host.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => workspaceApproval(host)))
  }
}
