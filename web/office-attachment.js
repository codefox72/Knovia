import { t, locale } from './i18n.js'
import wordJS from '@js-preview/docx/lib/index.umd.js?url&no-inline'
import wordCSS from '@js-preview/docx/lib/index.css?url&no-inline'
import excelJS from '@js-preview/excel/lib/index.umd.js?url&no-inline'
import excelCSS from '@js-preview/excel/lib/index.css?url&no-inline'
import slidesJS from 'pptx-preview/dist/pptx-preview.umd.js?url&no-inline'
import { appPath, element as e } from './dom.js'

const assets = {
  docx: [wordJS, wordCSS],
  xls: [excelJS, excelCSS],
  xlsx: [excelJS, excelCSS],
  pptx: [slidesJS],
}

export async function officeAttachmentPreview(file, signal) {
  const response = await fetch(appPath(`/files/${file.id}?download=1`), { signal })
  if (!response.ok) {
    throw new Error([401, 403, 404].includes(response.status) ? t('附件不存在或无权访问。') : t('附件未能载入，可下载原文件查看。'))
  }
  const bytes = await response.arrayBuffer()
  const format = file.name.split('.').at(-1).toLowerCase()
  const [script, style] = assets[format].map(url => new URL(url, document.baseURI).href)
  const labels = {
    title: t('Office 附件预览'), loading: t('正在准备文档预览…'),
    compatibility: t('已使用兼容模式显示工作表，部分格式可能简化。'),
    partial: t('部分幻灯片元素未能显示，可下载原文件查看完整排版。'),
    failed: t('这份文档无法在线预览。可使用窗口上方的“下载原文件”查看。'),
  }
  const frame = e('iframe', { title: file.name, sandbox: 'allow-scripts', referrerpolicy: 'no-referrer' })
  // Only the trusted viewer is loaded here. Its sandbox has an opaque origin.
  frame.addEventListener('load', () => {
    if (!signal.aborted) frame.contentWindow.postMessage({ type: 'office-preview', format, script, style, bytes, locale, labels }, '*', [bytes])
  }, { once: true, signal })
  frame.src = appPath('/assets/office/viewer.html')
  return frame
}
