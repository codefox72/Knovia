import { watchPending, refreshPending, pendingMarker, pendingOverview } from './settings-pending.js'
import { switchTrack } from './switch.js'
import { t, locale, languages } from './i18n.js'
import { accountNameField, brand, confirmPasswordMatch, newPasswordFields } from './auth.js'
import { homePage } from './space-home.js'
import { spaceShortcuts } from './space-shortcuts.js'
import { showSpaceAttachments } from './space-attachments.js'
import { notifyStorageWarning, showPersonalUsage, storageCard } from './storage.js'
import { $, api, refreshLanguage, appPath, basePath, draftStoragePath, sessionScope, workspaceScope, button, closeFloatingPanel, decorateMenu, dialog, downloadFile, element as e, field, form, htmlView, iconButton, input, menuGroup, notice, popoverMenu, revealCurrent, run, userName, pageTitle } from './dom.js'
import { activateDrawerPane, closeDrawerPane, openDrawerPane } from './page-drawer.js'
import { select } from './select.js'
import { directoryWindow } from './directory-window.js'
import { enableSidebarResize } from './sidebar-resize.js'
import { showMyTasks, restoreTasks } from './page-tasks.js'
import { mountBlockLinks } from './block-links.js'
import { documentHeadings } from './document-headings.js'
import { printDocument, renderBlocks } from './blocks.js'
import { editorToolbar, mountEditor, titleField } from './editor.js'
import { pageWatchAction } from './page-watch.js'
import { showVersionHistory } from './history.js'
import { attachmentDownloadURL, handleAttachmentClick, showAttachments } from './attachments.js'
import { leaveSpace, spaceFields, presets, summary, can, operationNames } from './space-access.js'
import { showCommentsPanel } from './comments.js'
import './comments.css'
import { icon } from './icons.js'
import { mountSource } from './source.js'
import { requestSpaceDeletion, retentionNotice, spaceDeletionPolicy, trashDeadline } from './trash.js'
import { compactSettings, leaveSettingsHistory, managedApplication, navigateSettings, prepareSettingsHistory, restoreSettingsPanels, settingsLink, settingsPanel, settingsShell } from './settings.js'
import { showDocumentSearch } from './search.js'
import { searchBeforeRestore, showSearchLocation } from './search-location.js'
import { reviewOverview } from './review-overview.js'
import { verificationBadge } from './page-verification.js'
import './page-feedback.css'
import './page-archive.css'
import { pagePerson, pageWordCount, showPageDetails } from './page-details.js'
import { saveWithPermissionPreview, showPagePermissions } from './permission-ui.js'
import { editReviewPolicy, publishedReviewBanner, showPageReview } from './page-review.js'
import { showReviewRecords } from './review-records.js'
import { readingPosition, resumeReadingPosition } from './reading-position.js'
import { forgetSpace, isLocalDraftKey, readLastPage, readLastSpace, readingHistory, recentSpaceIDs, saveLastSpace } from './local-storage.js'
import { notificationButton, refreshNotifications, showNotifications, watchNotifications } from './notifications.js'
import './workspace.css'
import './document-actions.css'
import { managePageShare, spaceShares } from './external-shares.js'
import { pageShareBadge, refreshShareBadge, watchPageShareStatus } from './page-share-badge.js'
import { configurePageLinkOrigin } from './page-link-routes.js'
import { configureWebsitePreviews, renderWebsitePreviews } from './website-previews.js'

const app = $('#app')
const state = { user: null, version: '', canCreateSpace: true, spaces: [], space: 0, pages: [], favorites: [], page: null, controller: null, trash: false, route: 0, navigation: 0, readOnly: true, sidebarCollapsed: false, comments: [], source: null }
const expandedPages = new Set()
const pageTreeOffsets = new Map()
let profile = { jobTitle: '', bio: '', hasAvatar: false }
let avatarRevision = 0
let preferences = { theme: localStorage.getItem('knovia-theme') || 'system', fullWidth: true, editMode: false, toolbar: false }
let dismissedOutline = 0
let displayedPosition = 0
let restoringPosition = null
let pendingVisit
const time = unix => new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' }).format(new Date(unix * 1000))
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
      link.after(e('a', { class: 'attachment-download', href, download: true, 'aria-label': t('下载附件') }, t('下载')))
    }
  }
  root.addEventListener('click', handleAttachmentClick)
  renderBlocks(root)
  renderWebsitePreviews(root)
  return root
}

export async function openWorkspace(session, savedPreferences, details) {
  configurePageLinkOrigin(session.siteOrigin)
  state.user = session.user
  state.externalEmbeddings = session.externalEmbeddings
  state.answerMode = session.externalAnswers === true ? 'external' : session.localAnswers === true ? 'local' : null
  state.recent = readingHistory(localStorage, basePath, state.user.id)
  window.addEventListener('storage', event => {
    if (state.recent.owns(event.key)) updateContinueReading()
  })
  window.addEventListener('pagehide', saveReadingPosition)
  state.version = session.version
  state.defaultLanguage = session.defaultLanguage
  state.canCreateSpace = session.canCreateSpace ?? true
  if (details) profile = details
  if (savedPreferences) {
    preferences = savedPreferences
    configureWebsitePreviews(preferences.linkPreviews)
    setTheme()
  }
  state.readOnly = !preferences.editMode
  await loadWorkspaceURL(new URL(location.href))
  if (!new URL(location.href).searchParams.has('settings')) notifyStorageWarning(state.space).catch(() => {})
  watchPending(state.user.id)
  window.addEventListener('focus', refreshSession)
  window.addEventListener('scroll', () => {
    $('.page-tools')?.classList.toggle('scrolled', window.scrollY > 0)
  }, { passive: true })
  window.setInterval(refreshSpaceAccess, 30000)
  document.addEventListener('visibilitychange', refreshSession)
  watchNotifications()
  watchPageShareStatus()
  window.addEventListener('popstate', () => run(async () => {
    const position = history.state?.position ?? 0
    const restored = restoringPosition === position
    restoringPosition = null
    const previous = $('.workspace')
    if (restored) {
      if (previous) previous.inert = false
      return
    }
    const navigation = ++state.navigation
    const url = new URL(location.href)
    const view = $('.settings-view')
    const base = new URL(url)
    base.searchParams.delete('deletionRequest')
    base.searchParams.delete('signupRequest')
    if (view && view.dataset.url === base.href) {
      restoreSettingsPanels(view)
      prepareSettingsHistory(url.searchParams.get('settings'))
      return
    }
    // Back and Forward change the URL before the page has been authorized.
    // Don't let a mode switch on the old page take over the new history entry.
    closeFloatingPanel()
    if (previous) previous.inert = true
    let loaded = false
    try {
      loaded = await loadWorkspaceURL(url, true) !== false
    } finally {
      if (!loaded && navigation === state.navigation && previous?.isConnected && displayedPosition !== position) {
        restoringPosition = displayedPosition
        history.go(displayedPosition - position)
      } else if (previous && navigation === state.navigation) {
        previous.inert = false
      }
    }
  }))
  window.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !event.defaultPrevented && !$('dialog[open], .insert-menu, .action-popover')) {
      $('.workspace.mobile-nav-open .mobile-nav-toggle')?.click()
    }
    if (!state.space || $('.settings-layout') || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k' || $('dialog[open]:not(.side-panel), .insert-menu, .action-popover')) return
    event.preventDefault()
    if ($('.workspace[inert]')) return
    run(() => showSearch(''))
  })
}

async function leaveSource(keepOpen = false) {
  const source = state.source
  if (!source) return true
  if (!(await source.prepareLeave())) return false
  // Keep the source editor usable if opening the destination fails. Remaining
  // changes here mean that the user explicitly confirmed discarding them.
  if (keepOpen) {
    if (state.source === source && source.hasChanges()) source.discard()
    return true
  }
  if (state.source === source) {
    source.destroy()
    state.source = null
  }
  return !state.source
}

async function flushEditor({ route = state.route, close = true, previous } = {}) {
  while (route === state.route) {
    if ($('.document[data-composing]')) throw new Error(t('草稿尚未保存，请等待同步后重试。'))
    if (state.source && !state.source.panel.hidden && !(await leaveSource(true))) return false
    if (route !== state.route) return false
    const controller = state.controller
    const saved = await controller?.prepareLeave(previous?.controller === controller ? previous?.saved : undefined)
    if (route !== state.route) return false
    // Restores and policy changes can replace the editor during a save.
    if (state.controller !== controller || state.source?.hasChanges() || $('.document[data-composing]')) continue
    if (close) {
      if (controller) saveReadingPosition()
      state.source?.destroy()
      state.source = null
      controller?.close()
      state.controller = null
    }
    return { controller, saved }
  }
  return false
}

async function loadWorkspaceURL(url, fromHistory = false) {
  const page = Number(url.searchParams.get('page'))
  const space = Number(url.searchParams.get('space'))
  const trash = url.searchParams.get('trash') === '1'
  const remembered = !page && !space && !trash ? readLastSpace(localStorage, basePath, state.user.id) : 0
  const loading = loadWorkspace(page, space || remembered, { fromHistory, trash, readOnly: !preferences.editMode })
  const route = state.route
  if (!await loading || route !== state.route) return false
  const restore = history.state?.dashboard
  if (restore && restore.workspaceScope === workspaceScope && !url.searchParams.has('settings')) {
    const entry = { ...history.state }
    delete entry.dashboard
    history.replaceState(entry, '')
    return openDashboard(restore)
  }
  // A stale last-space preference can make loadWorkspace repair the URL.
  // Consume the inbox flag on this navigation only, keeping the repair.
  if (url.searchParams.get('notifications') === '1') {
    const current = new URL(location.href)
    if (current.searchParams.has('settings') || current.searchParams.get('notifications') !== '1') return
    current.searchParams.delete('notifications')
    history.replaceState(history.state, '', current)
    return showNotifications(openNotification)
  }
  if (location.href !== url.href || url.searchParams.has('settings')) return
  if (state.page?.id === page && url.searchParams.has('version')) {
    const version = url.searchParams.get('version')
    const unavailable = t('该版本不存在或你没有历史查看权限。')
    if (url.searchParams.getAll('version').length !== 1 || !/^[1-9]\d*$/.test(version) || !Number.isSafeInteger(Number(version))) return notice(unavailable)
    try {
      await showHistory(state.page, { version })
    } catch (error) {
      if (location.href === url.href) notice(error.status === 404 ? unavailable : error.message)
    }
    return
  }
  if (state.page?.id === page && url.searchParams.has('block')) {
    const outline = $('.workspace-main .outline-panel')
    if (outline && getComputedStyle(outline.closest('.side-panel')).position === 'fixed') closeDrawerPane(outline)
    state.controller?.blockLinks.follow(url.searchParams)
  }
  const comment = Number(url.searchParams.get('comment'))
  if (comment && state.page?.id === page) showComments(state.page, comment)
  const target = /^([a-zA-Z]+)-(\d+)$/.exec(url.searchParams.get('notice'))
  if (!target) return
  url.searchParams.delete('notice')
  history.replaceState(history.state, '', url)
  try {
    const alert = await api(`/api/notifications/${target[1]}/${target[2]}`)
    if (location.href !== url.href) return
    if (alert.Kind === 'shareInvite' || !alert.Page) return showNotifications(openNotification, { initialAlert: alert })
    await openNotification(alert)
    if (!alert.Seen) {
      await api(`/api/notifications/${alert.Kind}/${alert.ID}/read`, { method: 'POST' })
      void refreshNotifications()
    }
  } catch (error) {
    notice(error.status === 404 ? t('这条通知已失效或你已无权查看。') : error.message)
  }
}

// Hold just the active tree in memory. Every reuse still requires a fresh
// permission-checked response. A late response can't fill another scope's slot.
let directory
function spaceContents(space, trash) {
  const scope = `${state.user.id}:${space}:${trash}`
  if (directory?.scope !== scope) directory = { scope }
  return space ? [
    api(`/api/pages?space=${space}&trash=${trash ? 1 : 0}`, { snapshot: directory }),
    api(`/api/favorites?space=${space}`),
  ] : [[], []]
}

function recentAvailableSpace(spaces) {
  const recent = recentSpaceIDs(localStorage, basePath, state.user.id)
  const last = recent.find(id => spaces.some(space => space.id === id))
  if (last) return last
  return spaces.reduce((latest, space) => !latest || space.lastVisit > latest.lastVisit ? space : latest, null)?.id || 0
}

