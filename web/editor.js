import { t } from './i18n.js'
import { Editor, Extension, Node, getSchema } from '@tiptap/core'
import StarterKit from '@tiptap/starter-kit'
import Collaboration from '@tiptap/extension-collaboration'
import { TableKit } from '@tiptap/extension-table'
import Image from '@tiptap/extension-image'
import Link, { isAllowedUri } from '@tiptap/extension-link'
import TaskList from '@tiptap/extension-task-list'
import TaskItem from '@tiptap/extension-task-item'
import { DOMParser as PMParser, DOMSerializer } from '@tiptap/pm/model'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'
import { absolutePositionToRelativePosition, initProseMirrorDoc, prosemirrorToYXmlFragment, relativePositionToAbsolutePosition, ySyncPluginKey } from '@tiptap/y-tiptap'
import * as Y from 'yjs'
import { BlockAttributes, BlockIdentities, editBlockIDs, editorBlocks } from './editor-block-ids.js'
import { icon } from './icons.js'
import { internalPageLink } from './page-link-routes.js'
import { PageReference, configurePageLinks, insertPageLink, pageLinkBookmark, pageLinkShortcut, pageLinkView } from './page-links.js'
import { markdownSlice } from './markdown-paste.js'
import { sourceExtensions } from './source-extensions.js'
import { installWebsitePreviews } from './website-previews.js'
import { attachmentDownloadURL, handleAttachmentClick } from './attachments.js'
import { AttachmentDrop, queueAttachments } from './attachment-uploads.js'
import { blockView, stopPreview } from './blocks.js'
import { codeLanguages, highlightedCode } from './code-highlight.js'
import { drawio, drawingSource, excalidraw } from './diagrams.js'
import { api, appPath, draftStoragePath, workspaceScope, pageSaveGzip, button, contentURL, dialog, documentPath, element, field, form, decorateMenu, iconButton, input, menuGroup, notice, openFloatingPanel, popoverMenu, personName } from './dom.js'
import { select } from './select.js'
import { taskSettingsButton, sourceTaskLoss } from './page-tasks.js'
import { compressPageSave, savedPage } from './page-save.js'

const LocalImage = Image.extend({
  addNodeView() {
    return ({ node }) => {
      const { src, alt, title, width, height } = node.attrs
      const image = element('img', { loading: 'lazy', decoding: 'async', src: contentURL(src), alt, title, width, height })
      const source = attachmentDownloadURL(src)
      if (!source) return { dom: image }
      return { dom: element('div', { class: 'document-image', contenteditable: 'false' }, image,
        element('a', { class: 'image-download', href: source, download: true, 'aria-label': t`下载图片 ${alt || ''}`.trim() }, t('下载'))) }
    }
  },
})

const LocalLink = Link.extend({
  addMarkView() {
    return ({ editor, HTMLAttributes }) => {
      const attrs = { ...this.options.HTMLAttributes, ...HTMLAttributes }
      const href = contentURL(attrs.href)
      const target = internalPageLink(href)
      if (target) return pageLinkView(editor, target.id, target.href, false)
      const dom = element('a', {
        ...attrs, href: isAllowedUri(href, this.options.protocols) ? href : null,
        rel: 'noopener noreferrer',
      })
      const download = attachmentDownloadURL(href)
      if (!download) return { dom, contentDOM: dom }
      const control = element('a', {
        class: 'attachment-download', href: download, download: true, contenteditable: 'false',
        'aria-label': t('下载附件'),
      }, t('下载'))
      return {
        dom: element('span', { class: 'attachment-reference' }, dom, control),
        contentDOM: dom,
      }
    }
  },
})

const baseExtensions = [
  StarterKit.configure({ undoRedo: false, link: false, codeBlock: false }),
  highlightedCode,
  LocalLink.configure({ openOnClick: false }),
  TableKit.configure({ table: { resizable: true } }),
  LocalImage, TaskList, TaskItem.configure({ nested: true }), ...sourceExtensions,
]

const Block = Node.create({
  name: 'wikiBlock', // Existing collaboration snapshots store this node type.
  group: 'block',
  atom: true,
  draggable: true,
  addAttributes() {
    return {
      kind: { default: 'note', parseHTML: el => el.dataset.kind, rendered: false },
      source: { default: '', parseHTML: el => el.dataset.source, rendered: false },
    }
  },
  parseHTML() { return [{ tag: 'div[data-kind][data-source]' }] },
  renderHTML({ node }) {
    const { kind, source } = node.attrs
    const attrs = { 'data-kind': kind, 'data-source': source, class: 'document-block' }
    if (kind === 'drawio' || kind === 'excalidraw') {
      const { preview } = drawingSource(source)
      return preview ? ['div', attrs, ['img', { src: preview, alt: kind }]] : ['div', attrs, kind]
    }
    if (kind === 'sync-source') {
      try { return ['div', attrs, JSON.parse(source).text] } catch { return ['div', attrs, t('同步块')] }
    }
    return ['div', attrs, source]
  },
  addNodeView() {
    // Initial node views render before the editor host has a page ancestor.
    const { pageID } = this.options
    return ({ node, editor, getPos }) => {
      const dom = blockView(node.attrs.kind, node.attrs.source, pageID)
      if (editor.isEditable) dom.append(button(t('编辑块'), () => {
        if (node.attrs.kind === 'drawio' || node.attrs.kind === 'excalidraw') {
          return openDrawing(editor, pageID, node.attrs.kind, node.attrs.source, getPos)
        }
        return editBlock(editor, getPos(), node.attrs)
      }))
      return { dom, ignoreMutation: () => true, destroy: () => stopPreview(dom) }
    }
  },
})

const Footnote = Node.create({
  name: 'footnote',
  group: 'inline',
  inline: true,
  atom: true,
  addAttributes() {
    return { text: { default: '', parseHTML: el => el.getAttribute('title'), rendered: false } }
  },
  parseHTML() { return [{ tag: 'sup[data-footnote]' }] },
  renderHTML({ node }) { return ['sup', { 'data-footnote': 'true', title: node.attrs.text, class: 'footnote' }, '⁕'] },
  addNodeView() {
    return ({ node }) => ({
      dom: button('⁕', () => dialog(t('脚注'), element('p', {}, node.attrs.text)), { class: 'footnote', title: node.attrs.text }),
    })
  },
})
const Mention = Node.create({
  name: 'mention',
  group: 'inline',
  inline: true,
  atom: true,
  addAttributes() {
    return {
      id: { parseHTML: element => Number(element.dataset.mention), rendered: false },
      label: { parseHTML: element => element.textContent.slice(1), rendered: false },
    }
  },
  parseHTML() { return [{ tag: 'span[data-mention]' }] },
  renderHTML({ node }) { return ['span', { 'data-mention': node.attrs.id, class: 'mention' }, `@${node.attrs.label}`] },
  renderText({ node }) { return `@${node.attrs.label}` },
})

function schemaExtensions(pageID) {
  return [...baseExtensions, BlockAttributes, Block.configure({ pageID }), Footnote, Mention, PageReference]
}
const schema = getSchema(schemaExtensions())
const localOrigin = Symbol('draft')
const remoteOrigin = Symbol('remote')
const cursorKey = new PluginKey('remoteCursors')
const commentKey = new PluginKey('commentRanges')
const blockKey = new PluginKey('blockTarget')
const CursorOverlay = Extension.create({
  name: 'remoteCursors',
  addProseMirrorPlugins() {
    return [cursorKey, commentKey, blockKey].map(key => new Plugin({
      key,
      state: {
        init: () => DecorationSet.empty,
        apply(transaction, previous) {
          return transaction.getMeta(key) ?? previous.map(transaction.mapping, transaction.doc)
        },
      },
      props: { decorations: state => key.getState(state) },
    }))
  },
})


