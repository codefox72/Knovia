import { api, button, dialog, element as e, field, input, notice, pageTitle } from './dom.js'
import { t } from './i18n.js'
import './space-tags.css'

export async function manageTags(space, userId, onSave) {
  const path = `/api/spaces/${space.id}/tags`
  let { items, userId: account } = await api(path)
  if (account !== userId) return
  const title = e('strong', {}, space.name)
  const body = e('div', { class: 'tag-manager' })
  const error = e('p', { role: 'alert', hidden: true })
  const modal = dialog(t('管理标签'), [title, body, error])
  let busy = false
  let changed = false
  const events = new AbortController()
  modal.addEventListener('close', () => {
    events.abort()
    if (changed) onSave()
  })
  // A preview lists page names. Close it when the identity or the current
  // space administration grant is no longer valid.
  const refresh = async () => {
    if (busy || document.hidden || !modal.open) return
    try {
      const result = await api(path, { signal: events.signal })
      if (result.userId !== userId || JSON.stringify(result.items) !== JSON.stringify(items)) modal.close()
    } catch (failure) {
      if ([401, 403, 404].includes(failure.status)) modal.close()
    }
  }
  window.addEventListener('focus', refresh, { signal: events.signal })
  document.addEventListener('visibilitychange', refresh, { signal: events.signal })
  const timer = setInterval(refresh, 30000)
  events.signal.addEventListener('abort', () => clearInterval(timer))

  function list() {
    error.hidden = true
    const rows = e('ul')
    const search = input('filter', { type: 'search', 'aria-label': t('筛选标签'), placeholder: t('筛选标签') })
    function render() {
      const filter = search.value.toLowerCase().trim()
      const visible = items.filter(item => item.name.toLowerCase().includes(filter))
      rows.replaceChildren(...visible.map(item => e('li', {}, button([
        e('span', {}, item.name), e('small', {}, t`页面数 ${item.count}`),
      ], () => edit(item.name)))))
      if (!visible.length) rows.append(e('li', {}, t('暂无可用标签')))
    }
    search.addEventListener('input', render)
    render()
    body.replaceChildren(search, rows)
    search.focus()
  }

  function edit(from) {
    const target = input('target', { maxlength: 100, list: 'space-tag-choices', autocomplete: 'off' })
    const choices = e('datalist', { id: 'space-tag-choices' }, items.filter(item => item.name !== from)
      .map(item => e('option', { value: item.name })))
    const preview = e('div', { class: 'tag-preview', 'aria-live': 'polite' })
    const inspect = button(t('预览变更'), () => submit(false))
    const remove = button(t('移除标签关联'), () => submit(true))
    const back = button(t('返回列表'), list)
    body.replaceChildren(e('h3', {}, from), field(t('目标标签'), target), choices,
      e('small', {}, t('输入新名称以重命名，选择已有标签以合并。移除标签会保留页面。')),
      e('div', { class: 'actions' }, inspect, remove, back), preview)
    target.focus()
    target.addEventListener('input', () => { preview.replaceChildren(); error.hidden = true })

    async function submit(removeTag, token) {
      if (busy || !modal.open) return
      const command = { userId, from, to: removeTag ? '' : target.value.trim(), remove: removeTag, token }
      preview.replaceChildren()
      error.hidden = true
      busy = target.disabled = inspect.disabled = remove.disabled = back.disabled = true
      try {
        const result = await api(path, { method: token ? 'PUT' : 'POST', body: command })
        if (token) {
          changed = true
          notice(t('标签已更新'))
          if (!modal.open) return onSave()
          const latest = await api(path)
          if (latest.userId !== userId) return modal.close()
          items = latest.items
          list()
        } else if (modal.open) {
          const label = removeTag ? t('确认移除') : result.operation === 'merge' ? t('确认合并') : t('确认重命名')
          preview.append(e('strong', {}, removeTag ? result.from : [result.from, ' → ', result.to]),
            e('p', {}, t`${result.affected} 个页面，${result.duplicates} 处重复`),
            ...(result.operation === 'merge' ? [e('p', {}, t`合并后共 ${result.total} 个页面`)] : []),
            ...(result.trashCount ? [e('small', {}, t`另有 ${result.trashCount} 个回收站页面会在恢复时更新标签`)] : []),
            e('ul', {}, result.pages.map(page => e('li', {}, pageTitle(page.title)))),
            button(label, () => submit(removeTag, result.token), { class: 'primary' }))
          preview.querySelector('button').focus()
        }
      } catch (failure) {
        if ([401, 403, 404].includes(failure.status)) return modal.close()
        error.textContent = failure.message
        error.hidden = false
      } finally { busy = target.disabled = inspect.disabled = remove.disabled = back.disabled = false }
    }
  }
  list()
}
