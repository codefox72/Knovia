import { t, locale } from './i18n.js'
import { api, appPath, button, dialog, element as e, form, htmlView, iconButton, input, notice, popoverMenu, userName, pageTitle } from './dom.js'
import { printDocument, renderBlocks } from './blocks.js'
import { switchIndicator, switchState } from './switch.js'
import { icon } from './icons.js'
import { refreshShareBadge } from './page-share-badge.js'
import { mountBlockLinks, sharedBlocks } from './block-links.js'
import { mountShareNavigation } from './share-navigation.js'
import { atExpiry, expired, expiryLabel, expiryPicker, expiryTime, shareSnapshot, shareStatuses, shareStatusFilter } from './share-expiry.js'
import { passwordPicker, promptSharePassword } from './share-password.js'
import { stalePreview, visitorPreview } from './share-preview.js'
import { fixedShareEditor } from './fixed-share.js'
import './external-shares.css'

const sharePath = (token, page = 0) => appPath('/share/' + encodeURIComponent(token) + (page ? '/' + page : ''))
const shareURL = (token, page) => new URL(sharePath(token, page), location.origin).href
const managerPath = (space, record) => `/api/spaces/${space}/shares/${record.id}`
const shareState = {
  included: t('已加入分享'), available: t('可邀请'), pending: t('等待答复'), approved: t('已同意'), declined: t('已拒绝'), withdrawn: t('已撤回'),
}

function loadError(box, error, reload) {
  box.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重新加载'), reload))
}

function pageLabels(pages) {
  const counts = new Map()
  const labels = new Map()
  for (const page of pages) {
    const title = pageTitle(page.title)
    labels.set(page.id, title)
    counts.set(title, (counts.get(title) || 0) + 1)
  }
  for (const [id, title] of labels) {
    if (counts.get(title) > 1) labels.set(id, t`${title}（#${id}）`)
  }
  return labels
}

async function copyLink(token, page) {
  const url = shareURL(token, page)
  try {
    await navigator.clipboard.writeText(url)
    notice(t('分享链接已复制'))
  } catch {
    const box = input('url', { readonly: true, value: url, 'aria-label': t('分享地址') })
    dialog(t('复制分享链接'), box)
    box.select()
  }
}

function revocationMessage(settings) {
  const sources = settings?.ancestorShares || []
  if (sources.length) {
    const named = sources.find(source => source.title)
    const via = named ? `《${named.title}》${sources.length > 1 ? t('等上级页面') : ''}` : t('上级页面的分享')
    return t`独立分享已取消，本页仍通过${via}对外公开。`
  }
  return settings?.otherDirectShare || settings?.share?.token
    ? t('这条分享已取消，本页仍通过其他独立链接对外公开。') : t('分享已取消')
}

