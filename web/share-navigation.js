import { t } from './i18n.js'
import { button, dialog, element as e } from './dom.js'
import { documentHeadings } from './document-headings.js'
import { icon } from './icons.js'
import { enableSidebarResize } from './sidebar-resize.js'

function revealCurrent(list) {
  if (!list.clientHeight || list.scrollHeight <= list.clientHeight) return
  const current = list.querySelector('[aria-current]')
  if (!current) return
  const item = current.getBoundingClientRect()
  const bounds = list.getBoundingClientRect()
  if (item.top < bounds.top) list.scrollTop += item.top - bounds.top
  else if (item.bottom > bounds.bottom) list.scrollTop += item.bottom - bounds.bottom
}

function section(title, list, collapsible = false) {
  const heading = collapsible ? button([title, icon('chevron')], () => {
    const expanded = heading.getAttribute('aria-expanded') === 'true'
    heading.setAttribute('aria-expanded', String(!expanded))
  }, { 'aria-expanded': 'true', 'aria-controls': list.id }) : title
  return e('nav', { class: 'share-nav-section', 'aria-label': title }, e('h2', {}, heading), list)
}

function headingList(headings, body) {
  const firstLevel = Math.min(...headings.map(item => item.level))
  let active
  let jumpPosition
  function highlight(control) {
    if (active === control) return
    active?.removeAttribute('aria-current')
    control.setAttribute('aria-current', 'location')
    active = control
    revealCurrent(list)
  }
  const controls = headings.map(({ heading, label }, index) => button(label, () => {
    list.closest('dialog[open]')?.close()
    heading.tabIndex = -1
    heading.focus({ preventScroll: true })
    heading.scrollIntoView({ block: 'start' })
    jumpPosition = window.scrollY
    highlight(controls[index])
  }))
  const list = e('ul', { class: 'share-heading-list' }, headings.map(({ level }, index) =>
    e('li', { style: `--outline-depth:${level - firstLevel}` }, controls[index])))

  let frame
  function update() {
    frame = null
    if (jumpPosition === window.scrollY) return
    jumpPosition = null
    const threshold = parseFloat(getComputedStyle(headings[0].heading).scrollMarginTop) + 1
    const atEnd = window.scrollY > 0 && window.scrollY + window.innerHeight >= document.documentElement.scrollHeight - 1
    const index = atEnd ? headings.length - 1 : headings.findLastIndex(({ heading }) => heading.getBoundingClientRect().top <= threshold)
    highlight(controls[Math.max(0, index)])
  }
  function schedule() {
    if (frame == null) frame = requestAnimationFrame(update)
  }
  window.addEventListener('scroll', schedule, { passive: true })
  window.addEventListener('resize', schedule)
  new ResizeObserver(schedule).observe(body)
  schedule()
  return list
}

function openDrawer(sections, trigger) {
  const tabs = e('div', { class: 'share-nav-tabs', role: 'tablist', 'aria-label': t('阅读导航') })
  const panels = sections.map(({ label, list }) => {
    const id = list.id + '-panel'
    const tab = button(label, () => select(tab), { role: 'tab', id: id + '-tab', 'aria-controls': id })
    tabs.append(tab)
    return e('div', { id, role: 'tabpanel', 'aria-labelledby': tab.id }, list)
  })
  function select(tab) {
    panels.forEach((panel, i) => {
      const selected = tabs.children[i] === tab
      panel.hidden = !selected
      tabs.children[i].setAttribute('aria-selected', String(selected))
      tabs.children[i].tabIndex = selected ? 0 : -1
      if (selected) revealCurrent(sections[i].list)
    })
    tab.focus({ preventScroll: true })
  }
  tabs.addEventListener('keydown', event => {
    const last = panels.length - 1
    const current = [...tabs.children].indexOf(event.target)
    const next = { ArrowLeft: (current + last) % panels.length, ArrowRight: (current + 1) % panels.length, Home: 0, End: last }[event.key]
    if (next == null) return
    event.preventDefault()
    select(tabs.children[next])
  })
  const drawer = dialog(t('阅读导航'), [tabs, ...panels])
  drawer.classList.add('share-nav-drawer')
  drawer.setAttribute('closedby', 'any')
  trigger.setAttribute('aria-expanded', 'true')
  select(tabs.firstElementChild)
  drawer.addEventListener('click', event => {
    if (event.target.closest('a[href]')) drawer.close()
  })
  const narrow = matchMedia('(max-width: 700px)')
  const resize = () => { if (!narrow.matches) drawer.close() }
  narrow.addEventListener('change', resize)
  drawer.addEventListener('close', () => {
    narrow.removeEventListener('change', resize)
    for (const { nav, list } of sections) nav.append(list)
    trigger.setAttribute('aria-expanded', 'false')
  }, { once: true })
}

export function mountShareNavigation(reading, files, body) {
  const headings = documentHeadings(body)
  const sections = []
  if (files) {
    files.id = 'share-files'
    sections.push({ label: t('文件'), list: files, nav: section(t('文件列表'), files, headings.length > 0) })
  }
  if (headings.length) {
    const list = headingList(headings, body)
    list.id = 'share-headings'
    sections.push({ label: t('本文目录'), list, nav: section(t('本文目录'), list) })
  }
  if (!sections.length) return
  const sidebar = e('aside', { id: 'share-navigation', class: 'share-chapters', 'aria-label': t('阅读导航') }, sections.map(item => item.nav))
  const trigger = button([icon('list'), t('阅读导航')], () => openDrawer(sections, trigger), {
    class: 'share-nav-trigger', 'aria-haspopup': 'dialog', 'aria-expanded': 'false',
  })
  reading.prepend(trigger, sidebar)
  enableSidebarResize(reading, sidebar, { key: 'knovia-share-chapters-width', label: t('调整阅读导航宽度') })
  if (files) revealCurrent(files)
}
