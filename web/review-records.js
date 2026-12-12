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

export function showReviewRecords(page, renderContent, { draftId, roundId } = {}) {
  const path = `/api/pages/${page.id}/review`
  const body = e('div', { class: 'review-records-body' })
  const modal = dialog('审阅记录', body)
  modal.classList.add('review-records-dialog')
  let request = 0

  function load(view) {
    const token = ++request
    body.replaceChildren(e('p', { role: 'status' }, '正在读取审阅记录…'))
    Promise.resolve().then(view).then(node => {
      if (modal.open && request === token) body.replaceChildren(node)
    }).catch(error => {
      if (modal.open && request === token) body.replaceChildren(e('p', { role: 'alert' }, error.message), button('重试', () => load(view)))
    })
  }

  async function list() {
    const records = await api(path + '/records')
    if (!records.length) return e('p', {}, '暂无已结束的审阅记录。')
    return e('div', { class: 'review-record-list' }, records.map(record =>
      button([e('strong', {}, record.title), e('span', {}, states[record.state]),
        e('small', {}, `${record.author} · ${time(record.updated)}`)], () => load(() => detail(record.draftId)))))
  }

  async function detail(id, selected) {
    const { record, rounds, comments, published } = await api(`${path}/records/${id}`)
    const current = selected ? rounds.find(round => round.id === selected) : rounds[0]
    if (selected && !current) throw new Error('找不到这次送审的记录')
    const result = e('section', {},
      button('全部审阅记录', () => load(list)),
      e('h3', {}, record.title),
      e('p', {}, `${states[record.state]} · 基于正式版 V${record.baseRevision} · 负责人 ${record.author}`),
      record.state === 'abandoned' ? e('p', {}, `${record.actor} 于 ${time(record.updated)} 放弃本稿。原因：${record.reason}`) : null)
    if (current) {
      const picker = e('select', { 'aria-label': '送审轮次', onchange: () => load(() => detail(id, Number(picker.value))) },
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
        e('li', {}, e('strong', {}, event.author.name), ' · ', actions[event.kind] ?? event.kind, ' · ', time(event.created),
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
  load(draftId ? () => detail(draftId, roundId) : list)
  return modal
}
