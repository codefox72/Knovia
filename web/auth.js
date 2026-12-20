import { t, languages, locale, entryMessages } from './entry-i18n.js'
import { api, appPath, button, element as e, field, form, input } from './dom.js'
import { select } from './select.js'

const put = (path, body) => api(path, { method: 'POST', body })
export const brand = version => e('div', { class: 'brand' },
  e('img', { class: 'brand-mark', src: appPath('/assets/knovia-192.png'), alt: '', width: 34, height: 34 }),
  e('span', { class: 'brand-name' }, e('strong', {}, 'Knovia'),
    version ? e('small', { class: 'brand-version' }, t`版本 ${version}`) : null))

export async function identityFeedback(params) {
  const lang = params.get('lang')
  const key = params.get('identity')
  if (!lang || lang === locale) return identityMessage(key, t)
  const dictionary = await entryMessages(lang)
  return identityMessage(key, source => dictionary?.default[source] ?? source)
}

function identityMessage(key, t) {
  const messages = {
    internal: t('暂时无法完成操作，请稍后重试。'),
    cancelled: t('已取消授权。'),
    unavailable: t('第三方登录暂不可用，请使用邮箱和密码登录。'),
    unlinked: t('请先使用原账号登录，再到设置中的登录方式绑定账号。'),
    conflict: t('无法绑定此账号，请核对后重试。'),
    expired: t('登录已过期，请重试。'),
  }
  return Object.hasOwn(messages, key) ? messages[key] : messages.expired
}

export function auth(app, { ready, signupEnabled, signupApprovalRequired, providers, identityError }, links) {
  const token = links.get('register')
  const invite = links.get('invite')
  const reset = links.get('reset')
  const forgot = ready && new URLSearchParams(location.search).get('forgot') === '1'
  const loginLink = e('a', { href: appPath('/') }, t('返回登录'))
  const signupURL = appPath('/?register=1')
  const signup = signupEnabled && new URLSearchParams(location.search).get('register') === '1'
  const email = field(t('邮箱'), input('email', { type: 'email', required: true, autocomplete: 'username' }))
  const name = accountNameField()
  const password = field(t('密码'), input('password', { type: 'password', required: true, autocomplete: ready ? 'current-password' : 'new-password' }))
  const panel = e('div')
  function show(title, body, link) {
    document.title = `${title} · Knovia`
    panel.replaceChildren(e('h1', {}, title), body, link ? e('p', { class: 'auth-link' }, link) : '')
  }
  function registrationForm(title, verification) {
    const codeField = verification.email ? field(t('邮箱验证码'), input('code', {
      required: true, inputmode: 'numeric', autocomplete: 'one-time-code', pattern: '[0-9]{6}', maxlength: 6,
    })) : null
    show(title, authForm(async ({ code, name, password, confirmPassword }) => {
      confirmPasswordMatch(password, confirmPassword)
      const result = await put('/api/signup/verify', { ...verification, code, name, password })
      if (result?.pendingApproval) complete(t('等待管理员审批'), t('邮箱已验证，注册申请已提交。审批结果将发送到你的邮箱，通过后即可登录。'))
      else complete(t('注册完成'), t('邮箱已验证，可以登录 Knovia。'))
    }, [verification.email ? e('p', {}, t('如果 '), e('strong', {}, verification.email), t(' 可以注册，你将收到验证邮件。验证码十分钟内有效。')) : null,
      signupApprovalRequired ? e('p', {}, t('提交后需由工作区管理员审批，通过后即可登录。')) : null,
      codeField, name, ...newPasswordFields()], t('创建账号')),
    signupEnabled ? e('a', { href: signupURL }, t('重新申请验证邮件')) : loginLink)
  }
  function complete(title, message) {
    history.replaceState(null, '', appPath('/'))
    show(title, e('p', {}, message), loginLink)
  }

  if (ready && invite) {
    show(t('接受邀请'), authForm(async ({ name, password, confirmPassword }) => {
      confirmPasswordMatch(password, confirmPassword)
      await put('/api/account/invitation', { token: invite, name, password })
      complete(t('已加入工作区'), t('账号已创建，请使用受邀邮箱登录。'))
    }, [name, ...newPasswordFields()], t('加入工作区')), loginLink)
  } else if (ready && reset) {
    show(t('设置新密码'), authForm(async ({ password, confirmPassword }) => {
      confirmPasswordMatch(password, confirmPassword)
      await put('/api/account/reset', { token: reset, password })
      complete(t('密码已重置'), t('请使用新密码登录。'))
    }, newPasswordFields(), t('保存新密码')), loginLink)
  } else if (forgot) {
    show(t('忘记密码'), authForm(async ({ email }) => {
      await put('/api/account/reset/request', { email })
      complete(t('请查收邮件'), t('如果该邮箱可以重置密码，你将收到一封含重置链接的邮件。'))
    }, [email], t('发送重置邮件')), loginLink)
  } else if (token && ready) {
    registrationForm(t('完成注册'), { token })
  } else if (signup) {
    show(t('注册 Knovia'), authForm(async ({ email }) => {
      await put('/api/signup', { email })
      registrationForm(t('请查收邮件'), { email })
    }, [email], t('发送验证邮件')), loginLink)
  } else {
    show(ready ? t('登录 Knovia') : t('创建工作区'), authForm(async values => {
      await put(ready ? '/api/login' : '/api/setup', values)
      location.reload()
    }, ready ? [email, password] : [name, email, password, field(t('默认语言'), select('defaultLanguage', languages))], ready ? t('登录') : t('创建管理员账号')),
    ready ? e('span', { class: 'auth-links' },
      e('a', { href: appPath('/?forgot=1') }, t('忘记密码')),
      signupEnabled ? e('a', { href: signupURL }, t('注册账号')) : null) : null)
    if (ready && providers?.length) {
      panel.append(e('div', { class: 'auth-providers' }, providers.map(({ key, name }) =>
        button(t`使用 ${name} 登录`, async () => {
          const { url } = await put('/api/login/' + encodeURIComponent(key), { returnTo: '/' + location.search + location.hash })
          location.assign(url)
        }))))
    }
    if (identityError) panel.querySelector('h1').after(e('p', { role: 'alert', class: 'auth-form-error' }, identityError))
  }
  app.replaceChildren(e('main', { class: 'auth-layout' },
    e('section', { class: 'auth-intro' }, brand(),
      e('div', { class: 'auth-heading' }, e('div', { class: 'auth-headline' }, t('把团队知识'), e('br'), t('写在一起。')),
        e('p', {}, t('一个共享空间，用来写文档、找资料和记录讨论。')))),
    e('section', { class: 'auth-panel' }, panel)))
}