async function confirmRevoke(space, original, after) {
  const { shares } = await api(`/api/spaces/${space}/shares`)
  const record = shares.find(item => item.id === original.id)
  async function refresh() {
    void refreshShareBadge()
    const id = (record || original).pageId
    const settings = id ? await shareSnapshot(`/api/pages/${id}/share`).catch(() => null) : null
    const message = revocationMessage(settings)
    await after(settings, message)
    notice(message)
  }
  if (!record) return refresh()
  const confirm = button(t('确认取消分享'), async () => {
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
  const modal = dialog(t('取消站外分享'), [
    e('p', {}, t`取消 ${record.creatorName} 对「${pageTitle(record.title)}」的分享？这条链接及其章节地址将立即失效。`),
    e('div', { class: 'actions end-actions' }, button(t('返回'), () => modal.close()), confirm),
  ])
}

function ancestorShareSection(sources, pageId, now, timers) {
  function copyChapter(source) {
    if (!source.token || expired(source, now)) return null
    const copy = button(t('复制本页的章节链接'), () => expired(source, now) ? copy.remove() : copyLink(source.token, pageId))
    if (source.expiresAt) timers.push(atExpiry(source.expiresAt, now, () => copy.remove()))
    return copy
  }
  return e('section', { class: 'share-sources', 'aria-label': t('上级页面分享') },
    e('h3', {}, t('上级页面分享')),
    e('ul', {}, sources.map(source => e('li', {},
      e('span', {}, source.title ? t`本页已包含在《${source.title}》的站外分享中。` : t('本页已通过上级页面对外公开。')),
      copyChapter(source)))),
    sources.some(source => source.token) ? e('p', { class: 'share-help' },
      t('章节链接会直接打开本页。持有链接的人也能浏览这份上级分享中的其他章节。')) : null)
}

function chapterPickerTree(pages, direct, collapsed) {
  const list = e('ul', { class: 'share-picker-tree', 'aria-label': t('子页面层级') })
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
    const trail = page.parentTrail?.map(pageTitle).join(' › ') || (!labels.has(page.parent) && page.parentTitle)
    const selectable = page.state === 'available'
    const state = direct && page.state === 'included' ? t('已分享') : direct && page.state === 'available' ? '' : shareState[page.state]
    const details = e('span', { class: 'share-page-info' }, e('strong', {}, title), trail ? e('small', {}, t`上级「${trail}」`) : null)
    const author = () => !direct && page.author ? [userName(page.author, page.authorSuspended), ' · '] : null
    const status = e('span', { class: 'share-tree-status' },
      e('span', {}, author(), state),
      selectable ? e('span', { class: 'share-pending' }, direct ? t('待加入') : [author(), t('待邀请')]) : null)
    const choice = selectable ? e('label', { class: 'share-page-choice' },
      input('pages', { type: 'checkbox', value: page.id, 'aria-label': direct ? t`选择《${title}》` : t`邀请《${title}》的作者` }), details, status)
      : e('div', { class: 'share-page-choice' }, details, status)
    const row = e('div', { class: 'share-tree-row' })
    row.style.setProperty('--level', Math.max(depth - 1, 0))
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
        toggle.setAttribute('aria-label', t`${children.hidden ? t('展开') : t('收起')}《${title}》的子页面`)
      }
      syncToggle()
      row.append(toggle)
    } else {
      row.append(e('span', { class: 'share-tree-marker', 'aria-hidden': true }))
    }
    row.append(choice)
    const item = e('li', { 'aria-level': depth, 'data-unavailable-ancestor': direct && ['pending', 'withdrawn', 'declined'].includes(page.state) ? shareState[page.state] : null }, row, children)
    const parentList = groups.get(parent) || list
    parentList.append(item)
  }
  return list
}

