import { t } from './i18n.js'
import CodeBlockLowlight from '@tiptap/extension-code-block-lowlight'
import { common, createLowlight } from 'lowlight'
import { element } from './dom.js'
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

export const highlightedCode = CodeBlockLowlight.extend({
  addNodeView() {
    return ({ node, editor, getPos }) => {
      const contentDOM = element('code')
      const language = select('language', codeLanguages, { 'aria-label': t('代码语言') })
      language.classList.add('code-language-select')
      const label = element('span', { class: 'code-language-label' })
      const dom = element('section', { class: 'code-block-view' },
        element('header', { class: 'code-block-header', contenteditable: 'false' }, label, language),
        element('pre', {}, contentDOM))
      function update(current) {
        if (current.type !== node.type) return false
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
      return { dom, contentDOM, update, stopEvent: event => language.contains(event.target),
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
    const language = [...code.classList].find(name => name.startsWith('language-'))?.slice(9)
    if (!language || !lowlight.registered(language)) continue
    const highlighted = lowlight.highlight(language, code.textContent)
    code.replaceChildren()
    for (const token of highlighted.children) appendToken(code, token)
  }
}
