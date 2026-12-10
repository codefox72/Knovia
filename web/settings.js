import { button, element as e } from './dom.js'
import { icon } from './icons.js'
import './settings.css'

export function settingsPanel(host, title, content) {
  const previous = host.lastElementChild
  const restore = document.activeElement
  const heading = e('h1', { tabindex: -1 }, title)
  const panel = e('section', { class: 'settings-panel', 'aria-label': title },
    button([icon('back'), '返回'], () => panel.close(), { class: 'settings-panel-back has-icon' }),
    heading, content)

  panel.close = () => {
    if (!panel.isConnected) return
    panel.remove()
    if (previous) previous.hidden = false
    panel.dispatchEvent(new Event('close'))
    if (restore?.isConnected) restore.focus({ preventScroll: true })
  }
  if (previous) previous.hidden = true
  host.append(panel)
  const focus = panel.querySelector('[autofocus]') || heading
  focus.focus({ preventScroll: true })
  window.scrollTo(0, 0)
  return panel
}

export function settingsShell(groups, active, visit, back) {
  const nav = e('nav', { class: 'settings-nav', 'aria-label': '设置导航' },
    groups.map(([group, entries]) => e('section', { 'aria-label': group },
      e('h2', {}, group), entries.map(([key, label, glyph]) => button([icon(glyph), label],
        () => visit(key), { 'aria-current': key === active ? 'page' : null })))))
  const sidebar = e('aside', { class: 'settings-sidebar' },
    button([icon('back'), '返回 Knovia'], back, { class: 'settings-return has-icon' }),
    e('p', { class: 'settings-name' }, '设置'), nav)
  const main = e('main', { class: 'settings-main', 'aria-label': '设置' })
  const currentGroup = groups.find(([, entries]) => entries.some(([key]) => key === active))
  const view = e('div', { class: 'settings-view' })
  main.append(e('div', { class: 'settings-context' }, '设置', e('span', { 'aria-hidden': 'true' }, '/'), currentGroup[0]), view)
  return { node: e('div', { class: 'settings-layout' }, sidebar, main), view }
}
