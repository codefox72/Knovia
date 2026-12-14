import { api, button, element as e, notice } from './dom.js'

const format = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })

export function trashDeadline(seconds) {
  const deadline = new Date(seconds * 1000)
  return e('time', { datetime: deadline.toISOString() }, `${format.format(deadline)} 自动清理`)
}

export const retentionNotice = '移入后保留 30 天，到期自动永久删除。'


export function requestSpaceDeletion(space, openPanel, onSubmitted) {
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  const submit = button('提交删除申请', async () => {
    if (submit.disabled) return
    submit.disabled = true
    error.textContent = ''
    try {
      const request = await api(`/api/spaces/${space.id}/deletion`, { method: 'POST' })
      onSubmitted(request)
      await editor.close()
      notice('删除申请待系统管理员确认，空间仍可使用')
    } catch (failure) {
      error.textContent = failure.message
    } finally {
      submit.disabled = false
    }
  }, { class: 'danger' })
  const editor = openPanel('申请删除空间', e('div', { class: 'destructive-dialog' },
    e('p', {}, '确定申请删除「', e('strong', {}, space.name), '」吗？审批期间空间仍可使用。'),
    e('p', {}, '系统管理员确认后，空间才会移入空间回收站。', retentionNotice),
    error, e('div', { class: 'actions end-actions' }, button('取消', () => editor.close(), { autofocus: true }), submit)))
}
