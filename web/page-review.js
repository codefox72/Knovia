import { api, button, dialog, element as e, field, form, htmlView, iconButton, input, notice } from './dom.js'
import { editorToolbar, mountEditor } from './editor.js'
import { renderReviewDiff } from './history.js'
import { icon } from './icons.js'
import { select } from './select.js'
import './page-review.css'

const reviewPath = page => `/api/pages/${page.id}/review`
const formatDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })
const eventNames = { comment: '审阅意见', submit: '提交审阅', withdraw: '撤回送审', return: '退回修改', publish: '批准并发布', transfer: '转交草稿' }

export function editReviewPolicy(page, afterChange, enabled = !page.reviewEnabled) {
  if (enabled) {
    const label = page.reviewEnabled ? '设置审阅人' : '启用审阅发布'
    return personForm(label, () => api(reviewPath(page) + '/settings'), async ({ user }) => {
      await api(reviewPath(page), { method: 'PUT', body: { enabled: true, reviewer: user } })
      await afterChange()
    }, {
      memberLabel: '页面审阅人', emptyMessage: '当前没有具备本页编辑权限的成员。',
      description: page.reviewEnabled
        ? '设置会在下次提交审阅时生效。已经送审的草稿由本次指定的审阅人处理。'
        : '有本页编辑权限的成员可以协作编写草稿。每次送审都会交给此人，批准后才更新正式版。',
    })
  }
  const label = '关闭审阅发布'
  const modal = dialog(label, [
    e('p', {}, '此页面将恢复直接编辑。'),
    e('div', { class: 'actions end-actions' }, button('取消', () => modal.close()), button(label, async () => {
      await api(reviewPath(page), { method: 'PUT', body: { enabled: false } })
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
    if (state.transfer) {
      open.textContent = '转交草稿'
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

function loadedReviewDialog(label, content) {
  const body = e('div')
  const modal = dialog(label, body)
  async function load() {
    body.replaceChildren(e('p', { role: 'status' }, '正在加载…'))
    try {
      const view = await content(modal, load)
      if (modal.open) body.replaceChildren(view)
    } catch (error) {
      if (modal.open) body.replaceChildren(e('p', { role: 'alert' }, error.message), button('重试', load))
    }
  }
  void load()
  return modal
}

function personForm(label, loadPeople, action, { memberLabel, emptyMessage, description }) {
  return loadedReviewDialog(label, async (modal, reload) => {
    const { candidates, reviewer } = await loadPeople()
    if (!candidates.length) return e('div', {}, e('p', { role: 'status' }, emptyMessage), button('刷新名单', reload))
    const choices = [['', '请选择成员'], ...candidates.map(person => [person.id, person.name])]
    const member = select('user', choices, { 'aria-label': memberLabel })
    if (candidates.some(person => person.id === reviewer?.id)) member.value = reviewer.id
    return reviewForm(async ({ user }) => {
      if (!user) throw new Error('请选择成员')
      await action({ user: Number(user) })
      modal.close()
    }, [description ? e('p', {}, description) : null, field(memberLabel, member)], label)
  })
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
  if (!state.hasDraft && state.canCreate && create) {
    try { state = await api(draftPath, { method: 'POST' }) }
    catch (error) {
      if (error.status !== 409) throw error
      state = await api(path)
      if (!state.draft) throw error
    }
  }
  onState(state)
  const surface = e('div', { class: 'review-workflow' }, e('p', {}, '正在加载草稿…'))
  const modal = dialog('页面审阅', surface)
  modal.classList.add('review-dialog')
  const header = modal.querySelector('header')
  const back = button([icon('back'), e('span', {}, '返回正式页')], () => modal.close(), {
    class: 'review-back', 'aria-label': '返回正式页', title: '返回正式页',
  })
  const documentName = e('span', { class: 'review-document-name', title: page.title }, page.title)
  const presence = e('span', { class: 'draft-presence', 'aria-label': '草稿在线成员', hidden: true })
  const headerTitle = e('div', { class: 'review-document-heading' }, header.querySelector('h2'),
    e('div', { class: 'review-document-info' }, documentName, presence))
  const stateLabel = e('strong', { class: 'review-state-label' })
  const saveStatus = e('span', { class: 'review-save-status', role: 'status' })
  const controls = e('div', { class: 'actions review-controls' })
  header.replaceChildren(back, headerTitle, stateLabel, saveStatus, controls)
  back.focus({ preventScroll: true })
  const narrow = matchMedia('(max-width: 760px)')
  let recordsOpen = Boolean(state.draft?.canReview && !narrow.matches)
  let controller, version, pending, busy = false
  let tab = state.draft?.canEdit ? 'draft' : 'diff'
  modal.addEventListener('cancel', event => {
    if (recordsOpen && narrow.matches && surface.querySelector('.review-side:not([hidden])')) {
      event.preventDefault()
      surface.querySelector('.review-record-toggle').click()
    }
  })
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
    const previousCanvas = surface.querySelector('.review-canvas')
    const previousScroll = previousCanvas?.scrollTop ?? 0
    const selection = controller?.editor.state.selection
    const previousEpoch = version?.epoch
    controller?.close()
    controller = undefined
    presence.hidden = true
    const draft = state.draft
    const transfer = state.transfer
    const transferAction = transfer ? button('转交草稿', () => personForm('转交草稿', async () => {
      const latest = (await api(path)).transfer
      if (latest?.draftId !== transfer.draftId) throw new Error('草稿状态已变更，请关闭窗口并刷新草稿状态。')
      return latest
    }, async ({ user }) => {
      state = await api(`${path}/actions`, { method: 'POST', body: {
        action: 'transfer', user, draftId: transfer.draftId, revision: transfer.revision,
      } })
      onState(state)
      await render()
    }, { memberLabel: '新负责人', emptyMessage: '暂无可接手的成员。请先由管理员为接手人授予本页编辑权限。' })) : null
    if (!draft) {
      stateLabel.hidden = true
      saveStatus.hidden = true
      controls.replaceChildren()
      surface.replaceChildren(e('div', { class: 'review-empty' },
        e('p', {}, transfer ? '原作者已无本页编辑权限，请选择一位有编辑权限的成员接手草稿。' : '当前没有待审阅的草稿。'),
        transferAction))
      return
    }
    if (tab === 'draft' && !draft.canEdit) tab = 'diff'
    const isEditing = tab === 'draft'
    const view = isEditing
      ? await api(`${draftPath}?draftId=${draft.id}`)
      : await api(`${path}/compare?draftId=${draft.id}`)
    if (!modal.open || pending !== token) return
    version = isEditing ? view : view.after
    function submitForReview() {
      return loadedReviewDialog('提交审阅', async (confirmation, reload) => {
        const latest = await api(path)
        if (latest.draft?.id !== draft.id || !latest.draft.canSubmit) throw new Error('草稿状态已变化，请关闭窗口后刷新草稿。')
        if (latest.submitIssue) {
          return e('div', {}, e('p', { role: 'status' }, latest.submitIssue),
            latest.canManage ? button('设置审阅人', () => editReviewPolicy(page, reload, true)) : button('刷新状态', reload))
        }
        return reviewForm(async ({ note }) => {
          await perform('submit', { user: latest.reviewer.id, note })
          confirmation.close()
        }, [e('p', {}, '审阅人：', e('strong', {}, latest.reviewer.name)),
          field('修改说明', e('textarea', { name: 'note', rows: 3, maxlength: 2000 }))], '提交审阅')
      })
    }
    const nav = e('nav', { class: 'review-tabs', 'aria-label': '审阅视图' },
      draft.canEdit ? button('编辑草稿', () => selectView('draft'), { 'aria-pressed': String(isEditing) }) : null,
      button('文字差异', () => selectView('diff'), { 'aria-pressed': String(tab === 'diff') }),
      button('页面预览', () => selectView('preview'), { 'aria-pressed': String(tab === 'preview') }))
    stateLabel.textContent = draft.state === 'pending' ? '待审阅' : '共享草稿'
    stateLabel.hidden = false
    saveStatus.hidden = !isEditing
    saveStatus.textContent = isEditing ? '已保存' : ''
    controls.replaceChildren(...[
      transferAction,
      draft.canWithdraw ? button('撤回送审', () => perform('withdraw')) : null,
      draft.canSubmit ? button('提交审阅', submitForReview, { class: 'primary' }) : null,
      draft.canReview ? button('退回修改', () => feedbackForm(details => perform('return', details))) : null,
      draft.canReview ? button('批准并发布', () => perform('publish'), { class: 'primary' }) : null,
    ].filter(Boolean))
    const meta = e('dl', { class: 'review-meta' })
    for (const [label, value] of [
      ['基于版本', `正式版 V${draft.baseRevision}`], ['作者', draft.author.name], ['审阅人', draft.state === 'pending' ? draft.reviewer?.name : state.reviewer?.name ?? '待管理员指定'],
      ['参与编写', draft.participants?.map(person => person.name).join('、')], ['修改说明', draft.note],
    ]) if (value) meta.append(e('dt', {}, label), e('dd', {}, value))
    const toggle = button([icon('comment'), e('span', {}, '记录')], () => setRecords(!recordsOpen), {
      class: 'review-record-toggle', 'aria-label': '审阅记录', 'aria-controls': 'draft-review-records',
    })
    const aside = e('aside', { id: 'draft-review-records', class: 'review-side', 'aria-label': '审阅详情', tabindex: -1 },
      e('div', { class: 'review-side-head' }, e('h3', {}, '审阅详情'), iconButton('close', '收起审阅记录', () => setRecords(false))), meta)
    const feedback = reviewFeedback(draft, version, details => perform('comment', details), async index => {
      if (narrow.matches) setRecords(false)
      await changeTab('preview')
      const target = surface.querySelector('.review-preview > section:last-child .prose')?.children[index]
      if (target) {
        target.tabIndex = -1
        target.focus({ preventScroll: true })
        target.scrollIntoView({ block: 'center', behavior: 'smooth' })
      }
    })
    aside.append(feedback)
    const tools = e('div', { class: 'review-tools' }, iconButton('refresh', '刷新状态', refresh), toggle)
    const bar = e('div', { class: 'review-view-bar' }, nav, tools)
    const canvas = e('div', { class: 'review-canvas', 'data-view': tab })
    const layout = e('div', { class: 'review-layout' }, canvas, aside)
    function showRecords() {
      aside.hidden = !recordsOpen
      layout.classList.toggle('with-records', recordsOpen)
      toggle.setAttribute('aria-expanded', String(recordsOpen))
    }
    function setRecords(open) {
      recordsOpen = open
      showRecords()
      if (open) aside.focus({ preventScroll: true })
      else toggle.focus({ preventScroll: true })
    }
    async function selectView(next) {
      if (recordsOpen && narrow.matches) setRecords(false)
      await changeTab(next)
      surface.querySelector('.review-tabs [aria-pressed="true"]')?.focus({ preventScroll: true })
    }
    showRecords()
    surface.replaceChildren(bar, layout)
    if (isEditing) {
      const title = input('title', { value: version.title, 'aria-label': '草稿标题' })
      const editorHost = e('div', { class: 'review-editor-host', 'data-page': page.id })
      canvas.append(e('section', { class: 'review-editor', 'aria-label': '草稿编辑器' }, title, editorHost))
      controller = mountEditor({ host: editorHost, title, page: version, user,
        draft: { id: draft.id, path: `${draftPath}?draftId=${draft.id}`, room: `${draftPath}/${draft.id}`, attachments: `${draftPath}/files?draftId=${draft.id}` },
        status: text => { if (saveStatus.textContent !== text) saveStatus.textContent = text },
        onPresence: names => {
          presence.textContent = names.length ? '在线：' + names.join('、') : ''
          presence.title = names.join('、')
          presence.hidden = names.length === 0
        },
        onAccessLost: () => {
          if (busy || !modal.open) return
          modal.close()
          notice('草稿已结束或访问权限已变更')
          void api(path).then(onState).catch(() => {})
        },
        onPage: remote => {
          if (!busy && !remote.writable && version.writable) queueMicrotask(() => refresh().catch(error => notice(error.message)))
          version = remote
        },
        onRestore: () => queueMicrotask(() => refresh().catch(error => notice(error.message))),
      })
      const toolbar = editorToolbar(controller, page.id)
      toolbar.querySelector('.editor-insert').replaceChildren(icon('plus'), e('span', {}, '插入'))
      tools.prepend(toolbar)
      if (selection && previousEpoch === version.epoch) {
        controller.editor.commands.setTextSelection({ from: selection.from, to: selection.to })
      }
    } else {
      const body = tab === 'preview' ? e('div', { class: 'review-preview' },
        e('section', {}, e('h3', {}, `正式版 V${draft.baseRevision}`), renderContent(view.before.html)),
        e('section', {}, e('h3', {}, '草稿预览'), renderContent(view.after.html)))
        : e('div', { class: 'review-diff' }, renderReviewDiff(view.before, view.after))
      canvas.append(body)
    }
    if (previousCanvas?.dataset.view === tab) canvas.scrollTop = previousScroll
  }

  try {
    await render()
  } catch (error) {
    surface.replaceChildren(e('p', { role: 'alert' }, error.message), button('刷新状态', refresh))
  }
  return modal
}
