import './style.css'
import 'katex/dist/katex.min.css'
import { $, api, appPath, basePath, button, closeFloatingPanel, dialog, documentPath, downloadFile, element as e, field, form, htmlView, iconButton, input, menuGroup, notice, popoverMenu, run } from './dom.js'
import { activateDrawerPane, closeDrawerPane, openDrawerPane } from './page-drawer.js'
import { select } from './select.js'
import { editorToolbar, mountEditor, renderBlocks } from './editor.js'
import { showVersionHistory } from './history.js'
import { attachmentDownloadURL, handleAttachmentClick, showAttachments } from './attachments.js'
import { showCommentsPanel } from './comments.js'
import './comments.css'
import { icon } from './icons.js'
import { mountSource } from './source.js'
import { showAdminSettings } from './admin-settings.js'
import { settingsPanel, settingsShell } from './settings.js'
import { showDocumentSearch } from './search.js'
import { reviewOverview } from './review-overview.js'
import { pagePerson, pageWordCount, showPageDetails } from './page-details.js'
import { saveWithPermissionPreview, showPagePermissions } from './permission-ui.js'
import { editReviewPolicy, publishedReviewBanner, showPageReview } from './page-review.js'
import { showReviewRecords } from './review-records.js'
import { isLocalDraftKey, migrateBrowserStorage, readLastSpace, saveLastSpace } from './local-storage.js'
import { notificationButton, refreshNotifications, renderNotificationPreferences, watchNotifications } from './notifications.js'
import './workspace.css'
import { managePageShare, openPublicPage, receivedShareInvitations, showReceivedShareInvitations, showShareInvitation, spaceShares } from './external-shares.js'
import { pageShareBadge, watchPageShareStatus } from './page-share-badge.js'
import { configurePageLinkOrigin } from './page-link-routes.js'
import { configureWebsitePreviews, renderWebsitePreviews } from './website-previews.js'

const app = $('#app')
migrateBrowserStorage(localStorage)
const state = { user: null, version: '', canCreateSpace: true, spaces: [], space: 0, pages: [], favorites: [], page: null, controller: null, trash: false, route: 0, navigation: 0, readOnly: true, sidebarCollapsed: false, comments: [], source: null }
const expandedPages = new Set()
const mailLinkKeys = ['register', 'invite', 'reset']
let profile = { jobTitle: '', bio: '', hasAvatar: false }
let avatarRevision = 0
let preferences = { theme: localStorage.getItem('knovia-theme') || 'system', fullWidth: true, editMode: false, toolbar: false }
let dismissedOutline = 0
const brand = version => e('div', { class: 'brand' },
  e('img', { class: 'brand-mark', src: appPath('/assets/knovia-192.png'), alt: '', width: 34, height: 34 }),
  e('span', { class: 'brand-name' }, e('strong', {}, 'Knovia'),
    version ? e('small', { class: 'brand-version' }, `版本 ${version}`) : null))
const time = unix => new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' }).format(new Date(unix * 1000))
const put = (path, body, method = 'POST') => api(path, { method, body })
const pageAPI = (page, operation = '') => `/api/pages/${page.id}${operation}`
const pageURL = id => appPath(`/?page=${id}`)
const patch = (page, values) => put(pageAPI(page), values, 'PATCH')

function content(html) {
  const root = htmlView(html)
  for (const link of root.querySelectorAll('a[href]')) {
    const href = attachmentDownloadURL(link.getAttribute('href'))
    if (href) {
      link.removeAttribute('download')
      link.after(e('a', { class: 'attachment-download', href, download: true, 'aria-label': '下载附件' }, '下载'))
    }
  }
  root.addEventListener('click', handleAttachmentClick)
  renderBlocks(root)
  renderWebsitePreviews(root)
  return root
}

async function boot() {
  if (documentPath(location.pathname).startsWith('/share/')) {
    await openPublicPage(app, documentPath(location.pathname), brand)
    return
  }
  const session = await api('/api/session')
  const links = new URLSearchParams(location.hash.slice(1))
  if (!session.user.id || (session.ready && mailLinkKeys.some(key => links.get(key)))) {
    auth(session, links)
    return
  }
  configurePageLinkOrigin(session.siteOrigin)
  state.user = session.user
  state.version = session.version
  state.canCreateSpace = session.canCreateSpace ?? true
  const [savedPreferences, details] = await Promise.all([
    api('/api/account/preferences').catch(() => null),
    api('/api/account/details').catch(() => null),
  ])
  if (details) profile = details
  if (savedPreferences) {
    preferences = savedPreferences
    configureWebsitePreviews(preferences.linkPreviews)
    setTheme()
  }
  state.readOnly = !preferences.editMode
  await loadWorkspaceURL(new URL(location.href))
  watchNotifications()
  watchPageShareStatus()
  window.addEventListener('popstate', () => run(async () => {
    const navigation = ++state.navigation
    const url = new URL(location.href)
    const canLeave = await leaveSource()
    if (navigation !== state.navigation) return
    if (!canLeave) {
      history.pushState(null, '', workspaceURL(state.page?.id, state.space, state.trash))
      return
    }
    state.readOnly = !preferences.editMode
    return loadWorkspaceURL(url)
  }))
  window.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !event.defaultPrevented && !$('dialog[open], .insert-menu, .action-popover')) {
      $('.workspace.mobile-nav-open .mobile-nav-toggle')?.click()
    }
    if ($('.settings-layout') || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k' || $('dialog[open]:not(.side-panel), .insert-menu, .action-popover')) return
    event.preventDefault()
    run(() => showSearch(''))
  })
}

function auth({ ready, signupEnabled }, links) {
  const token = links.get('register')
  const invite = links.get('invite')
  const reset = links.get('reset')
  const forgot = ready && new URLSearchParams(location.search).get('forgot') === '1'
  const loginLink = e('a', { href: appPath('/') }, '返回登录')
  const signupURL = appPath('/?register=1')
  const signup = signupEnabled && new URLSearchParams(location.search).get('register') === '1'
  const email = field('邮箱', input('email', { type: 'email', required: true, autocomplete: 'username' }))
  const name = accountNameField()
  const password = field('密码', input('password', { type: 'password', required: true, autocomplete: ready ? 'current-password' : 'new-password' }))
  const panel = e('div')
  function show(title, body, link) {
    panel.replaceChildren(e('h2', {}, title), body, link ? e('p', { class: 'auth-link' }, link) : '')
  }
  function registrationForm(title, verification) {
    const codeField = verification.email ? field('邮箱验证码', input('code', {
      required: true, inputmode: 'numeric', autocomplete: 'one-time-code', pattern: '[0-9]{6}', maxlength: 6,
    })) : null
    show(title, form(async ({ code, name, password, confirmPassword }) => {
      confirmPasswordMatch(password, confirmPassword)
      await put('/api/signup/verify', { ...verification, code, name, password })
      history.replaceState(null, '', appPath('/'))
      show('注册完成', e('p', {}, '邮箱已验证，可以登录 Knovia。'), loginLink)
    }, [verification.email ? e('p', {}, '如果 ', e('strong', {}, verification.email), ' 可以注册，你将收到验证邮件。验证码十分钟内有效。') : null,
      codeField, name, ...newPasswordFields()], '创建账号'),
    signupEnabled ? e('a', { href: signupURL }, '重新申请验证邮件') : loginLink)
  }
  function complete(title, message) {
    history.replaceState(null, '', appPath('/'))
    show(title, e('p', {}, message), loginLink)
  }

  if (ready && invite) {
    show('接受邀请', form(async ({ name, password, confirmPassword }) => {
      confirmPasswordMatch(password, confirmPassword)
      await put('/api/account/invitation', { token: invite, name, password })
      complete('已加入工作区', '账号已创建，请使用受邀邮箱登录。')
    }, [name, ...newPasswordFields()], '加入工作区'), loginLink)
  } else if (ready && reset) {
    show('设置新密码', form(async ({ password, confirmPassword }) => {
      confirmPasswordMatch(password, confirmPassword)
      await put('/api/account/reset', { token: reset, password })
      complete('密码已重置', '请使用新密码登录。')
    }, newPasswordFields(), '保存新密码'), loginLink)
  } else if (forgot) {
    show('忘记密码', form(async ({ email }) => {
      await put('/api/account/reset/request', { email })
      complete('请查收邮件', '如果该邮箱可以重置密码，你将收到一封含重置链接的邮件。')
    }, [email], '发送重置邮件'), loginLink)
  } else if (token && ready) {
    registrationForm('完成注册', { token })
  } else if (signup) {
    show('注册 Knovia', form(async ({ email }) => {
      await put('/api/signup', { email })
      registrationForm('请查收邮件', { email })
    }, [email], '发送验证邮件'), loginLink)
  } else {
    show(ready ? '登录 Knovia' : '创建工作区', form(async values => {
      await put(ready ? '/api/login' : '/api/setup', values)
      location.reload()
    }, ready ? [email, password] : [name, email, password], ready ? '登录' : '创建管理员账号'),
    ready ? e('span', { class: 'auth-links' },
      e('a', { href: appPath('/?forgot=1') }, '忘记密码'),
      signupEnabled ? e('a', { href: signupURL }, '注册账号') : null) : null)
  }
  app.replaceChildren(e('main', { class: 'auth-layout' },
    e('section', { class: 'auth-intro' }, brand(),
      e('div', { class: 'auth-heading' }, e('h1', {}, '把团队知识', e('br'), '写在一起。'),
        e('p', {}, '一个共享空间，用来写文档、找资料和记录讨论。'))),
    e('section', { class: 'auth-panel' }, panel)))
}