async function loadWorkspace(id = 0, requestedSpace = 0, { fromHistory = false, trash = state.trash, readOnly = state.readOnly, url, spaceRequest } = {}) {
  const route = ++state.route
  if (state.answerMode) $('.local-answers[open]')?.close()
  dismissMyPermissions()
  const previous = await flushEditor({ route, close: false })
  if (!previous || route !== state.route) return
  let spaces = await api('/api/spaces')
  if (route !== state.route) return
  // Settings copy the document's history state. Check its space before
  // reopening the document, including entries behind the settings screen.
  const pageSpace = id && !url && (history.state?.pageSpace || (state.page?.id === id ? state.space : 0))
  const available = spaceID => spaces.some(item => item.id === spaceID)
  let page = null, space, contents
  const chooseSpace = () => page?.space || (available(requestedSpace) && requestedSpace) ||
    (available(state.space) && state.space) || recentAvailableSpace(spaces)
  try {
    if (id && (!pageSpace || available(pageSpace))) {
      page = await api(`/api/pages/${id}`)
      if (route !== state.route) return
    }
    space = chooseSpace()
    if (!page && (id || (requestedSpace && space !== requestedSpace))) trash = false
    if (trash && !spaces.find(s => s.id === space)?.manageable) trash = false
    if (!page || page.deleted) contents = await Promise.all(spaceContents(space, trash))
  } catch (error) {
    if (route !== state.route) return
    // A space can disappear between requests. Keep errors for new document
    // links and for failures unrelated to an unavailable history target.
    if (error.status !== 404) throw error
    if (id && !fromHistory && !pageSpace) {
      if (!url && !page && Number.isSafeInteger(id) && id > 0) error.requestPage = id
      throw error
    }
    spaces = await api('/api/spaces')
    if (route !== state.route) return
    if (available(page?.space || space)) throw error
    page = null
    space = chooseSpace()
    trash = false
    contents = await Promise.all(spaceContents(space, trash))
  }
  if (!(await flushEditor({ route, previous })) || route !== state.route) return
  // Only reuse the visible sidebar in its own space and trash scope. Live
  // documents refresh it independently after mounting the authorized page.
  const sameScope = space === state.space && trash === state.trash
  const [pages, favorites] = contents ?? (sameScope ? [state.pages, state.favorites] : [[], []])
  if (page?.id !== state.page?.id) dismissedOutline = 0
  const entering = space && space !== state.space
  if (entering && (state.space || performance.getEntriesByType('navigation')[0]?.type !== 'reload')) {
    const item = spaces.find(s => s.id === space)
    if (item) {
      item.visits = (item.visits || 0) + 1
      item.lastVisit = Date.now()
      // Recording a preference must not delay navigation or reopen a failed route.
      void put(`/api/spaces/${space}/visit`).catch(() => {})
    }
  }
  for (const previous of new Set([state.space, requestedSpace, pageSpace])) {
    if (previous && !available(previous)) forgetSpace(localStorage, basePath, state.user.id, previous)
  }
  Object.assign(state, { spaces, space, pages, favorites, loadingFavorites: null, page, comments: [], trash, readOnly })
  if (url) {
    const entry = { position: (history.state?.position ?? 0) + 1 }
    if (spaceRequest && url.searchParams.has('settings')) {
      entry.settingsNavigation = { workspace: 1, home: null, details: [], application: spaceRequest }
    } else if (spaceRequest) entry.spaceRequest = spaceRequest
    history.pushState(entry, '', url)
  }
  displayedPosition = history.state?.position ?? 0
  const currentURL = new URL(location.href)
  if (page && history.state?.pageSpace !== page.space) {
    history.replaceState({ ...history.state, pageSpace: page.space }, '', currentURL)
  } else if (!page && (id || (requestedSpace && space !== requestedSpace) || (!trash && currentURL.searchParams.has('trash')))) {
    currentURL.searchParams.delete('page')
    currentURL.searchParams.delete('comment')
    currentURL.searchParams.delete('block')
    currentURL.searchParams.delete('version')
    currentURL.searchParams.delete('trash')
    if (space) currentURL.searchParams.set('space', space)
    else currentURL.searchParams.delete('space')
    const entry = { ...history.state }
    delete entry.pageSpace
    history.replaceState(entry, '', currentURL)
  }
  if (space) saveLastSpace(localStorage, basePath, state.user.id, space)
  for (const ancestor of ancestors(page, pages)) expandedPages.add(ancestor.id)
  renderWorkspace()
  return true
}

function workspaceURL(id, space, trash) {
  const params = new URLSearchParams()
  if (id) params.set('page', id)
  else if (space) params.set('space', space)
  if (trash) params.set('trash', '1')
  return appPath(params.size ? `/?${params}` : '/')
}

function showPendingVisit() {
  if (pendingVisit?.navigation !== state.navigation) return
  const link = $(`.tree-link[data-page="${pendingVisit.id}"]`)
  if (!link) return
  $('.tree-link.active')?.classList.remove('active')
  link.classList.add('active')
  if (pendingVisit.loading) link.after(pendingVisit.loading)
}

async function visit(id, space = 0, trash = false, { home, spaceRequest, readOnly = !preferences.editMode } = {}) {
  if ($('.workspace[inert]')) return
  const navigation = ++state.navigation
  closeFloatingPanel()
  const url = new URL(workspaceURL(id, space, trash), location.href)
  if (home) url.searchParams.set('home', home)
  else if (spaceRequest) url.searchParams.set('settings', 'managed')
  const switching = space && space !== state.space ? $('.workspace') : null
  if (switching) switching.inert = true
  pendingVisit?.loading?.remove()
  const visit = pendingVisit = { navigation, id }
  showPendingVisit()
  const timer = setTimeout(() => {
    if (navigation !== state.navigation) return
    visit.loading = e('span', { class: 'save-status', role: 'status' }, t('正在加载…'))
    showPendingVisit()
  }, 150)
  try {
    return await loadWorkspace(id, space, { url, trash, readOnly, spaceRequest })
  } catch (error) {
    if (navigation === state.navigation) throw error
  } finally {
    clearTimeout(timer)
    visit.loading?.remove()
    if (pendingVisit === visit) {
      pendingVisit = null
      $('.tree-link.active')?.classList.remove('active')
      $('.tree-link[aria-current]')?.classList.add('active')
    }
    if (switching && navigation === state.navigation) switching.inert = false
  }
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

function archiveAction(page) {
  if (page.deleted || !state.spaces.some(space => space.id === page.space && space.manageable)) return null
  return button(page.archivedAt ? t('恢复归档') : t('归档页面'), async () => {
    const route = state.route
    if (!await flushEditor({ route, close: false })) return
    const { showArchive } = await import('./page-archive.js')
    if (route !== state.route) return
    return showArchive(page, state.user.id, () => {
      if (route === state.route) return loadWorkspace(state.page?.id, page.space)
    })
  }, { 'aria-haspopup': 'dialog' })
}

function treeBatchAction(page) {
  const space = state.spaces.find(space => space.id === page.space)
  if (!space || !(space.manageable || can(page, 'read') && (can(page, 'properties') || can(page, 'move')))) return null
  return button(t('批量操作'), async () => {
    const route = state.route
    if (!await flushEditor({ route, close: false })) return
    const refresh = () => {
      if (state.route === route) run(() => loadWorkspace(state.page?.id, space.id))
    }
    if (page.archivedAt) {
      const { showMaintenance } = await import('./maintenance.js')
      if (state.route === route) return showMaintenance(space, state.user.id, state.pages,
        id => visit(id, space.id), () => feedbackWork(space), refresh, page.id)
    } else {
      const { showTreeBatch } = await import('./tree-batch.js')
      if (state.route === route) return showTreeBatch(space, state.user.id, page.id, refresh)
    }
  }, { 'aria-haspopup': 'dialog' })
}

function treeTitle(page) {
  return page.archivedAt && !page.deleted ? t('已归档的上级') : pageTitle(page.title)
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
    if (parent && !can(pagesByID.get(parent), 'create')) return null
    for (let ancestor = pagesByID.get(parent); ancestor; ancestor = pagesByID.get(ancestor.parent)) {
      if (ancestor.id === moving.id) return null
    }
    return { placement, parent }
  }

  const renamed = new Map()
  const windowed = state.pages.length > 300
  let viewport
  function branch(parent, level = 0) {
    return (rows.get(parent) || []).flatMap(page => makeRow(page, level))
  }
  function makeRow(page, level) {
    const current = page.id === state.page?.id
    const label = page.archivedAt ? treeTitle(page) : pageTitle(renamed.get(page.id) ?? (current ? state.page.title : page.title))
    const pending = pendingVisit && pendingVisit.navigation === state.navigation && pendingVisit.id === page.id
    if (pending) $('.tree-link.active', tree)?.classList.remove('active')
    const link = button(label, () => visit(page.id, 0, state.trash), {
      class: (pending || current && !pendingVisit) ? 'active tree-link' : 'tree-link', title: label, 'data-page': page.id,
    })
    if (current) link.setAttribute('aria-current', 'page')
    const folder = rows.has(page.id)
    const toggle = folder ? button(icon('chevron'), () => {
      if (expandedPages.has(page.id)) expandedPages.delete(page.id)
      else expandedPages.add(page.id)
      const expanded = expandedPages.has(page.id)
      toggle.setAttribute('aria-expanded', String(expanded))
      if (windowed) return viewport.rebuild()
      if (expanded && !children.hasChildNodes()) children.append(...branch(page.id, level + 1))
      children.hidden = !expanded
    }, { class: 'tree-toggle', 'aria-label': t`${label}的子页面`, 'aria-expanded': String(expandedPages.has(page.id)) })
      : e('span', { class: 'tree-toggle', 'aria-hidden': 'true' }, icon('file'))
    const add = !state.trash && can(page, 'create') ? button('+', () => createPage(page.id), { class: 'tree-add', 'aria-label': t`在${label}下新建子页面` }) : null
    const actions = !state.trash ? iconButton('more', t`${label}的页面操作`, () => {
      popoverMenu(actions, t('侧栏页面操作'), [button(t('导出页面'), () => exportMenu(page, true)), archiveAction(page), treeBatchAction(page)])
    }, { class: 'tree-actions icon-button', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }) : null
    const indent = Math.min(level, 10) * 14
    const row = e('div', { class: 'tree-row', draggable: String(Boolean(!state.trash && (can(page, 'move') || can(page, 'sort')))), style: `padding-left:${indent}px` }, toggle, link, actions, add)
    if (pending && pendingVisit.loading) link.after(pendingVisit.loading)
    const children = folder && !windowed ? e('div', { hidden: !expandedPages.has(page.id) },
      expandedPages.has(page.id) ? branch(page.id, level + 1) : null) : null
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
      const lastChild = target.placement !== 'after' ? null : windowed ? viewport.lastChild(page.id) : children && !children.hidden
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
          const destination = parent ? pageTitle(pagesByID.get(parent)?.title) : state.spaces.find(space => space.id === state.space)?.name
          if (!await moveWithPermissionPreview(source, { ...values, parent }, destination)) return
        }
        if (parent) expandedPages.add(parent)
        await loadWorkspace(state.page?.id)
      })
    })
    return children ? [row, children] : [row]
  }
  const tree = e('nav', { class: 'page-tree', tabindex: 0, 'data-scope': `${state.space}:${state.trash}`,
    'aria-label': state.trash ? t('回收站') : t('页面树') })
  tree.updateTitle = (id, value) => {
    if (!pagesByID.has(id) || pagesByID.get(id).archivedAt) return
    if (pagesByID.get(id).title !== value) renamed.set(id, value)
    else renamed.delete(id)
    const label = pageTitle(value)
    const link = $(`.tree-link[data-page="${id}"]`, tree)
    if (!link || link.title === label) return
    link.textContent = link.title = label
    const row = link.parentElement
    $('button.tree-toggle', row)?.setAttribute('aria-label', t`${label}的子页面`)
    $('.tree-add', row)?.setAttribute('aria-label', t`在${label}下新建子页面`)
    const actions = $('.tree-actions', row)
    if (actions) {
      actions.title = t`${label}的页面操作`
      actions.setAttribute('aria-label', actions.title)
    }
  }
  if (windowed) viewport = directoryWindow(tree, rows, expandedPages, state.page?.id, (page, level) => makeRow(page, level)[0])
  else tree.append(...branch(0))
  tree.addEventListener('dragover', event => {
    if (!event.target.closest('.tree-row')) clearIndicator()
  })
  tree.addEventListener('dragleave', event => {
    if (!tree.contains(event.relatedTarget)) clearIndicator()
  })
  return tree
}

function readingRange() {
  return Math.max(0, document.documentElement.scrollHeight - window.innerHeight)
}

function updateContinueReading() {
  const last = $('.home-continue [data-resume]')
  if (last && !state.recent.entries().some(item => item.id === Number(last.dataset.resume))) last.remove()
}

function saveReadingPosition() {
  if (!state.page || state.trash || state.page.deleted || state.page.archivedAt || !$('.document .tiptap') || state.source?.panel?.hidden === false) return
  const range = readingRange()
  if (!state.recent.enabled()) return
  state.recent.position(state.page.id, range ? window.scrollY / range : 0, readingPosition(state.controller))
}

async function continueReading(id) {
  const record = state.recent.entries().find(item => item.id === id)
  if (!await visit(id) || !record || !(record.offset || record.block)) return
  const current = state.controller
  requestAnimationFrame(() => {
    if (current && state.page?.id === id && state.controller === current) resumeReadingPosition(current, record)
  })
}

