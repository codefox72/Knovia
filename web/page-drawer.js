import { t } from './i18n.js'
import { button, element as e, iconButton } from './dom.js'

function tabFor(pane) {
  return pane.closest('.side-panel').querySelector(`[aria-controls="${pane.id}"]`)
}

export function activateDrawerPane(pane, focusTab = false) {
  const drawer = pane.closest('.side-panel')
  for (const item of drawer.querySelectorAll('.drawer-pane')) {
    const active = item === pane
    item.hidden = !active
    const tab = tabFor(item)
    tab.setAttribute('aria-selected', String(active))
    tab.tabIndex = active ? 0 : -1
  }
  drawer.setAttribute('aria-labelledby', pane.querySelector('h2').id)
  const target = focusTab ? tabFor(pane) : pane.querySelector('h2')
  target.focus({ preventScroll: true })
  return pane
}

export function closeDrawerPane(pane) {
  const drawer = pane.closest('.side-panel')
  if (!drawer) return
  const panes = [...drawer.querySelectorAll('.drawer-pane')]
  const index = panes.indexOf(pane)
  const active = !pane.hidden
  const tabGroup = tabFor(pane).parentElement
  const restoreTabFocus = tabGroup.contains(document.activeElement)
  tabGroup.remove()
  pane.remove()
  if (panes.length === 1) {
    drawer.close()
    drawer.remove()
  } else if (active) {
    activateDrawerPane(panes[index - 1] || panes[index + 1])
  } else if (restoreTabFocus) {
    activateDrawerPane(drawer.querySelector('.drawer-pane:not([hidden])'), panes.length > 2)
  }
  pane.dispatchEvent(new Event('close'))
}

export function openDrawerPane(host, id, title, content, label = title) {
  let drawer = host.querySelector(':scope > .side-panel')
  if (!drawer) {
    drawer = e('dialog', { class: 'side-panel' }, e('div', {
      class: 'drawer-tabs', role: 'tablist', 'aria-label': t('页面工具'),
    }))
    host.append(drawer)
    drawer.addEventListener('keydown', event => {
      if (event.defaultPrevented || event.isComposing) return
      const active = drawer.querySelector('.drawer-pane:not([hidden])')
      if (event.key === 'Escape') {
        event.preventDefault()
        closeDrawerPane(active)
        return
      }
      if (event.target.getAttribute('role') !== 'tab') return
      const panes = [...drawer.querySelectorAll('.drawer-pane')]
      const index = panes.indexOf(active)
      let next
      switch (event.key) {
        case 'ArrowLeft': next = (index + panes.length - 1) % panes.length; break
        case 'ArrowRight': next = (index + 1) % panes.length; break
        case 'Home': next = 0; break
        case 'End': next = panes.length - 1; break
        case 'Delete': closeDrawerPane(active); event.preventDefault(); return
        default: return
      }
      event.preventDefault()
      activateDrawerPane(panes[next], true)
    })
  }

  const heading = e('h2', { tabindex: -1, id: id + '-heading' }, title)
  const pane = e('section', { class: 'drawer-pane', id, role: 'tabpanel', 'aria-labelledby': id + '-tab' },
    e('header', {}, heading, iconButton('close', t('关闭'), () => closeDrawerPane(pane), { title: t`关闭「${label}」` })),
    e('div', { class: 'dialog-content', tabindex: 0 }, content))
  const tab = button(label, () => activateDrawerPane(pane, true), {
    role: 'tab', id: id + '-tab', 'aria-controls': id,
  })
  const close = iconButton('close', t`关闭「${label}」标签页`, () => closeDrawerPane(pane), { tabindex: -1 })
  drawer.querySelector('.drawer-tabs').append(e('div', { class: 'drawer-tab', role: 'presentation' }, tab, close))
  drawer.append(pane)
  if (!drawer.open) drawer.show()
  return activateDrawerPane(pane)
}
