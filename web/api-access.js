import { api, appPath, button, element as e, field, form, input, notice, watchStatus } from './dom.js'
import { t, locale } from './i18n.js'
import { settingsLink, settingsPanel } from './settings.js'
import { icon } from './icons.js'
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

const isExpired = item => item.expiresAt * 1000 <= Date.now()

function newCredential(spaces, create, cancel) {
  const list = e('div', { class: 'api-choices' })
  const count = e('span', { class: 'api-count', role: 'status' })
  const search = input('filter', { type: 'search', placeholder: t('搜索空间'), 'aria-label': t('搜索空间') })
  const empty = e('small', { hidden: true }, t('没有匹配的空间'))
  const error = e('p', { role: 'alert' })
  const choices = e('fieldset', {}, e('legend', {}, t('空间（选择 1–30 个）'), count), search, list, empty)
  const permissions = (title, ...items) => e('fieldset', {}, e('legend', {}, title), e('div', { class: 'api-choices' }, items))
  const controls = e('div', { class: 'api-options' }, button(t('取消'), cancel))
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
    e('div', { class: 'api-fields' },
      field(t('用途'), input('purpose', { required: true, maxlength: 100, autocomplete: 'off', placeholder: t('例如，值班机器人') })),
      field(t('到期时间（本地时间）'), input('expires', { type: 'datetime-local', required: true, min: localTime(0), max: localTime(365), value: localTime(30) }))),
    e('p', { class: 'api-hint' }, t('默认有效期为 30 天，最长 365 天。到期后需新建凭证并更新调用程序。')),
    choices,
    permissions(t('读取权限'), option(actions.read, 'read', { checked: true, disabled: true }),
      option(actions.download, 'download'), option(actions.export, 'export')),
    permissions(t('写入操作（按需选择）'), ...Object.entries(writes).map(([key, label]) => option(label, key))),
    error, controls,
  ], t('创建凭证'))
  editor.classList.add('api-editor')
  controls.append(editor.querySelector('[type=submit]'))
  function filter() {
    const query = search.value.trim().toLowerCase()
    for (const label of list.children) label.hidden = !label.textContent.toLowerCase().includes(query)
    empty.hidden = !!list.querySelector('label:not([hidden])')
  }
  function refreshCount() {
    count.textContent = list.querySelectorAll(':checked').length + ' / 30'
    error.textContent = ''
  }
  search.addEventListener('input', filter)
  search.addEventListener('keydown', event => { if (event.key === 'Enter') event.preventDefault() })
  list.addEventListener('change', refreshCount)
  let previous
  editor.setSpaces = items => {
    const next = JSON.stringify(items)
    if (previous === next) return
    previous = next
    const selected = new FormData(editor).getAll('space')
    list.replaceChildren(...items.map(space => option(space.name, 'space', { value: space.id, checked: selected.includes(String(space.id)) })))
    search.hidden = items.length <= 8
    if (search.hidden) search.value = ''
    filter()
    refreshCount()
  }
  editor.setSpaces(spaces)
  return editor
}

function credentialCard(item, names, change) {
  const expired = isExpired(item)
  const rotate = button(t('轮换'), () => confirm(rotate,
    t('轮换不会延长有效期。旧密钥会立即失效，空间和权限保持不变。') + ' ' + t`到期时间 ${stamp(item.expiresAt)}`,
    t('确认轮换'), () => change('rotate')))
  const revoke = button(t('撤销'), () => confirm(revoke,
    t('使用此凭证的程序将立即失去访问权限。'), t('确认撤销'), () => change('revoke')), { class: 'api-revoke' })
  return e('article', { class: 'api-credential' },
    e('div', { class: 'api-identity' }, e('span', { class: 'api-symbol' }, icon('key')),
      e('div', {}, e('h2', {}, item.purpose), e('code', {}, '#' + item.id + ' · ' + item.prefix + '…'))),
    e('div', { class: 'api-activity' },
      e('span', {}, t`到期时间 ${stamp(item.expiresAt)}`),
      e('span', {}, item.lastUsed ? t`最后使用 ${stamp(item.lastUsed)}` : t('从未使用'))),
    e('div', { class: 'api-options' }, expired ? null : rotate, revoke),
    e('dl', { class: 'api-scope' },
      e('dt', {}, t('空间')), e('dd', {}, item.spaces.map(id => names.get(id) || t('不可访问的空间')).join(' · ')),
      e('dt', {}, t('权限')), e('dd', {}, item.actions.map(key => actions[key]).join(' · '))),
    expired ? e('strong', { class: 'api-expired' }, t('已到期，无法轮换。请新建凭证并更新调用程序。')) : null)
}

