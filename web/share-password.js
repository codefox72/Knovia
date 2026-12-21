import { t } from './entry-i18n.js'
import { api, element as e, field, input } from './dom.js'
import { select } from './select.js'
import './share-password.css'

const https = location.protocol === 'https:'
const secureHint = () => t('请使用 HTTPS 设置或验证访问密码。')

export function passwordPicker(current, required = false) {
  const protectedLink = !!current?.passwordProtected
  const choices = protectedLink
    ? [['keep', t('保留现有密码')], ['change', t('修改密码')], ['remove', t('移除密码')]]
    : [['keep', t('无需密码')], ['set', t('设置密码')]]
  const allowed = required ? choices.filter(([key]) => key !== 'remove' && (protectedLink || key === 'set')) : choices
  const action = select('passwordAction', allowed, { 'aria-label': t('访问密码') })
  const secret = input('sharePassword', { type: 'password', autocomplete: 'new-password', maxlength: 72,
    'aria-label': t('访问密码'), 'aria-describedby': 'share-password-hint' })
  const confirm = input('confirmPasswordRemoval', { type: 'checkbox' })
  const removal = e('label', { class: 'share-reset' }, confirm, t('我确认移除密码。任何持有链接的人都能阅读分享内容。'))
  const hint = e('p', { id: 'share-password-hint', class: 'share-help' }, t('密码长度为 10–72 字节。'), ' ', t('请单独告知访客，忘记后只能重设。'))
  const node = e('div', { class: 'share-password' },
    e('strong', {}, t('访问密码')), action, secret, hint, removal,
    required ? e('p', { class: 'share-help' }, t('此空间要求设置访问密码。')) : null,
    https ? null : e('p', { class: 'share-help' }, secureHint()))
  if (!https) action.querySelector('button').disabled = true
  function read() {
    const changing = action.value === 'change' || action.value === 'set'
    const removing = action.value === 'remove'
    secret.disabled = secret.hidden = hint.hidden = !changing || !https
    removal.hidden = confirm.disabled = !removing
    if (!changing) secret.value = ''
    if (!removing) confirm.checked = false
    const bytes = new TextEncoder().encode(secret.value).length
    const valid = changing ? https && bytes >= 10 && bytes <= 72 && !!secret.value.trim() : !removing || confirm.checked
    const options = {}
    if (current?.accessGeneration != null) options.expectedAccessGeneration = current.accessGeneration
    if (changing || removing || protectedLink) options.passwordAction = action.value
    if (changing) options.password = secret.value
    if (removing) options.confirmPasswordRemoval = true
    return { valid, changed: changing || removing, protectedLink: changing || (protectedLink && !removing), options }
  }
  return { node, read }
}

// The entry document contains only this flag. Load the document renderer
// after the server has issued the two path-scoped visitor cookies.
export function promptSharePassword(host, path, brand, open, blocked = false) {
  const token = path.split('/')[2]
  document.title = t('需要访问密码') + ' · Knovia'
  const main = e('main', { class: 'share-unlock' }, brand(), e('h1', {}, t('需要访问密码')))
  host.replaceChildren(main)
  if (!https) {
    main.append(e('p', { role: 'alert' }, secureHint()))
    return
  }
  const password = input('password', { type: 'password', autocomplete: 'off', maxlength: 72, required: true })
  const error = e('p', { role: 'alert' }, blocked ? t('请允许浏览器使用 Cookie 后重试。') : '')
  const submit = e('button', { type: 'submit', class: 'primary' }, t('验证并打开'))
  const form = e('form', { class: 'form', method: 'post' },
    field(t('访问密码'), password),
    e('p', { class: 'share-help' }, t('验证仅适用于此链接，最长有效 8 小时，链接到期后自动失效。')), error, submit)
  form.addEventListener('submit', async event => {
    event.preventDefault()
    if (submit.disabled) return
    submit.disabled = true
    error.textContent = ''
    const body = { password: password.value }
    password.value = ''
    try {
      await api('/api/public/' + encodeURIComponent(token) + '/unlock', { method: 'POST', body })
      await open()
    } catch (failure) {
      if (failure.status === 404) { location.reload(); return }
      error.textContent = [401, 403, 429, 503].includes(failure.status) ? failure.message : t('无法验证访问密码，请重试')
      submit.disabled = false
      password.focus()
    }
  })
  main.append(form)
  password.focus()
}
