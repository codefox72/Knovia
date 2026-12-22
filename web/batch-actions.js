import { api, button, element as e, field, input, pageTitle } from './dom.js'
import { t, locale } from './i18n.js'
import { select } from './select.js'
import { bytes } from './storage.js'
import { archiveDetails } from './page-archive.js'
import { moveSelection } from './batch-move.js'
import { editBatchTags } from './batch-tags.js'
import './maintenance.css'

const date = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' })
const states = { valid: t('有效'), soon: t('即将到期'), pending: t('待确认'), expired: t('已到期') }

// Both entry points freeze IDs, never a filter to be evaluated again on
// submit. The server signs the actual objects in each preview.
export function batchActions({ space, userId, selected, listing, signal, refresh, changed }) {
  const panel = e('section', { hidden: true })
  const receipts = e('div', { class: 'batch-receipts', 'aria-live': 'polite' })
  const count = e('span', { 'aria-live': 'polite' })
  const tags = button(t('批量标签'), () => open('batch-tags', tags))
  const move = button(t('批量移动'), () => open('batch-move', move))
  const owner = button(t('批量交接'), () => open('handover', owner))
  const archive = button(t('批量归档'), () => open('archive', archive))
  const toolbar = e('div', { class: 'handover-tools' }, count, space.manageable ? owner : null, tags, move,
    space.manageable ? archive : null)

  let archivedSelection = false
  function update({ archived = false, unowned = false, busy = false, mayTag = true, mayMove = true } = {}) {
    archivedSelection = archived
    tags.hidden = archived || !mayTag
    move.hidden = archived || !mayMove
    owner.hidden = archived
    tags.disabled = move.disabled = archive.disabled = busy || !selected.size
    owner.disabled = tags.disabled || unowned
    archive.textContent = archived ? t('批量恢复') : t('批量归档')
    count.textContent = t`已选 ${selected.size} 页`
  }

  function open(action, trigger) {
    const ids = [...selected]
    if (trigger.hidden || trigger.disabled || !ids.length || !panel.hidden) return
    const endpoint = '/api/spaces/' + space.id + '/' + action
    const message = e('p', { role: 'status' })
    const restore = archivedSelection
    let parts = []
    let completed = 0
    for (let i = 0; i < ids.length; i += 100) parts.push({ pageIds: ids.slice(i, i + 100) })
    listing.hidden = true
    panel.hidden = false
    panel.setAttribute('aria-label', trigger.textContent)

    function back(reason, conflict = false) {
      panel.replaceChildren()
      panel.hidden = true
      listing.hidden = false
      trigger.focus()
      if (completed || conflict) return refresh(reason, conflict, action)
    }
    const cancel = button(t('返回列表'), () => back())
    const tools = (...buttons) => e('div', { class: 'handover-tools' }, cancel, buttons)
    const post = (path, data) => api(endpoint + path, { method: 'POST', body: { userId, ...data }, signal })
    async function send(request, done) {
      if (panel.hidden || panel.inert || signal.aborted) return
      panel.inert = true
      message.textContent = t('正在检查页面…')
      try {
        const data = await request()
        if (!signal.aborted) {
          panel.inert = false
          message.textContent = ''
          done(data)
        }
      } catch (error) {
        if (signal.aborted) return
        panel.inert = false
        // A missing page does not imply the space itself is inaccessible.
        // Discard titles and recheck the live entry point before resuming.
        if (error.status === 401) panel.closest('dialog').close()
        else if ([403, 404, 409].includes(error.status)) back(error.message, true)
        else message.textContent = error.message
      }
    }
    function start(options, display, receipt) {
      function choose() {
        const part = parts[completed]
        const next = button(t`预览第 ${completed + 1} 批`, () => preview(part), { class: 'primary' })
        panel.replaceChildren(e('p', {}, t('逐批预览和确认。已提交的批次单独生效。')),
          e('p', {}, t`第 ${completed + 1} 批，共 ${parts.length} 批`, ' · ', t`页面数 ${part.count ?? part.pageIds.length}`),
          part.largeBranch ? e('strong', {}, t('此分支超过 100 页，须单独整枝提交。')) : '',
          message, tools(next))
        next.focus()
      }
      function preview(part) {
        const request = { ...options, ...part }
        return send(() => post('/preview', request), data => {
          if (data.batches) {
            parts = data.batches
            choose()
            return
          }
          function finish(result) {
            const summary = result ? receipt(result) : t('无需修改')
            for (const item of data.items) selected.delete(item.id)
            if (result) changed(action, data.items)
            completed++
            receipts.append(e('p', {}, summary, ' · ', t`第 ${completed} 批，共 ${parts.length} 批`,
              result ? ' · ' + result.batchId : ''))
            if (completed < parts.length) choose()
            else back(summary)
          }
          const confirm = () => send(() => post('', { ...request, preview: data.preview, expires: data.expires, confirm: true }), finish)
          display(data, confirm)
          if ((action === 'batch-tags' || action === 'batch-move') && !data.count && parts.length > 1) {
            panel.lastElementChild.append(button(t('跳过此批'), () => finish(null)))
          }
        })
      }
      // Only the server can count branches, deduplicate overlapping roots
      // and determine where each independent operation ends.
      if (action === 'archive' || action === 'batch-move') return preview({ pageIds: ids })
      if (parts.length === 1) return preview(parts[0])
      choose()
    }
    if (action === 'batch-tags') return editBatchTags({ panel, selected, message, tools, start })
    if (action === 'archive') return archiveSelection({ panel, restore, message, tools, start })
    panel.replaceChildren(message, cancel)
    if (action === 'batch-move') {
      return send(() => api('/api/pages?space=' + space.id + '&trash=0&batch=1', { signal }),
        pages => moveSelection({ space, pages, panel, selected, message, tools, start }))
    }
    return send(async () => {
      let people
      for (const part of parts) {
        const eligible = await post('/candidates', part)
        const current = new Set(eligible.map(p => p.id))
        people = people ? people.filter(p => current.has(p.id)) : eligible
        if (!people.length) break
      }
      return people
    }, people => {
      if (!people.length) {
        message.textContent = t('没有其他成员能读写全部所选页面，请调整选择。')
        cancel.focus()
        return
      }
      chooseOwner({ panel, people, message, tools, start, selected })
    })
  }
  return { panel, receipts, toolbar, update }
}

