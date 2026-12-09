import './style.css'
import 'katex/dist/katex.min.css'
import { $, api, appPath, basePath, button, closeFloatingPanel, dialog, documentPath, downloadFile, element as e, field, form, htmlView, iconButton, input, notice, popoverMenu, run, select } from './dom.js'
import { editorToolbar, mountEditor, renderBlocks } from './editor.js'
import { showVersionHistory } from './history.js'
import { attachmentDownloadURL } from './attachments.js'
import { showCommentsPanel } from './comments.js'
import './comments.css'
import { icon } from './icons.js'
import { mountSource } from './source.js'
import { showAdminSettings } from './admin-settings.js'
import { showDocumentSearch } from './search.js'

const app = $('#app')
const state = { user: null, spaces: [], space: 0, pages: [], favorites: [], page: null, controller: null, trash: false, route: 0, readOnly: true, sidebarCollapsed: false, comments: [], source: null }
const expandedPages = new Set()
const brand = () => e('div', { class: 'brand' }, e('span', { class: 'brand-mark', 'aria-hidden': 'true' }, '文'), e('strong', {}, '文库'))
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
      link.href = href
      link.download = ''
    }
  }
  renderBlocks(root)
  return root
}

async function boot() {
  if (documentPath(location.pathname).startsWith('/share/')) {
    const key = location.pathname.split('/').at(-1)
    const { page, children } = await api(`/api/public/${encodeURIComponent(key)}`)
    const body = content(page.html)
    app.replaceChildren(e('main', { class: 'public-document' }, brand(), e('h1', {}, page.title), body,
      children.length ? e('section', { class: 'public-children' }, e('h2', {}, '子页面'),
        children.map(child => e('a', { href: appPath(`/share/${child.shareId}`) }, child.title))) : null))
    document.title = `${page.title} · 文库`
    return
  }
  const session = await api('/api/session')
  const registrationToken = new URLSearchParams(location.hash.slice(1)).get('register')
  if (!session.user.id || (session.ready && registrationToken)) {
    auth(session, registrationToken)
    return
  }
  state.user = session.user
  const route = new URLSearchParams(location.search)
  await loadWorkspace(Number(route.get('page')), Number(route.get('space')))
  window.addEventListener('popstate', () => run(() => {
    const url = new URL(location.href)
    if (!leaveSource()) {
      const selected = state.page ? pageURL(state.page.id) : appPath(state.space ? `/?space=${state.space}` : '/')
      history.pushState(null, '', selected)
      return
    }
    state.readOnly = true
    return loadWorkspace(Number(url.searchParams.get('page')), Number(url.searchParams.get('space')))
  }))
  window.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !event.defaultPrevented && !$('dialog[open], .insert-menu, .action-popover')) {
      $('.workspace.mobile-nav-open .mobile-nav-toggle')?.click()
    }
    if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k' || $('dialog[open]:not(.side-panel), .insert-menu, .action-popover')) return
    event.preventDefault()
    run(() => showSearch(''))
  })
}

