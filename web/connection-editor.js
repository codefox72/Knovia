import { api, basePath, button, dialog, element as e, field, form, input, notice } from './dom.js'
import { select } from './select.js'
import { t } from './i18n.js'
import './connections.css'

const chatPlatforms = { mattermost: 'Mattermost', slack: 'Slack', rocketchat: 'Rocket.Chat' }
export const webhookPlatforms = { generic: t('通用 HTTPS'), feishu: t('飞书'), ...chatPlatforms }
const providers = { github: 'GitHub OAuth 2.0', oidc: 'OpenID Connect' }
const uses = { group: t('群推送'), direct: t('个人私信') }

export function configurationActions(kind, item, refresh, sources) {
  if (!item.configVersion) return e('span', { class: 'connection-source' }, t('由服务器管理'))
  const blocked = kind === 'identity' && item.enabled
  return [
    button(t('编辑配置'), () => editConnection(kind, refresh, item, { sources }), { disabled: blocked }),
    button(kind === 'identity' ? t('删除提供方') : t('删除连接'), () => editConnection(kind, refresh, item, { remove: true }), { class: 'danger', disabled: blocked }),
    blocked ? e('span', { class: 'connection-source' }, t('停用登录后可修改配置。')) : null,
  ]
}

export function editConnection(kind, refresh, item, { remove = false, sources } = {}) {
  const identity = kind === 'identity'
  const title = remove ? (identity ? t('删除提供方') : t('删除连接')) : item ? t('编辑配置') : identity ? t('新增提供方') : t('新增 Webhook')
  const error = e('p', { class: 'account-form-error', role: 'alert' })
  const fields = e('div', { class: 'connection-fields' })
  const password = input('password', { type: 'password', required: true, autocomplete: 'current-password' })
  const platforms = identity ? providers : kind === 'direct' ? chatPlatforms : webhookPlatforms
  const platform = select('platform', Object.entries(platforms), { 'aria-label': t('平台') })
  const purpose = select('kind', Object.entries(uses), { 'aria-label': t('用途') })
  const platformRow = e('div', { class: 'connection-row' }, field(t('平台'), platform))
  const purposeField = field(t('用途'), purpose)
  if (kind === 'direct') {
    platform.value = 'mattermost'
    purpose.value = 'direct'
  }
  const control = (key, label, attrs = {}) => field(label, input(key, { required: true, autocomplete: 'off', value: item?.[key] || '', ...attrs }))
  const sensitive = { type: 'password', autocomplete: 'new-password', required: !item, maxlength: 4096 }
  const name = control('name', t('连接名称'), { maxlength: 128, autofocus: true })
  const format = t('以小写字母开头，可含小写字母、数字、下划线和短横线。')
  const key = control('key', t('实例标识'), { maxlength: 64, readonly: !!item, required: identity, placeholder: identity ? 'example-team' : t('留空自动生成'), pattern: '[a-z][a-z0-9_\\-]{0,63}', title: format, dir: 'ltr' })
  const application = e('div', { class: 'connection-application' },
    e('div', { class: 'connection-row' }, name, key), item ? null : e('p', { class: 'connection-format' }, format), fields)
  const endpoints = e('div', { class: 'connection-fields' })
  const sections = e('div', { class: 'connection-sections' },
    button(t('应用信息'), () => showEndpoints(false)), button(t('服务端点'), () => showEndpoints(true)))
  function showEndpoints(show) {
    application.hidden = show
    endpoints.hidden = !show
    sections.firstElementChild.setAttribute('aria-pressed', String(!show))
    sections.lastElementChild.setAttribute('aria-pressed', String(show))
  }
  function update() {
    const type = item?.platform || item?.type || platform.value
    endpoints.replaceChildren()
    sections.hidden = type !== 'oidc'
    showEndpoints(false)
    const options = []
    if (identity) {
      options.push(control('site', t('站点地址'), { type: 'url', value: item?.site || 'https://' + location.host + basePath }),
        control('clientId', t('客户端 ID'), { maxlength: 512 }), control('secret', t('客户端密钥'), sensitive))
      if (type === 'oidc') {
        for (const [key, label] of [['issuer', t('发行者')], ['authorizationUrl', t('授权地址')], ['tokenUrl', t('令牌地址')], ['jwksUrl', t('公钥地址（JWKS）')]]) {
          endpoints.append(control(key, label, { type: 'url', maxlength: 2048, placeholder: 'https://', readonly: !!item && (key === 'issuer' || item.members > 0) }))
        }
      }
      options.push(e('p', {}, t('站点地址需包含部署路径。保存后复制回调地址，在提供方登记后再测试。')))
    } else {
      const chat = Object.hasOwn(chatPlatforms, type)
      const direct = chat && (item ? kind : purpose.value) === 'direct'
      if (chat && !item) platformRow.append(purposeField)
      else purposeField.remove()
      const example = { generic: 'https://example.org/events', mattermost: 'https://chat.example.org/hooks/…', feishu: 'https://open.feishu.cn/open-apis/bot/v2/hook/…',
        slack: 'https://hooks.slack.com/services/…', rocketchat: 'https://chat.example.org/hooks/…/…' }
      const address = control('url', t('Webhook 地址'), { ...sensitive, maxlength: 2048, placeholder: item ? '' : example[type] })
      const reusable = sources ? [...sources.values()].filter(row => row.platform === type && row.kind === (direct ? 'group' : 'direct')) : []
      if (type === 'slack' && direct) {
        options.push(control('secret', 'Slack Bot Token', { ...sensitive, placeholder: 'xoxb-…' }))
      } else if (reusable.length) {
        const source = select('reuseVersion', [['', item ? t('保留或手动更换地址') : t('手动填写地址')],
          ...reusable.map(row => [row.version, t('复用') + ' · ' + row.label])], { 'aria-label': t('地址来源') })
        const slot = e('div', { class: 'connection-address' }, address)
        source.addEventListener('change', () => {
          address.querySelector('input').value = ''
          slot.replaceChildren(source.value ? e('p', {}, t('只复制地址，测试和授权互相独立。以后修改一条连接不会同步修改另一条。')) : address)
        })
        options.push(field(t('地址来源'), source), slot)
      } else options.push(address)
      if (type === 'generic') options.push(control('secret', t('签名密钥'), { ...sensitive, placeholder: t('至少 32 字节') }))
      if (type === 'feishu') options.push(control('secret', t('签名密钥（可选）'), { ...sensitive, required: false }))
      if (!direct && (type === 'mattermost' || type === 'rocketchat')) {
        options.push(control('defaultChannel', t('默认推送频道（选填）'), { required: false, maxlength: 129, placeholder: 'town-square' }))
      }
      let help = t('测试只发送虚构事件。通过后再授权空间和事件。')
      if (type === 'slack') help = direct
        ? t('使用具有 chat:write 权限的机器人令牌。测试时请提供本人 Slack 成员 ID。')
        : t('请粘贴 Slack 为目标频道生成的 Incoming Webhook 地址。')
      if (type === 'mattermost' || type === 'rocketchat') help = !direct
        ? t('填写频道名，可带 #。空间可单独指定，两处都留空时使用 Webhook 自带频道。')
        : type === 'rocketchat' ? t('请先在 Rocket.Chat 中允许覆盖目标频道，否则私信可能发到默认频道。')
          : t('请确认此 Webhook 允许发送私信。测试时将向本人发送验证码。')
      if (item && !direct && (type === 'mattermost' || type === 'rocketchat')) {
        help += ' ' + t('更改默认频道会取消沿用该频道的待发和失败任务。')
      }
      options.push(e('p', {}, help))
    }
    if (item) options.push(e('p', {}, identity
      ? t('密钥留空保留原值。修改配置后需要重新测试。')
      : t('地址和密钥留空保留原值。更换凭据将清除授权、订阅、绑定和待发任务。')))
    fields.replaceChildren(...options)
  }
  platform.addEventListener('change', () => { if (!Object.hasOwn(chatPlatforms, platform.value)) purpose.value = 'group'; update() })
  purpose.addEventListener('change', update)
  const content = remove ? [e('strong', {}, item.name), e('p', {}, identity
    ? t('将移除登录配置，保留账号绑定和本地登录。此实例标识不能重复使用。')
    : t('将删除连接及其授权、订阅、绑定和待发任务。此操作无法撤销。'))] : [
    item ? e('strong', {}, platforms[item.type || item.platform], identity ? '' : ' · ' + uses[kind]) : platformRow,
    sections, application, endpoints,
  ]
  if (!remove) update()
  const editor = form(async values => {
    password.value = ''
    error.textContent = ''
    const body = { ...values, action: remove ? 'delete' : item ? 'update' : 'create', kind: values.kind || (item || identity ? kind : 'group') }
    if (!identity && !item && !body.key) {
      const bytes = crypto.getRandomValues(new Uint8Array(8))
      body.key = 'hook-' + Array.from(bytes, n => n.toString(16).padStart(2, '0')).join('')
    }
    if (item) Object.assign(body, { key: item.key, platform: item.type || item.platform, configVersion: item.configVersion })
    try {
      await api('/api/admin/connections', { method: 'PUT', body })
    } catch (failure) {
      if ([401, 403].includes(failure.status)) return location.reload()
      error.textContent = failure.message
      password.focus()
      error.scrollIntoView({ block: 'nearest' })
      return
    }
    modal.close()
    await refresh(body.kind, body.key)
    notice(remove ? t('已删除') : t('设置已保存'))
  }, [...content, e('div', { class: 'connection-row' }, field(t('当前密码'), password),
    remove ? null : e('p', {}, t('凭据仅保存到服务器，保存后无法查看原值。')))], remove ? t('确认删除') : t('保存配置'))
  const submit = editor.querySelector('button[type=submit]')
  editor.addEventListener('invalid', event => {
    if (!sections.hidden && event.target === editor.querySelector(':invalid')) {
      if (endpoints.contains(event.target)) showEndpoints(true)
      if (application.contains(event.target)) showEndpoints(false)
    }
  }, true)
  submit.remove()
  editor.append(e('div', { class: 'connection-body' }, [...editor.children]), e('footer', { class: 'connection-footer' }, error, submit))
  const modal = dialog(title, editor)
  modal.classList.add('connection-dialog')
  if (!remove) modal.classList.add('connection-editor')
}
