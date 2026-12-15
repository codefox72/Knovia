import { api, button, dialog, element as e } from './dom.js'
import { renderReviewDiff } from './history.js'
import './review-records.css'

const states = {
  published: '已发布', abandoned: '已放弃', pending: '待审阅', draft: '编写中',
  withdrawn: '已撤回', returned: '已退回', transferred: '已转交',
}
const actions = {
  submit: '提交审阅', publish: '批准发布', return: '退回修改', withdraw: '撤回送审',
  transfer: '转交草稿', comment: '添加意见',
}
const decisions = { approved: '已同意', returned: '已退回', pending: '未表决' }
const time = seconds => new Date(seconds * 1000).toLocaleString('zh-CN', { hour12: false })

export function showReviewRecords(page, renderContent, { draftId, roundId, commentId } = {}) {
  const path = `/api/pages/${page.id}/review`
  const index = e('nav', { class: 'review-record-index', 'aria-label': '全部审阅记录' })
  const pane = e('div', { class: 'review-record-pane' })
  const body = e('div', { class: 'review-records-body' }, index, pane)
  const modal = dialog('审阅记录', body)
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
  const back = button('全部审阅记录', showIndex, { class: 'review-record-back' })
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
    output.replaceChildren(e('p', { role: 'status' }, '正在读取审阅记录…'))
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
        button('重试', () => openRecord(id, round, true)))
    })
  }

  async function list() {
    index.replaceChildren(e('p', { role: 'status' }, '正在读取审阅记录…'))
    try {
      records = await api(path + '/records')
      if (!modal.open) return
      if (!records.length) {
        index.replaceChildren(e('p', {}, '暂无已结束的审阅记录。'))
        return
      }
      index.replaceChildren(e('div', { class: 'review-record-list' }, records.map(record =>
        button([e('strong', {}, record.title), e('span', {}, states[record.state]),
          e('small', {}, `${record.author} · ${time(record.updated)}`)], () => openRecord(record.draftId, undefined, true),
        { 'data-draft': record.draftId }))))
      markSelected()
      openFirstOnDesktop()
    } catch (error) {
      if (modal.open) index.replaceChildren(e('p', { role: 'alert' }, error.message), button('重试', list))
    }
  }

  async function detail(id, selected) {
    const { record, rounds, comments, published } = await api(`${path}/records/${id}`)
    const opinion = commentId && id === draftId && comments.find(item => item.id === commentId)
    if (opinion && !selected) selected = rounds.find(round => round.revision <= opinion.revision)?.id
    const current = selected ? rounds.find(round => round.id === selected) : rounds[0]
    if (selected && !current) throw new Error('找不到这次送审的记录')
    const result = e('section', {},
      e('h3', {}, record.title),
      e('p', {}, `${states[record.state]} · 基于正式版 V${record.baseRevision} · 负责人 ${record.author}`),
      record.state === 'abandoned' ? e('p', {}, `${record.actor} 于 ${time(record.updated)} 放弃本稿。原因：${record.reason}`) : null)
    if (current) {
      const picker = e('select', { 'aria-label': '送审轮次', onchange: () => openRecord(id, Number(picker.value), true) },
        rounds.map((round, i) => e('option', { value: round.id }, `第 ${rounds.length - i} 轮 · ${states[round.state]} · ${time(round.created)}`)))
      picker.value = String(current.id)
      result.append(picker)
      const view = await api(`${path}/compare?draftId=${id}&roundId=${current.id}`)
      const round = view.round
      const content = e('div', { class: 'review-record-content' })
      const diff = () => content.replaceChildren(renderReviewDiff(view.before, view.after))
      const full = () => content.replaceChildren(renderContent(view.after.html))
      diff()
      result.append(e('p', {}, round.mode === 'all' ? '全员通过' : '任一人处理', ' · ',
        round.reviewers.map(person => person.name + '（' + decisions[person.decision] + '）').join('、')),
      round.note ? e('p', {}, '修改说明　' + round.note) : e('span'),
      e('div', { class: 'actions' }, button('与正式版比较', diff), button('查看送审全文', full)), content)
    } else if (published) {
      result.append(e('h4', {}, '发布时的正文'), renderContent(published.html))
    } else {
      result.append(e('p', {}, '此稿来自旧版，未保存本轮送审全文。'))
    }
    function eventList(events) {
      return e('ul', { class: 'review-record-events' }, events.map(event =>
        e('li', { class: opinion && event.id === commentId ? 'review-highlight' : null }, e('strong', {}, event.author.name), ' · ', actions[event.kind] ?? event.kind, ' · ', time(event.created),
          event.reviewer ? ' · ' + event.reviewer.name : '', event.section ? e('p', {}, event.section) : null,
          event.text ? e('p', {}, event.text) : null)))
    }
    const next = current ? rounds.findLast(round => round.revision > current.revision) : null
    const events = current ? comments.filter(event => event.revision >= current.revision && (!next || event.revision < next.revision)) : comments
    if (events.length) result.append(e('h4', {}, current ? '本轮记录' : '处理记录'), eventList(events))
    if (rounds.length) {
      const earlier = comments.filter(event => event.revision < rounds.at(-1).revision)
      if (earlier.length) result.append(e('details', {}, e('summary', {}, '更早的处理记录'), eventList(earlier)))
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
