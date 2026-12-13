import { api, appPath, button, dialog, element as e, field, form, htmlView, input, notice } from './dom.js'
import { renderBlocks } from './editor.js'
import { icon } from './icons.js'
import './external-shares.css'

const sharePath = (token, page = 0) => appPath('/share/' + encodeURIComponent(token) + (page ? '/' + page : ''))
const shareURL = token => new URL(sharePath(token), location.origin).href
const managerPath = (space, record) => `/api/spaces/${space}/shares/${record.id}`
const shareState = {
  included: '已加入分享', available: '可邀请', pending: '等待答复', approved: '已同意', declined: '已拒绝', withdrawn: '已撤回',
}

function loadError(box, error, reload) {
  box.replaceChildren(e('p', { role: 'alert' }, error.message), button('重新加载', reload))
}

let statusRequest = 0

export function pageShareBadge(pageId) {
  const badge = e('span', { class: 'page-share-badge', 'data-page-id': pageId, hidden: true,
    title: '持有站外分享链接的访客可阅读本页最新正式内容' }, icon('link'), '已对外分享')
  // renderPage attaches the byline during this turn.
  queueMicrotask(() => { if (badge.isConnected) void refreshShareBadge() })
  return badge
}

async function refreshShareBadge() {
  const badge = document.querySelector('.page-share-badge')
  if (!badge || document.hidden) return
  const request = ++statusRequest
  try {
    const { shared } = await api(`/api/pages/${badge.dataset.pageId}/share-status`)
    if (request === statusRequest && badge.isConnected) badge.hidden = !shared
  } catch (error) {
    if (request === statusRequest && [401, 403, 404].includes(error.status)) badge.hidden = true
  }
}

export function watchPageShareStatus() {
  window.addEventListener('focus', refreshShareBadge)
  document.addEventListener('visibilitychange', refreshShareBadge)
  window.setInterval(refreshShareBadge, 15000)
}

function pageLabels(pages) {
  const counts = new Map()
  for (const { title } of pages) counts.set(title, (counts.get(title) || 0) + 1)
  return new Map(pages.map(({ id, title }) => [id, counts.get(title) > 1 ? `${title}（#${id}）` : title]))
}

async function copyLink(token) {
  const url = shareURL(token)
  try {
    await navigator.clipboard.writeText(url)
    notice('分享链接已复制')
  } catch {
    const box = input('url', { readonly: true, value: url, 'aria-label': '分享地址' })
    dialog('复制分享链接', box)
    box.select()
  }
}

async function confirmRevoke(space, recordID, after) {
  const { shares } = await api(`/api/spaces/${space}/shares`)
  const record = shares.find(item => item.id === recordID)
  if (!record) {
    void refreshShareBadge()
    await after()
    notice('这条分享已取消')
    return
  }
  const confirm = button('确认取消分享', async () => {
    if (confirm.disabled) return
    confirm.disabled = true
    try {
      await api(managerPath(space, record), { method: 'DELETE' })
    } catch (error) {
      confirm.disabled = false
      if (error.status !== 404) throw error
    }
    modal.close()
    void refreshShareBadge()
    await after()
    notice('分享已取消')
  }, { class: 'primary' })
  const modal = dialog('取消站外分享', [
    e('p', {}, `取消 ${record.creatorName} 对「${record.title}」的分享？这条链接及其章节地址将立即失效。`),
    e('div', { class: 'actions end-actions' }, button('返回', () => modal.close()), confirm),
  ])
}

