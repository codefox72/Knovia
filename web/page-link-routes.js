import { appPath, basePath } from './dom.js'

let canonicalOrigin

function originKey(url) {
  return `${url.protocol}//${url.hostname.replace(/\.$/, '')}${url.port ? `:${url.port}` : ''}`
}

export function configurePageLinkOrigin(value) {
  canonicalOrigin = value ? originKey(new URL(value)) : null
}

export function internalPageLink(href) {
  if (!href || href.includes('\\') || href.startsWith('///')) return null
  try {
    const url = new URL(href.startsWith('/?') ? appPath(href) : href, document.baseURI)
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) return null
    const origin = originKey(url)
    if (origin !== originKey(location) && origin !== canonicalOrigin) return null
    if (url.pathname !== basePath && url.pathname !== basePath + '/') return null
    const id = url.searchParams.get('page')
    if (!/^[1-9][0-9]*$/.test(id)) return null
    return { id, href: appPath('/' + url.search + url.hash) }
  } catch { return null }
}
