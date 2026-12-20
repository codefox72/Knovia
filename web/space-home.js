import { t } from './i18n.js'
import { api, button, closeFloatingPanel, element as e, field, form, input, notice, userName, workspaceScope } from './dom.js'
import { icon } from './icons.js'
import { presets, visibilityOptions } from './space-access.js'
import './space-home.css'

const isInvite = item => ['manager', 'invite'].includes(item.kind)
const visibility = new Map(visibilityOptions)
const roleNames = new Map(presets)

function spaceStrip(spaces, current, visit) {
  const all = e('div', { class: 'joined-list' })
  const search = input('spaces', { type: 'search', placeholder: t('搜索空间'), 'aria-label': t('搜索空间'), oninput: render })
  const panel = e('div', { class: 'joined-panel', hidden: true }, search, all)
  const pick = item => button([icon('folder'), e('span', {}, item.name), item.id === current.id ? icon('tick') : null],
    () => visit(0, item.id), { class: 'space-option', title: item.name, 'aria-pressed': String(item.id === current.id) })
  function render() {
    const q = search.value.trim().toLocaleLowerCase()
    const matches = spaces.filter(item => item.name.toLocaleLowerCase().includes(q))
    all.replaceChildren(...matches.map(pick))
    if (!matches.length) all.append(e('p', {}, t('没有匹配的结果')))
  }
  const more = button([t('全部'), ' ', spaces.length, icon('chevron')], () => {
    panel.hidden = !panel.hidden
    more.setAttribute('aria-expanded', String(!panel.hidden))
    if (!panel.hidden) { render(); search.focus() }
  }, { class: 'has-icon joined-more', 'aria-expanded': 'false' })
  return e('div', { class: 'joined-spaces' }, e('div', { class: 'space-strip' }, spaces.slice(0, 3).map(pick), spaces.length > 3 ? more : null), panel)
}

