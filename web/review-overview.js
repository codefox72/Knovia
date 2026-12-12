import { api, button, dialog, element as e, notice } from './dom.js'
import { icon } from './icons.js'
import './review-overview.css'

const heading = '进行中的草稿'
const scopes = { all: '全部', mine: '我发起的', awaiting: '待我审阅' }
const empty = {
  all: '此空间暂无进行中的草稿。',
  mine: '你还没有发起进行中的草稿。',
  awaiting: '当前没有待你审阅的草稿。',
}
const dateTime = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })

function draftStatus(item) {
  if (item.state === 'draft') return '编写中'
  if (item.state === 'returned') return '已退回，待修改'
  const status = item.awaitingMe ? '待我审阅' : item.iApproved ? '我已同意，等待其他人' : '待审阅'
  return `${status} · ${item.approved}/${item.approved + item.waiting} 已同意`
}

function draftList(items, scope, openDraft) {
  if (!items.length) return e('p', { class: 'review-overview-empty' }, empty[scope])
  return e('ul', { class: 'review-overview-list' }, items.map(item => {
    const updated = new Date(item.updated * 1000)
    return e('li', {}, button([
      e('span', { class: 'review-overview-title' }, icon('file'), item.title),
      e('span', { class: 'review-overview-status', 'data-awaiting': item.awaitingMe || null }, draftStatus(item)),
      e('span', { class: 'review-overview-byline' }, e('span', {}, `${item.author.name} 发起`),
        e('time', { datetime: updated.toISOString() }, `${dateTime.format(updated)} 更新`)),
    ], () => openDraft(item), { class: 'review-overview-row' }))
  }))
}

export function reviewOverview(space, openDraft) {
  const path = `/api/spaces/${space.id}/review-drafts`
  const section = e('section', { class: 'review-overview', 'aria-label': heading, hidden: true })
  function hide() {
    section.hidden = true
    section.replaceChildren()
  }
  async function open(item) {
    try {
      await openDraft(item)
    } finally {
      if (section.isConnected) await loadRecent()
    }
  }
  async function loadRecent() {
    try {
      const result = await api(path)
      if (!result.canEdit) return hide()
      section.replaceChildren(e('header', {},
        e('h2', {}, icon('check'), heading, e('span', { class: 'review-overview-count' }, String(result.total))),
        button('查看全部', showAll, { class: 'review-overview-more' })),
      draftList(result.drafts, 'all', open))
      section.hidden = false
    } catch (error) {
      hide()
      if (section.isConnected && error.status !== 401 && error.status !== 404) notice(error.message)
    }
  }
  function showAll() {
    const list = e('div', { 'aria-live': 'polite' })
    const nav = e('div', { class: 'review-overview-filters', role: 'group', 'aria-label': '筛选草稿' })
    const modal = dialog(heading, [nav, list])
    modal.classList.add('review-overview-dialog')
    let request = 0
    let openingDraft = false
    async function choose(scope) {
      const current = ++request
      for (const option of nav.children) option.setAttribute('aria-pressed', String(option.dataset.scope === scope))
      list.replaceChildren(e('p', { class: 'review-overview-empty' }, '正在加载草稿…'))
      try {
        const result = await api(`${path}?scope=${scope}`)
        if (!modal.open || request !== current) return
        if (!result.canEdit) {
          hide()
          modal.close()
          return
        }
        list.replaceChildren(draftList(result.drafts, scope, item => {
          openingDraft = true
          modal.close()
          return open(item)
        }))
      } catch (error) {
        if (!modal.open || request !== current) return
        if (error.status === 401 || error.status === 404) {
          hide()
          modal.close()
        } else list.replaceChildren(e('p', { role: 'alert' }, error.message), button('重试', () => choose(scope)))
      }
    }
    for (const [scope, label] of Object.entries(scopes)) {
      nav.append(button(label, () => choose(scope), { 'data-scope': scope }))
    }
    modal.addEventListener('close', () => {
      if (!openingDraft && !section.hidden && section.isConnected) void loadRecent()
    })
    void choose('all')
  }
  void loadRecent()
  return section
}
