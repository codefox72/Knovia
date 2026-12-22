import { t, locale } from './i18n.js'
import { api, button, element as e, htmlView, pageTitle } from './dom.js'

export const stalePreview = error => [401, 403, 404, 409].includes(error.status)

// The preview request contains the proposed scope only. Never send password
// fields, create a temporary link, or attach the public page's resource loaders.
export function visitorPreview(page, onReady, cleanup) {
  const totals = e('span', { 'aria-live': 'polite' })
  const contents = e('div', { hidden: true })
  const toggle = button(t('访客预览'), () => {
    if (contents.hidden) return load(false)
    hide()
  }, { 'aria-expanded': 'false', disabled: true })
  const node = e('section', { class: 'share-preview' },
    e('div', { class: 'share-section-heading' }, totals, toggle), contents)
  let scope, key, timer, request
  function hide() {
    contents.hidden = true
    contents.replaceChildren()
    toggle.textContent = t('访客预览')
    toggle.setAttribute('aria-expanded', 'false')
  }
  function cancel() {
    clearTimeout(timer)
    request?.abort()
  }
  function invalidate() {
    cancel()
    hide()
    node.remove()
    onReady(false)
  }
  cleanup.push(cancel)

  function show({ chapters, page }) {
    const body = htmlView(page.html, { scopedURLs: true })
    const nav = chapters.length > 1 ? e('nav', { 'aria-label': t('公开章节') },
      chapters.map(chapter => button(pageTitle(chapter.title), () => load(false, chapter.id), {
        'aria-current': chapter.id === page.id ? 'page' : null,
      }))) : null
    contents.hidden = false
    contents.replaceChildren(e('p', { class: 'share-help' }, t('预览中链接不可点击，图片仅显示占位符。')), nav,
      e('article', {}, e('h3', {}, pageTitle(page.title)), body))
    toggle.textContent = t('收起预览')
    toggle.setAttribute('aria-expanded', 'true')
    node.scrollIntoView({ block: 'nearest' })
  }

  async function load(summaryOnly, chapterId) {
    if (!node.isConnected) return
    cancel()
    request = new AbortController()
    const { signal } = request
    toggle.disabled = true
    hide()
    totals.textContent = t('正在读取访客预览…')
    onReady(false)
    try {
      const result = await api(`/api/pages/${page.id}/share/preview`, {
        method: 'POST', body: { ...scope, summaryOnly, chapterId }, signal,
      })
      if (signal.aborted || !node.isConnected) return
      const { chapterCount, fileCount } = result
      totals.textContent = t`公开章节 ${chapterCount.toLocaleString(locale)} · 附件 ${fileCount.toLocaleString(locale)}`
      if (!summaryOnly) show(result)
      toggle.disabled = false
      onReady(true)
    } catch (error) {
      if (signal.aborted || !node.isConnected) return
      totals.replaceChildren(e('span', { role: 'alert' }, error.message), button(t('重试'), () => load(true)))
    }
  }

  function update(options) {
    const next = JSON.stringify(options)
    if (next === key) return
    const first = !key
    scope = options
    key = next
    cancel()
    hide()
    toggle.disabled = true
    totals.textContent = t('正在读取访客预览…')
    onReady(false)
    if (first) void load(true)
    else timer = setTimeout(() => load(true), 180)
  }
  return { node, update, cancel, invalidate }
}
