import { t, locale } from './i18n.js'
import { closeDrawerPane, openDrawerPane } from './page-drawer.js'
import { api, button, element as e, field, form, run, userName } from './dom.js'

const dateFormat = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })

function dateLabel(created) {
  const date = new Date(created * 1000)
  return e('time', { datetime: date.toISOString() }, dateFormat.format(date))
}

function commentAuthor({ Name, Created, suspended }) {
  return e('div', { class: 'comment-author' }, e('strong', {}, userName(Name, suspended)), dateLabel(Created))
}

export function showCommentsPanel({ page, user, controller, host, comments, onComments, locate, refresh, commentID }) {
  const canComment = page.abilities?.includes('comment')
  const editor = controller?.editor
  let { anchor, quote } = (commentID ? { anchor: '', quote: '' } : controller?.commentSelection?.()) ?? {
    anchor: controller?.selectionAnchor?.() || '',
    quote: editor ? editor.state.doc.textBetween(editor.state.selection.from, editor.state.selection.to, ' ') : '',
  }
  let selectedID = Number(commentID) || 0
  let showResolved = Boolean(comments.find(item => item.ID === selectedID)?.Resolved)
  let all = comments
  let updatedByMutation = false
  let requestTail = Promise.resolve()
  const replyForms = new Map()

  const filters = [false, true].map(resolved => button('', () => {
    showResolved = resolved
    render()
  }))
  const threads = e('div', { class: 'comment-threads', role: 'region', 'aria-label': t('评论列表'), tabindex: 0 })
  const attachment = e('blockquote', { class: 'comment-quote comment-attachment', hidden: !quote }, quote)
  const composer = form(async ({ body }) => {
    await mutate({ body, quote, anchor })
    composer.reset()
    attachment.hidden = true
    anchor = ''
    quote = ''
    showResolved = false
    render()
  }, [attachment, field(t('评论内容'), e('textarea', {
    name: 'body', rows: 2, required: true, placeholder: t('写一条评论'),
  }))], t('发送评论'))
  composer.classList.add('comment-composer')

  const modal = openDrawerPane(host, 'page-comments', t('评论'), e('div', { class: 'comment-panel-body' },
    e('div', { class: 'comment-filters', role: 'group', 'aria-label': t('评论状态') }, filters),
    threads, canComment ? composer : null))
  modal.classList.add('comment-panel')
  modal.querySelector('.dialog-content').removeAttribute('tabindex')
  modal.focusThread = focusThread
  modal.setSelection = selection => {
    anchor = selection.anchor
    quote = selection.quote
    attachment.textContent = quote
    attachment.hidden = !quote
  }
  render()
  if (selectedID) revealThread()
  if (refresh) run(async () => {
    const latest = await refresh()
    if (updatedByMutation || !modal.isConnected) return
    all = latest
    onComments(all)
    if (selectedID && !threads.querySelector(`[data-comment-id="${selectedID}"]`)) focusThread(selectedID)
    else render()
  })
  return modal

  function revealThread() {
    const thread = threads.querySelector(`[data-comment-id="${selectedID}"]`)
    thread?.focus({ preventScroll: true })
    thread?.scrollIntoView({ block: 'nearest' })
  }

  function focusThread(id) {
    selectedID = Number(id) || 0
    const selected = all.find(item => item.ID === selectedID)
    if (selected) showResolved = selected.Resolved
    render()
    revealThread()
  }

  async function mutate(body) {
    const request = requestTail.then(() => api(`/api/pages/${page.id}/comments`, { method: 'POST', body }))
    requestTail = request.catch(() => {})
    all = await request
    updatedByMutation = true
    onComments(all)
  }

  function showReply(comment) {
    let editor = replyForms.get(comment.ID)
    if (!editor) {
      const textarea = e('textarea', { name: 'body', rows: 2, required: true })
      const finish = () => {
        const restoreFocus = editor.contains(document.activeElement)
        replyForms.delete(comment.ID)
        render()
        if (restoreFocus) threads.querySelector(`[data-comment-id="${comment.ID}"] [data-comment-action="reply"]`)?.focus()
      }
      const cancel = button(t('取消'), () => { if (!editor.dataset.busy) finish() })
      editor = form(async ({ body }) => {
        cancel.disabled = textarea.readOnly = true
        try {
          await mutate({ body, replyTo: comment.ID })
          finish()
        } finally { cancel.disabled = textarea.readOnly = false }
      }, [field(t('回复内容'), textarea)], t('发送回复'))
      editor.classList.add('comment-reply-form')
      editor.setAttribute('aria-label', t`回复${comment.Name}的评论`)
      const send = editor.querySelector('[type=submit]')
      editor.append(e('div', { class: 'actions end-actions' }, cancel, send))
      replyForms.set(comment.ID, editor)
      threads.querySelector(`[data-comment-id="${comment.ID}"]`)?.append(editor)
    }
    editor.elements.body.focus()
  }

  function threadView(comment, replies) {
    const jump = comment.Anchor && locate ? button(t('定位'), async () => {
      if (await locate(comment)) closeDrawerPane(modal)
    }, { class: 'comment-locate', 'data-comment-action': 'locate' }) : null
    const canResolve = canComment && (page.writable || comment.User === user.id)
    return e('article', {
      class: comment.ID === selectedID ? 'comment-thread comment-thread-focused' : 'comment-thread',
      'data-comment-id': comment.ID, tabindex: -1,
    },
      e('header', { class: 'comment-thread-header' }, commentAuthor(comment), jump),
      comment.Quote ? e('blockquote', { class: 'comment-quote' }, comment.Quote) : null,
      e('p', { class: 'comment-message' }, comment.Body),
      replies?.length ? e('ul', { class: 'comment-replies' }, replies.map(reply =>
        e('li', {}, commentAuthor(reply), e('p', { class: 'comment-message' }, reply.Body)))) : null,
      e('footer', { class: 'comment-thread-actions' },
        canComment ? button(t('回复'), () => showReply(comment), { 'data-comment-action': 'reply' }) : null,
        canResolve ? button(comment.Resolved ? t('重新打开') : t('标记解决'), async () => {
          await mutate({ id: comment.ID, resolved: !comment.Resolved })
          render()
        }, { 'data-comment-action': 'resolve' }) : null), replyForms.get(comment.ID))
  }

  function render() {
    const roots = []
    const replies = new Map()
    for (const comment of all) {
      if (!comment.ReplyTo) {
        roots.push(comment)
      } else {
        const group = replies.get(comment.ReplyTo) || []
        group.push(comment)
        replies.set(comment.ReplyTo, group)
      }
    }
    const resolvedCount = roots.filter(comment => comment.Resolved).length
    filters[0].textContent = t`未解决 ${roots.length - resolvedCount}`
    filters[1].textContent = t`已解决 ${resolvedCount}`
    filters[0].setAttribute('aria-pressed', String(!showResolved))
    filters[1].setAttribute('aria-pressed', String(showResolved))

    const visible = roots.filter(comment => comment.Resolved === showResolved)
    const emptyMessage = showResolved ? t('暂无已解决的评论') : t('暂无未解决的评论')
    const focused = document.activeElement
    const focusedThread = threads.contains(focused) ? focused.closest('.comment-thread') : null
    const action = focusedThread && focused.dataset.commentAction
    const threadID = focusedThread?.dataset.commentId
    threads.replaceChildren(...(visible.length ? visible.map(comment => threadView(comment, replies.get(comment.ID))) :
      [e('p', { class: 'comment-empty' }, emptyMessage)]))
    if (threadID) {
      const replacement = threads.querySelector(`[data-comment-id="${threadID}"]`)
      const nextFocus = (focused.isConnected && focused) || (action ? replacement?.querySelector(`[data-comment-action="${action}"]`) : replacement)
        || filters[Number(showResolved)]
      nextFocus.focus({ preventScroll: true })
    }
  }
}
