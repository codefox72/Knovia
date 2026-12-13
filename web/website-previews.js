import { Plugin, PluginKey } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'
import { api, appPath, element } from './dom.js'
import { internalPageLink } from './page-link-routes.js'
import './website-previews.css'

let enabled = false
const cards = new Map()
const previewKey = new PluginKey('readerWebsitePreviews')
const queue = []
let running = 0

export function configureWebsitePreviews(value) {
  enabled = Boolean(value)
  if (!enabled) cards.clear()
}

function externalURL(raw) {
  try {
    const url = new URL(raw)
    if (!['http:', 'https:'].includes(url.protocol) || url.origin === location.origin || internalPageLink(raw) || url.username || url.password) return null
    return url.href
  } catch { return null }
}

function drain() {
  while (running < 3 && queue.length) {
    const job = queue.shift()
    running++
    job().finally(() => { running--; drain() })
  }
}

function previewData(url, holder) {
  const previous = cards.get(url)
  if (previous) {
    previous.waiting?.add(holder)
    return previous.result
  }
  const record = { waiting: new Set([holder]) }
  const needed = () => enabled && [...record.waiting].some(node => node.isConnected)
  record.result = new Promise(resolve => {
    queue.push(async () => {
      let data = null
      try {
        const path = '/api/link-preview?' + new URLSearchParams({ url })
        if (needed()) {
          try { data = await api(path) } catch (error) {
            if (error.status === 429) {
              await new Promise(done => setTimeout(done, 1000))
              if (needed()) data = await api(path)
            }
          }
        }
      } catch { /* The document link remains available. */ }
      record.waiting = null
      if (!data && cards.get(url) === record) cards.delete(url)
      resolve(data)
    })
  })
  if (cards.size >= 120) cards.delete(cards.keys().next().value)
  cards.set(url, record)
  drain()
  return record.result
}

function previewWidget(url) {
  const holder = element('span', { class: 'website-preview-holder', contenteditable: 'false' })
  requestAnimationFrame(async () => {
    if (!holder.isConnected || !enabled) return
    const data = await previewData(url, holder)
    if (!data || !holder.isConnected || !enabled) return
    const copy = element('span', { class: 'website-preview-text' },
      element('small', {}, data.site), element('strong', {}, data.title || data.site),
      data.description ? element('span', {}, data.description) : null)
    const card = element('a', { class: 'website-preview-card', href: url, rel: 'noopener noreferrer', target: '_blank' }, copy)
    if (data.image) {
      const image = element('img', { src: appPath('/api/link-preview/thumbnail?' + new URLSearchParams({ url: data.image })), alt: '', loading: 'lazy' })
      image.addEventListener('error', () => image.remove(), { once: true })
      card.append(image)
    }
    holder.append(card)
  })
  return holder
}

// The decoration belongs to the reader's view and never enters Yjs or stored HTML.
export function installWebsitePreviews(editor) {
  const installed = Boolean(previewKey.get(editor.state))
  if (!enabled || editor.isEditable) {
    if (installed) editor.unregisterPlugin(previewKey)
    return
  }
  if (installed) return
  function build(doc) {
    const decorations = []
    doc.descendants((node, pos) => {
      if (!node.isTextblock) return
      const urls = new Set()
      node.forEach(child => {
        for (const mark of child.marks) {
          if (mark.type.name !== 'link') continue
          const url = externalURL(mark.attrs.href)
          if (url) urls.add(url)
        }
      })
      for (const url of urls) {
        decorations.push(Decoration.widget(pos + node.nodeSize - 1, () => previewWidget(url),
          { key: url, side: 1, stopEvent: () => true }))
      }
      return false
    })
    return DecorationSet.create(doc, decorations)
  }
  editor.registerPlugin(new Plugin({
    key: previewKey,
    state: { init: (_, state) => build(state.doc), apply: (tr, previous) => tr.docChanged ? build(tr.doc) : previous },
    props: { decorations: state => previewKey.getState(state) },
  }))
}

export function renderWebsitePreviews(root) {
  if (!enabled) return
  const groups = new Map()
  for (const link of root.querySelectorAll('a[href]')) {
    const url = externalURL(link.getAttribute('href'))
    if (!url) continue
    const block = link.closest('p,li,td,blockquote,h1,h2,h3,h4,h5,h6') || link
    if (!groups.has(block)) groups.set(block, new Set())
    groups.get(block).add(url)
  }
  for (const [block, urls] of groups) {
    const widgets = [...urls].map(previewWidget)
    if (block.tagName === 'A') block.after(...widgets)
    else block.append(...widgets)
  }
}
