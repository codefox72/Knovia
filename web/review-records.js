import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, userName, personName, personNames, pageTitle } from './dom.js'
import { renderReviewDiff } from './history.js'
import './review-records.css'

const states = {
  published: t('已发布'), abandoned: t('已放弃'), pending: t('待审阅'), draft: t('编写中'),
  withdrawn: t('已撤回'), returned: t('已退回'), transferred: t('已转交'),
}
const actions = {
  submit: t('提交审阅'), publish: t('批准发布'), return: t('退回修改'), withdraw: t('撤回送审'),
  transfer: t('转交草稿'), comment: t('添加意见'),
}
const decisions = { approved: t('已同意'), returned: t('已退回'), pending: t('未表决') }
const time = seconds => new Date(seconds * 1000).toLocaleString(locale, { hour12: false })

export function showReviewRecords(page, renderContent, { draftId, roundId, commentId } = {}) {
  const path = `/api/pages/${page.id}/review`
  const index = e('nav', { class: 'review-record-index', 'aria-label': t('全部审阅记录') })
  const pane = e('div', { class: 'review-record-pane' })
  const body = e('div', { class: 'review-records-body' }, index, pane)
  const modal = dialog(t('审阅记录'), body)
  modal.classList.add('review-records-dialog')
  const narrow = matchMedia('(max-width: 650px)')
  let request = 0
  let activeId = draftId
  let records = []
  function showIndex() {
    body.classList.remove('has-detail')
    index.querySelector('[aria-current=true]')?.focus({ preventScroll: true })
    if (!index.contains(document.activeElement)) index.focus()
  }
  index.tabIndex = -1
  const back = button(t('全部审阅记录'), showIndex, { class: 'review-record-back' })
  const output = e('div', { class: 'review-record-output', tabindex: -1 })
  pane.append(back, output)
  function markSelected() {
    for (const item of index.querySelectorAll('[data-draft]')) item.setAttribute('aria-current', String(Number(item.dataset.draft) === activeId))
  }
  function openRecord(id, round, focus = false) {
    activeId = id
    markSelected()
    body.classList.add('has-detail')
    if (focus) (narrow.matches ? back : output).focus({ preventScroll: true })
    const token = ++request
    output.replaceChildren(e('p', { role: 'status' }, t('正在读取审阅记录…')))
    detail(id, round).then(node => {
      if (modal.open && request === token) {
        output.replaceChildren(node)
        output.scrollTop = 0
        const opinion = commentId && node.querySelector('.review-highlight')
        if (opinion) {
          const earlier = opinion.closest('details')
          if (earlier) earlier.open = true
          opinion.scrollIntoView({ block: 'center' })
          commentId = undefined
        }
        if (focus && round) node.querySelector('select')?.focus({ preventScroll: true })
      }
    }).catch(error => {
      if (modal.open && request === token) output.replaceChildren(e('p', { role: 'alert' }, error.message),
        button(t('重试'), () => openRecord(id, round, true)))
    })
  }

  async function list() {
    index.replaceChildren(e('p', { role: 'status' }, t('正在读取审阅记录…')))
    try {
      records = await api(path + '/records')
      if (!modal.open) return
      if (!records.length) {
        index.replaceChildren(e('p', {}, t('暂无已结束的审阅记录。')))
        return
      }
      index.replaceChildren(e('div', { class: 'review-record-list' }, records.map(record =>
        button([e('strong', {}, pageTitle(record.title)), e('span', {}, states[record.state]),
          e('small', {}, userName(record.author, record.authorSuspended), ' · ', time(record.updated))], () => openRecord(record.draftId, undefined, true),
        { 'data-draft': record.draftId }))))
      markSelected()
      openFirstOnDesktop()
    } catch (error) {
      if (modal.open) index.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), list))
    }
  }

  async function detail(id, selected) {
    const { record, rounds, comments, published } = await api(`${path}/records/${id}`)
    const opinion = commentId && id === draftId && comments.find(item => item.id === commentId)
    if (opinion && !selected) selected = rounds.find(round => round.revision <= opinion.revision)?.id
    const current = selected ? rounds.find(round => round.id === selected) : rounds[0]
    if (selected && !current) throw new Error(t('找不到这次送审的记录'))
    const result = e('section', {},
      e('h3', {}, pageTitle(record.title)),
      e('p', {}, t`${states[record.state]} · 基于正式版 V${record.baseRevision} · 负责人 ${userName(record.author, record.authorSuspended)}`),
      record.state === 'abandoned' ? e('p', {}, t`${userName(record.actor, record.actorSuspended)} 于 ${time(record.updated)} 放弃本稿。原因：${record.reason}`) : null)
    if (current) {
      const picker = e('select', { 'aria-label': t('送审轮次'), onchange: () => openRecord(id, Number(picker.value), true) },
        rounds.map((round, i) => e('option', { value: round.id }, t`第 ${rounds.length - i} 轮 · ${states[round.state]} · ${time(round.created)}`)))
      picker.value = String(current.id)
      result.append(picker)
      const view = await api(`${path}/compare?draftId=${id}&roundId=${current.id}`)
      const round = view.round
      const content = e('div', { class: 'review-record-content' })
      const diff = () => content.replaceChildren(renderReviewDiff(view.before, view.after))
      const full = () => content.replaceChildren(renderContent(view.after.html))
      diff()
      result.append(e('p', {}, round.mode === 'all' ? t('全员通过') : t('任一人处理'), ' · ',
        personNames(round.reviewers, person => [personName(person), t('（'), decisions[person.decision], t('）')])),
      round.note ? e('p', {}, t('修改说明　') + round.note) : e('span'),
      e('div', { class: 'actions' }, button(t('与正式版比较'), diff), button(t('查看送审全文'), full)), content)
    } else if (published) {
      result.append(e('h4', {}, t('发布时的正文')), renderContent(published.html))
    } else {
      result.append(e('p', {}, t('此稿来自旧版，未保存本轮送审全文。')))
    }
    function eventList(events) {
      return e('ul', { class: 'review-record-events' }, events.map(event =>
        e('li', { class: opinion && event.id === commentId ? 'review-highlight' : null }, e('strong', {}, personName(event.author)), ' · ', actions[event.kind] ?? event.kind, ' · ', time(event.created),
          event.reviewer ? [' · ', personName(event.reviewer)] : '', event.section ? e('p', {}, event.section) : null,
          event.text ? e('p', {}, event.text) : null)))
    }
    const next = current ? rounds.findLast(round => round.revision > current.revision) : null
    const events = current ? comments.filter(event => event.revision >= current.revision && (!next || event.revision < next.revision)) : comments
    if (events.length) result.append(e('h4', {}, current ? t('本轮记录') : t('处理记录')), eventList(events))
    if (rounds.length) {
      const earlier = comments.filter(event => event.revision < rounds.at(-1).revision)
      if (earlier.length) result.append(e('details', {}, e('summary', {}, t('更早的处理记录')), eventList(earlier)))
    }
    return result
  }
  function openFirstOnDesktop() {
    if (!narrow.matches && !activeId && records.length) openRecord(records[0].draftId)
  }
  narrow.addEventListener('change', openFirstOnDesktop)
  modal.addEventListener('close', () => narrow.removeEventListener('change', openFirstOnDesktop), { once: true })
  void list()
  if (draftId) openRecord(draftId, roundId)
  modal.addEventListener('cancel', event => {
    if (narrow.matches && body.classList.contains('has-detail')) { event.preventDefault(); showIndex() }
  })
  return modal
}
