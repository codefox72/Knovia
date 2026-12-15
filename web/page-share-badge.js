import { t } from './i18n.js'
import { api, button, element as e, iconButton, notice, openFloatingPanel } from './dom.js'
import { icon } from './icons.js'

let statusRequest = 0
let activePanel

export function pageShareBadge(pageId) {
  const badge = button([icon('link'), t('已对外分享'), icon('chevron')], () => toggleSources(badge), {
    class: 'page-share-badge', 'data-page-id': pageId, hidden: true,
    title: t('查看分享来源'), 'aria-haspopup': 'dialog', 'aria-expanded': 'false',
  })
  queueMicrotask(() => { if (badge.isConnected) void refreshShareBadge() })
  return badge
}

function renderTrail({ trail = [], restricted }) {
  const rows = trail.map(({ title, sharedHere }, index) => {
    const current = index === trail.length - 1
    const label = sharedHere ? (current ? t('本页独立分享') : t('上级页面分享')) : current ? t('当前页') : ''
    const mark = sharedHere ? 'link' : current ? 'file' : null
    return e('li', { class: 'share-origin-step', 'data-source': sharedHere, 'aria-current': current ? 'page' : null },
      e('span', { class: 'share-origin-mark', 'aria-hidden': true }, mark ? icon(mark) : null),
      e('span', { class: 'share-origin-name' }, title || t('受限页面')),
      label ? e('span', { class: 'share-origin-label' }, label) : null)
  })
  return [
    restricted ? e('p', { class: 'share-origin-private' }, icon('key'), t('上级页面分享'), e('small', {}, t('来源页受限'))) : null,
    rows.length ? e('ol', { class: 'share-origin-trail', 'aria-label': t('来源页到当前页的路径') }, rows) : null,
  ].filter(Boolean)
}

function toggleSources(badge) {
  if (activePanel?.badge === badge) { activePanel.close(true); return }
  const controller = new AbortController()
  const body = e('div', { class: 'share-origin-body' }, e('p', { role: 'status' }, t('正在读取分享来源…')))
  const dismiss = iconButton('close', t('关闭'), () => close(true))
  const panel = e('section', { id: 'page-share-sources', class: 'share-origin-panel', role: 'dialog', 'aria-labelledby': 'share-origin-heading' },
    e('header', {}, e('h2', { id: 'share-origin-heading' }, t('分享来源')), dismiss), body)
  const anchor = badge.getBoundingClientRect()
  const room = Math.max(anchor.top, window.innerHeight - anchor.bottom) - 14
  panel.style.setProperty('--origin-room', Math.max(100, room) + 'px')
  const close = openFloatingPanel(panel, anchor, {
    trigger: badge, trackSize: true,
    onClose: () => { controller.abort(); badge.removeAttribute('aria-controls'); activePanel = null },
  })
  badge.setAttribute('aria-controls', panel.id)
  let displayed
  activePanel = { badge, close, signal: controller.signal,
    show(sources) {
      const key = JSON.stringify(sources)
      if (key === displayed) return
      body.replaceChildren(...renderTrail(sources))
      body.tabIndex = body.scrollHeight > body.clientHeight ? 0 : -1
      displayed = key
    },
    error() {
      displayed = undefined
      body.replaceChildren(e('p', { role: 'alert' }, t('分享来源暂时无法读取。')), button(t('重试'), refreshShareBadge))
    },
  }
  panel.addEventListener('focusout', event => {
    if (event.relatedTarget && event.relatedTarget !== badge && !panel.contains(event.relatedTarget)) close()
  })
  dismiss.focus({ preventScroll: true })
  void refreshShareBadge()
}

export async function refreshShareBadge() {
  const badge = document.querySelector('.page-share-badge')
  if (!badge || document.hidden) return
  const panel = activePanel?.badge === badge ? activePanel : null
  const request = ++statusRequest
  try {
    const { shared, sources } = await api(`/api/pages/${badge.dataset.pageId}/share-status${panel ? '?details=1' : ''}`, { signal: panel?.signal })
    if (request !== statusRequest || !badge.isConnected || panel?.signal.aborted) return
    badge.hidden = !shared
    if (panel && !shared) {
      panel.close()
      notice(t('本页当前没有生效的站外分享。'))
    } else if (panel) panel.show(sources)
  } catch (error) {
    if (request !== statusRequest || panel?.signal.aborted || !badge.isConnected) return
    if ([401, 403, 404].includes(error.status)) {
      badge.hidden = true
      panel?.close()
    } else panel?.error()
  }
}

export function watchPageShareStatus() {
  window.addEventListener('focus', refreshShareBadge)
  document.addEventListener('visibilitychange', refreshShareBadge)
  window.setInterval(refreshShareBadge, 15000)
}
