// The revision alone cannot distinguish two attempts on the same base
// after a successful PUT loses its response.
function pageSaveToken() {
  try {
    const bytes = crypto.getRandomValues(new Uint8Array(16))
    return '3.' + Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  } catch {
    // Without a fresh token still upload gzip, but require a full reply.
  }
}

export async function compressPageSave(body) {
  try {
    // A JSON decoder can replace lone surrogates. In that case keep the
    // complete server response instead of reusing the local strings.
    if ([body.html, body.body, body.title].some(value => /[\uD800-\uDFFF]/u.test(value))) return
    const plain = new Blob([JSON.stringify(body)])
    const stream = plain.stream().pipeThrough(new CompressionStream('gzip'))
    const compressed = await new Response(stream).blob()
    if (compressed.size < plain.size) return { blob: compressed, token: pageSaveToken() }
  } catch {
    // Local encoding failed before fetch. Send the original JSON once.
  }
}

// A gzip-capable older server can ignore the acknowledgment request and
// return a full page. Only an explicit confirmation permits reusing fields.
export function savedPage(reply, submitted, page, token) {
  const { saveAck, submittedContent, submittedBodyAndState, ...saved } = reply
  if (saved.id !== page.id || saved.epoch !== submitted.epoch || saved.htmlBase !== page.htmlBase ||
      (saved.revision !== submitted.revision && saved.revision !== submitted.revision + 1) ||
      typeof saved.title !== 'string' || typeof saved.writable !== 'boolean') {
    throw new Error('Invalid page save metadata')
  }
  // Account language can change in another tab. Even legacy full replies
  // may normalize an empty title to any of the server's supported defaults.
  const blank = /^\p{White_Space}*$/u.test(submitted.title)
  if (blank ? !['未命名页面', '未命名頁面', 'Untitled page'].includes(saved.title) : saved.title !== submitted.title) {
    throw new Error('Unexpected saved title')
  }
  if (saved.revision === submitted.revision && (submitted.state !== page.state || saved.title !== page.title)) {
    throw new Error('Stale page save acknowledgment')
  }
  if (submittedContent === undefined && submittedBodyAndState === undefined) {
    // Full replies must echo the exact Yjs state. Check before draft removal.
    // Empty text and HTML can be omitted by the full-page JSON encoder.
    if (saveAck !== undefined || !saved.state || saved.state !== submitted.state ||
        (typeof saved.body !== 'string' && !(saved.body === undefined && submitted.body === '')) ||
        (saved.html !== undefined && typeof saved.html !== 'string')) {
      throw new Error('Incomplete saved page')
    }
    return saved
  }

  const exact = submittedContent === true && submittedBodyAndState === undefined && saved.html === undefined
  const partial = submittedBodyAndState === true && submittedContent === undefined && typeof saved.html === 'string' && saved.html
  if (!token || saveAck !== token || (!exact && !partial) ||
      saved.body !== undefined || saved.state !== undefined || !submitted.body) {
    throw new Error('Invalid page save acknowledgment')
  }
  if (exact) saved.html = submitted.html
  saved.body = submitted.body
  saved.state = submitted.state
  return saved
}