function renderWorkspace() {
  closeFloatingPanel()
  const previousTree = $('.page-tree', app)
  if (previousTree?.clientHeight) pageTreeOffsets.set(previousTree.dataset.scope, previousTree.scrollTop)
  const settings = new URLSearchParams(location.search).get('settings')
  if (settings) return renderSettings(settings)
  const returningFromSettings = !!$('.settings-layout')
  const space = state.spaces.find(item => item.id === state.space)
  const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘ K' : 'Ctrl K'
  const sidebarBrand = e('div', { class: 'sidebar-brand' }, brand(state.version))
  const overview = button([icon('home'), t('首页')], () => visit(0, space?.id), {
    class: 'sidebar-item has-icon', 'aria-current': !state.page && !state.trash ? 'page' : null,
  })
  const search = button([icon('search'), e('span', {}, t('搜索文档')), e('kbd', { 'aria-hidden': 'true' }, shortcut)],
    () => showSearch(''), { class: 'sidebar-item workspace-search', 'aria-keyshortcuts': 'Control+K Meta+K', 'aria-haspopup': 'dialog' })
  const settingsButton = button([icon('settings'), t('设置')], () => showSettings(compactSettings() ? 'home' : 'profile'),
    { class: 'sidebar-item has-icon' })
  const dashboard = button([icon('list'), t('我的工作台'), pendingMarker(['dashboard'], true)], () => openDashboard(),
    { class: 'sidebar-item has-icon', 'data-dashboard': true, 'aria-label': t('我的工作台'), 'aria-haspopup': 'dialog' })
  const answers = state.answerMode ? answerButton() : null
  const mainNav = e('nav', { class: 'sidebar-primary', 'aria-label': t('Knovia 菜单') }, overview, dashboard, space ? search : null, answers, settingsButton)
  const spaceMenu = space ? iconButton('more', t('空间菜单'), () => showSpaceMenu(space, spaceMenu),
    { class: 'icon-button space-menu-trigger', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }) : null
  const reuse = state.page && !state.page.deleted && previousTree?.dataset.scope === `${state.space}:${state.trash}`
  const tree = reuse ? previousTree : space ? pageTree() : null
  if (reuse) {
    $('.tree-link.active', tree)?.classList.remove('active')
    $('.tree-link[aria-current]', tree)?.removeAttribute('aria-current')
    tree.selectPage?.(state.page.id)
    const current = $(`.tree-link[data-page="${state.page.id}"]`, tree)
    current?.classList.add('active')
    current?.setAttribute('aria-current', 'page')
  }
  // A hidden sidebar has no scroll range. Restore once, on its first visible layout.
  let pendingTree = tree
  function restoreTreePosition() {
    if (!pendingTree?.clientHeight) return
    pendingTree.scrollTop = pageTreeOffsets.get(pendingTree.dataset.scope) ?? 0
    revealCurrent(pendingTree)
    pendingTree.paintRows?.()
    pendingTree = null
  }
  const side = e('aside', { class: 'sidebar', id: 'workspace-sidebar' },
    e('div', { class: 'sidebar-top' }, sidebarBrand, mainNav),
    space ? e('div', { class: 'space-picker' }, e('span', { class: 'space-picker-icon' }, icon('folder')),
      e('strong', { title: space.name }, space.name), spaceMenu) : null,
    space ? e('div', { class: 'sidebar-label' }, state.trash ? t('回收站') : t('文档', 'sidebar'),
      space?.writable && !state.trash ? iconButton('plus', t('新建页面'), () => createPage()) : null) : null,
    tree,
    e('footer', { class: 'sidebar-footer' },
      button([icon('check'), t('我的任务')], () => showMyTasks(locateTask),
        { class: 'sidebar-item has-icon', 'data-my-tasks': true, 'aria-haspopup': 'dialog' }),
      notificationButton(openNotification),
      button([avatar('sidebar-avatar'),
        e('span', { class: 'sidebar-account-name' }, state.user.name), icon('more')],
      () => showSettings('profile'), { class: 'account', title: t('个人资料') })))
  const body = e('main', { class: 'workspace-main' })
  const toggle = iconButton('panelOpen', t('导航'), () => toggleSidebar(!workspace.classList.contains('mobile-nav-open')),
    { class: 'mobile-nav-toggle icon-button', 'aria-expanded': 'false', 'aria-controls': side.id })
  const desktopToggle = iconButton(state.sidebarCollapsed ? 'panelOpen' : 'panelClose', state.sidebarCollapsed ? t('展开导航') : t('收起导航'), () => {
    state.sidebarCollapsed = !state.sidebarCollapsed
    workspace.classList.toggle('sidebar-collapsed', state.sidebarCollapsed)
    const label = state.sidebarCollapsed ? t('展开导航') : t('收起导航')
    desktopToggle.replaceChildren(icon(state.sidebarCollapsed ? 'panelOpen' : 'panelClose'))
    desktopToggle.setAttribute('aria-label', label)
    desktopToggle.title = label
    desktopToggle.setAttribute('aria-expanded', String(!state.sidebarCollapsed))
    placeDesktopToggle()
    restoreTreePosition()
    desktopToggle.focus({ preventScroll: true })
  }, { class: 'desktop-nav-toggle icon-button', 'aria-expanded': String(!state.sidebarCollapsed), 'aria-controls': side.id })
  const navigationControls = e('div', { class: 'workspace-nav-controls' }, toggle)
  function placeDesktopToggle() {
    const parent = state.sidebarCollapsed ? navigationControls : sidebarBrand
    parent.append(desktopToggle)
  }
  placeDesktopToggle()
  const backdrop = button('', () => toggleSidebar(false), { class: 'mobile-nav-backdrop', 'aria-label': t('关闭导航'), tabindex: -1 })
  const workspace = e('div', { class: state.sidebarCollapsed ? 'workspace sidebar-collapsed' : 'workspace' }, side, body, backdrop)
  function toggleSidebar(open) {
    workspace.classList.toggle('mobile-nav-open', open)
    toggle.setAttribute('aria-expanded', String(open))
    restoreTreePosition()
    if (open) overview.focus()
    else toggle.focus()
  }
  if (!state.page && !state.trash && space) navigationControls.append(e('span', { class: 'mobile-space-name' }, space.name))
  body.append(navigationControls)
  app.replaceChildren(workspace)
  enableSidebarResize(workspace, side)
  restoreTreePosition()
  void refreshNotifications()
  if (returningFromSettings) void refreshPending()
  if (state.page) {
    const updatePath = renderPage(body, state.page, space)
    if (!state.page.deleted && !state.page.archivedAt && !state.trash) {
      requestAnimationFrame(() => {
        if (workspace.isConnected && !document.hidden) state.recent.visit(state.page)
      })
    }
    $('.breadcrumbs', body).prepend(navigationControls)
    if (!state.page.deleted) refreshPageSidebar(workspace, pages => {
      const selected = $('.tree-link[aria-current]', tree)
      if (pages === state.pages && selected && !selected.closest('[hidden]')) return
      if (tree.clientHeight && tree.childElementCount) pageTreeOffsets.set(tree.dataset.scope, tree.scrollTop)
      state.pages = pages
      for (const ancestor of ancestors(state.page)) expandedPages.add(ancestor.id)
      pendingTree = pageTree()
      tree.replaceWith(pendingTree)
      showPendingVisit()
      restoreTreePosition()
      updatePath()
    })
  } else renderOverview(body, space)
  if (returningFromSettings) {
    void refreshSession()
    const target = toggle.getClientRects().length ? toggle : state.sidebarCollapsed ? desktopToggle : settingsButton
    target.focus({ preventScroll: true })
  }
}

function trackFavorites(request) {
  state.loadingFavorites = request
  const finish = items => {
    if (state.loadingFavorites !== request) return
    state.loadingFavorites = null
    state.favorites = items
  }
  // A failed request leaves the membership unknown. Retry on the next menu open.
  request.then(finish, () => finish(null))
  return request
}

function refreshPageSidebar(workspace, updateTree) {
  const { page, controller, comments } = state
  const [pages, saved] = spaceContents(state.space, state.trash)
  const active = () => workspace.isConnected && controller === state.controller
  const failed = error => { if (active()) notice(error.message) }
  pages.then(items => {
    if (active()) updateTree(items)
  }).catch(error => {
    if (active() && [401, 403, 404].includes(error.status)) updateTree([])
    failed(error)
  })
  trackFavorites(saved).catch(failed)
  api(pageAPI(page, '/comments')).then(items => {
    // A drawer mutation or source replacement can finish before this read.
    if (!active() || state.comments !== comments || state.page.epoch !== page.epoch) return
    state.comments = items
    controller.setComments(items)
  }).catch(failed)
}

function trashReturnButton(space) {
  return button([icon('back'), t('返回')], () => visit(0, space.id), { class: 'has-icon trash-return' })
}

async function feedbackWork(space) {
  const userId = state.user.id
  const active = () => space.id === state.space && state.spaces.includes(space) && state.user.id === userId
  const { showFeedbackWork } = await import('./page-feedback.js')
  if (active()) return showFeedbackWork(space, userId, active, async item => {
    await visit(item.page, space.id)
    if (state.page?.id === item.page) return pageFeedback(item.page, { id: item.id })
  })
}

async function pageFeedback(pageId, { block, id } = {}) {
  const controller = state.controller
  const userId = state.user.id
  const active = () => controller === state.controller && state.page?.id === pageId && state.user.id === userId
  if (!controller || !active() || state.page.deleted || state.page.archivedAt || !state.source?.panel.hidden) return
  const { showPageFeedback } = await import('./page-feedback.js')
  if (!active()) return
  const source = controller.sourceState()
  if (!source || source.pending || source.localDraft || source.revision !== state.page.revision || source.epoch !== state.page.epoch) {
    return notice(t('草稿尚未保存，请等待同步后重试。'))
  }
  return showPageFeedback({ page: state.page, userId, block, id, active,
    locate: block => controller.blockLinks.follow(new URLSearchParams({ block })),
    history: version => showHistory(state.page, { version }),
  })
}

function spaceCommands(space) {
  const quick = [], more = []
  const add = (group, glyph, label, action, disabled = false) => group.push(button([icon(glyph), label], () => {
    if (space.id === state.space && state.spaces.includes(space)) return action()
  }, { class: 'has-icon', disabled }))
  if (state.trash) {
    add(quick, 'home', t('返回页面'), () => visit(0, space.id))
  } else {
    if (space.manageable) add(quick, 'settings', t('空间设置'), () => showSettings('managed'))
    if (space.manageable) add(quick, 'clock', t('空间审计'), () => showSettings('space-audit'))
    if (space.manageable) add(quick, 'list', t('维护中心'), async () => {
      const { showMaintenance } = await import('./maintenance.js')
      if (space.id === state.space && state.spaces.includes(space)) {
        await showMaintenance(space, state.user.id, state.pages, id => visit(id, space.id), () => feedbackWork(space), () => {
          if (space.id === state.space && !state.page) run(() => loadWorkspace(0, space.id))
        })
      }
    })
    else add(quick, 'comment', t('内容反馈'), () => feedbackWork(space))
    if (space.manageable) add(quick, 'settings', t('管理标签'), async () => {
      const { manageTags } = await import('./space-tags.js')
      await manageTags(space, state.user.id, () => {
        if (space.id === state.space && !state.page) run(() => loadWorkspace(0, space.id))
      })
    })
    if (can(space, 'import')) add(quick, 'upload', t('导入文件'), () => importDialog(space.id))
    if (can(space, 'export')) add(quick, 'download', t('导出空间'), () => exportSpaceMenu(space))
    add(quick, 'clip', t('空间附件'), () => showSpaceAttachments(space, async target => {
      await visit(target.id, space.id, !!target.deleted)
      if (target.version && state.page?.id === target.id) await showHistory(state.page, { version: target.version })
    }, () => {
      if (!state.page && space.id === state.space && !state.trash) return loadWorkspace(0, space.id)
    }))
    if (space.manageable) add(quick, 'trash', t('回收站'), () => visit(0, space.id, true))
    add(more, 'back', space.manageable ? t('退出空间管理') : t('退出空间'), () => leaveSpace(space, visit))
    if (!space.manageable) {
      if (state.user.admin) add(more, 'trash', t('删除整个空间'), () => confirmSpaceDeletion(space))
      else add(more, 'file', space.deletionPending ? t('删除申请待确认') : t('申请删除空间'),
        () => requestSpaceDeletion(space, shortDialog, () => { space.deletionPending = true }), space.deletionPending)
    }
  }
  return { quick, more }
}

function showSpaceMenu(space, trigger, compact = false, moreOnly = false) {
  const { quick, more } = spaceCommands(space)
  popoverMenu(trigger, compact ? t('空间操作') : moreOnly ? t('更多') : t('空间菜单'), [
    compact ? e('span', { class: 'space-menu-name' }, space.name) : null,
    moreOnly ? null : quick, more,
  ], 'end')?.classList.add('space-actions-menu')
}

function currentSpaceOverview(space, last) {
  const attrs = { class: 'has-icon', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }
  const compact = button([t('空间操作'), icon('chevron')], () => showSpaceMenu(space, compact, true), { ...attrs, class: 'has-icon compact-actions' })
  const more = button([t('更多'), icon('chevron')], () => showSpaceMenu(space, more, false, true), attrs)
  const manage = async () => {
    await showSettings('space-members')
    const section = $('.member-quotas')
    section?.scrollIntoView({ block: 'start' })
    section?.querySelector('input')?.focus({ preventScroll: true })
  }
  return e('section', { class: 'home-overview', 'aria-label': t('空间概览') },
    e('div', { class: 'home-context' },
      e('div', { class: 'home-eyebrow' }, icon('folder'), t('空间概览')),
      e('div', { class: 'home-title' }, e('h2', {}, space.name), compact),
      space.introduction ? e('p', {}, space.introduction) : null,
      space.frozen ? e('p', { role: 'status' }, t('当前没有有效空间管理员，暂时只能阅读。')) : null,
      e('section', { class: 'home-continue', 'aria-label': t('继续阅读') },
        last ? button([t('继续阅读'), e('span', {}, pageTitle(last.title)), icon('chevronRight')], () => continueReading(last.id), { class: 'has-icon', 'data-resume': last.id }) : null,
        button([icon('clock'), t('最近访问')], () => showSearch('', '', true), { class: 'has-icon' }),
        space.writable ? button([icon('file'), t('从模板创建')], () => fromTemplate(), { class: 'has-icon' }) : null,
        space.writable ? button([icon('plus'), t('新建页面')], () => createPage(), { class: 'has-icon' }) : null)),
    space.manageable ? storageCard(space, manage, () => run(() => loadWorkspace(0, space.id))) : null,
    e('div', { class: 'quick-actions' }, spaceCommands(space).quick, more))
}

function exportSpaceMenu(space) {
  shortDialog(t('导出空间'), e('div', { class: 'menu' },
    e('a', { href: appPath(`/api/spaces/${space.id}/export`) }, 'HTML ZIP'),
    e('a', { href: appPath(`/api/spaces/${space.id}/export?format=markdown`) }, 'Markdown ZIP')))
}