function shareChapterPicker(pages, direct, onSelection) {
  const heading = direct ? t('选择子页面') : t('邀请其他作者的子页面')
  const header = e('div', { class: 'share-section-heading' }, e('h3', {}, heading))
  const section = e('section', { class: 'share-candidates', 'aria-label': heading }, header)
  if (!pages.length) {
    section.append(e('p', { class: 'share-help' }, direct ? t('暂无可选择的子页面。') : t('暂无其他成员创建的可邀请子页面。')))
    return section
  }
  const list = chapterPickerTree(pages, direct, new Set())
  // Published ancestors allow selection below them. Unpublished ancestors with a consent decision do not.
  for (const box of list.querySelectorAll('[data-unavailable-ancestor] ul input[name=pages]')) {
    box.disabled = true
    box.closest('label').querySelector('.share-tree-status').textContent = t('上级页面') + box.closest('[data-unavailable-ancestor]').dataset.unavailableAncestor
  }
  const items = new Map()
  for (const row of list.querySelectorAll('.share-tree-row')) {
    const item = row.parentElement
    const checkbox = row.querySelector('input:enabled')
    items.set(item, { item, row, checkbox, parent: items.get(item.parentElement.closest('li')), eligible: checkbox ? 1 : 0, explicit: false })
  }
  // Include collapsed rows and traverse through read-only rows without making them selectable.
  const bottomUp = [...items.values()].reverse()
  for (const node of bottomUp) {
    if (node.parent) node.parent.eligible += node.eligible
  }
  const total = [...items.values()].filter(node => node.checkbox).length
  const all = total ? input('selectAll', { type: 'checkbox' }) : null
  const summary = e('span', { class: 'share-selection-count', 'aria-live': 'polite', title: t('仅统计本次可选择的子页面') })
  const selectionLabel = direct ? t('待加入') : t('待邀请')
  if (all) {
    all.setAttribute('aria-label', direct ? t('全选可加入的子页') : t('全选可邀请的子页'))
    summary.textContent = t`${selectionLabel} 0 / ${total} 页`
    header.append(e('div', { class: 'share-tree-tools' }, e('label', { class: 'share-select-all' }, all, t('全选')), summary))
  }
  section.append(list)

  function refreshSelection() {
    const ids = []
    for (const node of bottomUp) node.selectedBelow = 0
    for (const node of bottomUp) {
      const included = node.checkbox && (node.explicit || (direct && node.selectedBelow > 0))
      const selected = node.selectedBelow + Number(Boolean(included))
      if (included) ids.push(Number(node.checkbox.value))
      if (node.checkbox) {
        node.checkbox.checked = selected === node.eligible
        node.checkbox.indeterminate = selected > 0 && selected < node.eligible
        node.row.toggleAttribute('data-pending', Boolean(included))
      }
      if (node.parent) node.parent.selectedBelow += selected
    }
    if (all) {
      all.checked = ids.length === total
      all.indeterminate = ids.length > 0 && ids.length < total
      summary.textContent = t`${selectionLabel} ${ids.length} / ${total} 页`
    }
    onSelection(ids.reverse())
  }

  function setBranch(root, checked) {
    for (const box of root.querySelectorAll('input[name=pages]:enabled')) {
      const node = items.get(box.closest('li'))
      // An invitation targets an author explicitly. Direct sharing also includes the ancestors of selected pages.
      node.explicit = checked && (!direct || node.eligible === 1)
    }
  }

  for (const node of bottomUp) {
    if (!node.checkbox || node.eligible < 2) continue
    const title = node.row.querySelector('.share-page-info strong').textContent
    node.row.append(button(t('仅选本页'), () => {
      setBranch(node.item, false)
      node.explicit = true
      refreshSelection()
    }, { class: 'share-only-page', 'aria-label': t('仅选本页：') + title, title: t('仅选择本页，清除该分支下的待选项') }))
  }
  section.addEventListener('change', ({ target }) => {
    setBranch(target === all ? list : target.closest('li'), target.checked)
    refreshSelection()
  })
  return section
}

