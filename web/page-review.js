import { api, button, dialog, element as e, field, form, htmlView, iconButton, input, notice, popoverMenu } from './dom.js'
import { editorToolbar, mountEditor } from './editor.js'
import { renderReviewDiff } from './history.js'
import { icon } from './icons.js'
import { showReviewRecords } from './review-records.js'
import { select } from './select.js'
import './page-review.css'
import { showAttachments } from './attachments.js'

const hasDraftAccess = status => Boolean(status.canCreate || status.draft || status.transfer)
const reviewPath = page => `/api/pages/${page.id}/review`
const formatDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })
const eventNames = { comment: '审阅意见', submit: '提交审阅', withdraw: '撤回送审', return: '退回修改', approve: '同意本版', publish: '批准并发布', transfer: '转交草稿', discard: '放弃本稿' }
const modeNames = { any: '任一人处理', all: '全员通过' }
const rules = { any: '任一位审阅人同意即发布，退回即结束本轮。', all: '所有审阅人同意后发布，任一人退回即结束本轮。' }
const durations = {
  once: ['仅本次审阅', '这份草稿发布或被放弃后，审阅自动关闭。有编辑权限的成员下次可以直接修改正式页。'],
  continuous: ['持续审阅', '每次修改都要先创建草稿、再提交审阅，直到手动关闭审阅。'],
}

function memberPicker({ legend, candidates, people, addLabel, empty, hint, self, onChange }) {
  const selected = new Map(people.map(person => [person.id, person]))
  const chips = e('div', { class: 'review-chips' })
  const member = select('member', [], { 'aria-label': addLabel })
  const addSelf = self && button('加入我', () => add(self))

  function update() {
    chips.replaceChildren(...Array.from(selected.values(), person => {
      const eligible = candidates.some(candidate => candidate.id === person.id)
      return e('span', { class: 'review-chip' }, person.name, eligible ? '' : '（当前不符合条件）',
        iconButton('close', '移除' + person.name, () => { selected.delete(person.id); update() }))
    }))
    const available = candidates.filter(person => !selected.has(person.id))
    member.setChoices(available.length ? [['', '＋ ' + addLabel], ...available.map(person => [person.id, person.name])] : [])
    member.hidden = !available.length
    if (addSelf) addSelf.hidden = selected.has(self.id)
    onChange?.(selected.size)
  }

  function add(person) {
    if (person) selected.set(person.id, person)
    update()
  }
  member.addEventListener('change', () => add(candidates.find(person => person.id === Number(member.value))))
  update()
  const field = e('fieldset', { class: 'review-members' }, e('legend', {}, legend),
    hint ? e('p', {}, hint) : null, chips, e('div', { class: 'actions' }, member, addSelf),
    candidates.length ? null : e('p', {}, empty))
  function setPeople(people) {
    selected.clear()
    people.forEach(person => selected.set(person.id, person))
    update()
  }
  return { selected, field, setPeople }
}

function samePeople(first, second) {
  const ids = new Set(first.map(person => person.id))
  return first.length === second.length && second.every(person => ids.has(person.id))
}

function sameReviewerRule(first, second) {
  return first.mode === second.mode && samePeople(first.reviewers, second.reviewers)
}

function mergeReviewSettings(base, mine, latest) {
  const values = { ...mine }
  const reviewerEdit = !sameReviewerRule(base, mine)
  const memberEdit = !samePeople(base.draftMembers, mine.draftMembers)
  const reviewerConflict = reviewerEdit && !sameReviewerRule(base, latest) && !sameReviewerRule(mine, latest)
  const memberConflict = memberEdit && !samePeople(base.draftMembers, latest.draftMembers) && !samePeople(mine.draftMembers, latest.draftMembers)
  // A form that would re-enable a closed policy needs an explicit confirmation
  // with the full proposed lists, including the reviewer required to enable it.
  if (latest.enabled || !base.enabled) {
    if (!reviewerEdit) {
      values.reviewers = latest.reviewers
      values.mode = latest.mode
    }
    if (!memberEdit) values.draftMembers = latest.draftMembers
  }
  if (latest.enabled) values.duration = latest.duration
  return { values, reviewerConflict, memberConflict }
}

const personNames = people => people.map(person => person.name).join('、') || '无'
function latestPolicySummary(policy) {
  if (!policy.enabled) return e('p', {}, '当前已关闭审阅发布。')
  return e('div', {}, e('p', {}, '当前审阅时长：' + durations[policy.duration][0]),
    e('p', {}, '最新审阅人和发布规则：' + personNames(policy.reviewers) + ' · ' + modeNames[policy.mode]),
    e('p', {}, '最新草稿成员：' + personNames(policy.draftMembers)))
}

const settingsChanged = error => error.status === 409 && error.value?.code === 'review_settings_changed'

