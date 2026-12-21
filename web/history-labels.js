import { t } from './i18n.js'
import { appPath, button, dialog, element as e, field, input } from './dom.js'

export function editHistoryLabel({ snapshot, current, onLabel, onSaved }) {
  const label = snapshot?.label || {}
  const name = input('name', { value: label.name || '', maxlength: 80, autofocus: true })
  const description = e('textarea', { name: 'description', rows: 3, maxlength: 300 }, label.description || '')
  const retain = current.managePermissions ? input('retain', { type: 'checkbox', checked: label.retained }) : null
  const error = e('p', { class: 'history-error', role: 'alert', hidden: true })
  const save = e('button', { type: 'submit', class: 'primary' }, t('保存版本名'))
  const remove = label.name ? button(t('移除名称'), () => submit(true)) : null
  const form = e('form', { class: 'form', onsubmit: event => { event.preventDefault(); void submit(false) } },
    snapshot ? e('strong', {}, t`版本 ${snapshot.revision}`) : e('p', {}, t('将为已保存的正式页生成快照，不包含审阅草稿或未保存的源码。')),
    field(t('版本名称'), name), field(t('版本说明'), description),
    retain ? e('label', { class: 'check-line' }, retain, t('长期保留')) : null,
    e('small', {}, t('命名不会延长保留期。长期保留可防止历史清理删除该快照及其附件。')),
    error, e('footer', { class: 'actions end-actions' }, remove, button(t('取消'), () => modal.close()), save))
  const modal = dialog(t('命名版本'), form)

  async function submit(removing) {
    if (save.disabled) return
    const change = snapshot ? { id: snapshot.id, labelRevision: label.revision || 0 } : { current: current.revision }
    if (removing) {
      change.remove = true
    } else {
      if (retain && retain.checked !== !!label.retained) change.retain = retain.checked
      const holdOnly = snapshot && !label.name && !name.value && !description.value && change.retain != null
      if (!holdOnly) {
        if (!name.value.trim()) {
          error.textContent = t('请填写版本名称')
          error.hidden = false
          name.focus()
          return
        }
        change.name = name.value
        change.description = description.value
      }
    }
    save.disabled = true
    if (remove) remove.disabled = true
    try {
      const result = await onLabel(change)
      if (!modal.open) return
      modal.close()
      await onSaved(result)
    } catch (failure) {
      error.textContent = failure.message
      error.hidden = false
    } finally {
      save.disabled = false
      if (remove) remove.disabled = false
    }
  }
}

export async function copyVersionLink(page, version, status) {
  const link = new URL(appPath(`/?page=${page.id}&version=${version.id}`), location.origin).href
  try {
    await navigator.clipboard.writeText(link)
    status.textContent = t('链接已复制')
  } catch {
    const value = input('link', { value: link, readonly: true })
    dialog(t('版本链接'), field(t('版本链接'), value))
    value.select()
  }
}

export function labelSummary(version) {
  const { label = {}, latest, referenced } = version
  const reasons = [
    label.retained && t('管理员长期保留'),
    latest && t('最新快照'),
    referenced && t('仍有其他引用'),
  ].filter(Boolean)
  return [
    label.name ? e('strong', {}, label.name) : null,
    label.description ? e('span', {}, label.description) : null,
    reasons.length ? e('small', {}, t('保留原因'), ' · ', reasons.join(' · ')) : null,
  ].filter(Boolean)
}