function accountNameField(value = '') {
  return field('姓名', input('name', { required: true, maxlength: 100, autocomplete: 'name', value }))
}

function newPasswordFields() {
  const attrs = { type: 'password', required: true, autocomplete: 'new-password' }
  return [field('新密码', input('password', attrs)), field('确认密码', input('confirmPassword', attrs)),
    e('small', { class: 'password-hint' }, '密码长度为 10–72 字节。')]
}

function confirmPasswordMatch(password, confirmation) {
  if (password !== confirmation) throw new Error('两次输入的密码不一致')
}

async function leaveSource() {
  const source = state.source
  if (!source) return true
  if (!(await source.prepareLeave())) return false
  if (state.source === source) {
    source.destroy()
    state.source = null
  }
  return !state.source
}

async function flushEditor() {
  if (!(await leaveSource())) return false
  const controller = state.controller
  if (controller) {
    await controller.waitForUploads()
    await controller.sync()
    controller.close()
    if (state.controller === controller) state.controller = null
  }
  return true
}

function loadWorkspaceURL(url) {
  const page = Number(url.searchParams.get('page'))
  const space = Number(url.searchParams.get('space'))
  state.trash = url.searchParams.get('trash') === '1'
  const remembered = !page && !space && !state.trash ? readLastSpace(localStorage, basePath, state.user.id) : 0
  return loadWorkspace(page, space || remembered)
}

async function loadSpaceContents(space, trash) {
  return space ? Promise.all([
    api(`/api/pages?space=${space}&trash=${trash ? 1 : 0}`),
    api(`/api/favorites?space=${space}`),
  ]) : [[], []]
}

async function loadWorkspace(id = 0, requestedSpace = 0) {
  const route = ++state.route
  const trash = state.trash
  if (!(await leaveSource()) || route !== state.route) return
  await state.controller?.sync()
  if (route !== state.route) return
  let spaces = await api('/api/spaces')
  const page = id ? await api(`/api/pages/${id}`) : null
  const comments = page && !page.deleted ? await api(pageAPI(page, '/comments')) : []
  const chooseSpace = () => page?.space || spaces.find(item => item.id === requestedSpace)?.id ||
    spaces.find(item => item.id === state.space)?.id || spaces[0]?.id || 0
  let space = chooseSpace()
  let contents
  try {
    contents = await loadSpaceContents(space, trash)
  } catch (error) {
    if (route !== state.route) return
    if (page || error.status !== 404) throw error
    spaces = await api('/api/spaces')
    if (route !== state.route) return
    if (spaces.some(item => item.id === space)) throw error
    space = chooseSpace()
    contents = await loadSpaceContents(space, trash)
  }
  if (route !== state.route || !(await flushEditor()) || route !== state.route) return
  const [pages, favorites] = contents
  if (page?.id !== state.page?.id) dismissedOutline = 0
  Object.assign(state, { spaces, space, pages, favorites, page, comments })
  if (space) saveLastSpace(localStorage, basePath, state.user.id, space)
  for (const ancestor of ancestors(page, pages)) expandedPages.add(ancestor.id)
  renderWorkspace()
}

function workspaceURL(id, space, trash) {
  const params = new URLSearchParams()
  if (id) params.set('page', id)
  else if (space) params.set('space', space)
  if (trash) params.set('trash', '1')
  return appPath(params.size ? `/?${params}` : '/')
}

async function visit(id, space = 0, trash = false) {
  const navigation = ++state.navigation
  if (!(await leaveSource()) || navigation !== state.navigation) return
  state.readOnly = !preferences.editMode
  state.trash = trash
  history.pushState(null, '', workspaceURL(id, space, trash))
  return loadWorkspace(id, space)
}

function ancestors(page, pages = state.pages) {
  const byID = new Map(pages.map(item => [item.id, item]))
  const chain = []
  const visiblePage = byID.get(page?.id)
  for (let parent = byID.get(visiblePage?.parent); parent; parent = byID.get(parent.parent)) {
    chain.unshift(parent)
  }
  return chain
}

function pageTree() {
  const rows = new Map()
  const pagesByID = new Map(state.pages.map(page => [page.id, page]))
  const writable = !state.trash && state.spaces.find(item => item.id === state.space)?.writable
  const dragType = 'application/x-knovia-page'
  let moving
  let indicator
  for (const page of state.pages) {
    const parent = pagesByID.has(page.parent) ? page.parent : 0
    if (!rows.has(parent)) rows.set(parent, [])
    rows.get(parent).push(page)
  }

  function clearIndicator() {
    if (!indicator) return
    indicator.removeAttribute('data-drop-placement')
    indicator.style.removeProperty('--tree-drop-indent')
    indicator = undefined
  }

  function showIndicator(row, placement, indent) {
    if (indicator !== row) clearIndicator()
    row.dataset.dropPlacement = placement
    row.style.setProperty('--tree-drop-indent', `${indent + 29}px`)
    indicator = row
  }

  function resetDrag() {
    moving = undefined
    clearIndicator()
  }

  function dropTarget(event, row, page) {
    if (!moving || !event.dataTransfer.types.includes(dragType) || moving.id === page.id) return null
    const bounds = row.getBoundingClientRect()
    const relative = (event.clientY - bounds.top) / bounds.height
    const placement = relative < 0.25 ? 'before' : relative > 0.75 ? 'after' : 'inside'
    const parent = placement === 'inside' ? page.id : page.parent
    if (parent && !pagesByID.get(parent)?.writable) return null
    for (let ancestor = pagesByID.get(parent); ancestor; ancestor = pagesByID.get(ancestor.parent)) {
      if (ancestor.id === moving.id) return null
    }
    return { placement, parent }
  }

  function branch(parent, level = 0) {
    return (rows.get(parent) || []).map(page => {
      const current = page.id === state.page?.id
      const link = button(page.title, () => visit(page.id, 0, state.trash), { class: current ? 'active tree-link' : 'tree-link', title: page.title })
      if (current) link.setAttribute('aria-current', 'page')
      const folder = rows.has(page.id)
      const toggle = folder ? button(icon('chevron'), () => {
        if (expandedPages.has(page.id)) expandedPages.delete(page.id)
        else expandedPages.add(page.id)
        const expanded = expandedPages.has(page.id)
        toggle.setAttribute('aria-expanded', String(expanded))
        children.hidden = !expanded
      }, { class: 'tree-toggle', 'aria-label': `${page.title}的子页面`, 'aria-expanded': String(expandedPages.has(page.id)) })
        : e('span', { class: 'tree-toggle', 'aria-hidden': 'true' }, icon('file'))
      const add = !state.trash && page.writable ? button('+', () => createPage(page.id), { class: 'tree-add', 'aria-label': `在${page.title}下新建子页面` }) : null
      const actions = !state.trash ? iconButton('more', `${page.title}的页面操作`, () => {
        popoverMenu(actions, '侧栏页面操作', [button('导出页面', () => exportMenu(page, true))])
      }, { class: 'tree-actions icon-button', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }) : null
      const indent = Math.min(level, 10) * 14
      const row = e('div', { class: 'tree-row', draggable: String(Boolean(writable && page.writable)), style: `padding-left:${indent}px` }, toggle, link, actions, add)
      const children = folder ? e('div', { hidden: !expandedPages.has(page.id) }, branch(page.id, level + 1)) : null
      row.addEventListener('dragstart', event => {
        if (!row.draggable) {
          event.preventDefault()
          return
        }
        moving = page
        event.dataTransfer.effectAllowed = 'move'
        event.dataTransfer.setData(dragType, String(page.id))
      })
      row.addEventListener('dragend', resetDrag)
      row.addEventListener('dragover', event => {
        const target = dropTarget(event, row, page)
        if (!target) {
          clearIndicator()
          return
        }
        event.preventDefault()
        event.dataTransfer.dropEffect = 'move'
        const lastChild = target.placement === 'after' && children && !children.hidden
          ? [...children.querySelectorAll('.tree-row')].findLast(child => !child.closest('[hidden]')) : null
        showIndicator(lastChild || row, target.placement, indent)
      })
      row.addEventListener('drop', event => {
        const target = dropTarget(event, row, page)
        const source = moving
        resetDrag()
        if (!target) return
        event.preventDefault()
        if (event.dataTransfer.getData(dragType) !== String(source.id)) return
        const { placement, parent } = target
        const values = placement === 'inside' ? { sort: Date.now() } : { [placement]: page.id }
        run(async () => {
          if (source.parent === parent) await patch(source, values)
          else {
            const destination = parent ? pagesByID.get(parent)?.title : state.spaces.find(space => space.id === state.space)?.name
            if (!await moveWithPermissionPreview(source, { ...values, parent }, destination)) return
          }
          if (parent) expandedPages.add(parent)
          await loadWorkspace(state.page?.id)
        })
      })
      return [row, children]
    })
  }
  const tree = e('nav', { class: 'page-tree', tabindex: 0, 'aria-label': state.trash ? '回收站' : '页面树' }, branch(0))
  tree.addEventListener('dragover', event => {
    if (!event.target.closest('.tree-row')) clearIndicator()
  })
  tree.addEventListener('dragleave', event => {
    if (!tree.contains(event.relatedTarget)) clearIndicator()
  })
  return tree
}