function decode(string) {
  if (Uint8Array.fromBase64) return Uint8Array.fromBase64(string)
  return Uint8Array.from(atob(string), char => char.charCodeAt(0))
}

function encode(bytes) {
  if (bytes.toBase64) return bytes.toBase64()
  let result = ''
  for (let offset = 0; offset < bytes.length; offset += 0x8000) {
    result += String.fromCharCode(...bytes.subarray(offset, offset + 0x8000))
  }
  return btoa(result)
}

function initialDocument(page) {
  const doc = new Y.Doc()
  if (page.state) {
    Y.applyUpdate(doc, decode(page.state), remoteOrigin)
  } else {
    const wrapper = document.createElement('template')
    wrapper.innerHTML = page.html || '<p></p>'
    const seed = new Y.Doc()
    seed.clientID = 1
    prosemirrorToYXmlFragment(PMParser.fromSchema(schema).parse(wrapper.content), seed.getXmlFragment('content'))
    Y.applyUpdate(doc, Y.encodeStateAsUpdate(seed), remoteOrigin)
    seed.destroy()
  }
  return doc
}

// Invited draft contributors can edit text, but cannot remove an assigned
// row or change its checkbox. Read the checked state from the saved HTML.
function draftTaskChecks(page) {
  if (!page.protectedTaskBlocks?.length) return
  const checks = new Map(page.protectedTaskBlocks.map(block => [block, undefined]))
  const template = document.createElement('template')
  template.innerHTML = page.html
  for (const p of template.content.querySelectorAll('p[data-knovia-block]')) {
    const block = p.dataset.knoviaBlock
    if (checks.has(block)) checks.set(block, p.closest('li')?.dataset.checked === 'true')
  }
  return checks
}

function keepsDraftTasks(doc, checks) {
  if (!checks) return true
  const remaining = new Map(checks)
  doc.descendants(node => {
    if (node.type.name === 'taskItem') {
      const block = node.firstChild?.attrs.blockID
      if (remaining.get(block) === node.attrs.checked) remaining.delete(block)
    }
    return !node.isTextblock
  })
  return !remaining.size
}

function archiveLocalDraft(key, value) {
  // Copy before releasing the active slot. A quota failure leaves it intact.
  const suffix = crypto.getRandomValues(new Uint32Array(3)).join('-')
  localStorage.setItem(key + ':replaced:' + suffix, value)
  if (localStorage.getItem(key) === value) localStorage.removeItem(key)
}

function documentHTML(model) {
  const inert = document.implementation.createHTMLDocument()
  const container = inert.createElement('div')
  DOMSerializer.fromSchema(model.type.schema).serializeFragment(model.content, { document: inert }, container)
  return container.innerHTML
}

const editorAttachmentEndpoints = new WeakMap()

function attachmentEndpoint(editor, pageID) {
  return editorAttachmentEndpoints.get(editor) ?? `/api/pages/${pageID}/files`
}

// A hidden copy sizes the grid for soft wrapping, including when the sidebar
// changes width. Keep a single logical title when pasting multiline text.
export function titleField(value, label, readOnly = false) {
  const title = element('textarea', { name: 'title', class: 'page-title', rows: 1, placeholder: t('未命名页面'), 'aria-label': label, readonly: readOnly }, value)
  const field = element('div', { class: 'title-field', 'data-value': value || title.placeholder }, title)
  title.addEventListener('keydown', event => {
    if (event.key === 'Enter' && !event.isComposing) event.preventDefault()
  })
  title.addEventListener('input', () => {
    if (title.value.includes('\n')) {
      const caret = title.selectionStart
      title.value = title.value.replaceAll('\n', ' ')
      title.setSelectionRange(caret, caret)
    }
    field.dataset.value = title.value || title.placeholder
  })
  return { field, title }
}

function setTitleValue(title, value) {
  if (title.value === value) return
  title.value = value
  if (title.parentElement?.classList.contains('title-field')) title.parentElement.dataset.value = value || title.placeholder
}