export async function managePageShare(page) {
  const box = e('div', { class: 'page-share-settings' }, t('正在读取分享设置…'))
  const modal = dialog(t('页面分享'), box)
  modal.classList.add('page-sharing-dialog')
  const heading = modal.querySelector('header h2')
  const title = e('div', { class: 'share-heading' })
  heading.replaceWith(title)
  title.append(heading, e('strong', {}, pageTitle(page.title)))
  const close = modal.querySelector('header button')
  close.prepend(e('span', { class: 'share-mobile-back', 'aria-hidden': true }, t('‹ 关闭')))
  const path = `/api/pages/${page.id}/share`
  const timers = []
  function clearTimers() {
    for (const cancel of timers.splice(0)) cancel()
  }
  modal.addEventListener('close', clearTimers)
  async function load() {
    try { show(await shareSnapshot(path)) } catch (error) { loadError(box, error, load) }
  }
  function show(settings, configuring = false, feedback = '', initial = null) {
    if (!modal.open) return
    const { share: current, canShare, canAddChapters: direct, pages, ancestorShares = [], otherDirectShare } = settings
    clearTimers()
    const { now } = settings
    const replacing = expired(current, now)
    async function onExpiry() {
      if (!modal.open || (!body.isConnected && !current.fixed)) return
      clearTimers()
      modal.querySelector('header .share-link-section')?.remove()
      const pending = e('p', { role: 'status' }, t('正在读取分享设置…'))
      box.replaceChildren(pending)
      void refreshShareBadge()
      try {
        const fresh = await shareSnapshot(path)
        if (!modal.open || !pending.isConnected) return
        // A different tab may have extended or replaced the link. Never
        // re-enable the address for the same deadline or start a retry loop.
        if (fresh.share?.id === current.id && fresh.share.expiresAt === current.expiresAt) {
          fresh.share = { ...fresh.share, expired: true, token: undefined }
        }
        show(fresh, configuring)
      } catch (error) {
        if (modal.open && pending.isConnected) loadError(box, error, load)
      }
    }
    if (current?.expiresAt && !replacing) timers.push(atExpiry(current.expiresAt, now, onExpiry))
    const record = replacing ? null : current
    const inherited = ancestorShares.length > 0
    modal.querySelector('header .share-link-section')?.remove()
    const body = e('div', { class: 'share-form-body' })
    if (feedback) body.append(e('p', { class: 'share-help', role: 'status' }, feedback))
    const sources = []
    if (inherited) sources.push(ancestorShareSection(ancestorShares, page.id, now, timers))
    if (otherDirectShare) sources.push(e('p', { class: 'share-help' }, t('其他分享者也创建了本页的独立链接。')))
    body.append(...sources)
    if (!canShare || (inherited && !current && !configuring)) {
      if (canShare) {
        body.append(e('section', { class: 'share-independent' }, e('h3', {}, t('本页的独立分享')),
          e('p', { class: 'share-help' }, t('使用单独的链接分享本页及选定的子页面，可独立撤销。')),
          button(t('创建独立分享'), () => {
            show(settings, true)
            box.querySelector('input[name=scope]:checked')?.focus()
          })))
      } else {
        body.append(e('p', { class: 'share-help' }, t('站外分享未开启或你没有分享权限。')))
      }
      box.replaceChildren(body)
      return
    }
    const editor = e('form', { class: 'page-share-form' })
    let visitorHint
    if (replacing) {
      body.append(e('p', { class: 'share-reset', role: 'status' },
        t`链接已到期（${expiryTime(current.expiresAt)}）。新链接仅分享当前页面，旧地址和子页面授权不会恢复。`))
    } else if (record?.token && !record.paused) {
      const url = shareURL(record.token)
      close.before(e('div', { class: 'share-link-section' }, e('h3', {}, inherited ? t('本页的独立分享') : t('公开链接')),
        e('div', { class: 'share-link-bar' }, icon('link'), input('address', { readonly: true, value: url, 'aria-label': t('分享地址') }),
          button(t('复制链接'), () => expired(record, now) ? onExpiry() : copyLink(record.token)),
          e('a', { href: url, target: '_blank', rel: 'noopener', 'aria-label': t('打开公开页') }, t('打开 ↗')))))
    } else {
      if (inherited) body.append(e('h3', {}, t('本页的独立分享')))
      visitorHint = e('p', { class: 'share-help' }, record?.paused ? t('这条分享链接已暂停。') : t('访客通过链接即可阅读本页最新正式内容，无需登录。'))
      body.append(visitorHint)
    }
    let guest
    function fixed() {
      guest?.cancel()
      return fixedShareEditor({
        box, page, settings, sources, timers, reload: load, show, initial, back: () => show(settings, true),
        revoke: () => confirmRevoke(page.space, current, load),
      })
    }
    if (current?.fixed) return fixed()
    if (!current) body.append(button(t('固定版本分享'), fixed))
    const rootOnly = input('scope', { type: 'radio', value: 'root', checked: !record?.descendants })
    const include = input('scope', { type: 'radio', value: 'children', checked: record?.descendants })
    if (!replacing) body.append(e('fieldset', { class: 'share-scope' }, e('legend', {}, t('分享范围')),
      e('div', { class: 'share-scope-options' }, e('label', {}, rootOnly, t('仅当前页面')), e('label', {}, include, t('包含子页面')))))
    const picker = e('div', { class: 'share-picker-host' })
    const children = e('div', { class: 'share-children-settings' })
    let help
    if (direct) help = record?.descendants && !record.selectedOnly ? t('此链接已包含你创建的子页。勾选其他子页可直接加入分享。') : t('勾选父页面会选中其下所有可选页面。所选页面及其上级的正式内容将公开。')
    else help = record?.descendants && record.selectedOnly ? t('已选子页中，你创建或已获作者授权的页面仍可访问。') : t('你创建且可阅读的子页会随分享加入。其他成员的子页须由作者同意。')
    children.append(e('p', { class: 'share-help share-tree-help' }, help), picker)
    const auto = direct ? input('autoNewChildren', { type: 'checkbox', role: 'switch', checked: record?.autoNewChildren, 'aria-describedby': 'share-auto-help' }) : null
    if (auto) {
      const state = document.createTextNode(switchState(auto.checked))
      auto.addEventListener('change', () => { state.data = switchState(auto.checked) })
      children.append(e('div', { class: 'share-auto-setting' },
        e('label', {}, t('自动加入新增子页面'), switchIndicator(state, auto)),
        e('p', { class: 'share-help', id: 'share-auto-help' }, t('开启后，任何人在已分享页面下新建或复制的子页都会公开。关闭后，已加入的子页会保留。'))))
    }
    const warning = e('p', { class: 'share-reset', role: 'status', hidden: true },
      t('保存后，这条链接将只分享当前页，现有子页面邀请和授权都会清除，已选择的子页也会移除。'))
    const errorBox = e('div', { class: 'share-error', role: 'alert', hidden: true })
    const expiry = expiryPicker(record, now, settings.sharePolicy?.maxDays)
    const password = passwordPicker(current, settings.sharePolicy?.requirePassword)
    body.append(children, warning, expiry.node, password.node, errorBox)
    const submit = e('button', { type: 'submit', class: 'primary' })
    const cancel = current ? button(inherited ? t('取消独立分享') : t('取消分享'), () => confirmRevoke(page.space, current,
      (fresh, message) => fresh ? show(fresh, false, message) : load()), { class: 'share-revoke' })
      : button(inherited ? t('返回') : t('取消'), () => inherited ? show(settings) : modal.close(), { class: 'share-cancel' })
    const footer = e('footer', { class: 'share-footer' }, cancel, submit)
    editor.append(body, footer)
    box.replaceChildren(editor)
    let selected = []
    let ready = false
    let loading = false
    let saving = false
    let stale = false
    let counted = false
    guest = visitorPreview(page, value => { counted = value; update() }, timers)
    errorBox.before(guest.node)
    function previewScope() {
      if (stale) return
      const scope = { id: current?.id, descendants: include.checked }
      if (replacing) scope.replaceExpired = true
      if (include.checked) {
        scope.action = direct ? 'add' : 'invite'
        scope.pages = selected
      }
      guest.update(scope)
    }
    function displayPages(items) {
      picker.replaceChildren(shareChapterPicker(items, direct, ids => { selected = ids; previewScope(); update() }))
      ready = true
    }
    function update() {
      const withChildren = include.checked
      const n = withChildren ? selected.length : 0
      children.hidden = !withChildren
      const protection = password.read()
      if (visitorHint && !record?.paused) visitorHint.hidden = withChildren || protection.protectedLink
      warning.hidden = !record?.descendants || withChildren
      const { valid, changed } = expiry.read()
      const dirty = !record || changed || protection.changed || withChildren !== record.descendants || n > 0 ||
        (withChildren && auto && auto.checked !== !!record.autoNewChildren)
      const submitLabel = replacing ? t('生成新链接') : n && !direct ? (record ? t('保存并发送邀请') : t('创建链接并发送邀请'))
        : record ? t('保存更改') : inherited ? t('创建独立分享链接') : t('创建分享链接')
      // WebKit cancels a click if input blur replaces its submit text node.
      if (submit.textContent !== submitLabel) submit.textContent = submitLabel
      submit.disabled = saving || stale || !counted || !valid || !protection.valid || !dirty || (withChildren && !ready)
    }
    async function preview() {
      if (loading || ready || stale || !include.checked) return
      loading = true
      picker.replaceChildren(e('p', { class: 'share-help', role: 'status' }, t('正在读取子页面…')))
      try {
        const result = await api(path + '?candidates=1')
        if (!editor.isConnected) return
        if (!result.canShare || result.sharePolicy?.revision !== settings.sharePolicy?.revision || !!result.canAddChapters !== !!direct || result.share?.id !== record?.id || result.share?.expiresAt !== record?.expiresAt ||
            result.share?.accessGeneration !== record?.accessGeneration || result.share?.descendants !== record?.descendants || result.share?.autoNewChildren !== record?.autoNewChildren) {
          stale = true
          throw new Error(t('分享设置已变化，请重新加载。'))
        }
        displayPages(result.pages || [])
      } catch (error) {
        if (stale || stalePreview(error)) {
          stale = true
          guest.invalidate()
        }
        if (editor.isConnected) loadError(picker, error, stale ? load : preview)
      } finally { loading = false; update() }
    }
    expiry.node.addEventListener('input', update)
    password.node.addEventListener('input', update)
    if (pages) displayPages(pages)
    editor.addEventListener('change', event => {
      if (event.target === rootOnly || event.target === include) previewScope()
      update()
      if (include.checked && !ready) void preview()
    })
    editor.addEventListener('submit', async event => {
      event.preventDefault()
      if (submit.disabled) return
      const selectedExpiry = expiry.read()
      const protection = password.read()
      if (!selectedExpiry.valid || !protection.valid) return
      const previous = replacing ? { id: current.id, replaceExpired: true }
        : record ? { id: record.id, expected: { descendants: record.descendants, autoNewChildren: !!record.autoNewChildren } }
          : { expectedAbsent: true }
      const options = { ...previous, ...selectedExpiry.options, ...protection.options, descendants: include.checked }
      if (settings.sharePolicy) options.expectedPolicyRevision = settings.sharePolicy.revision
      if (record) options.expectedExpiresAt = record.expiresAt
      if (auto) options.autoNewChildren = include.checked && auto.checked
      if (include.checked) {
        options.action = direct ? 'add' : 'invite'
        if (direct && selected.length) options.expectedAvailable = true
        options.pages = selected
      }
      saving = true
      editor.inert = true
      errorBox.hidden = true
      update()
      try {
        const result = await shareSnapshot(path, { method: 'PUT', body: options })
        show(result)
        void refreshShareBadge()
        notice(selected.length && !direct && include.checked ? t('分享邀请已发送') : record ? t('分享设置已保存') : t('分享链接已生成'))
      } catch (error) {
        stale = stalePreview(error)
        if (stale) guest.invalidate()
        errorBox.replaceChildren(e('span', {}, error.message))
        if (stale) errorBox.append(button(t('重新加载'), load))
        errorBox.hidden = false
        errorBox.scrollIntoView({ block: 'nearest' })
      } finally { saving = false; editor.inert = false; update() }
    })
    previewScope()
    update()
    if (include.checked && !ready) void preview()
  }
  await load()
}

