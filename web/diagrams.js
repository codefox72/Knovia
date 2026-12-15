import { t, locale } from './i18n.js'
import { api, appPath, button, contentURL, dialog, element, notice } from './dom.js'
import './diagrams.css'

async function upload(endpoint, blob, filename) {
  const body = new FormData()
  body.append('file', blob, filename)
  return (await api(endpoint, { method: 'POST', body })).url
}

export function drawingSource(value) {
  try {
    const data = JSON.parse(value)
    const valid = source => typeof source === 'string' && /^\/files\/[0-9a-f]{64}$/.test(source)
    return { file: valid(data.file) ? data.file : '', preview: valid(data.preview) ? data.preview : '' }
  } catch { return {} }
}

function drawingDialog(title, canvas, action) {
  const modal = dialog(title, canvas)
  modal.classList.add('drawing-dialog')
  if (action) modal.querySelector('header > button').before(action)
  return modal
}

export async function drawio(endpoint, value, save) {
  const initial = drawingSource(value)
  const xml = initial.file ? await (await fetch(contentURL(initial.file))).text() : '<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/></root></mxGraphModel>'
  const origin = window.location.origin
  const frame = element('iframe', { title: t('Draw.io 编辑器'), class: 'drawing-frame', referrerpolicy: 'no-referrer' })
  const modal = drawingDialog('Draw.io', frame)
  let pending = false
  let pendingXML = ''
  const send = data => frame.contentWindow.postMessage(JSON.stringify(data), origin)
  async function message(event) {
    if (event.origin !== origin || event.source !== frame.contentWindow) return
    let data
    try { data = JSON.parse(event.data) } catch { return }
    if (data.event === 'init') send({ action: 'load', xml, title: t('Knovia 图表'), autosave: 0 })
    if (data.event === 'exit' && !pending) modal.close()
    if (data.event === 'save' && !pending) {
      pending = true
      pendingXML = data.xml
      send({ action: 'export', format: 'png', xml: pendingXML, spin: t('正在保存') })
    }
    if (data.event === 'export' && pending) {
      try {
        if (!data.data?.startsWith('data:image/png;base64,')) throw new Error(t('图表预览格式无效'))
        const image = await (await fetch(data.data)).blob()
        const file = await upload(endpoint, new Blob([pendingXML], { type: 'application/xml' }), 'diagram.drawio')
        const preview = await upload(endpoint, image, 'diagram.png')
        save(JSON.stringify({ file, preview }))
        modal.close()
      } catch (error) {
        pending = false
        send({ action: 'spinner', show: false })
        notice(error.message)
      }
    }
  }
  window.addEventListener('message', message)
  modal.addEventListener('close', () => window.removeEventListener('message', message), { once: true })
  const lang = { 'zh-CN': 'zh', 'zh-TW': 'zh-tw', en: 'en' }[locale]
  frame.src = appPath('/assets/drawio/?embed=1&proto=json&spin=1&libraries=1&lang=' + lang)
}

export async function excalidraw(endpoint, value, save) {
  globalThis.EXCALIDRAW_ASSET_PATH = appPath('/assets/excalidraw/')
  const [{ default: React }, { createRoot }, { Excalidraw, exportToBlob }] = await Promise.all([
    import('react'), import('react-dom/client'), import('@excalidraw/excalidraw'), import('@excalidraw/excalidraw/index.css'),
  ])
  const { file } = drawingSource(value)
  const original = file ? await (await fetch(contentURL(file))).json() : undefined
  const host = element('div', { class: 'drawing-frame' })
  let drawing
  const commit = button(t('保存图表'), async () => {
    if (!drawing) return
    commit.disabled = true
    try {
      const elements = drawing.getSceneElements()
      if (!elements.length) throw new Error(t('请先绘制图表'))
      const { viewBackgroundColor, theme } = drawing.getAppState()
      const appState = { viewBackgroundColor, theme }
      const files = drawing.getFiles()
      const image = await exportToBlob({ elements, appState, files, mimeType: 'image/png' })
      const file = await upload(endpoint, new Blob([JSON.stringify({ elements, appState, files })], { type: 'application/json' }), 'diagram.excalidraw')
      const preview = await upload(endpoint, image, 'diagram.png')
      save(JSON.stringify({ file, preview }))
      modal.close()
    } finally { commit.disabled = false }
  }, { class: 'primary' })
  const modal = drawingDialog('Excalidraw', host, commit)
  const root = createRoot(host)
  modal.addEventListener('close', () => root.unmount(), { once: true })
  root.render(React.createElement(Excalidraw, { initialData: original, excalidrawAPI: api => { drawing = api }, langCode: locale === 'en' ? 'en-US' : locale }))
}