function renderWorkspace() {
  closeFloatingPanel()
  const settings = new URLSearchParams(location.search).get('settings')
  if (settings) return renderSettings(settings)
  const space = state.spaces.find(item => item.id === state.space)
  const spacePicker = select('space', state.spaces.map(item => [item.id, item.name]), { 'aria-label': '选择空间' })
  spacePicker.value = String(state.space)
  spacePicker.addEventListener('change', () => run(() => visit(0, Number(spacePicker.value))))
  const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘ K' : 'Ctrl K'
  const sidebarBrand = e('div', { class: 'sidebar-brand' }, brand(state.version))
  const overview = space ? button([icon('home'), '空间概览'], () => visit(0, space.id), {
    class: 'sidebar-item has-icon', 'aria-current': !state.page && !state.trash ? 'page' : null,
  }) : null
  const search = button([icon('search'), e('span', {}, '搜索文档'), e('kbd', { 'aria-hidden': 'true' }, shortcut)],
    () => showSearch(''), { class: 'sidebar-item workspace-search', 'aria-keyshortcuts': 'Control+K Meta+K', 'aria-haspopup': 'dialog' })
  const mainNav = e('nav', { class: 'sidebar-primary', 'aria-label': 'Knovia 菜单' }, search, overview,
    button([icon('settings'), '设置'], () => showSettings('profile'), { class: 'sidebar-item has-icon' }))
  const spaceMenu = space ? iconButton('more', '空间菜单', () => showSpaceMenu(space, spaceMenu),
    { class: 'icon-button space-menu-trigger', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }) : null
  const side = e('aside', { class: 'sidebar', id: 'workspace-sidebar' },
    e('div', { class: 'sidebar-top' }, sidebarBrand, mainNav),
    e('div', { class: 'space-picker' }, e('span', { class: 'space-picker-icon' }, icon('folder')),
      spacePicker, spaceMenu, state.canCreateSpace ? iconButton('plus', '新建空间', createSpace) : null),
    e('div', { class: 'sidebar-label' }, state.trash ? '回收站' : '文档',
      space?.writable && !state.trash ? iconButton('plus', '新建页面', () => createPage()) : null),
    pageTree(),
    e('footer', { class: 'sidebar-footer' },
      notificationButton(openNotification, showReceivedShareInvitations),
      button([avatar('sidebar-avatar'),
        e('span', { class: 'sidebar-account-name' }, state.user.name), icon('more')],
      () => showSettings('profile'), { class: 'account', title: '个人资料' })))
  const body = e('main', { class: 'workspace-main' })
  const toggle = iconButton('panelOpen', '导航', () => toggleSidebar(!workspace.classList.contains('mobile-nav-open')),
    { class: 'mobile-nav-toggle icon-button', 'aria-expanded': 'false', 'aria-controls': side.id })
  const desktopToggle = iconButton(state.sidebarCollapsed ? 'panelOpen' : 'panelClose', state.sidebarCollapsed ? '展开导航' : '收起导航', () => {
    state.sidebarCollapsed = !state.sidebarCollapsed
    workspace.classList.toggle('sidebar-collapsed', state.sidebarCollapsed)
    const label = state.sidebarCollapsed ? '展开导航' : '收起导航'
    desktopToggle.replaceChildren(icon(state.sidebarCollapsed ? 'panelOpen' : 'panelClose'))
    desktopToggle.setAttribute('aria-label', label)
    desktopToggle.title = label
    desktopToggle.setAttribute('aria-expanded', String(!state.sidebarCollapsed))
    placeDesktopToggle()
    desktopToggle.focus({ preventScroll: true })
  }, { class: 'desktop-nav-toggle icon-button', 'aria-expanded': String(!state.sidebarCollapsed), 'aria-controls': side.id })
  const navigationControls = e('div', { class: 'workspace-nav-controls' }, toggle)
  function placeDesktopToggle() {
    const parent = state.sidebarCollapsed ? navigationControls : sidebarBrand
    parent.append(desktopToggle)
  }
  placeDesktopToggle()
  const backdrop = button('', () => toggleSidebar(false), { class: 'mobile-nav-backdrop', 'aria-label': '关闭导航', tabindex: -1 })
  const workspace = e('div', { class: state.sidebarCollapsed ? 'workspace sidebar-collapsed' : 'workspace' }, side, body, backdrop)
  function toggleSidebar(open) {
    workspace.classList.toggle('mobile-nav-open', open)
    toggle.setAttribute('aria-expanded', String(open))
    if (open) (space ? spacePicker : search).focus()
    else toggle.focus()
  }
  body.append(navigationControls)
  app.replaceChildren(workspace)
  void refreshNotifications()
  if (state.page) {
    renderPage(body, state.page, space)
    $('.breadcrumbs', body).prepend(navigationControls)
  } else renderOverview(body, space)
}

function showSpaceMenu(space, trigger) {
  popoverMenu(trigger, '空间菜单', [
    space.manageable && !state.trash ? button([icon('settings'), '空间设置'], () => showSettings('spaces')) : null,
    space.writable && !state.trash ? button('导入文件', () => importDialog(space.id)) : null,
    !state.trash ? button('导出空间', () => exportSpaceMenu(space)) : null,
    state.trash ? button([icon('home'), '返回页面'], () => visit(0, space.id))
      : button('回收站', () => visit(0, space.id, true)),
  ], 'end')?.classList.add('space-actions-menu')
}

function exportSpaceMenu(space) {
  dialog('导出空间', e('div', { class: 'menu' },
    e('a', { href: appPath(`/api/spaces/${space.id}/export`) }, 'HTML ZIP'),
    e('a', { href: appPath(`/api/spaces/${space.id}/export?format=markdown`) }, 'Markdown ZIP')))
}