function confirmReviewClosure(path, opened, finish) {
  let expected = opened
  let changed = false
  return loadedReviewDialog('关闭审阅发布', async (confirm, reload) => {
    const status = await api(path)
    if (status.hasDraft) return e('div', {}, e('p', {}, status.draft?.state === 'pending'
      ? '当前草稿正在审阅中。请先完成发布，或由发起人撤回送审后放弃本稿。'
      : '当前有未发布的草稿。请先完成发布，或由草稿发起人放弃本稿。'), button('返回设置', () => confirm.close()))
    if (!expected.enabled) return e('div', {}, e('p', {}, '审阅发布已关闭。'), button('完成', async () => { confirm.close(); await finish() }))
    return reviewForm(async () => {
      try {
        await api(path, { method: 'PUT', body: { enabled: false, expectedSettingsRevision: expected.settingsRevision } })
      } catch (error) {
        if (!settingsChanged(error)) throw error
        expected = await api(path + '/settings')
        changed = true
        await reload()
        return
      }
      confirm.close()
      await finish()
    }, [changed ? e('div', { role: 'status' }, '审阅设置已变化，请核对后再次确认关闭。', latestPolicySummary(expected)) : null,
      e('p', {}, '关闭后，有编辑权限的成员可以直接修改正式页。')], changed ? '按最新设置确认关闭' : '确认关闭')
  })
}

