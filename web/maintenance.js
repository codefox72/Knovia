import { api, appPath, button, dialog, element as e, field, input } from './dom.js'
import { t, locale } from './i18n.js'
import { select } from './select.js'
import './maintenance.css'

const reasons = {
  attention: t('待交接或已到期'), all: t('所有维护原因'), handover: t('待交接'),
  expired: t('已到期'), soon: t('即将到期'), pending: t('待确认'),
  missing: t('未设负责人'), stale: t('180 天未更新'), empty: t('正文为空'),
}
const date = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' })

export function showMaintenance(space, userId, pages, openPage) {
  const path = '/api/spaces/' + space.id + '/maintenance?userId=' + userId
  const reason = select('reason', Object.entries(reasons), { 'aria-label': t('维护原因') })
  const directory = select('directory', [], { 'aria-label': t('所在目录') })
  const parents = new Set(pages.map(page => page.parent))
  const branches = pages.filter(page => parents.has(page.id))
  const hint = input('hint', { type: 'search', placeholder: t('目录名称或 #编号'), 'aria-label': t('搜索目录') })
  const updateChoices = () => {
    const query = hint.value.trim().toLowerCase()
    const number = /^#([1-9]\d*)$/.exec(query)
    const matches = branches.filter(branch => number ? String(branch.id) === number[1] : branch.title.toLowerCase().includes(query)).slice(0, 50)
    directory.setChoices([['', t('全部')], ...matches.map(branch => [branch.id, branch.title + ' #' + branch.id])])
  }
  hint.addEventListener('input', updateChoices)
  updateChoices()
  const owner = input('owner', { type: 'search' })
  const tag = input('tag', { type: 'search' })
  const before = input('before', { type: 'date' })
  const submit = e('button', { class: 'primary', type: 'submit' }, t('查询'))
  const filters = e('form', { onsubmit: event => {
    event.preventDefault()
    void load()
  } }, field(t('维护原因'), reason), field(t('文档负责人'), owner),
  field(t('所在目录'), directory), field(t('标签'), tag), field(t('更新早于'), before),
  branches.length > 50 ? field(t('搜索目录'), hint) : null, submit)
  const status = e('p', { role: 'status' })
  const rows = e('ul')
  const more = button(t('继续检查'), () => load(true), { hidden: true })
  const modal = dialog(t('维护中心'), [e('strong', {}, space.name), filters, status, rows, more])
  modal.classList.add('maintenance')
  const events = new AbortController()
  const results = new Set()
  let unavailable = 0
  let matches = 0
  let next = 0
  let filtersAtSearch = ''
  let generation = 0
  const alive = () => modal.open && !events.signal.aborted
  function parameters() {
    const params = new URLSearchParams({ reason: reason.value })
    if (owner.value.trim()) params.set('owner', owner.value.trim())
    if (tag.value.trim()) params.set('tag', tag.value.trim())
    if (directory.value) params.set('directory', directory.value)
    if (before.value) params.set('before', Math.floor(new Date(before.value + 'T00:00:00').getTime() / 1000))
    return params.toString()
  }
  function render(item) {
    const action = item.reasons.includes('handover') || item.reasons.includes('missing')
      ? t('在页面详情设置负责人') : t('打开页面核对内容')
    const details = [item.owner, date.format(item.updated * 1000), action].filter(Boolean)
    return e('li', {}, button(item.title, () => {
      modal.close()
      return openPage(item.id)
    }), e('span', {}, item.reasons.map(key => key === 'unavailable' ? t('无法检查正文') : reasons[key]).join(' · ')), e('small', {}, details.join(' · ')))
  }
  async function load(append = false) {
    const current = ++generation
    const params = parameters()
    const dataReason = reason.value
    if (!append || params !== filtersAtSearch) {
      next = 0
      filtersAtSearch = params
      results.clear()
      matches = 0
      unavailable = 0
      rows.replaceChildren()
    }
    status.textContent = t('正在检查页面…')
    more.hidden = true
    submit.disabled = true
    try {
      const data = await api(path + '&' + params + (next ? '&cursor=' + next : ''), { signal: events.signal })
      if (!alive() || generation !== current) return
      for (const item of data.items) {
        if (results.has(item.id)) continue
        results.add(item.id)
        const unknown = item.reasons.includes('unavailable')
        if (unknown) unavailable++
        if (!unknown || (dataReason === 'all' && item.reasons.length > 1)) matches++
        rows.append(render(item))
      }
      next = data.next
      more.hidden = !next
      status.textContent = next ? t`已找到 ${matches} 页，仍有页面待检查`
        : matches ? t`页面数 ${matches}` : t('没有符合条件的页面')
      if (unavailable) status.textContent += ' · ' + t`无法检查正文 ${unavailable} 页`
    } catch (error) {
      if (!alive() || generation !== current) return
      if ([401, 403, 404].includes(error.status)) modal.close()
      else {
        status.textContent = error.message
        more.hidden = !next
      }
    } finally {
      if (generation === current) submit.disabled = false
    }
  }
  async function checkAccess() {
    if (!alive() || document.hidden) return
    try {
      const response = await fetch(appPath(path), { method: 'HEAD', cache: 'no-store', signal: events.signal })
      if (alive() && !response.ok) modal.close()
    } catch {
      if (alive()) modal.close()
    }
  }
  window.addEventListener('focus', checkAccess, { signal: events.signal })
  document.addEventListener('visibilitychange', checkAccess, { signal: events.signal })
  const timer = setInterval(checkAccess, 30000)
  modal.addEventListener('close', () => {
    clearInterval(timer)
    events.abort()
  }, { once: true })
  return load()
}