function renderOverview(host, space) {
  document.title = space?.name ? `${space.name} · Knovia` : 'Knovia'
  const byRecent = [...state.pages].sort((a, b) => b.updated - a.updated || b.id - a.id)
  const updated = page => e('time', { datetime: new Date(page.updated * 1000).toISOString() }, time(page.updated))
  const pageList = (heading, pages, fallback) => e('section', { class: 'overview-list', 'aria-label': heading },
    e('h2', {}, icon(heading === '收藏' ? 'star' : 'clock'), heading), pages.length ? e('ul', {}, pages.map(page => e('li', {},
      button([icon('file'), e('span', {}, page.title)], () => visit(page.id)),
      updated(page)))) : e('p', {}, fallback))
  const trashList = () => e('section', { class: 'overview-list trash-list', 'aria-label': '已删除页面' },
    byRecent.length ? e('ul', {}, byRecent.map(page => e('li', {},
      e('div', { class: 'trash-page' }, button([icon('file'), e('span', {}, page.title)], () => visit(page.id, 0, true)),
        e('small', { title: page.originalPath }, page.originalPath)),
      updated(page),
      space.writable ? iconButton('trash', `永久删除 ${page.title}`, () => confirmTrashDeletion(space, page)) : null))) :
      e('p', {}, '回收站为空。'))
  const options = space && state.user.admin && !state.trash ? iconButton('more', '空间操作', () => popoverMenu(options,
    '空间操作', [button('删除空间', () => confirmSpaceDeletion(space))], 'end'),
  { 'aria-haspopup': 'menu', 'aria-expanded': 'false' }) : null
  const create = !state.trash && (space?.writable
    ? button([icon('plus'), '新建页面'], () => createPage(), { class: 'primary has-icon' })
    : !space && state.canCreateSpace ? button([icon('plus'), '新建空间'], createSpace, { class: 'primary has-icon' }) : null)
  host.append(e('section', { class: 'space-dashboard' },
    e('header', { class: 'space-dashboard-header' }, e('div', { class: 'space-heading' },
      e('span', { class: 'space-symbol' }, icon(state.trash ? 'trash' : 'folder')),
      e('h1', {}, state.trash ? '回收站' : space?.name || '工作区')),
    e('div', { class: 'actions' }, create || null, options,
      state.trash && space?.writable && byRecent.length
        ? button([icon('trash'), '清空回收站'], () => confirmTrashDeletion(space), { class: 'has-icon' })
        : null)),
    space ? e('div', { class: 'overview-grid' },
      state.trash ? null : reviewOverview(space, async item => {
        await visit(item.pageId, space.id)
        const page = state.page
        if (page?.id === item.pageId) {
          await showPageReview(page, state.user, { ...pageReviewOptions(page), draftId: item.draftId })
        }
      }),
      state.trash ? trashList() : pageList('最近更新', byRecent.slice(0, 12), '这个空间还没有页面。'),
      state.trash ? null : spaceShares(space),
      state.trash ? null : receivedShareInvitations(space),
      state.trash ? null : pageList('收藏', state.favorites, '此空间暂无收藏的页面。')) :
      e('p', { class: 'overview-empty' }, '暂无可访问的空间。')))
}

function confirmTrashDeletion(space, page) {
  const path = page ? pageAPI(page) : `/api/spaces/${space.id}/trash`
  const confirm = button(page ? '永久删除' : '清空回收站', async () => {
    if (confirm.disabled) return
    confirm.disabled = true
    try {
      await put(path, undefined, 'DELETE')
      modal.close()
      await visit(0, space.id, true)
      notice(page ? '页面已永久删除' : '回收站已清空')
    } finally {
      confirm.disabled = false
    }
  }, { class: 'primary' })
  const modal = dialog(page ? '永久删除页面' : '清空回收站', e('div', { class: 'destructive-dialog' },
    e('p', {}, page ? `将永久删除「${page.title}」及其回收站内的子页面。` : `将永久删除「${space.name}」回收站内的所有页面。`),
    e('div', { class: 'actions end-actions' }, button('取消', () => modal.close()), confirm)))
  return modal
}

function confirmSpaceDeletion(space, { request, onDeleted, onRefresh, openPanel = dialog } = {}) {
  const path = `/api/spaces/${space.id}`
  const details = e('div')
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  const refresh = button('刷新申请状态', loadRequest, { hidden: true })
  const confirm = button('确认删除空间', async () => {
    if (confirm.disabled) return
    const currentSpace = state.space === space.id
    if (currentSpace && state.source && !(await state.source.prepareLeave())) return
    confirm.disabled = true
    error.textContent = ''
    try {
      const url = request ? `${path}?deletionRequest=${request.id}` : path
      await put(url, undefined, 'DELETE')
    } catch (failure) {
      const stale = failure.status === 409 || failure.status === 404
      error.textContent = stale ? '删除申请或空间状态已变更，请刷新后再操作。' : failure.message
      refresh.hidden = !stale
      confirm.disabled = stale
      return
    }

    modal.close()
    await onDeleted?.()
    if (currentSpace) {
      state.source?.destroy()
      state.source = null
      state.trash = false
      const url = new URL(location.href)
      if (url.searchParams.has('settings')) {
        url.searchParams.delete('page')
        url.searchParams.delete('space')
        url.searchParams.delete('trash')
        history.replaceState(null, '', url)
        await loadWorkspace()
      } else {
        await visit(0)
      }
    } else {
      state.spaces = await api('/api/spaces')
      syncSidebarSpaces()
    }
    notice('空间已删除')
  }, { class: 'danger', disabled: true })
  const modal = openPanel('永久删除空间', e('div', { class: 'destructive-dialog' }, details, error,
    e('div', { class: 'actions end-actions' }, button('取消', () => modal.close()), refresh, confirm)))
  if (request) {
    const requestID = String(request.id)
    modal.addEventListener('close', () => {
      const url = new URL(location.href)
      if (url.searchParams.get('deletionRequest') !== requestID) return
      url.searchParams.delete('deletionRequest')
      history.replaceState(null, '', url)
    })
  }

  function render() {
    details.replaceChildren(e('p', {}, '将永久删除空间「', e('strong', {}, space.name), '」中的页面、回收站和历史。'))
    if (request) details.prepend(e('p', {}, `${request.requester} 于 ${time(request.requested_at)} 提交了删除申请。`))
    confirm.disabled = false
  }

  async function loadRequest() {
    refresh.hidden = true
    confirm.disabled = true
    error.textContent = ''
    try {
      if (onRefresh) {
        await onRefresh()
        modal.close()
        return
      }
      details.replaceChildren(e('p', { role: 'status' }, '正在检查删除申请…'))
      const settings = await api(`${path}/settings`)
      request = settings.spaceDeletions?.find(entry => entry.space_id === space.id) || null
      render()
    } catch (failure) {
      details.replaceChildren()
      error.textContent = failure.message
      refresh.hidden = false
    }
  }

  if (request === undefined) void loadRequest()
  else render()
  return modal
}

function createSpace() {
  const modal = dialog('新建空间', form(async values => {
    const space = await put('/api/spaces', { name: values.name, defaultRole: values.defaultRole })
    modal.close()
    await visit(0, space.id)
  }, [field('空间名称', input('name', { required: true })), field('页面默认权限', select('defaultRole', [['none', '不可查看'], ['view', '可查看'], ['edit', '可编辑']]))], '创建空间'))
}

async function createPage(parent = 0) {
  const page = await put('/api/pages', { space: state.space, parent, title: '未命名页面' })
  await visit(page.id)
  $('.page-title')?.select()
}

function avatarContent() {
  return profile.hasAvatar
    ? e('img', { src: appPath('/api/account/avatar?v=' + avatarRevision), alt: '' })
    : Array.from(state.user.name)[0] || '文'
}

function avatar(className) {
  return e('span', { class: className, 'aria-hidden': 'true' }, avatarContent())
}

function refreshAvatars() {
  for (const node of document.querySelectorAll('.account-avatar, .sidebar-avatar')) node.replaceChildren(avatarContent())
}

