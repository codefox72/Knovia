import { t, locale, loadEntryLanguage } from './entry-i18n.js'
import { icon, menuIcon } from './icons.js'

export const $ = (selector, root = document) => root.querySelector(selector)
export const basePath = new URL(document.baseURI).pathname.replace(/\/$/, '')
export const appPath = path => basePath + path
export let workspaceScope
export let pageSaveGzip = false
export let draftStoragePath = basePath

export function sessionScope(session) {
  return `knovia.${session.user.id}.${session.workspaceGeneration || ''}`
}

// Pin to this boot. A poll can see a replacement login cookie while the
// editor still contains unsaved changes from the previous workspace.
export function bindWorkspace(session) {
  workspaceScope = sessionScope(session)
  pageSaveGzip = Boolean(session.user.id) && session.pageSaveGzip === true
  if (session.workspaceGeneration) draftStoragePath += '@' + session.workspaceGeneration
}

export const contentURL = url => /^\/(?:files\/|share\/|\?page=)/.test(url || '') ? appPath(url) : url
export function documentPath(url) {
  return basePath && url.startsWith(basePath + '/') ? url.slice(basePath.length) : url
}

export function element(tag, attrs = {}, ...children) {
  const node = document.createElement(tag)
  for (const [name, value] of Object.entries(attrs)) {
    if (value == null || value === false) continue
    if (name.startsWith('on')) node.addEventListener(name.slice(2), value)
    else if (name === 'class') node.className = value
    else node.setAttribute(name, value === true ? '' : value)
  }
  node.append(...children.flat(Infinity).filter(child => child != null))
  return node
}

// Keep the current item visible without scrolling the surrounding document.
export function revealCurrent(list) {
  if (!list.clientHeight || list.scrollHeight <= list.clientHeight) return
  const current = list.querySelector('[aria-current]')
  if (!current) return
  const item = current.getBoundingClientRect()
  const bounds = list.getBoundingClientRect()
  if (item.top < bounds.top) list.scrollTop += item.top - bounds.top
  else if (item.bottom > bounds.bottom) list.scrollTop += item.bottom - bounds.bottom
}

// Use only for display. The editor and save requests must keep the actual title.
export function pageTitle(value) {
  return value || t('未命名页面')
}

// Apply the account status only to the displayed name, never to adjacent
// roles, emails or actions. Keep the original name for searches and editing.
export function userName(name, suspended) {
  return suspended ? element('s', { class: 'suspended-user', title: t('已停用') }, name) : name
}

export function personName(person) {
  return userName(person.name, person.suspended)
}

export function personNames(people, render = personName) {
  if (!people?.length) return null
  return people.flatMap((person, index) => index ? [t('、'), render(person)] : [render(person)])
}

export function button(label, action, attrs = {}) {
  return element('button', { type: 'button', ...attrs, onclick: () => run(action) }, label)
}

export function iconButton(glyph, label, action, attrs = {}) {
  return button(icon(glyph), action, { class: 'icon-button', 'aria-label': label, title: label, ...attrs })
}

export function decorateMenu(items) {
  for (const item of items) {
    if (!item.querySelector('.ui-icon')) item.prepend(menuIcon(item.textContent.trim()))
  }
}

export function run(action) {
  return Promise.resolve().then(action).catch(error => notice(error.message))
}

// Coalesce automatic refreshes only. User actions and permission checks can
// still force a newer read. Never let a stalled request block the next poll.
export function watchStatus(refresh, interval = 15000) {
  let active
  let started
  function check() {
    if (document.hidden || (active && performance.now() - started < interval)) return
    started = performance.now()
    const request = active = refresh()
    request.finally(() => { if (request === active) active = null })
  }
  window.addEventListener('focus', check)
  document.addEventListener('visibilitychange', check)
  window.setInterval(check, interval)
}

let messageTimer
export function notice(text) {
  let toast = $('.toast')
  if (!toast) {
    toast = element('div', { class: 'toast', role: 'status' })
    document.body.append(toast)
  }
  toast.textContent = text
  toast.hidden = false
  clearTimeout(messageTimer)
  messageTimer = setTimeout(() => { toast.hidden = true }, 4200)
}

class APIError extends Error {
  constructor(status, value) {
    super(value?.error || t`请求失败 (${status})`)
    this.status = status
    this.value = value
  }
}

