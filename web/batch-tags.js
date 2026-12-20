import { api, button, element as e, field, input } from './dom.js'
import { t } from './i18n.js'

export function editBatchTags({ panel, space, userId, pageIds, signal, back, refresh, done }) {
  const path = '/api/spaces/' + space.id + '/batch-tags'
  const name = input('target', { required: true, maxlength: 100 })
  const message = e('p', { role: 'status' })
  const cancel = button(t('返回列表'), back)
  const tools = (...actions) => e('div', { class: 'handover-tools' }, cancel, actions)
  async function send(url, body, next) {
    if (panel.inert || signal.aborted || panel.hidden) return
    panel.inert = true
    message.textContent = t('正在检查页面…')
    try {
      const result = await api(url, { method: 'POST', body, signal })
      if (signal.aborted) return
      panel.inert = false
      message.textContent = ''
      next(result)
    } catch (error) {
      if (signal.aborted) return
      panel.inert = false
      if ([401, 403, 404].includes(error.status)) panel.closest('dialog').close()
      else if (error.status === 409) refresh(error.message)
      else message.textContent = error.message
    }
  }
  function preview(remove) {
    if (!name.reportValidity()) return
    const body = { userId, pageIds, name: name.value, remove }
    return send(path + '/preview', body, data => {
      const confirm = button(remove ? t('确认移除标签') : t('确认添加标签'), () =>
        send(path, { ...body, preview: data.preview, expires: data.expires }, result =>
          done(t`已更新 ${result.count} 页的标签`)), { class: 'primary', disabled: !data.count })
      const action = remove ? t('批量移除标签') : t('批量添加标签')
      const title = e('h3', { tabindex: -1 }, action + ' · ' + data.name)
      const rows = data.items.map(item => e('li', {}, e('strong', {}, item.title + ' #' + item.id),
        e('span', {}, item.changed ? (remove ? t('移除标签关联') : t('添加标签')) : t('无需修改'))))
      panel.replaceChildren(title, e('p', {}, t('只修改勾选页面的标签，保留子页、正文和权限。预览 5 分钟内有效。')),
        e('ul', {}, rows), message, tools(confirm))
      title.focus()
    })
  }
  panel.replaceChildren(e('p', {}, t`已选 ${pageIds.length} / 100 页`), field(t('目标标签'), name), message,
    tools(button(t('预览添加'), () => preview(false)), button(t('预览移除'), () => preview(true))))
  name.focus()
}