export function mountEditor({ host, title, page, user, readOnly = false, comments = [], status, onPage, onRestore,
  onPresence, onComment, onSourceComments, onAccessLost, draft = null, scrollInsets }) {
  let activeComment = 0
  let protectedChecks = draftTaskChecks(page)
  let taskConflict = false
  const canWrite = () => !taskConflict && page.writable && (draft !== null || !page.reviewEnabled)
  const editable = () => !readOnly && canWrite()
  let revision = page.revision
  let epoch = page.epoch
  let dirty = false
  let titleDirty = false
  let changes = 0
  let cachedContent
  let storedDraft
  let draftWriteFailed = false
  let running
  let syncError
  let checkPermission = false
  let sourceSave = false
  let closed = false
  let bumpTimer
  let cursors = []
  // A legacy writer may replace HTML without changing the epoch. Its base
  // revision survives future Yjs saves, including ones missed while offline.
  let htmlBase = page.htmlBase
  const draftKey = () => `knovia-draft${draftStoragePath}:${user.id}:${page.id}:${epoch}${draft ? `:review:${draft.id}` : ''}${htmlBase ? `:html:${htmlBase}` : ''}`
  const doc = initialDocument(page)
  const path = draft?.path ?? `/api/pages/${page.id}`
  const collaborationPath = draft?.room ?? path
  const scope = workspaceScope

  // Only the document is reusable. Title, epoch and the delta's remote
  // baseline must come from the current edit or save attempt.
  function draftContent() {
    const model = editor.state.doc
    if (cachedContent?.model !== model) {
      const bytes = Y.encodeStateAsUpdate(doc)
      cachedContent = {
        model, bytes, state: encode(bytes), text: editor.getText({ blockSeparator: '\n' }),
        // null denotes a collaborative base. Older unmarked drafts remain readable.
        baseSeed: page.state ? null : page.blockSeed,
      }
    }
    return cachedContent
  }

  function keepDraft() {
    if (!dirty) return
    try {
      const { state, text, baseSeed } = draftContent()
      const value = JSON.stringify({ state, epoch, title: title.value, titleDirty, text, baseSeed })
      const key = draftKey()
      // Only replace a copy we loaded or wrote. A failed quota write can be
      // retried after another tab has already put newer work in this slot.
      const current = localStorage.getItem(key)
      if (current !== value) {
        if (current !== null && current !== storedDraft) {
          draftWriteFailed = true
          status(t('浏览器无法保存离线草稿'))
          return
        }
        localStorage.setItem(key, value)
      }
      storedDraft = value
      draftWriteFailed = false
    } catch {
      draftWriteFailed = true
      status(t('浏览器无法保存离线草稿'))
    }
  }

  function loadDraft() {
    try {
      const value = localStorage.getItem(draftKey())
      const draft = JSON.parse(value)
      if (!draft || draft.epoch !== epoch || !editable()) return
      // An HTML-only replacement has no common Yjs ancestry. Never apply
      // the previous document's edits to a different base, even on reload.
      if (!page.state && draft.baseSeed !== undefined && draft.baseSeed !== page.blockSeed) {
        archiveLocalDraft(draftKey(), value)
        notice(t('页面已被替换，未提交草稿已保留，可从账户面板导出'))
        return
      }
      Y.applyUpdate(doc, decode(draft.state), localOrigin)
      if (draft.titleDirty) setTitleValue(title, draft.title)
      storedDraft = value
      dirty = true
      titleDirty = draft.titleDirty
    } catch {
      status(t('离线草稿读取失败'))
    }
  }
  loadDraft()

  function hasLocalDraft() {
    try {
      const value = localStorage.getItem(draftKey())
      // A previous write or another tab's same-epoch draft cannot protect
      // unsaved changes when permission to save has been revoked.
      if (dirty) return !draftWriteFailed && value === storedDraft
      const draft = JSON.parse(value)
      return draft?.epoch === epoch && typeof draft.state === 'string'
    } catch { return false }
  }

  function protectUnsaved(event) {
    if (!closed && dirty && !hasLocalDraft()) {
      event.preventDefault()
      event.returnValue = true
    }
  }
  window.addEventListener('beforeunload', protectUnsaved)

  const protectedMessage = () => status(t('仅页面编辑者可勾选或删除已指派的任务'))
  const draftGuard = Extension.create({
    name: 'draftTaskGuard',
    addProseMirrorPlugins: () => [new Plugin({
      filterTransaction(tr) {
        // Remote Yjs transactions have already reached the shared document.
        if (!tr.docChanged || tr.getMeta(ySyncPluginKey) || keepsDraftTasks(tr.doc, protectedChecks)) return true
        protectedMessage()
        return false
      },
    })],
  })
  const editor = new Editor({
    element: host,
    extensions: [
      ...schemaExtensions(page.id), BlockIdentities.configure({ seed: () => page.blockSeed }), CursorOverlay, AttachmentDrop.configure({ endpoint: draft?.attachments ?? `/api/pages/${page.id}/files` }),
      Collaboration.configure({ document: doc, field: 'content' }),
      ...(draft ? [draftGuard] : []),
    ],
    editable: editable(),
    editorProps: {
      ...(scrollInsets && { scrollThreshold: scrollInsets, scrollMargin: scrollInsets }),
      attributes: { class: readOnly ? 'prose readonly' : 'prose', 'aria-label': t('文档正文'), 'data-placeholder': t('开始写作，或输入 / 插入内容…') },
      handleDOMEvents: {
        focus(view, event) {
          // Closing search can restore focus while the DOM selection stays
          // in the dialog. Sync the current ProseMirror selection before typing.
          if (view.editable && !view.composing && event.relatedTarget?.closest?.('.document-search-dialog')) view.focus()
          return false
        },
        click(_view, event) {
          // Cancel the native toggle before Tiptap receives its change event.
          if (protectedChecks && event.target.matches('input[type=checkbox]')) {
            const paragraph = event.target.closest('li')?.querySelector(':scope > div > p')
            if (protectedChecks.has(paragraph?.dataset.knoviaBlock)) {
              event.preventDefault()
              protectedMessage()
              return true
            }
          }
          if (editor.isEditable && event.target instanceof HTMLImageElement) return false
          return handleAttachmentClick(event)
        },
      },
      handleTextInput(_view, from, to, text) { return pageLinkShortcut(editor, from, to, text) },
      clipboardTextParser(text, context, plain) {
        return plain ? undefined : markdownSlice(text, context)
      },
      handlePaste(view, event) {
        if (!editor.isEditable || !event.clipboardData) return false
        const clipboard = event.clipboardData
        const image = [...clipboard.files].find(file => /^image\/(png|jpeg|gif|webp|avif)$/.test(file.type))
        if (image) {
          event.preventDefault()
          queueAttachments(editor, attachmentEndpoint(editor, page.id), [image])
          return true
        }
        const markdown = clipboard.getData('text/markdown')
        if (!markdown) return false
        const slice = markdownSlice(markdown, view.state.selection.$from, true)
        if (!slice?.size) return false
        event.preventDefault()
        view.dispatch(view.state.tr.replaceSelection(slice).scrollIntoView().setMeta('paste', true).setMeta('uiEvent', 'paste'))
        return true
      },
      handleKeyDown(view, event) {
        const { $from, empty } = view.state.selection
        if (!editor.isEditable || event.key !== '/' || !empty || $from.parent.type.name !== 'paragraph' || $from.parent.content.size !== 0) return false
        event.preventDefault()
        openInsertMenu(editor, page.id)
        return true
      },
    },
  })
  if (draft?.attachments) editorAttachmentEndpoints.set(editor, draft.attachments)
  installWebsitePreviews(editor)

  configurePageLinks(editor, page.space)

  // Initialize legacy identities in the editable model before capturing
  // user changes. They travel with the first real edit, outside its undo
  // item. Merely entering edit mode must not create a draft or a revision.
  if (editable() && page.blockSeed) {
    const tr = editBlockIDs([], editor.state, editor.state, page.blockSeed)
    if (tr) editor.view.dispatch(tr.setMeta('addToHistory', false))
  }

  function changed() {
    if (closed || !editable()) return
    dirty = true
    changes++
    keepDraft()
    if (!draftWriteFailed) status(t('有待保存的修改'))
    clearTimeout(bumpTimer)
    bumpTimer = setTimeout(sync, 400)
  }

  doc.on('update', (_update, origin) => {
    cachedContent = undefined
    if (origin !== remoteOrigin) changed()
  })
  function changeTitle() {
    titleDirty = true
    changed()
  }
  title.addEventListener('input', changeTitle)

  // A change of rights or a new assignment can invalidate an unsent
  // checkbox edit. Retrying that Yjs update can never make it acceptable.
  function recoverDraftTasks() {
    if (taskConflict) return true
    if (!dirty || !protectedChecks || keepsDraftTasks(editor.state.doc, protectedChecks)) return false
    taskConflict = true
    draft.onTaskConflict?.()
    clearTimeout(bumpTimer)
    keepDraft()
    editor.setEditable(false)
    title.readOnly = true
    status(t('草稿保存冲突'))
    try {
      if (!hasLocalDraft()) throw new Error()
      archiveLocalDraft(draftKey(), storedDraft)
      dirty = false
    } catch {
      // Leave the original text selectable and protect it on unload.
      status(t('任务或权限已变化，浏览器无法保存本地副本。请保留此页面。'))
      return true
    }
    const modal = dialog(t('草稿保存冲突'), element('div', {},
      element('p', {}, t('任务或权限已变化。未提交的修改已保留在此浏览器，可从账户面板导出本地草稿。')),
      button(t('打开最新草稿'), () => modal.close(), { 'data-continue-draft': true })))
    modal.classList.add('task-draft-conflict')
    modal.addEventListener('close', () => { if (!closed) onRestore(page) }, { once: true })
    return true
  }

  function merge(remote, submittedState) {
    if (draft && remote.draftId !== draft.id) {
      keepDraft()
      onAccessLost?.()
      return false
    }
    // Older writers can replace HTML without changing the collaboration
    // epoch. Remount that content instead of advancing only the revision.
    const htmlReplaced = remote.revision > revision && !remote.state &&
      (page.state || (remote.html || '') !== (page.html || ''))
    const replaced = remote.epoch !== epoch || remote.htmlBase !== htmlBase || htmlReplaced
    const policyChanged = !draft && Boolean(remote.reviewEnabled) !== Boolean(page.reviewEnabled)
    if (dirty && (replaced || policyChanged)) {
      // Both onRestore and onPage can remount the editor. Keep this tab's
      // copy selectable until it has a durable draft of its own.
      keepDraft()
      if (!hasLocalDraft()) {
        page = { ...page, writable: false }
        editor.setEditable(false)
        title.readOnly = true
        status(t('浏览器无法保存离线草稿'))
        return false
      }
    }
    if (replaced) {
      if (dirty) notice(t('页面已被替换，未提交草稿已保留，可从账户面板导出'))
      closed = true
      onRestore(remote)
      return false
    }
    if (remote.revision < revision) return true
    // A reply echoing our own PUT adds nothing to a newer local edit.
    // Actual Yjs updates always invalidate the body in the listener above.
    if (!dirty || remote.state !== submittedState) cachedContent = undefined
    // A merge can synchronously assign block IDs and capture a draft.
    // Give that draft its new base without encoding the same body twice.
    const previous = page
    page = remote
    try {
      if (remote.state) Y.applyUpdate(doc, decode(remote.state), remoteOrigin)
    } catch (error) {
      page = previous
      cachedContent = undefined
      throw error
    }
    protectedChecks = draftTaskChecks(remote)
    if (recoverDraftTasks()) return false
    if (!titleDirty) setTitleValue(title, remote.title)
    revision = remote.revision
    onPage(remote)
    renderCursors(cursors)
    renderComments()
    if (dirty) keepDraft()
    return true
  }

  async function fetchCurrent() {
    const remote = await api(path)
    if (!closed && merge(remote)) {
      if (editor.isEditable !== editable()) {
        editor.setEditable(editable())
        installWebsitePreviews(editor)
      }
      title.readOnly = !editable()
      if (dirty && !hasLocalDraft()) status(t('浏览器无法保存离线草稿'))
      else status(editable() ? (dirty ? t('有待保存的修改') : t('已保存')) : (dirty ? t('只读 · 草稿保存在此浏览器') : t('只读')))
    }
  }

  async function attempt() {
    if (closed || recoverDraftTasks()) return
    for (let attempt = 0; attempt < 5; attempt++) {
      if (checkPermission || !dirty || !editable()) {
        checkPermission = false
        return fetchCurrent()
      }
      const mark = changes
      const savedTitle = titleDirty ? title.value : page.title
      try {
        const { bytes, state, model, text } = draftContent()
        const delta = page.state ? Y.diffUpdate(bytes, Y.encodeStateVectorFromUpdate(decode(page.state))) : null
        const body = {
          revision, epoch, title: savedTitle, taskFormat: 1,
          draftId: draft?.id,
          html: documentHTML(model), body: text, state,
          delta: delta && delta.length < bytes.length ? encode(delta) : undefined,
        }
        let compressedPage
        if (!draft && pageSaveGzip && body.html && state && typeof CompressionStream === 'function' &&
            body.html.length + text.length + state.length >= 8192) {
          compressedPage = await compressPageSave(body)
          if (closed || scope !== workspaceScope) return
          // Refresh once before sending. With continuous typing, submit a
          // marked snapshot so autosave can still make progress.
          if (checkPermission || !editable() || (attempt === 0 && mark !== changes)) continue
        }
        const reply = await api(path, { method: 'PUT', body, compressedPage })
        if (closed || scope !== workspaceScope) return
        // Validate against this request's snapshot before retiring its draft.
        const saved = compressedPage ? savedPage(reply, body, page, compressedPage.token) : reply
        if (mark === changes) {
          clearTimeout(bumpTimer)
          dirty = false
          titleDirty = false
          if (storedDraft && localStorage.getItem(draftKey()) === storedDraft) localStorage.removeItem(draftKey())
          storedDraft = undefined
          draftWriteFailed = false
          status(t('已保存'))
        }
        if (!merge(saved, state) || !dirty) return
      } catch (error) {
        if (closed) return
        if (error.status === 404 || error.status === 401) return fetchCurrent()
        if (error.status !== 409 || !error.value?.id) throw error
        if (!merge(error.value)) return
      }
    }
    status(t('等待合并'))
  }

  function handleSyncError(error) {
    if (closed) return
    if (error.status === 401 || error.status === 404) {
      keepDraft()
      page = { ...page, writable: false }
      editor.setEditable(false)
      title.readOnly = true
      status(t('访问权限已变更'))
      onAccessLost?.()
    } else if (error.status === 503 && error.value?.code === 'database_busy') {
      status(dirty ? t('数据库暂忙，修改待保存') : t('数据库暂忙，正在等待同步'))
    } else if (dirty && !hasLocalDraft()) status(t('浏览器无法保存离线草稿'))
    else status(dirty ? t('离线 · 草稿保存在此浏览器') : t('离线'))
  }

  function sync() {
    if (!running && !closed && !sourceSave) {
      running = attempt().then(() => { syncError = undefined }, error => {
        syncError = error
        handleSyncError(error)
      }).finally(() => { running = undefined })
    }
    return running
  }

  async function applyDelta(remote) {
    // A delta cannot convey a newly protected task or its saved checkbox state.
    if ((draft && !page.abilities?.includes('edit')) || !remote.delta || !page.state || !globalThis.crypto?.subtle || running ||
        remote.revision !== revision + 1 || remote.epoch !== epoch || remote.writable !== canWrite() || sourceSave) return false
    const baseState = page.state
    // The sender may retain deleted attributes for undo. Do not garbage
    // collect those bytes when reconstructing the exact saved state.
    const candidate = new Y.Doc({ gc: false })
    let state
    try {
      Y.applyUpdate(candidate, decode(baseState))
      Y.applyUpdate(candidate, decode(remote.delta))
      state = encode(Y.encodeStateAsUpdate(candidate))
      const bytes = new TextEncoder().encode(state)
      const hash = await crypto.subtle.digest('SHA-256', bytes)
      const fingerprint = Array.from(new Uint8Array(hash), byte => byte.toString(16).padStart(2, '0')).join('')
      if (fingerprint !== remote.stateHash) return false
    } catch {
      return false
    } finally {
      candidate.destroy()
    }
    if (closed) return true
    if (running || remote.revision !== revision + 1 || baseState !== page.state) return false
    // The server omits empty titles in collaboration deltas.
    merge({ ...page, revision: remote.revision, title: remote.title ?? '', state })
    return true
  }

  let socket
  let reconnect
  let lastNotice = 0
  function connect() {
    if (closed) return
    const endpoint = new URL(appPath(`${collaborationPath}/collaboration`), location.href)
    endpoint.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
    socket = new WebSocket(endpoint, workspaceScope)
    socket.addEventListener('open', sendPresence)
    socket.addEventListener('message', async event => {
      if (closed) return
      lastNotice = Date.now()
      const remote = JSON.parse(event.data)
      if (remote.epoch === epoch && remote.cursors) renderCursors(remote.cursors)
      const accessChanged = () => remote.writable !== canWrite() || (!draft && typeof remote.reviewEnabled === 'boolean' &&
        remote.reviewEnabled !== Boolean(page.reviewEnabled))
      if (remote.revision > revision || remote.epoch !== epoch || accessChanged()) {
        if (accessChanged()) checkPermission = true
        if (running) await running
        if (closed || (remote.epoch === epoch && remote.revision <= revision && !accessChanged())) return
        if (!accessChanged() && await applyDelta(remote)) return
        sync()
      }
    })
    socket.addEventListener('close', () => {
      lastNotice = 0
      if (closed) return
      // Losing a draft connection can mean its reader grant was just revoked.
      // Check access even when an earlier autosave is still in flight.
      if (draft) void fetchCurrent().catch(handleSyncError)
      reconnect = setTimeout(connect, 3000)
    })
  }

  function renderCursors(entries) {
    if (closed) return
    cursors = entries
    const binding = ySyncPluginKey.getState(editor.state)?.binding
    if (!binding) return
    const decorations = entries.flatMap(entry => {
      try {
        const relative = Y.decodeRelativePosition(decode(entry.Anchor))
        const pos = relativePositionToAbsolutePosition(doc, doc.getXmlFragment('content'), relative, binding.mapping)
        if (pos == null) return []
        return [Decoration.widget(pos, () => element('span', { class: 'remote-cursor', contenteditable: 'false' }, element('span', {}, entry.Name)), { key: `cursor-${entry.ID}-${pos}` })]
      } catch { return [] }
    })
    const current = editor.state
    editor.view.dispatch(current.tr.setMeta(cursorKey, DecorationSet.create(current.doc, decorations)))
    onPresence(entries.map(entry => entry.Name))
  }

  let presencePending = false
  let cursorTimer
  async function sendPresence() {
    if (closed || readOnly || presencePending) return
    if (!draft && page.reviewEnabled && document.querySelector('dialog.review-dialog[open]')) return
    const binding = ySyncPluginKey.getState(editor.state)?.binding
    if (!binding) return
    presencePending = true
    try {
      const pos = absolutePositionToRelativePosition(editor.state.selection.head, doc.getXmlFragment('content'), binding.mapping)
      const body = { anchor: encode(Y.encodeRelativePosition(pos)), epoch }
      if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(body))
      else renderCursors(await api(`${collaborationPath}/presence`, { method: 'POST', body }))
    } catch {
      // A disconnected client resumes presence on its next successful heartbeat.
    } finally {
      presencePending = false
    }
  }
  editor.on('selectionUpdate', () => {
    if (!cursorTimer) cursorTimer = setTimeout(() => {
      cursorTimer = undefined
      sendPresence()
    }, 160)
  })
  connect()
  const timer = setInterval(() => {
    if (Date.now() - lastNotice > 12000 || (dirty && editable()) || checkPermission) sync()
  }, 1100)
  const presence = setInterval(sendPresence, 2500)
  function selectedRange() {
    if (editor.isEditable) {
      const { from, to } = editor.state.selection
      return from < to ? { from, to } : null
    }
    const selection = window.getSelection()
    if (!selection?.rangeCount || selection.isCollapsed) return null
    const range = selection.getRangeAt(0)
    if (!editor.view.dom.contains(range.startContainer) || !editor.view.dom.contains(range.endContainer)) return null
    try {
      const from = editor.view.posAtDOM(range.startContainer, range.startOffset, 1)
      const to = editor.view.posAtDOM(range.endContainer, range.endOffset, -1)
      return from < to ? { from, to } : null
    } catch { return null }
  }

  function commentSelection() {
    const range = selectedRange()
    const mapping = ySyncPluginKey.getState(editor.state)?.binding?.mapping
    if (!range || !mapping) return { quote: '', anchor: '' }
    const fragment = doc.getXmlFragment('content')
    const anchor = JSON.stringify([epoch, ...[range.from, range.to].map(pos =>
      encode(Y.encodeRelativePosition(absolutePositionToRelativePosition(pos, fragment, mapping))))])
    return { quote: editor.state.doc.textBetween(range.from, range.to, ' '), anchor }
  }

  function anchorRange(anchor, yDocument, mapping, size) {
    try {
      const [savedEpoch, left, right] = JSON.parse(anchor)
      if (savedEpoch !== epoch || !mapping) return null
      const fragment = yDocument.getXmlFragment('content')
      const convert = source => relativePositionToAbsolutePosition(yDocument, fragment, Y.decodeRelativePosition(decode(source)), mapping)
      const from = convert(left)
      const to = convert(right)
      return from != null && to != null && from < to && to <= size ? { from, to } : null
    } catch { return null }
  }

  function resolveAnchor(anchor) {
    const mapping = ySyncPluginKey.getState(editor.state)?.binding?.mapping
    return anchorRange(anchor, doc, mapping, editor.state.doc.content.size)
  }

  function renderComments() {
    if (closed) return
    const threadsAt = new Map()
    for (const comment of comments) {
      if (comment.ReplyTo || !comment.Anchor || (comment.Resolved && comment.ID !== activeComment)) continue
      const position = resolveAnchor(comment.Anchor)
      if (!position) continue
      const threads = threadsAt.get(position.to) ?? []
      threads.push(comment)
      threadsAt.set(position.to, threads)
    }
    const marks = Array.from(threadsAt, ([pos, threads]) => {
      const selected = threads.find(comment => comment.ID === activeComment)
      const comment = selected ?? threads[0]
      const isActive = Boolean(selected)
      return Decoration.widget(pos, () => {
        const marker = iconButton('comment', t('查看评论'), () => onComment?.(comment.ID), {
          class: isActive ? 'comment-marker comment-marker-active' : 'comment-marker',
          'data-comment-id': String(comment.ID), contenteditable: 'false',
          title: threads.length === 1 ? t('查看评论') : t`查看 ${threads.length} 条评论`,
        })
        marker.addEventListener('mousedown', event => event.preventDefault())
        return marker
      }, { key: `comment-${comment.ID}-${isActive}-${threads.length}`, side: -1, stopEvent: () => true })
    })
    editor.view.dispatch(editor.state.tr.setMeta(commentKey, DecorationSet.create(editor.state.doc, marks)))
  }
  setTimeout(() => {
    if (closed) return
    renderComments()
    sync()
  }, 0)

  async function waitForUploads() {
    const pending = editor.storage.attachmentDrop.pending
    while (pending.size) await Promise.all(pending)
  }

  // Navigation checks twice: before fetching the destination and immediately
  // before teardown. Keep the editor's regular polling and explicit sync intact.
  async function prepareLeave(previous) {
    const { pending, failed } = editor.storage.attachmentDrop
    const unsaved = () => new Error(t('草稿尚未保存，请等待同步后重试。'))
    do {
      if (pending.size) await waitForUploads()
      if (closed) return
      if (failed.size) throw new Error(t`有 ${failed.size} 个附件未能插入，请在正文中重试或移除。`)
      if (taskConflict || editor.view.composing || sourceSave) throw unsaved()
      const draft = hasLocalDraft()
      if (!running && !dirty && !checkPermission && !syncError && !draft &&
          (!previous || previous.changes === changes)) return { changes }
      // A second click joins any active write. A read that was already in
      // flight can finish with newer edits still waiting for their first PUT.
      if (running || dirty || checkPermission || syncError || (draft && !previous?.draft)) await sync()
      if (closed) return
      if (dirty && editable() && !syncError) await sync()
      if (closed) return
      const accessLost = syncError?.status === 401 || syncError?.status === 404
      if ((syncError && !accessLost) || (dirty && (editable() || !hasLocalDraft()))) throw unsaved()
      if (taskConflict || editor.view.composing || sourceSave) throw unsaved()
    } while (pending.size || failed.size || running || checkPermission)
    return { changes, draft: hasLocalDraft() }
  }

  function sourceState() {
    if (closed || editor.isDestroyed) return null
    const { pending, failed } = editor.storage.attachmentDrop
    return {
      revision, epoch, blockSeed: page.blockSeed, writable: canWrite(), pending: taskConflict || dirty || pending.size > 0 || failed.size > 0, document: editor.state.doc,
      localDraft: canWrite() && hasLocalDraft(),
    }
  }

  async function saveTask(expected, change) {
    if (running) await running
    const current = sourceState()
    if (!current?.writable || current.pending || current.localDraft || sourceSave ||
        current.revision !== expected.revision || current.epoch !== expected.epoch ||
        !current.document.eq(expected.document) || scope !== workspaceScope) {
      throw new Error(t('任务或权限已变化，请刷新后重试'))
    }
    sourceSave = true
    try {
      const { state, model, text } = draftContent()
      const saved = await api(path, { method: 'PUT', body: {
        revision, epoch, title: page.title, draftId: draft?.id, taskFormat: 1, taskChanges: [change],
        html: documentHTML(model), body: text, state,
      } })
      if (!closed) merge(saved, state)
    } finally {
      sourceSave = false
    }
  }

  async function saveSource(nextDocument, expected, isActive) {
    if (running) await running
    const current = sourceState()
    if (!isActive() || !current?.writable || current.pending || current.localDraft || sourceSave ||
        current.revision !== expected.revision || current.epoch !== expected.epoch ||
        !current.document.eq(expected.document)) {
      throw new Error(t('页面已更新或无法编辑，请重新加载源码。'))
    }
    sourceSave = true
    const candidate = new Y.Doc()
    try {
      Y.applyUpdate(candidate, Y.encodeStateAsUpdate(doc))
      const fragment = candidate.getXmlFragment('content')
      prosemirrorToYXmlFragment(nextDocument, fragment)
      const confirmTaskLoss = await sourceTaskLoss(path, expected, nextDocument)
      if (!isActive() || closed) throw new Error(t('页面已更新或无法编辑，请重新加载源码。'))
      const latestComments = await api(`${path}/comments`)
      const anchored = latestComments.filter(comment => {
        try {
          const anchor = JSON.parse(comment.Anchor)
          return Array.isArray(anchor) && anchor[0] === expected.epoch
        } catch { return false }
      })
      const preservedAnchors = {}
      if (anchored.length) {
        const next = initProseMirrorDoc(fragment, nextDocument.type.schema)
        for (const comment of anchored) {
          const before = resolveAnchor(comment.Anchor)
          const after = anchorRange(comment.Anchor, candidate, next.mapping, next.doc.content.size)
          if (Boolean(before) !== Boolean(after) || (before && after &&
              current.document.textBetween(before.from, before.to, ' ') !== next.doc.textBetween(after.from, after.to, ' '))) {
            throw new Error(t('这次源码修改涉及评论选区，请在正文编辑模式修改这段文字。'))
          }
          preservedAnchors[comment.ID] = comment.Anchor
        }
      }
      const state = Y.encodeStateAsUpdate(candidate)
      const saved = await api(path, { method: 'PUT', body: {
        revision: expected.revision, epoch: expected.epoch, title: page.title, source: true, taskFormat: 1, confirmTaskLoss,
        html: documentHTML(nextDocument), body: nextDocument.textBetween(0, nextDocument.content.size, '\n'),
        state: encode(state), preservedAnchors,
      } })
      if (!closed) {
        // A source replacement has its own epoch. Only its author adopts it in place.
        comments = latestComments.map(comment => preservedAnchors[comment.ID] ?
          { ...comment, Anchor: JSON.stringify([saved.epoch, ...JSON.parse(comment.Anchor).slice(1)]) } : comment)
        onSourceComments?.(comments)
        epoch = saved.epoch
        htmlBase = saved.htmlBase
        merge(saved)
        status(editable() ? t('已保存') : t('只读'))
      }
    } catch (error) {
      if (error.status === 409 && error.value?.id && !closed) {
        merge(error.value)
        throw new Error(t('页面已在其他会话中更新，源码草稿仍保留。'))
      }
      throw error
    } finally {
      candidate.destroy()
      sourceSave = false
    }
  }

  return {
    editor, sync, sourceState, saveSource, saveTask, draftId: draft?.id, waitForUploads, prepareLeave,
    get canAssign() { return !draft || page.abilities?.includes('edit') },
    blocks: () => editorBlocks(editor, page.blockSeed),
    highlightBlock(target) {
      // Use a view decoration. Mutating the contenteditable DOM directly
      // would cause ProseMirror to parse the block as user input.
      const pos = editor.view.posAtDOM(target, 0) - 1
      const model = editor.state.doc
      const mark = Decoration.node(pos, pos + model.nodeAt(pos).nodeSize, { class: 'block-link-target' })
      editor.view.dispatch(editor.state.tr.setMeta(blockKey, DecorationSet.create(model, [mark])))
      setTimeout(() => {
        if (!editor.isDestroyed) editor.view.dispatch(editor.state.tr.setMeta(blockKey, DecorationSet.empty))
      }, 2400)
      return editor.view.nodeDOM(pos)
    },
    pageLinkAction() {
      const bookmark = pageLinkBookmark(editor)
      return () => insertPageLink(editor, bookmark)
    },
    async flush() {
      const { pending, failed } = editor.storage.attachmentDrop
      do {
        await waitForUploads()
        await sync()
        if (dirty && !taskConflict) await sync()
        // Archiving an unsent local copy does not save the shared draft.
        // A pending review action must never receive that remote revision.
        if (taskConflict) throw new Error(t('草稿保存冲突'))
      } while (pending.size && !closed)
      if (failed.size) throw new Error(t`有 ${failed.size} 个附件未能插入，请在正文中重试或移除。`)
      if (dirty || closed) throw new Error(t('草稿尚未保存，请等待同步后重试。'))
      return page
    },
    selectedRange, commentSelection,
    setComments(items) {
      comments = items
      renderComments()
    },
    selectAnchor(anchor, commentID) {
      const position = resolveAnchor(anchor)
      if (!position) return false
      activeComment = commentID
      renderComments()
      requestAnimationFrame(() => {
        if (editor.isDestroyed) return
        const { node } = editor.view.domAtPos(Math.min(position.from, editor.state.doc.content.size))
        const target = node instanceof Element ? node : node.parentElement
        target?.scrollIntoView({ block: 'center' })
      })
      return true
    },
    close() {
      window.removeEventListener('beforeunload', protectUnsaved)
      keepDraft()
      cachedContent = undefined
      storedDraft = undefined
      closed = true
      clearTimeout(bumpTimer)
      clearTimeout(reconnect)
      socket?.close()
      clearInterval(timer)
      clearInterval(presence)
      clearTimeout(cursorTimer)
      title.removeEventListener('input', changeTitle)
      editor.destroy()
      doc.destroy()
    },
  }
}

