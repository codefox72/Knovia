import { t } from './i18n.js'
import { api, button, element as e, revealCurrent, workspaceScope } from './dom.js'
import { icon } from './icons.js'
import { select } from './select.js'
import { settingsCatalog } from './settings-catalog.js'
import { pendingMarker, withPending } from './settings-pending.js'
import './settings.css'

const narrow = window.matchMedia('(max-width: 700px)')
export const compactSettings = () => narrow.matches
const route = () => history.state?.settingsNavigation || { workspace: null, home: null, details: [] }
const advance = value => value == null ? null : value + 1

// A dashboard application has a direct return to its filtered list, even
// when rotating into compact mode. Other categories keep the settings home.
export function managedApplication() {
  const target = route().application
  return target?.workspaceScope === workspaceScope ? target : null
}

function write(method, url, entry) {
  const position = (history.state?.position ?? 0) + (method === 'pushState' ? 1 : 0)
  history[method]({ ...history.state, position, settingsNavigation: entry }, '', url)
}

function settingsURL(section) {
  const url = new URL(location.href)
  url.searchParams.set('settings', section)
  url.searchParams.delete('deletionRequest')
  url.searchParams.delete('signupRequest')
  return url
}

// A direct category link still has a settings home on compact screens. Keep the
// original referrer behind that home, and never insert it again on refresh.
export function prepareSettingsHistory(section) {
  if (!section || managedApplication()) return
  const current = route()
  if (current.home != null || current.details.length) return
  if (section === 'home') {
    write('replaceState', location.href, { ...current, home: 0 })
  } else if (compactSettings()) {
    const target = location.href
    write('replaceState', settingsURL('home'), { ...current, home: 0, menuSection: section })
    write('pushState', target, { ...current, workspace: advance(current.workspace), home: 1 })
  }
}

let traversal
function back(steps) {
  if (traversal) return traversal
  // Browsers can evict the original entry. An out-of-range history.go()
  // silently does nothing, and history.length also includes forward entries.
  const index = window.navigation?.currentEntry?.index
  if (steps >= history.length || (index >= 0 && steps > index)) return false
  const start = location.href
  const position = history.state?.position
  traversal = new Promise(resolve => {
    const moved = () => finish(true)
    const timer = setTimeout(() => finish(false), 650)
    function finish(success) {
      clearTimeout(timer)
      window.removeEventListener('popstate', moved)
      traversal = null
      resolve(success || location.href !== start || history.state?.position !== position)
    }
    // Let the router restore the visible panels before callers awaiting close()
    // try to close a parent or open another detail in the same settings section.
    window.addEventListener('popstate', moved)
    try { history.go(-steps) } catch { queueMicrotask(() => finish(false)) }
  })
  return traversal
}

async function backToSection(steps, url, details = []) {
  if (await back(steps)) return true
  const home = url.searchParams.get('settings') === 'home' ? 0 : null
  write('replaceState', url, { workspace: null, home, details })
  return false
}

export function navigateSettings(section, request, space) {
  const existing = new URL(location.href).searchParams.get('settings')
  const url = settingsURL(section)
  if (space) url.searchParams.set('settingsSpace', space)
  if (request && section !== 'templates') url.searchParams.set(['members', 'signups'].includes(section) ? 'signupRequest' : 'deletionRequest', request)
  const current = route()
  if (section === 'home' && current.home > 0) return backToSection(current.home, url)
  if (existing === section && url.href === location.href) {
    return current.details.length ? backToSection(current.details.length, url) : null
  }
  const workspace = existing ? advance(current.workspace) : 1
  const home = section === 'home' ? 0 : existing ? advance(current.home) : null
  const replace = existing && section === 'home' && current.home == null
  write(replace ? 'replaceState' : 'pushState', url, { workspace: replace ? current.workspace : workspace, home, details: [], submission: section === 'templates' ? request : undefined })
  return null
}

export async function leaveSettingsHistory() {
  const { workspace } = route()
  if (workspace > 0 && await back(workspace)) return true
  const url = new URL(location.href)
  url.searchParams.delete('settings')
  url.searchParams.delete('settingsSpace')
  url.searchParams.delete('deletionRequest')
  url.searchParams.delete('signupRequest')
  const entry = { ...history.state }
  delete entry.settingsNavigation
  history.replaceState(entry, '', url)
  return false
}

async function closePanels(view, steps) {
  const url = settingsURL(view.closest('.settings-layout').dataset.active)
  if (!await backToSection(steps, url, route().details.slice(0, -steps))) restoreSettingsPanels(view)
}

let opener
let restoring = false
export function settingsLink(key, label, action, attrs = {}) {
  const node = button(label, () => node.openSettings(), { ...attrs, 'data-settings-link': key })
  node.openSettings = () => {
    opener = node
    try { return action() } finally { opener = null }
  }
  return node
}

