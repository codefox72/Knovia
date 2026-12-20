import { t } from './i18n.js'
import { api, button, contentURL, element, notice } from './dom.js'
import { drawingSource } from './diagrams.js'

// Keep the source available for find, copy and failed rendering. The DOM owns
// the work, so closing a page or removing a block releases pending previews.
const pending = new WeakMap()
const observer = typeof IntersectionObserver === 'undefined' ? null : new IntersectionObserver(entries => {
  for (const entry of entries) {
    if (entry.isIntersecting) void startPreview(entry.target)
  }
}, { rootMargin: '600px' })

function startPreview(box) {
  const job = pending.get(box)
  if (!job) return
  observer?.unobserve(box)
  job.promise ??= job.render().catch(() => {
    // The original text stays readable if the renderer isn't available.
    if (box.dataset.kind === 'mermaid') box.title = t('Mermaid 语法无效')
  }).finally(() => pending.delete(box))
  return job.promise
}

function deferPreview(box, render) {
  pending.set(box, { render })
  if (observer) observer.observe(box)
  else void startPreview(box)
}

export function stopPreview(box) {
  observer?.unobserve(box)
  pending.delete(box)
}

async function preparePrint() {
  const jobs = Array.from(document.querySelectorAll('.block-math, .block-mermaid'), startPreview)
  await Promise.all(jobs)
}

export async function printDocument() {
  const article = document.querySelector('.public-document, .document')
  if (!article) return
  await preparePrint()
  await document.fonts.ready
  if (article.isConnected) window.print()
}

window.addEventListener('keydown', event => {
  if (event.defaultPrevented || event.altKey || event.shiftKey || !(event.ctrlKey || event.metaKey) ||
      event.key.toLowerCase() !== 'p' || !document.querySelector('.public-document, .document') ||
      document.querySelector('dialog[open], .workspace[inert]')) return
  event.preventDefault()
  void printDocument()
})
window.addEventListener('beforeprint', preparePrint)

export function blockView(kind, source, pageID) {
  const box = element('div', { class: `document-block block-${kind}`, 'data-kind': kind, 'data-source': source })
  if (kind === 'drawio' || kind === 'excalidraw') {
    const { preview } = drawingSource(source)
    box.append(preview ? element('img', { src: contentURL(preview), alt: kind, loading: 'lazy' }) : element('p', {}, kind))
    return box
  }
  if (kind === 'sync-source') {
    try {
      const value = JSON.parse(source)
      box.append(element('p', {}, value.text))
      if (pageID) box.append(button(t('复制同步引用'), async () => {
        await navigator.clipboard.writeText(`${pageID}/${value.id}`)
        notice(t('同步引用已复制'))
      }))
    } catch { box.append(t('同步块格式无效')) }
    return box
  }
  if (kind === 'sync') {
    const target = element('p', {}, t('正在读取同步块…'))
    box.append(target)
    if (/^\d+\/[0-9a-f-]{36}$/i.test(source)) {
      const refresh = () => api(`/api/blocks/${source}`).then(result => {
        target.textContent = result.text
        target.title = result.title
      }).catch(() => { target.textContent = t('源内容不可访问') })
      refresh()
      const poll = () => {
        if (box.isConnected) refresh().finally(() => setTimeout(poll, 3000))
      }
      setTimeout(poll, 3000)
      box.append(button(t('刷新'), refresh))
    } else target.textContent = t('同步引用格式无效')
    return box
  }
  if (kind === 'embed') {
    let url
    try { url = new URL(source) } catch { /* invalid source */ }
    if (url?.protocol === 'https:' && ['www.figma.com', 'www.loom.com', 'airtable.com', 'docs.google.com', 'www.youtube-nocookie.com', 'embed.diagrams.net', 'excalidraw.com'].includes(url.hostname)) {
      box.append(element('iframe', { src: url.href, title: t('嵌入内容'), loading: 'lazy', sandbox: 'allow-scripts allow-same-origin allow-popups', referrerpolicy: 'no-referrer' }))
      return box
    }
  }
  if (kind === 'mermaid') {
    const target = element('pre', {}, source)
    box.append(target)
    deferPreview(box, async () => {
      const { default: mermaid } = await import('mermaid')
      if (!box.isConnected) return
      mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', suppressErrorRendering: true })
      const { svg } = await mermaid.render(`mermaid-${crypto.randomUUID()}`, source)
      const image = element('img', { alt: t('Mermaid 图表'), src: `data:image/svg+xml,${encodeURIComponent(svg)}` })
      await image.decode()
      if (box.isConnected) target.replaceWith(image)
    })
    return box
  }
  if (kind === 'math') {
    const target = element('span', {}, source)
    box.append(target)
    deferPreview(box, async () => {
      const { default: katex } = await import('./math.js')
      if (box.isConnected) katex.render(source, target, { throwOnError: false, displayMode: true, trust: false })
    })
    return box
  }
  if (kind === 'fold') {
    const [label, ...lines] = source.split('\n')
    box.append(element('details', {}, element('summary', {}, label), element('p', {}, lines.join('\n'))))
    return box
  }
  box.append(element('p', {}, source))
  return box
}

export function renderBlocks(root) {
  if (root.querySelector('pre > code')) {
    import('./code-highlight.js').then(({ highlightCode }) => highlightCode(root)).catch(() => {})
  }
  for (const node of root.querySelectorAll('div[data-kind][data-source]')) node.replaceWith(blockView(node.dataset.kind, node.dataset.source))
}
