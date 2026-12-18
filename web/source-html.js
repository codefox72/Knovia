import { marked } from 'marked'
import { t } from './i18n.js'

// A bare identifier like <T> or <user-id> is text. Never pass an unknown
// element through as HTML, even when its name looks like a placeholder.
const htmlNames = new Set(`a abbr address area article aside audio b base bdi bdo blockquote body br button
  canvas caption cite code col colgroup data datalist dd del details dfn dialog div dl dt em embed fieldset
  figcaption figure font footer form frame frameset h1 h2 h3 h4 h5 h6 head header hgroup hr html i iframe img
  input ins kbd label legend li link main map mark math menu meta meter nav noscript object ol optgroup option
  output p param picture pre progress q rp rt ruby s samp script search section select slot small source span
  strike strong style sub summary sup svg table tbody td template textarea tfoot th thead time title tr track
  u ul var video wbr`.split(/\s+/))

export function validFontColor(value) {
  return typeof value === 'string' && /^(?:#[\da-f]{3}(?:[\da-f]{3})?|[a-z]{1,24})$/i.test(value) &&
    !/^(?:inherit|initial|unset|revert|transparent|currentcolor)$/i.test(value) && CSS.supports('color', value)
}

function sourceColor(value) {
  if (validFontColor(value)) return value
  // Browsers often copy a CSS color as rgb(r, g, b). Store an equivalent
  // hex value so no style attribute is needed in the saved document.
  const rgb = /^rgb\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})\s*\)$/i.exec(value)
  if (!rgb || rgb.slice(1).some(channel => Number(channel) > 255)) return
  return '#' + rgb.slice(1).map(channel => Number(channel).toString(16).padStart(2, '0')).join('')
}

function inlineTag(raw) {
  if (/^<br[ \t]*\/?>$/i.test(raw)) return { type: 'br' }
  const name = /^<([a-z][\w-]*)>$/i.exec(raw)?.[1]
  if (name && !htmlNames.has(name.toLowerCase())) return { type: 'escape', text: raw }
  const pair = /^<(\/?)(b|strong|i|em|s|del|u|mark|sup|sub)>$/i.exec(raw)
  if (pair) return { tag: pair[2].toLowerCase(), close: Boolean(pair[1]) }
  if (/^<\/(font|span)>$/i.test(raw)) return { tag: raw.slice(2, -1).toLowerCase(), close: true, text: '</font>' }
  const font = /^<font\s+color\s*=\s*(?:"([^"]+)"|'([^']+)'|([^\s"'>]+))\s*>$/i.exec(raw)
  const span = /^<span\s+style\s*=\s*(["'])\s*color\s*:\s*([^;'"]+);?\s*\1\s*>$/i.exec(raw)
  const color = sourceColor((font?.[1] || font?.[2] || font?.[3] || span?.[2])?.trim())
  if (color) return { tag: font ? 'font' : 'span', text: `<font color="${color}">` }
}

class SourceTokenizer extends marked.Tokenizer {
  html(src) {
    // Marked normally consumes everything up to the next blank line as
    // raw HTML. Keep the body of a disclosure in the Markdown lexer.
    const details = /^ {0,3}<(details(?:[ \t]+open(?:=(?:"(?:open)?"|'(?:open)?'|open))?)?|\/details)[ \t]*>[ \t]*\n?/i.exec(src)
    if (details) {
      const close = details[1].startsWith('/')
      const text = close ? '</details>' : /open/i.test(details[1]) ? '<details open>' : '<details>'
      return { type: 'html', raw: details[0], text, disclosure: true, close }
    }
    const summary = /^ {0,3}<summary>(.*?)<\/summary>[ \t]*\n?/i.exec(src)
    if (summary) return { type: 'paragraph', raw: summary[0], summary: true, tokens: this.lexer.inline(summary[1]) }
    const rule = /^ {0,3}<hr[ \t]*\/?>[ \t]*(?:\n|$)/i.exec(src)
    if (rule) return { type: 'hr', raw: rule[0] }
    const line = /^ {0,3}(<[^>\n]+>)[ \t]*(?:\n|$)/.exec(src)
    if (line && inlineTag(line[1])) return
    return super.html(src)
  }
}

function groups(token) {
  if (token.type === 'table') return [...token.header, ...token.rows.flat()].map(cell => cell.tokens)
  if (token.items) return [token.items]
  return token.tokens ? [token.tokens] : []
}

// Marked has no source locations. Count '<' in preceding siblings' raw
// Markdown so an identical tag inside code, a quote or a list can't steal
// the location of the offending tag. Only needed on validation failure.
function tagLine(text, tokens, target) {
  let before = 0
  function find(items) {
    for (const token of items) {
      if (token === target) return true
      if (!token.raw.includes('<')) continue
      const start = before
      if (groups(token).some(find)) return true
      before = start + token.raw.split('<').length - 1
    }
    return false
  }
  find(tokens)
  return text.split('<', before + 1).join('<').split('\n').length
}

export function sourceTokens(text) {
  text = text.replace(/\r\n?/g, '\n')
  const tokens = marked.lexer(text, { ...marked.defaults, tokenizer: new SourceTokenizer() })
  function invalid(token, unpaired = false) {
    const line = tagLine(text, tokens, token)
    if (token.needsSummary) throw new Error(t`第 ${line} 行的 <details> 需要以 <summary>标题</summary> 开头。`)
    const tag = token.raw.trimStart().match(/^<\/?[\w-]+|^<!--/)?.[0] ?? '<'
    const label = tag === '<!--' ? '<!-- … -->' : tag + '>'
    throw new Error(unpaired
      ? t`第 ${line} 行的 ${label} 未正确配对。请检查开始和结束标签。`
      : t`第 ${line} 行的 HTML 标签 ${label} 或其属性不受支持。要显示原文，请用反引号包裹。`)
  }
  function validate(items) {
    const stack = []
    for (const [index, token] of items.entries()) {
      const parent = stack.at(-1)
      if (token.type === 'space') continue
      if (parent?.needsSummary && !token.summary) invalid(parent, true)
      if (token.summary) {
        if (!parent?.needsSummary) invalid(token, true)
        parent.needsSummary = false
      }
      if (token.type !== 'html') {
        // In a one-line disclosure Marked puts the closing tag at the end
        // of the body paragraph. Move only actual tags, never code or text.
        if (parent?.disclosure && token.type === 'paragraph' && !token.summary) {
          while (token.tokens.at(-1)?.type === 'html' && /^<\/details>$/i.test(token.tokens.at(-1).raw)) {
            const end = token.tokens.pop()
            token.raw = token.raw.slice(0, token.raw.lastIndexOf(end.raw))
            items.splice(index + 1, 0, { ...end, disclosure: true, close: true, text: '</details>' })
          }
        }
        for (const children of groups(token)) validate(children)
        continue
      }
      // The exporter uses this comment to keep adjacent lists separate.
      if (token.raw.trim() === '<!--THE END-->') continue
      if (token.disclosure) {
        token.tag = 'details'
        token.needsSummary = !token.close
      } else {
        const tag = inlineTag(token.raw)
        if (!tag || token.block) invalid(token)
        Object.assign(token, tag)
        if (token.type !== 'html') continue
      }
      if (!token.close) stack.push(token)
      else if (stack.pop()?.tag !== token.tag) invalid(token, true)
    }
    if (stack.length) invalid(stack.at(-1), true)
  }
  validate(tokens)
  return tokens
}
