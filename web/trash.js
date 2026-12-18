import { t, locale } from './i18n.js'
import { api, button, element as e, notice } from './dom.js'

const format = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })

export function trashDeadline(seconds) {
  const deadline = new Date(seconds * 1000)
  return e('time', { datetime: deadline.toISOString() }, t`${format.format(deadline)} 自动清理`)
}

export const retentionNotice = t('移入后保留 30 天，到期自动永久删除。')

export function spaceDeletionPolicy(immediate) {
  return e('div', { class: 'space-deletion-policy', 'data-immediate': String(immediate), role: 'status' },
    e('span', {}, t('当前删除方式')),
    e('strong', {}, immediate ? t('立即永久删除') : t('移入空间回收站')),
    e('span', {}, immediate ? t('不经过回收站，无法恢复。') : retentionNotice))
}

export function requestSpaceDeletion(space, openPanel, onSubmitted) {
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  const policy = e('p', { role: 'status' }, t('正在读取删除方式…'))
  const submit = button(t('提交删除申请'), async () => {
    if (submit.disabled) return
    submit.disabled = true
    error.textContent = ''
    try {
      const request = await api(`/api/spaces/${space.id}/deletion`, { method: 'POST' })
      onSubmitted(request)
      await editor.close()
      notice(t('删除申请待系统管理员确认，空间仍可使用'))
    } catch (failure) {
      error.textContent = failure.message
    } finally {
      submit.disabled = false
    }
  }, { class: 'danger', disabled: true })
  const editor = openPanel(t('申请删除空间'), e('div', { class: 'destructive-dialog' },
    e('p', {}, t('确定申请删除「'), e('strong', {}, space.name), t('」吗？审批期间空间仍可使用。')),
    policy, e('p', {}, t('工作区管理员确认时将按工作区设置删除空间。')),
    error, e('div', { class: 'actions end-actions' }, button(t('取消'), () => editor.close(), { autofocus: true }), submit)))
  api(`/api/spaces/${space.id}/deletion`).then(({ immediate }) => {
    policy.replaceWith(spaceDeletionPolicy(immediate))
    submit.disabled = false
  }).catch(failure => {
    policy.remove()
    error.textContent = failure.message
  })
}
