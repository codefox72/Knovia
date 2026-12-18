import { t } from './i18n.js'
import CodeBlockLowlight from '@tiptap/extension-code-block-lowlight'
import { common, createLowlight } from 'lowlight'
import { dialog, element, iconButton } from './dom.js'
import { icon } from './icons.js'
import { select } from './select.js'

const lowlight = createLowlight(common)

export const codeLanguages = [
  ['plaintext', t('纯文本')], ['bash', 'Shell'], ['c', 'C'], ['cpp', 'C++'], ['csharp', 'C#'],
  ['css', 'CSS'], ['diff', 'Diff'], ['go', 'Go'], ['xml', 'HTML / XML'],
  ['java', 'Java'], ['javascript', 'JavaScript'], ['json', 'JSON'], ['markdown', 'Markdown'],
  ['php', 'PHP'], ['python', 'Python'], ['ruby', 'Ruby'], ['rust', 'Rust'],
  ['sql', 'SQL'], ['typescript', 'TypeScript'], ['yaml', 'YAML'],
]

export function canonicalLanguage(language) {
  const aliases = { js: 'javascript', ts: 'typescript', py: 'python', sh: 'bash', html: 'xml', yml: 'yaml', text: 'plaintext' }
  return aliases[language] || language || 'plaintext'
}

// HTTP intranets may lack the Clipboard API. Copy a plain text selection in
// the active dialog or document, then restore the editor's selection.
function copySelection(text, button) {
  const active = document.activeElement
  const selection = document.getSelection()
  const { anchorNode, anchorOffset, focusNode, focusOffset } = selection
  const field = element('textarea', { class: 'code-copy-buffer', readonly: true, tabindex: -1 }, text)
  const container = button.closest('dialog') || document.body
  container.append(field)
  try {
    field.focus({ preventScroll: true })
    field.select()
    return document.execCommand('copy')
  } finally {
    field.remove()
    active?.focus({ preventScroll: true })
    if (anchorNode?.isConnected && focusNode?.isConnected) selection.setBaseAndExtent(anchorNode, anchorOffset, focusNode, focusOffset)
  }
}

async function copyCode(text, button) {
  try {
    if (!navigator.clipboard?.writeText) return copySelection(text, button)
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
  }
}

function copyCodeButton(getText) {
  let reset
  function feedback(copied) {
    button.toggleAttribute('data-copied', copied)
    button.replaceChildren(icon(copied ? 'tick' : 'copy'))
    button.setAttribute('aria-label', copied ? t('已复制') : t('复制代码'))
  }
  const button = iconButton('copy', t('复制代码'), async () => {
    const text = getText()
    const copied = await copyCode(text, button)
    clearTimeout(reset)
    feedback(copied)
    if (copied) {
      reset = setTimeout(() => feedback(false), 2000)
    } else {
      const label = t('无法自动复制，请手动复制选中的代码。')
      const field = element('textarea', { readonly: true, rows: 8, 'aria-label': label, class: 'code-copy-text' }, text)
      dialog(t('复制代码'), [element('p', {}, label), field])
      field.select()
    }
  }, { class: 'icon-button code-copy', title: null, onmousedown: event => event.preventDefault() })
  return button
}

export const highlightedCode = CodeBlockLowlight.extend({
  addNodeView() {
    return ({ node, editor, getPos }) => {
      const contentDOM = element('code')
      const language = select('language', codeLanguages, { 'aria-label': t('代码语言') })
      language.classList.add('code-language-select')
      const label = element('span', { class: 'code-language-label' })
      const header = element('header', { class: 'code-block-header', contenteditable: 'false' },
        label, language, copyCodeButton(() => node.textContent))
      const dom = element('section', { class: 'code-block-view' }, header, element('pre', {}, contentDOM))
      function update(current) {
        if (current.type !== node.type) return false
        node = current
        const value = canonicalLanguage(current.attrs.language)
        const known = codeLanguages.find(option => option[0] === value)
        if (language.value !== value) language.setChoices(known ? codeLanguages : [...codeLanguages, [value, value]], value)
        label.textContent = known?.[1] || value
        return true
      }
      language.addEventListener('change', () => {
        const pos = getPos()
        if (!editor.isEditable || typeof pos !== 'number') return
        const current = editor.state.doc.nodeAt(pos)
        if (current?.type !== node.type) return
        editor.view.dispatch(editor.state.tr.setNodeMarkup(pos, undefined, { ...current.attrs, language: language.value }))
      })
      update(node)
      return { dom, contentDOM, update, stopEvent: event => header.contains(event.target),
        ignoreMutation: mutation => mutation.type !== 'selection' && !contentDOM.contains(mutation.target) }
    }
  },
}).configure({ lowlight, defaultLanguage: 'plaintext' })

function appendToken(parent, token) {
  if (token.type === 'text') {
    parent.append(document.createTextNode(token.value))
    return
  }
  const span = document.createElement('span')
  span.classList.add(...(token.properties?.className || []))
  for (const child of token.children || []) appendToken(span, child)
  parent.append(span)
}

export function highlightCode(root) {
  for (const code of root.querySelectorAll('pre > code')) {
    const pre = code.parentElement
    if (!pre.querySelector(':scope > .code-copy')) pre.append(copyCodeButton(() => code.textContent))
    const language = [...code.classList].find(name => name.startsWith('language-'))?.slice(9)
    if (!language || !lowlight.registered(language)) continue
    const highlighted = lowlight.highlight(language, code.textContent)
    code.replaceChildren()
    for (const token of highlighted.children) appendToken(code, token)
  }
}
