import { api, appPath, button, dialog, element as e, form, htmlView, input, notice } from './dom.js'
import { renderBlocks } from './editor.js'
import { icon } from './icons.js'
import './external-shares.css'

const sharePath = (token, page = 0) => appPath('/share/' + encodeURIComponent(token) + (page ? '/' + page : ''))
const shareURL = (token, page) => new URL(sharePath(token, page), location.origin).href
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

async function copyLink(token, page) {
  const url = shareURL(token, page)
  try {
    await navigator.clipboard.writeText(url)
    notice('分享链接已复制')
  } catch {
    const box = input('url', { readonly: true, value: url, 'aria-label': '分享地址' })
    dialog('复制分享链接', box)
    box.select()
  }
}

function revocationMessage(settings) {
  const sources = settings?.ancestorShares || []
  if (sources.length) {
    const named = sources.find(source => source.title)
    const via = named ? `《${named.title}》${sources.length > 1 ? '等上级页面' : ''}` : '上级页面的分享'
    return `独立分享已取消，本页仍通过${via}对外公开。`
  }
  return settings?.otherDirectShare || settings?.share?.token
    ? '这条分享已取消，本页仍通过其他独立链接对外公开。' : '分享已取消'
}

async function confirmRevoke(space, original, after) {
  const { shares } = await api(`/api/spaces/${space}/shares`)
  const record = shares.find(item => item.id === original.id)
  async function refresh() {
    void refreshShareBadge()
    const id = (record || original).pageId
    const settings = id ? await api(`/api/pages/${id}/share`).catch(() => null) : null
    const message = revocationMessage(settings)
    await after(settings, message)
    notice(message)
  }
  if (!record) return refresh()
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
    await refresh()
  }, { class: 'primary' })
  const modal = dialog('取消站外分享', [
    e('p', {}, `取消 ${record.creatorName} 对「${record.title}」的分享？这条链接及其章节地址将立即失效。`),
    e('div', { class: 'actions end-actions' }, button('返回', () => modal.close()), confirm),
  ])
}

