import { api, button, dialog, element as e, field, form, htmlView, input, notice } from './dom.js'
import { editorToolbar, mountEditor } from './editor.js'
import { renderReviewDiff } from './history.js'
import { select } from './select.js'
import './page-review.css'

const reviewPath = page => `/api/pages/${page.id}/review`
const formatDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })
const eventNames = { comment: '审阅意见', submit: '提交审阅', withdraw: '撤回送审', return: '退回修改', publish: '批准并发布', transfer: '转交草稿' }

export function editReviewPolicy(page, afterChange) {
  const enabled = !page.reviewEnabled
  const label = enabled ? '启用审阅发布' : '关闭审阅发布'
  const modal = dialog(label, [
    e('p', {}, enabled ? '当前页面将作为正式版，后续内容通过共享草稿提交审阅。' : '此页面将恢复直接编辑。'),
    e('div', { class: 'actions end-actions' }, button('取消', () => modal.close()), button(label, async () => {
      await api(reviewPath(page), { method: 'PUT', body: { enabled } })
      modal.close()
      await afterChange()
    }, { class: 'primary' })),
  ])
  return modal
}

export function publishedReviewBanner(page, user, options) {
  if (!page.reviewEnabled) return null
  const status = e('p', {}, e('strong', {}, `正式版 V${page.revision}`))
  if (!page.writable) return e('section', { class: 'review-banner', 'aria-label': '发布状态' }, status)
  let lastPublished
  const record = button('上次审阅记录', () => showPublishedReview(lastPublished), { hidden: true })
  const open = button('草稿', () => showPageReview(page, user, { ...options, create: true, onState: update }), {
    'aria-haspopup': 'dialog',
  })
  function update(state) {
    lastPublished = state.lastPublished
    record.hidden = !lastPublished
    open.disabled = state.hasDraft && !state.draft && !state.transfer
    if (state.transfer) {
      open.textContent = '转交草稿'
      return
    }
    if (open.disabled) {
      open.textContent = '草稿协作中'
      return
    }
    open.textContent = state.draft?.canReview ? '开始审阅' : state.hasDraft ? '打开草稿' : '创建草稿'
  }
  void api(reviewPath(page)).then(update).catch(() => {})
  return e('section', { class: 'review-banner', 'aria-label': '发布状态' }, status, e('div', { class: 'actions' }, record, open))
}

export function showPublishedReview(draft) {
  if (draft) return dialog('已发布的审阅记录', [
    e('p', {}, `作者 ${draft.author.name} · 审阅人 ${draft.reviewer?.name ?? ''}`),
    reviewFeedback(draft, { html: '' }),
  ])
}

function reviewForm(action, fields, submit) {
  const error = e('p', { role: 'alert', class: 'review-error', hidden: true })
  return form(async values => {
    error.hidden = true
    try { await action(values) } catch (failure) {
      error.textContent = failure.message
      error.hidden = false
    }
  }, [...fields, error], submit)
}

function personForm(label, people, action, { note = false, memberLabel = '协作者' } = {}) {
  if (!people.length) return notice('没有符合条件的成员')
  const member = select('user', [['', '请选择成员'], ...people.map(person => [person.id, person.name])], { 'aria-label': '选择成员' })
  const modal = dialog(label, reviewForm(async values => {
    if (!values.user) throw new Error('请选择成员')
    await action({ user: Number(values.user), note: values.note ?? '' })
    modal.close()
  }, [field(note ? '审阅人' : memberLabel, member),
    note ? field('修改说明', e('textarea', { name: 'note', rows: 3, maxlength: 2000 })) : null], label))
  return modal
}

function feedbackForm(action) {
  const modal = dialog('退回修改', reviewForm(async ({ reason }) => {
    if (!reason.trim()) throw new Error('请输入退回原因')
    await action({ note: reason })
    modal.close()
  }, [field('退回原因', e('textarea', { name: 'reason', required: true, rows: 4, maxlength: 2000 }))], '退回修改'))
  return modal
}