export function settingsPanel(host, title, content, options = {}) {
  const key = options.key || opener?.dataset.settingsLink || 'result'
  if (options.replace) {
    // Replace a completed step in place. A pending Back traversal could
    // otherwise close a one-time result before the user has seen it.
    const entry = route()
    options.replace.dismiss()
    write('replaceState', location.href, { ...entry, details: [...entry.details.slice(0, -1), key] })
  }
  const previous = host.lastElementChild
  const restore = opener || document.activeElement
  const scroll = window.scrollY
  const layout = host.closest('.settings-layout')
  if (!restoring && layout?.hasAttribute('data-settings-home')) {
    // On desktop the home also displays the default category. Record that
    // category before opening one of its details so it survives rotation.
    navigateSettings(layout.dataset.active)
    layout.removeAttribute('data-settings-home')
    host.dataset.url = location.href
    markCurrent(layout)
  }
  const heading = e('h1', { tabindex: -1 }, title)
  const panel = e('section', { class: 'settings-panel', 'aria-label': title, 'data-settings-detail': key },
    button([icon('back'), t('返回')], () => panel.close(), { class: 'settings-panel-back has-icon', 'aria-label': options.backLabel }),
    heading, content)
  const entry = route()
  if (!restoring && entry.details[host.querySelectorAll('[data-settings-detail]').length] !== key) {
    const target = new URL(location.href)
    if (target.searchParams.has('deletionRequest') || target.searchParams.has('signupRequest')) {
      write('replaceState', settingsURL(layout.dataset.active), entry)
    }
    write('pushState', target, { workspace: advance(entry.workspace), home: advance(entry.home), details: [...entry.details, key] })
  }
  panel.close = () => panel.isConnected && !panel.hidden ? closePanels(host, 1) : null
  panel.dismiss = () => {
    panel.remove()
    if (previous) previous.hidden = false
    panel.dispatchEvent(new Event('close'))
    const replacement = restore?.dataset.settingsLink && previous?.querySelector(`[data-settings-link="${CSS.escape(restore.dataset.settingsLink)}"]`)
    const focus = restore?.isConnected ? restore : replacement || previous?.querySelector('button, input')
    focus?.focus({ preventScroll: true })
    window.scrollTo(0, scroll)
  }
  if (previous) previous.hidden = true
  host.append(panel)
  const focus = panel.querySelector('[autofocus]') || heading
  focus.focus({ preventScroll: true })
  window.scrollTo(0, 0)
  return panel
}

// Forward reopens only a navigation control still available to this account.
// History stores identifiers. Passwords and mutation callbacks never enter it.
export function restoreSettingsPanels(view) {
  if (!view?.isConnected || view.dataset.loading) return
  const entry = route()
  const panels = [...view.querySelectorAll(':scope > [data-settings-detail]')]
  let common = 0
  while (common < panels.length && panels[common].dataset.settingsDetail === entry.details[common]) common++
  for (const panel of panels.slice(common).reverse()) panel.dismiss()
  restoring = true
  try {
    for (const key of entry.details.slice(common)) {
      const link = view.lastElementChild?.querySelector(`[data-settings-link="${CSS.escape(key)}"]`)
      if (!link?.openSettings || link.disabled || !link.getClientRects().length) {
        // A one-time result or an object that is no longer available.
        closePanels(view, entry.details.length - common)
        break
      }
      link.openSettings()
      common++
    }
  } finally { restoring = false }
}

function markCurrent(layout) {
  const home = layout.hasAttribute('data-settings-home')
  for (const link of layout.querySelectorAll('.settings-nav button')) {
    if (link.dataset.section === layout.dataset.active && !(compactSettings() && home)) link.setAttribute('aria-current', 'page')
    else link.removeAttribute('aria-current')
  }
}

narrow.addEventListener('change', () => {
  const layout = document.querySelector('.settings-layout')
  if (!layout) return
  markCurrent(layout)
  const sidebar = layout.querySelector('.settings-sidebar')
  if (sidebar && !compactSettings()) revealCurrent(sidebar)
  prepareSettingsHistory(new URL(location.href).searchParams.get('settings'))
})

function resolvePage(key, admin, direct) {
  const query = new URL(location.href).searchParams
  if (direct) return 'space-requests'
  if (key === 'members' && query.has('signupRequest')) return 'signups'
  if (key === 'spaces' && query.has('deletionRequest')) return 'space-deletions'
  if (key === 'templates' && !admin) return 'space-templates'
  if (['group-hooks', 'integrations'].includes(key)) return 'webhooks'
  if (['email', 'mattermost', 'direct-notifications'].includes(key)) return 'notifications'
  return key === 'home' ? route().menuSection : key
}

