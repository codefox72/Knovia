import { t } from './i18n.js'
import DOMPurify from 'dompurify'
import { marked } from 'marked'
import { contentURL, element as e, fetchAttachment } from './dom.js'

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

function decodeText(bytes, partial, encoding = 'utf-8') {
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

// Keep line numbers relative to the original file, including blank lines.
// Render Markdown source for matches because rendered blocks lose lines.
function locatedSource(text, match, limit) {
  let start = 0
  for (let n = 1; n < match.line; n++) {
    start = text.indexOf('\n', start) + 1
    if (!start) return null
  }
  const newline = text.indexOf('\n', start)
  const end = newline < 0 ? text.length : newline
  const line = text.slice(start, end)
  const hit = match.pattern?.exec(line)
  const offset = hit ? hit.index : match.quote ? line.indexOf(match.quote) : 0
  const center = start + Math.max(0, offset)
  const from = Math.max(0, Math.min(center - limit / 2, text.length - limit))
  const to = from + limit
  // A minified JSON document may be a single screen-spanning line.
  // Anchor the preview to the actual word when the line wraps many times.
  const left = line.length > 160 ? center : start
  const right = line.length > 160 ? Math.min(end, left + (hit?.[0].length || match.quote?.length || 64)) : end
  const target = e('mark', { class: 'preview-line-match', 'data-line': match.line }, text.slice(left, right))
  return e('pre', { class: 'preview-plain-text' },
    from ? '…\n' : '', text.slice(from, left), target, text.slice(right, to), to < text.length ? '\n…' : '')
}

export async function textAttachmentPreview(file, signal) {
  const limit = previewKiB * 1024
  // An authorized line match may be beyond the regular 256 KiB preview.
  const match = file.textMatch?.line > 0 && file.size <= 20 * 1024 * 1024 ? file.textMatch : null
  const partial = !match && file.size > limit
  const response = await fetchAttachment(`/files/${file.id}?preview=1${file.textMatch ? '&currentText=1' : ''}`, {
    signal, headers: partial ? { Range: `bytes=0-${limit - 1}` } : {},
  })
  const bytes = new Uint8Array(await response.arrayBuffer()).subarray(0, match ? file.size : limit)
  const text = decodeText(bytes, partial, file.encoding).replace(/\r\n?/g, '\n')
  if (!text) return e('p', { class: 'preview-status' }, t('文件内容为空。'))
  const located = match && locatedSource(text, match, limit)
  const content = located || (file.preview === 'markdown' ? renderMarkdown(text.slice(0, limit)) :
    e('pre', { class: 'preview-plain-text' }, text.slice(0, limit)))
  return e('div', { class: 'preview-text-scroll', tabindex: 0, 'aria-label': t('附件正文'), role: 'region' },
    partial ? e('p', { class: 'preview-text-limit' }, t`仅预览前 ${previewKiB} KiB，下载原文件可查看全文。`) : null, content)
}
