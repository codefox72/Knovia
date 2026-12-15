import { t } from './i18n.js'
import { Extension } from '@tiptap/core'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'
import { absolutePositionToRelativePosition, relativePositionToAbsolutePosition, ySyncPluginKey } from '@tiptap/y-tiptap'
import { api, button, element as e } from './dom.js'

const dropKey = new PluginKey('attachmentDrop')

function isFileDrag(event) {
  return Array.from(event.dataTransfer?.types ?? []).includes('Files')
}

function dropPosition(view, event) {
  return view.posAtCoords({ left: event.clientX, top: event.clientY })?.pos
}

function setCaret(view, pos) {
  if (dropKey.getState(view.state) !== pos) view.dispatch(view.state.tr.setMeta(dropKey, pos))
}

export const AttachmentDrop = Extension.create({
  name: 'attachmentDrop',
  addStorage() { return { pending: new Set(), failed: new Set() } },
  addProseMirrorPlugins() {
    const editor = this.editor
    const { endpoint } = this.options
    return [new Plugin({
      key: dropKey,
      state: {
        init: () => null,
        apply(tr, old) {
          const pos = tr.getMeta(dropKey)
          return pos !== undefined ? pos : old == null ? null : tr.mapping.map(old)
        },
      },
      props: {
        decorations(state) {
          const pos = dropKey.getState(state)
          if (pos == null) return DecorationSet.empty
          return DecorationSet.create(state.doc, [Decoration.widget(pos,
            () => e('span', { class: 'attachment-drop-caret', 'aria-hidden': 'true' }), { key: 'attachment-drop' })])
        },
        handleDOMEvents: {
          dragover(view, event) {
            if (!editor.isEditable || view.dragging || !isFileDrag(event)) return false
            event.preventDefault()
            event.dataTransfer.dropEffect = 'copy'
            setCaret(view, dropPosition(view, event) ?? null)
            return true
          },
          dragleave(view, event) {
            if (!view.dom.contains(event.relatedTarget)) setCaret(view, null)
            return false
          },
          drop(view, event) {
            if (view.dragging || !isFileDrag(event)) return false
            event.preventDefault()
            const pos = dropPosition(view, event)
            setCaret(view, null)
            if (editor.isEditable && pos != null) queueAttachments(editor, endpoint, event.dataTransfer.files, pos)
            return true
          },
        },
      },
    })]
  },
})

// Find the nearest completed file in this drop. Every upload has its own ID.
// This also places a retried file between siblings that already finished.
function insertionPosition(editor, batch, index, origin) {
  const completed = new Map()
  for (const [i, item] of batch.entries()) if (item.inserted) completed.set(item.result.url, i)
  const positions = new Map()
  if (completed.size) editor.state.doc.descendants((node, pos) => {
    const url = node.type.name === 'image' ? node.attrs.src : node.marks.find(mark => mark.type.name === 'link')?.attrs.href
    if (!completed.has(url)) return
    const i = completed.get(url)
    const previous = positions.get(i)
    positions.set(i, { start: previous?.start ?? pos, end: pos + node.nodeSize })
  })
  for (let i = index - 1; i >= 0; i--) if (positions.has(i)) return positions.get(i).end
  for (let i = index + 1; i < batch.length; i++) if (positions.has(i)) return positions.get(i).start
  const { doc, type, binding } = ySyncPluginKey.getState(editor.state)
  return relativePositionToAbsolutePosition(doc, type, origin, binding.mapping)
}

export function queueAttachments(editor, endpoint, files, dropPos) {
  if (editor.isDestroyed || !editor.isEditable || !files.length) return
  const { doc, type, binding } = ySyncPluginKey.getState(editor.state)
  const { from, to } = editor.state.selection
  const origin = absolutePositionToRelativePosition(dropPos ?? from, type, binding.mapping)
  const selection = dropPos == null && from < to ? {
    end: absolutePositionToRelativePosition(to, type, binding.mapping), content: editor.state.doc.slice(from, to),
  } : null
  const panel = e('div', { class: 'attachment-uploads', 'aria-live': 'polite' })
  editor.options.element.append(panel)
  const cancel = new AbortController()
  const { pending, failed } = editor.storage.attachmentDrop
  const batch = Array.from(files, file => ({ file, row: e('div') }))
  panel.append(...batch.map(item => item.row))
  function removeRow(item) {
    failed.delete(item)
    item.row.remove()
    if (!panel.childElementCount) {
      panel.remove()
      editor.off('destroy', destroy)
    }
  }
  async function upload(item, index) {
    item.row.replaceChildren(e('span', {}, t`正在上传 ${item.file.name}…`))
    try {
      if (!item.result) {
        const body = new FormData()
        body.append('file', item.file)
        item.result = await api(endpoint, { method: 'POST', body, signal: cancel.signal })
      }
      if (cancel.signal.aborted || editor.isDestroyed) return
      if (!editor.isEditable) throw new Error(t('当前无法编辑正文'))
      const position = insertionPosition(editor, batch, index, origin)
      if (position == null) throw new Error(t('插入位置已被移除'))
      const { mime, name, url } = item.result
      const image = /^image\/(png|jpeg|gif|webp|avif|bmp|x-icon)$/.test(mime)
      let node = image ? { type: 'image', attrs: { src: url, alt: name } }
        : { type: 'text', text: name, marks: [{ type: 'link', attrs: { href: url } }] }
      const parent = editor.state.doc.resolve(position).parent
      if (!image && (!parent.inlineContent || !parent.type.allowsMarkType(editor.schema.marks.link))) {
        node = { type: 'paragraph', content: [node] }
      }
      let range = position
      if (selection && !batch.some(sibling => sibling.inserted)) {
        const end = relativePositionToAbsolutePosition(doc, type, selection.end, binding.mapping)
        if (end > position && editor.state.doc.slice(position, end).eq(selection.content)) range = { from: position, to: end }
      }
      if (!editor.commands.insertContentAt(range, node, { updateSelection: false })) throw new Error(t('无法插入附件'))
      item.inserted = true
      removeRow(item)
    } catch (error) {
      if (cancel.signal.aborted) return
      failed.add(item)
      item.row.replaceChildren(e('span', {}, `${item.file.name} · ${error.message}`),
        button(t('重试'), () => start(item, index), { 'aria-label': t`重试 ${item.file.name}` }),
        button(t('移除'), () => removeRow(item), { 'aria-label': t`移除 ${item.file.name}` }))
    }
  }
  function start(item, index) {
    const task = upload(item, index)
    pending.add(task)
    void task.finally(() => pending.delete(task))
  }
  function destroy() { cancel.abort(); panel.remove() }
  editor.on('destroy', destroy)
  batch.forEach(start)
}