function renderProfile(host) {
  const name = accountNameField(state.user.name)
  const picture = avatar('account-avatar')
  const pictureInput = input('photo', { type: 'file', accept: 'image/png,image/jpeg', 'aria-label': '选择头像图片', required: true })
  async function saveAvatar(file) {
    profile = await put('/api/account/avatar', file, file ? 'PUT' : 'DELETE')
    avatarRevision++
    refreshAvatars()
    remove.hidden = !profile.hasAvatar
    notice(file ? '头像已更新' : '头像已移除')
  }
  const remove = button('移除头像', () => saveAvatar(), { hidden: !profile.hasAvatar })
  const identity = form(async ({ name, jobTitle, bio }) => {
    if (name.trim() !== state.user.name) {
      const { user } = await put('/api/account/profile', { name })
      state.user = user
      refreshAvatars()
    }
    profile = await put('/api/account/details', { jobTitle, bio }, 'PUT')
    notice('个人资料已保存')
  }, [name, field('登录邮箱', input('email', { type: 'email', readonly: true, value: state.user.email })),
    field('职位', input('jobTitle', { value: profile.jobTitle, maxlength: 100 })),
    field('简介', e('textarea', { name: 'bio', rows: 3, maxlength: 500 }, profile.bio))], '保存资料')
  const password = button([icon('key'), '修改密码'], () => changePassword(host), { class: 'has-icon' })
  host.append(e('section', { class: 'settings-panel', 'aria-label': '个人资料' }, e('h1', {}, '个人资料'),
    e('section', { class: 'settings-card', 'aria-label': '头像' }, e('h2', {}, '头像'),
      e('div', { class: 'profile-photo' }, picture, form(async (_values, data) => {
        await saveAvatar(data.get('photo'))
        pictureInput.value = ''
      }, [pictureInput], '上传头像'), remove)),
    e('section', { class: 'settings-card' }, e('h2', {}, '账号信息'), identity),
    receivedShareInvitations(),
    e('section', { class: 'settings-card settings-account-actions' }, e('h2', {}, '账号操作'),
      e('div', { class: 'actions' }, password, button([icon('download'), '导出本地草稿'], exportDrafts, { class: 'has-icon' }),
        button([icon('logout'), '退出登录'], async () => {
          await put('/api/logout')
          location.assign(appPath('/'))
        }, { class: 'has-icon' })))))
}

function renderPreferences(host) {
  const theme = select('theme', [['system', '跟随系统'], ['light', '浅色'], ['dark', '深色']])
  const width = select('width', [['full', '全宽'], ['center', '居中']])
  const mode = select('mode', [['read', '阅读'], ['edit', '编辑']])
  const toolbar = input('toolbar', { type: 'checkbox', checked: preferences.toolbar, 'aria-describedby': 'toolbar-preference-hint' })
  const outline = input('outline', { type: 'checkbox', checked: preferences.outline })
  const previews = input('linkPreviews', { type: 'checkbox', checked: preferences.linkPreviews, 'aria-describedby': 'preview-preference-hint' })
  theme.value = preferences.theme
  width.value = preferences.fullWidth ? 'full' : 'center'
  mode.value = preferences.editMode ? 'edit' : 'read'
  const status = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const settings = form(async values => {
    status.textContent = ''
    preferences = await put('/api/account/preferences', {
      theme: values.theme, fullWidth: values.width === 'full', editMode: values.mode === 'edit', toolbar: !!values.toolbar,
      outline: !!values.outline, linkPreviews: !!values.linkPreviews,
    }, 'PUT')
    localStorage.setItem('knovia-theme', preferences.theme)
    configureWebsitePreviews(preferences.linkPreviews)
    dismissedOutline = 0
    setTheme()
    status.textContent = '偏好设置已保存'
  }, [field('外观主题', theme), field('默认页面宽度', width), field('默认打开模式', mode),
    e('label', { class: 'check-line' }, toolbar, '编辑时固定工具栏'),
    e('small', { id: 'toolbar-preference-hint' }, '开启后，编辑正文和审阅草稿时，排版、链接和插入工具会固定在上方。关闭时，从正文右下角的「＋」或草稿顶栏的「插入」打开。'),
    e('label', { class: 'check-line' }, outline, '打开页面时自动展开右侧目录'),
    e('label', { class: 'check-line' }, previews, '阅读时显示外部链接预览'),
    e('small', { id: 'preview-preference-hint' }, '开启后，在正文链接下方显示网站标题、摘要和缩略图。此设置仅对你生效。'), status], '保存偏好')
  host.append(e('section', { class: 'settings-panel', 'aria-label': '偏好设置' }, e('h1', {}, '偏好设置'),
    e('section', { class: 'settings-card' }, e('h2', {}, '外观与编辑'), settings),
    renderNotificationPreferences(state.user.admin)))
}

function changePassword(host) {
  const error = e('p', { class: 'account-form-error', role: 'alert', hidden: true })
  const panel = settingsPanel(host, '修改密码', e('section', { class: 'settings-card' }, form(async ({ currentPassword, password, confirmPassword }) => {
    error.hidden = true
    try {
      confirmPasswordMatch(password, confirmPassword)
      await put('/api/account/password', { currentPassword, newPassword: password })
    } catch (failure) {
      error.textContent = failure.message
      error.hidden = false
      return
    }
    panel.close()
    notice('密码已修改')
  }, [field('当前密码', input('currentPassword', { type: 'password', required: true, autocomplete: 'current-password', autofocus: true })),
    ...newPasswordFields(), error], '保存新密码')))
}

function exportDrafts() {
  const drafts = []
  for (let i = 0; i < localStorage.length; i++) {
    const key = localStorage.key(i)
    if (isLocalDraftKey(key, basePath, state.user.id)) {
      try { drafts.push({ page: Number(key.split(':')[2]), ...JSON.parse(localStorage.getItem(key)) }) } catch { /* skip a malformed local entry */ }
    }
  }
  if (!drafts.length) { notice('此浏览器没有未提交的草稿'); return }
  downloadFile('knovia-local-drafts.json', JSON.stringify(drafts, null, 2), 'application/json;charset=utf-8')
}

function setTheme() {
  document.documentElement.dataset.theme = preferences.theme
}

