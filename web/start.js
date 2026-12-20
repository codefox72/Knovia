import './style.css'
import './entry.css'
import { t } from './i18n.js'
import { $, api, appPath, notice, bindWorkspace, documentPath, element as e } from './dom.js'
import { auth, brand, identityFeedback } from './auth.js'
import { migrateBrowserStorage } from './local-storage.js'

const app = $('#app')
const mailLinkKeys = ['register', 'invite', 'reset']
const hasMailLink = () => {
  const links = new URLSearchParams(location.hash.slice(1))
  return mailLinkKeys.some(key => links.get(key))
}

async function boot() {
  const path = documentPath(location.pathname)
  if (path.startsWith('/share/')) {
    window.addEventListener('pageshow', event => {
      if (event.persisted) { app.replaceChildren(); location.reload() }
    })
    async function open() {
      const { openPublicPage } = await import('./external-shares.js')
      await openPublicPage(app, path, brand)
    }
    if (document.body.hasAttribute('data-share-locked')) {
      const { promptSharePassword } = await import('./share-password.js')
      return promptSharePassword(app, path, brand, open)
    }
    return open()
  }
  // The cookie hint only schedules a local download. The session endpoint
  // decides which screen to display, even after logout in another tab.
  const accountLink = hasMailLink() || new URLSearchParams(location.search).get('forgot') === '1'
  const warm = document.body.hasAttribute('data-workspace') && !accountLink
    ? import('./main.js').catch(() => null) : null
  const session = await api('/api/session')
  if (location.hash.startsWith('#identity=')) {
    session.identityError = await identityFeedback(new URLSearchParams(location.hash.slice(1)))
    history.replaceState(history.state, '', location.pathname + location.search)
  }
  if (!session.user.id || (session.ready && accountLink)) {
    auth(app, session, new URLSearchParams(location.hash.slice(1)))
    return
  }
  bindWorkspace(session)
  const [workspace, preferences, details] = await Promise.all([
    warm || import('./main.js'),
    api('/api/account/preferences').catch(() => null),
    api('/api/account/details').catch(() => null),
  ])
  await (workspace || await import('./main.js')).openWorkspace(session, preferences, details)
  if (session.identityError) notice(session.identityError)
}

window.addEventListener('hashchange', () => {
  if (hasMailLink()) location.reload()
})
migrateBrowserStorage(localStorage)
document.documentElement.dataset.theme = localStorage.getItem('knovia-theme') || 'system'
boot().catch(error => {
  app.replaceChildren(e('main', { class: 'empty' }, brand(), e('h1', {}, t('无法打开 Knovia')), e('p', {}, error.message), e('a', { href: appPath('/') }, t('返回首页'))))
})