function chapterPickerTree(pages, direct, collapsed) {
  const list = e('ul', { class: 'share-picker-tree', 'aria-label': '子页面层级' })
  const labels = pageLabels(pages)
  const groups = new Map()
  for (const page of pages) {
    const parent = page.treeParent ?? page.parent
    if (labels.has(parent) && !groups.has(parent)) groups.set(parent, e('ul'))
  }
  for (const page of pages) {
    const title = labels.get(page.id)
    const children = groups.get(page.id)
    const parent = page.treeParent ?? page.parent
    const depth = page.depth || (labels.has(parent) ? 2 : 1)
    const trail = page.parentTrail?.join(' › ') || (!labels.has(page.parent) && page.parentTitle)
    const state = direct && page.state === 'available' ? '可加入' : shareState[page.state]
    const details = e('span', { class: 'share-page-info' }, e('strong', {}, title),
      e('small', {}, [page.author, state, trail && `上级「${trail}」`].filter(Boolean).join(' · ')))
    const selectable = direct ? page.state !== 'included' : page.state === 'available'
    const choice = selectable ? e('label', { class: 'share-page-choice' },
      input('pages', { type: 'checkbox', value: page.id, 'aria-label': direct ? `选择《${title}》` : `邀请《${title}》的作者` }), details) : details
    const row = e('div', { class: 'share-tree-row' })
    row.style.setProperty('--level', Math.min(depth - 1, 6))
    if (children) {
      children.id = `share-children-${page.id}`
      const toggle = button(icon('chevronRight'), () => {
        if (collapsed.has(page.id)) collapsed.delete(page.id)
        else collapsed.add(page.id)
        syncToggle()
      }, { class: 'icon-button share-tree-toggle', 'aria-controls': children.id })
      function syncToggle() {
        children.hidden = collapsed.has(page.id)
        toggle.setAttribute('aria-expanded', String(!children.hidden))
        toggle.setAttribute('aria-label', `${children.hidden ? '展开' : '收起'}《${title}》的子页面`)
      }
      syncToggle()
      row.append(toggle)
    } else {
      row.append(e('span', { class: 'share-tree-marker', 'aria-hidden': true }))
    }
    row.append(choice)
    const item = e('li', {}, row, children)
    const parentList = groups.get(parent) || list
    parentList.append(item)
  }
  return list
}

function shareCandidates(record, direct) {
  const path = `/api/shares/${record.id}/candidates`
  const body = e('div', {}, '正在读取子页面…')
  const collapsed = new Set()
  async function load() {
    try { show((await api(path)).pages) } catch (error) { loadError(body, error, load) }
  }
  function show(pages) {
    if (!pages.length) {
      body.replaceChildren(e('p', {}, direct ? '暂无可选择的子页面。' : '暂无其他成员创建的可邀请子页面。'))
      return
    }
    const list = chapterPickerTree(pages, direct, collapsed)
    const choices = [...list.querySelectorAll('input[name=pages]')]
    if (!choices.length) {
      body.replaceChildren(list)
      return
    }
    const all = direct && input('selectAll', { type: 'checkbox' })
    const errorText = e('p', { role: 'alert', hidden: true })
    const editor = form(async (_, data) => {
      const selected = data.getAll('pages').map(Number)
      if (!selected.length) return
      try {
        show((await api(path, { method: 'POST', body: { pages: selected, action: direct ? 'add' : 'invite', expectedIndexable: record.indexable } })).pages)
        notice(direct ? '所选子页面已加入分享' : '分享邀请已发送')
        void refreshShareBadge()
      } catch (error) {
        errorText.textContent = error.message
        errorText.hidden = false
      }
    }, [all ? field('全选现有子页', all) : null, list, errorText], direct ? '加入分享' : '发送分享邀请')
    const submit = editor.querySelector('[type=submit]')
    submit.disabled = true
    editor.addEventListener('change', event => {
      if (all && event.target === all) choices.forEach(choice => { choice.checked = all.checked })
      if (direct && event.target.name === 'pages') {
        let item = event.target.closest('li')
        if (event.target.checked) {
          while ((item = item.parentElement.closest('li'))) {
            const ancestor = item.querySelector(':scope > .share-tree-row input')
            if (ancestor) ancestor.checked = true
          }
        } else {
          item.querySelectorAll('ul input').forEach(choice => { choice.checked = false })
        }
      }
      const count = choices.filter(choice => choice.checked).length
      if (all) {
        all.checked = count === choices.length
        all.indeterminate = count > 0 && count < choices.length
      }
      submit.disabled = count === 0
      errorText.hidden = true
    })
    body.replaceChildren(editor)
  }
  void load()
  const heading = direct ? '选择分享的子页面' : '子页面与邀请'
  return e('section', { class: 'share-candidates', 'aria-label': heading }, e('h3', {}, heading),
    e('p', {}, direct ? '选择深层子页会同时勾选它的上级。点击「加入分享」后，所选页面即可对外访问。' : '勾选其他成员的子页面，邀请作者逐页确认。沿途的上级页面都加入分享后，访客即可打开该章节。'), body)
}

