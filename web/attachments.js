import { t } from './i18n.js'
import { api, appPath, button, dialog, documentPath, element as e, iconButton } from './dom.js'
import { closeDrawerPane, openDrawerPane } from './page-drawer.js'
import { icon } from './icons.js'
import { textAttachmentPreview } from './text-attachment.js'
import { archiveAttachmentPreview } from './archive-attachment.js'
import { officeAttachmentPreview } from './office-attachment.js'
import './attachments.css'

const attachmentPath = /^\/files\/([a-f0-9]{64})$/

export function attachmentID(href) {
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

async function metadata(ids, signal, textMatch) {
  const files = []
  for (let start = 0; start < ids.length; start += 100) {
    files.push(...await api('/api/files/metadata' + (textMatch ? '?currentText=1' : ''), { method: 'POST', body: ids.slice(start, start + 100), signal }))
  }
  // Both inline and enlarged previews must still match the exact cited
  // page, even when another page independently grants access to the file.
  if (files.length && textMatch?.recheck && !await textMatch.recheck(signal)) return []
  return files
}

function fileSize(file) {
  return file.size < 1024 ? `${file.size} B` : file.size < 1024 ** 2
    ? `${(file.size / 1024).toFixed(1)} KiB` : `${(file.size / 1024 ** 2).toFixed(1)} MiB`
}

function fileDetails(file) {
  return `${file.mime.split(';')[0]} · ${fileSize(file)}`
}

function archiveDownloadOnly(file) {
  return !file.preview && /\.(7z|rar)$/i.test(file.name)
}

function downloadLink(file, compact = false) {
  return e('a', { class: 'attachment-save', href: appPath(`/files/${file.id}?download=1${file.textMatch ? '&currentText=1' : ''}`), download: file.name,
    'aria-label': compact ? t`下载 ${file.name}` : null }, icon('download'), compact ? t('下载') : t('下载原文件'))
}

function imagePreview(image, stage, modal) {
  const surface = e('div', { class: 'preview-image-surface', tabindex: 0, 'aria-label': t('图片查看区') }, image)
  const scale = e('output', { 'aria-label': t('图片缩放比例') })
  const steps = [0.125, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 4]
  let ratio
  const smaller = iconButton('minus', t('缩小图片'), () => zoom(-1))
  const larger = iconButton('plus', t('放大图片'), () => zoom(1))
  const fit = button([icon('resize'), t('适应窗口')], () => { ratio = undefined; layout() })
  const controls = e('div', { class: 'preview-zoom', role: 'group', 'aria-label': t('图片缩放'), hidden: true },
    smaller, scale, larger, fit)
  function fitRatio() {
    return Math.min(surface.clientWidth / image.naturalWidth, surface.clientHeight / image.naturalHeight, 1)
  }
  function layout() {
    if (!image.naturalWidth || !surface.clientWidth) return
    const value = ratio ?? fitRatio()
    image.style.width = `${image.naturalWidth * value}px`
    scale.value = Math.round(value * 100) + '%'
    smaller.disabled = value <= steps[0]
    larger.disabled = value >= steps.at(-1)
    controls.hidden = false
  }
  function zoom(direction) {
    const value = ratio ?? fitRatio()
    ratio = direction > 0 ? steps.find(step => step > value) : steps.findLast(step => step < value)
    layout()
  }
  stage.append(surface, controls)
  image.addEventListener('load', layout, { once: true })
  const observer = new ResizeObserver(layout)
  observer.observe(surface)
  modal.addEventListener('close', () => observer.disconnect(), { once: true })
}

const previewKind = file => file.preview === 'zip' ? 'archive' : file.preview
const loadingPreview = () => e('div', { class: 'attachment-preview' },
  e('p', { class: 'preview-status', role: 'status' }, t('正在读取附件…')))

function previewDetails(file) {
  const suffix = /\.([a-z0-9]{1,8})$/i.exec(file.name)?.[1].toUpperCase()
  const type = { image: t('图片'), pdf: t('文档'), video: t('视频'), audio: t('音频'), text: t('纯文本'),
    markdown: t('Markdown 文档'), archive: t('压缩包'), office: t('Office 文档') }[previewKind(file)]
  return [suffix || file.mime.split(';')[0], type, fileSize(file)].filter(Boolean).join(' · ')
}

function previewError(stage, error) {
  const message = [401, 403, 404].includes(error.status) ? t('附件不存在或无权访问。') : error.message || error
  stage.dataset.kind = 'message'
  stage.replaceChildren(e('div', { class: 'preview-message', role: 'status' },
    e('span', { class: 'preview-message-icon' }, icon('file')), e('p', {}, message)))
}

// List rows and document links share the same renderers and file access checks.
async function renderAttachment(file, stage, signal, modal) {
  const kind = previewKind(file)
  const renderer = { text: textAttachmentPreview, markdown: textAttachmentPreview,
    archive: archiveAttachmentPreview, office: officeAttachmentPreview }[kind]
  if (renderer) {
    const content = await renderer(file, signal, fileSize)
    if (signal.aborted) return
    stage.dataset.kind = kind
    stage.replaceChildren(content)
    const target = content.querySelector('.preview-line-match')
    if (target) {
      const y = target.getBoundingClientRect().top - content.getBoundingClientRect().top
      content.scrollTop = Math.max(0, y - content.clientHeight / 3)
    }
    return
  }
  let media
  if (kind === 'image') media = e('img', { alt: file.name, decoding: 'async' })
  if (kind === 'pdf' && navigator.pdfViewerEnabled !== false) media = e('iframe', { title: file.name })
  if (kind === 'video' || kind === 'audio') {
    const player = e(kind, { controls: true, preload: 'metadata', playsinline: true })
    if (player.canPlayType(file.mime)) media = player
  }
  if (!media) {
    if (/\.zip$/i.test(file.name)) return previewError(stage, t('无法读取 ZIP 目录，文件可能不完整。可下载原文件查看。'))
    if (/\.(docx|xlsx?|pptx)$/i.test(file.name)) return previewError(stage, t('这份文档无法在线预览，可下载原文件查看。'))
    return previewError(stage, t('此浏览器无法预览该格式，可下载原文件查看。'))
  }
  stage.replaceChildren()
  stage.dataset.kind = kind
  if (kind === 'image' && modal) imagePreview(media, stage, modal)
  else if (kind === 'audio') stage.append(e('div', { class: 'preview-audio' },
    e('span', { class: 'preview-message-icon' }, icon('audio')), media))
  else stage.append(media)
  media.addEventListener('error', () => previewError(stage, t('附件未能载入，可下载原文件查看。')), { once: true, signal })
  if (kind === 'audio' || kind === 'video') {
    signal.addEventListener('abort', () => {
      media.pause()
      media.removeAttribute('src')
      media.load()
    }, { once: true })
  }
  const page = kind === 'pdf' && file.textMatch?.page
  media.src = appPath('/files/' + file.id + '?preview=1' + (file.textMatch ? '&currentText=1' : '')) +
    (page ? '#page=' + page : '')
}

// Resolve the file type on demand. Only one row in a list may own a preview.
export function attachmentListPreview({ viewport, onChange, onUnavailable } = {}) {
  let active
  function close(restore = false) {
    if (!active) return false
    active.request.abort()
    active.panel.remove()
    active.trigger.setAttribute('aria-expanded', 'false')
    if (restore) {
      active.returnTo.focus({ preventScroll: Boolean(viewport) })
      if (viewport) viewport.scrollTop = active.scrollTop
    }
    active = null
    onChange?.(false)
    return true
  }
  function fileButton(file, { label = file.name, attrs, openPage, textMatch } = {}) {
    const trigger = button(label, async () => {
      const collapse = active?.trigger === trigger
      const rowTop = active && viewport ? trigger.getBoundingClientRect().top : null
      close(collapse)
      if (collapse || !trigger.isConnected) return
      // The previous preview can be taller than the viewport. Preserve the
      // selected row's position when that content disappears above it.
      if (rowTop !== null) viewport.scrollTop += trigger.getBoundingClientRect().top - rowTop
      const request = new AbortController()
      const { signal } = request
      const stage = loadingPreview()
      const controls = e('div', { class: 'inline-preview-tools' },
        iconButton('close', t('收起预览'), () => close(true)))
      const panel = e('div', { class: 'inline-attachment-preview', role: 'region', 'aria-label': t('附件预览') }, controls, stage)
      // A keyboard shortcut can open the preview from the row's primary action.
      const row = trigger.closest('li, .inventory-row')
      const focused = document.activeElement
      const returnTo = viewport && (focused.matches('input[type=search]') || row.contains(focused)) ? focused : trigger
      active = { trigger, request, panel, returnTo, scrollTop: viewport?.scrollTop }
      trigger.setAttribute('aria-expanded', 'true')
      row.append(panel)
      onChange?.(true)
      const reveal = () => panel.parentElement?.scrollIntoView({ block: 'nearest' })
      try {
        const info = file.mime && !openPage ? file : (await metadata([file.id], signal, textMatch))[0]
        if (signal.aborted || !panel.isConnected) return
        if (!info || info.id !== file.id) {
          if (onUnavailable) return onUnavailable()
          throw new Error(t('附件不存在或无权访问。'))
        }
        if (textMatch) {
          info.textMatch = textMatch
          stage.before(textMatch.note(openPage))
        }
        if (openPage) {
          controls.prepend(downloadLink(info, true),
            button([icon('file'), t('打开所属页面')], openPage, { class: 'inline-open-page' }))
          panel.append(e('small', {}, previewDetails(info)))
        } else if (archiveDownloadOnly(info)) {
          close()
          return downloadAttachment('/files/' + info.id)
        }
        if (info.preview === 'image') {
          controls.prepend(e('a', { href: appPath('/files/' + file.id), target: '_blank', rel: 'noopener noreferrer' },
            icon('resize'), t('显示原图')))
          stage.addEventListener('load', reveal, { capture: true, once: true, signal })
        } else if (info.preview) {
          controls.prepend(button([icon('resize'), t('放大预览')], () => {
            stage.querySelector('video, audio')?.pause()
            previewAttachment(info.id, info, onUnavailable, signal)
          }, { class: 'inline-enlarge' }))
        }
        await renderAttachment(info, stage, signal)
      } catch (error) {
        if (!signal.aborted && onUnavailable && (textMatch?.recheck || [401, 403, 404].includes(error.status))) return onUnavailable()
        if (!signal.aborted) previewError(stage, error)
      }
      if (!signal.aborted) reveal()
    }, { class: 'attachment-file-name', title: file.name, 'aria-expanded': 'false', ...attrs })
    return trigger
  }
  return { fileButton, close }
}

function previewAttachment(id, info, onUnavailable, owner) {
  const title = e('h2', {}, t('附件预览'))
  const details = e('small')
  const mark = e('span', { class: 'preview-file-icon', 'aria-hidden': 'true' }, icon('file'))
  const close = iconButton('close', t('关闭'), () => modal.close(), { autofocus: true })
  const actions = e('div', { class: 'preview-actions' }, close)
  const stage = loadingPreview()
  const modal = e('dialog', { class: 'attachment-preview-dialog', 'aria-label': t('附件预览') },
    e('header', {}, mark, e('div', { class: 'preview-title' }, title, details), actions), stage)
  const request = new AbortController()
  modal.addEventListener('close', () => { request.abort(); modal.remove() }, { once: true })
  document.body.append(modal)

  if (info?.textMatch) {
    owner.addEventListener('abort', () => {
      request.abort()
      if (modal.open) modal.close()
      else modal.remove()
    }, { once: true, signal: request.signal })
  }
  const detailsRequest = info && !info.textMatch ? Promise.resolve([info]) : metadata([id], request.signal, info?.textMatch)
  detailsRequest.then(async ([file]) => {
    if (!modal.isConnected || request.signal.aborted) return
    if (info?.textMatch) {
      if (!file) {
        modal.remove()
        onUnavailable?.()
        return
      }
      file.textMatch = info.textMatch
      stage.before(info.textMatch.note())
    }
    if (file && archiveDownloadOnly(file)) {
      modal.remove()
      downloadAttachment(`/files/${file.id}`)
      return
    }
    modal.showModal()
    if (!file) { previewError(stage, t('附件不存在或无权访问。')); return }
    const kind = previewKind(file)
    title.textContent = title.title = file.name
    details.textContent = previewDetails(file)
    mark.replaceChildren(icon(({ image: 'image', video: 'video', audio: 'audio', archive: 'folder' })[kind] || 'file'))
    actions.prepend(downloadLink(file))

    await renderAttachment(file, stage, request.signal, modal)
  }).catch(error => {
    if (request.signal.aborted || !modal.isConnected) return
    if (info?.textMatch?.recheck) {
      modal.remove()
      return onUnavailable?.()
    }
    if (!modal.open) modal.showModal()
    previewError(stage, error)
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
  const preview = attachmentListPreview()
  const list = e('div', { class: 'attachment-list', 'aria-live': 'polite' })
  const panel = host ? openDrawerPane(host, 'page-attachments', t('附件'), list) : dialog(t('附件'), list)
  panel.classList.add('attachment-panel')
  let request
  let previous
  function refresh() {
    if (!panel.isConnected) return
    const ids = documentAttachments(editor && !editor.isDestroyed ? editor.getHTML() : html)
    const fingerprint = ids.join('/')
    if (fingerprint === previous) return
    previous = fingerprint
    preview.close()
    request?.abort()
    const current = new AbortController()
    request = current
    if (!ids.length) { list.replaceChildren(e('p', {}, t('正文中暂无附件。'))); return }
    list.replaceChildren(e('p', {}, t('正在读取附件…')))
    metadata(ids, current.signal).then(files => {
      if (current.signal.aborted || !panel.isConnected) return
      if (!files.length) { list.replaceChildren(e('p', {}, t('暂无可访问的附件。'))); return }
      list.replaceChildren(e('ul', {}, files.map(file => e('li', {},
        e('div', {}, archiveDownloadOnly(file)
          ? e('a', { href: appPath(`/files/${file.id}?download=1`), download: file.name }, file.name)
          : preview.fileButton(file), e('small', {}, fileDetails(file))),
        downloadLink(file, true)))))
    }).catch(error => {
      if (!current.signal.aborted && panel.isConnected) {
        list.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => { previous = null; refresh() }))
      }
    })
  }
  function close() {
    if (host) closeDrawerPane(panel)
    else if (panel.open) panel.close()
  }
  refresh()
  editor?.on('destroy', close)
  editor?.on('update', refresh)
  panel.addEventListener('close', () => {
    preview.close()
    request?.abort()
    editor?.off('destroy', close)
    editor?.off('update', refresh)
  }, { once: true })
  return panel
}