export function shareInvitationDetails(id, expected) {
  const path = `/api/shares/${id}/invitation`
  const box = e('div', { class: 'share-invitation' }, t('正在读取分享邀请…'))
  let version = 0, snapshot
  async function load() {
    const current = ++version
    if (expected) {
      box.hidden = true
      if (document.hidden) return
    }
    try {
      const invitation = await api(path)
      if (current === version) show(invitation)
    } catch (error) {
      if (current === version) failed(error)
    }
  }
  box.refresh = load
  function failed(error) {
    snapshot = undefined
    box.hidden = false
    if (expected && (!error || [403, 404, 409].includes(error.status))) {
      box.replaceChildren(e('p', { role: 'status' }, t('这条通知已失效或你已无权查看。')))
    } else loadError(box, error, load)
  }
  function show(invitation) {
    if (!box.isConnected) return
    if (expected) {
      // This endpoint is per share. A later invitation can reuse the same
      // URL, but must never inherit a reader's unsubmitted choices.
      if (invitation.shareId !== id || invitation.invitationId !== expected) return failed()
      box.hidden = false
      const next = JSON.stringify(invitation)
      if (snapshot === next) return
      snapshot = next
    }
    const labels = pageLabels(invitation.pages)
    const list = e('ul', { class: 'share-page-list' }, invitation.pages.map(page => {
      const title = labels.get(page.id)
      const version = invitation.fixed ? t`版本 ${page.revision} · ${'#' + page.historyId}` : ''
      const pageLink = page.unreadable ? title : invitation.fixed && page.canHistory !== false ? e('a', {
        href: appPath(`/?page=${page.id}&version=${page.historyId}`), target: '_blank', rel: 'noopener',
      }, title) : e('a', {
        href: appPath(`/?page=${page.id}`), target: '_blank', rel: 'noopener', title: t('在新标签页查看正式页面'),
      }, title)
      const row = e('li', {}, e('span', { class: 'share-page-info' }, e('strong', {}, pageLink),
        e('small', {}, [version, shareState[page.state]].filter(Boolean).join(' · '))))
      if (page.state === 'pending' || page.state === 'approved') {
        const options = page.state === 'pending'
          ? [['', t('暂不处理')], ['approved', t('同意分享')], ['declined', t('拒绝邀请')]]
          : [['', t('保留授权')], ['withdrawn', t('撤回授权')]]
        row.append(e('div', { class: 'share-decision', role: 'radiogroup', 'aria-label': t`《${title}》的授权决定` },
          options.map(([value, label]) => e('label', {},
            input(String(page.id), { type: 'radio', value, checked: value === '' }), label))))
      }
      return row
    }))
    box.replaceChildren(e('p', {}, t`${invitation.sharer} 邀请你将以下页面加入「${pageTitle(invitation.title)}」的站外分享。`),
      e('p', { class: 'share-help' }, expiryLabel(invitation.expiresAt)),
      ...(invitation.passwordProtected ? [e('p', { class: 'share-help' }, t('需要访问密码'))] : []),
      e('p', {}, invitation.fixed ? t('仅授权这里列出的固定版本。后续修改需重新授权，你可随时撤回。') : t('同意后，持有链接的访客可持续阅读该页最新正式内容。你可以在空间概览或个人资料的「收到的分享邀请」中撤回授权。')))
    if (!list.querySelector('input')) { box.append(list); return }
    const editor = form(async (_, data) => {
      const decisions = []
      for (const [pageId, state] of data) {
        if (state) {
          const id = Number(pageId)
          const version = invitation.fixed ? { historyId: invitation.pages.find(p => p.id === id).historyId } : {}
          decisions.push({ pageId: id, ...version, state })
        }
      }
      if (!decisions.length) return
      saveError.remove()
      const current = ++version
      try {
        const saved = await api(path, { method: 'PATCH', body: { invitationId: invitation.invitationId, decisions } })
        if (current === version) show(saved)
        else if (box.isConnected) void load()
        void refreshShareBadge()
        notice(t('授权决定已保存'))
      } catch (error) {
        // A focus check may have advanced the read version while keeping
        // this exact form. Never transfer its error to a replacement.
        if (!editor.isConnected) return
        if (!expected || (error.status && error.status < 500)) {
          ++version // A delayed GET cannot undo an authorization rejection.
          failed(error)
          return
        }
        // A lost response can follow a successful write. Read the result
        // before offering to retry, without repeating the mutation.
        if (!error.status) await load()
        if (!editor.isConnected) return
        submit.before(saveError)
        saveError.textContent = t('暂时无法完成操作，请稍后重试。')
        submit.textContent = t('重试')
      }
    }, [list], t('保存授权决定'))
    const saveError = e('p', { role: 'alert' })
    const submit = editor.querySelector('[type=submit]')
    submit.disabled = true
    editor.addEventListener('change', () => { submit.disabled = !list.querySelector('input:checked:not([value=""])') })
    box.append(editor)
  }
  void load()
  return box
}