export async function managePageShare(page) {
  const box = e('div', { class: 'page-share-settings' }, '正在读取分享设置…')
  const modal = dialog('页面分享', box)
  modal.classList.add('page-sharing-dialog')
  const path = `/api/pages/${page.id}/share`
  async function load() {
    try { show(await api(path)) } catch (error) { loadError(box, error, load) }
  }
  function show({ share: record, canShare, canAddChapters }) {
    if (!modal.open) return
    if (!canShare) {
      box.textContent = '页面作者、工作区管理员和本空间管理员可以发起站外分享。'
      return
    }
    const descendants = input('descendants', { type: 'checkbox', checked: record?.descendants, 'aria-describedby': 'share-children-help' })
    const auto = canAddChapters && input('autoNewChildren', { type: 'checkbox', checked: record?.autoNewChildren,
      disabled: !descendants.checked, 'aria-describedby': 'share-auto-help' })
    if (auto) descendants.addEventListener('change', () => { auto.disabled = !descendants.checked })
    const indexable = input('indexable', { type: 'checkbox', checked: record?.indexable })
    const reset = e('p', { class: 'share-reset', role: 'status', hidden: true },
      canAddChapters ? '保存后会清除已选择的子页、邀请和授权。请按新的范围重新选择。' : '保存后，现有子页面邀请和授权都会清除。再次分享其他作者的页面时，需要重新邀请并取得同意。')
    const settings = form(async values => {
      const previous = record ? { id: record.id, expected: { descendants: record.descendants, indexable: record.indexable } }
        : { expectedAbsent: true }
      if (record && (canAddChapters || record.autoNewChildren)) previous.expected.autoNewChildren = !!record.autoNewChildren
      try {
        const options = { ...previous, descendants: !!values.descendants, indexable: !!values.indexable }
        if (canAddChapters) options.autoNewChildren = !!values.autoNewChildren
        show(await api(path, { method: 'PUT', body: options }))
        void refreshShareBadge()
        notice(record ? '分享设置已保存' : '分享链接已生成')
      } catch (error) { loadError(box, error, load) }
    }, [
      field(canAddChapters ? '选择要分享的子页面' : (record?.selectedOnly && record.descendants ? '包含子页面' : '包含我创建的子页面'), descendants),
      e('small', { id: 'share-children-help' }, canAddChapters ? (record?.descendants && !record.selectedOnly
        ? '此链接已自动包含你创建的子页。其他子页可逐页直接加入。'
        : '默认仅分享本页。开启并保存后，可逐页选择现有子页。')
        : record?.descendants && record.selectedOnly ? '已选子页中，你创建或已获作者授权的页面仍可访问。重新关闭再开启此选项，可自动包含你创建的子页。'
        : '默认仅分享本页。开启后，你创建且可阅读的子页面会随新增、移入或移出更新。其他作者创建的页面需逐页邀请并取得同意。'),
      auto ? e('div', { class: 'share-auto-setting' }, field('自动加入新增子页面', auto),
        e('small', { id: 'share-auto-help' }, '开启后，任何人在已分享页面下新建或复制的子页都会对外公开。之前未选的页面仍需手动加入。关闭后，已加入的子页会保留。')) : null,
      field('允许搜索引擎索引', indexable),
      reset,
    ], record ? '保存分享设置' : '生成分享链接')
    box.replaceChildren(e('p', {}, '生成链接后，持有链接的人无需登录，即可阅读本页最新正式内容，即使本页在站内设有访问限制。'), settings)
    if (!record) return
    const actions = e('div', { class: 'actions' })
    if (record.token && !record.paused) {
      const url = shareURL(record.token)
      box.append(input('address', { value: url, readonly: true, 'aria-label': '分享地址' }))
      actions.append(button('复制链接', () => copyLink(record.token)), e('a', { href: url, target: '_blank', rel: 'noopener' }, '打开公开页'))
    }
    actions.append(button('取消分享', () => confirmRevoke(page.space, record.id, load)))
    box.append(actions)
    const candidates = record.descendants && !record.paused ? shareCandidates(record, canAddChapters) : null
    if (candidates) box.append(candidates)
    settings.addEventListener('change', () => {
      reset.hidden = !(record.descendants && (!descendants.checked || (!record.indexable && indexable.checked)))
      if (candidates) candidates.hidden = !descendants.checked || indexable.checked !== record.indexable
    })
  }
  await load()
}