export function editReviewPolicy(page, afterChange) {
  const label = page.reviewEnabled ? '审阅设置' : '启用审阅发布'
  const path = reviewPath(page)
  return loadedReviewDialog(label, async modal => {
    modal.classList.add('review-settings-dialog')
    if (!modal.querySelector('.review-settings-page')) {
      const name = e('span', { class: 'review-settings-page', title: page.title }, page.title)
      modal.querySelector('header h2').after(name)
    }
    const opened = await api(path + '/settings')
    const host = e('div', { class: 'review-settings-host' })
    let active = 'rules'
    async function finish() {
      modal.close()
      await afterChange?.()
    }

    async function save(base, mine, mayRetry) {
      const policy = {
        enabled: true, expectedEnabled: base.enabled, expectedSettingsRevision: base.settingsRevision,
        mode: mine.mode, reviewers: mine.reviewers.map(person => person.id),
      }
      if (!base.enabled) policy.duration = mine.duration
      if (!samePeople(mine.draftMembers, base.draftMembers)) policy.draftMemberIds = mine.draftMembers.map(person => person.id)
      try {
        await api(path, { method: 'PUT', body: policy })
      } catch (error) {
        if (!settingsChanged(error)) {
          if (!mayRetry && error.status === 400 && modal.open) {
            render(base, mine, error.message)
            return
          }
          throw error
        }
        const latest = await api(path + '/settings')
        if (!modal.open) return
        const merged = mergeReviewSettings(base, mine, latest)
        const lifecycleChanged = base.enabled !== latest.enabled || base.settingsGeneration !== latest.settingsGeneration
        if (mayRetry && !lifecycleChanged && !merged.reviewerConflict && !merged.memberConflict) {
          return save(latest, merged.values, false)
        }
        const message = lifecycleChanged ? '本页审阅已启停过，请核对当前状态并重新确认。'
          : merged.reviewerConflict || merged.memberConflict ? '同一组设置已被修改。请核对最新值，或确认保存表单中的选择。'
            : '审阅设置再次变化，请核对后重新确认。'
        render(latest, merged.values, message, merged)
        return
      }
      await finish()
    }

    function render(base, values, message, conflicts = {}) {
      const { enabled, candidates, selfId, draftMemberCandidates } = base
      const duration = select('duration', Object.entries(durations).map(([value, [name]]) => [value, name]), { 'aria-label': '审阅何时结束' })
      duration.value = enabled ? base.duration : values.duration
      const mode = select('mode', Object.entries(modeNames), { 'aria-label': '发布规则' })
      mode.value = values.mode
      const summary = e('span', { class: 'review-settings-summary', role: 'status' })
      const durationHelp = e('p')
      const ruleHelp = e('p')
      const rule = e('section', { class: 'review-setting' }, e('h3', {}, '发布规则'), mode, ruleHelp)
      const durationField = e('section', { class: 'review-setting' }, e('h3', {}, '审阅何时结束'),
        enabled ? e('strong', {}, durations[base.duration][0]) : duration, durationHelp)
      let reviewerCount = 0
      function updateSummary(count = reviewerCount) {
        reviewerCount = count
        mode.hidden = count < 2
        durationHelp.textContent = durations[duration.value][1]
        ruleHelp.textContent = count > 1 ? rules[mode.value] : count ? '当前仅一位审阅人，由该成员处理送审。' : '请先在“成员”中添加审阅人。'
        summary.textContent = count ? `${count} 位审阅人 · ${count > 1 ? modeNames[mode.value] : '一人处理'}` : '至少需要 1 位审阅人'
      }
      duration.addEventListener('change', () => updateSummary())
      mode.addEventListener('change', () => updateSummary())
      const reviewerList = memberPicker({
        legend: '页面审阅人', candidates, people: values.reviewers, addLabel: '添加审阅人',
        empty: '当前没有具备本页编辑权限的成员。', self: candidates.find(person => person.id === selfId),
        onChange: updateSummary,
      })
      const readerList = memberPicker({
        legend: '可参与草稿的只读成员', candidates: draftMemberCandidates, people: values.draftMembers, addLabel: '添加草稿成员',
        empty: '当前没有对本页只读的成员。', hint: '名单保存后立即生效，关闭审阅时清空。所选成员可以共同编辑草稿，正式页仍为只读。',
      })
      const conflict = message && e('div', { role: 'status' }, e('strong', {}, message), latestPolicySummary(base))
      if (conflicts.reviewerConflict) conflict.append(button('采用最新审阅人和发布规则', () => {
        reviewerList.setPeople(base.reviewers)
        mode.value = base.mode
        updateSummary()
      }))
      if (conflicts.memberConflict) conflict.append(button('采用最新草稿成员', () => readerList.setPeople(base.draftMembers)))
      const submit = enabled ? (message ? '确认保存设置' : '保存设置') : (message ? '确认启用审阅发布' : '启用审阅发布')
      const prefix = modal.getAttribute('aria-labelledby')
      const ruleTab = button('规则', () => setTab('rules'), { role: 'tab', id: prefix + '-rules', 'aria-controls': prefix + '-rule-panel' })
      const memberTab = button('成员', () => setTab('members'), { role: 'tab', id: prefix + '-members', 'aria-controls': prefix + '-member-panel' })
      const tabList = e('div', { class: 'review-settings-tabs', role: 'tablist', 'aria-label': '审阅设置' }, ruleTab, memberTab)
      const rulesPanel = e('section', { role: 'tabpanel', id: prefix + '-rule-panel', 'aria-labelledby': ruleTab.id },
        durationField, rule, e('p', {}, enabled ? '审阅人和发布规则从下次送审起生效。' : '启用后，成员在共享草稿中编辑，审阅通过后更新正式版。'),
        enabled ? button('关闭审阅发布', () => confirmReviewClosure(path, base, finish), { class: 'review-disable' }) : null)
      const membersPanel = e('section', { role: 'tabpanel', id: prefix + '-member-panel', 'aria-labelledby': memberTab.id },
        reviewerList.field, readerList.field)
      const scroll = e('div', { class: 'review-settings-scroll' }, conflict, rulesPanel, membersPanel)
      function setTab(next) {
        active = next
        for (const [key, tab, panel] of [['rules', ruleTab, rulesPanel], ['members', memberTab, membersPanel]]) {
          tab.setAttribute('aria-selected', String(key === next))
          tab.tabIndex = key === next ? 0 : -1
          panel.hidden = key !== next
        }
        scroll.scrollTop = 0
      }
      tabList.addEventListener('keydown', event => {
        const next = { ArrowRight: active === 'rules' ? 'members' : 'rules', ArrowLeft: active === 'rules' ? 'members' : 'rules',
          Home: 'rules', End: 'members' }[event.key]
        if (!next) return
        event.preventDefault()
        setTab(next)
        const selectedTab = next === 'rules' ? ruleTab : memberTab
        selectedTab.focus()
      })
      setTab(active)
      const settings = reviewForm(async () => {
        if (!reviewerList.selected.size) {
          setTab('members')
          memberTab.focus()
          throw new Error('请选择成员作为页面审阅人')
        }
        const reviewers = [...reviewerList.selected.values()]
        await save(base, {
          reviewers, mode: reviewers.length > 1 || samePeople(reviewers, base.reviewers) ? mode.value : 'any',
          draftMembers: [...readerList.selected.values()], duration: duration.value,
        }, true)
      }, [tabList, scroll], submit)
      const submitButton = settings.lastElementChild
      settings.append(e('footer', { class: 'review-settings-footer' }, summary, submitButton))
      host.replaceChildren(settings)
    }

    render(opened, opened, opened.enabled !== Boolean(page.reviewEnabled) ? '审阅状态已变化，请确认当前设置。' : '')
    return host
  })
}

