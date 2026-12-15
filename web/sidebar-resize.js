import { t } from './i18n.js'
import { basePath, element } from './dom.js'

const minimumWidth = 200
const maximumWidth = 520
const sessionWidths = new Map()

export function enableSidebarResize(container, sidebar, { key = 'knovia-sidebar-width', label = t('调整侧栏宽度') } = {}) {
  const storageKey = key + basePath
  const savedWidth = sessionWidths.get(storageKey) ?? Number(localStorage.getItem(storageKey))
  let preferredWidth = Number.isFinite(savedWidth) && savedWidth > 0 ? savedWidth : null
  const handle = element('div', {
    class: 'sidebar-resizer', role: 'separator', tabindex: 0, title: label,
    'aria-label': label, 'aria-controls': sidebar.id, 'aria-orientation': 'vertical',
    'aria-valuemin': minimumWidth,
  })
  sidebar.append(handle)
  let drag = null

  function displayWidth(width) {
    if (width === null) {
      container.style.removeProperty('--sidebar-width')
    } else {
      const size = Math.max(minimumWidth, Math.min(maximumWidth, Math.round(width)))
      container.style.setProperty('--sidebar-width', `${size}px`)
    }
  }

  function saveWidth(startWidth) {
    const width = sidebar.offsetWidth
    if (width !== startWidth) {
      preferredWidth = width
      sessionWidths.set(storageKey, width)
      try {
        localStorage.setItem(storageKey, String(width))
      } catch {
        // Keep the chosen width for this session if storage is full.
      }
    }
    displayWidth(preferredWidth)
  }

  handle.addEventListener('pointerdown', event => {
    if (event.button !== 0 || drag) return
    event.preventDefault()
    handle.focus({ preventScroll: true })
    drag = { id: event.pointerId, x: event.clientX, startWidth: sidebar.offsetWidth }
    handle.setPointerCapture(event.pointerId)
  })
  function resize(event) {
    displayWidth(drag.startWidth + event.clientX - drag.x)
  }
  handle.addEventListener('pointermove', event => {
    if (event.pointerId === drag?.id) resize(event)
  })
  handle.addEventListener('pointerup', event => {
    if (event.pointerId !== drag?.id) return
    resize(event)
    saveWidth(drag.startWidth)
    drag = null
  })
  handle.addEventListener('lostpointercapture', event => {
    if (event.pointerId !== drag?.id) return
    drag = null
    displayWidth(preferredWidth)
  })
  handle.addEventListener('keydown', event => {
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
    event.preventDefault()
    const step = event.key === 'ArrowLeft' ? -10 : 10
    const startWidth = sidebar.offsetWidth
    displayWidth(startWidth + step)
    saveWidth(startWidth)
  })

  displayWidth(preferredWidth)
  const observer = new ResizeObserver(() => {
    if (!handle.offsetWidth) return
    handle.setAttribute('aria-valuemax', Math.min(maximumWidth, Math.round(container.clientWidth / 2)))
    handle.setAttribute('aria-valuenow', sidebar.offsetWidth)
  })
  observer.observe(container)
  observer.observe(sidebar)
}