export async function showShareInvitation(id, onClose) {
  const path = `/api/shares/${id}/invitation`
  const box = e('div', { class: 'share-invitation' }, '正在读取分享邀请…')
  const modal = dialog('站外分享邀请', box)
  if (onClose) modal.addEventListener('close', onClose, { once: true })
  async function load() {
    try { show(await api(path)) } catch (error) { loadError(box, error, load) }
  }
  function show(invitation) {
    if (!modal.open) return
    const labels = pageLabels(invitation.pages)
    const list = e('ul', { class: 'share-page-list' }, invitation.pages.map(page => {
      const title = labels.get(page.id)
      const pageLink = page.unreadable ? title : e('a', {
        href: appPath(`/?page=${page.id}`), target: '_blank', rel: 'noopener', title: '在新标签页查看正式页面',
      }, title)
      const row = e('li', {}, e('span', { class: 'share-page-info' }, e('strong', {}, pageLink),
        e('small', {}, shareState[page.state])))
      if (page.state === 'pending' || page.state === 'approved') {
        const options = page.state === 'pending'
          ? [['', '暂不处理'], ['approved', '同意分享'], ['declined', '拒绝邀请']]
          : [['', '保留授权'], ['withdrawn', '撤回授权']]
        row.append(e('div', { class: 'share-decision', role: 'radiogroup', 'aria-label': `《${title}》的授权决定` },
          options.map(([value, label]) => e('label', {},
            input(String(page.id), { type: 'radio', value, checked: value === '' }), label))))
      }
      return row
    }))
    box.replaceChildren(e('p', {}, `${invitation.sharer} 邀请你将以下页面加入「${invitation.title}」的站外分享。`),
      e('p', {}, '同意后，持有链接的访客可持续阅读该页最新正式内容。你可以在空间概览或个人资料的「收到的分享邀请」中撤回授权。',
        invitation.indexable ? '此链接允许搜索引擎索引。' : '此链接要求搜索引擎不索引页面。'))
    if (!list.querySelector('input')) { box.append(list); return }
    const editor = form(async (_, data) => {
      const decisions = []
      for (const [pageId, state] of data) {
        if (state) decisions.push({ pageId: Number(pageId), state })
      }
      if (!decisions.length) return
      try {
        show(await api(path, { method: 'PATCH', body: { invitationId: invitation.invitationId, decisions } }))
        void refreshShareBadge()
        notice('授权决定已保存')
      } catch (error) { loadError(box, error, load) }
    }, [list], '保存授权决定')
    const submit = editor.querySelector('[type=submit]')
    submit.disabled = true
    editor.addEventListener('change', () => { submit.disabled = !list.querySelector('input:checked:not([value=""])') })
    box.append(editor)
  }
  await load()
}

function shareInvitationList(space) {
  const list = e('div', { class: 'space-share-list' }, '正在读取邀请…')
  async function refresh() {
    try {
      const { invitations } = await api(space ? `/api/share-invitations?space=${space.id}` : '/api/share-invitations')
      list.replaceChildren(...invitations.map(item => e('article', { class: 'space-share-row' }, e('div', {},
        e('strong', {}, item.title), e('small', {}, `${item.sharer} · ${item.pages.length} 个页面`)),
      button('处理邀请', () => showShareInvitation(item.shareId, refresh)))))
      if (!invitations.length) list.append(e('p', {}, '暂无收到的分享邀请'))
    } catch (error) { loadError(list, error, refresh) }
  }
  void refresh()
  return list
}

export function receivedShareInvitations(space) {
  return e('section', { class: space ? 'overview-list' : 'settings-card', 'aria-label': '收到的分享邀请' },
    e('h2', {}, '收到的分享邀请'), shareInvitationList(space))
}