function renderPage(host, page, space) {
  document.title = `${page.title} · Knovia`
  const writable = page.writable && !page.reviewEnabled && !page.deleted && !state.readOnly
  const status = e('span', { class: 'save-status', role: 'status' }, writable ? '已保存' : '只读')
  const presence = e('span', { class: 'presence' })
  const title = input('title', { class: 'page-title', value: page.title, 'aria-label': '页面标题', readonly: !writable })
  const mode = page.writable && !page.reviewEnabled && !page.deleted ? button(state.readOnly ? '阅读' : '编辑', async () => {
    const navigation = ++state.navigation
    if (!(await leaveSource()) || navigation !== state.navigation) return
    state.readOnly = !state.readOnly
    await loadWorkspace(page.id)
  }, { class: 'mode-switch', role: 'switch', 'aria-label': '编辑模式', 'aria-checked': String(!state.readOnly) }) : null
  const editPermissions = page.managePermissions && !page.deleted
    ? () => showPagePermissions(page, () => visit(page.id, page.space)) : null
  const more = iconButton('more', '更多', () => pageMenu(page, more, toggleDetails, editPermissions, toggleAttachments), { 'aria-haspopup': 'menu', 'aria-expanded': 'false' })
  const outline = page.deleted ? null : button([icon('list'), '目录'], showOutline, { class: 'has-icon' })
  const info = page.deleted ? null : iconButton('info', '页面详情', toggleDetails, {
    class: 'icon-button page-details-trigger', 'aria-expanded': 'false', 'aria-controls': 'page-details',
  })
  const author = page.creator ? e('span', { class: 'page-byline-author' }, '作者',
    pagePerson({ name: page.creator, hasAvatar: page.creatorHasAvatar }, page.id, 'creator')) : null
  const byline = info ? e('div', { class: 'page-byline' }, pageShareBadge(page.id), author, info) : null
  const currentCrumb = e('span', { class: 'breadcrumb-current', 'aria-current': 'page', title: page.title }, page.title)
  const attachments = button([icon('clip'), '附件'], toggleAttachments, {
    class: 'has-icon', 'aria-haspopup': 'dialog', 'aria-expanded': 'false',
  })
  function toggleAttachments() {
    const existing = $('.attachment-panel', host)
    if (existing) {
      if (existing.hidden) activateDrawerPane(existing)
      else closeDrawerPane(existing)
      return
    }
    const panel = showAttachments({ host, editor: state.controller?.editor, html: page.html })
    attachments.setAttribute('aria-expanded', 'true')
    panel.addEventListener('close', () => attachments.setAttribute('aria-expanded', 'false'), { once: true })
  }
  let detailsPanel
  function toggleDetails() {
    if (detailsPanel?.panel.isConnected) {
      if (detailsPanel.panel.hidden) activateDrawerPane(detailsPanel.panel)
      else closeDrawerPane(detailsPanel.panel)
      return
    }
    detailsPanel = showPageDetails({
      host, page: state.page?.id === page.id ? state.page : page, trigger: info,
      editor: state.controller?.editor, openPage: visit, openTag: tag => showSearch('', tag), pageURL,
    })
  }
  const header = e('header', { class: 'topbar' },
    e('nav', { class: 'breadcrumbs', 'aria-label': '页面路径' }, button([icon('folder'), space?.name || '空间'],
      () => visit(0, page.space), { class: 'has-icon' }),
    ancestors(page).map(parent => [e('span', { 'aria-hidden': 'true' }, '/'), button(parent.title, () => visit(parent.id))]),
    e('span', { 'aria-hidden': 'true' }, '/'), currentCrumb),
    e('div', { class: 'page-actions' }, presence, status,
      mode,
      !page.deleted ? button([icon('comment'), '评论'], () => showComments(page), { class: 'has-icon' }) : null,
      outline,
      !page.deleted ? button([icon('link'), '分享'], () => managePageShare(state.page), { class: 'has-icon', title: '站外分享', 'aria-haspopup': 'dialog' }) : null,
      more))
  state.reviewBanner = !page.deleted ? publishedReviewBanner(page, state.user, pageReviewOptions(page)) : null
  const doc = e('article', { class: widePage(page) ? 'document document-wide' : 'document', 'data-page': page.id }, state.reviewBanner?.element, title, byline)
  host.append(e('div', { class: 'workspace-page' }, header, doc))
  if (!page.deleted) {
    const editorHost = e('div', { class: 'editor-host' })
    const controller = mountEditor({
      host: editorHost, title, page, user: state.user, readOnly: state.readOnly, comments: state.comments,
      onComment: id => showComments(page, id),
      onSourceComments: comments => {
        if (state.page?.id === page.id) state.comments = comments
      },
      status: text => { status.textContent = text },
      onPage: remote => {
        if (state.page?.id === remote.id) {
          const policyChanged = Boolean(state.page.reviewEnabled) !== Boolean(remote.reviewEnabled)
          const changed = state.page.revision !== remote.revision || state.page.writable !== remote.writable
          state.page = remote
          currentCrumb.textContent = remote.title
          currentCrumb.title = remote.title
          state.source?.refresh()
          if (policyChanged && !state.source?.hasChanges()) queueMicrotask(() => {
            if (state.page !== remote) return
            state.source?.destroy()
            state.source = null
            state.controller?.close()
            state.controller = null
            renderWorkspace()
          })
          if (changed && detailsPanel?.panel.isConnected) void detailsPanel.refresh()
        }
        const link = $('.tree-row .active')
        if (link && link.textContent !== remote.title) {
          link.textContent = remote.title
          link.title = remote.title
          document.title = `${remote.title} · Knovia`
        }
      },
      onRestore: remote => {
        if (state.page?.id !== remote.id) return
        if (state.source?.hasChanges()) {
          state.source.refresh()
          notice('页面已恢复，源码草稿仍可复制。')
          return
        }
        state.source?.destroy()
        state.source = null
        state.controller?.close()
        state.controller = null
        state.page = remote
        renderWorkspace()
        run(async () => {
          const comments = await api(pageAPI(remote, '/comments'))
          if (state.page?.id !== remote.id || state.page.epoch !== remote.epoch) return
          state.comments = comments
          state.controller?.setComments(comments)
        })
      },
      onPresence: names => { presence.textContent = names.length ? `在线：${names.join('、')}` : '' },
    })
    state.controller = controller
    const tools = writable ? editorToolbar(controller, page.id, { pinned: preferences.toolbar }) : null
    if (tools?.bar) header.after(tools.bar)
    const selection = selectionToolbar(controller, page, tools?.bar)
    const source = mountSource({
      path: pageAPI(page), controller, onReload: () => loadWorkspace(page.id),
      onToggle: (active, options) => {
        editorHost.hidden = active
        status.hidden = active
        if (tools) tools.actions.hidden = active
        if (tools?.bar) tools.bar.hidden = active
        selection.hidden = true
        if (outline) outline.disabled = active
        title.disabled = active
        if (!active && !options?.teardown && !controller.sourceState()) run(() => loadWorkspace(page.id))
      },
    })
    source.toggle.prepend(icon('code'))
    state.source = source
    const permissions = editPermissions
      ? button([icon('key'), '权限'], editPermissions, { class: 'has-icon', 'aria-haspopup': 'dialog' }) : null
    more.before(e('div', { class: 'page-source-actions' }, attachments, source.toggle, permissions))
    doc.append(...[tools?.actions, editorHost, selection, source.panel].filter(Boolean))
    if (preferences.outline && dismissedOutline !== page.id) showOutline(true)
  } else {
    doc.append(content(page.html))
    if (page.deleted && page.writable) doc.append(button('恢复页面', async () => {
      await patch(page, { deleted: false })
      await visit(page.id)
    }, { class: 'primary' }))
  }
}

function selectionToolbar(controller, page, fixedBar) {
  const { editor } = controller
  const bold = button('加粗', () => editor.chain().focus().toggleBold().run())
  const italic = button('斜体', () => editor.chain().focus().toggleItalic().run())
  const toolbar = e('div', { class: 'selection-tools', role: 'toolbar', 'aria-label': '选区操作', hidden: true },
    bold, italic, button('添加评论', () => showComments(page, undefined, controller.commentSelection())))
  toolbar.addEventListener('mousedown', event => event.preventDefault())
  function update() {
    const range = controller.selectedRange()
    toolbar.hidden = !range || !toolbar.isConnected || (editor.isEditable && !editor.isFocused)
    if (toolbar.hidden) return
    bold.hidden = italic.hidden = !editor.isEditable || Boolean(fixedBar && !fixedBar.hidden)
    const edge = editor.view.coordsAtPos(range.from)
    const end = editor.view.coordsAtPos(range.to)
    const host = toolbar.parentElement.getBoundingClientRect()
    const center = Math.max(edge.left, Math.min(end.right, host.right))
    toolbar.style.left = `${Math.max(0, Math.min((edge.left + center) / 2 - host.left - toolbar.offsetWidth / 2, host.width - toolbar.offsetWidth))}px`
    const above = edge.top - toolbar.offsetHeight - 8
    const top = above >= 0 ? above : edge.bottom + 8
    toolbar.style.top = `${top - host.top}px`
  }
  editor.on('selectionUpdate', update)
  editor.on('focus', update)
  editor.on('blur', () => { toolbar.hidden = true })
  document.addEventListener('selectionchange', update)
  editor.on('destroy', () => document.removeEventListener('selectionchange', update))
  return toolbar
}

const widthKey = page => `knovia-full-width${basePath}:${state.user.id}:${page.id}`

function widePage(page) {
  if (!page || page.deleted) return false
  const preference = localStorage.getItem(widthKey(page))
  return preference === null ? preferences.fullWidth : preference === '1'
}