function editBlock(editor, position, initial = { kind: 'note', source: '' }) {
  const kind = select('kind', [
    ['note', t('提示块')], ['fold', t('折叠块')], ['math', t('公式')], ['mermaid', 'Mermaid'],
    ['embed', t('外部嵌入')], ['sync-source', t('创建同步块')], ['sync', t('引用同步块')],
  ])
  kind.value = initial.kind
  let original
  if (initial.kind === 'sync-source') {
    try { original = JSON.parse(initial.source) } catch { /* creating a replacement */ }
  }
  const source = element('textarea', { name: 'source', rows: 7, required: true, placeholder: t('输入内容或粘贴同步引用') }, original?.text ?? initial.source)
  const content = form(values => {
    if (values.kind === 'sync-source') values.source = JSON.stringify({ id: original?.id ?? crypto.randomUUID(), text: values.source })
    const node = { type: 'wikiBlock', attrs: values }
    if (position == null) editor.chain().focus().insertContent(node).run()
    else editor.chain().focus().insertContentAt({ from: position, to: position + 1 }, node).run()
    modal.close()
  }, [field(t('类型'), kind), field(t('内容'), source)], t('保存内容块'))
  const modal = dialog(t('内容块'), content)
}

function openDrawing(editor, page, kind, initial, position) {
  const open = kind === 'drawio' ? drawio : excalidraw
  return open(attachmentEndpoint(editor, page), initial, source => {
    const node = { type: 'wikiBlock', attrs: { kind, source } }
    const at = position?.()
    if (typeof at === 'number') editor.chain().focus().insertContentAt({ from: at, to: at + 1 }, node).run()
    else if (!position) editor.chain().focus().insertContent(node).run()
  })
}