function archiveSelection({ panel, restore, message, tools, start }) {
  const single = input('scope', { type: 'radio', value: 'page', checked: true })
  const branch = input('scope', { type: 'radio', value: 'branch' })
  const scope = e('fieldset', {}, e('legend', {}, t('操作范围')),
    e('label', {}, single, t('仅勾选页面')), e('label', {}, branch, t('整个分支')))
  function show(plan, confirm) {
    const title = e('h3', { tabindex: -1 }, t`页面数 ${plan.count}` + ' · ' + t`未完成任务 ${plan.tasks} 项`)
    const details = e('div')
    const submit = button(restore ? t('确认恢复') : t('确认归档'), confirm, { class: 'primary' })
    const approval = archiveDetails(details, plan, restore, submit)
    submit.disabled = Boolean(plan.drafts || approval)
    panel.replaceChildren(title, e('p', {}, t`保留存储 ${bytes(plan.bytes)}。权限规则不变，预览 5 分钟内有效。`),
      restore ? e('p', {}, t('恢复到原位置并使用当前权限。已撤销的分享不会恢复。')) : '',
      details, message, tools(submit))
    title.focus()
  }
  const preview = button(restore ? t('预览恢复') : t('预览归档'), () =>
    start({ branch: branch.checked, restore }, show, result => restore ? t`已恢复 ${result.count} 页` : t`已归档 ${result.count} 页`),
  { class: 'primary' })
  panel.replaceChildren(scope, e('p', {}, restore ? t('整枝恢复仅包含与各勾选页同一次归档的子页。')
    : t('整枝归档包含活动子页，已归档的页面保留原批次。')), message, tools(preview))
  single.focus()
}

function chooseOwner({ panel, people, message, tools, start, selected }) {
  const target = select('ownerId', [['', t('选择负责人')], ...people.map(p => [p.id, p.name + ' #' + p.id])],
    { 'aria-label': t('新负责人') })
  function show(data, confirm) {
    const rows = data.items.map(item => {
      const due = item.date || (item.dueAt ? date.format(item.dueAt * 1000) : '')
      const owner = item.owner ? item.owner + ' #' + item.ownerId : t('未设负责人')
      return e('li', {}, e('strong', {}, pageTitle(item.title) + ' #' + item.id),
        e('span', {}, states[item.status]),
        e('small', {}, [owner, due && t('下次复核') + ' ' + due, item.feedback && t`未解决的反馈 ${item.feedback} 条`].filter(Boolean).join(' · ')))
    })
    const drafts = data.items.filter(item => item.draft)
    const submit = button(t('确认交接'), confirm, { class: 'primary' })
    const summary = e('h3', { tabindex: -1 }, t`将 ${data.items.length} 页交接给 ${data.target}` + ' #' + target.value)
    panel.replaceChildren(summary,
      e('p', {}, t('仅交接勾选的页面。保留确认记录和复核日期，作者、权限、分享、任务和存储用量不变。预览 5 分钟内有效。')),
      e('ul', {}, rows),
      drafts.length ? e('p', {}, t('以下页面的审阅草稿须另行处理'), ' · ',
        drafts.map(item => pageTitle(item.title) + ' #' + item.id).join(t('、'))) : '',
      message, tools(submit))
    summary.focus()
  }
  const next = button(t('预览交接'), () => start({ ownerId: Number(target.value) }, show, result => t`已交接 ${result.count} 页`),
    { disabled: true, class: 'primary' })
  target.addEventListener('change', () => { next.disabled = !target.value })
  panel.replaceChildren(e('p', {}, t`已选 ${selected.size} 页`), field(t('新负责人'), target), message, tools(next))
  target.focus()
}
