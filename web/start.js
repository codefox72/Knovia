import './style.css'
import './entry.css'
import { t, loadEntryLanguage, loadFullLanguage } from './entry-i18n.js'
import { $, api, appPath, notice, button, bindWorkspace, documentPath, element as e } from './dom.js'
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
      const [{ openPublicPage }] = await Promise.all([import('./external-shares.js'), loadFullLanguage()])
      await openPublicPage(app, path, brand)
    }
    if (document.body.hasAttribute('data-share-locked')) {
      const [{ promptSharePassword }] = await Promise.all([import('./share-password.js'), loadEntryLanguage()])
      return promptSharePassword(app, path, brand, open)
    }
    return open()
  }
  // Start the session check before workspace preloads fill the connection pool.
  // The cookie hint only schedules a local download, even after logout in another tab.
  const sessionRequest = api('/api/session')
  const accountLink = hasMailLink() || new URLSearchParams(location.search).get('forgot') === '1'
  const warm = document.body.hasAttribute('data-workspace') && !accountLink
    ? import('./main.js').catch(() => null) : null
  const [session] = await Promise.all([sessionRequest, warm ? loadFullLanguage() : loadEntryLanguage()])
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
    loadFullLanguage(),
  ])
  await (workspace || await import('./main.js')).openWorkspace(session, preferences, details)
  if (session.identityError) notice(session.identityError)
}

window.addEventListener('hashchange', () => {
  if (hasMailLink()) location.reload()
})
migrateBrowserStorage(localStorage)
document.documentElement.dataset.theme = localStorage.getItem('knovia-theme') || 'system'
boot().catch(async error => {
  await loadEntryLanguage().catch(() => {})
  const request = error.requestPage ? button(t('申请阅读'), async () => {
    const { requestAccess } = await import('./page-access.js')
    requestAccess(error.requestPage, 'read')
  }, { class: 'primary' }) : null
  app.replaceChildren(e('main', { class: 'empty' }, brand(), e('h1', {}, request ? t('无法访问此页面') : t('无法打开 Knovia')), e('p', {}, error.message),
    e('div', { class: 'actions' }, request, e('a', { href: appPath('/') }, t('返回首页')))))
})
