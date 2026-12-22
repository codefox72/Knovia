import { api, appPath, button, element as e, field, form, input, notice, watchStatus } from './dom.js'
import { t, locale } from './i18n.js'
import './api-access.css'

const writes = {
  create: t('新建纯文本页面'), update: t('更新纯文本页面'),
  draft: t('编辑和提交审阅草稿'), upload: t('上传附件'),
}
const actions = { read: t('读取与搜索页面'), download: t('搜索与下载附件'), export: t('导出 Markdown'), ...writes }
const stamp = value => new Date(value * 1000).toLocaleString(locale)
function localTime(days) {
  const date = new Date(Date.now() + days * 86400000)
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}

function option(label, name, attrs = {}) {
  return e('label', {}, input(name, { type: 'checkbox', ...attrs }), e('span', {}, label))
}

function confirm(control, message, submit, action) {
  const row = control.parentElement
  const yes = button(submit, () => row.isConnected && action(), { class: 'danger' })
  const cancel = button(t('取消'), () => { row.replaceChildren(...original); control.focus() })
  const original = [...row.children]
  row.replaceChildren(e('p', {}, message), cancel, yes)
  cancel.focus()
}

function newCredential(spaces, create) {
  const list = e('div', { class: 'api-spaces' })
  const choices = e('fieldset', {}, e('legend', {}, t('空间（选择 1–30 个）')), list)
  const error = e('p', { role: 'alert' })
  const editor = form((values, data) => {
    const ids = data.getAll('space').map(Number)
    if (!ids.length || ids.length > 30) {
      error.textContent = t('请选择 1–30 个空间')
      return
    }
    return create({
      purpose: values.purpose.trim(), spaces: ids,
      actions: Object.keys(actions).filter(key => key === 'read' || data.has(key)),
      expiresAt: Math.floor(new Date(values.expires).getTime() / 1000),
    })
  }, [
    field(t('用途'), input('purpose', { required: true, maxlength: 100, autocomplete: 'off' })),
    choices,
    e('fieldset', {}, e('legend', {}, t('操作')), option(actions.read, 'read', { checked: true, disabled: true }),
      option(actions.download, 'download'), option(actions.export, 'export')),
    e('fieldset', {}, e('legend', {}, t('写入操作（按需选择）')),
      ...Object.entries(writes).map(([key, label]) => option(label, key))),
    field(t('到期时间（本地时间）'), input('expires', { type: 'datetime-local', required: true, min: localTime(0), max: localTime(365), value: localTime(30) })),
    error,
  ], t('创建凭证'))
  let previous
  editor.setSpaces = items => {
    const next = JSON.stringify(items)
    if (previous === next) return
    previous = next
    const selected = new FormData(editor).getAll('space')
    list.replaceChildren(...items.map(space => option(space.name, 'space', { value: space.id, checked: selected.includes(String(space.id)) })))
  }
  editor.setSpaces(spaces)
  return editor
}

function credentialCard(item, names, change) {
  const expired = item.expiresAt * 1000 <= Date.now()
  const rotate = button(t('轮换'), () => confirm(rotate,
    t('旧凭证将立即失效。新凭证保留原有范围和到期时间。'), t('确认轮换'), () => change('rotate')))
  const revoke = button(t('撤销'), () => confirm(revoke,
    t('使用此凭证的程序将立即失去访问权限。'), t('确认撤销'), () => change('revoke')))
  return e('article', { class: 'settings-card' },
    e('h2', {}, item.purpose), e('code', {}, '#' + item.id + ' · ' + item.prefix + '…'),
    e('p', {}, item.spaces.map(id => names.get(id) || t('不可访问的空间')).join(' · ')),
    e('p', {}, item.actions.map(key => actions[key]).join(' · ')),
    e('p', {}, expired ? t('已到期') + ' · ' : '', t`到期时间 ${stamp(item.expiresAt)}`),
    e('p', {}, item.lastUsed ? t`最后使用 ${stamp(item.lastUsed)}` : t('从未使用')),
    e('div', { class: 'api-options' }, expired ? null : rotate, revoke))
}

// Keep the secret only in this mounted, non-restorable control. A hidden
// tab, history traversal or session change must never reopen the reveal.
function reveal(node, value) {
  const secret = e('textarea', { rows: 3, readonly: true, autocomplete: 'off', spellcheck: 'false' })
  secret.value = value
  const copy = button(t('复制凭证'), async () => {
    try {
      await navigator.clipboard.writeText(secret.value)
      notice(t('已复制'))
    } catch {
      secret.select()
      notice(t('请手动复制选中的凭证。'))
    }
  })
  const close = button(t('已保存'), () => { secret.value = ''; node.replaceChildren() }, { class: 'primary' })
  node.replaceChildren(e('section', { class: 'settings-card' },
    e('h2', {}, t('完整凭证只显示一次')), e('p', {}, t('请妥善保存。离开此页或切换标签页后，只能通过轮换生成新凭证。')),
    field(t('完整凭证'), secret), e('div', { class: 'api-options' }, copy, close)))
  secret.focus()
  secret.select()
}