function insertFootnote(editor) {
  const modal = dialog(t('插入脚注'), form(({ text }) => {
    editor.chain().focus().insertContent({ type: 'footnote', attrs: { text } }).run()
    modal.close()
  }, [field(t('脚注内容'), element('textarea', { name: 'text', required: true }))], t('插入')))
  modal.classList.add('short-dialog')
}

async function insertMention(editor) {
  const members = await api('/api/members')
  const query = input('member-name', { type: 'search', autocomplete: 'off' })
  const list = element('div', { class: 'menu member-mention-list' })
  const modal = dialog(t('提及成员'), [field(t('搜索成员'), query), list])
  modal.classList.add('member-mention-picker')
  function render() {
    const term = query.value.trim().toLocaleLowerCase()
    const matches = members.filter(member => member.name.toLocaleLowerCase().includes(term))
    list.replaceChildren(...matches.map(member => button(personName(member), () => {
      editor.chain().focus().insertContent([{ type: 'mention', attrs: { id: member.id, label: member.name } }, { type: 'text', text: ' ' }]).run()
      modal.close()
    })))
    if (!matches.length) list.append(element('p', { class: 'muted', role: 'status' }, t('没有匹配的成员')))
  }
  query.addEventListener('input', render)
  query.addEventListener('keydown', event => {
    if (!event.isComposing && event.key === 'ArrowDown') {
      event.preventDefault()
      list.querySelector('button')?.focus()
    }
  })
  render()
  query.focus()
}

