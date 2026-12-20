import { api, button, dialog, element as e, field, form, input, notice } from './dom.js'
import { t } from './i18n.js'
import { expiryTime } from './share-expiry.js'
import { refreshShareBadge } from './page-share-badge.js'

const hint = message => e('p', { class: 'access-hint' }, message)
const check = (box, text) => e('label', { class: 'access-check' }, box, text)

export function sharePolicyForm(space, userId) {
  const path = '/api/spaces/' + space.id + '/share-policy'
  const days = input('maxDays', { type: 'number', min: 0, max: 3650, step: 1, required: true })
  const password = input('requirePassword', { type: 'checkbox' })
  const existing = input('applyExisting', { type: 'checkbox' })
  const error = e('div', { role: 'alert' })
  const editor = form(preview, [
    field(t('最长有效期（天）'), days),
    hint(t('新建或修改链接时，从保存时起计算。填 0 表示不限期。')),
    check(password, t('必须设置访问密码')),
    check(existing, t('同时应用于生效中和待授权的链接')),
    hint(t('默认保留现有链接。应用后只会缩短期限或撤销无密码的链接。放宽规则不会延长或恢复链接。')),
    error,
  ], t('预览影响'))
  reset(space.sharePolicy)
  return editor

  function reset(policy) {
    space.sharePolicy = policy
    days.value = policy.maxDays
    password.checked = policy.requirePassword
    existing.checked = false
    error.replaceChildren()
  }

  async function reload() {
    const { spaces } = await api('/api/spaces/' + space.id + '/settings')
    if (editor.isConnected) reset(spaces[0].sharePolicy)
  }

  function failed(failure) {
    error.replaceChildren(e('p', {}, failure.message))
    if (failure.status === 409) error.append(button(t('重新加载'), reload))
  }

  async function preview() {
    const body = { userId, revision: space.sharePolicy.revision, maxDays: days.valueAsNumber,
      requirePassword: password.checked, applyExisting: existing.checked }
    error.replaceChildren()
    editor.inert = true
    try {
      const impact = await api(path + '/preview', { method: 'POST', body })
      if (editor.isConnected) confirm(body, impact)
    } catch (failure) {
      failed(failure)
    } finally {
      editor.inert = false
    }
  }

  function confirm(body, impact) {
    const consent = input('confirmRevocation', { type: 'checkbox' })
    const save = button(t('确认保存'), async () => {
      if (save.disabled || !editor.isConnected || !modal.open) return
      save.disabled = true
      modal.inert = true
      try {
        const { sharePolicy } = await api(path, { method: 'POST', body: {
          ...body, preview: impact.preview, expires: impact.expires, confirmRevocation: consent.checked,
        } })
        reset(sharePolicy)
        void refreshShareBadge()
        notice(t('设置已保存'))
      } catch (failure) {
        failed(failure)
      } finally {
        modal.close()
      }
    }, { class: impact.revoke ? 'danger' : 'primary', disabled: impact.revoke > 0 })
    consent.addEventListener('change', () => { save.disabled = !consent.checked })
    const modal = dialog(t('确认站外分享规则'), e('div', { class: 'access-stack' },
      e('strong', {}, space.name),
      e('p', {}, body.maxDays ? t`最长有效期为 ${body.maxDays} 天。` : t('不限有效期。'), ' ',
        body.requirePassword ? t('必须设置访问密码') : t('访问密码可选')),
      e('p', {}, t`缩短 ${impact.shorten} 条 · 撤销 ${impact.revoke} 条 · 保留 ${impact.unchanged} 条`),
      impact.shorten ? hint(t`缩短后的截止时间为 ${expiryTime(impact.deadline)}。已验证的访客须重新输入密码。`) : null,
      impact.revoke ? check(consent, t('撤销所有受影响的无密码链接，原地址和章节链接将立即失效。')) : null,
      hint(t`预览有效至 ${expiryTime(impact.expires)}`),
      e('div', { class: 'actions end-actions' }, button(t('返回'), () => modal.close()), save)))
  }
}