function authForm(action, fields, submit) {
  const error = e('p', { class: 'auth-form-error', id: 'auth-form-error', role: 'alert', hidden: true })
  let invalidField
  const editor = form(async values => {
    clearError()
    try {
      await action(values)
    } catch (failure) {
      if (values.confirmPassword !== undefined && values.password !== values.confirmPassword) {
        invalidField = editor.elements.confirmPassword
      } else if (failure.message.startsWith(t('验证码'))) {
        invalidField = editor.elements.code
      }
      if (invalidField) {
        invalidField.closest('label').after(error)
        invalidField.setAttribute('aria-invalid', 'true')
        invalidField.setAttribute('aria-describedby', error.id)
      } else editor.querySelector('[type=submit]').before(error)
      error.textContent = failure.message
      error.hidden = false
      invalidField?.focus()
    }
  }, [...fields, error], submit)
  function clearError() {
    invalidField?.removeAttribute('aria-describedby')
    invalidField?.removeAttribute('aria-invalid')
    invalidField = null
    error.hidden = true
    error.textContent = ''
  }
  editor.addEventListener('input', event => {
    if (!error.hidden && (!invalidField || event.target === invalidField)) clearError()
  })
  return editor
}

export function accountNameField(value = '') {
  return field(t('姓名'), input('name', { required: true, maxlength: 100, autocomplete: 'name', value }))
}

export function newPasswordFields() {
  const attrs = { type: 'password', required: true, autocomplete: 'new-password' }
  return [field(t('新密码'), input('password', attrs)), field(t('确认密码'), input('confirmPassword', attrs)),
    e('small', { class: 'password-hint' }, t('密码长度为 10–72 字节。'))]
}

export function confirmPasswordMatch(password, confirmation) {
  if (password !== confirmation) throw new Error(t('两次输入的密码不一致'))
}