function openInsertMenu(editor, pageID) {
  const commands = [
    [t('正文'), () => editor.chain().focus().setParagraph().run()],
    [t('一级标题'), () => editor.chain().focus().toggleHeading({ level: 1 }).run()],
    [t('二级标题'), () => editor.chain().focus().toggleHeading({ level: 2 }).run()],
    [t('三级标题'), () => editor.chain().focus().toggleHeading({ level: 3 }).run()],
    [t('编号列表'), () => editor.chain().focus().toggleOrderedList().run()],
    [t('引用'), () => editor.chain().focus().toggleBlockquote().run()],
    [t('分隔线'), () => editor.chain().focus().setHorizontalRule().run()],
    [t('项目列表'), () => editor.chain().focus().toggleBulletList().run()],
    [t('任务列表'), () => editor.chain().focus().toggleTaskList().run()],
    [t('表格'), () => editor.chain().focus().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run()],
    [t('代码块'), () => codeMenu(editor)],
    [t('内容块'), () => editBlock(editor)],
    ['Draw.io', () => openDrawing(editor, pageID, 'drawio')],
    ['Excalidraw', () => openDrawing(editor, pageID, 'excalidraw')],
    [t('提及成员'), () => insertMention(editor)],
    [t('引用页面'), () => insertPageLink(editor)],
    [t('插入 / 字符'), () => editor.chain().focus().insertContent('/').run()],
  ]
  const query = input('command', { type: 'search', placeholder: t('搜索命令'), 'aria-label': t('搜索插入命令') })
  const results = element('div', { class: 'menu' })
  const trigger = editor.view.dom
  const { $from } = editor.state.selection
  const paragraph = editor.view.nodeDOM($from.before())
  const frames = [paragraph.closest('.tableWrapper'), trigger.closest('.review-canvas')].filter(Boolean)
  function caret() {
    if (editor.isDestroyed || !editor.isEditable || !paragraph.isConnected) return
    const selection = editor.state.selection
    if (!selection.empty || selection.$from.parent !== $from.parent) return
    const rect = editor.view.coordsAtPos(selection.from)
    const outside = bounds => rect.left < bounds.left || rect.left > bounds.right ||
      rect.bottom <= bounds.top || rect.top >= bounds.bottom
    if (outside({ left: 0, right: innerWidth, top: 0, bottom: innerHeight })) return
    if (frames.some(frame => outside(frame.getBoundingClientRect()))) return
    return rect
  }

  const menu = element('div', { class: 'insert-menu', role: 'dialog', 'aria-label': t('插入内容') }, query, results)
  let active = 0
  function update(selection = 0) {
    const term = query.value.trim()
    const matches = commands.filter(([label]) => label.includes(term))
    matches.sort(([a], [b]) => Number(b === term) - Number(a === term))
    active = Math.max(0, Math.min(selection, matches.length - 1))
    results.replaceChildren(...matches.map(([label, command], index) => button(label, () => {
      if (!menu.isConnected || !caret()) return close()
      close()
      editor.view.focus()
      return command()
    }, { class: index === active ? 'command-active' : '' })))
    decorateMenu(results.querySelectorAll('button'))
    if (!matches.length) results.textContent = t('没有匹配的命令')
  }
  query.addEventListener('input', () => update())
  query.addEventListener('keydown', event => {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      update(active + (event.key === 'ArrowDown' ? 1 : -1))
      results.children[active]?.scrollIntoView({ block: 'nearest' })
    } else if (event.key === 'Enter') {
      event.preventDefault()
      results.children[active]?.click()
    }
  })
  update()
  const dismiss = () => close()
  editor.on('destroy', dismiss)
  const close = openFloatingPanel(menu, caret, {
    trigger, onEscape: () => editor.commands.focus(), onClose: () => editor.off('destroy', dismiss),
  })
  query.focus({ preventScroll: true })
}