function auth({ ready, signupEnabled }, token) {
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
      show('注册完成', e('p', {}, '邮箱已验证，可以登录文库。'), loginLink)
    }, [verification.email ? e('p', {}, '如果 ', e('strong', {}, verification.email), ' 可以注册，你将收到验证邮件。验证码十分钟内有效。') : null,
      codeField, name, ...newPasswordFields()], '创建账号'),
    signupEnabled ? e('a', { href: signupURL }, '重新申请验证邮件') : loginLink)
  }
  if (token && ready) {
    registrationForm('完成注册', { token })
  } else if (signup) {
    show('注册文库', form(async ({ email }) => {
      await put('/api/signup', { email })
      registrationForm('请查收邮件', { email })
    }, [email], '发送验证邮件'), loginLink)
  } else {
    show(ready ? '登录文库' : '创建工作区', form(async values => {
      await put(ready ? '/api/login' : '/api/setup', values)
      location.reload()
    }, ready ? [email, password] : [name, email, password], ready ? '登录' : '创建管理员账号'),
    signupEnabled ? e('a', { href: signupURL }, '注册账号') : null)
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

function leaveSource() {
  if (!state.source) return true
  if (!state.source.confirmLeave()) return false
  state.source.destroy()
  state.source = null
  return true
}

async function flushEditor() {
  if (!leaveSource()) return false
  const controller = state.controller
  if (controller) {
    await controller.sync()
    controller.close()
    if (state.controller === controller) state.controller = null
  }
  return true
}

async function loadWorkspace(id = 0, requestedSpace = 0) {
  if (!leaveSource()) return
  const route = ++state.route
  await state.controller?.sync()
  if (route !== state.route) return
  const spaces = await api('/api/spaces')
  const page = id ? await api(`/api/pages/${id}`) : null
  const comments = page && !page.deleted ? await api(pageAPI(page, '/comments')) : []
  const space = page?.space || spaces.find(item => item.id === requestedSpace)?.id || spaces.find(item => item.id === state.space)?.id || spaces[0]?.id || 0
  const [pages, favorites] = space ? await Promise.all([
    api(`/api/pages?space=${space}&trash=${state.trash ? 1 : 0}`),
    api(`/api/favorites?space=${space}`),
  ]) : [[], []]
  if (route !== state.route || !(await flushEditor()) || route !== state.route) return
  Object.assign(state, { spaces, space, pages, favorites, page, comments })
  for (const ancestor of ancestors(page, pages)) expandedPages.add(ancestor.id)
  renderWorkspace()
}

function visit(id, space = 0, keepTrash = false) {
  if (!leaveSource()) return
  state.readOnly = true
  if (id && !keepTrash) state.trash = false
  history.pushState(null, '', id ? pageURL(id) : appPath(space ? `/?space=${space}` : '/'))
  return loadWorkspace(id, space)
}

function ancestors(page, pages = state.pages) {
  const byID = new Map(pages.map(item => [item.id, item]))
  const chain = []
  for (let parent = byID.get(page?.parent); parent; parent = byID.get(parent.parent)) {
    chain.unshift(parent)
  }
  return chain
}

function pageTree() {
  const rows = new Map()
  const ids = new Set(state.pages.map(page => page.id))
  for (const page of state.pages) {
    const parent = ids.has(page.parent) ? page.parent : 0
    if (!rows.has(parent)) rows.set(parent, [])
    rows.get(parent).push(page)
  }
  function branch(parent, level = 0) {
    return (rows.get(parent) || []).map(page => {
      const link = button(page.title, () => visit(page.id, 0, state.trash), { class: page.id === state.page?.id ? 'active tree-link' : 'tree-link', title: page.title })
      const folder = rows.has(page.id)
      const toggle = folder ? button(expandedPages.has(page.id) ? '▾' : '▸', () => {
        if (expandedPages.has(page.id)) expandedPages.delete(page.id)
        else expandedPages.add(page.id)
        const expanded = expandedPages.has(page.id)
        toggle.textContent = expanded ? '▾' : '▸'
        toggle.setAttribute('aria-expanded', String(expanded))
        children.hidden = !expanded
      }, { class: 'tree-toggle', 'aria-label': `${page.title}的子页面`, 'aria-expanded': String(expandedPages.has(page.id)) })
        : e('span', { class: 'tree-toggle', 'aria-hidden': 'true' }, '▤')
      const writable = !state.trash && state.spaces.find(item => item.id === state.space)?.writable
      const add = writable ? button('+', () => createPage(page.id), { class: 'tree-add', 'aria-label': `在${page.title}下新建子页面` }) : null
      const actions = !state.trash ? iconButton('more', `${page.title}的页面操作`, () => {
        popoverMenu(actions, '侧栏页面操作', [button('导出页面', () => exportMenu(page, true))])
      }, { class: 'tree-actions icon-button', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }) : null
      const row = e('div', { class: 'tree-row', draggable: String(Boolean(writable)), style: `padding-left:${Math.min(level, 10) * 14}px` }, toggle, link, actions, add)
      const children = folder ? e('div', { hidden: !expandedPages.has(page.id) }, branch(page.id, level + 1)) : null
      row.addEventListener('dragstart', event => event.dataTransfer.setData('application/x-wenku-page', String(page.id)))
      row.addEventListener('dragover', event => {
        if (event.dataTransfer.types.includes('application/x-wenku-page')) event.preventDefault()
      })
      row.addEventListener('drop', event => {
        event.preventDefault()
        const moving = state.pages.find(item => item.id === Number(event.dataTransfer.getData('application/x-wenku-page')))
        if (!moving || moving.id === page.id) return
        const bounds = row.getBoundingClientRect()
        const relative = (event.clientY - bounds.top) / bounds.height
        const values = relative < 0.25 ? { parent: page.parent, before: page.id }
          : relative > 0.75 ? { parent: page.parent, after: page.id }
            : { parent: page.id, sort: Date.now() }
        run(async () => {
          await patch(moving, values)
          if (values.parent) expandedPages.add(values.parent)
          await loadWorkspace(state.page?.id)
        })
      })
      return [row, children]
    })
  }
  return e('nav', { class: 'page-tree', tabindex: 0, 'aria-label': state.trash ? '回收站' : '页面树' }, branch(0))
}

function renderWorkspace() {
  closeFloatingPanel()
  const space = state.spaces.find(item => item.id === state.space)
  const spacePicker = select('space', state.spaces.map(item => [item.id, item.name]))
  spacePicker.setAttribute('aria-label', '选择空间')
  spacePicker.value = String(state.space)
  spacePicker.addEventListener('change', () => run(() => visit(0, Number(spacePicker.value))))
  const search = input('search', { type: 'search', placeholder: '搜索文档', 'aria-label': '搜索文档' })
  const sidebarBrand = e('div', { class: 'sidebar-brand' }, brand())
  const side = e('aside', { class: 'sidebar', id: 'workspace-sidebar' },
    e('div', { class: 'sidebar-top' }, sidebarBrand, form(({ search }) => showSearch(search), [search], '搜索')),
    e('div', { class: 'space-picker' }, spacePicker, button('+', createSpace, { 'aria-label': '新建空间' })),
    space && !state.trash ? button('空间概览', () => visit(0, space.id), { class: 'space-overview' }) : null,
    e('div', { class: 'sidebar-label' }, state.trash ? '回收站' : '页面',
      space?.writable && !state.trash ? button('+', () => createPage(), { 'aria-label': '新建页面' }) : null),
    pageTree(),
    e('footer', { class: 'sidebar-footer' },
      space?.writable && !state.trash ? button('导入文件', importDialog) : null,
      space && !state.trash ? button('导出空间', () => {
        dialog('导出空间', e('div', { class: 'menu' },
          e('a', { href: appPath(`/api/spaces/${space.id}/export`) }, 'HTML ZIP'),
          e('a', { href: appPath(`/api/spaces/${space.id}/export?format=markdown`) }, 'Markdown ZIP')))
      }) : null,
      button(state.trash ? '返回页面' : '回收站', async () => { state.trash = !state.trash; await visit(0) }),
      button('通知', showNotifications),
      state.user.admin ? button('工作区设置', showAdmin)
        : space?.manageable ? button('空间设置', () => showAdmin(true)) : null,
      button(state.user.name, account, { class: 'account', title: '账户与外观' })))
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
    if (open) spacePicker.focus()
    else toggle.focus()
  }
  body.append(navigationControls)
  app.replaceChildren(workspace)
  if (state.page) renderPage(body, state.page, space)
  else renderOverview(body, space)
}

