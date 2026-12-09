import { appPath, documentPath, element } from './dom.js'

const attachmentPath = /^\/files\/[a-f0-9]{64}$/

export function attachmentDownloadURL(href) {
  if (!href) return null
  let url
  try { url = new URL(href, document.baseURI) } catch { return null }
  if (url.origin !== location.origin) return null
  const path = attachmentPath.test(url.pathname) ? url.pathname : documentPath(url.pathname)
  return attachmentPath.test(path) ? appPath(`${path}?download=1`) : null
}

export function downloadAttachment(href) {
  const url = attachmentDownloadURL(href)
  if (!url) return false
  element('a', { href: url, download: true }).click()
  return true
}
