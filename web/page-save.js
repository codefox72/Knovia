import { t } from './i18n.js'

export async function compressPageSave(body) {
  try {
    // A JSON decoder can replace lone surrogates. In that case keep the
    // complete server response instead of reusing the local strings.
    if (/[\uD800-\uDFFF]/u.test(body.html) || /[\uD800-\uDFFF]/u.test(body.body)) return
    const plain = new Blob([JSON.stringify(body)])
    const stream = plain.stream().pipeThrough(new CompressionStream('gzip'))
    const compressed = await new Response(stream).blob()
    if (compressed.size < plain.size) return compressed
  } catch {
    // Local encoding failed before fetch. Send the original JSON once.
  }
}

// A gzip-capable older server can ignore the acknowledgment request and
// return a full page. Only an explicit confirmation permits reusing fields.
export function savedPage(reply, submitted, page) {
  const { submittedContent, submittedBodyAndState, ...saved } = reply
  if (saved.id !== page.id || saved.epoch !== submitted.epoch || saved.htmlBase !== page.htmlBase ||
      (saved.revision !== submitted.revision && saved.revision !== submitted.revision + 1) ||
      typeof saved.title !== 'string' || typeof saved.writable !== 'boolean') {
    throw new Error('Invalid page save metadata')
  }
  // The previous PUT's reply has this request's base revision. Only a
  // genuine no-op can keep that revision, including a normalized blank title.
  if (saved.revision === submitted.revision) {
    const title = /^\p{White_Space}*$/u.test(submitted.title) ? t('未命名页面') : submitted.title
    if (submitted.state !== page.state || title !== page.title || saved.title !== page.title) {
      throw new Error('Stale page save acknowledgment')
    }
  }
  if (submittedContent === undefined && submittedBodyAndState === undefined) {
    // Full replies must echo the exact Yjs state. Check before draft removal.
    // Empty text and HTML can be omitted by the full-page JSON encoder.
    if (!saved.state || saved.state !== submitted.state ||
        (typeof saved.body !== 'string' && !(saved.body === undefined && submitted.body === '')) ||
        (saved.html !== undefined && typeof saved.html !== 'string')) {
      throw new Error('Incomplete saved page')
    }
    return saved
  }

  const exact = submittedContent === true && submittedBodyAndState === undefined && saved.html === undefined
  const partial = submittedBodyAndState === true && submittedContent === undefined && typeof saved.html === 'string' && saved.html
  if ((!exact && !partial) || saved.body !== undefined || saved.state !== undefined || !submitted.body) {
    throw new Error('Invalid page save acknowledgment')
  }
  if (exact) saved.html = submitted.html
  saved.body = submitted.body
  saved.state = submitted.state
  return saved
}
