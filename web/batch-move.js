import { button, element as e, field, pageTitle } from './dom.js'
import { t } from './i18n.js'
import { select } from './select.js'
import { can } from './space-access.js'
import { bytes } from './storage.js'
import { impactContent } from './permission-ui.js'

// Only the live projection of this space can supply a destination. Exclude
// all descendants, including those hidden by the current selection filter.
function destinations(space, pages, selected) {
  const children = new Map()
  for (const page of pages) {
    if (!children.has(page.parent)) children.set(page.parent, [])
    children.get(page.parent).push(page.id)
  }
  const excluded = new Set(selected)
  for (const id of excluded) {
    for (const child of children.get(id) || []) excluded.add(child)
  }
  const choices = can(space, 'create') ? [[0, t('空间根目录')]] : []
  for (const page of pages) {
    if (page.space === space.id && !page.archivedAt && !page.restricted && !excluded.has(page.id) && can(page, 'create')) {
      choices.push([page.id, pageTitle(page.title) + ' #' + page.id])
    }
  }
  return choices
}

export function moveSelection({ space, pages, panel, selected, message, tools, start }) {
  const choices = destinations(space, pages, selected)
  const parent = select('parent', choices, { 'aria-label': t('上级页面') })
  function preview(data, confirm) {
    const title = e('h3', { tabindex: -1 }, t`页面数 ${data.count}` + ' · ' + t`未完成任务 ${data.tasks} 项`)
    const name = parent.value === '0' ? t('空间根目录') : data.target + ' #' + parent.value
    const target = t`目标「${name}」`
    const submit = button(t('确认移动'), confirm, { class: 'primary', disabled: !data.count || Boolean(data.drafts) })
    const rows = data.items.map(item => e('li', {}, e('strong', {}, pageTitle(item.title) + ' #' + item.id),
      e('span', {}, !item.changed ? t('无需修改') : item.id === item.root ? t('移动页面') : t`随分支 #${item.root} 移动`),
      item.draft ? e('small', {}, t('审阅草稿')) : null))
    panel.replaceChildren(title, data.changed || data.kept?.length ? impactContent(data, { target })
      : e('p', {}, target, ' · ', t('权限和分享范围不变。')),
    e('p', {}, t`保留存储 ${bytes(data.bytes)}。预览 5 分钟内有效。`),
    data.drafts ? e('p', { role: 'alert' }, t('请先发布或放弃标记的审阅草稿。')) : '',
    e('ul', {}, rows), message, tools(submit))
    title.focus()
  }
  const next = button(t('预览移动'), () => start({ parent: Number(parent.value) }, preview,
    result => t`已移动 ${result.count} 页`), { class: 'primary', disabled: !choices.length })
  panel.replaceChildren(e('p', {}, t('仅可在当前空间内移动。子页面会随分支一起移动，重复选择只计一次。')),
    field(t('上级页面'), parent), message, tools(next))
  if (choices.length) parent.focus()
  else panel.querySelector('button:enabled').focus()
}
