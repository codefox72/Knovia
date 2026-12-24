import { switchState } from './switch.js'
import { api, button, element as e, field, form, input } from './dom.js'
import { t } from './i18n.js'
import { select } from './select.js'
import { limitInput, workspaceUsage } from './answer-limits.js'
import { showSpaceLimits } from './answer-space-table.js'

const path = '/api/admin/answers'
const policy = '/api/search/ask/external'
const labels = { off: t('关闭', 'mode'), local: t('本机模型'), external: t('外部模型'), default: t('使用服务器配置') }
const note = text => e('p', { class: 'ai-note' }, text)
const number = (name, value, min, max) => input(name, { type: 'number', value, min, max, required: true })

export async function showAnswerSettings(host, onMode, memberSettings) {
  const card = e('section', { class: 'settings-card ai-settings' }, t('正在加载设置…'))
  const panel = e('section', { class: 'settings-panel' }, e('h1', {}, t('AI 设置')), card)
  host.replaceChildren(panel)
  const retry = () => showAnswerSettings(host, onMode, memberSettings)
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
    const testHint = note(t('测试和保存各发送一次固定样例，检查连接和 token 支持情况，不会发送工作区文档。'))
    const settings = form(() => submit(false), [
      field(t('问答模式'), mode), fields,
      field(t('当前密码'), password),
      e('div', { class: 'ai-actions' }, testHint, test), error, saved,
    ], t('保存 AI 设置'))
    const save = settings.querySelector('button[type=submit]')
    settings.querySelector('.ai-actions').append(save)
    const approvals = e('div')
    card.replaceChildren(e('h2', {}, t('知识库问答')),
      note(t('空间默认关闭 AI。模型通过测试后，空间管理员可在空间设置中开启问答。')),
      settings, approvals)
    // Give each saved/tested configuration its own host. A late limits
    // response for the previous model must not re-enable a closed service.
    let limits
    function refreshUsage() {
      card.querySelector('.ai-summary')?.remove()
      if (active !== 'off') card.append(workspaceUsage(data))
      limits = e('section', { class: 'settings-card ai-settings answer-limits', hidden: mode.value !== data.mode })
      panel.querySelector('.answer-limits')?.remove()
      panel.append(limits)
      void showSpaceLimits(limits, memberSettings)
      if (active === 'external' && data.tested) void workspaceApproval(approvals)
    }
    let busy = false
    let showTokenLimit

    function changeMode() {
      const selected = mode.value
      // Leave the mode picker usable. Switching off an active service still
      // requires a password and an explicit save.
      password.disabled = save.disabled = selected === 'off' && active === 'off'
      testHint.hidden = test.hidden = selected === 'off'
      approvals.hidden = selected !== data.mode
      if (limits) limits.hidden = selected !== data.mode
      fields.replaceChildren()
      showTokenLimit = null
      if (selected === 'off' || selected === 'default') {
        if (selected === 'default') fields.append(note(t`服务器当前使用${labels[data.serverMode]}。`))
        if (['local', 'external'].includes(data.mode)) fields.append(note(t('保存将清除界面中配置的模型和密钥。')))
        return
      }
      const external = selected === 'external'
      const draft = data.mode === selected ? data : {}
      const endpoint = input('endpoint', { type: 'url', required: true, autocomplete: 'off', spellcheck: 'false',
        value: draft.endpoint || '', placeholder: external ? 'https://api.example.com/v1/chat/completions' : 'http://127.0.0.1:11434/v1/chat/completions' })
      const warning = e('p', { class: 'ai-warning', role: 'status', hidden: true },
        t('HTTP 明文传输，问题、文档片段和密钥均未加密。'))
      fields.append(note(external
        ? t('可填写 HTTP 或 HTTPS 地址，支持 IP 和域名。更换模型、地址或代理后需要重新授权，每次外发前须由提问者确认。')
        : t('使用 Knovia 服务器上的 HTTP 回环 IP 和端口。请确认服务不会转发资料。')),
        field(t('服务地址'), endpoint), warning,
        note(t('只填根地址或以 /v1 结尾的地址时，会自动补全为 /v1/chat/completions。也可填写完整接口地址。')))
      if (external) {
        const proxy = input('proxy', { type: 'url', autocomplete: 'off', spellcheck: 'false', maxlength: 2048,
          value: draft.proxy || '', placeholder: 'socks5h://127.0.0.1:1080' })
        fields.append(field(t('代理地址（选填）'), proxy),
          note(t('留空直连。可填 socks5h://127.0.0.1:1080 或 http://127.0.0.1:7890。请使用 Knovia 服务器可访问的可信代理。')))
        const clearAuth = input('clearProxyAuth', { type: 'checkbox' })
        if (draft.hasProxyAuth) {
          const clearAuthLabel = e('label', { class: 'ai-clear-key check-line' }, clearAuth, t('不使用已保存的代理账号和密码'))
          proxy.addEventListener('input', () => {
            clearAuthLabel.hidden = proxy.value.trim() !== draft.proxy
            if (clearAuthLabel.hidden) clearAuth.checked = false
          })
          fields.append(clearAuthLabel)
        }
        const secret = input('secret', { type: 'password', autocomplete: 'new-password', maxlength: 4096 })
        const clear = input('clearSecret', { type: 'checkbox' })
        const clearLabel = e('label', { class: 'ai-clear-key check-line' }, clear, t('不使用 API 密钥，保存后清除旧密钥'))
        const secretHint = note('')
        let wasHTTP
        function updateSecurity() {
          const plain = /^http:\/\//i.test(endpoint.value.trim())
          if (wasHTTP !== plain) {
            clear.checked = false
            secret.value = ''
          }
          wasHTTP = plain
          warning.hidden = !plain
          clearLabel.hidden = !plain || !draft.hasSecret
          secret.disabled = clear.checked
          if (clear.checked) secret.value = ''
          const reenter = plain && draft.hasSecret && (proxy.value.trim() !== (draft.proxy || '') || clearAuth.checked)
          secret.required = !clear.checked && (reenter || (!plain && !draft.hasSecret))
          secret.placeholder = draft.hasSecret && !reenter && !clear.checked ? t('留空保留原密钥') : ''
          secretHint.textContent = reenter ? t('更改 HTTP 模型的代理后，请重新填写 API 密钥或选择不使用密钥。') : plain
            ? t('HTTP 服务无需认证时，可不填写 API 密钥。')
            : t('更换服务地址后请重新填写密钥。')
        }
        endpoint.addEventListener('input', updateSecurity)
        proxy.addEventListener('input', updateSecurity)
        clearAuth.addEventListener('change', updateSecurity)
        clear.addEventListener('change', updateSecurity)
        updateSecurity()
        fields.append(field(t('API 密钥'), secret), field(t('服务名称（选填）'), input('name', { value: draft.name || '', maxlength: 128,
          placeholder: t('例如，公司内网 AI') })), clearLabel, secretHint,
          note(t('服务名称供成员在外发确认时识别服务，留空显示服务地址。')))
      }
      const model = input('model', { required: true, value: draft.model || '', autocomplete: 'off', maxlength: 256, placeholder: t('手动填写或从列表选择') })
      const list = e('div', { class: 'ai-model-list', hidden: true })
      const discover = button(t('获取模型列表'), () => {
        if (!endpoint.reportValidity() || fields.querySelector('[name=proxy]')?.reportValidity() === false ||
          !password.reportValidity() || fields.querySelector('[name=secret]')?.reportValidity() === false) return
        return submit('models', ids => {
          const picker = select('availableModels', [['', t('选择模型')], ...ids.map(id => [id, id])], { 'aria-label': t('可用模型') })
          picker.addEventListener('change', () => {
            if (picker.value && model.value !== picker.value) {
              model.value = picker.value
              showTokenLimit(false)
            }
          })
          list.replaceChildren(field(t('可用模型'), picker))
          list.hidden = false
          picker.focus()
        })
      })
      fields.oninput = event => {
        if (['secret', 'endpoint', 'proxy', 'clearSecret', 'clearProxyAuth'].includes(event.target.name)) {
          list.hidden = true
          list.replaceChildren()
          showTokenLimit(false)
        }
        if (event.target === model) showTokenLimit(false)
      }
      fields.append(e('div', { class: 'ai-model-row' }, field(t('模型名称'), model), discover), list,
        note(t('获取列表前请填写下方的当前密码。如果服务未提供列表，可直接填写模型 ID。')),
        field(t('超时秒数（1–30）'), number('timeoutSeconds', draft.timeoutSeconds || 30, 1, 30)))
      const totals = e('div', { class: 'ai-workspace-limits' },
        field(t('工作区每日调用总上限（次）'), limitInput('dailyCalls', draft.dailyCalls, 1000000)))
      const tokenField = field(t('工作区每日 token 总上限'), limitInput('dailyTokens', draft.dailyTokens))
      const hint = note('')
      showTokenLimit = supported => {
        if (supported) totals.append(tokenField)
        else tokenField.remove()
        hint.textContent = t('所有空间共用工作区额度。留空或填 0 表示不限。') + ' ' + (supported
          ? t('达到次数或 token 上限后，暂停后续调用。')
          : t('测试或保存后，模型返回用量时可设置 token 总上限。'))
      }
      showTokenLimit(draft.tested && draft.supportsTokens)
      fields.append(totals, hint)
    }

    mode.addEventListener('change', changeMode)
    settings.addEventListener('input', resetMessage)
    settings.addEventListener('change', resetMessage)
    function resetMessage() { saved.textContent = error.textContent = '' }
    changeMode()
    refreshUsage()

    async function submit(check, displayModels) {
      if (busy) return
      const body = { ...Object.fromEntries(new FormData(settings)), revision: data.revision }
      delete body.availableModels
      for (const key of ['clearSecret', 'clearProxyAuth']) if (body[key]) body[key] = true
      for (const key of ['timeoutSeconds', 'dailyCalls', 'dailyTokens']) if (key in body) body[key] = Number(body[key])
      for (const key of ['name', 'model', 'endpoint', 'proxy']) if (key in body) body[key] = body[key].trim()
      busy = true
      settings.inert = true
      resetMessage()
      saved.textContent = displayModels ? t('正在获取模型列表…') : check ? t('正在测试连接…') : t('正在保存…')
      try {
        const result = await api(displayModels ? path + '/models' : check ? path + '/test' : path, { method: check ? 'POST' : 'PUT', body })
        if (displayModels) {
          saved.textContent = ''
          displayModels(result.models)
        } else if (check) {
          showTokenLimit?.(result.supportsTokens)
          const text = result.synthesis ? t('连接成功，支持综合回答。') : t('连接成功，模型返回了原文摘录。')
          saved.textContent = text + ' ' + (result.supportsTokens ? t('支持 token 统计。') : t('未返回 token 用量，只能限制调用次数。'))
          if (result.active) {
            data.tested = true
            data.supportsTokens = result.supportsTokens
            refreshUsage()
          }
        } else render(result, t('AI 设置已保存'))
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
    const address = (data.plainHTTP ? 'http://' : 'https://') + data.host
    host.replaceChildren(e('h3', {}, t('工作区外发授权'), ' · ', switchState(data.workspaceAllowed)), note(data.name === data.host ? address : data.name + ' · ' + address),
      note(t('授权后，空间管理员可在空间设置中开启 AI 问答。停止工作区外发会同时关闭各空间的授权。')), toggle)
  } catch (error) {
    host.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => workspaceApproval(host)))
  }
}