function pageMenu(page, trigger, toggleDetails, editPermissions, toggleAttachments) {
  const favorite = state.favorites.some(item => item.id === page.id)
  const wide = widePage(page)
  const metadata = pageMenuMetadata(page)
  const menu = popoverMenu(trigger, '页面操作', [
    menuGroup('查看与收藏', [
      !page.deleted ? button('站外分享', () => managePageShare(state.page)) : null,
      !page.deleted ? button('复制链接', async () => {
        const link = new URL(pageURL(page.id), location.origin).href
        try {
          await navigator.clipboard.writeText(link)
          notice('链接已复制')
        } catch {
          const field = input('link', { value: link, readonly: true, 'aria-label': '页面链接' })
          dialog('页面链接', field)
          field.select()
        }
      }) : null,
      !page.deleted ? button(favorite ? '取消收藏' : '收藏页面', async () => {
        await put(pageAPI(page, '/favorite'), undefined, favorite ? 'DELETE' : 'POST')
        state.favorites = await api(`/api/favorites?space=${page.space}`)
      }) : null,
      !page.deleted ? button(wide ? '恢复标准宽度' : '全宽显示', () => {
        localStorage.setItem(widthKey(page), wide ? '0' : '1')
        $('.document')?.classList.toggle('document-wide', !wide)
      }) : null,
      !page.deleted ? button('附件', toggleAttachments) : null,
      button('版本历史', () => { return showHistory(page) }),
      !page.deleted ? pageWatchAction(page) : null,
      !page.deleted ? button('页面详情', toggleDetails) : null,
    ]),
    menuGroup('页面管理', [
      !page.deleted && state.controller?.editor.isEditable && state.source?.panel.hidden
        ? button('插入页面链接', state.controller.pageLinkAction()) : null,
      editPermissions ? button('页面权限', editPermissions) : null,
      page.canManageReview ? button(page.reviewEnabled ? '审阅设置' : '启用审阅发布',
        () => editReviewPolicy(page, () => visit(page.id, page.space))) : null,
      !page.reviewEnabled && page.hasReviewRecords ? button('审阅记录', () => showReviewRecords(page, content)) : null,
      page.writable && !page.deleted ? button('创建子页面', () => { return createPage(page.id) }) : null,
      page.writable && !page.deleted && !page.restricted ? button('移动页面', () => { return movePage(page) }) : null,
      page.writable && !page.deleted && !page.restricted ? button('复制页面', async () => {
        await state.controller?.sync()
        const copy = await put(pageAPI(page, '/copy'), { space: page.space, parent: page.parent })
        await visit(copy.id)
      }) : null,
    ]),
    menuGroup('导出与打印', [
      !page.deleted ? button('导出', () => exportMenu(page)) : null,
      !page.deleted ? button('复制为 Markdown', () => copyPageMarkdown(page)) : null,
      !page.deleted ? button('打印为 PDF', () => window.print()) : null,
    ]),
    menuGroup('删除', [
      page.writable && page.deleted ? button('永久删除', () => confirmTrashDeletion(state.spaces.find(space => space.id === page.space), page), { class: 'page-menu-destructive' }) : null,
      page.writable && !page.deleted ? button('移入回收站', async () => {
        if (!(await flushEditor())) return
        await patch(page, { deleted: true })
        await visit(0)
      }, { class: 'page-menu-destructive' }) : null,
    ]),
    metadata,
  ], 'end', 'grouped-menu page-menu')
  menu?.setAttribute('aria-describedby', metadata.id)
}

function pageReviewOptions(page) {
  return { renderContent: content, fixedToolbar: preferences.toolbar, afterChange: () => visit(page.id, page.space),
    onState: review => { if (state.page?.id === page.id) state.reviewBanner?.update(review) },
  }
}

function pageWatchAction(page) {
  const path = pageAPI(page, '/watch')
  const label = e('span', {}, '关注页面')
  void api(path).then(({ watching }) => { label.textContent = watching ? '取消关注' : '关注页面' }).catch(() => {})
  return button([icon('bell'), label], async () => {
    const current = await api(path)
    const { watching } = await put(path, { watching: !current.watching }, 'PUT')
    notice(watching ? '已关注页面' : '已取消关注')
  })
}

async function openNotification(alert) {
  if (alert.Kind === 'spaceDeletion') return showSettings('spaces', alert.Request)
  if (alert.Kind === 'shareInvite') return showShareInvitation(alert.Request)
  await visit(alert.Page)
  const page = state.page
  if (page?.id !== alert.Page) return
  if (['reviewRequest', 'reviewInvite', 'reviewResult'].includes(alert.Kind)) {
    const review = await api(pageAPI(page, '/review'))
    const sameDraft = review.draft?.id === alert.Draft
    if (sameDraft && alert.Kind === 'reviewResult' && alert.Round && review.draft.canSubmit &&
        review.draft.round?.id === alert.Round && review.draft.round.state === 'returned') {
      return showPageReview(page, state.user, {
        ...pageReviewOptions(page), draftId: alert.Draft, returnedRoundId: alert.Round,
      })
    }
    const sameRound = !alert.Round || (review.draft?.state === 'pending' && review.draft.round?.id === alert.Round)
    if (sameDraft && sameRound) return showPageReview(page, state.user, {
      ...pageReviewOptions(page), draftId: alert.Draft, roundId: alert.Round,
    })
    return showReviewRecords(page, content, { draftId: alert.Draft, roundId: alert.Round })
  }
  if (alert.Kind === 'pageWatch') return showHistory(page, { initialFrom: alert.From, initialTo: alert.To })
}

function pageMenuMetadata(page) {
  const body = state.controller?.editor.getText({ blockSeparator: '\n' }) ?? page.body ?? ''
  const count = pageWordCount(body)
  const created = page.created ? e('time', { datetime: new Date(page.created * 1000).toISOString() }, time(page.created)) : '未记录'
  return e('dl', { class: 'page-menu-meta', id: 'page-menu-meta' },
    e('div', {}, e('dt', {}, '字数'), e('dd', {}, count.toLocaleString('zh-CN'))),
    e('div', {}, e('dt', {}, '创建者'), e('dd', {}, page.creator || '未记录')),
    e('div', {}, e('dt', {}, '创建时间'), e('dd', {}, created)))
}

function moveWithPermissionPreview(page, draft, destination) {
  return saveWithPermissionPreview(pageAPI(page, '/move/preview'), draft,
    preview => patch(page, { ...draft, preview }),
    { title: '移动确认', confirm: '确认移动', target: destination ? `目标「${destination}」` : '' })
}

function movePage(page) {
  const spaces = state.spaces.filter(item => item.writable)
  const picker = select('space', spaces.map(item => [item.id, item.name]))
  picker.value = String(page.space)
  const parent = select('parent', [[0, '空间根目录']])
  async function children() {
    const space = picker.value
    const options = await api(`/api/pages?space=${space}`)
    if (picker.value === space) parent.setChoices([[0, '空间根目录'],
      ...options.filter(item => item.id !== page.id).map(item => [item.id, item.title])])
  }
  picker.addEventListener('change', () => run(children))
  run(children)
  const modal = dialog('移动页面', form(async values => {
    if (!(await flushEditor())) return
    const space = Number(values.space)
    const parentID = Number(values.parent)
    const destination = parentID ? parent.querySelector('.select-value').textContent : spaces.find(item => item.id === space)?.name
    if (!await moveWithPermissionPreview(page, { space, parent: parentID }, destination)) return
    modal.close()
    await visit(page.id)
  }, [field('目标空间', picker), field('上级页面', parent)], '移动'))
}

function showOutline(automatic = false) {
  const pageID = state.page?.id
  const editor = state.controller?.editor
  const host = $('.workspace-main')
  if (!editor || !host) return
  const existing = $('.outline-panel', host)
  if (existing) return activateDrawerPane(existing)
  dismissedOutline = 0
  const previousFocus = document.activeElement
  const body = e('div')
  const panel = openDrawerPane(host, 'page-outline', '页面目录', body, '目录')
  panel.classList.add('outline-panel')
  const refresh = () => {
    const headings = [...editor.view.dom.querySelectorAll('h1,h2,h3,h4,h5,h6')].map(heading => {
      const copy = heading.cloneNode(true)
      copy.querySelectorAll('.ProseMirror-widget,.website-preview-holder,.attachment-download').forEach(widget => widget.remove())
      return { heading, level: Number(heading.tagName[1]), label: copy.textContent.trim() }
    }).filter(item => item.label)
    const firstLevel = Math.min(...headings.map(item => item.level))
    body.replaceChildren(headings.length ? e('ul', { class: 'page-outline' }, headings.map(({ heading, level, label }) =>
      e('li', { style: `--outline-depth: ${level - firstLevel}` }, button(label, () => {
        if (getComputedStyle(panel.closest('.side-panel')).position === 'fixed') closeDrawerPane(panel)
        heading.scrollIntoView({ block: 'center' })
      })))) : e('p', {}, '此页暂无标题'))
  }
  refresh()
  editor.on('update', refresh)
  panel.addEventListener('close', () => {
    editor.off('update', refresh)
    if (state.page?.id === pageID && host.isConnected) dismissedOutline = pageID
  }, { once: true })
  if (automatic && previousFocus?.isConnected) previousFocus.focus({ preventScroll: true })
  return panel
}

