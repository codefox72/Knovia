import { t } from './i18n.js'
import { api, button, dialog, element as e, field, input } from './dom.js'
import { select } from './select.js'

const tags = value => value.split(/[,，]/u).map(tag => tag.trim()).filter(Boolean)
const check = (control, label) => e('label', { class: 'check-line' }, control, label)

// Advance calendar dates locally. Adding 86400 would shift the upper bound
// on daylight-saving transitions. Keep the resulting bounds across pages.
function interval(period, start, end) {
  if (!period) return {}
  const custom = period === 'custom'
  const first = custom ? new Date(start + 'T00:00:00') : new Date()
  const last = custom ? new Date(end + 'T00:00:00') : new Date(first)
  first.setHours(0, 0, 0, 0)
  if (!custom) first.setDate(first.getDate() - Number(period) + 1)
  last.setDate(last.getDate() + 1)
  // The preceding day may have started at 01:00. Re-evaluate midnight
  // on the end-exclusive date rather than inheriting that adjustment.
  last.setHours(0, 0, 0, 0)
  if (!(first < last)) return null
  return { from: first.getTime() / 1000, until: last.getTime() / 1000 }
}

function picker(label, key, selected, options, signal, changed) {
  const description = e('small')
  const query = input('hint', { type: 'search', placeholder: label, 'aria-label': label, maxlength: 128, autocomplete: 'off' })
  const list = e('div', { class: 'search-filter-options' })
  const clear = button(t('清除选择'), () => {
    selected.clear()
    refresh()
    load()
    changed?.()
  })
  const group = e('details', {}, e('summary', {}, label, description), e('div', { class: 'actions' }, query, clear), list)
  const refresh = () => {
    description.textContent = selected.size ? t`${selected.size} 项` : t('全部')
    clear.hidden = !selected.size
  }
  refresh()
  let pending
  let timer
  function cancel() {
    clearTimeout(timer)
    pending?.abort()
  }
  signal.addEventListener('abort', cancel)
  function load() { return showPage(0) }
  async function showPage(offset) {
    cancel()
    list.replaceChildren()
    if (!group.open || signal.aborted) return
    const request = pending = new AbortController()
    list.textContent = t('正在搜索…')
    try {
      const items = await options(key, query.value.trim(), request.signal, offset)
      if (request.signal.aborted) return
      list.replaceChildren(...items.slice(0, 30).map(({ id, name }) => {
        const value = key === 'tag' ? name : id
        const control = input(key, { type: 'checkbox', checked: selected.has(value), onchange: () => {
          if (control.checked) selected.add(value)
          else selected.delete(value)
          refresh()
          changed?.()
        } })
        return check(control, name || t('未记录'))
      }))
      if (!items.length) list.textContent = t('无可用选项')
      if (offset || items.length > 30) list.append(e('div', { class: 'actions' },
        offset ? button(t('上一页'), () => showPage(offset - 30)) : null,
        items.length > 30 ? button(t('下一页'), () => showPage(offset + 30)) : null))
      list.scrollTop = 0
    } catch (error) {
      if (!request.signal.aborted) list.replaceChildren(error.message, button(t('重试'), load))
    }
  }
  group.addEventListener('toggle', load)
  query.addEventListener('input', () => {
    cancel()
    list.replaceChildren()
    timer = setTimeout(load, 160)
  })
  return { group, load }
}

