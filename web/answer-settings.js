import { switchState } from './switch.js'
import { api, button, element as e, field, form, input } from './dom.js'
import { t } from './i18n.js'
import { icon } from './icons.js'
import { select } from './select.js'
import { limitInput, workspaceUsage } from './answer-limits.js'
import { embeddingSummary, showSpaceLimits } from './answer-space-table.js'
import { embeddingApproval, embeddingFields, embeddingBody } from './embedding-settings.js'

const policy = '/api/search/ask/external'
const labels = { off: t('关闭', 'mode'), service: t('启用'), default: t('使用服务器配置') }
const note = text => e('p', { class: 'ai-note' }, text)
// Preserve previously approved loopback configurations. New services always
// require member confirmation, regardless of the supplied URL.
const savedTrust = data => data.mode === 'default' ? data.serverMode === 'local' : data.mode === 'local' || Boolean(data.trusted)
const trustLabel = (trusted, vector) => trusted ? t('已信任') : vector ? t('提问需逐次确认') : t('需成员确认')
const number = (name, value, min, max) => input(name, { type: 'number', value, min, max, required: true })

const heading = (glyph, title) => e('h3', { class: 'ai-heading' }, icon(glyph), title)
const warningLine = text => e('p', { class: 'ai-warning', role: 'status' }, icon('warning'), text)

function serviceChoice(title, i, active, choose) {
  const status = e('span', { class: 'ai-state' })
  const meta = e('span', { class: 'ai-meta' }, t('正在加载设置…'))
  const tile = button([
    e('span', { class: 'ai-symbol' }, icon(i ? 'layers' : 'ask')),
    e('strong', {}, title), status, meta,
  ], choose, { 'aria-pressed': String(active), class: 'ai-choice' })
  function update(data) {
    const enabled = data.mode !== 'off'
    status.textContent = enabled ? t('已启用') : t('已关闭')
    status.classList.toggle('enabled', enabled)
    if (enabled) {
      const model = data.model || labels.default
      meta.replaceChildren(e('span', { title: model }, model), e('span', {}, trustLabel(savedTrust(data), i)))
    } else {
      meta.textContent = i ? t('按语义查找相关资料') : t('根据知识库内容回答问题')
    }
  }
  return { tile, update, failed() { meta.textContent = t('加载失败') } }
}

function networkOptions(draft, proxy, pinField, pin) {
  const timeout = number('timeoutSeconds', draft.timeoutSeconds || 30, 1, 30)
  const summary = e('span')
  const options = e('details', { class: 'ai-network', open: !!(draft.proxy || draft.privateIP) },
    e('summary', {}, icon('settings'), t('网络设置'), summary, icon('chevron')),
    e('div', { class: 'ai-grid' }, field(t('代理地址（选填）'), proxy), field(t('超时秒数（1–30）'), timeout)),
    pinField, note(t('留空直连。可填 socks5h://127.0.0.1:1080 或 http://127.0.0.1:7890。请使用 Knovia 服务器可访问的可信代理。')))
  function sync() {
    summary.textContent = [proxy.value.trim() ? t('使用代理') : t('直连'),
      !pin.disabled && pin.value.trim() ? t('已固定 IP') : '', timeout.value && t`${timeout.value} 秒`].filter(Boolean).join(' · ')
  }
  // Show a collapsed field before the browser focuses its validation error.
  options.addEventListener('invalid', () => { options.open = true }, true)
  options.addEventListener('input', sync)
  return { options, sync }
}

