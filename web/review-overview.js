import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, notice, personName, pageTitle } from './dom.js'
import { icon } from './icons.js'
import './review-overview.css'

const heading = t('进行中的草稿')
const scopes = { all: t('全部'), mine: t('我发起的'), awaiting: t('待我审阅') }
const empty = {
  all: t('此空间暂无进行中的草稿。'),
  mine: t('你还没有发起进行中的草稿。'),
  awaiting: t('当前没有待你审阅的草稿。'),
}
const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })

function draftStatus(item) {
  if (item.state === 'draft') return t('编写中')
  if (item.state === 'returned') return t('已退回，待修改')
  const status = item.awaitingMe ? t('待我审阅') : item.iApproved ? t('我已同意，等待其他人') : t('待审阅')
  return t`${status} · ${item.approved}/${item.approved + item.waiting} 已同意`
}

function draftList(items, scope, openDraft) {
  if (!items.length) return e('p', { class: 'review-overview-empty' }, empty[scope])
  return e('ul', { class: 'review-overview-list' }, items.map(item => {
    const updated = new Date(item.updated * 1000)
    return e('li', {}, button([
      e('span', { class: 'review-overview-title' }, icon('file'), pageTitle(item.title)),
      e('span', { class: 'review-overview-status', 'data-awaiting': item.awaitingMe || null }, draftStatus(item)),
      e('span', { class: 'review-overview-byline' }, e('span', {}, t`${personName(item.author)} 发起`),
        e('time', { datetime: updated.toISOString() }, t`${dateTime.format(updated)} 更新`)),
    ], () => openDraft(item), { class: 'review-overview-row' }))
  }))
}

export function reviewOverview(space, openDraft) {
  const path = `/api/spaces/${space.id}/review-drafts`
  const section = e('section', { class: 'overview-task', 'aria-label': heading, hidden: true })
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
      section.replaceChildren(button([heading, e('span', {}, t`${result.total} 项`), icon('chevronRight')], showAll,
        { class: 'overview-task-button', 'aria-haspopup': 'dialog' }))
      section.hidden = false
    } catch (error) {
      hide()
      if (section.isConnected && error.status !== 401 && error.status !== 404) notice(error.message)
    }
  }
  function showAll() {
    const list = e('div', { 'aria-live': 'polite' })
    const nav = e('div', { class: 'review-overview-filters', role: 'group', 'aria-label': t('筛选草稿') })
    const modal = dialog(heading, [nav, list])
    modal.classList.add('review-overview-dialog')
    let request = 0
    let openingDraft = false
    async function choose(scope) {
      const current = ++request
      for (const option of nav.children) option.setAttribute('aria-pressed', String(option.dataset.scope === scope))
      list.replaceChildren(e('p', { class: 'review-overview-empty' }, t('正在加载草稿…')))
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
        } else list.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => choose(scope)))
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
