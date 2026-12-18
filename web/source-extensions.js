import { Mark, Node } from '@tiptap/core'
import { validFontColor } from './source-html.js'

const fontColor = Mark.create({
  name: 'fontColor',
  addAttributes() { return { color: { default: null } } },
  parseHTML() {
    return [{ tag: 'font[color]', getAttrs: node => validFontColor(node.getAttribute('color')) ? {} : false }]
  },
  renderHTML({ mark }) {
    const { color } = mark.attrs
    return validFontColor(color) ? ['font', { color }, 0] : ['span', 0]
  },
})

function simpleMark(name, tag) {
  return Mark.create({
    name,
    parseHTML: () => [{ tag: tag === 'sup' ? 'sup:not([data-footnote])' : tag }],
    renderHTML: () => [tag, 0],
  })
}

const detailsSummary = Node.create({
  name: 'detailsSummary',
  content: 'inline*',
  defining: true,
  parseHTML: () => [{ tag: 'summary' }],
  renderHTML: () => ['summary', 0],
})

const details = Node.create({
  name: 'details',
  group: 'block',
  content: 'detailsSummary block*',
  defining: true,
  isolating: true,
  addAttributes() {
    return { open: { default: false, parseHTML: node => node.hasAttribute('open') } }
  },
  parseHTML: () => [{ tag: 'details' }],
  renderHTML: ({ node }) => ['details', node.attrs.open ? { open: '' } : {}, 0],
  addNodeView() {
    return ({ node }) => {
      const dom = document.createElement('details')
      dom.open = node.attrs.open
      // Expanding a section while reading must not edit the shared page.
      return { dom, contentDOM: dom, ignoreMutation: change =>
        change.type === 'attributes' && change.target === dom && change.attributeName === 'open' }
    }
  },
})

export const sourceExtensions = [
  fontColor, simpleMark('highlight', 'mark'), simpleMark('superscript', 'sup'),
  simpleMark('subscript', 'sub'), detailsSummary, details,
]