async function downloadPage(page, query) {
  await state.controller?.sync()
  e('a', { href: appPath(pageAPI(page, `/export${query}`)), download: true }).click()
}

function exportMenu(page, includeChildren = false) {
  const format = select('format', [['markdown', 'Markdown'], ['html', 'HTML']])
  const descendants = input('children', { type: 'checkbox', checked: includeChildren })
  const layout = e('fieldset', { class: 'export-layout' },
    e('legend', {}, '子页面导出方式'),
    e('label', { class: 'check-line' }, input('layout', { type: 'radio', value: 'separate', checked: true }), '每页单独导出'),
    e('label', { class: 'check-line' }, input('layout', { type: 'radio', value: 'combined', 'aria-describedby': 'export-combined-help' }), '合并为一份文档'),
    e('p', { id: 'export-combined-help' }, '按页面树顺序将子页面排成章节。包含附件时，文档和附件会一起打包为 ZIP。'))
  const updateLayout = () => {
    layout.hidden = layout.disabled = format.value !== 'markdown' || !descendants.checked
  }
  format.addEventListener('change', updateLayout)
  descendants.addEventListener('change', updateLayout)
  updateLayout()
  const modal = dialog('导出页面', form(async values => {
    const children = Boolean(values.children)
    const attachments = Boolean(values.attachments)
    const options = new URLSearchParams({ format: values.format })
    if (children || attachments) {
      if (values.layout === 'combined') options.set('layout', 'combined')
      else options.set('zip', '1')
      options.set('children', Number(children))
      options.set('attachments', Number(attachments))
    }
    await downloadPage(page, `?${options}`)
    modal.close()
  }, [
    field('文件格式', format),
    e('label', { class: 'check-line' }, descendants, '包含子页面'),
    layout,
    e('label', { class: 'check-line' }, input('attachments', { type: 'checkbox' }), '包含附件'),
  ], '导出'))
  return modal
}

async function copyPageMarkdown(page) {
  await state.controller?.sync()
  const response = await fetch(appPath(pageAPI(page, '/export?format=markdown')))
  if (!response.ok) throw new Error('无法读取 Markdown')
  const text = await response.text()
  try {
    await navigator.clipboard.writeText(text)
    notice('已复制')
  } catch {
    downloadFile(`${page.title}.md`, text, 'text/markdown;charset=utf-8')
  }
}

function importDialog(spaceID) {
  const modal = dialog('导入文件', form(async (_values, data) => {
    const result = await put(`/api/import?space=${spaceID}`, data)
    modal.close()
    await loadWorkspace(state.page?.id)
    notice(`已导入 ${result.count} 个页面`)
  }, [field('Markdown、HTML 或 ZIP', input('file', { type: 'file', multiple: true, required: true, accept: '.md,.markdown,.html,.htm,.zip' }))], '导入'))
}

function showSearch(query, initialTag = '') {
  return showDocumentSearch({ query, initialTag, activeSpace: initialTag ? 0 : state.space, spaces: state.spaces, pages: state.pages, openPage: visit })
}

async function showHistory(page, range = {}) {
  await state.controller?.sync()
  const query = new URLSearchParams({ compare: '1' })
  if (range.initialFrom && range.initialTo) {
    query.set('from', range.initialFrom)
    query.set('to', range.initialTo)
  }
  const { versions, current, currentEditors, currentEditorsComplete } = await api(pageAPI(page, '/history?' + query))
  return showVersionHistory({
    page, current, versions, currentEditors, currentEditorsComplete, renderContent: content, ...range,
    onRestore: page.reviewEnabled ? undefined : async id => {
      if (!(await flushEditor())) throw new Error('源码修改尚未保存。')
      await put(pageAPI(page, '/restore'), { id })
      await loadWorkspace(page.id)
    },
  })
}

function showComments(page, commentID, selection) {
  const existing = $('.workspace-main .comment-panel')
  if (existing) {
    activateDrawerPane(existing)
    if (commentID) existing.focusThread(commentID)
    if (selection) existing.setSelection(selection)
    return existing
  }
  const sourceActive = state.source && !state.source.panel.hidden
  return showCommentsPanel({
    page,
    user: state.user,
    controller: sourceActive ? null : state.controller,
    host: $('.workspace-main'),
    comments: state.comments,
    commentID,
    refresh: () => api(pageAPI(page, '/comments')),
    onComments: comments => {
      if (state.page?.id !== page.id) return
      state.comments = comments
      state.controller?.setComments(comments)
      state.source?.refresh()
    },
    locate: sourceActive ? undefined : comment => {
      const found = state.controller?.selectAnchor(comment.Anchor, comment.ID) ?? false
      if (!found) notice('原选区已删除或属于旧版本')
      return found
    },
  })
}

function syncSidebarSpaces() {
  const picker = $('#workspace-sidebar [data-select="space"]')
  picker?.setChoices(state.spaces.map(item => [item.id, item.name]), state.space)
}

function updateWorkspaceSpace({ id, name, open }) {
  const space = state.spaces.find(item => item.id === id)
  if (!space) return
  Object.assign(space, { name, open: Boolean(open) })
  syncSidebarSpaces()
  if (state.space !== id) return
  if (state.page) {
    const breadcrumb = $('.breadcrumbs > button')
    if (breadcrumb) breadcrumb.textContent = name
  } else {
    document.title = `${name} · Knovia`
    const heading = $('.space-heading > h1')
    if (heading && !state.trash) heading.textContent = name
  }
}

async function showSettings(section, deletionRequest = 0) {
  const navigation = ++state.navigation
  const url = new URL(location.href)
  if (!url.searchParams.has('settings')) {
    if (!(await flushEditor()) || navigation !== state.navigation) return
    ++state.route
  }
  url.searchParams.set('settings', section)
  if (deletionRequest) url.searchParams.set('deletionRequest', deletionRequest)
  else url.searchParams.delete('deletionRequest')
  if (url.href !== location.href) history.pushState(null, '', url)
  closeFloatingPanel()
  renderSettings(section, true)
  window.scrollTo(0, 0)
}

function returnToWorkspace() {
  ++state.navigation
  const url = new URL(location.href)
  url.searchParams.delete('settings')
  url.searchParams.delete('deletionRequest')
  history.pushState(null, '', url)
  return loadWorkspace(Number(url.searchParams.get('page')), Number(url.searchParams.get('space')))
}

function renderSettings(key, focus = false) {
  const groups = [['账号', [['profile', '个人资料', 'person'], ['preferences', '偏好设置', 'settings']]]]
  const manageable = state.spaces.some(space => space.id === state.space && space.manageable)
  if (state.user.admin) {
    groups.push(['工作区', [['members', '成员', 'person'], ['groups', '用户组', 'list'], ['spaces', '空间', 'folder']]],
      ['系统', [['system', '系统设置', 'settings'], ['snapshots', '快照设置', 'clock'], ['mail', '邮件设置', 'mail']]])
  } else if (manageable) {
    groups.push(['工作区', [['spaces', '空间', 'folder']]])
  }
  const options = groups.flatMap(([, entries]) => entries)
  const [section, label] = options.find(([entry]) => entry === key) || options[0]
  const { node, view } = settingsShell(groups, section, showSettings, returnToWorkspace)
  document.title = `${label} · 设置 · Knovia`
  app.replaceChildren(node)
  if (focus) node.querySelector('[aria-current="page"]').focus({ preventScroll: true })
  if (section === 'profile') renderProfile(view)
  else if (section === 'preferences') renderPreferences(view)
  else return showAdminSettings(view, {
    section, spaceID: state.space, scoped: !state.user.admin,
    deletionRequest: state.user.admin && section === 'spaces' ? Number(new URLSearchParams(location.search).get('deletionRequest')) : 0,
    currentUserID: state.user.id, adminEmail: state.user.email,
    onDeleteSpace: confirmSpaceDeletion, onUpdateSpace: updateWorkspaceSpace,
  })
}

window.addEventListener('hashchange', () => {
  const links = new URLSearchParams(location.hash.slice(1))
  if (mailLinkKeys.some(key => links.get(key))) location.reload()
})
setTheme()
boot().catch(error => {
  app.replaceChildren(e('main', { class: 'empty' }, brand(), e('h1', {}, '无法打开 Knovia'), e('p', {}, error.message), e('a', { href: appPath('/') }, '返回首页')))
})
