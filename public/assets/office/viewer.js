function loadAsset(url, stylesheet) {
  return new Promise((resolve, reject) => {
    const asset = document.createElement(stylesheet ? 'link' : 'script')
    // The embedded server serves these static libraries without credentials.
    // CORS lets the sandbox receive asynchronous rendering errors.
    if (url.startsWith(new URL('vendor/', location.href).href)) asset.crossOrigin = 'anonymous'
    asset.onload = resolve
    asset.onerror = reject
    if (stylesheet) {
      asset.rel = 'stylesheet'
      asset.href = url
    } else {
      asset.src = url
    }
    document.head.append(asset)
  })
}

function showNotice(text) {
  const notice = document.querySelector('#notice')
  notice.textContent = text
  notice.hidden = false
}

async function showDocument(event) {
  const message = event.data
  if (event.source !== parent || event.origin !== location.origin || message?.type !== 'office-preview') return
  window.removeEventListener('message', showDocument)
  const view = document.querySelector('#document')
  const status = document.querySelector('#status')
  document.documentElement.lang = message.locale
  document.title = message.labels.title
  status.textContent = message.labels.loading
  try {
    await Promise.all([loadAsset(message.script, false), message.style && loadAsset(message.style, true)])
    switch (message.format) {
      case 'docx':
        await jsPreviewDocx.init(view, { useBase64URL: true, renderAltChunks: false }).preview(message.bytes)
        break
      case 'xls':
      case 'xlsx': {
        const sheet = jsPreviewExcel.init(view, { xls: message.format === 'xls' })
        try {
          await sheet.preview(message.bytes)
        } catch (error) {
          if (message.format === 'xls') throw error
          // The legacy reader can also normalize workbooks that ExcelJS rejects.
          sheet.setOptions({ xls: true })
          await sheet.preview(message.bytes)
          showNotice(message.labels.compatibility)
        }
        break
      }
      case 'pptx': {
        // Some slide elements finish rendering after the library resolves preview().
        window.addEventListener('unhandledrejection', event => {
          event.preventDefault()
          showNotice(message.labels.partial)
        })
        const deck = document.createElement('div')
        view.append(deck)
        const width = 1280
        const fit = () => { deck.style.zoom = Math.min(1, view.clientWidth / width) }
        fit()
        new ResizeObserver(fit).observe(view)
        const slides = pptxPreview.init(deck, { width, mode: 'list' })
        await slides.preview(message.bytes)
        if (!slides.slideCount) throw new Error('Empty presentation')
        break
      }
      default:
        throw new Error('Unsupported format')
    }
    status.hidden = true
  } catch {
    view.replaceChildren()
    document.querySelector('#notice').hidden = true
    status.textContent = message.labels.failed
  }
}
window.addEventListener('message', showDocument)
