import { api, appPath, button, dialog, documentPath, element as e } from './dom.js'
import { icon } from './icons.js'
import './attachments.css'

const attachmentPath = /^\/files\/([a-f0-9]{64})$/

function attachmentID(href) {
  if (!href) return null
  let url
  try { url = new URL(href, document.baseURI) } catch { return null }
  if (url.origin !== location.origin) return null
  return (attachmentPath.exec(url.pathname) || attachmentPath.exec(documentPath(url.pathname)))?.[1] ?? null
}

export function attachmentDownloadURL(href) {
  const id = attachmentID(href)
  return id && appPath(`/files/${id}?download=1`)
}

export function downloadAttachment(href) {
  const url = attachmentDownloadURL(href)
  if (!url) return false
  e('a', { href: url, download: true }).click()
  return true
}

function documentAttachments(html) {
  const template = e('template')
  template.innerHTML = html || ''
  const ids = new Set()
  const add = ref => {
    const id = attachmentID(ref)
    if (id) ids.add(id)
  }
  for (const node of template.content.querySelectorAll('a[href],img[src],[data-kind][data-source]')) {
    if (['drawio', 'excalidraw'].includes(node.dataset.kind)) {
      try {
        const drawing = JSON.parse(node.dataset.source)
        add(drawing.file)
        add(drawing.preview)
      } catch { /* Older drawings may contain their source inline. */ }
    }
    add(node.getAttribute('href') || node.getAttribute('src'))
  }
  return [...ids]
}

async function metadata(ids, signal) {
  const files = []
  for (let start = 0; start < ids.length; start += 100) {
    files.push(...await api('/api/files/metadata', { method: 'POST', body: ids.slice(start, start + 100), signal }))
  }
  return files
}

function fileDetails(file) {
  const size = file.size < 1024 ? `${file.size} B` : file.size < 1024 ** 2
    ? `${(file.size / 1024).toFixed(1)} KiB` : `${(file.size / 1024 ** 2).toFixed(1)} MiB`
  return `${file.mime.split(';')[0]} · ${size}`
}

function downloadLink(file, compact = false) {
  return e('a', { class: 'attachment-save', href: appPath(`/files/${file.id}?download=1`), download: file.name,
    'aria-label': compact ? `下载 ${file.name}` : null }, icon('download'), compact ? '下载' : '下载原文件')
}

function previewAttachment(id) {
  const body = e('div', { class: 'attachment-preview' }, e('p', { role: 'status' }, '正在读取附件…'))
  const modal = dialog('附件预览', body)
  modal.classList.add('attachment-preview-dialog')
  const request = new AbortController()
  modal.addEventListener('close', () => request.abort(), { once: true })
  metadata([id], request.signal).then(([file]) => {
    if (!modal.open) return
    if (!file) { body.replaceChildren(e('p', { role: 'alert' }, '附件不存在或无权访问。')); return }
    const src = appPath(`/files/${id}?preview=1`)
    const fallback = e('p', { class: 'attachment-fallback' }, '此浏览器暂时无法预览该文件，可下载原文件查看。')
    let media
    if (file.preview === 'image') media = e('img', { alt: file.name })
    if (file.preview === 'pdf' && navigator.pdfViewerEnabled !== false) media = e('iframe', { title: file.name })
    if (file.preview === 'video' || file.preview === 'audio') {
      const player = e(file.preview, { controls: true, preload: 'metadata', playsinline: true })
      if (player.canPlayType(file.mime)) media = player
    }
    body.replaceChildren(e('div', { class: 'attachment-summary' },
      e('div', {}, e('strong', {}, file.name), e('small', {}, fileDetails(file))), downloadLink(file)), media || fallback)
    if (media) {
      media.addEventListener('error', () => media.replaceWith(fallback), { once: true })
      media.src = src
    }
  }).catch(error => {
    if (modal.open) body.replaceChildren(e('p', { role: 'alert' }, error.message))
  })
}

export function handleAttachmentClick(event) {
  const target = event.target instanceof Element && event.target.closest('a[href], img[src]')
  if (!target || target.hasAttribute('download')) return false
  const link = target.closest('a[href]')
  const id = attachmentID(link ? link.getAttribute('href') : target.getAttribute('src'))
  if (!id) return false
  event.preventDefault()
  previewAttachment(id)
  return true
}

// The saved markup determines membership. Each metadata lookup rechecks file access.
export function showAttachments({ html, editor, host }) {
  const list = e('div', { class: 'attachment-list', 'aria-live': 'polite' })
  const panel = dialog('附件', list, host)
  panel.classList.add('attachment-panel')
  let request
  let previous
  function refresh() {
    if (!panel.open) return
    const ids = documentAttachments(editor && !editor.isDestroyed ? editor.getHTML() : html)
    const fingerprint = ids.join('/')
    if (fingerprint === previous) return
    previous = fingerprint
    request?.abort()
    const current = new AbortController()
    request = current
    if (!ids.length) { list.replaceChildren(e('p', {}, '正文中暂无附件。')); return }
    list.replaceChildren(e('p', {}, '正在读取附件…'))
    metadata(ids, current.signal).then(files => {
      if (current.signal.aborted || !panel.open) return
      if (!files.length) { list.replaceChildren(e('p', {}, '暂无可访问的附件。')); return }
      list.replaceChildren(e('ul', {}, files.map(file => e('li', {},
        e('div', {}, button(file.name, () => previewAttachment(file.id)), e('small', {}, fileDetails(file))),
        downloadLink(file, true)))))
    }).catch(error => {
      if (!current.signal.aborted && panel.open) {
        list.replaceChildren(e('p', { role: 'alert' }, error.message), button('重试', () => { previous = null; refresh() }))
      }
    })
  }
  function close() { if (panel.open) panel.close() }
  refresh()
  editor?.on('destroy', close)
  editor?.on('update', refresh)
  panel.addEventListener('close', () => {
    request?.abort()
    editor?.off('destroy', close)
    editor?.off('update', refresh)
  }, { once: true })
  return panel
}
