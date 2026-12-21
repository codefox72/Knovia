import { t } from './i18n.js'
import DOMPurify from 'dompurify'
import { marked } from 'marked'
import { DOMParser, Fragment } from '@tiptap/pm/model'
import { Transform } from '@tiptap/pm/transform'
import { withoutBlockIDs } from './editor-block-ids.js'
import { sourceTokens } from './source-html.js'

const blocks = new Set(['heading', 'list', 'blockquote', 'code', 'table', 'hr'])
const marks = new Set(['strong', 'em', 'del', 'codespan', 'image'])

export function markdownSlice(text, context, force = false) {
  if (!text.trim() || context.parent.type.spec.code) return undefined
  const tokens = marked.lexer(text)
  if (!force) {
    let formatted = false
    marked.walkTokens(tokens, token => {
      if (blocks.has(token.type) || marks.has(token.type) ||
          (token.type === 'link' && /^[\[<]/.test(token.raw))) formatted = true
    })
    if (!formatted) return undefined
  }
  return DOMParser.fromSchema(context.doc.type.schema).parseSlice(markdownFragment(tokens), { context })
}

export function markdownDocument(text, schema) {
  const tokens = sourceTokens(text)
  const doc = DOMParser.fromSchema(schema).parse(markdownFragment(tokens, { renderer: sourceRenderer }))
  // The collaboration format stores marks on text only. Keep a break inside
  // a colored or emphasized run identical to the copy we get back on save.
  const normalized = new Transform(doc)
  doc.descendants((node, pos) => {
    if (node.type === schema.nodes.hardBreak && node.marks.length) normalized.setNodeMarkup(pos, null, null, [])
  })
  const parsed = normalized.doc
  const paragraph = schema.nodes.paragraph
  // Tiptap inserts an empty paragraph after a final non-paragraph block for the caret.
  if (paragraph && parsed.lastChild?.type !== paragraph) {
    return parsed.copy(parsed.content.append(Fragment.from(paragraph.create())))
  }
  return parsed
}

export function sourceProjection(document, markdown) {
  const plain = withoutBlockIDs(document)
  if (plain.eq(markdown)) return { document, markdown }
  const blocks = orderedBlocks(plain.children, markdown.children)
  return blocks.some(position => position !== undefined) ? { document, markdown, blocks } : undefined
}

function orderedBlocks(before, after) {
  const originals = uniqueBlocks(before.map(blockKey))
  const keys = after.map(blockKey)
  const projected = uniqueBlocks(keys)
  const positions = keys.map((key, index) => projected.get(key) === index ? originals.get(key) : undefined)
  const later = []
  let earliest = before.length
  for (let index = positions.length - 1; index >= 0; index--) {
    later[index] = earliest
    if (positions[index] !== undefined) earliest = Math.min(earliest, positions[index])
  }
  let latest = -1
  // Only identical, unique blocks in the same order can identify safe replacements.
  return positions.map((position, index) => {
    if (position === undefined) return undefined
    const ordered = position > latest && position < later[index]
    latest = Math.max(latest, position)
    return ordered ? position : undefined
  })
}

const blockKey = node => JSON.stringify(node.toJSON())

function uniqueBlocks(keys) {
  const positions = new Map()
  keys.forEach((key, index) => positions.set(key, positions.has(key) ? undefined : index))
  return positions
}

export function applySourceEdit({ document, markdown, blocks }, edited) {
  if (!blocks) return edited
  const changes = changedBlocks(markdown.children, edited.children)
  if (!changes.length) return document
  const children = []
  let cursor = 0
  for (const { from, to, replacement } of changes) {
    const [left, right] = sourceRange(blocks, document.childCount, from, to)
    children.push(...document.children.slice(cursor, left), ...replacement)
    cursor = right
  }
  children.push(...document.children.slice(cursor))
  return document.type.createChecked(document.attrs, Fragment.fromArray(children))
}

function changedBlocks(before, after) {
  let from = 0
  while (from < before.length && from < after.length && before[from].eq(after[from])) from++
  let to = before.length
  let end = after.length
  while (to > from && end > from && before[to - 1].eq(after[end - 1])) { to--; end-- }
  if (from === to && from === end) return []

  const middle = orderedBlocks(before.slice(from, to), after.slice(from, end))
  middle.push(to - from)
  const changes = []
  let previous = from
  let next = from
  middle.forEach((position, index) => {
    if (position === undefined) return
    const oldIndex = from + position
    const newIndex = from + index
    if (oldIndex > previous || newIndex > next) {
      changes.push({ from: previous, to: oldIndex, replacement: after.slice(next, newIndex) })
    }
    previous = oldIndex + 1
    next = newIndex + 1
  })
  return changes
}

function sourceRange(blocks, length, from, to) {
  if (from < to) {
    const left = blocks[from]
    if (left !== undefined && blocks.slice(from, to).every((position, index) => position === left + index)) {
      return [left, left + to - from]
    }
  } else {
    const previous = from === 0 ? -1 : blocks[from - 1]
    const next = from === blocks.length ? length : blocks[from]
    if (previous !== undefined && next === previous + 1) return [next, next]
  }
  throw new Error(t('此处包含 Markdown 无法完整保留的内容，请在正文编辑模式修改。'))
}

const sourceRenderer = new marked.Renderer()
sourceRenderer.paragraph = function (token) {
  if (token.summary) return `<summary>${this.parser.parseInline(token.tokens)}</summary>\n`
  return marked.Renderer.prototype.paragraph.call(this, token)
}
sourceRenderer.code = ({ text, lang }) => {
  const pre = document.createElement('pre')
  const code = document.createElement('code')
  const language = lang?.match(/\S+/)?.[0]
  if (language) code.className = `language-${language}`
  // Marked's HTML renderer adds a newline to code without one at the end.
  code.textContent = text
  pre.append(code)
  return pre.outerHTML + '\n'
}

function markdownFragment(tokens, options) {
  const fragment = DOMPurify.sanitize(marked.parser(tokens, options), {
    RETURN_DOM_FRAGMENT: true,
    USE_PROFILES: { html: true },
  })
  for (const link of fragment.querySelectorAll('a[href]:empty')) {
    const target = /^\/\?page=([1-9][0-9]*)$/.exec(link.getAttribute('href'))
    if (target) {
      const reference = document.createElement('span')
      reference.dataset.pageRef = target[1]
      link.replaceWith(reference)
    }
  }
  for (const list of fragment.querySelectorAll('ul')) {
    const items = [...list.children]
    const checkboxes = items.map(item => item.querySelector(':scope > input[type="checkbox"], :scope > p > input[type="checkbox"]'))
    if (!checkboxes.some(Boolean)) continue
    let group
    let groupIsTask
    for (const [index, item] of items.entries()) {
      const checkbox = checkboxes[index]
      if (!group || groupIsTask !== Boolean(checkbox)) {
        group = list.cloneNode(false)
        groupIsTask = Boolean(checkbox)
        if (groupIsTask) group.dataset.type = 'taskList'
        list.before(group)
      }
      if (checkbox) {
        item.dataset.type = 'taskItem'
        item.dataset.checked = String(checkbox.checked)
        checkbox.remove()
      }
      group.append(item)
    }
    list.remove()
  }
  return fragment
}