function tableMenu(editor, trigger) {
  const groups = [
    [t('行'), [
      [t('在上方插入行'), 'addRowBefore'],
      [t('在下方插入行'), 'addRowAfter'],
      [t('删除整行'), 'deleteRow'],
    ]],
    [t('列'), [
      [t('在左侧插入列'), 'addColumnBefore'],
      [t('在右侧插入列'), 'addColumnAfter'],
      [t('删除整列'), 'deleteColumn'],
    ]],
    [t('单元格和表格'), [
      [t('合并所选单元格'), 'mergeCells'],
      [t('拆分单元格'), 'splitCell'],
      [t('切换表头行'), 'toggleHeaderRow'],
      [t('切换表头列'), 'toggleHeaderColumn'],
      [t('删除表格'), 'deleteTable'],
    ]],
  ]
  const sections = groups.map(([label, commands]) => element('section', { class: 'menu', 'aria-label': label },
    element('h3', {}, label), commands.map(([name, command]) => button(name, () => {
      if (!editor.chain().focus()[command]().run()) notice(t('请重新选择要操作的单元格'))
    }, { disabled: !editor.can()[command]() }))))
  popoverMenu(trigger, t('表格操作'), element('div', { class: 'table-actions' }, sections))
}

function codeMenu(editor) {
  const language = select('language', codeLanguages)
  language.value = editor.getAttributes('codeBlock').language || 'plaintext'
  const panel = dialog(t('代码语言'), form(values => {
    const chain = editor.chain().focus()
    if (editor.isActive('codeBlock')) chain.updateAttributes('codeBlock', { language: values.language || null }).run()
    else chain.setCodeBlock({ language: values.language || null }).run()
    panel.close()
  }, [field(t('语言'), language)], editor.isActive('codeBlock') ? t('应用') : t('插入代码块')))
  panel.classList.add('short-dialog')
}