export async function fetchAttachment(path, options) {
  const response = await fetch(appPath(path), options)
  if (!response.ok) {
    const error = [401, 403, 404].includes(response.status) ? t('附件不存在或无权访问。') : t('附件未能载入，可下载原文件查看。')
    throw new APIError(response.status, { error })
  }
  return response
}

export async function api(path, { method = 'GET', body, signal, snapshot, compressedPage } = {}) {
  const json = body !== undefined && !(body instanceof FormData) && !(body instanceof Blob)
  const previous = snapshot?.current
  const headers = json ? { 'Content-Type': 'application/json' } : {}
  if (workspaceScope && path !== '/api/session') headers['X-Knovia-Workspace'] = workspaceScope
  if (compressedPage) {
    headers['Content-Encoding'] = 'gzip'
    if (compressedPage.token) headers['X-Knovia-Page-Ack'] = compressedPage.token
  }
  if (previous) headers['If-None-Match'] = previous.etag
  const response = await fetch(appPath(path), {
    method,
    body: compressedPage?.blob ?? (json ? JSON.stringify(body) : body),
    headers,
    signal,
  })
  if (previous && response.status === 304) return previous.value
  const value = await response.json()
  if (snapshot && snapshot.current === previous) {
    const etag = response.headers.get('ETag')
    snapshot.current = response.ok && etag ? { etag, value } : undefined
  }
  if (!response.ok) {
    // The initial session can fail before its fallback message is ready.
    if (!value?.error) await loadEntryLanguage()
    throw new APIError(response.status, value)
  }
  return value
}

// Reload only when the effective language changed. This also resets the
// formatters and translated option lists created when modules are loaded.
export async function refreshLanguage() {
  const { language } = await api('/api/session')
  if (language && language !== locale) location.reload()
}

export function field(label, input) {
  return element('label', { class: 'field' }, element('span', {}, label), input)
}

export function input(name, options = {}) {
  return element('input', { name, ...options })
}

export function form(action, fields, submit) {
  const node = element('form', { class: 'form', onsubmit: event => {
    event.preventDefault()
    if (node.dataset.busy) return
    node.dataset.busy = 'true'
    const data = new FormData(node)
    run(() => action(Object.fromEntries(data), data)).finally(() => { delete node.dataset.busy })
  } }, fields, element('button', { class: 'primary', type: 'submit' }, submit))
  return node
}

export function dialog(title, content) {
  const headingID = `dialog-title-${Date.now()}-${Math.random().toString(36).slice(2)}`
  const node = element('dialog', { 'aria-labelledby': headingID },
    element('header', {}, element('h2', { id: headingID }, title), iconButton('close', t('关闭'), () => node.close())),
    element('div', { class: 'dialog-content' }, content))
  node.addEventListener('close', () => node.remove())
  decorateMenu(node.querySelectorAll('.menu > :is(button,a)'))
  document.body.append(node)
  node.showModal()
  fitDialog(node)
  return node
}

// Long forms and lists use a full page with document scrolling. Keep the
// original modal, focus trap and form controls when its content grows.
function fitDialog(node) {
  const observer = new ResizeObserver(() => {
    if (!node.open) return
    const style = getComputedStyle(node)
    const wide = node.scrollWidth > node.clientWidth + 1 && style.overflowX === 'auto'
    const tall = node.scrollHeight > node.clientHeight + 1 && style.overflowY === 'auto'
    if (!wide && !tall) return
    observer.disconnect()
    const top = window.scrollY
    const url = location.href
    node.classList.add('dialog-page')
    window.scrollTo(0, 0)
    if (node.contains(document.activeElement)) document.activeElement.scrollIntoView({ block: 'nearest' })
    node.addEventListener('close', () => {
      if (url === location.href) window.scrollTo(0, top)
    }, { once: true })
  })
  observer.observe(node)
  observer.observe(node.querySelector('header'))
  observer.observe(node.querySelector('.dialog-content'))
  node.addEventListener('close', () => observer.disconnect(), { once: true })
}

export function htmlView(html, { scopedURLs = false } = {}) {
  const div = element('div', { class: 'prose readonly' })
  // Only server-sanitized HTML is passed here.
  const template = element('template')
  template.innerHTML = html || ''
  if (!scopedURLs) {
    for (const node of template.content.querySelectorAll('[href],[src]')) {
      for (const attr of ['href', 'src']) {
        const value = node.getAttribute(attr)
        if (value != null) node.setAttribute(attr, contentURL(value))
      }
    }
  }
  div.append(template.content)
  return div
}