function renderOverview(host, space) {
  document.title = space?.name ? `${space.name} · Knovia` : 'Knovia'
  const byRecent = state.pages.filter(page => state.trash || !page.archivedAt).sort((a, b) => b.updated - a.updated || b.id - a.id)
  const updated = page => e('time', { datetime: new Date(page.updated * 1000).toISOString() }, time(page.updated))
  const pageRows = (pages, open) => e('ul', {}, pages.map(page => e('li', {},
    button([icon('file'), e('span', {}, pageTitle(page.title))], () => open(page.id)), updated(page))))
  const showPages = (title, pages, empty) => {
    const modal = dialog(title, e('div', { class: 'overview-list overview-all-pages' },
      pages.length ? pageRows(pages, id => {
        modal.close()
        return visit(id)
      }) : e('p', {}, empty)))
  }
  function dashboard() {
    const lastID = readLastPage(localStorage, basePath, state.user.id, space.id)
    const recorded = state.recent.entries().some(entry => entry.id === lastID)
    const last = recorded && byRecent.find(page => page.id === lastID)
    const openDraft = async item => {
      await visit(item.pageId, space.id)
      if (state.page?.id === item.pageId) await showPageReview(state.page, state.user, { ...pageReviewOptions(state.page), draftId: item.draftId })
    }
    const pending = e('span')
    async function refreshPending() {
      try {
        const { invitations } = await api(`/api/share-invitations?space=${space.id}`)
        const count = invitations.filter(item => item.pages.some(page => page.state === 'pending')).length
        pending.textContent = t`${count} 项待处理`
      } catch {
        pending.textContent = t('查看邀请')
      }
    }
    void refreshPending()
    const favorites = state.favorites
    return e('div', { class: 'overview-home' }, currentSpaceOverview(space, last),
      pendingOverview(state.spaces, showSettings, openDashboard),
      spaceShortcuts(space, visit, state.user.id),
      e('div', { class: 'home-grid' },
        e('section', { class: 'overview-list', 'aria-label': t('最近更新') }, e('h2', {}, icon('clock'), t('最近更新')),
          byRecent.length ? pageRows(byRecent.slice(0, 5), visit) : e('p', {}, t('暂时没有可查看的页面')),
          byRecent.length > 5 ? button(t('查看全部更新'), () => showPages(t('最近更新'), byRecent), { class: 'overview-more' }) : null),
        e('section', { class: 'overview-list', 'aria-label': t('收藏') }, e('h2', {}, icon('star'), t('收藏')),
          favorites.length ? pageRows(favorites.slice(0, 5), visit) : e('p', {}, t('此空间暂无收藏的页面。')),
          favorites.length > 5 ? button(t('查看全部收藏'), () => showPages(t('收藏'), favorites), { class: 'overview-more' }) : null),
      e('section', { class: 'overview-list', 'aria-label': t('待处理') }, e('h2', {}, icon('check'), t('待处理')),
        reviewOverview(space, openDraft),
        button([t('收到的分享邀请'), pending, icon('chevronRight')], () => {
          const inbox = showNotifications(openNotification, { filter: 'invitations', space })
          inbox.addEventListener('close', refreshPending, { once: true })
        }, { class: 'overview-task-button', 'aria-haspopup': 'dialog' })),
        e('section', { class: 'overview-list', 'aria-label': t('站外分享') },
          e('h2', {}, icon('link'), t('协作与分享')),
          button([t('站外分享'), icon('chevronRight')], () => dialog(t('站外分享'), spaceShares(space)), { class: 'overview-task-button' }))))
  }
  const trashList = () => e('section', { class: 'overview-list trash-list', 'aria-label': t('已删除页面') },
    e('p', { class: 'trash-retention' }, retentionNotice),
    byRecent.length ? e('ul', {}, byRecent.map(page => e('li', {},
      e('div', { class: 'trash-page' }, button([icon('file'), e('span', {}, pageTitle(page.title))], () => visit(page.id, 0, true)),
        e('small', { title: page.originalPath }, page.originalPath),
        page.deletedAt ? e('small', {}, page.creator ? [t`创建者 ${userName(page.creator, page.creatorSuspended)}`, ' · '] : null,
          t`${userName(page.deletedBy, page.deletedBySuspended)} 移入回收站`, ' · ', time(page.deletedAt)) : null),
      trashDeadline(page.trashExpiresAt),
      space.manageable ? iconButton('trash', t`永久删除 ${pageTitle(page.title)}`, () => confirmTrashDeletion(space, page), { class: 'icon-button trash-action' }) : null))) :
      e('p', {}, t('回收站为空。')))
  if (!state.trash || !space) {
    document.title = t('首页') + ' · Knovia'
    const recent = recentSpaceIDs(localStorage, basePath, state.user.id)
    const rank = item => recent.includes(item.id) ? recent.indexOf(item.id) : recent.length
    const spaces = [...state.spaces].sort((a, b) =>
      (b.visits || 0) - (a.visits || 0) || (b.lastVisit || 0) - (a.lastVisit || 0) || rank(a) - rank(b))
    const home = homePage({ spaces, space, visit, create: createSpace, canCreate: state.canCreateSpace, dashboard })
    if (!space) home.querySelector('.home-head').after(pendingOverview(state.spaces, showSettings, openDashboard))
    host.append(home)
    return
  }
  host.append(e('section', { class: 'space-dashboard' },
    e('header', { class: 'space-dashboard-header' },
      e('div', { class: 'space-heading' }, trashReturnButton(space), e('h1', {}, t('回收站'))),
      space.manageable && byRecent.length
        ? button([icon('trash'), t('清空回收站')], () => confirmTrashDeletion(space), { class: 'has-icon trash-action' }) : null),
    e('div', { class: 'overview-grid' }, trashList())))
}

function shortDialog(title, body) {
  const modal = dialog(title, body)
  modal.classList.add('short-dialog')
  if (body.matches('form')) {
    body.append(e('div', { class: 'actions end-actions' },
      button(t('取消'), () => modal.close()), body.querySelector('[type=submit]')))
  }
  return modal
}

function archivedDependencies(scope) {
  return scope.archived ? e('p', {}, t`已归档 ${scope.archived} 页 · 历史版本 ${scope.versions} · 保留版本 ${scope.retained} · 关联分享 ${scope.shares}`) : null
}

async function confirmPageRemoval(page, permanent = false) {
  const path = pageAPI(page, '/permanent')
  if (permanent) {
    await state.controller?.waitForUploads()
    await state.controller?.sync()
  }
  const scope = permanent ? await api(path) : null
  if (state.page?.id !== page.id) return
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  const confirm = button(permanent ? t('永久删除') : t('移入回收站'), async () => {
    if (confirm.disabled) return
    confirm.disabled = true
    try {
      if (state.page?.id !== page.id || !await leaveSource()) return
      const controller = state.controller
      await controller?.waitForUploads()
      await controller?.sync()
      if (permanent) await put(path, { preview: scope.preview }, 'DELETE')
      else await patch(page, { deleted: true })
      controller?.close()
      if (state.controller === controller) state.controller = null
      modal.close()
      await visit(0, page.space)
      notice(permanent ? t('页面已永久删除') : t('页面已移入回收站'))
    } catch (failure) {
      error.textContent = failure.message
      if (permanent && failure.status === 409) confirm.hidden = true
    } finally {
      confirm.disabled = false
    }
  }, { class: 'danger' })
  const details = permanent ? [
    e('p', {}, t`将永久删除「${pageTitle(scope.title)}」及其子页面，共 ${scope.pages} 页。`),
    scope.others ? e('p', {}, t`其中 ${scope.others} 页由其他成员创建，无需他们确认。`) : null,
    archivedDependencies(scope),
    scope.fixedShares ? e('p', {}, t`将影响 ${scope.fixedShares} 份固定交付清单，相关章节和文件将停止共享。`) : null,
    e('p', {}, t('此操作会撤销相关分享，跳过回收站，且无法恢复。')),
  ] : [
    e('p', {}, t('确定将「'), e('strong', {}, pageTitle(page.title)), t('」及其子页面移入回收站吗？')),
    e('p', {}, retentionNotice, t('站外分享链接将失效。')),
  ]
  const modal = shortDialog(permanent ? t('永久删除页面') : t('将页面移入回收站'),
    e('div', { class: 'destructive-dialog' }, details, error,
      e('div', { class: 'actions end-actions' }, button(t('取消'), () => modal.close(), { autofocus: true }), confirm)))
}

async function confirmTrashDeletion(space, page) {
  const route = state.route
  const scope = await api(`/api/spaces/${space.id}/trash/preview?userId=${state.user.id}` + (page ? '&pageId=' + page.id : ''))
  if (route !== state.route || state.space !== space.id) return
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  const name = input('name', { required: true })
  const password = input('password', { type: 'password', required: true })
  const path = page ? pageAPI(page) : `/api/spaces/${space.id}/trash`
  const confirm = button(page ? t('永久删除') : t('清空回收站'), async () => {
    if (confirm.disabled) return
    confirm.disabled = true
    try {
      await put(path + '?preview=' + scope.preview, page ? undefined : { name: name.value, password: password.value }, 'DELETE')
      modal.close()
      await visit(0, space.id, true)
      notice(page ? t('页面已永久删除') : t('回收站已清空'))
    } catch (failure) {
      error.textContent = failure.message
      if (failure.status === 409) confirm.hidden = true
    } finally {
      confirm.disabled = false
    }
  }, { class: 'danger' })
  const modal = shortDialog(page ? t('永久删除页面') : t('清空回收站'), e('div', { class: 'destructive-dialog' },
    e('p', {}, page ? t`将永久删除「${pageTitle(page.title)}」及其回收站内的子页面。` : t`将永久删除「${space.name}」回收站内的所有页面。`),
    archivedDependencies(scope),
    page ? null : [field(t('空间名称'), name), field(t('当前密码'), password)], error,
    e('div', { class: 'actions end-actions' }, button(t('取消'), () => modal.close()), confirm)))
  return modal
}

function confirmSpaceDeletion(space, { request, onDeleted, onRefresh, openPanel = shortDialog } = {}) {
  const path = `/api/spaces/${space.id}`
  let immediate
  const details = e('div')
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  const refresh = button(t('刷新申请状态'), () => loadRequest(true), { hidden: true })
  const name = input('name', { required: true })
  const password = input('password', { type: 'password', required: true })
  const confirm = button(t('确认删除'), async () => {
    if (confirm.disabled) return
    if (immediate && name.value !== space.name) {
      error.textContent = t('输入的名称不匹配')
      name.focus()
      return
    }
    if (immediate && !password.reportValidity()) return
    const currentSpace = state.space === space.id
    if (currentSpace && state.source && !(await state.source.prepareLeave())) return
    confirm.disabled = true
    error.textContent = ''
    try {
      const query = new URLSearchParams({ expectedImmediate: String(immediate) })
      if (request) query.set('deletionRequest', request.id)
      await put(`${path}?${query}`, immediate ? { name: name.value, password: password.value } : undefined, 'DELETE')
    } catch (failure) {
      const stale = failure.status === 409 || failure.status === 404
      error.textContent = stale ? t('删除申请或空间状态已变更，请刷新后再操作。') : failure.message
      confirm.disabled = stale || failure.status === 412
      refresh.textContent = failure.status === 412 ? t('刷新删除方式') : t('刷新申请状态')
      refresh.hidden = !confirm.disabled
      password.value = ''
      return
    }

    await modal.close()
    await onDeleted?.()
    if (currentSpace) {
      state.source?.destroy()
      state.source = null
      state.trash = false
      if (new URLSearchParams(location.search).has('settings')) await loadWorkspace(0, space.id)
      else await visit(0)
    } else {
      forgetSpace(localStorage, basePath, state.user.id, space.id)
      state.spaces = await api('/api/spaces')
      if (new URLSearchParams(location.search).get('settings') === 'managed') await renderSettings('managed')
      else syncSidebarSpaces()
    }
    notice(immediate ? t('空间已永久删除') : t('空间已移入空间回收站'))
  }, { class: 'danger', disabled: true })
  const modal = openPanel(t('删除整个空间'), e('div', { class: 'destructive-dialog' }, details, error,
    e('div', { class: 'actions end-actions' }, button(t('取消'), () => modal.close()), refresh, confirm)))
  if (request) {
    const requestID = String(request.id)
    modal.addEventListener('close', () => {
      const url = new URL(location.href)
      if (url.searchParams.get('deletionRequest') !== requestID) return
      url.searchParams.delete('deletionRequest')
      history.replaceState(history.state, '', url)
    })
  }

  function render() {
    confirm.textContent = immediate ? t('立即永久删除') : t('移入空间回收站')
    details.replaceChildren(e('strong', {}, space.name), spaceDeletionPolicy(immediate), e('p', {}, summary(space)),
      e('p', {}, t('站外分享链接将失效。')),
      ...(immediate ? [field(t('空间名称'), name), field(t('当前密码'), password)]
        : [e('p', {}, t('空间在回收站期间，页面保留时间暂停计算。'))]))
    if (request) details.prepend(e('p', {}, t`${userName(request.requester, request.suspended)} 于 ${time(request.requested_at)} 提交了删除申请。`))
    confirm.disabled = false
  }

  async function loadRequest(refreshing = false) {
    refresh.hidden = true
    confirm.disabled = true
    error.textContent = ''
    try {
      if (refreshing && onRefresh) {
        await onRefresh()
        modal.close()
        return
      }
      details.replaceChildren(e('p', { role: 'status' }, t('正在读取删除方式…')))
      if (request === undefined || refreshing) {
        const settings = await api('/api/admin')
        immediate = !!settings.retention[0].immediate
        const selected = settings.spaces.find(item => item.id === space.id)
        if (!selected) throw new Error(t('空间已删除'))
        space = selected
        request = settings.spaceDeletions.find(item => item.space_id === space.id) ?? null
      } else {
        immediate = (await api(`${path}/deletion`)).immediate
      }
      render()
    } catch (failure) {
      details.replaceChildren()
      error.textContent = failure.message
      refresh.hidden = false
    }
  }

  void loadRequest()
  return modal
}

function setSpaceCreation(allowed) {
  state.canCreateSpace = allowed
  for (const control of document.querySelectorAll('[data-create-space]')) control.hidden = !allowed
}

let accessCheck = 0
async function refreshSpaceAccess() {
  const view = $('.home-view, .settings-layout[data-scope="space"]')
  if (document.hidden || !view || $('.workspace[inert]')) return
  const route = state.route
  const check = ++accessCheck
  try {
    const spaces = await api('/api/spaces')
    if (!view.isConnected || route !== state.route || check !== accessCheck) return
    if (JSON.stringify(state.spaces) === JSON.stringify(spaces)) return
    // Keep active forms intact for unrelated membership changes.
    const lost = state.spaces.some(old => {
      const next = spaces.find(item => item.id === old.id)
      return !next || (old.manageable && !next.manageable) ||
        old.abilities?.some(key => !next.abilities?.includes(key))
    })
    if (!lost && (view.matches('.settings-layout') || $('dialog[open], .directory-row form'))) return
    if (lost) {
      closeFloatingPanel()
      for (const dialog of document.querySelectorAll('dialog[open]')) {
        // Template fields are user input. Clear the privileged preview and
        // require a new server check while preserving the entered values.
        if (dialog.refreshDashboard) dialog.refreshDashboard()
        else if (dialog.invalidateTemplate) dialog.invalidateTemplate()
        else if (!dialog.hasAttribute('data-space-creation')) dialog.close()
      }
      view.replaceChildren()
    }
    await loadWorkspace(0, state.space)
  } catch (error) {
    if (error.status === 401 && view.isConnected) location.reload()
  }
}

async function refreshSession() {
  const view = $('.workspace, .settings-layout')
  if (document.hidden || !view) return
  try {
    const session = await api('/api/session')
    if (!view.isConnected) return
    if (sessionScope(session) !== workspaceScope || !!session.user.admin !== !!state.user.admin) return location.reload()
    if (!session.language || session.language === locale) void refreshSpaceAccess()
    state.externalEmbeddings = session.externalEmbeddings
    setAnswerMode(session.externalAnswers ? 'external' : session.localAnswers ? 'local' : null)
    setSpaceCreation(session.canCreateSpace ?? true)
    if (session.defaultLanguage !== state.defaultLanguage) {
      state.defaultLanguage = session.defaultLanguage
      const language = $('.settings-view [data-select="language"]', view)
      language?.setChoices(interfaceLanguages(), language.value)
    }
    // A locale change reloads the entire app. Leave drafts and open forms intact.
    if (!session.language || session.language === locale || document.hidden) return
    if ($('dialog[open], form[data-dirty], form[data-busy], .review-editor')) return
    if (state.controller && (!state.readOnly || state.source?.hasChanges())) return
    location.reload()
  } catch {
    // Keep the last known settings while offline.
  }
}

