import { t } from './i18n.js'
import { api, button, dialog, element as e, field, form, input, notice, pageTitle } from './dom.js'
import { icon } from './icons.js'
import './page-tasks.css'

const stale = () => new Error(t('任务或权限已变化，请刷新后重试'))
const feedbackHint = () => t('负责人已提交完成反馈，请核实后在正文勾选。')
const assigneeLabel = (name, id) => name && id ? `${name} (#${id})` : ''
const taskName = item => item.text || t('未命名任务')
const due = item => item.due || t('无期限')
const taskPath = (pageId, draftId) => '/api/pages/' + pageId + '/tasks' + (draftId ? '?draftId=' + draftId : '')

function selectedTask(editor) {
  if (!editor.isEditable || !editor.state.selection.empty) return
  const { $from } = editor.state.selection
  for (let depth = $from.depth; depth > 0; depth--) {
    const node = $from.node(depth)
    if (node.type.name === 'taskItem') return node.firstChild
  }
}

// The button is outside contenteditable. Opening it flushes normal edits
// before binding the dialog to one precise document revision and block.
export function taskSettingsButton(controller, pageId, draftId) {
  const { editor } = controller
  const label = t('任务设置')
  const trigger = button([icon('check'), label], async () => {
    const block = selectedTask(editor)?.attrs.blockID
    if (!block) throw stale()
    await controller.flush()
    const preview = await api(taskPath(pageId, draftId))
    const expected = controller.sourceState()
    if (!trigger.isConnected || !expected?.writable || expected.revision !== preview.revision ||
        expected.epoch !== preview.epoch || selectedTask(editor)?.attrs.blockID !== block) throw stale()
    const item = preview.items.find(task => task.block === block)
    const member = e('select', { name: 'assignee' },
      e('option', { value: 0 }, t('不指派')),
      preview.members.map(person => e('option', { value: person.id },
        assigneeLabel(person.name, person.id), ' · ', person.canCheck ? t('可勾选') : t('仅可反馈'))))
    member.value = String(item?.assignee || 0)
    const date = input('due', { type: 'date', value: item?.due || '', min: '0001-01-01', max: '9999-12-31' })
    const remind = input('remind', { type: 'checkbox', checked: item?.remind })
    function update() {
      date.disabled = member.value === '0'
      remind.disabled = date.disabled || !date.value
    }
    member.addEventListener('change', update)
    date.addEventListener('input', update)
    update()
    const error = e('p', { role: 'alert', hidden: true })
    const modal = dialog(label, form(async values => {
      try {
        if (!trigger.isConnected || selectedTask(editor)?.attrs.blockID !== block) throw stale()
        await controller.saveTask(expected, { block, assignee: Number(values.assignee), due: values.due || '', remind: Boolean(values.remind) })
        modal.close()
      } catch (failure) {
        error.textContent = failure.message
        error.hidden = false
      }
    }, [
      e('strong', {}, selectedTask(editor).textContent),
      draftId ? e('small', {}, t('草稿预览，发布后才会更新正式任务和提醒。')) : null,
      item && !item.assignee ? e('small', {}, t('原负责人已无法阅读此页，请重新指派。')) : null,
      item?.feedback ? e('p', { class: 'task-hint' }, feedbackHint()) : null,
      field(t('任务负责人'), member), field(t('截止日期'), date),
      e('label', { class: 'check-line' }, remind, t('在截止前一天和逾期首日提醒')),
      error,
    ], t('保存')))
    modal.classList.add('task-settings')
    const close = () => modal.close()
    function invalidate() {
      const current = controller.sourceState()
      if (!current?.writable || current.revision !== expected.revision || current.epoch !== expected.epoch) modal.close()
    }
    editor.on('transaction', invalidate)
    editor.on('destroy', close)
    modal.addEventListener('close', () => {
      editor.off('transaction', invalidate)
      editor.off('destroy', close)
    }, { once: true })
    watchDialog(modal, async () => {
      if (document.hidden || !modal.open) return
      try {
        const current = await api(taskPath(pageId, draftId))
        if (modal.open && JSON.stringify(current) !== JSON.stringify(preview)) close()
      } catch {
        if (modal.open) close()
      }
    })
  }, { hidden: true, class: 'task-trigger editor-context-docked', 'data-task-settings': true, 'aria-haspopup': 'dialog' })
  function update() {
    trigger.hidden = !controller.canAssign || !selectedTask(editor)?.attrs.blockID
  }
  editor.on('transaction', update)
  editor.on('focus', update)
  return trigger
}