function renderOverview(host, space) {
  document.title = space?.name ? `${space.name} · 文库` : '文库'
  const byRecent = [...state.pages].sort((a, b) => b.updated - a.updated || b.id - a.id)
  const updated = page => e('time', { datetime: new Date(page.updated * 1000).toISOString() }, time(page.updated))
  const pageList = (heading, pages, fallback) => e('section', { class: 'overview-list', 'aria-label': heading },
    e('h2', {}, heading), pages.length ? e('ul', {}, pages.map(page => e('li', {},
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
    : !space ? button([icon('plus'), '新建空间'], createSpace, { class: 'primary has-icon' }) : null)
  host.append(e('section', { class: 'space-dashboard' },
    e('header', { class: 'space-dashboard-header' }, e('div', { class: 'space-heading' },
      e('span', { class: 'space-symbol' }, icon(state.trash ? 'trash' : 'folder')),
      e('h1', {}, state.trash ? '回收站' : space?.name || '工作区')),
    e('div', { class: 'actions' }, create || null, options,
      state.trash && space?.writable && byRecent.length
        ? button([icon('trash'), '清空回收站'], () => confirmTrashDeletion(space), { class: 'has-icon' })
        : null)),
    space ? e('div', { class: 'overview-grid' },
      state.trash ? trashList() : pageList('最近更新', byRecent.slice(0, 12), '这个空间还没有页面。'),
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
      await visit(0, space.id)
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

function confirmSpaceDeletion(space, { request, onDeleted, onRefresh } = {}) {
  const path = `/api/spaces/${space.id}`
  const details = e('div')
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  const refresh = button('刷新申请状态', loadRequest, { hidden: true })
  const confirm = button('确认删除空间', async () => {
    if (confirm.disabled) return
    const currentSpace = state.space === space.id
    if (currentSpace && state.source && !state.source.confirmLeave()) return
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
    onDeleted?.()
    if (currentSpace) {
      state.source?.destroy()
      state.source = null
      state.trash = false
      await visit(0)
    } else {
      state.spaces = await api('/api/spaces')
      $(`#workspace-sidebar select[name="space"] option[value="${space.id}"]`)?.remove()
    }
    notice('空间已删除')
  }, { class: 'danger', disabled: true })
  const modal = dialog('永久删除空间', e('div', { class: 'destructive-dialog' }, details, error,
    e('div', { class: 'actions end-actions' }, button('取消', () => modal.close()), refresh, confirm)))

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
  }, [field('空间名称', input('name', { required: true })), field('空间默认权限', select('defaultRole', [['edit', '可编辑'], ['view', '可查看'], ['none', '不可查看']]))], '创建空间'))
}

async function createPage(parent = 0) {
  const page = await put('/api/pages', { space: state.space, parent, title: '未命名页面' })
  await visit(page.id)
  $('.page-title')?.select()
}

function account() {
  const modes = [['system', '跟随系统', 'monitor'], ['light', '浅色', 'sun'], ['dark', '深色', 'moon']]
  const themes = e('div', { class: 'account-themes', role: 'group', 'aria-label': '外观主题' })
  for (const [mode, label, glyph] of modes) {
    themes.append(button([icon(glyph), label], () => {
      localStorage.setItem('wenku-theme', mode)
      setTheme()
      for (const option of themes.children) {
        option.setAttribute('aria-pressed', String(option.dataset.theme === mode))
      }
    }, { 'data-theme': mode, 'aria-pressed': String(document.documentElement.dataset.theme === mode) }))
  }
  const setting = (glyph, label, action, className = '') =>
    button([icon(glyph), label], action, { class: `account-setting ${className}`.trim() })
  const name = e('strong', {}, state.user.name)
  const avatar = e('span', { class: 'account-avatar', 'aria-hidden': 'true' }, Array.from(state.user.name)[0] || icon('person'))
  const modal = dialog('账户与外观', e('div', { class: 'account-layout' },
    e('div', { class: 'account-profile' }, avatar, e('div', {}, name, e('span', {}, state.user.email))),
    e('section', { class: 'account-section' }, e('h3', {}, '外观'), themes),
    e('section', { class: 'account-section account-operations', 'aria-label': '账号操作' },
      setting('person', '修改姓名', () => editAccountName(() => {
        name.textContent = state.user.name
        avatar.textContent = Array.from(state.user.name)[0]
        const accountButton = $('.account')
        if (accountButton) accountButton.textContent = state.user.name
      })),
      setting('key', '修改密码', changePassword),
      setting('download', '导出本地草稿', exportDrafts),
      setting('logout', '退出登录', async () => {
        if (!(await flushEditor())) return
        await put('/api/logout')
        location.assign(appPath('/'))
      }, 'account-signout'))))
  modal.classList.add('account-dialog')
}

function editAccountName(refresh) {
  const error = e('p', { class: 'account-form-error', role: 'alert', hidden: true })
  const modal = dialog('修改姓名', form(async ({ name }) => {
    error.hidden = true
    try {
      const { user } = await put('/api/account/profile', { name })
      state.user = user
    } catch (failure) {
      error.textContent = failure.message
      error.hidden = false
      return
    }
    refresh()
    modal.close()
    notice('姓名已修改')
  }, [accountNameField(state.user.name), error], '保存姓名'))
}

function changePassword() {
  const error = e('p', { class: 'account-form-error', role: 'alert', hidden: true })
  const modal = dialog('修改密码', form(async ({ currentPassword, password, confirmPassword }) => {
    error.hidden = true
    try {
      confirmPasswordMatch(password, confirmPassword)
      await put('/api/account/password', { currentPassword, newPassword: password })
    } catch (failure) {
      error.textContent = failure.message
      error.hidden = false
      return
    }
    modal.close()
    notice('密码已修改')
  }, [field('当前密码', input('currentPassword', { type: 'password', required: true, autocomplete: 'current-password' })),
    ...newPasswordFields(), error], '保存新密码'))
  return modal
}

function exportDrafts() {
  const drafts = []
  for (let i = 0; i < localStorage.length; i++) {
    const key = localStorage.key(i)
    if (key?.startsWith(`wenku-draft${basePath}:${state.user.id}:`)) {
      try { drafts.push({ page: Number(key.split(':')[2]), ...JSON.parse(localStorage.getItem(key)) }) } catch { /* skip a malformed local entry */ }
    }
  }
  if (!drafts.length) { notice('此浏览器没有未提交的草稿'); return }
  downloadFile('文库本地草稿.json', JSON.stringify(drafts, null, 2), 'application/json;charset=utf-8')
}

function setTheme() {
  document.documentElement.dataset.theme = localStorage.getItem('wenku-theme') || 'system'
}

function renderPage(host, page, space) {
  document.title = `${page.title} · 文库`
  const writable = page.writable && !page.deleted && !state.readOnly
  const status = e('span', { class: 'save-status', role: 'status' }, writable ? '已保存' : '只读')
  const presence = e('span', { class: 'presence' })
  const title = input('title', { class: 'page-title', value: page.title, 'aria-label': '页面标题', readonly: !writable })
  const mode = page.writable && !page.deleted ? button(state.readOnly ? '阅读' : '编辑', async () => {
    if (!leaveSource()) return
    state.readOnly = !state.readOnly
    await loadWorkspace(page.id)
  }, { class: 'mode-switch', role: 'switch', 'aria-label': '编辑模式', 'aria-checked': String(!state.readOnly) }) : null
  const more = iconButton('more', '更多', () => pageMenu(page, more), { 'aria-haspopup': 'menu', 'aria-expanded': 'false' })
  const outline = page.deleted ? null : button('目录', showOutline)
  const header = e('header', { class: 'topbar' },
    e('nav', { class: 'breadcrumbs', 'aria-label': '页面路径' }, button(space?.name || '空间', () => visit(0, page.space)),
      ancestors(page).map(parent => [e('span', { 'aria-hidden': 'true' }, '/'), button(parent.title, () => visit(parent.id))])),
    e('div', { class: 'page-actions' }, presence, status,
      mode,
      !page.deleted ? button('评论', () => showComments(page)) : null,
      outline,
      !page.deleted && !page.restricted ? button('分享', () => share(page)) : null,
      more))
  const doc = e('article', { class: widePage(page) ? 'document document-wide' : 'document', 'data-page': page.id }, title)
  host.append(header, doc)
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
          state.page = remote
          state.source?.refresh()
        }
        const link = $('.tree-row .active')
        if (link && link.textContent !== remote.title) {
          link.textContent = remote.title
          link.title = remote.title
          document.title = `${remote.title} · 文库`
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
    const tools = writable ? editorToolbar(controller, page.id) : null
    const selection = selectionToolbar(controller, page)
    const source = mountSource({
      path: pageAPI(page), controller, onReload: () => loadWorkspace(page.id),
      onToggle: (active, options) => {
        editorHost.hidden = active
        status.hidden = active
        if (tools) tools.hidden = active
        selection.hidden = true
        if (outline) outline.disabled = active
        title.disabled = active
        if (!active && !options?.teardown && !controller.sourceState()) run(() => loadWorkspace(page.id))
      },
    })
    source.toggle.prepend(icon('code'))
    state.source = source
    more.before(source.toggle)
    doc.append(...[tools, editorHost, selection, source.panel].filter(Boolean))
  } else {
    doc.append(content(page.html))
    if (page.deleted && page.writable) doc.append(button('恢复页面', async () => {
      await patch(page, { deleted: false })
      await visit(page.id)
    }, { class: 'primary' }))
  }
}

function selectionToolbar(controller, page) {
  const { editor } = controller
  const bold = button('加粗', () => editor.chain().focus().toggleBold().run())
  const italic = button('斜体', () => editor.chain().focus().toggleItalic().run())
  const toolbar = e('div', { class: 'selection-tools', role: 'toolbar', 'aria-label': '选区操作', hidden: true },
    bold, italic, button('添加评论', () => showComments(page)))
  toolbar.addEventListener('mousedown', event => event.preventDefault())
  function update() {
    const range = controller.selectedRange()
    toolbar.hidden = !range || !toolbar.isConnected || (editor.isEditable && !editor.isFocused)
    if (toolbar.hidden) return
    bold.hidden = italic.hidden = !editor.isEditable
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

const widthKey = page => `wenku-full-width${basePath}:${state.user.id}:${page.id}`

function widePage(page) {
  if (!page || page.deleted) return false
  const preference = localStorage.getItem(widthKey(page))
  return preference !== '0'
}

function pageMenu(page, trigger) {
  const favorite = state.favorites.some(item => item.id === page.id)
  const wide = widePage(page)
  popoverMenu(trigger, '页面操作', [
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
    button('版本历史', () => { return showHistory(page) }),
    page.managePermissions && !page.deleted ? button('页面权限', () => editPagePermissions(page)) : null,
    !page.deleted ? button('页面详情', () => { return details(page) }) : null,
    page.writable && !page.deleted ? button('创建子页面', () => { return createPage(page.id) }) : null,
    page.writable && !page.deleted && !page.restricted ? button('移动页面', () => { return movePage(page) }) : null,
    page.writable && !page.deleted && !page.restricted ? button('复制页面', async () => {
      await state.controller?.sync()
      const copy = await put(pageAPI(page, '/copy'), { space: page.space, parent: page.parent })
      await visit(copy.id)
    }) : null,
    !page.deleted ? button('导出', () => exportMenu(page)) : null,
    !page.deleted ? button('复制为 Markdown', () => copyPageMarkdown(page)) : null,
    !page.deleted ? button('打印为 PDF', () => window.print()) : null,
    page.writable && page.deleted ? button('永久删除', () => confirmTrashDeletion(state.spaces.find(space => space.id === page.space), page)) : null,
    page.writable && !page.deleted ? button('移入回收站', async () => {
      if (!(await flushEditor())) return
      await patch(page, { deleted: true })
      await visit(0)
    }) : null], 'end')
}

async function editPagePermissions(page) {
  const endpoint = pageAPI(page, '/permissions')
  const data = await api(endpoint)
  const principals = new Map([
    ...data.users.map(user => [`user:${user.id}`, { ...user, type: '用户' }]),
    ...data.groups.map(group => [`group:${group.id}`, { ...group, type: '用户组' }]),
  ])
  const roles = [['view', '可查看'], ['edit', '可编辑'], ['none', '不可查看']]
  const roleLabels = new Map(roles)
  const grants = new Map(data.grants.map(grant => [
    grant.user ? `user:${grant.user}` : `group:${grant.group}`, grant.role,
  ]))
  const matches = (principal, query) => [principal.name, principal.email, principal.type]
    .some(value => value?.toLowerCase().includes(query))
  const identity = principal => e('div', { class: 'permission-principal' },
    e('strong', {}, principal.name), principal.email ? e('span', {}, principal.email) : null)

  function paginatedList(searchLabel, entries, render) {
    const search = input('query', { type: 'search', placeholder: searchLabel, 'aria-label': searchLabel })
    const count = e('span', { role: 'status' })
    const previous = button('上一页', () => { pageIndex--; refresh() })
    const next = button('下一页', () => { pageIndex++; refresh() })
    const navigation = e('div', { class: 'permission-pagination' }, count, previous, next)
    const pageSize = 8
    let pageIndex = 0
    function refresh(reset = false) {
      if (reset) pageIndex = 0
      const query = search.value.trim().toLowerCase()
      const filtered = entries().filter(([, principal]) => matches(principal, query))
      const start = Math.min(pageIndex, Math.max(0, Math.ceil(filtered.length / pageSize) - 1)) * pageSize
      pageIndex = start / pageSize
      const items = filtered.slice(start, start + pageSize)
      count.textContent = filtered.length ? `${start + 1}–${start + items.length} / ${filtered.length}` : '0 项'
      previous.disabled = start === 0
      next.disabled = start + items.length >= filtered.length
      previous.hidden = next.hidden = filtered.length <= pageSize
      render(items)
    }
    search.addEventListener('input', () => refresh(true))
    search.addEventListener('keydown', event => { if (event.key === 'Enter') event.preventDefault() })
    function show(key) {
      search.value = ''
      pageIndex = Math.max(0, Math.floor(entries().findIndex(([value]) => value === key) / pageSize))
      refresh()
    }
    return { search, navigation, refresh, show }
  }

  const rows = e('tbody')
  const add = button([icon('plus'), '添加授权'], pickPrincipal, { class: 'permission-add' })
  const list = paginatedList('搜索已授权对象', () => [...grants.keys()].map(key => [key, principals.get(key)]), items => {
    add.disabled = grants.size >= principals.size
    rows.replaceChildren(...items.map(([key, principal]) => {
      const role = grants.get(key)
      const badge = e('span', { class: 'permission-badge', 'data-role': role }, roleLabels.get(role))
      const permission = e('td', {}, badge)
      const edit = button('编辑', () => {
        if (permission.contains(badge)) {
          const choice = select('role', roles)
          choice.setAttribute('aria-label', '权限')
          choice.value = grants.get(key)
          choice.addEventListener('change', () => grants.set(key, choice.value))
          permission.replaceChildren(choice)
          edit.textContent = '完成'
          choice.focus()
        } else {
          badge.dataset.role = grants.get(key)
          badge.textContent = roleLabels.get(grants.get(key))
          permission.replaceChildren(badge)
          edit.textContent = '编辑'
        }
      })
      const remove = iconButton('trash', '移除授权', () => {
        grants.delete(key)
        list.refresh()
        add.focus()
      })
      return e('tr', {}, e('td', {}, identity(principal)),
        e('td', { class: 'permission-type' }, principal.type), permission,
        e('td', { class: 'permission-actions' }, edit, remove))
    }))
    if (!items.length) rows.append(e('tr', { class: 'permission-empty' },
      e('td', { colspan: 4 }, grants.size ? '没有匹配的授权' : '暂无单独授权')))
  })

  function pickPrincipal() {
    const results = e('div', { class: 'permission-picker-results' })
    const picker = paginatedList('搜索用户或用户组', () => [...principals].filter(([key]) => !grants.has(key)), items => {
      results.replaceChildren(...items.map(([key, principal]) => button(
        [identity(principal), e('span', { class: 'permission-type' }, principal.type)], () => {
          grants.set(key, 'view')
          modal.close()
          list.show(key)
        }, { class: 'permission-picker-option' })))
      if (!items.length) results.append(e('p', { class: 'permission-picker-empty' }, '没有匹配的对象'))
    })
    const modal = dialog('添加授权', [picker.search, results, picker.navigation])
    modal.classList.add('permission-picker-dialog')
    picker.refresh()
    picker.search.focus()
  }

  list.refresh()
  const table = e('table', { 'aria-label': '页面授权', class: 'permission-table' },
    e('thead', {}, e('tr', {}, ['授权对象', '类型', '权限', '操作'].map(text => e('th', { scope: 'col' }, text)))), rows)
  const modal = dialog('页面权限', form(async () => {
    const changes = [...grants].map(([key, role]) => {
      const [kind, id] = key.split(':')
      return { [kind]: Number(id), role }
    })
    await put(endpoint, { restricted: changes.length > 0, grants: changes }, 'PUT')
    modal.close()
    notice('页面权限已保存')
    await visit(page.id, page.space)
  }, [
    e('p', { class: 'permission-hint' }, data.inherited ? '未单独授权时，继承上级页面授权。' : '未单独授权时，使用空间默认权限。'),
    e('div', { class: 'permission-toolbar' }, list.search, add),
    e('div', { class: 'permission-table-frame' }, table),
    list.navigation,
  ], '保存权限'))
  modal.classList.add('page-permission-dialog')
}

function share(page) {
  const current = state.page?.id === page.id ? state.page : page
  const url = `${location.origin}${appPath(`/share/${current.shareId}`)}`
  const content = current.writable ? form(async values => {
    await patch(current, { public: Boolean(values.public), descendants: Boolean(values.descendants), indexable: Boolean(values.indexable) })
    modal.close()
    await loadWorkspace(current.id)
    notice('分享设置已保存')
  }, [
    field('启用公开链接', input('public', { type: 'checkbox', checked: current.public })),
    field('包含子页面', input('descendants', { type: 'checkbox', checked: current.descendants })),
    field('允许搜索引擎索引', input('indexable', { type: 'checkbox', checked: current.indexable })),
  ], '保存设置') : null
  const modal = dialog('页面分享', [
    content,
    current.public ? e('div', { class: 'actions' },
      e('a', { href: url, target: '_blank', rel: 'noopener' }, '打开公开页'),
      button('复制链接', async () => { await navigator.clipboard.writeText(url); notice('已复制') })) : null,
  ])
}

function movePage(page) {
  const spaces = state.spaces.filter(item => item.writable)
  const picker = select('space', spaces.map(item => [item.id, item.name]))
  picker.value = String(page.space)
  const parent = select('parent', [[0, '空间根目录']])
  async function children() {
    const options = await api(`/api/pages?space=${picker.value}`)
    parent.replaceChildren(e('option', { value: 0 }, '空间根目录'),
      ...options.filter(item => item.id !== page.id).map(item => e('option', { value: item.id }, item.title)))
  }
  picker.addEventListener('change', () => run(children))
  run(children)
  const modal = dialog('移动页面', form(async values => {
    if (!(await flushEditor())) return
    await patch(page, { space: Number(values.space), parent: Number(values.parent) })
    modal.close()
    await visit(page.id)
  }, [field('目标空间', picker), field('上级页面', parent)], '移动'))
}

async function details(page) {
  const current = state.page?.id === page.id ? state.page : page
  const backlinks = await api(pageAPI(page, '/backlinks'))
  const content = current.writable ? form(async ({ tags }) => {
    await patch(current, { tags })
    modal.close()
    await loadWorkspace(current.id)
  }, [field('标签（用逗号分隔）', input('tags', { value: current.tags }))], '保存标签') : e('p', {}, current.tags || '暂无标签')
  const modal = dialog('页面详情', [content, e('h3', {}, '反向链接'),
    backlinks.length ? backlinks.map(item => button(item.title, () => { modal.close(); return visit(item.id) })) : e('p', {}, '暂无反向链接')])
}

function showOutline() {
  const headings = [...document.querySelectorAll('.document .prose :is(h1,h2,h3,h4,h5,h6)')]
  const panel = dialog('页面目录', headings.length ? e('div', { class: 'menu' }, headings.map(heading =>
    button(heading.textContent, () => {
      if (matchMedia('(max-width: 500px)').matches) panel.close()
      heading.scrollIntoView({ block: 'center' })
    }))) : e('p', {}, '此页暂无标题'), $('.workspace-main'))
}

async function downloadPage(page, query) {
  await state.controller?.sync()
  e('a', { href: appPath(pageAPI(page, `/export${query}`)), download: true }).click()
}

function exportMenu(page, includeChildren = false) {
  const modal = dialog('导出页面', form(async values => {
    const children = Boolean(values.children)
    const attachments = Boolean(values.attachments)
    const options = new URLSearchParams({ format: values.format })
    if (children || attachments) {
      options.set('zip', '1')
      options.set('children', Number(children))
      options.set('attachments', Number(attachments))
    }
    await downloadPage(page, `?${options}`)
    modal.close()
  }, [
    field('文件格式', select('format', [['markdown', 'Markdown'], ['html', 'HTML']])),
    e('label', { class: 'check-line' }, input('children', { type: 'checkbox', checked: includeChildren }), '包含子页面'),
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

function importDialog() {
  const modal = dialog('导入文件', form(async (_values, data) => {
    const result = await put(`/api/import?space=${state.space}`, data)
    modal.close()
    await loadWorkspace(state.page?.id)
    notice(`已导入 ${result.count} 个页面`)
  }, [field('Markdown、HTML 或 ZIP', input('file', { type: 'file', multiple: true, required: true, accept: '.md,.markdown,.html,.htm,.zip' }))], '导入'))
}

function showSearch(query) {
  return showDocumentSearch({ query, activeSpace: state.space, spaces: state.spaces, pages: state.pages, openPage: visit })
}

async function showHistory(page) {
  await state.controller?.sync()
  const { versions, current, currentEditors, currentEditorsComplete } = await api(pageAPI(page, '/history?compare=1'))
  return showVersionHistory({
    page, current, versions, currentEditors, currentEditorsComplete, renderContent: content,
    onRestore: async id => {
      if (!(await flushEditor())) throw new Error('源码修改尚未保存。')
      await put(pageAPI(page, '/restore'), { id })
      await loadWorkspace(page.id)
    },
  })
}

function showComments(page, commentID) {
  const existing = $('.comment-panel[open]')
  if (commentID && existing?.focusThread) {
    existing.focusThread(commentID)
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

async function showNotifications() {
  const alerts = await api('/api/notifications')
  const modal = dialog('通知', alerts.length ? e('div', { class: 'menu' },
    alerts.map(alert => button(`${alert.Seen ? '' : '● '}${alert.Actor} 在「${alert.Title}」中提及你`, () => {
      modal.close()
      return visit(alert.Page)
    })), button('全部标为已读', async () => {
      await put('/api/notifications')
      modal.close()
    })) : e('p', {}, '暂无通知'))
}

function updateWorkspaceSpace({ id, name, open }) {
  const space = state.spaces.find(item => item.id === id)
  if (!space) return
  Object.assign(space, { name, open: Boolean(open) })
  const option = $(`#workspace-sidebar select[name="space"] option[value="${id}"]`)
  if (option) option.textContent = name
  if (state.space !== id) return
  if (state.page) {
    const breadcrumb = $('.breadcrumbs > button')
    if (breadcrumb) breadcrumb.textContent = name
  } else {
    document.title = `${name} · 文库`
    const heading = $('.space-heading > h1')
    if (heading && !state.trash) heading.textContent = name
  }
}

function showAdmin(scoped = false) {
  return showAdminSettings({
    spaceID: state.space,
    scoped,
    currentUserID: state.user.id,
    onDeleteSpace: confirmSpaceDeletion,
    onUpdateSpace: updateWorkspaceSpace,
  })
}

setTheme()
boot().catch(error => {
  app.replaceChildren(e('main', { class: 'empty' }, brand(), e('h1', {}, '无法打开文库'), e('p', {}, error.message), e('a', { href: appPath('/') }, '返回首页')))
})
