import { button, element as e, field, input, pageTitle } from './dom.js'
import { t } from './i18n.js'

export function editBatchTags({ panel, selected, message, tools, start }) {
  const name = input('target', { required: true })
  function preview(remove) {
    if (!name.reportValidity()) return
    return start({ name: name.value, remove }, (data, confirm) => {
      const submit = button(remove ? t('确认移除标签') : t('确认添加标签'), confirm,
        { class: 'primary', disabled: !data.count })
      const action = remove ? t('批量移除标签') : t('批量添加标签')
      const title = e('h3', { tabindex: -1 }, action + ' · ' + data.name)
      const rows = data.items.map(item => e('li', {}, e('strong', {}, pageTitle(item.title) + ' #' + item.id),
        e('span', {}, item.changed ? (remove ? t('移除标签关联') : t('添加标签')) : t('无需修改')),
        item.draft ? e('small', {}, t('审阅草稿')) : null))
      panel.replaceChildren(title, e('p', {}, t('只修改勾选页面的标签，保留子页、正文和权限。分享、任务和存储用量不变。预览 5 分钟内有效。')),
        e('ul', {}, rows), message, tools(submit))
      title.focus()
    }, result => t`已更新 ${result.count} 页的标签`)
  }
  panel.replaceChildren(e('p', {}, t`已选 ${selected.size} 页`), field(t('目标标签'), name), message,
    tools(button(t('预览添加'), () => preview(false)), button(t('预览移除'), () => preview(true))))
  name.focus()
}