// Keep the full value in the result view only. Neither the settings history
// entry nor a browser-restorable form control may contain the credential.
function reveal(host, item, value, replace) {
  const secret = e('code', { class: 'api-value', 'aria-label': t('完整凭证'), dir: 'ltr', translate: 'no', tabindex: 0 }, value)
  const copy = button([icon('copy'), t('复制凭证')], async () => {
    if (!secret.isConnected || !secret.textContent) return
    try {
      await navigator.clipboard.writeText(secret.textContent)
      copy.replaceChildren(icon('tick'), t('已复制'))
      notice(t('已复制'))
    } catch {
      if (!secret.isConnected) return
      const selection = window.getSelection()
      const range = document.createRange()
      range.selectNodeContents(secret)
      selection.removeAllRanges()
      selection.addRange(range)
      notice(t('请手动复制选中的凭证。'))
    }
  }, { class: 'primary has-icon' })
  const card = e('div', { class: 'api-result' },
    e('div', { class: 'api-identity' }, e('span', { class: 'api-symbol' }, icon('tick')),
      e('div', {}, e('h2', {}, item.purpose), e('p', {}, t`到期时间 ${stamp(item.expiresAt)}`))),
    e('div', { class: 'api-reveal' },
      e('div', {}, e('strong', {}, icon('key'), t('完整凭证只显示一次')), copy), secret),
    e('p', {}, t('请妥善保存。离开此页或切换标签页后，只能通过轮换生成新凭证。')),
    button(t('已保存，返回列表'), () => result.close(), { class: 'api-done' }))
  const result = settingsPanel(host, replace ? t('凭证已创建') : t('凭证已轮换'), card,
    { key: 'credential-issued', replace, backLabel: t('返回凭证列表') })
  result.addEventListener('close', () => { secret.textContent = '' }, { once: true })
  return {
    id: item.id, revision: item.revision, result,
    hide() {
      secret.textContent = ''
      card.replaceChildren(e('p', { role: 'status' }, t('完整凭证已隐藏。如需新密钥，请返回列表轮换凭证。')))
    },
  }
}

const mounted = () => document.querySelector('.settings-view > .api-access')
watchStatus(async () => mounted()?.refresh?.(), 30000)
window.addEventListener('pagehide', () => mounted()?.hideValue?.())
document.addEventListener('visibilitychange', () => { if (document.hidden) mounted()?.hideValue?.() })

