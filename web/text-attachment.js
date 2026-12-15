import { t } from './i18n.js'
import DOMPurify from 'dompurify'
import { marked } from 'marked'
import { appPath, contentURL, element as e } from './dom.js'

const previewKiB = 256
const markdownRenderer = new marked.Renderer()
markdownRenderer.html = ({ text }) => e('span', {}, text).innerHTML
markdownRenderer.image = ({ href, text }) => {
  if (/^\/files\/[a-f0-9]{64}$/.test(href)) return e('img', { src: contentURL(href), alt: text }).outerHTML
  return e('a', { href }, text || t('查看图片')).outerHTML
}

function renderMarkdown(text) {
  const html = marked.parse(text, { renderer: markdownRenderer })
  const fragment = DOMPurify.sanitize(html, {
    RETURN_DOM_FRAGMENT: true,
    ALLOWED_TAGS: ['p', 'br', 'hr', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'strong', 'em', 'del', 'a', 'img',
      'ul', 'ol', 'li', 'input', 'blockquote', 'pre', 'code', 'table', 'thead', 'tbody', 'tr', 'th', 'td'],
    ALLOWED_ATTR: ['href', 'src', 'alt', 'title', 'start', 'align', 'type', 'checked', 'disabled'],
  })
  for (const link of fragment.querySelectorAll('a[href]')) {
    link.setAttribute('href', contentURL(link.getAttribute('href')))
    link.target = '_blank'
    link.rel = 'noopener noreferrer'
  }
  return e('article', { class: 'prose readonly' }, fragment)
}

function decodeText(bytes, partial) {
  let encoding = 'utf-8'
  if (bytes[0] === 0xff && bytes[1] === 0xfe) encoding = 'utf-16le'
  if (bytes[0] === 0xfe && bytes[1] === 0xff) encoding = 'utf-16be'
  // Streaming a partial range leaves an incomplete final character out of the preview.
  const decode = label => new TextDecoder(label, { fatal: true }).decode(bytes, { stream: partial })
  try {
    return decode(encoding)
  } catch {
    if (encoding === 'utf-8') {
      try { return decode('gb18030') } catch { /* Unsupported or malformed text. */ }
    }
    throw new Error(t('无法识别文本编码，可下载原文件查看。'))
  }
}

export async function textAttachmentPreview(file, signal) {
  const limit = previewKiB * 1024
  const partial = file.size > limit
  const response = await fetch(appPath(`/files/${file.id}?preview=1`), {
    signal, headers: partial ? { Range: `bytes=0-${limit - 1}` } : {},
  })
  if (!response.ok) throw new Error([401, 403, 404].includes(response.status)
    ? t('附件不存在或无权访问。') : t('附件未能载入，可下载原文件查看。'))
  const bytes = new Uint8Array(await response.arrayBuffer()).subarray(0, limit)
  const text = decodeText(bytes, partial)
  if (!text) return e('p', { class: 'preview-status' }, t('文件内容为空。'))
  const content = file.preview === 'markdown' ? renderMarkdown(text) : e('pre', { class: 'preview-plain-text' }, text)
  return e('div', { class: 'preview-text-scroll', tabindex: 0, 'aria-label': t('附件正文'), role: 'region' },
    partial ? e('p', { class: 'preview-text-limit' }, t`仅预览前 ${previewKiB} KiB，下载原文件可查看全文。`) : null, content)
}