export function spaceShares(space) {
  const list = e('div', { class: 'space-share-list' })
  const filter = shareStatusFilter()
  const rows = e('div')
  let cancelExpiry
  let snapshot
  function display() {
    rows.replaceChildren()
    cancelExpiry?.()
    const { shares, now } = snapshot
    let nextChange = Infinity
    for (const record of shares) {
      const statuses = shareStatuses(record, now)
      if (!statuses.expired && record.expiresAt) {
        nextChange = Math.min(nextChange, record.expiresAt - (statuses.active && !statuses.soon ? 86400 : 0))
      }
      if (filter.value !== 'all' && !statuses[filter.value]) continue
      const details = [record.creatorName, record.descendants ? (record.selectedOnly ? t('包含选定的子页面') : t('包含分享者创建及获授权的子页面')) : t('仅本页'),
        new Date(record.created * 1000).toLocaleString(locale), ...Object.values(statuses), expiryLabel(record.expiresAt)]
      if (record.fixed) details.push(t('固定版本分享'))
      if (record.passwordProtected) details.push(t('需要访问密码'))
      const row = e('article', { class: 'space-share-row' }, e('div', {},
        e('strong', {}, pageTitle(record.title)), e('small', {}, details.join(' · '))))
      if (record.token && statuses.active) row.append(button(t('复制链接'), () => shareStatuses(record, now).active ? copyLink(record.token) : display()))
      row.append(button(t('取消分享'), () => confirmRevoke(space.id, record, refresh)))
      rows.append(row)
    }
    if (Number.isFinite(nextChange)) cancelExpiry = atExpiry(nextChange, now, display)
    if (!rows.childElementCount) rows.append(e('p', {}, t('暂无站外分享')))
  }
  queueMicrotask(() => list.closest('dialog')?.addEventListener('close', () => cancelExpiry?.()))
  filter.addEventListener('change', display)
  async function refresh() {
    try {
      snapshot = await shareSnapshot(`/api/spaces/${space.id}/shares`)
      if (!list.isConnected) return
      list.replaceChildren(filter, rows)
      display()
    } catch (error) { list.replaceChildren(e('p', {}, error.message), button(t('重试'), refresh)) }
  }
  void refresh()
  return list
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
  text.textContent = t`分享者：${name}`
  svg.append(text)
  const layer = e('div', { class: 'share-watermark', 'aria-hidden': 'true' })
  layer.style.backgroundImage = 'url("data:image/svg+xml,' + encodeURIComponent(new XMLSerializer().serializeToString(svg)) + '")'
  return layer
}