export function showReceivedShareInvitations() {
  dialog('收到的分享邀请', shareInvitationList())
}

export function spaceShares(space) {
  const box = e('section', { class: 'overview-list space-shares', 'aria-label': '站外分享' })
  const list = e('div', { class: 'space-share-list' })
  box.append(e('h2', {}, '站外分享'), list)
  async function refresh() {
    try {
      const { shares } = await api(`/api/spaces/${space.id}/shares`)
      if (!shares.length) { list.replaceChildren(e('p', {}, '暂无站外分享')); return }
      list.replaceChildren(...shares.map(record => {
        const details = [record.creatorName, record.descendants ? (record.selectedOnly ? '包含选定的子页面' : '包含分享者创建及获授权的子页面') : '仅本页',
          new Date(record.created * 1000).toLocaleString('zh-CN')]
        if (record.paused) details.push('已暂停')
        const row = e('article', { class: 'space-share-row' }, e('div', {},
          e('strong', {}, record.title), e('small', {}, details.join(' · '))))
        if (record.token && !record.paused) row.append(button('复制链接', () => copyLink(record.token)))
        row.append(button('取消分享', () => confirmRevoke(space.id, record.id, refresh)))
        return row
      }))
    } catch (error) { list.replaceChildren(e('p', {}, error.message), button('重试', refresh)) }
  }
  void refresh()
  return box
}

function watermark(name) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  const text = document.createElementNS(ns, 'text')
  const width = Math.max(260, Math.min(650, (name.length + 6) * 16))
  svg.setAttribute('width', String(width))
  svg.setAttribute('height', '154')
  text.setAttribute('x', '12')
  text.setAttribute('y', '110')
  text.setAttribute('transform', 'rotate(-20 20 105)')
  text.setAttribute('font-size', '16')
  text.setAttribute('font-family', 'sans-serif')
  text.setAttribute('fill', '#777')
  text.textContent = `分享者：${name}`
  svg.append(text)
  const layer = e('div', { class: 'share-watermark', 'aria-hidden': 'true' })
  layer.style.backgroundImage = 'url("data:image/svg+xml,' + encodeURIComponent(new XMLSerializer().serializeToString(svg)) + '")'
  return layer
}

function chapterTree(token, root, current, chapters) {
  const list = e('ul')
  const branches = new Map(chapters.map(chapter => [chapter.id, e('ul')]))
  for (const chapter of chapters) {
    const href = sharePath(token, chapter.id === root ? 0 : chapter.id)
    const target = chapter.id === root ? list : branches.get(chapter.parent)
    target?.append(e('li', {}, e('a', { href, 'aria-current': chapter.id === current ? 'page' : null }, chapter.title), branches.get(chapter.id)))
  }
  return e('nav', { class: 'share-chapters', 'aria-label': '章节目录' }, e('h2', {}, '章节目录'), list)
}

export async function openPublicPage(host, path, brand) {
  const match = /^\/share\/([\w-]+)(?:\/(\d+))?\/?$/.exec(path)
  const unavailable = () => {
    document.title = '分享不可用 · Knovia'
    host.replaceChildren(e('main', { class: 'public-document' }, brand(), e('h1', {}, '此分享链接已失效或页面不可访问')))
  }
  if (!match) { unavailable(); return }
  const [, token, chapter] = match
  try {
    const { page, chapters, rootId, creatorName, descendants } = await api('/api/public/' + token + (chapter ? '/' + chapter : ''))
    const body = htmlView(page.html, { scopedURLs: true })
    renderBlocks(body)
    const parent = page.id !== rootId && page.parent ? e('a', {
      class: 'share-up', href: sharePath(token, page.parent === rootId ? 0 : page.parent),
    }, '返回上级页面') : null
    const documentBody = e('article', { class: 'public-document' }, brand(), parent, e('h1', {}, page.title),
      e('p', { class: 'share-byline' }, `分享者：${creatorName}`), body)
    host.replaceChildren(e('main', { class: 'public-reading' }, descendants ? chapterTree(token, rootId, page.id, chapters) : null,
      documentBody, watermark(creatorName)))
    document.title = `${page.title} · Knovia`
  } catch { unavailable() }
}