function spacePicker(spaces, selected, choose, open) {
  const control = select('space', [], { 'aria-label': t('要修改的空间') })
  const hint = e('p', { role: 'alert', hidden: true })
  control.addEventListener('change', async () => {
    const id = Number(control.value)
    hint.hidden = true
    control.inert = true
    try {
      if (!await choose(id)) control.value = selected.id
    } catch (error) {
      control.value = selected.id
      hint.hidden = false
      hint.textContent = error.message
    } finally { control.inert = false }
  })
  let signature
  const jump = e('div', { class: 'settings-other-queue' })
  const host = e('div', { class: 'settings-space' }, control, hint, jump)
  return withPending(host, data => {
    host.refreshName = () => host.updatePending({ ...data })
    const choices = spaces.map(({ id, name }) => {
      const n = data.applications?.[id]
      return [id, n && id !== selected.id ? name + ' · ' + t`${n} 项待处理` : name]
    })
    const next = JSON.stringify(choices)
    if (signature === next) return
    signature = next
    control.setChoices(choices, selected.id)
    const other = spaces.find(s => s.id !== selected.id && data.applications?.[s.id])
    jump.replaceChildren()
    if (other) {
      const n = data.applications[other.id]
      jump.append(button([e('span', {}, other.name), t`${n} 项待处理`, icon('chevronRight')],
        () => open('space-requests', other.id), { title: other.name }))
    }
  })
}

function pageTabs(entry, active, open, space) {
  const tabs = e('div', { class: 'settings-tabs', role: 'tablist', 'aria-label': entry.name })
  for (const [key, label] of entry.pages) {
    tabs.append(button([label, pendingMarker([key], true, space)], () => key !== active && open(key),
      { role: 'tab', 'aria-selected': String(key === active), tabindex: key === active ? 0 : -1, 'data-tab': key }))
  }
  tabs.addEventListener('keydown', event => {
    const direction = { ArrowLeft: -1, ArrowRight: 1 }[event.key]
    if (!direction && !['Home', 'End'].includes(event.key)) return
    event.preventDefault()
    const buttons = [...tabs.children]
    const i = buttons.indexOf(event.target)
    const next = direction ? (i + direction + buttons.length) % buttons.length : event.key === 'Home' ? 0 : buttons.length - 1
    buttons[next].click()
  })
  return tabs
}