function createSpace() {
  const modal = shortDialog(t('新建空间'), form(async values => {
    let space
    try {
      space = await put('/api/spaces', { ...values, sharing: !!values.sharing })
    } catch (error) {
      if (error.status === 403) {
        setSpaceCreation(false)
        modal.close()
      }
      throw error
    }
    modal.close()
    await visit(0, space.id)
    notice(t('空间已创建，可在空间设置中邀请另一名管理员。'))
  }, [field(t('空间名称'), input('name', { required: true })), field(t('页面默认权限'), select('defaultRole', presets)), ...spaceFields(),
    button(t('选择空间模板'), async () => {
      const form = modal.querySelector('form')
      if (!form.reportValidity()) return
      const values = Object.fromEntries(new FormData(form))
      const { templates } = await import('./templates.js')
      if (!modal.open || !state.canCreateSpace) return
      templates({ ...values, sharing: !!values.sharing, userId: state.user.id }, async created => {
        modal.close()
        await visit(0, created.space)
        notice(t('空间已创建，可在空间设置中邀请另一名管理员。'))
      }, state.user.admin)
    })], t('创建空间')))
  modal.dataset.spaceCreation = ''
}

async function fromTemplate(parent = 0) {
  const route = state.route
  const { templates } = await import('./templates.js')
  if (route === state.route) templates({ space: state.space, parent, userId: state.user.id }, created => visit(created.root),
    state.spaces.some(space => space.id === state.space && space.manageable),
    state.spaces.filter(space => space.manageable && !space.frozen))
}

async function createPage(parent = 0) {
  const page = await put('/api/pages', { space: state.space, parent, title: '' })
  await visit(page.id, page.space, false, { readOnly: false })
  if (state.page?.id === page.id) $('.page-title:not([readonly])')?.focus()
}

function avatarContent() {
  return profile.hasAvatar
    ? e('img', { src: appPath('/api/account/avatar?v=' + avatarRevision), alt: '' })
    : Array.from(state.user.name)[0] || t('文')
}

function avatar(className) {
  return e('span', { class: className, 'aria-hidden': 'true' }, avatarContent())
}

function refreshAvatars() {
  for (const node of document.querySelectorAll('.account-avatar, .sidebar-avatar')) node.replaceChildren(avatarContent())
}

function renderUsage(host) {
  const usage = e('section', { class: 'settings-panel personal-usage' })
  host.append(usage)
  run(() => showPersonalUsage(usage))
}

function renderProfile(host) {
  const name = accountNameField(state.user.name)
  const picture = avatar('account-avatar')
  const pictureInput = input('photo', { type: 'file', accept: 'image/png,image/jpeg', 'aria-label': t('选择头像图片'), required: true })
  async function saveAvatar(file) {
    profile = await put('/api/account/avatar', file, file ? 'PUT' : 'DELETE')
    avatarRevision++
    refreshAvatars()
    remove.hidden = !profile.hasAvatar
    notice(file ? t('头像已更新') : t('头像已移除'))
  }
  const remove = button(t('移除头像'), () => saveAvatar(), { hidden: !profile.hasAvatar })
  const identity = form(async ({ name, jobTitle, bio }) => {
    if (name.trim() !== state.user.name) {
      const { user } = await put('/api/account/profile', { name })
      state.user = user
      refreshAvatars()
    }
    profile = await put('/api/account/details', { jobTitle, bio }, 'PUT')
    notice(t('个人资料已保存'))
  }, [name, field(t('登录邮箱'), input('email', { type: 'email', readonly: true, value: state.user.email })),
    field(t('职位'), input('jobTitle', { value: profile.jobTitle, maxlength: 100 })),
    field(t('简介'), e('textarea', { name: 'bio', rows: 3, maxlength: 500 }, profile.bio))], t('保存资料'))
  const password = settingsLink('change-password', [icon('key'), t('修改密码')], () => changePassword(host), { class: 'has-icon' })
  host.append(e('section', { class: 'settings-panel', 'aria-label': t('个人资料') }, e('h1', {}, t('个人资料')),
    e('section', { class: 'settings-card' }, e('h2', {}, t('账号信息')), identity),
    e('section', { class: 'settings-card', 'aria-label': t('头像') }, e('h2', {}, t('头像')),
      e('div', { class: 'profile-photo' }, picture, form(async (_values, data) => {
        await saveAvatar(data.get('photo'))
        pictureInput.value = ''
      }, [pictureInput], t('上传头像')), remove)),
    e('section', { class: 'settings-card settings-account-actions' }, e('h2', {}, t('账号操作')),
      e('div', { class: 'actions' }, password, button([icon('mail'), t('收到的分享邀请')],
        () => showNotifications(openNotification, { filter: 'invitations' }), { class: 'has-icon' }),
        button([icon('download'), t('导出本地草稿')], exportDrafts, { class: 'has-icon' }),
        button([icon('logout'), t('退出登录')], async () => {
          await put('/api/logout')
          location.assign(appPath('/'))
        }, { class: 'has-icon' })))))
}

function interfaceLanguages() {
  const name = languages.find(([code]) => code === state.defaultLanguage)?.[1] ?? 'English'
  return [['', t`跟随工作区（${name}）`], ...languages]
}

function renderPreferences(host) {
  const language = select('language', interfaceLanguages(), { 'aria-describedby': 'language-preference-hint' })
  language.value = preferences.language || ''
  const theme = select('theme', [['system', t('跟随系统')], ['light', t('浅色')], ['dark', t('深色')]])
  const width = select('width', [['full', t('全宽')], ['center', t('居中')]])
  const mode = select('mode', [['read', t('阅读')], ['edit', t('编辑')]])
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
      language: values.language, theme: values.theme, fullWidth: values.width === 'full', editMode: values.mode === 'edit', toolbar: !!values.toolbar,
      outline: !!values.outline, linkPreviews: !!values.linkPreviews,
    }, 'PUT')
    localStorage.setItem('knovia-theme', preferences.theme)
    configureWebsitePreviews(preferences.linkPreviews)
    dismissedOutline = 0
    setTheme()
    delete settings.dataset.dirty
    status.textContent = t('偏好设置已保存')
    await refreshLanguage()
  }, [field(t('界面语言'), language),
    e('small', { id: 'language-preference-hint' }, t('此选择仅影响你的账号。管理员可在「系统设置」中更改工作区默认语言。')),
    field(t('外观主题'), theme), field(t('默认页面宽度'), width), field(t('默认打开模式'), mode),
    e('label', { class: 'check-line' }, toolbar, t('编辑时固定工具栏')),
    e('small', { id: 'toolbar-preference-hint' }, t('开启后，编辑正文和审阅草稿时，排版、链接和插入工具会固定在上方。关闭时，从正文右下角的「＋」或草稿顶栏的「插入」打开。')),
    e('label', { class: 'check-line' }, outline, t('打开页面时自动展开右侧目录')),
    e('label', { class: 'check-line' }, previews, t('阅读时显示外部链接预览')),
    e('small', { id: 'preview-preference-hint' }, t('开启后，在正文链接下方显示网站标题、摘要和缩略图。此设置仅对你生效。')), status], t('保存偏好'))
  settings.addEventListener('input', () => { settings.dataset.dirty = 'true' })
  host.append(e('section', { class: 'settings-panel', 'aria-label': t('偏好设置') }, e('h1', {}, t('偏好设置')),
    e('section', { class: 'settings-card' }, e('h2', {}, t('外观与编辑')), settings)))
}

function changePassword(host) {
  const error = e('p', { class: 'account-form-error', role: 'alert', hidden: true })
  const panel = settingsPanel(host, t('修改密码'), e('section', { class: 'settings-card' }, form(async ({ currentPassword, password, confirmPassword }) => {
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
    notice(t('密码已修改'))
  }, [field(t('当前密码'), input('currentPassword', { type: 'password', required: true, autocomplete: 'current-password', autofocus: true })),
    ...newPasswordFields(), error], t('保存新密码'))))
}

async function exportDrafts() {
  if (sessionScope(await api('/api/session')) !== workspaceScope) return location.reload()
  const drafts = []
  for (let i = 0; i < localStorage.length; i++) {
    const key = localStorage.key(i)
    if (isLocalDraftKey(key, draftStoragePath, state.user.id)) {
      try { drafts.push({ page: Number(key.split(':')[2]), ...JSON.parse(localStorage.getItem(key)) }) } catch { /* skip a malformed local entry */ }
    }
  }
  if (!drafts.length) { notice(t('此浏览器没有未提交的草稿')); return }
  downloadFile('knovia-local-drafts.json', JSON.stringify(drafts, null, 2), 'application/json;charset=utf-8')
}

function setTheme() {
  document.documentElement.dataset.theme = preferences.theme
}

function trackPageTools(host, pageTools) {
  pageTools.classList.toggle('scrolled', window.scrollY > 0)
  // Share the measured height with the drawer, chapter links and editor caret.
  const scrollInsets = { top: 0, right: 5, bottom: 5, left: 5 }
  const observer = new ResizeObserver(() => {
    if (!pageTools.isConnected) return observer.disconnect()
    const height = pageTools.offsetHeight
    host.style.setProperty('--page-tools-height', `${height}px`)
    scrollInsets.top = height + 8
  })
  observer.observe(pageTools)
  return scrollInsets
}

function renderPage(host, page, space) {
  document.title = `${pageTitle(page.title)} · Knovia`
  const writable = page.writable && !page.reviewEnabled && !page.deleted && !state.readOnly
  const status = e('span', { class: 'save-status', role: 'status' }, writable ? t('已保存') : t('只读'))
  const presence = e('span', { class: 'presence' })
  const { title, field: heading } = titleField(page.title, t('页面标题'), !writable || !can(page, 'properties'))
  const canSwitchMode = current => current.writable && !current.reviewEnabled && !current.deleted
  const mode = !page.deleted ? button([switchTrack(), state.readOnly ? t('阅读模式') : t('编辑模式')], async () => {
    const navigation = ++state.navigation
    const scrollTop = window.scrollY
    // The old editor remains mounted during the access check. Opening
    // its source panel now would discard the panel as soon as we switch.
    const source = state.source
    const controls = [mode, more, mobileMore, source?.toggle].filter(control => control && !control.disabled)
    for (const control of controls) control.disabled = true
    try {
      await loadWorkspace(page.id, 0, { readOnly: !state.readOnly })
      if (navigation === state.navigation && state.page?.id === page.id) window.scrollTo(0, scrollTop)
    } finally {
      for (const control of controls) {
        if (control.isConnected && (control !== source?.toggle || source === state.source)) control.disabled = false
      }
    }
  }, { class: 'mode-switch', hidden: !canSwitchMode(page), role: 'switch', 'aria-label': t('编辑模式'),
    title: state.readOnly ? t('切换到编辑模式') : t('切换到阅读模式'), 'aria-checked': String(!state.readOnly) }) : null
  const readingMode = mode ? e('span', { class: 'mobile-reading-mode', hidden: canSwitchMode(page) }, t('只读')) : null
  const permissions = button([icon('key'), t('权限')], () => showPagePermissions(state.page, () => visit(page.id, page.space)), {
    class: 'has-icon', 'aria-haspopup': 'dialog', hidden: !page.managePermissions,
  })
  const more = iconButton('more', t('更多'), () => pageMenu(state.page, more, toggleDetails, toggleAttachments),
    { class: 'icon-button desktop-document-more', 'aria-haspopup': 'menu', 'aria-expanded': 'false' })
  const mobileMore = iconButton('more', t('更多'), () => pageMenu(state.page, mobileMore, toggleDetails, toggleAttachments),
    { class: 'icon-button mobile-document-more', 'aria-haspopup': 'dialog', 'aria-expanded': 'false' })
  const outline = page.deleted ? null : button([icon('list'), t('目录')], showOutline, { class: 'has-icon document-outline-trigger' })
  const info = page.deleted ? null : iconButton('info', t('页面详情'), toggleDetails, {
    class: 'icon-button page-details-trigger', 'aria-expanded': 'false', 'aria-controls': 'page-details',
  })
  const author = page.creator ? e('span', { class: 'page-byline-author' }, t('作者'),
    pagePerson({ name: page.creator, suspended: page.creatorSuspended, hasAvatar: page.creatorHasAvatar }, page.id, 'creator')) : null
  const { node: verification, render: showVerification } = verificationBadge(page, state.user.id, toggleDetails, () => state.page?.revision)
  const byline = info ? e('div', { class: 'page-byline' }, pageShareBadge(page.id), author, info, verification) : null
  const currentCrumb = e('span', { class: 'breadcrumb-current', 'aria-current': 'page', title: pageTitle(page.title) }, pageTitle(page.title))
  function showTitle() {
    const label = pageTitle(title.value)
    currentCrumb.textContent = currentCrumb.title = label
    if (!host.isConnected) return
    $('.page-tree')?.updateTitle?.(page.id, title.value)
    document.title = `${label} · Knovia`
  }
  title.addEventListener('input', showTitle)
  const attachments = button([icon('clip'), t('附件')], toggleAttachments, {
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
      verification: {
        userId: state.user.id, onStatus: showVerification,
        compare: baseline => showHistory(state.page, { baseline }),
        beforeConfirm: async current => {
          if (state.page?.id !== page.id || !await flushEditor({ close: false })) return false
          return state.page?.id === page.id && state.page.revision === current
        },
      },
    })
  }
  const separator = e('span', { 'aria-hidden': 'true' }, '/')
  let path = []
  function updatePath() {
    for (const node of path) node.remove()
    path = ancestors(page).flatMap(parent => [e('span', { 'aria-hidden': 'true' }, '/'),
      button(treeTitle(parent), () => visit(parent.id, 0, state.trash), { title: treeTitle(parent) })])
    separator.before(...path)
  }
  const header = e('header', { class: 'topbar' },
    e('nav', { class: 'breadcrumbs', 'aria-label': t('页面路径') },
    state.trash && space ? trashReturnButton(space) : button([icon('folder'), space?.name || t('空间')],
      () => visit(0, page.space), { class: 'has-icon' }),
    separator, currentCrumb, mobileMore),
    e('div', { class: 'page-actions' }, presence, status,
      mode, readingMode,
      !page.deleted ? button([icon('comment'), t('评论')], () => showComments(page), { class: 'has-icon' }) : null,
      outline,
      !page.deleted && can(page, 'share') && space.sharing ? button([icon('link'), t('分享')], () => managePageShare(state.page), { class: 'has-icon', title: t('站外分享'), 'aria-haspopup': 'dialog' }) : null,
      more))
  updatePath()
  state.reviewBanner = !page.deleted && !page.archivedAt ? publishedReviewBanner(page, state.user, pageReviewOptions(page)) : null
  const banner = !page.deleted && page.archivedAt ? e('div', { class: 'archive-banner' },
    e('span', {}, t`已于 ${time(page.archivedAt)} 归档，仅可阅读。`), archiveAction(page)) : null
  const doc = e('article', { class: widePage(page) ? 'document document-wide' : 'document', 'data-page': page.id }, banner, state.reviewBanner?.element, heading, byline)
  // Title, ProseMirror and Markdown all use the same navigation guard.
  doc.addEventListener('compositionstart', () => doc.toggleAttribute('data-composing', true))
  doc.addEventListener('compositionend', () => doc.toggleAttribute('data-composing', false))
  const pageTools = e('div', { class: 'page-tools' }, header)
  host.append(e('div', { class: 'workspace-page' }, pageTools, doc))
  const scrollInsets = trackPageTools(host, pageTools)
  if (!page.deleted) {
    const feedback = button([icon('comment'), t('内容反馈')], () => pageFeedback(page.id),
      { class: 'feedback-trigger', 'aria-haspopup': 'dialog' })
    const editorHost = e('div', { class: 'editor-host' })
    let staleReload
    const controller = mountEditor({
      host: editorHost, title, page, user: state.user, readOnly: state.readOnly, comments: state.comments, scrollInsets,
      onComment: id => showComments(page, id),
      onSourceComments: comments => {
        if (state.page?.id === page.id) state.comments = comments
      },
      status: text => {
        status.textContent = text
        status.classList.toggle('save-status-attention', text !== t('只读') && text !== t('已保存'))
      },
      onAccessLost: dismissMyPermissions,
      onPage: remote => {
        if (state.page?.id === remote.id) {
          const policyChanged = Boolean(state.page.reviewEnabled) !== Boolean(remote.reviewEnabled)
          const accessChanged = pageAccessChanged(state.page, remote)
          if (accessChanged || policyChanged) dismissMyPermissions()
          const changed = state.page.revision !== remote.revision || accessChanged
          state.page = remote
          if (changed && myPermissions?.refresh) run(myPermissions.refresh)
          showVerification(remote.verification)
          mode.hidden = !canSwitchMode(remote)
          readingMode.hidden = !mode.hidden
          permissions.hidden = !remote.managePermissions
          showTitle()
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
      },
      onRestore: remote => {
        if (state.page?.id !== remote.id) return
        if (state.page.epoch !== remote.epoch || pageAccessChanged(state.page, remote)) dismissMyPermissions()
        if (state.source?.hasChanges()) {
          // The collaboration controller has closed. A failed navigation
          // must not let the user type into a document that can no longer save.
          controller.editor.setEditable(false)
          controller.editor.view.dom.setAttribute('aria-readonly', 'true')
          title.readOnly = true
          status.textContent = t('只读')
          staleReload = button(t('重新加载'), () => loadWorkspace(page.id), { hidden: true })
          mode.before(staleReload)
          state.source.refresh()
          notice(remote.archivedAt ? t('页面已归档，源码草稿仍可复制。') : t('页面已恢复，源码草稿仍可复制。'))
          return
        }
        const restoreSearch = searchBeforeRestore(state.controller?.editor)
        state.source?.destroy()
        state.source = null
        state.controller?.close()
        state.controller = null
        state.page = remote
        state.comments = []
        renderWorkspace()
        if (myPermissions?.refresh) run(myPermissions.refresh)
        if (state.controller && state.page?.id === remote.id) restoreSearch?.(state.controller.editor, remote.revision)
      },
      onPresence: names => { presence.textContent = names.length ? t`在线：${names.join(t('、'))}` : '' },
    })
    state.controller = controller
    if (title.value !== page.title) showTitle()
    const tools = writable ? editorToolbar(controller, page.id, { pinned: preferences.toolbar }) : null
    if (tools?.bar) pageTools.append(tools.bar)
    const selection = selectionToolbar(controller, page, tools?.bar, scrollInsets)
    const source = mountSource({
      path: pageAPI(page), controller, onReload: () => loadWorkspace(page.id),
      onToggle: (active, options) => {
        feedback.hidden = active
        editorHost.hidden = active
        status.hidden = active
        if (staleReload) staleReload.hidden = active
        const hideEditing = active || !controller.sourceState()
        if (tools) tools.actions.hidden = hideEditing
        if (tools?.bar) tools.bar.hidden = hideEditing
        selection.hidden = true
        if (outline) outline.disabled = active
        title.disabled = active
        if (!active && !options?.teardown && !controller.sourceState()) run(() => loadWorkspace(page.id))
      },
    })
    source.toggle.prepend(icon('code'))
    state.source = source
    more.before(e('div', { class: 'page-source-actions' }, attachments, source.toggle, permissions))
    doc.append(...[tools?.actions, editorHost, selection, source.panel, page.archivedAt ? null : feedback].filter(Boolean))
    controller.blockLinks = mountBlockLinks(controller.editor.view.dom, pageURL(page.id), controller.blocks, controller.highlightBlock,
      page.archivedAt ? null : block => pageFeedback(page.id, { block }))
    if (preferences.outline && dismissedOutline !== page.id) showOutline(true)
  } else {
    doc.append(e('div', { class: 'trash-preview' }, trashDeadline(page.trashExpiresAt),
      page.managePermissions ? button(t('恢复页面'), async () => {
        if (page.requiresRestoreDestination) {
          const route = state.route
          const [{ showArchiveDestination }, pages] = await Promise.all([
            import('./page-archive.js'), api(`/api/pages?space=${page.space}`),
          ])
          if (route !== state.route) return
          return showArchiveDestination(page, pages, state.user.id, () => {
            if (route === state.route) return visit(page.id)
          })
        }
        await patch(page, { deleted: false })
        await visit(page.id)
      }, { class: 'primary' }) : null), content(page.html))
  }
  return updatePath
}