function watchDialog(modal, refresh) {
  const timer = setInterval(() => { if (!document.hidden) refresh() }, 30000)
  window.addEventListener('focus', refresh)
  document.addEventListener('visibilitychange', refresh)
  modal.addEventListener('close', () => {
    window.removeEventListener('focus', refresh)
    document.removeEventListener('visibilitychange', refresh)
    clearInterval(timer)
  }, { once: true })
}

export function reportTaskCompletion({ pageId, block, revision, epoch }) {
  return api(taskPath(pageId) + '/feedback', { method: 'POST', body: { block, revision, epoch } })
}

export function taskRow(item, today, open, report, context) {
  const locate = button([context, e('strong', {}, taskName(item)), e('small', {}, pageTitle(item.title))], open)
  const feedback = !item.canFeedback ? null : button(t('提交完成反馈'), async () => {
    feedback.disabled = true
    try { await report() } finally { feedback.disabled = false }
  }, { 'data-task-feedback': true })
  const overdue = item.due && item.due < today
  const date = item.due === today ? t('今天') : overdue ? t('已逾期') + ' · ' + item.due : due(item)
  return e('article', { 'data-task-block': item.block },
    locate, e('div', { class: 'task-status' },
      e('span', { class: overdue ? 'task-late' : '' }, date),
      !item.canCheck && !item.canFeedback ? e('span', {}, t('当前没有有效空间管理员，暂时只能阅读。')) :
        item.feedback ? e('span', {}, t('待编辑者确认')) : feedback || e('span', {}, item.review ? t('在草稿中勾选') : t('在正文勾选'))))
}

export function showMyTasks(open) {
  const list = e('div', { class: 'my-tasks' })
  const modal = dialog(t('我的任务'), list)
  let generation = 0
  async function refresh() {
    const mark = ++generation
    const active = () => modal.open && mark === generation
    try {
      const { items, today, count } = await api('/api/tasks')
      if (!active()) return
      const rows = items.map(item => taskRow(item, today, async () => {
        // A still-readable page may no longer contain this assignment.
        const latest = await api('/api/tasks')
        if (!active()) return
        if (!latest.items.some(task => task.pageId === item.pageId && task.block === item.block)) {
          notice(stale().message)
          return refresh()
        }
        modal.close()
        return open(item.pageId, item.block)
      }, async () => {
        try { await reportTaskCompletion(item) } finally { if (active()) await refresh() }
      }))
      list.replaceChildren(e('div', { class: 'task-count' }, count ? t`待办任务 ${count} 项` : t('暂无待办任务'),
        button(t('刷新'), refresh)), ...rows)
    } catch (error) {
      if (active()) list.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), refresh))
    }
  }
  watchDialog(modal, refresh)
  void refresh()
}

function impactLine(item) {
  const labels = { assign: t('指派任务'), update: t('更新任务'), remove: t('取消指派') }
  return [labels[item.action], taskName(item), assigneeLabel(item.name, item.assignee), due(item), item.done ? t('已完成') : t('待办'),
    item.remind && t('在截止前一天和逾期首日提醒')].filter(Boolean).join(' · ')
}

export function reviewTaskImpact(items) {
  return e('section', { class: 'task-review' }, e('strong', {}, t('任务变更预览')),
    e('ul', {}, items.map(item => e('li', {}, impactLine(item)))))
}

export async function restoreTasks(page, id) {
  const path = '/api/pages/' + page.id + '/restore'
  const { items, revision, epoch } = await api(path, { method: 'POST', body: { id, previewTasks: true } })
  if (items.length && !window.confirm([t('恢复版本将更新以下任务，是否继续？'),
    items.map(impactLine).join('\n')].join('\n\n'))) return false
  await api(path, { method: 'POST', body: { id, taskFormat: 1, revision, epoch } })
  return true
}

export async function sourceTaskLoss(path, expected, next) {
  const ids = doc => {
    const found = new Set()
    doc.descendants(node => {
      if (node.type.name === 'taskItem') found.add(node.firstChild.attrs.blockID)
      return !node.isTextblock
    })
    return found
  }
  const before = ids(expected.document)
  if (!before.size) return []
  const after = ids(next)
  if ([...before].every(block => after.has(block))) return []
  const { items, revision, epoch } = await api(path + '/tasks')
  if (revision !== expected.revision || epoch !== expected.epoch) throw stale()
  const lost = items.filter(item => !after.has(item.block))
  if (lost.length && !window.confirm([t('这次源码修改将取消以下任务指派，是否继续？'), ...lost.map(impactLine)].join('\n'))) {
    throw new Error(t('已取消保存，源码修改仍保留。'))
  }
  return lost.map(item => item.block)
}