export function settingsShell({ key, admin, spaces, current, visit, back }) {
  const { scopes, about } = settingsCatalog(admin, spaces.length)
  const home = key === 'home'
  const direct = managedApplication()
  const section = resolvePage(key, admin, direct)
  const matches = entry => entry.pages.some(([page]) => page === section)
  const requested = Number(new URL(location.href).searchParams.get('settingsSpace'))
  // An explicit link may refer to a space that the user no longer manages.
  // Never display another space's editable settings for that link.
  const missing = !home && !direct && requested && !spaces.some(space => space.id === requested)
  const scope = scopes.find(item => !(missing && item.id === 'space') && item.entries.some(matches)) || scopes[0]
  const entry = matches(about) ? about : scope.entries.find(matches) || scope.entries[0]
  const active = matches(entry) ? section : entry.pages[0][0]
  const chosen = direct?.spaceId || (home && route().menuSpace) || requested || current
  let selected = spaces.find(space => space.id === chosen) || spaces[0]
  const scoped = scope.id === 'space' && entry !== about
  let menu = scope
  const nav = e('nav', { class: 'settings-nav', 'aria-label': t('设置导航') })
  const search = e('input', { type: 'search', placeholder: t('搜索设置'), 'aria-label': t('搜索设置'), autocomplete: 'off' })
  const switcher = e('div', { class: 'settings-scopes', role: 'group', 'aria-label': t('设置范围') })
  const picker = e('div', { class: 'settings-picker' })
  const sidebar = e('aside', { class: 'settings-sidebar' },
    button([icon('back'), t('返回 Knovia')], back, { class: 'settings-return has-icon' }),
    e('h1', { class: 'settings-name', tabindex: -1 }, t('设置')),
    scopes.length > 1 ? switcher : null, e('label', { class: 'settings-search' }, icon('search'), search), picker, nav)
  const main = e('main', { class: 'settings-main', 'aria-label': t('设置') })
  const node = e('div', { class: 'settings-layout', 'data-settings-home': home, 'data-active': active,
    'data-scope': scoped ? 'space' : entry === about ? 'about' : scope.id }, sidebar, main)

  function open(page, space = selected?.id) {
    if (home && compactSettings()) {
      write('replaceState', location.href, { ...route(), menuSection: page, menuSpace: space })
    }
    const inSpace = scopes.find(item => item.id === 'space')?.entries.some(item => item.pages.some(([id]) => id === page))
    return visit(page, 0, inSpace ? space : undefined)
  }
  async function changeSpace(id) {
    if (home && compactSettings()) {
      selected = spaces.find(space => space.id === id)
      write('replaceState', location.href, { ...route(), menuSpace: id })
      showMenu()
      return true
    }
    // Retain the previous space and its form if the next space cannot load.
    if (view.querySelector('[data-saving]')) return false
    main.inert = true
    try {
      const initial = ['managed', 'space-members', 'space-requests', 'space-permissions'].includes(active)
        ? await api('/api/spaces/' + id + '/settings') : undefined
      if (!node.isConnected) return false
      await visit(active, 0, id, initial)
      return true
    } finally { main.inert = false }
  }
  for (const item of scopes) {
    const keys = item.id === 'space' ? ['space'] : item.entries.flatMap(group => group.pages.map(([id]) => id))
    switcher.append(button([item.label, pendingMarker(keys)], () => {
      if (!(home && compactSettings()) && item !== scope) return open(item.entries[0].pages[0][0])
      menu = item
      search.value = ''
      showMenu()
    }, { 'data-scope': item.id, 'aria-label': item.label }))
  }
  function showMenu() {
    const query = search.value.trim().toLowerCase()
    const compactHome = home && compactSettings()
    for (const item of switcher.children) item.setAttribute('aria-pressed', String(item.dataset.scope === menu.id && !query))
    picker.replaceChildren()
    if (!query && menu.id === 'space' && selected && !direct) picker.append(spacePicker(spaces, selected, changeSpace, open))
    nav.replaceChildren()
    const groups = new Map()
    function add(group, item, page, name, keys) {
      if (!groups.has(group)) {
        const container = e('section', { 'aria-label': group }, group ? e('h2', {}, group) : null)
        groups.set(group, container)
        nav.append(container)
      }
      const visibleTabs = entry === item && !compactHome && !direct && item.pages.length > 1
      groups.get(group).append(button([icon(item.glyph), e('span', {}, name),
        visibleTabs && !query ? null : pendingMarker(keys, false, selected?.id), icon('chevronRight')],
      () => open(page), { 'data-section': page, 'data-pages': keys.join(' '), 'aria-label': name, title: item.description }))
    }
    for (const group of query ? scopes : [menu]) {
      for (const item of group.entries) {
        if (!query) {
          const page = item === entry && !direct ? active : item.pages[0][0]
          add(item.group, item, page, item.name, item.pages.map(([id]) => id))
          continue
        }
        for (const [page, label, words] of item.pages) {
          const text = [group.label, item.group, item.name, item.keywords, label, words, item.pages.length === 1 ? item.description : ''].join(' ').toLowerCase()
          if (query.split(/\s+/).every(word => text.includes(word))) add(group.label, item, page, label, [page])
        }
      }
    }
    if (!query || (about.name + about.description).toLowerCase().includes(query)) add('', about, 'licenses', about.name, [])
    if (!nav.childElementCount) nav.append(e('p', { role: 'status' }, t('没有匹配的设置')))
    markCurrent(node)
  }
  search.addEventListener('input', showMenu)
  search.addEventListener('keydown', event => {
    if (event.isComposing || !search.value) return
    if (event.key === 'Enter') nav.querySelector('button')?.click()
    if (event.key === 'Escape') { search.value = ''; showMenu() }
  })
  showMenu()

  const view = e('div', { class: 'settings-view' })
  const multi = entry.pages.length > 1 && !direct
  main.append(button([icon('back'), direct ? t('返回 Knovia') : t('设置首页')], direct ? back : () => visit('home'),
    { class: 'settings-home-back has-icon', 'aria-label': direct ? t('返回 Knovia') : t('返回设置首页') }),
    e('div', { class: 'settings-context' }, t('设置'), entry === about ? null : [e('span', {}, '/'), scope.label],
      scoped ? [e('span', {}, '/'), e('strong', { 'data-current-space': true }, selected.name)] : null),
    e('header', { class: 'settings-summary' },
      scoped && !direct ? spacePicker(spaces, selected, changeSpace, open) : null,
      e('h1', {}, direct ? t('加入空间申请') : entry.name), e('p', {}, entry.description),
      multi ? pageTabs(entry, active, open, selected?.id) : null), view)
  if (!home && !direct && active !== section) {
    view.before(e('p', { role: 'alert', class: 'workspace-settings-error' },
      t('该设置不可用或你没有访问权限，已返回个人资料。')))
  }
  return { node, view, section: active, label: entry.name, space: scoped ? selected : null }
}
