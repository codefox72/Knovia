import { icon, menuIcon } from './icons.js'

export const $ = (selector, root = document) => root.querySelector(selector)
export const basePath = new URL(document.baseURI).pathname.replace(/\/$/, '')
export const appPath = path => basePath + path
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

export class APIError extends Error {
  constructor(status, value) {
    super(value?.error || `请求失败 (${status})`)
    this.status = status
    this.value = value
  }
}

export async function api(path, { method = 'GET', body, signal } = {}) {
  const json = body !== undefined && !(body instanceof FormData) && !(body instanceof Blob)
  const response = await fetch(appPath(path), {
    method,
    body: json ? JSON.stringify(body) : body,
    headers: json ? { 'Content-Type': 'application/json' } : {},
    signal,
  })
  const value = await response.json()
  if (!response.ok) throw new APIError(response.status, value)
  return value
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

export function dialog(title, content, sideHost) {
  const headingID = `dialog-title-${Date.now()}-${Math.random().toString(36).slice(2)}`
  const heading = element('h2', { id: headingID, tabindex: sideHost ? -1 : null, autofocus: Boolean(sideHost) }, title)
  const node = element('dialog', { 'aria-labelledby': headingID, class: sideHost ? 'side-panel' : null },
    element('header', {}, heading, iconButton('close', '关闭', () => node.close())),
    element('div', { class: 'dialog-content', tabindex: sideHost ? 0 : null }, content))
  node.addEventListener('close', () => node.remove())
  decorateMenu(node.querySelectorAll('.menu > :is(button,a)'))
  if (sideHost) {
    sideHost.querySelector('dialog.side-panel[open]')?.close('replaced')
    sideHost.append(node)
    node.show()
    node.addEventListener('keydown', event => {
      if (event.key === 'Escape') node.close()
    })
  } else {
    document.body.append(node)
    node.showModal()
  }
  return node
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
  const listeners = new AbortController()
  const options = { capture: true, signal: listeners.signal }
  const close = (restoreFocus = false) => {
    if (listeners.signal.aborted) return
    listeners.abort()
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
    const { width, height } = panel.getBoundingClientRect()
    const left = align === 'end' ? rect.right - width : rect.left
    const below = rect.bottom + 6
    const top = below + height <= innerHeight - 8 ? below : rect.top - height - 6
    panel.style.left = `${Math.max(8, Math.min(left, innerWidth - width - 8))}px`
    panel.style.top = `${Math.max(8, Math.min(top, innerHeight - height - 8))}px`
  }
  const observer = trackSize ? new ResizeObserver(() => position(trigger.getBoundingClientRect())) : null
  observer?.observe(panel)
  if (observer && trigger.parentElement) observer.observe(trigger.parentElement)
  position(anchor)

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
    if (!(event.target instanceof Node) || !panel.contains(event.target)) close()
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
  const enabled = buttons.filter(item => !item.disabled)
  const close = openFloatingPanel(menu, trigger.getBoundingClientRect(), { trigger, align })
  menu.addEventListener('click', event => {
    if (event.target.closest('button:not([disabled])')) close(true)
  }, { capture: true })
  menu.addEventListener('keydown', event => {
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
  enabled[0]?.focus({ preventScroll: true })
  return menu
}