function ancestorShareSection(sources, pageId) {
  return e('section', { class: 'share-sources', 'aria-label': '上级页面分享' },
    e('h3', {}, '上级页面分享'),
    e('ul', {}, sources.map(source => e('li', {},
      e('span', {}, source.title ? `本页已包含在《${source.title}》的站外分享中。` : '本页已通过上级页面对外公开。'),
      source.token ? button('复制本页的章节链接', () => copyLink(source.token, pageId)) : null))),
    sources.some(source => source.token) ? e('p', { class: 'share-help' },
      '章节链接会直接打开本页。持有链接的人也能浏览这份上级分享中的其他章节。') : null)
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
    const selectable = direct ? page.state !== 'included' : page.state === 'available'
    const state = direct && page.state === 'included' ? '已分享' : direct && page.state === 'available' ? '' : shareState[page.state]
    const details = e('span', { class: 'share-page-info' }, e('strong', {}, title), trail ? e('small', {}, `上级「${trail}」`) : null)
    const status = e('span', { class: 'share-tree-status' },
      e('span', {}, [direct ? '' : page.author, state].filter(Boolean).join(' · ')),
      selectable ? e('span', { class: 'share-pending' }, direct ? '待加入' : [page.author, '待邀请'].filter(Boolean).join(' · ')) : null)
    const choice = selectable ? e('label', { class: 'share-page-choice' },
      input('pages', { type: 'checkbox', value: page.id, 'aria-label': direct ? `选择《${title}》` : `邀请《${title}》的作者` }), details, status)
      : e('div', { class: 'share-page-choice' }, details, status)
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

function shareChapterPicker(pages, direct, onSelection) {
  const heading = direct ? '选择子页面' : '邀请其他作者的子页面'
  const header = e('div', { class: 'share-section-heading' }, e('h3', {}, heading))
  const section = e('section', { class: 'share-candidates', 'aria-label': heading }, header)
  if (!pages.length) {
    section.append(e('p', { class: 'share-help' }, direct ? '暂无可选择的子页面。' : '暂无其他成员创建的可邀请子页面。'))
    return section
  }
  const list = chapterPickerTree(pages, direct, new Set())
  const choices = [...list.querySelectorAll('input[name=pages]')]
  const all = direct && choices.length ? input('selectAll', { type: 'checkbox' }) : null
  if (all) header.append(e('label', { class: 'share-select-all' }, all, '全选可加入的子页'))
  section.append(list)
  section.addEventListener('change', ({ target }) => {
    if (all && target === all) choices.forEach(choice => { choice.checked = all.checked })
    if (direct && target.name === 'pages') {
      let item = target.closest('li')
      if (target.checked) {
        while ((item = item.parentElement.closest('li'))) {
          const ancestor = item.querySelector(':scope > .share-tree-row input')
          if (ancestor) ancestor.checked = true
        }
      } else {
        item.querySelectorAll('ul input').forEach(choice => { choice.checked = false })
      }
    }
    const selected = choices.filter(choice => choice.checked)
    if (all) {
      all.checked = selected.length === choices.length
      all.indeterminate = selected.length > 0 && selected.length < choices.length
    }
    onSelection(selected.map(choice => Number(choice.value)))
  })
  return section
}

export async function managePageShare(page) {
  const box = e('div', { class: 'page-share-settings' }, '正在读取分享设置…')
  const modal = dialog('页面分享', box)
  modal.classList.add('page-sharing-dialog')
  const heading = modal.querySelector('header h2')
  const title = e('div', { class: 'share-heading' })
  heading.replaceWith(title)
  title.append(heading, e('strong', {}, page.title))
  const path = `/api/pages/${page.id}/share`
  async function load() {
    try { show(await api(path)) } catch (error) { loadError(box, error, load) }
  }
  function show(settings, configuring = false, feedback = '') {
    if (!modal.open) return
    const { share: record, canShare, canAddChapters: direct, pages, ancestorShares = [], otherDirectShare } = settings
    const inherited = ancestorShares.length > 0
    const body = e('div', { class: 'share-form-body' })
    if (feedback) body.append(e('p', { class: 'share-help', role: 'status' }, feedback))
    if (inherited) body.append(ancestorShareSection(ancestorShares, page.id))
    if (otherDirectShare) body.append(e('p', { class: 'share-help' }, '其他分享者也创建了本页的独立链接。'))
    if (!canShare || (inherited && !record && !configuring)) {
      if (canShare) {
        body.append(e('section', { class: 'share-independent' }, e('h3', {}, '本页的独立分享'),
          e('p', { class: 'share-help' }, '使用单独的链接分享本页及选定的子页面，可独立撤销。'),
          button('创建独立分享', () => {
            show(settings, true)
            box.querySelector('input[name=scope]:checked')?.focus()
          })))
      } else {
        body.append(e('p', { class: 'share-help' }, '页面作者、工作区管理员和本空间管理员可以发起站外分享。'))
      }
      box.replaceChildren(body)
      return
    }
    const editor = e('form', { class: 'page-share-form' })
    if (record?.token && !record.paused) {
      const url = shareURL(record.token)
      body.append(e('div', { class: 'share-link-section' }, e('h3', {}, inherited ? '本页的独立分享' : '公开链接'),
        e('div', { class: 'share-link-bar' }, icon('link'), input('address', { readonly: true, value: url, 'aria-label': '分享地址' }),
          button('复制链接', () => copyLink(record.token)),
          e('a', { href: url, target: '_blank', rel: 'noopener', 'aria-label': '打开公开页' }, '打开 ↗'))))
    } else {
      if (inherited) body.append(e('h3', {}, '本页的独立分享'))
      body.append(e('p', { class: 'share-help' }, record?.paused ? '这条分享链接已暂停。' : '访客通过链接即可阅读本页最新正式内容，无需登录。'))
    }
    const rootOnly = input('scope', { type: 'radio', value: 'root', checked: !record?.descendants })
    const include = input('scope', { type: 'radio', value: 'children', checked: record?.descendants })
    body.append(e('fieldset', { class: 'share-scope' }, e('legend', {}, '分享范围'),
      e('div', { class: 'share-scope-options' }, e('label', {}, rootOnly, '仅当前页面'), e('label', {}, include, '包含子页面'))))
    const picker = e('div')
    const children = e('div', { class: 'share-children-settings' })
    let help
    if (direct) help = record?.descendants && !record.selectedOnly ? '此链接已包含你创建的子页。勾选其他子页可直接加入分享。' : '勾选深层子页时，会同时选中它的上级页面。'
    else help = record?.descendants && record.selectedOnly ? '已选子页中，你创建或已获作者授权的页面仍可访问。' : '你创建且可阅读的子页会随分享加入。其他成员的子页须由作者同意。'
    children.append(e('p', { class: 'share-help' }, help), picker)
    const auto = direct ? input('autoNewChildren', { type: 'checkbox', role: 'switch', checked: record?.autoNewChildren, 'aria-describedby': 'share-auto-help' }) : null
    if (auto) children.append(e('div', { class: 'share-auto-setting' },
      e('label', {}, '自动加入新增子页面', auto),
      e('p', { class: 'share-help', id: 'share-auto-help' }, '开启后，任何人在已分享页面下新建或复制的子页都会公开。关闭后，已加入的子页会保留。')))
    const warning = e('p', { class: 'share-reset', role: 'status', hidden: true },
      '保存后，这条链接将只分享当前页，现有子页面邀请和授权都会清除，已选择的子页也会移除。')
    const errorBox = e('div', { class: 'share-error', role: 'alert', hidden: true })
    body.append(children, warning, errorBox)
    const submit = e('button', { type: 'submit', class: 'primary' })
    const count = e('span', { class: 'share-selection-count', 'aria-live': 'polite' })
    const cancel = record ? button(inherited ? '取消独立分享' : '取消分享', () => confirmRevoke(page.space, record,
      (fresh, message) => fresh ? show(fresh, false, message) : load()), { class: 'share-revoke' })
      : button(inherited ? '返回' : '取消', () => inherited ? show(settings) : modal.close(), { class: 'share-cancel' })
    const footer = e('footer', { class: 'share-footer' }, record ? cancel : null, count, record ? null : cancel, submit)
    editor.append(body, footer)
    box.replaceChildren(editor)
    let selected = []
    let ready = false
    let loading = false
    let saving = false
    let stale = false
    function displayPages(items) {
      picker.replaceChildren(shareChapterPicker(items, direct, ids => { selected = ids; update() }))
      ready = true
    }
    function update() {
      const withChildren = include.checked
      const n = withChildren ? selected.length : 0
      children.hidden = !withChildren
      warning.hidden = !record?.descendants || withChildren
      const dirty = !record || withChildren !== record.descendants || n > 0 ||
        (withChildren && auto && auto.checked !== !!record.autoNewChildren)
      count.textContent = n ? `${n} 个子页待${direct ? '加入' : '邀请'}` : ''
      submit.textContent = n && !direct ? (record ? '保存并发送邀请' : '创建链接并发送邀请')
        : record ? '保存更改' : inherited ? '创建独立分享链接' : '创建分享链接'
      submit.disabled = saving || stale || !dirty || (withChildren && !ready)
    }
    async function preview() {
      if (loading || ready || stale || !include.checked) return
      loading = true
      picker.replaceChildren(e('p', { class: 'share-help', role: 'status' }, '正在读取子页面…'))
      try {
        const result = await api(path + '?candidates=1')
        if (!editor.isConnected) return
        if (!result.canShare || !!result.canAddChapters !== !!direct || result.share?.id !== record?.id ||
            result.share?.descendants !== record?.descendants || result.share?.autoNewChildren !== record?.autoNewChildren) {
          stale = true
          throw new Error('分享设置已变化，请重新加载。')
        }
        displayPages(result.pages || [])
      } catch (error) {
        if (editor.isConnected) loadError(picker, error, stale ? load : preview)
      } finally { loading = false; update() }
    }
    if (pages) displayPages(pages)
    editor.addEventListener('change', () => { update(); if (include.checked && !ready) void preview() })
    editor.addEventListener('submit', async event => {
      event.preventDefault()
      if (submit.disabled) return
      const previous = record ? { id: record.id, expected: { descendants: record.descendants, autoNewChildren: !!record.autoNewChildren } } : { expectedAbsent: true }
      const options = { ...previous, descendants: include.checked }
      if (auto) options.autoNewChildren = include.checked && auto.checked
      if (include.checked) {
        options.action = direct ? 'add' : 'invite'
        options.pages = selected
      }
      saving = true
      editor.inert = true
      errorBox.hidden = true
      update()
      try {
        const result = await api(path, { method: 'PUT', body: options })
        show(result)
        void refreshShareBadge()
        notice(selected.length && !direct && include.checked ? '分享邀请已发送' : record ? '分享设置已保存' : '分享链接已生成')
      } catch (error) {
        stale = [403, 404, 409].includes(error.status)
        errorBox.replaceChildren(e('span', {}, error.message))
        if (stale) errorBox.append(button('重新加载', load))
        errorBox.hidden = false
        errorBox.scrollIntoView({ block: 'nearest' })
      } finally { saving = false; editor.inert = false; update() }
    })
    update()
    if (include.checked && !ready) void preview()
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
      e('p', {}, '同意后，持有链接的访客可持续阅读该页最新正式内容。你可以在空间概览或个人资料的「收到的分享邀请」中撤回授权。'))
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
        row.append(button('取消分享', () => confirmRevoke(space.id, record, refresh)))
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
