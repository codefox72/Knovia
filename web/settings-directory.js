import { button, element as e, input } from './dom.js'
import { icon } from './icons.js'
import { t } from './i18n.js'
import './admin-settings.css'

const pageSize = 10
const searchText = item => `${item.name} ${item.email || ''}`.toLocaleLowerCase()

export function directory({ label, search, columns, entries, row, empty, noMatches, filterState = { query: '' } }) {
  let currentPage = filterState.page || 0
  let records = entries
  const filter = input('filter', {
    type: 'search', 'aria-label': search, placeholder: search, value: filterState.query,
    oninput: () => {
      filterState.query = filter.value
      goToPage(0)
    },
  })
  const count = e('span', { class: 'workspace-settings-count', role: 'status' })
  const body = e('tbody')
  const table = e('table', { class: 'workspace-settings-table', 'aria-label': label },
    e('thead', {}, e('tr', {}, columns.map(([title, className]) =>
      e('th', { scope: 'col', class: className ? `workspace-settings-${className}` : null }, title)))), body)
  const frame = e('div', { class: 'workspace-settings-table-frame' }, table)
  const pageLabel = e('span', { class: 'workspace-settings-count' })
  const previous = button(t('上一页'), () => goToPage(currentPage - 1))
  const next = button(t('下一页'), () => goToPage(currentPage + 1))
  const pages = e('nav', { class: 'workspace-settings-pages', 'aria-label': t`${label}分页` }, previous, pageLabel, next)
  const node = e('div', { class: 'workspace-settings-directory' },
    e('div', { class: 'workspace-settings-toolbar' }, e('div', { class: 'workspace-settings-search' }, icon('search'), filter), count),
    frame, pages)

  function goToPage(page) {
    currentPage = page
    render()
  }

  function focusRow(key) {
    const action = body.querySelector(`[data-row-action="${CSS.escape(key)}"]`)
    if (action) action.focus({ preventScroll: true })
    else filter.focus({ preventScroll: true })
  }

  function render() {
    const query = filter.value.trim().toLocaleLowerCase()
    const matches = query ? records.filter(item => searchText(item).includes(query)) : records
    const pageCount = Math.max(1, Math.ceil(matches.length / pageSize))
    currentPage = Math.max(0, Math.min(currentPage, pageCount - 1))
    filterState.page = currentPage
    const start = currentPage * pageSize
    const visible = matches.slice(start, start + pageSize)
    const active = body.contains(document.activeElement) ? document.activeElement.dataset.rowAction : null
    body.replaceChildren(...(visible.length ? visible.map(row) : [e('tr', {},
      e('td', { class: 'workspace-settings-empty', colspan: columns.length }, query ? noMatches : empty))]))
    count.textContent = t`${matches.length} 条${query ? t('结果') : t('记录')}`
    pages.hidden = pageCount === 1
    previous.disabled = currentPage === 0
    next.disabled = currentPage === pageCount - 1
    pageLabel.textContent = `${currentPage + 1} / ${pageCount}`
    if (active) focusRow(active)
    else if (document.activeElement === previous && previous.disabled) (pages.hidden ? filter : next).focus()
    else if (document.activeElement === next && next.disabled) (pages.hidden ? filter : previous).focus()
  }

  render()
  return { node, focusRow, update(items) { records = items; render() } }
}