export function downloadFile(name, body, mime) {
  const url = URL.createObjectURL(new Blob([body], { type: mime }))
  const link = element('a', { href: url, download: name })
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 3000)
}

let floatingPanel

export function closeFloatingPanel() {
  floatingPanel?.close()
}

export function openFloatingPanel(panel, anchor, { trigger, align = 'start', onEscape, onClose, trackSize = false } = {}) {
  closeFloatingPanel()
  // A caret can move independently of its editor, including inside a table.
  const followsAnchor = typeof anchor === 'function'
  let frame
  const listeners = new AbortController()
  const options = { capture: true, signal: listeners.signal }
  const close = (restoreFocus = false) => {
    if (listeners.signal.aborted) return
    listeners.abort()
    if (frame != null) cancelAnimationFrame(frame)
    observer?.disconnect()
    panel.remove()
    trigger?.setAttribute('aria-expanded', 'false')
    floatingPanel = undefined
    onClose?.()
    if (restoreFocus) trigger?.focus({ preventScroll: true })
  }
  floatingPanel = { trigger, close }
  const host = trigger?.closest('dialog[open]:not(.side-panel)') || document.body
  host.append(panel)
  trigger?.setAttribute('aria-expanded', 'true')
  function position(rect) {
    if (!rect) return close()
    const { width, height } = panel.getBoundingClientRect()
    const left = align === 'end' ? rect.right - width : rect.left
    const below = rect.bottom + 6
    const top = below + height <= innerHeight - 8 ? below : rect.top - height - 6
    panel.style.left = `${Math.max(8, Math.min(left, innerWidth - width - 8))}px`
    panel.style.top = `${Math.max(8, Math.min(top, innerHeight - height - 8))}px`
  }
  const observer = trackSize || followsAnchor
    ? new ResizeObserver(() => position(followsAnchor ? anchor() : trigger.getBoundingClientRect()))
    : null
  observer?.observe(panel)
  if (observer && trigger.parentElement) observer.observe(trigger.parentElement)
  position(followsAnchor ? anchor() : anchor)

  document.addEventListener('pointerdown', event => {
    if (!panel.contains(event.target) && !trigger?.contains(event.target)) close()
  }, options)
  document.addEventListener('keydown', event => {
    if (event.key !== 'Escape' || event.isComposing) return
    event.preventDefault()
    event.stopPropagation()
    close(true)
    onEscape?.()
  }, options)
  window.addEventListener('resize', () => close(), options)
  window.addEventListener('scroll', event => {
    if (event.target instanceof Node && panel.contains(event.target)) return
    if (followsAnchor) {
      frame ??= requestAnimationFrame(() => {
        frame = undefined
        position(anchor())
      })
      return
    }
    // A scroll enqueued before the click can arrive after a picker opens.
    const rect = trigger?.getBoundingClientRect()
    if (rect && rect.top === anchor.top && rect.left === anchor.left) return
    close()
  }, options)
  return close
}

export function menuGroup(label, items) {
  if (!items.some(Boolean)) return null
  return element('div', { class: 'menu-group', role: 'group', 'aria-label': label },
    element('span', { class: 'menu-group-label', 'aria-hidden': 'true' }, label), items)
}

export function popoverMenu(trigger, label, children, align = 'start', className = '') {
  if (floatingPanel?.trigger === trigger) {
    closeFloatingPanel()
    return
  }
  const menu = element('div', { class: `action-popover ${className}`.trim(), role: 'menu', 'aria-label': label }, children)
  const buttons = [...menu.querySelectorAll('button')]
  for (const item of buttons) item.setAttribute('role', 'menuitem')
  decorateMenu(buttons)
  const close = openFloatingPanel(menu, trigger.getBoundingClientRect(), { trigger, align })
  menu.addEventListener('click', event => {
    if (event.target.closest('button:not([disabled])')) close(true)
  }, { capture: true })
  menu.addEventListener('keydown', event => {
    const enabled = buttons.filter(item => item.isConnected && !item.disabled)
    const index = enabled.indexOf(document.activeElement)
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      if (!enabled.length) return
      event.preventDefault()
      const step = event.key === 'ArrowDown' ? 1 : -1
      enabled[(index + step + enabled.length) % enabled.length].focus()
    } else if (event.key === 'Home' || event.key === 'End') {
      event.preventDefault()
      enabled[event.key === 'Home' ? 0 : enabled.length - 1]?.focus()
    } else if (event.key === 'Tab') close(true)
  })
  buttons.find(item => !item.disabled)?.focus({ preventScroll: true })
  return menu
}
