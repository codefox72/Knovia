import { t } from './i18n.js'
import { appPath, button, element } from './dom.js'
import { sourceBlockIDs } from './editor-block-ids.js'
import { applySourceEdit, markdownDocument, sourceProjection } from './markdown-paste.js'
import './source.css'

const matches = (current, previous) => current && !current.pending &&
  current.epoch === previous.epoch && current.revision === previous.revision &&
  current.document.eq(previous.document)

const lineBlock = node => node?.nodeName === 'DIV' || node?.nodeName === 'P'
const saveDelay = 800

function sourceText(container) {
  // Browsers insert block wrappers and placeholder breaks when editing plain text.
  let text = ''
  for (const child of container.childNodes) {
    const previous = child.previousSibling
    if (previous && previous.nodeName !== 'BR' && (lineBlock(child) || lineBlock(previous))) text += '\n'
    if (child.nodeType === Node.TEXT_NODE) text += child.data
    else if (child.nodeName === 'BR') {
      if (child.nextSibling) text += '\n'
    } else text += sourceText(child)
  }
  return text
}

export function mountSource({ path, controller, onToggle, onReload }) {
  let active = false
  let loading
  let saving
  let leaving
  let saveTimer
  let composing = false
  let retryable = false
  let baseline
  let original = ''
  let projection
  let message = ''
  const id = `source-${path.split('/').at(-1)}`
  const toggle = button(t('源码'), changeMode, {
    class: 'source-toggle', 'aria-label': t('源码模式'), 'aria-pressed': 'false', 'aria-controls': id,
  })
  const status = element('p', { class: 'source-status', role: 'status' })
  const source = element('div', {
    class: 'prose source-text', spellcheck: 'false', autocapitalize: 'off',
    role: 'textbox', 'aria-multiline': 'true', 'aria-label': t('Markdown 源码'),
    tabindex: '0', contenteditable: 'false', hidden: true,
    oninput: edited,
    oncompositionstart: () => {
      composing = true
      clearTimeout(saveTimer)
    },
    oncompositionend: () => {
      composing = false
      edited()
    },
  })
  const reload = button(t('重新加载'), () => {
    if (saving || !confirmDiscard()) return
    if (controller.sourceState() || !onReload) return load()
    close()
    return onReload()
  }, { hidden: true })
  const retry = button(t('重试'), apply, { hidden: true })
  const panel = element('section', { id, class: 'source-editor', hidden: true, 'aria-label': t('页面源码') },
    element('div', { class: 'source-actions' }, status, reload, retry), source)

  const hasChanges = () => active && Boolean(baseline) && sourceText(source) !== original
  function confirmDiscard() {
    if (!hasChanges()) return true
    refresh()
    const reason = message || source.getAttribute('aria-readonly') === 'true' ? status.textContent : ''
    return window.confirm([reason, t('尚未保存源码修改，确定放弃吗？')].filter(Boolean).join('\n\n'))
  }
  const canEdit = current => Boolean(current?.writable && projection && baseline && !current.localDraft && !loading)

  function refresh() {
    if (!active) return
    const current = controller.sourceState()
    const stale = baseline && !saving && !matches(current, baseline)
    const permission = Boolean(current?.writable)
    const readOnly = !canEdit(current) || Boolean(stale)
    source.hidden = !baseline
    source.toggleAttribute('data-saving', Boolean(saving))
    const editable = readOnly ? 'false' : 'plaintext-only'
    if (source.getAttribute('contenteditable') !== editable) source.setAttribute('contenteditable', editable)
    source.setAttribute('aria-readonly', String(readOnly))
    retry.hidden = !retryable || readOnly || Boolean(saving)
    reload.hidden = !stale && (Boolean(baseline) || !message)
    reload.disabled = Boolean(loading || saving)
    const hint = loading ? t('正在读取源码…') : saving ? t('正在保存源码…') : stale ? t('页面已更新，重新加载后可继续编辑源码。') : message || (
      !permission ? t('只读 Markdown 源码') :
        current.localDraft ? t('此浏览器有未保存的正文草稿。请先在正文编辑模式保存草稿。') :
          !projection ? t('此页面含有 Markdown 无法完整保留的内容，源码为只读。') :
            hasChanges() ? t('有待保存的修改') :
              projection.blocks ? t('可以编辑能完整转换的 Markdown 内容。复杂内容请在正文编辑模式修改。') : t('修改会自动保存'))
    if (status.textContent !== hint) status.textContent = hint
  }

  async function load() {
    clearTimeout(saveTimer)
    const request = new AbortController()
    loading = request
    message = ''
    retryable = false
    refresh()
    try {
      await controller.sync()
      if (request.signal.aborted) return
      const expected = controller.sourceState()
      if (!expected || expected.pending) throw new Error(t('请等正文保存后再读取源码。'))
      const response = await fetch(appPath(`${path}/export?format=markdown&source=1`), { signal: request.signal, cache: 'no-store' })
      if (!response.ok) throw new Error(t('无法读取页面源码。'))
      const text = await response.text()
      await controller.sync()
      if (request.signal.aborted) return
      const current = controller.sourceState()
      if (!matches(current, expected)) throw new Error(t('读取期间页面已更新，请重新加载源码。'))
      try {
        projection = sourceProjection(current.document, markdownDocument(text, current.document.type.schema))
      } catch (error) {
        projection = undefined
        message = t`源码为只读。${error.message}`
      }
      source.textContent = original = text.replace(/\r\n?/g, '\n')
      baseline = current
    } catch (error) {
      if (!request.signal.aborted) message = error.message
    } finally {
      if (loading === request) {
        loading = undefined
        refresh()
        if (baseline) source.focus({ preventScroll: true })
      }
    }
  }

  function edited() {
    message = ''
    retryable = false
    refresh()
    scheduleSave()
  }

  function scheduleSave() {
    clearTimeout(saveTimer)
    const current = controller.sourceState()
    if (!composing && !saving && hasChanges() && canEdit(current) && matches(current, baseline)) {
      saveTimer = setTimeout(apply, saveDelay)
    }
  }

  function apply() {
    clearTimeout(saveTimer)
    if (saving) return saving
    const current = controller.sourceState()
    if (composing || !hasChanges() || !canEdit(current) || !matches(current, baseline)) return
    const text = sourceText(source)
    let parsed, next
    retryable = false
    try {
      parsed = markdownDocument(text, current.document.type.schema)
      next = sourceBlockIDs(current.document, applySourceEdit(projection, parsed), current.blockSeed)
    } catch (error) {
      message = error.message
      refresh()
      return
    }
    if (next.eq(current.document)) {
      original = text
      message = t('页面内容没有变化。')
      refresh()
      return
    }

    const expected = baseline
    saving = controller.saveSource(next, expected, () => active && baseline === expected).then(() => {
      if (!active || baseline !== expected) return
      original = text
      const saved = controller.sourceState()
      if (saved?.document.eq(next)) {
        baseline = saved
        projection = sourceProjection(saved.document, parsed)
      }
      message = hasChanges() ? '' : t('源码已保存')
    }).catch(error => {
      if (!active || baseline !== expected || sourceText(source) !== text) return
      retryable = error instanceof TypeError || error.status >= 500
      message = retryable ? t('源码暂未保存，修改仍在此编辑器中。') : error.message
    }).finally(() => {
      saving = undefined
      refresh()
      if (!message) scheduleSave()
    })
    refresh()
    return saving
  }

  function prepareLeave() {
    if (!leaving) leaving = flushBeforeLeave().finally(() => { leaving = undefined })
    return leaving
  }

  async function flushBeforeLeave() {
    clearTimeout(saveTimer)
    if (saving) await saving
    clearTimeout(saveTimer)
    if (hasChanges() && (!message || retryable)) await apply()
    if (!confirmDiscard()) {
      if (!message) scheduleSave()
      return false
    }
    return true
  }

  function close() {
    clearTimeout(saveTimer)
    loading?.abort()
    loading = undefined
    active = false
    composing = false
    baseline = undefined
    projection = undefined
    source.textContent = original = ''
  }

  async function changeMode() {
    if (toggle.disabled) return
    if (active) {
      if (!(await prepareLeave()) || !active) return
      close()
    } else active = true
    toggle.setAttribute('aria-pressed', String(active))
    panel.hidden = !active
    onToggle(active)
    if (active) return load()
  }

  function beforeUnload(event) {
    if (!saving && !hasChanges()) return
    event.preventDefault()
    event.returnValue = true
  }
  window.addEventListener('beforeunload', beforeUnload)
  window.addEventListener('storage', refresh)
  const retryOnline = () => { if (retryable) void apply() }
  window.addEventListener('online', retryOnline)

  // Keep find/replace on the same autosave, parse and conflict path as typing.
  const buffer = {
    element: source,
    read: () => sourceText(source),
    writable() {
      const current = controller.sourceState()
      return active && baseline && !saving && !composing && canEdit(current) && matches(current, baseline)
    },
    locate(range, from, to) {
      const text = this.read()
      const walker = document.createTreeWalker(source, NodeFilter.SHOW_TEXT)
      let offset = 0
      for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        offset = text.indexOf(node.data, offset)
        if (offset < 0) return false
        if (from >= offset && to <= offset + node.length) {
          range.setStart(node, from - offset)
          range.setEnd(node, to - offset)
          return true
        }
        offset += node.length
      }
      return false
    },
    replace(next) {
      if (!this.writable()) return
      source.focus({ preventScroll: true })
      const range = document.createRange()
      range.selectNodeContents(source)
      const selection = window.getSelection()
      selection.removeAllRanges()
      selection.addRange(range)
      // Use the plain-text editing host's native undo stack when available.
      if (!document.execCommand('insertText', false, next) || this.read() !== next) {
        source.textContent = next
        edited()
      }
    },
  }

  function discard() {
    const wasActive = active
    close()
    panel.hidden = true
    toggle.setAttribute('aria-pressed', 'false')
    if (wasActive) onToggle(false, { teardown: true })
  }

  return { toggle, panel, buffer, refresh, hasChanges, prepareLeave, discard, destroy() {
    discard()
    toggle.disabled = true
    window.removeEventListener('beforeunload', beforeUnload)
    window.removeEventListener('storage', refresh)
    window.removeEventListener('online', retryOnline)
  } }
}