function reviewFeedback(draft, version, comment, locate) {
  const events = draft.comments ?? []
  const sections = [...htmlView(version.html).children].map((node, index) =>
    `${index + 1} · ${node.textContent.trim().replace(/\s+/g, ' ').slice(0, 80)}`)
  const anchor = e('select', { name: 'section', 'aria-label': '评论位置' },
    e('option', { value: '' }, '整份文档'), sections.map(section => e('option', { value: section }, section)))
  function quote(section) {
    if (!section) return null
    const index = sections.indexOf(section)
    return e('blockquote', {}, locate && index >= 0
      ? button(section, () => locate(index), { title: '查看对应段落' })
      : section)
  }
  return e('section', { class: 'review-feedback', 'aria-label': '审阅记录' },
    e('h3', {}, '审阅记录'),
    events.length ? e('ul', {}, events.map(event => e('li', {},
      e('p', {}, e('strong', {}, event.author.name), ' · ', eventNames[event.kind] ?? event.kind, event.recipient ? '给' + event.recipient.name : event.reviewer ? '给' + event.reviewer.name : '', ' · ',
        formatDate.format(event.created * 1000)),
      quote(event.section),
      event.text ? e('p', { class: 'review-feedback-message' }, event.text) : null))) : e('p', {}, '暂无审阅意见'),
    draft.canComment ? reviewForm(async ({ text, section }) => {
      if (!text.trim()) throw new Error('请输入审阅意见')
      await comment({ section, text })
    }, [field('评论位置', anchor), field('审阅意见', e('textarea', { name: 'text', required: true, rows: 2, maxlength: 4000 }))], '添加意见') : null)
}