function chapterTree(token, root, current, chapters) {
  const list = e('ul', { class: 'share-file-list' })
  const branches = new Map(chapters.map(chapter => [chapter.id, e('ul')]))
  for (const chapter of chapters) {
    const href = sharePath(token, chapter.id === root ? 0 : chapter.id)
    const target = chapter.id === root ? list : branches.get(chapter.parent)
    target?.append(e('li', {}, e('a', { href, 'aria-current': chapter.id === current ? 'page' : null }, pageTitle(chapter.title)), branches.get(chapter.id)))
  }
  return list
}

export async function openPublicPage(host, path, brand) {
  const match = /^\/share\/([\w-]+)(?:\/(\d+))?\/?$/.exec(path)
  const unavailable = () => {
    document.title = t('分享链接不可用 · Knovia')
    host.replaceChildren(e('main', { class: 'public-share-unavailable' }, brand(), e('h1', {}, t('分享链接不可用')),
      e('p', {}, t('请联系分享人，重新获取可用的链接。'))))
  }
  if (!match) { unavailable(); return }
  const [, token, chapter] = match
  try {
    const { page, chapters, rootId, creatorName, descendants } = await api('/api/public/' + token + (chapter ? '/' + chapter : ''))
    const body = htmlView(page.html, { scopedURLs: true })
    renderBlocks(body)
    const parent = page.id !== rootId && page.parent ? e('a', {
      class: 'share-up', href: sharePath(token, page.parent === rootId ? 0 : page.parent),
    }, t('返回上级页面')) : null
    const documentBody = e('article', { class: 'public-document' }, brand(), parent, e('h1', {}, pageTitle(page.title)),
      e('div', { class: 'share-credits' }, e('p', { class: 'share-byline' }, t`分享者：${creatorName}`),
        button(t('打印为 PDF'), printDocument, { class: 'share-print' })), body)
    const files = descendants ? chapterTree(token, rootId, page.id, chapters) : null
    const reading = e('main', { class: 'public-reading' }, documentBody, watermark(creatorName))
    host.replaceChildren(reading)
    mountShareNavigation(reading, files, body)
    const links = mountBlockLinks(body, sharePath(token, page.id === rootId ? 0 : page.id), () => sharedBlocks(body, page.blockSeed))
    const more = iconButton('more', t('更多'), () => popoverMenu(more, t('段落操作'), [
      button(t('复制定位链接'), links.copySelected),
    ], 'end'), { class: 'icon-button share-block-menu', 'aria-haspopup': 'menu', 'aria-expanded': 'false' })
    documentBody.querySelector('.share-credits').append(more)
    links.follow(new URLSearchParams(location.search))
    document.title = `${pageTitle(page.title)} · Knovia`
  } catch (error) {
    if (error.status !== 401) { unavailable(); return }
    promptSharePassword(host, path, brand, () => openPublicPage(host, path, brand), document.body.hasAttribute('data-share-locked'))
  }
}