function selectionToolbar(controller, page, fixedBar, scrollInsets) {
  const { editor } = controller
  const bold = button(t('加粗'), () => editor.chain().focus().toggleBold().run())
  const italic = button(t('斜体'), () => editor.chain().focus().toggleItalic().run())
  const toolbar = e('div', { class: 'selection-tools', role: 'toolbar', 'aria-label': t('选区操作'), hidden: true },
    bold, italic, can(page, 'comment') ? button(t('添加评论'), () => showComments(page, undefined, controller.commentSelection())) : null)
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
    const top = above >= scrollInsets.top ? above : edge.bottom + 8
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

function favoriteAction(page) {
  let favorite
  const action = button(t('正在加载…'), async () => {
    await put(pageAPI(page, '/favorite'), undefined, favorite ? 'DELETE' : 'POST')
    if (state.space === page.space && state.page) await trackFavorites(api(`/api/favorites?space=${page.space}`))
  }, { disabled: true })
  function update(items) {
    favorite = items.some(item => item.id === page.id)
    action.disabled = false
    action.textContent = favorite ? t('取消收藏') : t('收藏页面')
    if (action.isConnected) decorateMenu([action])
  }
  if (state.loadingFavorites) state.loadingFavorites.then(update).catch(() => action.remove())
  else if (state.favorites) update(state.favorites)
  else trackFavorites(api(`/api/favorites?space=${page.space}`)).then(update).catch(error => {
    if (action.isConnected) notice(error.message)
    action.remove()
  })
  return action
}

// A collaboration update replaces the page object, even for a body-only edit.
// Retire the inspection on access changes, navigation or a newer inspection.
function pageAccessChanged(page, remote) {
  return page.space !== remote.space || page.deleted !== remote.deleted || page.archivedAt !== remote.archivedAt ||
    page.managePermissions !== remote.managePermissions || page.writable !== remote.writable ||
    JSON.stringify(page.abilities) !== JSON.stringify(remote.abilities)
}

let myPermissions
function dismissMyPermissions() {
  myPermissions?.modal?.close()
  myPermissions = null
}

async function showMyPermissions(page) {
  const { route, user: { id: user } } = state
  const scope = workspaceScope
  const inspection = myPermissions = {}
  // A same-space visit leaves the old document interactive until the new
  // page is authorized. Its menu already sees the destination's route.
  const active = () => myPermissions === inspection && state.route === route && workspaceScope === scope &&
    pendingVisit?.navigation !== state.navigation &&
    state.user.id === user && state.space === page.space && state.page?.id === page.id && state.page.space === page.space &&
    !state.trash && !state.page.deleted && !state.page.managePermissions && can(state.page, 'read') &&
    (!inspection.modal || inspection.modal.open)
  const canRequest = result => result.canRequestEdit && !state.page.archivedAt && !can(state.page, 'edit')
  let latestCheck = 0
  async function inspect() {
    const check = ++latestCheck
    try {
      const result = await put(pageAPI(page, '/permissions/inspect'), { user })
      if (check !== latestCheck || !active()) return
      if (can(result, 'read') && result.source.sourceType !== 'administrator') return result
      dismissMyPermissions()
      notice(t('访问权限已变更'))
    } catch (error) {
      if (check !== latestCheck || !active()) return
      if ([401, 403, 404].includes(error.status)) dismissMyPermissions()
      throw error
    }
  }
  if (!active()) return
  const revision = state.page.revision
  let result = await inspect()
  // The grant source can change without changing the abilities. Refresh once
  // after an intervening revision, even if collaborators keep typing.
  if (result && active() && state.page.revision !== revision) result = await inspect()
  if (!result || !active()) return
  const origin = { user: t('个人授权'), group: t('用户组授权'), page: t('页面默认权限'), space: t('空间默认权限') }
  const edit = canRequest(result) ? button(t('申请编辑'), async () => {
    if (!active()) return
    edit.disabled = true
    try {
      // A membership change can precede the next collaboration notification.
      const [{ requestAccess }, latest] = await Promise.all([import('./page-access.js'), inspect()])
      if (!latest || !active()) return
      dismissMyPermissions()
      if (canRequest(latest)) requestAccess(page.id, 'edit')
      else notice(t('访问权限已变更'))
    } finally {
      edit.disabled = false
    }
  }, { class: 'primary' }) : null
  const requests = button(t('访问申请'), () => {
    if (!active()) return
    dismissMyPermissions()
    return showAccessRequests({ page: page.id })
  })
  const source = e('strong', {}, origin[result.source.sourceType])
  const operations = e('p', {}, operationNames(result.abilities))
  inspection.modal = dialog(t('我的权限'), [source, operations, e('div', { class: 'actions end-actions' }, requests, edit)])
  // Share one in-flight refresh. A burst of revisions during the check
  // only needs one follow-up. Keep the focused action in place.
  let refreshing = false
  inspection.refresh = async () => {
    if (refreshing || !active() || edit?.disabled) return
    refreshing = true
    try {
      let revision
      do {
        revision = state.page.revision
        const latest = await inspect()
        if (!latest || !active() || edit?.disabled) return
        if (canRequest(latest) !== Boolean(edit)) return dismissMyPermissions()
        source.textContent = origin[latest.source.sourceType]
        operations.textContent = operationNames(latest.abilities)
      } while (state.page.revision !== revision)
    } finally {
      refreshing = false
    }
  }
  inspection.modal.addEventListener('close', () => {
    if (myPermissions === inspection) myPermissions = null
  }, { once: true })
}

function pageMenu(page, trigger, toggleDetails, toggleAttachments) {
  const wide = widePage(page)
  const live = !page.deleted
  const links = live ? [
    button(t('复制链接'), async () => {
      const link = new URL(pageURL(page.id), location.origin).href
      try {
        await navigator.clipboard.writeText(link)
        notice(t('链接已复制'))
      } catch {
        const field = input('link', { value: link, readonly: true, 'aria-label': t('页面链接') })
        shortDialog(t('页面链接'), field)
        field.select()
      }
    }),
    state.controller?.blockLinks && state.source?.panel.hidden ? button(t('复制定位链接'), state.controller.blockLinks.copySelected) : null,
  ] : []
  const reading = live ? [
    favoriteAction(page),
    button(t('页内查找'), async () => {
      const controller = state.controller
      const { findInPage } = await import('./find-in-page.js')
      if (state.controller === controller) findInPage(controller, state.source)
    }),
    button(wide ? t('恢复标准宽度') : t('全宽显示'), () => {
      localStorage.setItem(widthKey(page), wide ? '0' : '1')
      $('.document')?.classList.toggle('document-wide', !wide)
    }),
  ] : []
  const attachments = live ? button(t('附件'), toggleAttachments) : null
  const details = live ? button(t('页面详情'), toggleDetails) : null
  const history = can(page, 'history') ? button(t('版本历史'), () => showHistory(page)) : null
  const watch = live && !page.archivedAt ? pageWatchAction(pageAPI(page, '/watch'), state.user.id) : null
  const review = [
    page.canManageReview ? button(page.reviewEnabled ? t('审阅设置') : t('启用审阅发布'),
      () => editReviewPolicy(page, () => visit(page.id, page.space))) : null,
    !page.reviewEnabled && page.hasReviewRecords ? button(t('审阅记录'), () => showReviewRecords(page, content)) : null,
  ]
  const permissions = live && page.managePermissions
    ? button(t('页面权限'), () => showPagePermissions(page, () => visit(page.id, page.space))) : null
  if (live && !page.managePermissions) {
    reading.push(button(t('我的权限'), () => showMyPermissions(page)))
  }
  const insertLink = live && state.controller?.editor.isEditable && state.source?.panel.hidden
    ? button(t('插入页面链接'), state.controller.pageLinkAction()) : null
  const requests = live && page.managePermissions ? button(t('访问申请'), () => showAccessRequests({ page: page.id })) : null
  const templates = live ? [
    can(page, 'create') ? button(t('从模板创建'), () => fromTemplate(page.id)) : null,
    page.managePermissions && can(page, 'copy') && !page.restricted ? button(t('另存为页面模板'), async () => {
      const route = state.route
      await state.controller?.sync()
      const { managePageTemplates } = await import('./page-templates.js')
      if (route === state.route) managePageTemplates({ space: page.space, userId: state.user.id }, page.id)
    }) : null,
    page.managePermissions && can(page, 'copy') && !page.restricted ? button(t('另存为目录模板'), async () => {
      const route = state.route
      await state.controller?.sync()
      const { manageTreeTemplates } = await import('./tree-templates.js')
      if (route === state.route) manageTreeTemplates({ space: page.space, userId: state.user.id, parent: 0 }, [], page.id)
    }) : null,
  ] : []
  const management = live ? [
    can(page, 'create') ? button(t('创建子页面'), () => createPage(page.id)) : null,
    can(page, 'move') && (!page.restricted || page.managePermissions) ? button(t('移动页面'), () => movePage(page)) : null,
    can(page, 'copy') && !page.restricted ? button(t('复制页面'), async () => {
      await state.controller?.sync()
      const copy = await put(pageAPI(page, '/copy'), { space: page.space, parent: page.parent })
      await visit(copy.id)
    }) : null,
    archiveAction(page),
  ] : []
  const mobile = trigger.classList.contains('mobile-document-more')
  const exports = live && can(page, 'export') ? [
    button(mobile ? t('导出页面') : t('导出'), () => exportMenu(page)),
    button(t('复制为 Markdown'), () => copyPageMarkdown(page)),
    button(t('打印为 PDF'), printDocument),
  ] : []
  const deletion = !page.canDelete && !page.deleted ? null : page.deleted
    ? button(t('永久删除'), () => confirmTrashDeletion(state.spaces.find(space => space.id === page.space), page), { class: 'page-menu-destructive' })
    : button(t('移入回收站'), () => confirmPageRemoval(page), { class: 'page-menu-destructive' })
  const permanent = live && page.canPurgeDirectly
    ? button(t('直接永久删除'), () => confirmPageRemoval(page, true), { class: 'page-menu-destructive' }) : null
  const metadata = pageMenuMetadata(page)
  if (mobile) {
    const source = state.source
    const outline = live ? button(t('目录'), showOutline, { disabled: source && !source.panel.hidden }) : null
    const sourceMode = live && source ? button(t('源码模式'), () => source.toggle.click(), {
      'aria-pressed': String(!source.panel.hidden), disabled: source.toggle.disabled,
    }) : null
    const presence = $('.page-actions .presence')?.textContent
    if (presence) metadata.append(e('div', {}, e('dt', {}, t('协作')), e('dd', {}, presence)))
    return mobilePageMenu(trigger, [
      [t('阅读与收藏'), [sourceMode, ...links, ...reading, watch]],
      [t('目录、详情与附件'), [outline, details, attachments, metadata]],
      [t('版本与审阅'), [history, ...review]],
      [t('导出与打印'), exports],
      [t('页面管理'), [insertLink, permissions, requests, ...management, ...templates, deletion, permanent]],
    ])
  }
  const share = live && can(page, 'share') && state.spaces.find(s => s.id === page.space)?.sharing ? button(t('站外分享'), () => managePageShare(state.page)) : null
  desktopPageMenu(trigger, [
    [menuGroup(t('查看与收藏'), [...reading, attachments, history, watch, details]),
      menuGroup(t('复制与分享'), [...links, share])],
    [menuGroup(t('页面管理'), [insertLink, ...management]), menuGroup(t('模板'), templates)],
    [menuGroup(t('权限与审阅'), [permissions, requests, ...review]), menuGroup(t('导出与打印'), exports),
      menuGroup(t('删除'), [deletion, permanent])],
  ], metadata)
}

function desktopPageMenu(trigger, groups, metadata) {
  const columns = groups.filter(column => column.some(Boolean))
    .map(column => e('div', { class: 'page-menu-column' }, column))
  const title = t('页面操作')
  const menu = popoverMenu(trigger, title, [...columns, metadata], 'end', 'grouped-menu page-menu')
  if (!menu) return
  menu.setAttribute('aria-describedby', metadata.id)
  if (menu.scrollHeight > menu.clientHeight + 1 || menu.scrollWidth > menu.clientWidth + 1) {
    // Short windows use one group at a time. Keep the same actions and
    // permission checks as the full menu, including late watch updates.
    closeFloatingPanel()
    const choices = groups.flat().filter(Boolean).map(group => {
      const label = group.getAttribute('aria-label')
      const choice = button([label, icon('chevronRight')], () => {
        const back = button([icon('back'), t('返回')], () => root(choice))
        popoverMenu(trigger, label, [back, group], 'end', 'grouped-menu page-menu-section')
      }, { 'aria-haspopup': 'menu' })
      return choice
    })
    function root(focus) {
      const index = popoverMenu(trigger, title, [...choices, metadata], 'end', 'grouped-menu page-menu-index')
      index.setAttribute('aria-describedby', metadata.id)
      focus?.focus()
    }
    return root()
  }
  menu.addEventListener('keydown', event => {
    if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return
    const index = columns.indexOf(event.target.closest('.page-menu-column'))
    if (index < 0) return
    const adjacent = columns[index + (event.key === 'ArrowRight' ? 1 : -1)]
    if (!adjacent) return
    const top = event.target.getBoundingClientRect().top
    const distance = node => Math.abs(node.getBoundingClientRect().top - top)
    const next = [...adjacent.querySelectorAll('button:enabled')].sort((a, b) => distance(a) - distance(b))[0]
    if (next) {
      event.preventDefault()
      next.focus()
    }
  })
}

function mobilePageMenu(trigger, groups) {
  const body = e('div', { class: 'document-tool-list' })
  const modal = dialog(t('更多工具'), body)
  modal.classList.add('document-tool-sheet')
  modal.setAttribute('closedby', 'any')
  const heading = modal.querySelector('h2')
  const back = iconButton('back', t('返回更多工具'), () => showRoot(true))
  heading.before(back)
  let selectedGroup
  const choices = groups.filter(([, items]) => items.some(Boolean)).map(([name, items]) => {
    const choice = button([name, icon('chevronRight')], () => {
      selectedGroup = choice
      heading.textContent = name
      back.hidden = false
      body.classList.toggle('tool-grid', items.filter(Boolean).length > 7)
      body.replaceChildren(...items.filter(Boolean))
      decorateMenu(body.querySelectorAll('button'))
      body.parentElement.scrollTop = 0
      back.focus()
    }, { class: 'document-tool-group' })
    return choice
  })
  function showRoot(restoreFocus = false) {
    back.hidden = true
    heading.textContent = t('更多工具')
    body.classList.remove('tool-grid')
    body.replaceChildren(...choices)
    body.parentElement.scrollTop = 0
    const target = restoreFocus ? selectedGroup : choices[0]
    target?.focus()
  }
  // Dismiss the sheet before the selected action opens its own dialog or drawer.
  body.addEventListener('click', event => {
    if (!back.hidden && event.target.closest('button:not(:disabled)')) modal.close()
  }, { capture: true })
  const mobile = matchMedia('(max-width: 500px)')
  const onResize = () => { if (!mobile.matches) modal.close() }
  mobile.addEventListener('change', onResize)
  trigger.setAttribute('aria-expanded', 'true')
  modal.addEventListener('close', () => {
    mobile.removeEventListener('change', onResize)
    trigger.setAttribute('aria-expanded', 'false')
  }, { once: true })
  showRoot()
}

function pageReviewOptions(page) {
  return { renderContent: content, fixedToolbar: preferences.toolbar, afterChange: () => visit(page.id, page.space),
    onState: review => { if (state.page?.id === page.id) state.reviewBanner?.update(review) },
  }
}

async function showAccessRequests(options) {
  const route = state.route
  const { accessRequests } = await import('./page-access.js')
  if (route === state.route) return accessRequests(options)
}

async function openDashboard(restore) {
  const route = state.route
  const { showDashboard } = await import('./dashboard.js')
  if (route !== state.route || $('.personal-dashboard[open]')) return
  showDashboard({
    user: state.user.id, recent: state.recent, updateContinueReading,
    openAccess: showAccessRequests, openNotification,
    async openReview(item, modal) {
      const page = await api('/api/pages/' + item.pageId)
      if (!modal.open || page.archivedAt || page.deleted) return
      return showPageReview(page, state.user, {
        ...pageReviewOptions(page), draftId: item.id,
        roundId: ['pending', 'approved'].includes(item.status) ? item.roundId : undefined,
        returnedRoundId: item.status === 'returned' ? item.roundId : undefined,
        afterChange: () => {
          if (state.page?.id === page.id) return loadWorkspace(page.id, page.space)
        },
      })
    },
    async open(item, scope) {
      if (item.kind === 'recent') return continueReading(item.id)
      if (item.kind === 'templateSubmission') return showSettings('templates', item.id)
      if (item.kind === 'task') return locateTask(item.pageId, item.block)
      if (['invite', 'manager', 'apply'].includes(item.kind)) {
        const target = { workspaceScope, kind: item.kind, id: item.id, spaceId: item.spaceId }
        if (item.kind === 'apply' && scope === 'pending') return visit(0, item.spaceId, false, { spaceRequest: target })
        return visit(0, state.space, false, { home: item.kind === 'apply' ? 'discover' : 'invites', spaceRequest: target })
      }
      const kind = { feedback: 'pageFeedback', verification: 'pageVerification' }[item.kind] || item.kind
      return openNotification({ Kind: kind, Page: item.pageId, Space: item.spaceId, Request: item.id })
    },
  }, restore)
}

async function locateTask(id, block) {
  await visit(id)
  if (state.page?.id === id && !state.page.archivedAt && state.source?.panel.hidden) {
    state.controller?.blockLinks.follow(new URLSearchParams({ block }))
  }
}

async function openNotification(alert) {
  if (alert.Kind === 'pageTask') return locateTask(alert.Page, alert.Block)
  if (alert.Kind === 'pageWatch' && alert.Detail === 'import') return visit(0, alert.Space)
  if (alert.Kind === 'spaceQuota') return visit(0, alert.Space)
  if (['identityLinked', 'identityUnlinked', 'providerDisabled'].includes(alert.Kind)) return showSettings('identities')
  if (alert.Kind === 'groupHookFailure') {
    if (!alert.Space) return showSettings('group-hooks')
    await visit(0, alert.Space)
    if (state.space === alert.Space) return showSettings('space-hooks')
    return
  }
  if (['apiCreated', 'apiRotated', 'apiRevoked', 'apiFailure'].includes(alert.Kind)) return showSettings('tokens')
  if (alert.Kind === 'mattermostFailure') return showSettings('integrations')
  if (alert.Kind === 'providerFailure') return showSettings('providers')
  if (alert.Kind === 'backupFailure') return showSettings('backups')
  if (alert.Kind === 'personalQuota') return showSettings('usage')
  if (alert.Kind === 'memberQuota') {
    await visit(0, alert.Space)
    if (state.space === alert.Space) return showSettings('usage')
    return
  }
  if (alert.Kind === 'signupApproval') return showSettings('members', alert.Request)
  if (alert.Kind === 'spaceUpdate') {
    const managed = state.spaces.find(s => s.id === alert.Space && s.manageable)
    if (managed) {
      await visit(0, managed.id)
      return showSettings('space-requests')
    }
    const invite = ['邀请你加入空间', '邀请你共同管理空间'].includes(alert.Detail)
    return visit(0, state.space, false, { home: invite ? 'invites' : 'discover' })
  }
  if (alert.Kind === 'spaceMember') return visit(0, alert.Space)
  if (alert.Kind === 'spaceDeletion') return showSettings('spaces', alert.Request)
  await visit(alert.Page)
  const page = state.page
  if (page?.id !== alert.Page) return
  if (alert.Kind === 'pageAccessRequest' || alert.Kind === 'pageAccessResult') return showAccessRequests({ id: alert.Request })
  if (alert.Kind === 'pageFeedback') return pageFeedback(page.id, { id: alert.Request })
  if (alert.Kind === 'pageVerification') {
    if (alert.feedback) return pageFeedback(page.id)
    const trigger = $('.page-details-trigger')
    if (trigger?.getAttribute('aria-expanded') === 'false') trigger.click()
    return
  }
  if (['commentReply', 'commentResolved', 'commentReopened'].includes(alert.Kind)) return showComments(page, alert.Request)
  if (alert.Kind === 'shareResult' || alert.Kind === 'shareExpiry') return managePageShare(page)
  if (alert.Kind === 'pageShared') {
    await refreshShareBadge()
    const badge = $('.page-share-badge')
    if (badge && !badge.hidden && state.page?.id === page.id) badge.click()
    else notice(t('本页当前没有生效的站外分享。'))
    return
  }
  if (alert.Draft && ['reviewComment', 'reviewBlocked', 'reviewRequest', 'reviewInvite', 'reviewResult'].includes(alert.Kind)) {
    const commentId = alert.Kind === 'reviewComment' ? alert.Request : undefined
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
      ...pageReviewOptions(page), draftId: alert.Draft, roundId: alert.Round, commentId,
    })
    return showReviewRecords(page, content, { draftId: alert.Draft, roundId: alert.Round, commentId })
  }
  if (alert.Kind === 'pageWatch' && alert.From && alert.To && (!page.abilities || can(page, 'history'))) return showHistory(page, { initialFrom: alert.From, initialTo: alert.To })
}