const mounted = () => document.querySelector('.settings-view > .api-access')
watchStatus(async () => mounted()?.refresh?.(), 30000)
window.addEventListener('pagehide', () => mounted()?.hideValue?.())
document.addEventListener('visibilitychange', () => { if (document.hidden) mounted()?.hideValue?.() })

export async function showAPIAccess(host, admin) {
  const endpoint = admin ? '/api/admin/integrations' : '/api/account/tokens'
  const title = admin ? t('开放 API') : t('API 凭证')
  const secret = e('div')
  const section = e('div')
  const error = e('p', { role: 'alert' })
  const panel = e('section', { class: 'settings-panel api-access', 'aria-label': title },
    e('h1', {}, title), secret, error,
    e('p', {}, t('凭证默认只读，权限受所选空间和你当前的权限限制。每个凭证每分钟最多请求 60 次。'), ' ',
      e('a', { href: appPath('/assets/openapi.json'), download: 'openapi.json' }, t('下载 OpenAPI 定义'))),
    section)
  host.replaceChildren(panel)
  let version = 0
  let saving = false
  let previous
  let visible
  let editor
  const cards = e('div')
  panel.hideValue = () => {
    visible = null
    const field = secret.querySelector('textarea')
    if (field) field.value = ''
    secret.replaceChildren()
  }
  function render(data, created) {
    if (admin) {
      const toggle = button(data.enabled ? t('停用开放 API') : t('启用开放 API'), () => {
        const update = () => submit(endpoint, { enabled: !data.enabled, revision: data.revision })
        return data.enabled ? confirm(toggle, t('停用会立即撤销所有成员的 API 凭证。再次启用后，成员须重新创建凭证。'), t('确认停用'), update) : update()
      }, { class: data.enabled ? '' : 'primary' })
      section.replaceChildren(e('section', { class: 'settings-card' },
        e('h2', {}, data.enabled ? t('已启用') : t('未启用')),
        e('p', {}, t('启用后，成员可在「个人 → API 凭证」创建个人凭证。请通过 HTTPS 传输凭证。')),
        e('div', { class: 'api-options' }, toggle)))
      return
    }
    if (!data.enabled) {
      editor = null
      section.replaceChildren(e('p', { role: 'status' }, t('工作区未启用开放 API')))
      return
    }
    const names = new Map(data.spaces.map(space => [space.id, space.name]))
    cards.replaceChildren(...data.tokens.map(item => credentialCard(item, names, action =>
      submit(endpoint + '/' + item.id, { action, revision: item.revision }))))
    // Keep the editor mounted across background activity and other clients'
    // rotations. Remove unavailable spaces without clearing unaffected inputs.
    if (editor?.isConnected && !created && data.spaces.length) {
      editor.setSpaces(data.spaces)
      return
    }
    editor = data.spaces.length ? newCredential(data.spaces, body => submit(endpoint, body)) : null
    section.replaceChildren(cards, e('section', { class: 'settings-card' },
      e('h2', {}, t('新凭证')), e('p', {}, t('每个账号最多可有 10 个有效 API 凭证。默认有效期为 30 天，最长 365 天。')),
      editor || e('p', {}, t('加入空间后即可创建凭证。'))))
  }
  async function update(url, body) {
    const request = ++version
    const active = () => panel.isConnected && request === version
    try {
      const issued = body && await api(url, { method: admin ? 'PUT' : 'POST', body })
      if (!active()) return
      // Confirm the same pinned workspace still owns this revision, even
      // when the issuing response arrived after a later revoke or logout.
      const data = await api(endpoint)
      if (!active()) return
      error.textContent = ''
      const current = value => value && data.enabled && data.tokens?.some(item =>
        item.id === value.id && item.revision === value.revision && item.expiresAt * 1000 > Date.now())
      if (!current(visible)) panel.hideValue()
      const fingerprint = JSON.stringify(data)
      if (previous !== fingerprint || body) render(data, body && url === endpoint)
      previous = fingerprint
      if (issued?.token && current(issued) && !document.hidden) {
        visible = { id: issued.id, revision: issued.revision }
        reveal(secret, issued.token)
      }
    } catch (failure) {
      if (!active()) return
      panel.hideValue()
      if ([401, 403, 404].includes(failure.status)) return location.reload()
      previous = null
      if (!body || failure.status === 409) section.replaceChildren(button(t('刷新'), () => update()))
      error.textContent = failure.message
    }
  }
  async function submit(url, body) {
    if (saving || !panel.isConnected) return
    saving = true
    panel.hideValue()
    section.inert = true
    try { await update(url, body) } finally { saving = false; section.inert = false }
  }
  panel.refresh = () => { if (!saving) return update() }
  await update()
}