export function showSearchFilters(state, spaces, apply) {
  const lifecycle = new AbortController()
  const scope = new Set(state.spaces)
  const creators = new Set(state.creators)
  const directories = new Set(state.directories)
  const selectedTags = new Set(tags(state.tag))
  const kind = select('kind', [['', t('全部')], ['page', t('页面')], ['attachment', t('附件')]])
  const sort = select('sort', [['', t('相关性')], ['updated', t('最近更新')]])
  const period = select('period', [['', t('全部')], ['7', t('最近 7 天')], ['30', t('最近 30 天')], ['custom', t('自选区间')]])
  kind.value = state.kind || ''
  sort.value = state.sort || ''
  period.value = state.period || ''
  const titleOnly = input('titleOnly', { type: 'checkbox', checked: state.titleOnly })
  const start = input('start', { type: 'date', value: state.start || '' })
  const end = input('end', { type: 'date', value: state.end || '' })
  const dates = e('div', { class: 'search-filter-fields', hidden: period.value !== 'custom' },
    field(t('开始日期'), start), field(t('结束日期'), end))
  period.addEventListener('change', () => { dates.hidden = period.value !== 'custom' })
  const error = e('div', { role: 'alert', class: 'account-form-error', hidden: true })

  async function options(key, hint, signal, offset) {
    if (key === 'space') return Array.from(spaces, ([id, name]) => ({ id, name }))
      .filter(({ name }) => name.toLowerCase().includes(hint.toLowerCase())).slice(offset, offset + 31)
    const values = new URLSearchParams({ paged: '1', options: key, hint, optionOffset: offset })
    for (const id of scope) values.append('space', id)
    if (kind.value) values.set('kind', kind.value)
    const items = await api('/api/search?' + values, { signal })
    return items.map(item => item.path ? { ...item, name: [...item.path, item.name].join(' › ') } : item)
  }
  const group = (label, key, values, changed) => picker(label, key, values, options, lifecycle.signal, changed)
  const directory = group(t('目录及子页'), 'directory', directories)
  const creator = group(t('创建者'), 'creator', creators)
  let exactTag = state.exactTag
  const tag = group(t('标签'), 'tag', selectedTags, () => { exactTag = true })
  const space = group(t('空间'), 'space', scope, () => {
    for (const other of [directory, creator, tag]) other.load()
  })
  kind.addEventListener('change', creator.load)

  function finish(next) {
    modal.close()
    apply(next)
  }
  function submit() {
    const dates = interval(period.value, start.value, end.value)
    if (!dates || [scope, creators, directories, selectedTags].some(items => items.size > 30)) {
      error.textContent = !dates ? t('请填写完整日期，结束日期不能早于开始日期。') : t('每类最多选择 30 项。')
      error.hidden = false
      return
    }
    finish({
      applied: true, spaces: [...scope], directories: [...directories], creators: [...creators], tag: [...selectedTags].join(', '), exactTag,
      titleOnly: titleOnly.checked, kind: kind.value, sort: sort.value,
      period: period.value, start: start.value, end: end.value, ...dates,
    })
  }
  const modal = dialog(t('高级筛选'), [
    e('div', { class: 'search-filter-fields' }, field(t('类型'), kind), field(t('排序方式'), sort), field(t('更新时间'), period)),
    dates, check(titleOnly, t('仅标题或文件名')),
    e('div', { class: 'search-filter-groups' }, space.group, directory.group, creator.group, tag.group),
    error,
    e('footer', { class: 'actions end-actions' }, button(t('清除筛选'), () => finish({ spaces: [], tag: '' })),
      button(t('应用筛选'), submit, { class: 'primary' })),
  ])
  modal.classList.add('search-filters-dialog')
  modal.addEventListener('close', () => lifecycle.abort())
}

export function filterCount(state) {
  return [state.spaces.length > 1 || (state.applied && state.spaces.length === 1), state.directories?.length, state.creators?.length, state.kind,
    state.titleOnly, state.sort, state.period].filter(Boolean).length
}

export function searchValues(query, state) {
  const values = new URLSearchParams({ paged: '1', q: query })
  for (const id of state.spaces.length ? state.spaces : [0]) values.append('space', id)
  for (const id of state.directories || []) values.append('directory', id)
  for (const id of state.creators || []) values.append('creator', id)
  for (const tag of tags(state.tag)) values.append('tag', tag)
  if (state.exactTag) values.set('exactTag', '1')
  if (state.titleOnly) values.set('titleOnly', '1')
  if (state.sort) values.set('sort', state.sort)
  if (state.kind) values.set('kind', state.kind)
  else if (!state.applied && !query && !state.tag && !filterCount(state)) values.set('kind', 'page')
  if (state.until != null) {
    values.set('from', state.from)
    values.set('until', state.until)
  }
  return values
}
