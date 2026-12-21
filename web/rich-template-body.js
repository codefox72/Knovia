import { Editor, Mark, Node } from '@tiptap/core'
import { isHistoryTransaction } from '@tiptap/pm/history'
import { templateEdits } from './template-edits.js'
import StarterKit from '@tiptap/starter-kit'
import { TableKit } from '@tiptap/extension-table'
import TaskList from '@tiptap/extension-task-list'
import TaskItem from '@tiptap/extension-task-item'
import { BlockAttributes } from './editor-block-ids.js'
import { button, element as e, field } from './dom.js'
import { t } from './i18n.js'

// The editor has no page session, navigation, uploads or collaboration.
// Keep local references inert even before mounting an editable view.
const reference = Node.create({
  name: 'templateReference', group: 'inline', inline: true, atom: true,
  addAttributes: () => ({ 'data-page-ref': {} }),
  parseHTML: () => [{ tag: 'span[data-page-ref]' }],
  renderHTML: ({ HTMLAttributes }) => ['span', HTMLAttributes, t('页面链接')],
})
const image = Node.create({
  name: 'templateImage', group: 'block', atom: true,
  addAttributes: () => ({ 'data-template-image': {}, alt: {}, title: {}, width: {}, height: {} }),
  parseHTML: () => [{ tag: 'span[data-template-image]' }],
  renderHTML: ({ HTMLAttributes }) => ['span', HTMLAttributes, '▧ ' + (HTMLAttributes.alt || t('图片'))],
})
const link = Mark.create({
  name: 'templateLink', inclusive: false,
  addAttributes: () => ({ 'data-template-link': {}, title: {} }),
  parseHTML: () => [{ tag: 'span[data-template-link]' }],
  renderHTML: ({ HTMLAttributes }) => ['span', HTMLAttributes, 0],
})

function swap(node, tag, key, replacement) {
  const target = document.createElement(tag)
  for (const attr of node.attributes) target.setAttribute(attr.name === key ? replacement : attr.name, attr.value)
  target.append(...node.childNodes)
  node.replaceWith(target)
}

// Only server-validated template markup enters the inert template element.
function editable(source) {
  const box = e('template')
  box.innerHTML = source
  for (const node of box.content.querySelectorAll('a')) swap(node, 'span', 'href', 'data-template-link')
  for (const node of box.content.querySelectorAll('img')) swap(node, 'span', 'src', 'data-template-image')
  for (const node of box.content.querySelectorAll('[data-page-ref]')) node.textContent = t('页面链接')
  for (const node of box.content.querySelectorAll('[data-template-image]')) node.textContent = '▧ ' + (node.getAttribute('alt') || t('图片'))
  return box
}

function serialize(editor) {
  const box = e('template')
  box.innerHTML = editor.getHTML()
  for (const node of box.content.querySelectorAll('[data-template-link]')) swap(node, 'a', 'data-template-link', 'href')
  for (const node of box.content.querySelectorAll('[data-page-ref], [data-template-image]')) node.replaceChildren()
  for (const node of box.content.querySelectorAll('[data-template-image]')) swap(node, 'img', 'data-template-image', 'src')
  for (const node of box.content.querySelectorAll('[style]')) node.removeAttribute('style')
  return box.innerHTML
}

export function templateBody(data, changed, standalone = false) {
  const text = e('textarea', { rows: standalone ? 6 : 3, maxlength: 16000 }, data.body)
  const body = e('div', { class: 'template-body' })
  let editor
  let edited = false
  const plain = (doc, end = doc.content.size) => doc.textBetween(0, end, '\n')
  function start(source) {
    const view = e('div', { class: 'prose' })
    editor = new Editor({
      element: view, content: source,
      extensions: [
        StarterKit.configure({ link: false }), TableKit, TaskList, TaskItem.configure({ nested: true, a11y: { checkboxLabel: node => t('待办') + ' ' + node.textContent } }),
        BlockAttributes, reference, image, link,
      ],
      editorProps: {
        attributes: { role: 'textbox', 'aria-label': t('模板正文'), 'aria-multiline': 'true' },
        handlePaste(view, event) {
          const value = event.clipboardData?.getData('text/plain')
          if (value) view.dispatch(view.state.tr.insertText(value))
          return true
        },
        handleDrop: () => true,
      },
      onUpdate({ transaction }) {
        const step = transaction.steps[0]
        const selection = step?.slice && transaction.steps.length === 1
          ? { from: plain(transaction.before, step.from).length, to: plain(transaction.before, step.to).length }
          : null
        // Automatic structural transactions can append a trailing paragraph.
        // They never supply user text, even on the first edit inside a table.
        const inserted = selection && step.slice.content.firstChild?.isText && !isHistoryTransaction(transaction)
        body.templateEdits.update(plain(transaction.doc), selection, !!inserted)
        body.templateEdits.update(plain(editor.state.doc), null, false)
        edited = true
        changed()
      },
    })
    const initial = plain(editor.state.doc)
    body.templateEdits = text.templateEdits || templateEdits(initial)
    body.templateEdits.update(initial, null, false)
    body.destroy = () => editor.destroy()
    const tool = (label, action) => button(label, () => action(editor.chain().focus()).run())
    body.replaceChildren(e('span', {}, t('模板正文')), e('div', { class: 'template-node-actions' },
      tool(t('加粗'), c => c.toggleBold()),
      tool(t('二级标题'), c => c.toggleHeading({ level: 2 })),
      tool(t('任务列表'), c => c.toggleTaskList()),
      tool(t('表格'), c => c.insertTable({ rows: 2, cols: 2, withHeaderRow: true })),
      tool(t('撤销编辑'), c => c.undo())), view)
  }
  if (data.rich) {
    const markup = editable(data.body)
    if (standalone) start(markup.innerHTML)
    else {
      const html = markup.innerHTML
      body.append(button(t('编辑富文本'), () => start(html)), e('div', { class: 'prose readonly' }, markup.content))
    }
  } else {
    const format = button(t('使用富文本'), () => {
      const paragraphs = text.value.split('\n').map(value => e('p', {}, value).outerHTML)
      start(paragraphs.join(''))
      changed()
      editor.commands.focus()
    })
    body.append(field(t('模板正文'), text))
    if (standalone) body.append(e('small', {}, t('行首用 #、##、### 或 - 加空格设置标题或列表。')))
    body.append(format)
  }
  body.read = () => {
    if (!editor && !data.rich) return { body: text.value }
    return { rich: true, body: data.rich && !edited ? data.body : serialize(editor) }
  }
  return body
}