export async function showPageReview(page, user, { create = false, afterChange, renderContent, onState = () => {} } = {}) {
  const path = reviewPath(page)
  const draftPath = `${path}/draft`
  let state = await api(path)
  if (!state.enabled) throw new Error('此页面已关闭审阅发布')
  if (!state.hasDraft && state.canCreate && create) state = await api(draftPath, { method: 'POST' })
  onState(state)
  const surface = e('div', { class: 'review-workflow' }, e('p', {}, '正在加载草稿…'))
  const modal = dialog('页面审阅', surface)
  modal.classList.add('review-dialog')
  let controller, version, pending, busy = false
  let tab = state.draft?.canEdit ? 'draft' : 'diff'
  modal.addEventListener('close', () => {
    const editing = controller
    if (editing?.sourceState()?.pending) {
      void editing.flush().catch(error => notice(error.message)).finally(() => editing.close())
    } else editing?.close()
  }, { once: true })

  async function refresh() {
    const local = controller?.sourceState()
    if (local?.pending && local.writable) await controller.flush()
    state = await api(path)
    onState(state)
    await render()
  }

  async function perform(action, details = {}) {
    if (busy || !state.draft) return
    busy = true
    try {
      if (controller?.sourceState()?.pending || controller && action === 'submit') version = await controller.flush()
      state = await api(`${path}/actions`, { method: 'POST', body: {
        action, draftId: state.draft.id, revision: version.revision, ...details,
      } })
      onState(state)
      if (action === 'publish') {
        modal.close()
        notice('正式版已发布')
        await afterChange?.()
        return
      }
      if (action === 'return' || action === 'withdraw') tab = state.draft?.canEdit ? 'draft' : 'diff'
      if (action === 'submit') tab = 'diff'
      await render()
    } catch (error) {
      if (error.status === 409) {
        await refresh()
        error.message += '。请检查最新草稿后重试'
      }
      throw error
    } finally {
      busy = false
    }
  }

  async function changeTab(next) {
    if (tab === next) return
    if (controller?.sourceState()?.pending) await controller.flush()
    tab = next
    await render()
  }

  async function render() {
    const token = Symbol()
    pending = token
    controller?.close()
    controller = undefined
    const draft = state.draft
    const transfer = state.transfer
    const transferAction = transfer ? button('转交草稿', () => personForm('转交草稿', transfer.candidates, async ({ user }) => {
      state = await api(`${path}/actions`, { method: 'POST', body: {
        action: 'transfer', user, draftId: transfer.draftId, revision: transfer.revision,
      } })
      onState(state)
      await render()
    }, { memberLabel: '新负责人' })) : null
    if (!draft) {
      surface.replaceChildren(e('p', {}, transfer ? '原作者已无本页编辑权限，请选择一位有编辑权限的成员接手草稿。' : state.hasDraft ? '当前草稿开放给已加入协作的成员和指定审阅人。' : '当前没有待审阅的草稿。'),
        transferAction ?? button('关闭', () => modal.close()))
      return
    }
    if (tab === 'draft' && !draft.canEdit) tab = 'diff'
    const isEditing = tab === 'draft'
    const view = isEditing
      ? await api(`${draftPath}?draftId=${draft.id}`)
      : await api(`${path}/compare?draftId=${draft.id}`)
    if (!modal.open || pending !== token) return
    version = isEditing ? view : view.after
    const people = state.candidates ?? []
    const participants = new Set([draft.author.id, ...(draft.participants ?? []).map(person => person.id)])
    const nav = e('nav', { class: 'review-tabs', 'aria-label': '审阅视图' },
      draft.canEdit ? button('编辑草稿', () => changeTab('draft'), { 'aria-pressed': String(isEditing) }) : null,
      button('文字差异', () => changeTab('diff'), { 'aria-pressed': String(tab === 'diff') }),
      button('页面预览', () => changeTab('preview'), { 'aria-pressed': String(tab === 'preview') }),
      button('刷新状态', refresh))
    const controls = e('div', { class: 'actions end-actions review-controls' }, transferAction,
      draft.canInvite ? button('邀请协作', () => personForm('邀请协作', people.filter(person => !participants.has(person.id)), details => perform('invite', details))) : null,
      draft.canWithdraw ? button('撤回送审', () => perform('withdraw')) : null,
      draft.canSubmit ? button('提交审阅', () => personForm('提交审阅', people.filter(person => !participants.has(person.id)), details => perform('submit', details), { note: true }), { class: 'primary' }) : null,
      draft.canReview ? button('退回修改', () => feedbackForm(details => perform('return', details))) : null,
      draft.canReview ? button('批准并发布', () => perform('publish'), { class: 'primary' }) : null)
    const status = e('div', { class: 'review-status', role: 'status' },
      e('strong', {}, draft.state === 'pending' ? '待审阅' : '共享草稿'),
      `基于正式版 V${draft.baseRevision} · 作者 ${draft.author.name}`,
      draft.reviewer ? ` · 审阅人 ${draft.reviewer.name}` : null,
      draft.participants?.length ? ` · 协作者 ${draft.participants.map(person => person.name).join('、')}` : null,
      draft.note ? e('p', {}, draft.note) : null)
    const feedback = reviewFeedback(draft, version, details => perform('comment', details), async index => {
      await changeTab('preview')
      const target = surface.querySelector('.review-preview > section:last-child .prose')?.children[index]
      if (target) {
        target.tabIndex = -1
        target.focus({ preventScroll: true })
        target.scrollIntoView({ block: 'center', behavior: 'smooth' })
      }
    })
    let body
    if (isEditing) {
      const title = input('title', { value: version.title, 'aria-label': '草稿标题' })
      const editorHost = e('div', { class: 'review-editor-host', 'data-page': page.id })
      const editorStatus = e('p', { class: 'review-save-status', role: 'status' }, '已保存')
      body = e('section', { class: 'review-editor', 'aria-label': '草稿编辑器' }, title, editorStatus, editorHost)
      surface.replaceChildren(status, nav, body, controls, feedback)
      controller = mountEditor({ host: editorHost, title, page: version, user,
        draft: { id: draft.id, path: `${draftPath}?draftId=${draft.id}`, attachments: `${draftPath}/files?draftId=${draft.id}` },
        status: text => { editorStatus.textContent = text },
        onPage: remote => {
          if (!remote.writable && version.writable) queueMicrotask(() => refresh().catch(error => notice(error.message)))
          version = remote
        },
        onRestore: () => queueMicrotask(() => refresh().catch(error => notice(error.message))),
      })
      editorHost.before(editorToolbar(controller, page.id))
    } else {
      body = tab === 'preview' ? e('div', { class: 'review-preview' },
        e('section', {}, e('h3', {}, `正式版 V${draft.baseRevision}`), renderContent(view.before.html)),
        e('section', {}, e('h3', {}, '草稿预览'), renderContent(view.after.html)))
        : renderReviewDiff(view.before, view.after)
      surface.replaceChildren(status, nav, body, controls, feedback)
    }
  }

  try {
    await render()
  } catch (error) {
    surface.replaceChildren(e('p', { role: 'alert' }, error.message), button('刷新状态', refresh))
  }
  return modal
}