export function publishedReviewBanner(page, user, options) {
  if (!page.reviewEnabled) return null
  const status = e('p', {}, e('strong', {}, `正式版 V${page.revision}`))
  const record = button('审阅记录', () => showReviewRecords(page, options.renderContent), { hidden: true })
  const open = button('草稿', () => showPageReview(page, user, { ...options, create: true }), { 'aria-haspopup': 'dialog', hidden: true })
  const settings = button('审阅设置', () => editReviewPolicy(page, options.afterChange), { 'aria-haspopup': 'dialog', hidden: true })
  const actions = e('div', { class: 'actions' }, record, open, settings)
  const element = e('section', { class: 'review-banner', 'aria-label': '发布状态' }, status, actions)
  let version = 0
  let loading = false
  function update(state) {
    version++
    settings.hidden = !(state.enabled && state.canManage)
    record.hidden = open.hidden = !hasDraftAccess(state)
    const label = state.transfer ? '转交草稿' : state.draft?.canReview ? '开始审阅' : state.draft ? '打开草稿' : '创建草稿'
    if (open.textContent !== label) open.textContent = label
  }
  async function refresh() {
    if (loading || document.hidden || document.querySelector('dialog:modal')) return
    loading = true
    const requested = version
    try {
      const latest = await api(reviewPath(page))
      if (version === requested) update(latest)
    } catch (error) {
      if (version === requested && [401, 403, 404].includes(error.status)) update({})
    } finally { loading = false }
  }
  void refresh()
  const timer = setInterval(() => {
    if (element.isConnected) void refresh()
    else clearInterval(timer)
  }, 5000)
  return { update, element }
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

function commentSections(version) {
  return [...htmlView(version.html).children].map((node, index) =>
    `${index + 1} · ${node.textContent.trim().replace(/\s+/g, ' ').slice(0, 80)}`)
}

function sectionPicker(sections, label) {
  return e('select', { name: 'section', 'aria-label': label }, e('option', { value: '' }, '整份文档'),
    sections.map(section => e('option', { value: section }, section)))
}

function feedbackForm(version, action) {
  const modal = dialog('退回修改', reviewForm(async ({ reason, section }) => {
    if (!reason.trim()) throw new Error('请输入退回原因')
    await action({ note: reason, section })
    modal.close()
  }, [field('退回原因', e('textarea', { name: 'reason', required: true, rows: 4, maxlength: 2000 })),
    field('对应段落', sectionPicker(commentSections(version), '对应段落'))], '退回修改'))
  return modal
}

function discardForm(draft, duration, action) {
  const submitted = draft.hasSubmissions || draft.round || draft.comments.some(event => event.kind === 'submit')
  const confirmation = dialog('放弃本稿', reviewForm(async ({ reason = '' }) => {
    if (submitted && !reason.trim()) throw new Error('请填写放弃原因')
    await action({ note: reason.trim() })
    confirmation.close()
  }, [
    e('p', {}, submitted
      ? '放弃后将关闭这份草稿。审阅记录会保留已送审的版本、审阅意见和放弃原因。'
      : '放弃后，这份未送审草稿的内容将被删除。'),
    e('p', {}, duration === 'once'
      ? '放弃后，本页审阅将自动关闭。有编辑权限的成员可以直接修改正式页。'
      : '本页会继续要求审阅，成员可以创建下一份草稿。'),
    submitted ? field('放弃原因', e('textarea', { name: 'reason', rows: 3, required: true, maxlength: 2000 })) : null,
    button('保留草稿', () => confirmation.close()),
  ], '确认放弃本稿'))
  return confirmation
}

function reviewFeedback(draft, version, comment, locate) {
  const events = draft.comments ?? []
  const sections = commentSections(version)
  const anchor = sectionPicker(sections, '评论位置')
  function quote(section) {
    if (!section) return null
    const index = sections.indexOf(section)
    return e('blockquote', {}, locate && index >= 0
      ? button(section, () => locate(index), { title: '查看对应段落' })
      : section)
  }
  return e('section', { class: 'review-feedback', 'aria-label': '审阅记录' },
    e('h3', {}, '审阅记录'),
    events.length ? e('ul', {}, events.map(event => e('li', { 'data-review-comment': event.id },
      e('p', {}, e('strong', {}, event.author.name), ' · ', eventNames[event.kind] ?? event.kind, event.recipient ? '给' + event.recipient.name : event.reviewer ? '给' + event.reviewer.name : '', ' · ',
        formatDate.format(event.created * 1000)),
      quote(event.section),
      event.text ? e('p', { class: 'review-feedback-message' }, event.text) : null))) : e('p', {}, '暂无审阅意见'),
    draft.canComment ? reviewForm(async ({ text, section }) => {
      if (!text.trim()) throw new Error('请输入审阅意见')
      await comment({ section, text })
    }, [field('评论位置', anchor), field('审阅意见', e('textarea', { name: 'text', required: true, rows: 2, maxlength: 4000 }))], '添加意见') : null)
}

export async function showPageReview(page, user, {
  create = false, fixedToolbar = false, afterChange, renderContent, onState = () => {}, draftId, roundId, returnedRoundId, commentId,
} = {}) {
  const path = reviewPath(page)
  const draftPath = `${path}/draft`
  let state = await api(path)
  onState(state)
  if (returnedRoundId && (state.draft?.id !== draftId || state.draft.state !== 'draft' ||
    state.draft.round?.id !== returnedRoundId || state.draft.round.state !== 'returned')) {
    return showReviewRecords(page, renderContent, { draftId, roundId: returnedRoundId })
  }
  if (draftId && (state.draft?.id !== draftId || (roundId && (state.draft.round?.id !== roundId || state.draft.state !== 'pending')))) {
    return showReviewRecords(page, renderContent, { draftId, roundId })
  }
  if (!state.enabled) throw new Error('此页面已关闭审阅发布')
  if (!hasDraftAccess(state)) throw new Error('草稿访问权限已变更')
  if (!state.hasDraft && state.canCreate && create) {
    try { state = await api(draftPath, { method: 'POST' }) }
    catch (error) {
      if (error.status !== 409) throw error
      state = await api(path)
      if (!state.draft) throw error
    }
    onState(state)
  }
  const openDraftId = state.draft?.id ?? state.transfer?.draftId
  const reviewRoundId = roundId || (state.draft?.state === 'pending' && !state.draft.canWithdraw ? state.draft.round?.id : undefined)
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
  let recordsOpen = Boolean(commentId || (state.draft?.canReview && !narrow.matches))
  let controller, version, pending, busy = false
  let returnDialog, transferDialog
  const transferAction = button('转交草稿', showTransfer, { class: 'review-secondary' })
  let lastRound = state.draft?.round
  let comparison = 'previous'
  let pollRunning = false
  let tab = state.draft?.canEdit ? 'draft' : 'diff'
  modal.addEventListener('cancel', event => {
    if (recordsOpen && narrow.matches && surface.querySelector('.review-side:not([hidden])')) {
      event.preventDefault()
      surface.querySelector('.review-record-toggle').click()
    }
  })
  modal.addEventListener('close', () => {
    clearInterval(poll)
    const editing = controller
    const local = editing?.sourceState()
    if (local?.pending && local.writable) {
      void editing.flush().catch(error => notice(error.message)).finally(() => editing.close())
    } else editing?.close()
  }, { once: true })

  function applyState(latest) {
    if (latest.draft && latest.draft.id === openDraftId) {
      const next = latest.draft
      if (next.state === 'draft' && state.draft?.state === 'pending' && next.author.id === user.id) tab = 'draft'
      if (next.round?.id !== lastRound?.id) comparison = 'previous'
      if (!reviewRoundId || next.round?.id === reviewRoundId) lastRound = next.round
    } else if (latest.lastPublished?.id === openDraftId && latest.lastPublished?.round?.id === lastRound?.id) lastRound = latest.lastPublished?.round
    state = latest
    onState(latest)
  }

  function showTransfer() {
    transferDialog = loadedReviewDialog('转交草稿', async (confirmation, reload) => {
      const { transfer } = await api(path)
      if (transfer?.draftId !== openDraftId) throw new Error('草稿状态已变更，请关闭窗口并刷新草稿状态。')
      if (!transfer.candidates.length) return e('div', {},
        e('p', { role: 'status' }, '暂无可接手的成员。请先在审阅设置中添加可参与草稿的成员。'), button('刷新名单', reload))
      const choices = [['', '请选择成员'], ...transfer.candidates.map(person => [person.id, person.name])]
      const member = select('user', choices, { 'aria-label': '新负责人' })
      const saving = e('p', { role: 'status', hidden: true }, '正在保存草稿…')
      return reviewForm(async ({ user }) => {
        if (!user) throw new Error('请选择成员')
        if (controller?.sourceState()?.pending) {
          saving.hidden = false
          try { await controller.flush() } finally { saving.hidden = true }
          if (!confirmation.open || !member.isConnected) return
        }
        const latest = await api(`${path}/actions`, { method: 'POST', body: {
          action: 'transfer', user: Number(user), draftId: transfer.draftId, revision: transfer.revision,
        } })
        applyState(latest)
        confirmation.close()
        await render()
      }, [field('新负责人', member), saving, button('刷新名单', reload)], '转交草稿')
    })
  }

  function closeUnavailable(latest = {}) {
    if (!modal.open) return
    controller?.close()
    controller = undefined
    onState(latest)
    // Submission, feedback and editor dialogs can be open above the draft.
    for (const open of [...document.querySelectorAll('dialog:modal')].reverse()) {
      open.close()
      if (open === modal) break
    }
    notice('草稿已结束或访问权限已变更')
  }

  async function refresh(onlyChanges = false) {
    const initial = state
    if (!onlyChanges) {
      const local = controller?.sourceState()
      if (local?.pending && local.writable) await controller.flush()
    }
    const latest = await api(path)
    if (!modal.open || state !== initial || (onlyChanges && busy)) return
    if (!hasDraftAccess(latest)) return closeUnavailable(latest)
    if (onlyChanges) {
      state.transfer = latest.transfer
      if (latest.transfer?.draftId === openDraftId) {
        if (!transferAction.isConnected) controls.prepend(transferAction)
      } else {
        transferAction.remove()
        if (transferDialog?.open) transferDialog.close()
      }
      const next = latest.draft
      if (returnDialog?.open && next?.id === openDraftId && next.state === 'pending' &&
        next.round?.id === state.draft?.round?.id && !next.canReview) {
        returnDialog.close()
      }
      // The editor receives content changes over its live connection. A change in
      // handover eligibility must leave its selection and pending autosave intact.
      if (controller || [...document.querySelectorAll('dialog:modal')].at(-1) !== modal ||
        JSON.stringify(next) === JSON.stringify(state.draft)) {
        onState(latest)
        return
      }
    }
    applyState(latest)
    await render()
  }

  const poll = setInterval(async () => {
    if (!modal.open || busy || pollRunning || document.hidden || (controller && !page.managePermissions) ||
      !state.draft || state.draft.id !== openDraftId ||
      (reviewRoundId && state.draft.round?.id !== reviewRoundId)) return
    pollRunning = true
    try { await refresh(true) } catch (error) {
      if ([401, 403, 404].includes(error.status)) closeUnavailable()
    }
    finally { pollRunning = false }
  }, 3000)

  async function perform(action, draft, details = {}) {
    if (busy) throw new Error('正在处理草稿，请稍候')
    if (state.draft?.id !== draft.id || state.draft?.state !== draft.state || state.draft?.round?.id !== draft.round?.id) {
      throw new Error('本轮审阅状态已变化，请查看最新记录。')
    }
    busy = true
    try {
      if (controller?.sourceState()?.pending || controller && action === 'submit') version = await controller.flush()
      const latest = await api(`${path}/actions`, { method: 'POST', body: {
        action, draftId: draft.id, revision: version.revision, roundId: draft.round?.id, ...details,
      } })
      applyState(latest)
      if (action === 'discard' || action === 'publish' && !latest.hasDraft) {
        modal.close()
        const result = action === 'discard' ? '已放弃本稿' : '正式版已发布'
        notice(latest.enabled ? result : result + '，本页审阅已自动关闭')
        await afterChange?.()
        return
      }
      if (action === 'comment') surface.querySelector('.review-feedback form')?.reset()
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
    const opinionForm = surface.querySelector('.review-feedback form')
    const previousOpinion = opinionForm && {
      text: opinionForm.elements.text.value, section: opinionForm.elements.section.value,
      focus: opinionForm.contains(document.activeElement), round: Number(opinionForm.dataset.round),
    }
    const selection = controller?.editor.state.selection
    const previousEpoch = version?.epoch
    controller?.close()
    controller = undefined
    presence.hidden = true
    const draft = state.draft
    const transfer = state.transfer
    if (!draft || draft.id !== openDraftId || reviewRoundId && (draft.round?.id !== reviewRoundId || draft.state !== 'pending')) {
      stateLabel.hidden = true
      saveStatus.hidden = true
      controls.replaceChildren()
      const historical = lastRound && openDraftId
      const terminal = { published: '本轮已发布正式版。', returned: '本轮已退回修改。', withdrawn: '发起人已撤回本轮送审。', transferred: '草稿已转交，本轮审阅已结束。' }
      surface.replaceChildren(e('div', { class: 'review-empty' },
        e('p', { role: 'status' }, historical ? terminal[lastRound.state] ?? '本轮审阅已结束。' : transfer ? '当前负责人已失去草稿权限，请选择一位可参与本页草稿的成员接手。' : '此草稿已结束。'),
        historical ? button('打开本轮记录', () => showReviewRecords(page, renderContent, { draftId: openDraftId, roundId: lastRound.id })) : transfer ? transferAction : null))
      return
    }
    if (tab === 'draft' && !draft.canEdit) tab = 'diff'
    const isEditing = tab === 'draft'
    const view = isEditing
      ? await api(`${draftPath}?draftId=${draft.id}`)
      : await api(`${path}/compare?draftId=${draft.id}${draft.state === 'pending' && draft.round ? '&roundId=' + draft.round.id : ''}`)
    if (!modal.open || pending !== token) return
    version = isEditing ? view : view.after
    const act = (action, details) => perform(action, draft, details)
    function submitForReview() {
      return loadedReviewDialog('提交审阅', async (confirmation, reload) => {
        const latest = await api(path)
        if (latest.draft?.id !== draft.id || !latest.draft.canSubmit || latest.draft.round?.id !== draft.round?.id) throw new Error('草稿状态已变化，请关闭窗口后刷新草稿。')
        const recipients = latest.eligibleReviewers ?? []
        const exclusions = latest.exclusions?.length ? e('div', { class: 'review-exclusions' },
          e('strong', {}, '未列入本轮'), e('ul', {}, latest.exclusions.map(person => e('li', {}, person.name + ' · ' + person.reason)))) : null
        if (latest.submitIssue) {
          return e('div', {}, e('p', { role: 'status' }, latest.submitIssue), e('p', {}, modeNames[latest.mode]),
            exclusions, latest.canManage ? button('审阅设置', () => editReviewPolicy(page, reload)) : null, button('刷新状态', reload))
        }
        return reviewForm(async ({ note }) => {
          await act('submit', { reviewerIds: recipients.map(person => person.id), mode: latest.mode, note })
          confirmation.close()
        }, [e('div', {}, e('p', {}, '本轮将通知'), e('div', { class: 'review-chips' },
          recipients.map(person => e('strong', { class: 'review-chip' }, person.name)))),
          e('p', {}, modeNames[latest.mode], ' · ', rules[latest.mode]), exclusions,
          field('修改说明', e('textarea', { name: 'note', rows: 3, maxlength: 2000 })), button('刷新名单', reload)], '提交审阅')
      })
    }
    const nav = e('nav', { class: 'review-tabs', 'aria-label': '审阅视图' },
      draft.canEdit ? button('编辑草稿', () => selectView('draft'), { 'aria-pressed': String(isEditing) }) : null,
      button('文字差异', () => selectView('diff'), { 'aria-pressed': String(tab === 'diff') }),
      button('页面预览', () => selectView('preview'), { 'aria-pressed': String(tab === 'preview') }))
    const round = draft.round
    const pendingRound = draft.state === 'pending' && round
    const votes = round?.reviewers ?? []
    const waiting = votes.filter(person => person.decision === 'pending')
    const approved = votes.filter(person => person.decision === 'approved')
    const returned = round?.state === 'returned' ? votes.find(person => person.decision === 'returned') : null
    const approveLabel = votes.length === 1 ? '同意并发布' : round?.mode === 'any' ? '批准并发布'
      : waiting.length === 1 ? '同意并发布' : '同意本版'
    stateLabel.textContent = pendingRound ? '待审阅' : returned ? '已退回' : '共享草稿'
    stateLabel.hidden = false
    saveStatus.hidden = !isEditing
    saveStatus.textContent = isEditing ? '已保存' : ''
    const discard = () => discardForm(draft, state.duration, details => act('discard', details))
    controls.replaceChildren(...[
      transfer ? transferAction : null,
      draft.canWithdraw ? button('撤回送审', () => act('withdraw')) : null,
      draft.canSubmit ? button('放弃本稿', discard, { class: 'review-secondary' }) : null,
      draft.canSubmit ? button('提交审阅', submitForReview, { class: 'primary' }) : null,
      draft.canReview ? button('退回修改', () => {
        returnDialog = feedbackForm(version, details => act('return', details))
      }) : null,
      draft.canReview ? button(approveLabel, () => act('publish'), { class: 'primary' }) : null,
    ].filter(Boolean))
    const meta = e('dl', { class: 'review-meta' })
    for (const [label, value] of [
      ['基于版本', `正式版 V${draft.baseRevision}`], ['作者', draft.author.name], ['审阅人', (pendingRound ? votes : state.reviewers)?.map(person => person.name).join('、')],
      ['参与编写', draft.participants?.map(person => person.name).join('、')], ['修改说明', draft.note],
    ]) if (value) meta.append(e('dt', {}, label), e('dd', {}, value))
    const toggle = button([icon('comment'), e('span', {}, '记录')], () => setRecords(!recordsOpen), {
      class: 'review-record-toggle', 'aria-label': '审阅记录', 'aria-controls': 'draft-review-records',
    })
    const aside = e('aside', { id: 'draft-review-records', class: 'review-side', 'aria-label': '审阅详情', tabindex: -1 },
      e('div', { class: 'review-side-head' }, e('h3', {}, '审阅详情'), iconButton('close', '收起审阅记录', () => setRecords(false))), meta)
    const feedback = reviewFeedback(draft, version, details => act('comment', details), async index => {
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
    const nextOpinion = feedback.querySelector('form')
    if (nextOpinion) {
      nextOpinion.dataset.round = round?.id ?? 0
      if (previousOpinion?.round === Number(nextOpinion.dataset.round)) {
        nextOpinion.elements.text.value = previousOpinion.text
        nextOpinion.elements.section.value = previousOpinion.section
      }
    }
    const attachments = button([icon('clip'), '附件'], () => showAttachments({ editor: controller?.editor, html: version.html }),
      { class: 'has-icon', 'aria-haspopup': 'dialog' })
    const refreshButton = iconButton('refresh', '刷新状态', refresh, { class: 'icon-button review-secondary' })
    attachments.classList.add('review-secondary')
    const more = iconButton('more', '更多', () => {
      const items = [button('附件', () => attachments.click())]
      if (narrow.matches) {
        items.push(button('刷新状态', refresh))
        if (state.transfer?.draftId === draft.id) items.push(button('转交草稿', showTransfer))
        if (draft.canSubmit) items.push(button('放弃本稿', discard))
      }
      if (isEditing && controller?.editor.isEditable) items.push(button('插入页面链接', controller.pageLinkAction()))
      popoverMenu(more, '草稿操作', items, 'end')
    }, { class: `icon-button${isEditing ? '' : ' review-mobile-more'}`, 'aria-haspopup': 'menu', 'aria-expanded': 'false' })
    const tools = e('div', { class: 'review-tools' }, attachments, refreshButton, toggle, more)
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
    const top = e('div', { class: 'review-context' })
    if (pendingRound) {
      const mine = votes.find(person => person.id === user.id)
      const status = e('section', { class: 'review-progress', 'aria-label': '本轮审阅进度' },
        e('strong', {}, `第 ${round.number} 轮 · ${modeNames[round.mode]}`),
        e('span', {}, `已同意 ${approved.length}/${votes.length}`),
        approved.length ? e('span', {}, '已同意：' + approved.map(person => person.name).join('、')) : null,
        e('span', {}, '待处理：' + waiting.map(person => person.name).join('、')),
        mine?.decision === 'approved' ? e('strong', {}, '你已同意本版') : draft.canReview ? e('strong', {}, '等待你处理') : null)
      top.append(status)
    }
    if (returned) top.append(e('section', { class: 'review-return', 'aria-label': '退回原因' },
      e('strong', {}, `第 ${round.number} 轮由${returned.name}退回`), e('p', {}, returned.note),
      returned.section ? e('blockquote', {}, returned.section) : null))
    surface.replaceChildren(bar, ...(top.childNodes.length ? [top] : []), layout)
    if (commentId) {
      const opinion = feedback.querySelector(`[data-review-comment="${commentId}"]`)
      if (opinion) {
        opinion.classList.add('review-highlight')
        opinion.scrollIntoView({ block: 'center' })
      }
      commentId = undefined
    }
    if (nextOpinion && previousOpinion?.focus && !aside.hidden) nextOpinion.elements.text.focus({ preventScroll: true })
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
          if (!modal.open) return
          closeUnavailable()
          void api(path).then(onState).catch(() => {})
        },
        onPage: remote => {
          if (!busy && !remote.writable && version.writable) queueMicrotask(() => refresh().catch(error => notice(error.message)))
          version = remote
        },
        onRestore: () => queueMicrotask(() => refresh().catch(error => notice(error.message))),
      })
      const toolbar = editorToolbar(controller, page.id, { pinned: fixedToolbar, inReview: true })
      if (toolbar.bar) tools.before(toolbar.bar)
      tools.prepend(toolbar.actions)
      if (selection && previousEpoch === version.epoch) {
        controller.editor.commands.setTextSelection({ from: selection.from, to: selection.to })
      }
    } else {
      const previous = view.previous
      const before = previous && comparison === 'previous' ? previous : view.before
      const basis = before === previous ? `上次审阅稿（第 ${previous.number} 轮）` : `正式版 V${draft.baseRevision}`
      if (previous) {
        const priorDecision = previous.decision === 'returned' ? '你上次退回了此稿' : '你上次同意了此稿'
        const prior = e('section', { class: 'review-prior', 'aria-label': '上次审阅' },
          e('strong', {}, `${priorDecision}（第 ${previous.number} 轮）`),
          previous.note ? e('p', {}, previous.note) : null, previous.section ? e('blockquote', {}, previous.section) : null)
        const decisions = (view.feedback ?? []).filter(item => item.roundId === previous.id && item.author.id !== user.id)
        const comments = draft.comments.filter(item => item.kind === 'comment' && item.revision === previous.revision)
        for (const item of [...decisions, ...comments]) prior.append(e('p', {}, item.author.name + ' · ' + item.text),
          ...(item.section ? [e('blockquote', {}, item.section)] : []))
        const options = e('div', { class: 'actions', 'aria-label': '比较基准' },
          ...[['previous', '与上次审阅稿比较'], ['formal', '与正式版比较']].map(([value, label]) =>
            button(label, async () => { comparison = value; await render() }, { 'aria-pressed': String(comparison === value) })))
        canvas.append(prior, options)
      }
      const body = tab === 'preview' ? e('div', { class: 'review-preview' },
        e('section', {}, e('h3', {}, basis), renderContent(before.html)),
        e('section', {}, e('h3', {}, '草稿预览'), renderContent(view.after.html)))
        : e('div', { class: 'review-diff', 'aria-label': basis + '与本稿的文字差异' },
          e('h3', {}, basis + ' → 本稿'), renderReviewDiff(before, view.after))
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
