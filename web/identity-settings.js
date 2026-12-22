import { api, button, dialog, element as e, field, form, input, notice, sessionScope, watchStatus, workspaceScope } from './dom.js'
import { settingsLink } from './settings.js'
import { t } from './i18n.js'
import { configurationActions, editConnection } from './connection-editor.js'
import './identity-settings.css'

const accountURL = '/api/account/identities'
const adminURL = '/api/admin/providers'

watchStatus(async () => {
  const panel = document.querySelector('.identity-settings')
  if (!panel) return
  try {
    const session = await api('/api/session')
    if (panel.isConnected && (sessionScope(session) !== workspaceScope || (panel.hasAttribute('data-admin') && !session.user.admin))) location.reload()
  } catch { /* Recheck on focus. The server verifies every action. */ }
})

export async function showIdentitySettings(host, user, admin, changePassword) {
  const title = admin ? t('身份与登录') : t('登录方式')
  const path = admin ? adminURL : accountURL
  const error = e('p', { class: 'account-form-error', role: 'alert' })
  const entries = e('div')
  const panel = e('section', { class: 'settings-panel identity-settings', 'aria-label': title, 'data-admin': admin },
    e('div', { class: 'workspace-settings-heading' }, e('h1', {}, title),
      admin ? button(t('新增提供方'), () => editConnection('identity', load), { class: 'primary' }) : null), error,
    admin
      ? e('p', {}, t('添加 GitHub 或 OpenID Connect，复制回调地址并在提供方登记。通过测试后即可启用。'))
      : e('section', { class: 'settings-card' }, e('h2', {}, t('邮箱和密码')), e('strong', {}, user.email),
        e('p', {}, t('第三方登录不可用时，仍可使用本地账号登录。')),
        settingsLink('change-password', t('修改密码'), changePassword)),
    entries)
  host.append(panel)

  async function load() {
    try {
      const list = await api(path)
      if (!panel.isConnected) return
      error.textContent = ''
      entries.replaceChildren(...list.map(admin ? provider : method))
      if (!list.length) entries.append(e('p', {}, admin ? t('尚未添加身份提供方。') : t('暂无可用的第三方登录方式。')))
    } catch (failure) {
      if ([401, 403, 404].includes(failure.status)) return location.reload()
      error.textContent = failure.message
    }
  }

  async function change(item, body) {
    try {
      const result = await api(path + '/' + encodeURIComponent(item.key), { method: 'POST', body })
      if (result?.url) return location.assign(result.url)
    } catch (failure) {
      if ([401, 403].includes(failure.status)) return location.reload()
      if (failure.status !== 409) throw failure
      notice(failure.message)
    }
    // Never retain a consumed or expired confirmation while reloading.
    entries.replaceChildren()
    await load()
  }

  function verify(item, action, label, detail) {
    const password = input('password', { type: 'password', required: true, autocomplete: 'current-password', autofocus: true })
    const alert = e('p', { class: 'account-form-error', role: 'alert' })
    const modal = dialog(label, form(async values => {
      const body = { action, password: values.password }
      if (action === 'unlink') body.binding = item.binding
      if (action === 'disable') Object.assign(body, { members: item.members, sessions: item.sessions })
      password.value = ''
      try {
        await change(item, body)
        modal.close()
      } catch (failure) {
        alert.textContent = failure.message
        password.focus()
      }
    }, [e('strong', {}, item.name), e('div', {}, detail), field(t('当前密码'), password), alert], label))
    modal.classList.add('identity-dialog')
  }

  function provider(item) {
    const status = [item.enabled ? t('已启用') : t('未启用')]
    if (!item.ready) status.push(t('未设置密钥'))
    else if (!item.enabled && item.tested) status.push(t('测试通过'))
    const callback = e('code', { dir: 'ltr' }, item.callback)
    const copy = button(t('复制回调地址'), async () => {
      try {
        await navigator.clipboard.writeText(item.callback)
        notice(t('已复制'))
      } catch {
        const range = document.createRange()
        range.selectNodeContents(callback)
        getSelection().removeAllRanges()
        getSelection().addRange(range)
        notice(t('请手动复制选中的地址'))
      }
    })
    const test = button(t('测试连接'), () => verify(item, 'test', t('测试连接'), t('前往提供方验证连接。测试不会创建账号或绑定身份。')), { disabled: !item.ready })
    const enable = button(t('启用登录'), () => verify(item, 'enable', t('启用登录'), t('成员可在登录方式中绑定自己的账号。')), { class: 'primary', disabled: !item.ready || !item.tested })
    const impact = [t`${item.members} 位成员`, ' · ', t`${item.sessions} 个会话`]
    const disable = button(t('停用登录'), () => verify(item, 'disable', t('确认停用'), [
      e('p', {}, impact), t('将撤销此提供方的所有会话，保留绑定和本地登录。'),
    ]), { class: 'danger' })
    return e('section', { class: 'settings-card', 'aria-label': item.name },
      e('h2', {}, item.name), e('p', {}, item.type === 'github' ? 'OAuth 2.0' : 'OIDC', ' · ', status.join(' · ')),
      e('dl', {}, e('dt', {}, t('实例标识')), e('dd', {}, item.key),
        e('dt', {}, t('客户端 ID')), e('dd', {}, item.clientId),
        item.issuer ? [e('dt', {}, t('发行者')), e('dd', {}, item.issuer)] : null,
        e('dt', {}, t('回调地址')), e('dd', {}, callback, copy),
        item.enabled ? [e('dt', {}, t('停用影响')), e('dd', {}, impact)] : null),
      e('div', { class: 'identity-actions' }, test, item.enabled ? disable : enable, configurationActions('identity', item, load)))
  }

  function method(item) {
    const pending = item.pending
    const account = item.subject ? e('p', {}, t('外部账号标识'), ' ', e('bdi', {}, item.subject)) : null
    const finish = action => change(item, { action, pending })
    const actions = pending
      ? [button(t('确认绑定'), () => finish('confirm'), { class: 'primary' }), button(t('取消'), () => finish('cancel'))]
      : item.binding
        ? button(t('解除绑定'), () => verify(item, 'unlink', t('确认解绑'), t('将撤销此账号通过该提供方登录的所有会话。')))
        : button(t('绑定账号'), () => verify(item, 'link', t('绑定账号'), t('验证本地密码后，前往提供方授权，再返回这里核对两个账号。')))
    return e('section', { class: 'settings-card', 'aria-label': item.name },
      e('h2', {}, item.name), item.enabled ? null : e('p', {}, t('已停用')),
      pending ? e('p', {}, t`请核对外部账号，再确认绑定到 ${user.email}。`) : null,
      account, e('div', { class: 'identity-actions' }, actions))
  }

  await load()
}