function pageMenuMetadata(page) {
  const body = state.controller?.editor.getText({ blockSeparator: '\n' }) ?? page.body ?? ''
  const count = pageWordCount(body)
  const created = page.created ? e('time', { datetime: new Date(page.created * 1000).toISOString() }, time(page.created)) : t('未记录')
  return e('dl', { class: 'page-menu-meta', id: 'page-menu-meta' },
    e('div', {}, e('dt', {}, t('字数')), e('dd', {}, count.toLocaleString(locale))),
    e('div', {}, e('dt', {}, t('创建者')), e('dd', {}, userName(page.creator, page.creatorSuspended) || t('未记录'))),
    e('div', {}, e('dt', {}, t('创建时间')), e('dd', {}, created)))
}

function moveWithPermissionPreview(page, draft, destination) {
  return saveWithPermissionPreview(pageAPI(page, '/move/preview'), draft,
    preview => patch(page, { ...draft, preview }),
    { title: t('移动确认'), confirm: t('确认移动'), target: destination ? t`目标「${destination}」` : '' })
}

function movePage(page) {
  const spaces = state.spaces.filter(item => item.id === page.space)
  const picker = select('space', spaces.map(item => [item.id, item.name]))
  picker.value = String(page.space)
  const parent = select('parent', [[0, t('空间根目录')]])
  async function children() {
    const space = picker.value
    const options = await api(`/api/pages?space=${space}`)
    if (picker.value === space) parent.setChoices([[0, t('空间根目录')],
      ...options.filter(item => item.id !== page.id).map(item => [item.id, pageTitle(item.title)])])
  }
  picker.addEventListener('change', () => run(children))
  run(children)
  const modal = shortDialog(t('移动页面'), form(async values => {
    if (!(await flushEditor())) return
    const space = Number(values.space)
    const parentID = Number(values.parent)
    const destination = parentID ? parent.querySelector('.select-value').textContent : spaces.find(item => item.id === space)?.name
    if (!await moveWithPermissionPreview(page, { space, parent: parentID }, destination)) return
    modal.close()
    await visit(page.id)
  }, [field(t('目标空间'), picker), field(t('上级页面'), parent)], t('移动')))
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
  const panel = openDrawerPane(host, 'page-outline', t('页面目录'), body, t('目录'))
  panel.classList.add('outline-panel')
  const refresh = () => {
    const headings = documentHeadings(editor.view.dom)
    const firstLevel = Math.min(...headings.map(item => item.level))
    body.replaceChildren(headings.length ? e('ul', { class: 'page-outline' }, headings.map(({ heading, level, label }) =>
      e('li', { style: `--outline-depth: ${level - firstLevel}` }, button(label, () => {
        if (getComputedStyle(panel.closest('.side-panel')).position === 'fixed') closeDrawerPane(panel)
        heading.scrollIntoView({ block: 'start' })
      })))) : e('p', {}, t('此页暂无标题')))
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
  const attachments = input('attachments', { type: 'checkbox' })
  const combined = input('layout', { type: 'radio', value: 'combined' })
  const layout = e('fieldset', { class: 'export-layout' },
    e('legend', {}, t('导出结果')),
    e('label', { class: 'check-line' }, input('layout', { type: 'radio', value: 'separate', checked: true }), t('每个页面单独保存')),
    e('label', { class: 'check-line' }, combined, t('合并为一份文档')))
  const result = e('p', { class: 'export-result', role: 'status' })
  const optionsArea = e('div', { class: 'export-options' },
    field(t('文件格式'), format),
    e('label', { class: 'check-line' }, descendants, t('包含子页面')),
    e('label', { class: 'check-line' }, attachments, t('包含附件')), layout, result)
  function describeDownload() {
    const markdown = format.value === 'markdown'
    const ext = markdown ? '.md' : '.html'
    layout.hidden = layout.disabled = !markdown || !descendants.checked
    if (!layout.hidden && combined.checked) {
      result.textContent = attachments.checked
        ? t('子页面按页面树顺序合并为一份 .md。有附件时，文档和附件一起打包为 ZIP。')
        : t('下载一份 .md 文档，子页面按页面树顺序成为章节。')
    } else if (descendants.checked) {
      result.textContent = t`下载一个 ZIP，每个页面各保存为一个 ${ext} 文件。${attachments.checked ? t('附件随包下载。') : ''}`
    } else if (attachments.checked) {
      result.textContent = t`下载一个 ZIP，包含本页的 ${ext} 文档和可导出的附件。`
    } else {
      result.textContent = t`将下载「${pageTitle(page.title)}${ext}」。`
    }
  }
  optionsArea.addEventListener('change', describeDownload)
  describeDownload()
  const optionsForm = form(async values => {
    const children = Boolean(values.children)
    const withAttachments = Boolean(values.attachments)
    const options = new URLSearchParams({ format: values.format })
    if (children || withAttachments) {
      if (values.layout === 'combined') options.set('layout', 'combined')
      else options.set('zip', '1')
      options.set('children', Number(children))
      options.set('attachments', Number(withAttachments))
    }
    await downloadPage(page, `?${options}`)
    modal.close()
  }, [optionsArea], t('导出'))
  optionsForm.append(e('footer', { class: 'actions end-actions' }, button(t('取消'), () => modal.close()), optionsForm.querySelector('[type=submit]')))
  const modal = dialog(t('导出页面'), optionsForm)
  modal.classList.add('page-export-dialog')
  return modal
}

async function copyPageMarkdown(page) {
  await state.controller?.sync()
  const response = await fetch(appPath(pageAPI(page, '/export?format=markdown')))
  if (!response.ok) throw new Error(t('无法读取 Markdown'))
  const text = await response.text()
  try {
    await navigator.clipboard.writeText(text)
    notice(t('已复制'))
  } catch {
    downloadFile(`${pageTitle(page.title)}.md`, text, 'text/markdown;charset=utf-8')
  }
}

function importDialog(spaceID) {
  const modal = shortDialog(t('导入文件'), form(async (_values, data) => {
    const result = await put(`/api/import?space=${spaceID}`, data)
    modal.close()
    await loadWorkspace(state.page?.id)
    notice(t`已导入 ${result.count} 个页面`)
  }, [field(t('Markdown、HTML 或 ZIP'), input('file', { type: 'file', multiple: true, required: true, accept: '.md,.markdown,.html,.htm,.zip' }))], t('导入')))
}

function answerButton() {
  return button([icon('comment'), t('知识库问答')], () => showAnswers({
    query: '', space: state.answerMode === 'local' ? (state.externalEmbeddings && state.space || 0) : state.space || state.spaces[0]?.id || null, directory: 0,
  }), { class: 'sidebar-item has-icon workspace-answers', 'aria-haspopup': 'dialog' })
}

function setAnswerMode(mode) {
  if (state.answerMode === mode) return
  state.answerMode = mode
  $('.local-answers[open]')?.close()
  $('.workspace-answers')?.remove()
  if (mode) $('.sidebar-primary')?.lastElementChild?.before(answerButton())
}

async function showAnswers(options, initialTag = '', showRecent = false) {
  const route = state.route
  const { showLocalAnswers } = await import('./local-answers.js')
  if (!state.answerMode || route !== state.route || (options.modal && !options.modal.open) || $('.local-answers[open]')) return
  options.modal?.close()
  showLocalAnswers({
    ...options, user: state.user.id, spaces: state.spaces, externalEmbeddings: state.externalEmbeddings, external: state.answerMode === 'external',
    async open(source) {
      if (!await visit(source.id) || state.page?.id !== source.id || !state.controller) return
      if (state.page.revision !== source.revision || state.page.archivedAt || state.page.deleted) return notice(t('内容已更新'))
      if (source.block) state.controller.blockLinks.follow(new URLSearchParams({ block: source.block }))
    },
    fromSearch: Boolean(options.modal),
    search: () => showSearch(options.query, initialTag, showRecent, options.restore),
  })
}

function showSearch(query, initialTag = '', showRecent = false, restore) {
  const activeSpace = restore?.space ?? (initialTag ? 0 : state.space)
  const ask = state.answerMode && (options => showAnswers(options, initialTag, showRecent))
  return showDocumentSearch({ query, initialTag, activeSpace, ask, spaces: state.spaces, pages: state.pages.filter(page => !page.archivedAt),
    openPage: openSearchResult, recent: state.recent, user: state.user.id, continueReading, updateContinueReading, showRecent, restore })
}

async function openSearchResult(id, target) {
  if (!target) return visit(id)
  const reopen = () => showSearch(target.query, target.initialTag, false, target)
  try {
    if (!await visit(id) || state.page?.id !== id || !state.controller) return
  } catch (error) {
    if (error.status === 403 || error.status === 404) return reopen()
    throw error
  }
  showSearchLocation(state.controller.editor, target, state.page.revision, reopen)
}

async function showHistory(page, range = {}, active = () => true) {
  const route = state.route
  const userId = state.user.id
  const currentRequest = () => active() && route === state.route && state.page?.id === page.id && userId === state.user.id
  await state.controller?.sync()
  if (!currentRequest()) return
  const query = new URLSearchParams({ compare: '1' })
  if (range.version || range.baseline) query.set('version', range.version || range.baseline)
  if (range.initialFrom && range.initialTo) {
    query.set('from', range.initialFrom)
    query.set('to', range.initialTo)
  }
  const result = await api(pageAPI(page, '/history?' + query))
  if (!currentRequest() || (result.userId != null && result.userId !== userId)) return
  const { current } = result
  return showVersionHistory({
    page, ...result, renderContent: content, ...range,
    onOpenVersion: (version, active) => showHistory(page, { version }, active),
    onLabel: !current.deleted && can(current, 'properties') && can(current, 'history')
      ? change => put(pageAPI(page, '/history/label'), { ...change, userId }, 'PUT') : undefined,
    onRestore: page.reviewEnabled || page.deleted || !can(page, 'restore') ? undefined : async id => {
      if (!(await flushEditor({ close: false }))) throw new Error(t('源码修改尚未保存。'))
      if (!await restoreTasks(page, id)) return false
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
      if (!found) notice(t('原选区已删除或属于旧版本'))
      return found
    },
  })
}

function syncSidebarSpaces() {
  const name = $('#workspace-sidebar .space-picker strong')
  if (name) name.textContent = name.title = state.spaces.find(item => item.id === state.space)?.name || ''
}

function updateWorkspaceSpace({ id, name, sharing, visibility }) {
  const space = state.spaces.find(item => item.id === id)
  if (!space) return
  Object.assign(space, { name, sharing: !!sharing, visibility })
  const context = $('.settings-context [data-current-space]')
  if (context && $('.settings-space [name=space]')?.value === String(id)) {
    context.textContent = name
    for (const picker of document.querySelectorAll('.settings-space')) picker.refreshName?.()
  }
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

// The compact menu scrolls with the document. Capture it before replacing
// the list, since browser traversal can restore against a shorter section.
let settingsHomePosition
async function showSettings(section, request = 0, space, initial) {
  if ($('.workspace[inert]')) return
  const navigation = ++state.navigation
  const url = new URL(location.href)
  if (!url.searchParams.has('settings')) {
    ++state.route
    dismissMyPermissions()
    if (!(await flushEditor()) || navigation !== state.navigation) return
    settingsHomePosition = null
  } else if (url.searchParams.get('settings') === 'home') {
    settingsHomePosition = compactSettings() ? { section, top: window.scrollY } : null
  }
  const returning = navigateSettings(section, request, space)
  if (returning && (await returning || navigation !== state.navigation)) return
  closeFloatingPanel()
  window.scrollTo(0, 0)
  await renderSettings(section, true, initial)
}

async function returnToWorkspace() {
  const navigation = ++state.navigation
  if (await leaveSettingsHistory() || navigation !== state.navigation) return
  return loadWorkspaceURL(new URL(location.href), true)
}

async function renderSettings(key, focus = false, initial) {
  const previous = $('.settings-layout')?.dataset.active
  const previousScope = $('.settings-layout')?.dataset.scope
  const fromTab = document.activeElement?.closest('.settings-tabs')
  const sidebarTop = $('.settings-sidebar')?.scrollTop ?? 0
  prepareSettingsHistory(key)
  const application = managedApplication()
  const managedSpaces = state.spaces.filter(space => space.manageable)
  const { node, view, section, label, space } = settingsShell({
    key, admin: state.user.admin, spaces: managedSpaces, current: state.space, visit: showSettings, back: returnToWorkspace,
  })
  document.title = key === 'home' ? t('设置 · Knovia') : t`${label} · 设置 · Knovia`
  const base = new URL(location.href)
  base.searchParams.delete('deletionRequest')
  base.searchParams.delete('signupRequest')
  view.dataset.url = base.href
  app.replaceChildren(node)
  if (!previous) void refreshPending()
  if (!compactSettings()) {
    const sidebar = node.querySelector('.settings-sidebar')
    sidebar.scrollTop = previousScope === node.dataset.scope ? sidebarTop : 0
    revealCurrent(sidebar)
  }
  if (focus || previous) {
    const previousLink = previous && node.querySelector(`.settings-nav [data-pages~="${CSS.escape(previous)}"]`)
    const mobileTarget = key === 'home' ? previousLink || node.querySelector('.settings-name') : node.querySelector('.settings-home-back')
    const tab = fromTab && node.querySelector('.settings-tabs [aria-selected=true]')
    const target = tab || (compactSettings() ? mobileTarget : node.querySelector('[aria-current="page"]'))
    target?.focus({ preventScroll: true })
    if (compactSettings() && key === 'home' && previousLink) {
      if (settingsHomePosition?.section === previous) window.scrollTo(0, settingsHomePosition.top)
      previousLink.scrollIntoView({ block: 'nearest' })
    }
  }
  if (application && !managedSpaces.some(space => space.id === application.spaceId)) {
    view.append(e('p', { role: 'status' }, t('事项已处理或权限已变化。')))
    return
  }
  if (section === 'profile') renderProfile(view)
  else if (section === 'preferences') {
    renderPreferences(view)
    if (focus || previous) await refreshSession()
  }
  else if (section === 'usage') renderUsage(view)
  else if (section === 'templates' || section === 'space-templates') {
    const { showTemplateSettings } = await import('./template-settings.js')
    if (view.isConnected) showTemplateSettings(view, state.user, space, history.state?.settingsNavigation?.submission)
  }
  else if (section === 'space-embeddings') {
    const { showSpaceEmbeddings } = await import('./space-embeddings.js')
    if (view.isConnected) await showSpaceEmbeddings(view, space.id)
  }
  else if (section === 'ai') {
    const { showAnswerSettings } = await import('./answer-settings.js')
    const memberSettings = new Map(managedSpaces.map(({ id }) => [id, initial => showSettings('space-members', 0, id, initial)]))
    if (view.isConnected) await showAnswerSettings(view, setAnswerMode, memberSettings, value => { state.externalEmbeddings = value })
  }
  else if (section === 'webhooks') {
    const { showWebhooks } = await import('./webhooks.js')
    if (view.isConnected) await showWebhooks(view, key)
  }
  else if (section === 'space-hooks') {
    const { showGroupHooks } = await import('./group-hooks.js')
    if (view.isConnected) await showGroupHooks(view, space.id)
  }
  else if (section === 'tokens' || section === 'api-access') {
    const { showAPIAccess } = await import('./api-access.js')
    if (view.isConnected) await showAPIAccess(view, section === 'api-access')
  }
  else if (section === 'notifications') {
    const { showMattermost } = await import('./mattermost.js')
    if (view.isConnected) await showMattermost(view, false)
  }
  else if (section === 'identities' || section === 'providers') {
    const { showIdentitySettings } = await import('./identity-settings.js')
    if (view.isConnected) await showIdentitySettings(view, state.user, section === 'providers', () => changePassword(view))
  }
  else if (section === 'audit' || section === 'space-audit') {
    const { showAuditCenter } = await import('./audit-center.js')
    if (!view.isConnected) return
    await showAuditCenter(view, state.user.id, space?.id)
  }
  else if (section === 'licenses') {
    const { showLicenses } = await import('./licenses.js')
    if (!view.isConnected) return
    await showLicenses(view, state.version)
  } else {
    view.dataset.loading = 'true'
    const { showAdminSettings } = await import('./admin-settings.js')
    if (!view.isConnected) return
    await showAdminSettings(view, {
      section, spaceID: space?.id, application, initial,
      signupRequest: state.user.admin && section === 'signups' ? Number(new URLSearchParams(location.search).get('signupRequest')) : 0,
      deletionRequest: state.user.admin && section === 'space-deletions' ? Number(new URLSearchParams(location.search).get('deletionRequest')) : 0,
      currentUserID: state.user.id, adminEmail: state.user.email,
      onDeleteSpace: confirmSpaceDeletion, onUpdateSpace: updateWorkspaceSpace,
    })
    delete view.dataset.loading
  }
  restoreSettingsPanels(view)
}