// The directory has its own selection and search. Browsing it never changes
// the active space, its tree or the last-space preference.
export function homePage({ spaces, space, visit, create, canCreate, dashboard }) {
  const main = e('section', { class: 'space-dashboard home-view' })
  const badge = e('span', { class: 'invite-count', hidden: true })
  const body = e('div', { role: 'tabpanel', class: 'home-content' })
  const tabs = e('div', { class: 'home-tabs', role: 'tablist', 'aria-label': t('首页') })
  const labels = { mine: t('我的空间'), discover: t('发现空间'), invites: t('邀请') }
  const url = new URL(location.href)
  const initial = url.searchParams.get('home')
  let target = history.state?.spaceRequest
  if (target?.workspaceScope !== workspaceScope) target = null
  let active = Object.hasOwn(labels, initial) ? initial : space ? 'mine' : ''
  let available, failed, sequence = 0, busy = false
  const searches = { discover: '', invites: '' }
  function selectTab(key, focus = false) {
    closeFloatingPanel()
    active = key
    const tab = tabs.querySelector('[data-tab="' + key + '"]')
    for (const item of tabs.children) {
      item.setAttribute('aria-selected', String(tab === item))
      item.tabIndex = item === tab ? 0 : -1
    }
    body.setAttribute('aria-labelledby', tab.id)
    if (focus) {
      const next = new URL(location.href)
      if (key === 'mine') next.searchParams.delete('home')
      else next.searchParams.set('home', key)
      const entry = { ...history.state }
      delete entry.spaceRequest
      target = null
      history.replaceState(entry, '', next)
      tab.focus()
    }
    if (active === 'mine') {
      if (space) body.replaceChildren(spaceStrip(spaces, space, visit), dashboard())
      else body.replaceChildren(e('p', { class: 'overview-empty' }, t('暂无可访问的空间。')))
    } else showList()
  }
  for (const [key, label] of Object.entries(labels)) {
    tabs.append(button([label, key === 'invites' ? badge : null], () => selectTab(key, true),
      { id: 'tab-' + key, 'data-tab': key, role: 'tab', 'aria-label': label }))
  }
  tabs.addEventListener('keydown', event => {
    if (!['ArrowRight','ArrowLeft','Home','End'].includes(event.key)) return
    event.preventDefault()
    const keys = Object.keys(labels)
    const next = (keys.indexOf(active) + (event.key === 'ArrowRight' ? 1 : 2)) % keys.length
    selectTab(event.key === 'Home' ? 'mine' : event.key === 'End' ? 'invites' : keys[next], true)
  })
  main.append(e('header', { class: 'home-head' }, e('h1', {}, t('首页')),
    button([icon('plus'), t('新建空间')], create, { class: 'has-icon', 'data-create-space': true, hidden: !canCreate })), tabs, body)
  function showList() {
    if (failed) {
      body.replaceChildren(e('p', { role: 'alert' }, failed), button(t('重试'), reload))
      return
    }
    if (!available) { body.replaceChildren(e('p', { role: 'status' }, t('正在加载…'))); return }
    const invites = active === 'invites'
    const list = e('div', { class: 'home-results' })
    if (target) {
      const item = available.find(s => s.id === target.spaceId && s.kind === target.kind && s.request === target.id)
      const row = item ? directoryRow(item) : e('p', { role: 'status' }, t('事项已处理或权限已变化。'))
      list.append(row)
      body.replaceChildren(list)
      row.tabIndex = -1
      row.focus()
      return
    }
    const search = input('query', { type: 'search', 'aria-label': t('搜索空间'), placeholder: t('搜索空间'), value: searches[active], oninput: render })
    function render() {
      searches[active] = search.value
      const q = search.value.trim().toLocaleLowerCase()
      const matches = available.filter(item => isInvite(item) === invites && item.name.toLocaleLowerCase().includes(q))
      list.replaceChildren(...matches.map(directoryRow))
      if (!matches.length) list.append(e('p', { class: 'overview-empty' },
        q ? t('没有匹配的结果') : invites ? t('暂无待处理邀请') : t('暂无可加入的空间或邀请')))
    }
    body.replaceChildren(search, list)
    render()
  }
  function directoryRow(item) {
    const actions = e('div', { class: 'actions' })
    const row = e('article', { class: 'directory-row' },
      e('div', {}, e('strong', {}, icon('folder'), item.name),
        e('small', {}, visibility.get(item.visibility), ' · ', t('页面默认权限'), ' ', roleNames.get(item.defaultRole) || t('自定义权限集合')),
        item.introduction ? e('p', {}, item.introduction) : null), actions)
    async function act(action, note) {
      if (busy || !row.isConnected) return
      busy = true
      row.inert = true
      try {
        await api('/api/spaces/' + item.id + '/participation', { method: 'POST', body: { action, note, request: item.request } })
        if (!main.isConnected) return
        if (['accept','join'].includes(action)) return await visit(0, item.id)
        notice(t(action === 'apply' ? '申请已提交' : '已处理'))
        await reload()
      } catch (error) {
        if (error.status === 404 || error.status === 409) await reload()
        throw error
      } finally { busy = false; row.inert = false }
    }
    const apply = () => {
      const fields = form(({ note }) => act('apply', note), [
        field(t('申请说明'), input('note', { maxlength: 300 })),
        button(t('取消'), () => { fields.remove(); actions.hidden = false }),
      ], t('提交申请'))
      actions.hidden = true
      row.append(fields)
      fields.querySelector('input').focus()
    }
    if (isInvite(item)) {
      row.firstChild.append(e('p', {}, userName(item.actor, item.suspended), ' ', item.kind === 'manager' ? t('邀请你共同管理空间') : t('邀请你加入空间')))
      actions.append(button(t('拒绝'), () => act('decline')), button(t('接受'), () => act('accept'), { class: 'primary' }))
    } else if (item.kind === 'apply') {
      actions.append(e('span', { class: 'pending' }, t('待审批')), button(t('撤回申请'), () => act('withdraw')))
    } else actions.append(item.visibility === 'open' ? button(t('加入空间'), () => act('join')) : button(t('申请加入'), apply))
    return row
  }
  async function reload() {
    const id = ++sequence
    try {
      const data = await api('/api/spaces/directory')
      if (!main.isConnected || sequence !== id) return
      available = data.available || []
      const number = available.filter(isInvite).length
      badge.hidden = !number
      badge.textContent = number
      failed = ''
    } catch (error) {
      if (!main.isConnected || sequence !== id) return
      failed = error.message
    }
    if (!active) selectTab(available?.some(isInvite) ? 'invites' : 'discover')
    else if (active !== 'mine') showList()
  }
  if (active) selectTab(active)
  void reload()
  return main
}