export async function showAPIAccess(host, admin) {
  const endpoint = admin ? '/api/admin/integrations' : '/api/account/tokens'
  const title = admin ? t('开放 API') : t('API 凭证')
  const section = e('div')
  const error = e('p', { role: 'alert' })
  const help = e('div', { class: 'api-help' },
    e('p', {}, t('凭证默认只读，权限受所选空间和你当前的权限限制。每个凭证每分钟最多请求 60 次。')),
    e('a', { href: appPath('/assets/openapi.json'), download: 'openapi.json', class: 'has-icon' }, icon('download'), t('下载 OpenAPI 定义')))
  const panel = e('section', { class: 'settings-panel api-access', 'aria-label': title },
    e('h1', {}, title), error, section, help)
  host.replaceChildren(panel)
  let version = 0
  let saving = false
  let previous
  let visible
  let editor
  let spaces
  let generation = 0
  const add = settingsLink('new-credential', [icon('plus'), t('新建凭证')], () => {
    const page = settingsPanel(host, t('新建凭证'), [], { backLabel: t('返回凭证列表') })
    const form = newCredential(spaces, body => submit(endpoint, body), () => page.close())
    page.append(form)
    editor = { page, form }
    page.addEventListener('close', () => { editor = null }, { once: true })
  }, { class: 'primary has-icon' })
  panel.hideValue = () => {
    generation++
    visible?.hide()
    visible = null
  }
  function render(data) {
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
      editor?.page.close()
      section.replaceChildren(e('p', { role: 'status' }, t('工作区未启用开放 API')))
      return
    }
    spaces = data.spaces
    const names = new Map(spaces.map(space => [space.id, space.name]))
    const active = data.tokens.filter(item => !isExpired(item)).length
    const blocked = !spaces.length ? t('加入空间后即可创建凭证。') :
      active >= 10 ? t('已达 10 个有效凭证的上限。请先撤销不再使用的凭证。') : ''
    add.disabled = !!blocked
    const list = e('div', { class: 'api-list' }, data.tokens.length
      ? data.tokens.map(item => credentialCard(item, names, action =>
          submit(endpoint + '/' + item.id, { action, revision: item.revision })))
      : e('div', { class: 'api-empty' }, e('span', { class: 'api-symbol' }, icon('key')),
        e('strong', {}, t('暂无 API 凭证')), !blocked ? e('span', {}, t('为需要访问空间的每个应用单独创建凭证，方便日后轮换或撤销。')) : null))
    section.replaceChildren(e('div', { class: 'api-toolbar' },
      e('h2', {}, t('凭证列表'), e('span', { class: 'api-count' }, t`有效 ${active} / 10`)), add),
      e('p', { class: 'api-hint' }, t('轮换不会延长有效期。请在到期前新建凭证，更新调用程序后再撤销旧凭证。')), list)
    if (blocked) section.querySelector('.api-toolbar').after(e('p', { role: 'status' }, blocked))
    // Refresh membership and usage without disturbing the in-progress form.
    if (blocked) editor?.page.close()
    else editor?.form.setSpaces(spaces)
  }
  async function update(url, body) {
    const request = ++version
    const active = () => panel.isConnected && request === version
    const issuing = body && !admin && url === endpoint ? editor?.page : null
    const start = generation
    try {
      const issued = body && await api(url, { method: admin ? 'PUT' : 'POST', body })
      if (!active()) return
      // Confirm the same pinned workspace still owns this revision, even
      // when the issuing response arrived after a later revoke or logout.
      const data = await api(endpoint)
      if (!active()) return
      error.textContent = ''
      const current = value => value && data.enabled && data.tokens?.find(item =>
        item.id === value.id && item.revision === value.revision && !isExpired(item))
      if (visible && !current(visible)) panel.hideValue()
      const item = issued?.token && current(issued)
      if (item && start === generation && !document.hidden && (!issuing || issuing.isConnected)) {
        visible = reveal(host, item, issued.token, issuing)
        visible.result.addEventListener('close', () => { visible = null }, { once: true })
      } else if (issuing) {
        issuing.close()
      }
      // Expiry can change without any change in the server response.
      const fingerprint = JSON.stringify([data, data.tokens?.map(isExpired)])
      if (previous !== fingerprint || body) render(data)
      previous = fingerprint
    } catch (failure) {
      if (!active()) return
      panel.hideValue()
      if ([401, 403, 404].includes(failure.status)) return location.reload()
      previous = null
      if (editor && failure.status !== 409) {
        editor.form.querySelector('[role=alert]').textContent = failure.message
        return
      }
      if (!body || failure.status === 409) {
        editor?.page.close()
        section.replaceChildren(button(t('刷新'), () => update()))
      }
      error.textContent = failure.message
    }
  }
  async function submit(url, body) {
    if (saving || !panel.isConnected) return
    saving = true
    panel.hideValue()
    const target = editor?.form || section
    target.inert = true
    try { await update(url, body) } finally { saving = false; target.inert = false }
  }
  panel.refresh = () => { if (!saving) return update() }
  await update()
}