export async function showAnswerSettings(host, onMode, memberSettings, onVector, vector = false) {
  const urls = ['/api/admin/answers', '/api/admin/embeddings']
  const path = urls[Number(vector)]
  const choices = [t('知识库问答'), t('文档向量化')].map((name, i) =>
    serviceChoice(name, i, Boolean(i) === vector, () => {
      if (Boolean(i) !== vector) return showAnswerSettings(host, onMode, memberSettings, onVector, Boolean(i))
    }))
  const tiles = choices.map(choice => choice.tile)
  const other = Number(!vector)
  void api(urls[other]).then(choices[other].update).catch(choices[other].failed)
  const card = e('section', { class: 'ai-settings ai-service' }, t('正在加载设置…'))
  const panel = e('section', { class: 'settings-panel ai-console' }, e('h1', {}, t('AI 设置')), e('div', { class: 'ai-services' }, tiles), card)
  host.replaceChildren(panel)
  const retry = () => showAnswerSettings(host, onMode, memberSettings, onVector, vector)
  try {
    render(await api(path))
  } catch (error) {
    card.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), retry))
  }

  function render(data, message = '') {
    if (!panel.isConnected) return
    choices[Number(vector)].update(data)
    const savedMode = ['off', 'default'].includes(data.mode) ? data.mode : 'service'
    const active = savedMode === 'off' ? 'off' : savedTrust(data) ? 'local' : 'external'
    if (vector) onVector(active === 'external')
    else onMode(active === 'off' ? null : active)
    const modeLabel = vector ? t('向量化模式') : t('问答模式')
    const modes = Object.entries(labels).filter(([key]) => key !== 'default' || data.serverMode)
    const mode = select('mode', modes, { 'aria-label': modeLabel })
    mode.value = savedMode
    const matchesSaved = () => mode.value === savedMode
    const fields = e('div', { class: 'ai-fields ai-connection' })
    const consent = e('div', { class: 'ai-consent' })
    const quota = e('div', { class: 'ai-quota' })
    const meter = e('div', { class: 'ai-current' })
    const info = e('div', { class: 'ai-guide', hidden: true },
      note(vector ? t('支持 OpenAI 兼容接口。填写根地址或以 /v1 结尾的地址时自动补全为 /v1/embeddings。') : t('只填根地址或以 /v1 结尾的地址时，会自动补全为 /v1/chat/completions。也可填写完整接口地址。')),
      note(t('获取列表前请填写下方的当前密码。如果服务未提供列表，可直接填写模型 ID。')),
      note(t('服务名称供成员在外发确认时识别服务，留空显示服务地址。')))
    const help = button(icon('info'), () => {
      info.hidden = !info.hidden
      help.setAttribute('aria-expanded', String(!info.hidden))
    }, { 'aria-label': t('连接说明'), class: 'ai-help', 'aria-expanded': 'false', title: t('连接说明') })
    const title = heading('link', t('服务连接'))
    title.append(help)
    const description = note(vector ? t('为已授权的页面建立索引。成员提问时自动使用，暂不可用时沿用原问答。向量额度与问答额度独立。') : t('空间默认关闭 AI。模型通过测试后，空间管理员可在空间设置中开启问答。'))
    const main = e('section', { class: 'settings-card ai-editor' },
      e('header', {}, title, mode), info, description, fields, quota)
    const approvals = e('div', { class: 'ai-approvals' })
    const intro = e('div', { class: 'ai-intro', hidden: true }, heading('info', t('空间授权')), description.cloneNode(true))
    const side = e('aside', { class: 'ai-side' }, consent, intro, meter, approvals)
    const password = input('password', { type: 'password', autocomplete: 'current-password', required: true })
    const saved = e('p', { class: 'workspace-settings-saved', role: 'status' }, message)
    const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
    const test = button([icon('link'), t('测试连接')], () => { if (settings.reportValidity()) return submit(true) })
    const testHint = note(t('测试和保存各发送一次固定样例，检查连接和 token 支持情况，不会发送工作区文档。'))
    const controls = e('div', { class: 'ai-actions' }, test)
    const settings = form(() => submit(false), [
      e('div', { class: 'ai-columns' }, main, side),
      e('footer', { class: 'settings-card ai-submit' }, field(t('当前密码'), password), controls, testHint, error, saved),
    ], vector ? t('保存向量设置') : t('保存 AI 设置'))
    const save = settings.querySelector('button[type=submit]')
    save.prepend(icon('tick'))
    controls.append(save)
    card.replaceChildren(settings)
    // Give each saved/tested configuration its own host. A late limits
    // response for the previous model must not re-enable a closed service.
    let limits
    function refreshUsage() {
      meter.replaceChildren()
      if (active !== 'off') meter.append(workspaceUsage(data, vector))
      if (vector) {
        if (active !== 'off') {
          limits = embeddingSummary(data, retry)
          panel.append(limits)
        }
        return
      }
      limits = e('section', { class: 'settings-card ai-settings answer-limits', hidden: !matchesSaved() })
      panel.querySelector('.answer-limits')?.remove()
      panel.append(limits)
      void showSpaceLimits(limits, memberSettings)
      if (active === 'external' && data.tested) void workspaceApproval(approvals)
    }
    let busy = false
    let showTokenLimit
    let approval

    function changeMode() {
      const selected = mode.value
      // Leave the mode picker usable. Switching off an active service still
      // requires a password and an explicit save.
      password.disabled = save.disabled = selected === 'off' && active === 'off'
      testHint.hidden = test.hidden = selected === 'off'
      approvals.hidden = !matchesSaved()
      if (limits) limits.hidden = !matchesSaved()
      meter.hidden = !matchesSaved()
      description.hidden = selected === 'service'
      intro.hidden = selected !== 'service' || matchesSaved()
      help.hidden = selected !== 'service'
      info.hidden = true
      help.setAttribute('aria-expanded', 'false')
      fields.replaceChildren()
      consent.replaceChildren()
      quota.replaceChildren()
      fields.oninput = null
      showTokenLimit = null
      approval = null
      if (selected === 'off' || selected === 'default') {
        if (selected === 'default') fields.append(note(t('使用服务器配置') + ' · ' + trustLabel(data.serverMode === 'local', vector)))
        if (savedMode === 'service') fields.append(warningLine(vector ? t('停用将清空所有空间的向量索引和授权，保留原始文档。') : t('保存将清除界面中配置的模型和密钥。')))
        return
      }
      const draft = matchesSaved() ? data : {}
      const trusted = input('trusted', { type: 'checkbox', checked: savedTrust(draft), 'aria-describedby': 'ai-trust-summary ai-trust-policy' })
      const effect = e('p', { id: 'ai-trust-summary', 'aria-live': 'polite' })
      const trustReset = warningLine(t('连接信息已改变，已取消信任勾选。请重新核实接收方。'))
      trustReset.hidden = true
      const boundary = note(t('请先核实服务商和代理是否留存、转发数据或用于训练。Knovia 无法验证对方的数据处理方式。'))
      boundary.id = 'ai-trust-policy'
      const consequence = warningLine(vector ? t('更改模型、连接、信任设置或向量维度会清空向量索引，空间管理员需重新授权。') : t('更改信任设置后，空间管理员需重新授权问答。'))
      const trust = e('section', { class: 'ai-trust' }, heading('shield', t('数据与授权')),
        e('label', { class: 'ai-trust-switch' }, t('信任此 AI 服务'), trusted), effect, boundary, trustReset, consequence)
      trusted.setAttribute('aria-label', t('信任此 AI 服务，成员无需确认'))
      consent.append(trust)
      const endpoint = input('endpoint', { type: 'url', required: true, autocomplete: 'off', spellcheck: 'false',
        value: draft.endpoint || '', placeholder: 'https://api.example.com/v1' + (vector ? '/embeddings' : '/chat/completions') })
      const warning = warningLine(t('HTTP 明文传输，问题、文档片段和密钥均未加密。'))
      const pin = input('privateIP', { value: draft.privateIP || '', placeholder: '10.0.0.8', autocomplete: 'off' })
      const pinField = field(t('固定内网 IP（选填）'), pin)
      const proxy = input('proxy', { type: 'url', autocomplete: 'off', spellcheck: 'false', maxlength: 2048,
        value: draft.proxy || '', placeholder: 'socks5h://127.0.0.1:1080' })
      const network = networkOptions(draft, proxy, pinField, pin)
      const clearAuth = input('clearProxyAuth', { type: 'checkbox' })
      if (draft.hasProxyAuth) {
        const clearAuthLabel = e('label', { class: 'ai-clear-key check-line' }, clearAuth, t('不使用已保存的代理账号和密码'))
        proxy.addEventListener('input', () => {
          clearAuthLabel.hidden = proxy.value.trim() !== draft.proxy
          if (clearAuthLabel.hidden) clearAuth.checked = false
        })
        network.options.append(clearAuthLabel)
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
        pin.disabled = pinField.hidden = !/^https:\/\//i.test(endpoint.value.trim())
        network.sync()
        warning.hidden = !plain
        clearLabel.hidden = !plain || !draft.hasSecret
        secret.disabled = clear.checked
        if (clear.checked) secret.value = ''
        const changedTrust = draft.hasSecret && trusted.checked !== savedTrust(draft)
        const reenter = changedTrust || plain && draft.hasSecret && (proxy.value.trim() !== (draft.proxy || '') || clearAuth.checked)
        secret.required = !clear.checked && (reenter || (!plain && !draft.hasSecret))
        secret.placeholder = draft.hasSecret && !reenter && !clear.checked ? t('留空保留原密钥') : plain ? t('无需认证可留空') : 'sk-…'
        secretHint.textContent = changedTrust ? t('更改信任设置后，请重新填写 API 密钥。')
          : reenter ? t('更改 HTTP 模型的代理后，请重新填写 API 密钥或选择不使用密钥。')
            : !plain && draft.hasSecret && draft.endpoint !== endpoint.value.trim() ? t('更换服务地址后请重新填写密钥。') : ''
        secretHint.hidden = !secretHint.textContent
      }
      function updateTrust() {
        effect.textContent = vector
          ? trusted.checked ? t('成员无需逐次确认。服务会收到本次问题和带入的先前问题，用于查找相关资料。')
            : t('成员每次提问时，需确认是否发送当前问题和带入的先前问题。跳过发送仍可使用原问答。勾选后免逐次确认。')
          : trusted.checked ? t('空间授权后，成员无需确认。服务会收到问题、带入的先前问题和资料片段。成员可阅读但无法导出的内容也可能发送。')
            : t('工作区和空间授权后，成员每次进入问答页只需确认一次，即可发送问题、带入的先前问题和可导出的资料片段。勾选后，成员可阅读但无法导出的内容也可能发送，且无需成员确认。')
        if (trusted.checked) trustReset.hidden = true
        if (!vector) consequence.hidden = !matchesSaved() || trusted.checked === savedTrust(draft)
        approvals.hidden = !matchesSaved() || trusted.checked
        updateSecurity()
        approval?.refresh()
        if (approval?.matchesSaved()) showTokenLimit(draft.supportsTokens)
      }
      trusted.addEventListener('change', updateTrust)
      updateTrust()
      endpoint.addEventListener('input', updateSecurity)
      proxy.addEventListener('input', updateSecurity)
      clearAuth.addEventListener('change', updateSecurity)
      clear.addEventListener('change', updateSecurity)
      const name = input('name', { value: draft.name || '', maxlength: 128, placeholder: t('例如，公司内网 AI') })
      const model = input('model', { required: true, value: draft.model || '', autocomplete: 'off', maxlength: 256, placeholder: t('手动填写或从列表选择') })
      const list = e('div', { class: 'ai-model-list', hidden: true })
      const discover = button([icon('refresh'), t('获取模型列表')], () => {
        if (!endpoint.reportValidity() || !proxy.reportValidity() ||
          !password.reportValidity() || !secret.reportValidity()) return
        return submit('models', ids => {
          const picker = select('availableModels', [['', t('选择模型')], ...ids.map(id => [id, id])], { 'aria-label': t('可用模型') })
          picker.addEventListener('change', () => {
            if (picker.value && model.value !== picker.value) {
              model.value = picker.value
              model.dispatchEvent(new Event('input', { bubbles: true }))
            }
          })
          list.replaceChildren(field(t('可用模型'), picker))
          list.hidden = false
          picker.focus()
        })
      })
      fields.oninput = event => {
        if (!(event.target instanceof HTMLInputElement)) return
        const connectionChanged = ['secret', 'endpoint', 'proxy', 'clearSecret', 'clearProxyAuth', 'privateIP'].includes(event.target.name)
        if (connectionChanged || event.target === model) {
          if (trusted.checked && savedTrust(draft) && !['secret', 'clearSecret'].includes(event.target.name)) {
            trustReset.hidden = false
            trusted.checked = false
            trusted.dispatchEvent(new Event('change'))
          }
        }
        if (connectionChanged) {
          list.hidden = true
          list.replaceChildren()
        }
        approval?.refresh()
        if (connectionChanged || event.target === model) showTokenLimit(approval?.matchesSaved() && draft.supportsTokens)
      }
      fields.append(field(t('服务地址'), endpoint), warning,
        e('div', { class: 'ai-model-row' }, field(t('模型名称'), model), discover), list,
        e('div', { class: 'ai-grid' }, field(t('API 密钥'), secret), field(t('服务名称（选填）'), name)),
        clearLabel, secretHint, network.options)
      if (vector) {
        approval = embeddingApproval(fields, trusted, matchesSaved(), consequence)
        consent.append(approval.section)
      }
      const totals = e('div', { class: 'ai-workspace-limits' },
        field(t('工作区每日调用总上限（次）'), limitInput('dailyCalls', draft.dailyCalls, 1000000)))
      const tokenField = field(t('工作区每日 token 总上限'), limitInput('dailyTokens', draft.dailyTokens))
      const hint = note('')
      showTokenLimit = supported => {
        for (const node of quota.querySelectorAll('.embedding-token')) {
          node.hidden = !supported
          node.querySelector('input').disabled = !supported
        }
        if (supported) totals.append(tokenField)
        else tokenField.remove()
        hint.textContent = t('所有空间共用工作区额度。留空或填 0 表示不限。') + ' ' + (supported
          ? t('用尽后暂停调用。')
          : t('测试或保存后，模型返回用量时可设置 token 总上限。'))
      }
      quota.append(heading('settings', t('每日额度')), totals)
      if (vector) quota.append(...embeddingFields(draft))
      quota.append(hint)
      showTokenLimit(draft.tested && draft.supportsTokens)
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
      if (!check && consent.querySelector('[name=approve]') && !body.approve) {
        error.textContent = t('请确认服务的数据处理范围。')
        const approve = consent.querySelector('[name=approve]')
        approve.setAttribute('aria-invalid', 'true')
        approve.focus()
        approve.addEventListener('change', () => approve.removeAttribute('aria-invalid'), { once: true })
        return
      }
      if (body.mode === 'service') {
        body.trusted = Boolean(body.trusted)
        if (body.privateIP) body.privateIP = body.privateIP.trim()
      }
      if (vector && body.mode !== 'off') embeddingBody(body)
      else delete body.approve
      for (const key of ['clearSecret', 'clearProxyAuth']) if (body[key]) body[key] = true
      for (const key of ['timeoutSeconds', 'dailyCalls', 'dailyTokens']) if (key in body) body[key] = Number(body[key])
      for (const key of ['name', 'model', 'endpoint', 'proxy']) if (key in body) body[key] = body[key].trim()
      busy = true
      settings.inert = true
      for (const tile of tiles) tile.disabled = true
      resetMessage()
      saved.textContent = displayModels ? t('正在获取模型列表…') : check ? t('正在测试连接…') : t('正在保存…')
      try {
        const result = await api(displayModels ? path + '/models' : check ? path + '/test' : path, { method: check ? 'POST' : 'PUT', body })
        if (displayModels) {
          saved.textContent = ''
          displayModels(result.models)
        } else if (check) {
          if (vector) {
            result.supportsTokens = result.reports
            if (result.dimensions !== data.dimensions) approval.requireConfirmation()
          }
          showTokenLimit?.(result.supportsTokens)
          const text = vector ? t`向量服务连接成功，向量维度为 ${result.dimensions}。` : result.synthesis ? t('连接成功，支持综合回答。') : t('连接成功，模型返回了原文摘录。')
          saved.textContent = text + ' ' + (result.supportsTokens ? t('支持 token 统计。') : t('未返回 token 用量，只能限制调用次数。'))
          if (result.active) {
            data.tested = true
            data.supportsTokens = result.supportsTokens
            refreshUsage()
          }
        } else {
          if (vector) limits?.remove()
          render(result, vector ? t('向量设置已保存') : t('AI 设置已保存'))
        }
      } catch (failure) {
        saved.textContent = ''
        if (failure.status === 428) approval?.requireConfirmation()
        error.replaceChildren(failure.message, failure.status === 409 ? button(t('刷新'), retry) : '')
      } finally {
        for (const tile of tiles) tile.disabled = false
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