function insertLink(editor) {
  const modal = dialog(t('插入链接'), form(values => {
    const parsed = new URL(values.url, document.baseURI)
    const url = parsed.origin === location.origin ? documentPath(parsed.pathname) + parsed.search + parsed.hash : values.url
    if (!/^(https?:\/\/|mailto:|\/[^/])/i.test(url)) throw new Error(t('请输入有效的链接'))
    if (editor.state.selection.empty) {
      editor.chain().focus().insertContent({ type: 'text', text: url, marks: [{ type: 'link', attrs: { href: url } }] }).run()
    } else editor.chain().focus().setLink({ href: url }).run()
    modal.close()
  }, [field(t('链接地址'), input('url', { required: true, placeholder: '/?page=12' }))], t('插入')))
  modal.classList.add('short-dialog')
}

export function editorToolbar(controller, pageID, { pinned = false, inReview = false } = {}) {
  const { editor } = controller
  const upload = input('file', { type: 'file', multiple: true, hidden: true })
  upload.addEventListener('change', () => {
    if (editor.isEditable) queueAttachments(editor, attachmentEndpoint(editor, pageID), upload.files)
    upload.value = ''
  })
  const marks = [
    [t('加粗'), () => editor.chain().focus().toggleBold().run(), 'bold'],
    [t('斜体'), () => editor.chain().focus().toggleItalic().run(), 'italic'],
  ]
  const groups = [
    [t('排版'), [
      [t('列表'), () => editor.chain().focus().toggleBulletList().run()],
      [t('待办'), () => editor.chain().focus().toggleTaskList().run()],
      [t('引用块'), () => editor.chain().focus().toggleBlockquote().run()],
      [t('代码块'), () => codeMenu(editor)],
    ]],
    [t('链接与引用'), [
      [t('网页链接'), () => insertLink(editor)],
      [t('链接到空间页面'), () => insertPageLink(editor)],
      [t('脚注'), () => insertFootnote(editor)],
      [t('@成员'), () => insertMention(editor)],
    ]],
    [t('插入'), [
      [t('表格'), () => editor.chain().focus().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run()],
      [t('上传附件'), () => upload.click()],
      ['Draw.io', () => openDrawing(editor, pageID, 'drawio')],
      ['Excalidraw', () => openDrawing(editor, pageID, 'excalidraw')],
    ]],
  ]

  function menuButton(label, face, sections, className) {
    const grouped = sections.length > 1
    const trigger = button(face, () => {
      if (!editor.isEditable) return
      const items = sections.map(([title, commands]) => {
        const buttons = commands.map(([name, action]) => button(name, () => editor.isEditable && action()))
        return grouped ? menuGroup(title, buttons) : buttons
      })
      popoverMenu(trigger, label, items, pinned ? 'start' : 'end', grouped ? 'grouped-menu' : '')
    }, { class: className, 'aria-label': label, 'aria-haspopup': 'menu', 'aria-expanded': 'false', title: label })
    return trigger
  }

  let bar, insert
  if (pinned) {
    const markButtons = marks.map(([name, action, mark]) => button(name, () => editor.isEditable && action(), {
      class: `format-${mark}`, 'data-mark': mark,
    }))
    const menus = groups.map(group => menuButton(group[0], [group[0], icon('chevron')], [group], 'format-group'))
    const more = menuButton(t('更多工具'), [t('更多工具'), icon('chevron')], groups, 'format-more')
    bar = element('div', { class: 'pinned-format-bar', role: 'toolbar', 'aria-label': t('常用格式'),
      onmousedown: event => { if (event.target.closest('button')) event.preventDefault() },
    }, markButtons, menus, more)
    function updateFormat() {
      for (const control of bar.children) {
        control.disabled = !editor.isEditable
        if (control.dataset.mark) control.setAttribute('aria-pressed', String(editor.isActive(control.dataset.mark)))
      }
    }
    editor.on('transaction', updateFormat)
    editor.on('update', updateFormat)
    updateFormat()
  } else {
    const face = inReview ? [icon('plus'), element('span', {}, t('插入'))] : '＋'
    insert = menuButton(t('插入与排版'), face, [[t('文字格式'), marks], ...groups], 'editor-insert')
  }
  const tableActions = iconButton('table', t('表格操作'), () => tableMenu(editor, tableActions), {
    class: 'editor-context icon-button', 'aria-haspopup': 'menu', 'aria-expanded': 'false', hidden: true,
  })
  const position = () => {
    tableActions.hidden = true
    if (insert) insert.disabled = !editor.isEditable
    if (!editor.isEditable || !editor.isActive('table')) return
    const { selection } = editor.state
    const { node } = editor.view.domAtPos(selection.from)
    const cell = selection.$anchorCell && editor.view.nodeDOM(selection.$anchorCell.pos)
    const target = cell || (node instanceof Element ? node : node.parentElement)
    const block = target?.closest('td, th')
    if (!block) return
    const rect = block.getBoundingClientRect()
    const top = editor.view.props.scrollThreshold?.top ?? 0
    if (rect.bottom < top + 42 || rect.top >= innerHeight - 42) return
    const table = block.closest('table').getBoundingClientRect()
    const side = table.right + 43 <= innerWidth ? table.right + 5 : table.left - 35
    const fitsBesideTable = side >= 8
    tableActions.style.top = fitsBesideTable ? `${Math.max(top + 8, rect.top + 4)}px` : ''
    tableActions.style.left = fitsBesideTable ? `${side}px` : ''
    tableActions.classList.toggle('editor-context-docked', !fitsBesideTable)
    tableActions.hidden = false
  }
  editor.on('transaction', position)
  const observer = new ResizeObserver(position)
  observer.observe(editor.view.dom)
  window.addEventListener('scroll', position, true)
  window.addEventListener('resize', position)
  editor.on('destroy', () => {
    observer.disconnect()
    window.removeEventListener('scroll', position, true)
    window.removeEventListener('resize', position)
  })
  requestAnimationFrame(() => { if (!editor.isDestroyed) position() })
  const actions = element('div', { class: 'editor-actions', role: pinned ? null : 'toolbar', 'aria-label': pinned ? null : t('格式工具') }, insert, tableActions, upload)
  if (controller.canAssign) actions.append(taskSettingsButton(controller, pageID, controller.draftId))
  return { actions, bar }
}
