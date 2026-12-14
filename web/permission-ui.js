import { api, button, dialog, element as e, form, iconButton, input, notice } from './dom.js'
import { icon } from './icons.js'
import { select } from './select.js'
import './page-permissions.css'

const roles = [['view', '可查看'], ['edit', '可编辑'], ['none', '不可查看']]
const roleNames = new Map([...roles, ['inherit', '继承上级']])
const roleName = role => roleNames.get(role) ?? roleNames.get('none')
const keyOf = grant => grant.user ? `user:${grant.user}` : `group:${grant.group}`
const inheritanceLabel = grant => grant?.sourceTitle ? `继承自「${grant.sourceTitle}」` : '继承上级'
const sourceLabel = text => e('span', { class: 'permission-source-label', title: text }, text)
const groupOrigin = source => `${source.sourceTitle ? `「${source.sourceTitle}」` : ''} ${source.principalName}`.trim()

function describeChange({ userName, pageTitle, before, after, treeEntry }) {
  const change = `${userName}在「${pageTitle}」的权限从「${roleName(before)}」变为「${roleName(after)}」`
  return treeEntry ? `${change}。${userName}可以从页面树顶层进入「${pageTitle}」` : change
}

function impactContent(impact, { target, force }) {
  const changes = impact.changes ?? []
  const kept = impact.kept ?? []
  const summary = changes.length === 1 ? describeChange(changes[0])
    : changes.length ? `${new Set(changes.map(change => change.userId)).size} 位成员的页面权限会变化`
    : impact.changed && target ? '移动后访问范围会变化' : '请确认本次权限设置'
  const details = changes.length > 1 || kept.length ? e('details', { class: 'permission-impact-details' },
    e('summary', {}, '查看影响'),
    e('ul', {}, changes.map(change => e('li', {}, describeChange(change))), kept.map(change =>
      e('li', {}, `${change.userName}仍可访问单独授权的「${change.pageTitle}」（${roleName(change.after)}）`)))) : null
  return e('div', { class: 'permission-impact-copy' },
    e('p', {}, summary),
    target ? e('p', {}, target) : null,
    force ? e('p', {}, '切换后，页面将逐行继承授权。个人设置优先于用户组权限。') : null,
    (impact.revokedLinks || impact.publicLinks) ? e('p', {}, `保存会关闭 ${impact.revokedLinks || impact.publicLinks} 个公开链接。`) : null,
    impact.pausedLinks ? e('p', {}, `${impact.pausedLinks} 条分享链接将暂停访问。`) : null,
    impact.resumedLinks ? e('p', {}, `${impact.resumedLinks} 条已暂停的分享链接将恢复公开访问。`) : null,
    impact.removedLinks ? e('p', {}, `${impact.removedLinks} 条分享链接将移除受影响的章节。`) : null,
    impact.addedLinks ? e('p', {}, `${impact.addedLinks} 条分享链接将新增可访问的章节。`) : null,
    details)
}

function confirmImpact(impact, options) {
  const { title, confirm } = options
  return new Promise(resolve => {
    const modal = dialog(title, [impactContent(impact, options),
      e('div', { class: 'actions end-actions' }, button('返回', () => modal.close(), { autofocus: true }),
        button(confirm, () => { resolve(true); modal.close() }, { class: 'primary' })),
    ])
    modal.classList.add('permission-impact-dialog')
    modal.addEventListener('close', () => resolve(false), { once: true })
  })
}

export async function saveWithPermissionPreview(path, draft, save, options) {
  let refreshed = false
  for (;;) {
    const impact = await api(path, { method: 'POST', body: draft })
    const needsConfirmation = refreshed || options.force || impact.changed || impact.publicLinks || impact.revokedLinks ||
      impact.pausedLinks || impact.resumedLinks || impact.removedLinks || impact.addedLinks || impact.kept?.length
    if (needsConfirmation && !await (options.confirmImpact ?? confirmImpact)(impact, options)) return null
    try {
      return await save(impact.preview)
    } catch (error) {
      if (error.status !== 409 || error.message !== '权限影响已变化，请重新确认') throw error
      refreshed = true
    }
  }
}

function paginatedPrincipals(searchLabel, entries, render) {
  const search = input('query', { type: 'search', placeholder: searchLabel, 'aria-label': searchLabel })
  const count = e('span', { role: 'status' })
  const previous = button('上一页', () => { pageIndex--; refresh() })
  const next = button('下一页', () => { pageIndex++; refresh() })
  const navigation = e('div', { class: 'permission-pagination' }, count, previous, next)
  const pageSize = 8
  let pageIndex = 0
  function refresh(reset = false) {
    if (reset) pageIndex = 0
    const query = search.value.trim().toLocaleLowerCase()
    const filtered = entries().filter(([, principal]) => [principal.name, principal.email, principal.type]
      .some(value => value?.toLocaleLowerCase().includes(query)))
    pageIndex = Math.min(pageIndex, Math.max(0, Math.ceil(filtered.length / pageSize) - 1))
    const start = pageIndex * pageSize
    const items = filtered.slice(start, start + pageSize)
    count.textContent = items.length ? `${start + 1}–${start + items.length} / ${filtered.length}` : '0 项'
    previous.disabled = start === 0
    next.disabled = start + items.length >= filtered.length
    previous.hidden = next.hidden = filtered.length <= pageSize
    render(items)
  }
  search.addEventListener('input', () => refresh(true))
  search.addEventListener('keydown', event => { if (event.key === 'Enter') event.preventDefault() })
  function show(key) {
    if (search.value) return refresh()
    pageIndex = Math.max(0, Math.floor(entries().findIndex(([value]) => value === key) / pageSize))
    refresh()
  }
  return { search, navigation, refresh, show }
}

const identity = principal => e('div', { class: 'permission-principal' },
  e('strong', {}, principal.name), principal.email ? e('span', {}, principal.email) : null,
  principal.eligible === false ? e('span', {}, '当前不在可授权范围内') : null)

function principalPicker(openStep, title, label, entries, choose, details = null) {
  const results = e('div', { class: 'permission-picker-results' })
  const picker = paginatedPrincipals(label, entries, items => {
    results.replaceChildren(...items.map(([key, principal]) => button(
      [identity(principal), e('span', { class: 'permission-type' }, principal.type,
        typeof principal.memberCount === 'number' ? ` · ${principal.memberCount} 位空间成员` : null)],
      () => choose(key, principal), { class: 'permission-picker-option' })))
    if (!items.length) results.append(e('p', { class: 'permission-picker-empty' }, '没有匹配的对象'))
  })
  picker.refresh()
  openStep(title, e('section', { class: 'permission-pick' }, details, picker.search, results, picker.navigation))
  picker.search.focus()
}

function inspectPermissions(openStep, endpoint, entries) {
  const output = e('div', { class: 'permission-inspection', role: 'status' }, '选择成员，查看已保存的权限。')
  let currentRequest = 0
  principalPicker(openStep, '查看某人的权限', '搜索空间成员', entries, async (_key, person) => {
    const request = ++currentRequest
    output.textContent = `正在查询 ${person.name} 的权限…`
    try {
      const { role, source } = await api(`${endpoint}/inspect`, { method: 'POST', body: { user: person.id } })
      if (request !== currentRequest || !output.isConnected) return
      const location = source?.sourceTitle ? `「${source.sourceTitle}」` : ''
      const reason = source?.principalName ? `${groupOrigin(source)}的授权`
        : ({ space: `${location}的成员默认权限`, page: `${location}的成员默认权限`, administrator: '管理员权限' }[source?.sourceType] ?? '')
      const origins = source?.groupSources ?? []
      output.replaceChildren(e('strong', {}, `${person.name} · ${roleName(role)}`), origins.length > 1
        ? e('ul', {}, origins.map(origin => e('li', {}, groupOrigin(origin))))
        : reason ? e('span', {}, reason) : null)
    } catch (error) {
      if (request === currentRequest && output.isConnected) output.textContent = error.message
    }
  }, output)
}

export async function showPagePermissions(page, afterSave) {
  const endpoint = `/api/pages/${page.id}/permissions`
  const data = await api(endpoint)
  const modern = data.model === 'inherited'
  const principals = new Map([
    ...data.users.map(user => [`user:${user.id}`, { ...user, type: '用户' }]),
    ...data.groups.map(group => [`group:${group.id}`, { ...group, type: '用户组' }]),
  ])
  const grants = new Map(data.grants.map(grant => [keyOf(grant), grant.role]))
  const inherited = new Map((modern ? data.inheritedGrants ?? [] : []).map(grant => [keyOf(grant), grant]))
  const rows = e('ul', { class: 'permission-grants', 'aria-label': '页面授权' })
  const defaultSource = e('span')
  const defaultChoice = select('defaultRole', [
    ['inherit', `继承上级 · ${roleName(data.inheritedDefault?.role)}`], ...roles,
  ], { 'aria-label': '空间成员默认权限' })
  defaultChoice.value = data.defaultRole ?? 'inherit'
  function updateDefaultSource() {
    defaultSource.replaceChildren(sourceLabel(defaultChoice.value === 'inherit' ? inheritanceLabel(data.inheritedDefault) : '本页设置'))
  }
  defaultChoice.addEventListener('change', updateDefaultSource)
  updateDefaultSource()

  function choices() {
    return [...principals].filter(([key, principal]) => !grants.has(key) && !inherited.has(key) && principal.eligible !== false)
  }
  function listEntries() {
    return [...new Set([...inherited.keys(), ...grants.keys()])].map(key => [key, principals.get(key)])
      .filter(([, principal]) => principal)
  }
  function editGrant(key, role) {
    if (role === 'inherit') grants.delete(key)
    else grants.set(key, role)
    list.refresh()
  }
  function grantRow(key, principal) {
    const inheritedGrant = inherited.get(key)
    const localRole = grants.get(key)
    const source = localRole ? '本页设置' : inheritanceLabel(inheritedGrant)
    function controls(mobile) {
      const availableRoles = modern ? [
        ['inherit', inheritedGrant ? `继承上级 · ${roleName(inheritedGrant.role)}` : '继承上级'], ...roles,
      ] : roles
      const choice = select('role', availableRoles, { 'aria-label': `${principal.name}的权限` })
      choice.value = localRole ?? 'inherit'
      function update(role) {
        editGrant(key, role)
        if (mobile) backToEditor()
        const row = rows.querySelector(`[data-principal="${CSS.escape(key)}"]`)
        const target = mobile ? '.permission-card' : '[role="combobox"]'
        const next = row?.querySelector(target) ?? add
        next.focus({ preventScroll: true })
      }
      choice.addEventListener('change', () => update(choice.value))
      const label = inheritedGrant ? '恢复继承' : '移除授权'
      const remove = localRole ? (mobile ? button(label, () => update('inherit')) :
        iconButton(inheritedGrant ? 'back' : 'trash', label, () => update('inherit'))) : null
      return e('div', { class: 'permission-grant-controls' }, choice, remove)
    }
    const details = button([e('strong', {}, principal.name), e('strong', {}, roleName(localRole ?? inheritedGrant?.role)),
      sourceLabel(principal.type + ' · ' + source), icon('chevronRight')], () => {
      openStep('授权详情', e('section', { class: 'permission-grant-detail' },
        identity(principal), sourceLabel(source), controls(true)))
    }, { class: 'permission-card' })
    return e('li', { 'data-principal': key },
      e('div', { class: 'permission-grant-line' }, e('div', { class: 'permission-grant-person' },
        identity(principal), sourceLabel(principal.type + ' · ' + source)), controls(false)), details)
  }
  const add = button([icon('plus'), '添加授权'], () => principalPicker(openStep, '添加授权', '搜索用户或用户组', choices, key => {
    grants.set(key, 'view')
    list.show(key)
    backToEditor()
  }), { class: 'permission-add' })
  const list = paginatedPrincipals('搜索已授权对象', listEntries, items => {
    add.disabled = !choices().length
    rows.replaceChildren(...items.map(([key, principal]) => grantRow(key, principal)))
    if (!items.length) rows.append(e('li', { class: 'permission-picker-empty' },
      listEntries().length ? '没有匹配的授权' : '暂无单独授权'))
  })
  list.refresh()

  const assess = button('查看某人的权限', () => inspectPermissions(openStep, endpoint, () => [...principals]
    .filter(([key, principal]) => key.startsWith('user:') && principal.eligible !== false)), { class: 'permission-assess' })
  const defaultRow = modern ? e('section', { class: 'permission-default', 'aria-label': '空间成员默认权限' },
    e('div', {}, e('strong', {}, '空间成员默认权限'), defaultSource), defaultChoice) :
    e('p', { class: 'permission-hint' }, data.inherited ? '未单独授权时，继承上级页面授权。授权仅对空间成员生效。'
      : '未单独授权时，使用页面默认权限。授权仅对空间成员生效。')

  const editor = form(async () => {
    const changes = [...grants].map(([key, role]) => {
      const [kind, id] = key.split(':')
      return { [kind]: Number(id), role }
    })
    const draft = { restricted: changes.length > 0, grants: changes }
    if (modern) {
      draft.defaultRole = defaultChoice.value
      draft.restricted ||= draft.defaultRole !== 'inherit'
    }
    editor.inert = true
    try {
      const saved = await saveWithPermissionPreview(`${endpoint}/preview`, draft,
        preview => modal.open ? api(endpoint, { method: 'PUT', body: { ...draft, preview } }) : null,
        { title: '确认权限变更', confirm: '确认保存', confirmImpact: confirmInEditor })
      if (!saved) return
      modal.close()
      notice('页面权限已保存')
      await afterSave()
    } finally {
      editor.inert = false
      if (modal.open) submit.focus({ preventScroll: true })
    }
  }, [defaultRow, e('div', { class: 'permission-list-heading' }, e('h3', {}, '单独授权'), add),
    list.search, e('div', { class: 'permission-grant-scroll' }, rows), list.navigation], '保存权限')
  const submit = editor.lastElementChild
  editor.append(e('footer', { class: 'actions end-actions permission-editor-actions' }, modern ? assess : null,
    button('取消', () => modal.close(), { class: 'permission-cancel' }), submit))
  const step = e('div', { class: 'permission-step', hidden: true })
  const modal = dialog('页面权限', [editor, step])
  modal.classList.add('page-permission-dialog')
  const header = modal.querySelector('header')
  const heading = header.querySelector('h2')
  const pageName = e('span', { id: `${heading.id}-page`, class: 'permission-dialog-page-name', title: page.title }, page.title)
  const back = iconButton('back', '返回权限设置', () => backToEditor(), { hidden: true })
  header.prepend(back, e('div', { class: 'permission-dialog-title' }, heading, pageName))
  modal.setAttribute('aria-describedby', pageName.id)
  let restoreFocus, onLeave
  function openStep(title, content, actions, leave) {
    restoreFocus = document.activeElement
    editor.hidden = true
    step.replaceChildren(content)
    if (actions) step.append(actions)
    step.hidden = false
    heading.textContent = title
    back.hidden = false
    onLeave = leave
    back.focus()
  }
  function backToEditor(confirmed = false) {
    if (step.hidden) return
    step.replaceChildren()
    step.hidden = true
    back.hidden = true
    editor.hidden = false
    heading.textContent = '页面权限'
    onLeave?.(confirmed)
    onLeave = undefined
    if (restoreFocus?.isConnected && !restoreFocus.disabled) restoreFocus.focus({ preventScroll: true })
    else list.search.focus({ preventScroll: true })
  }
  function confirmInEditor(impact, options) {
    if (!modal.open) return false
    return new Promise(resolve => {
      const footer = e('footer', { class: 'actions end-actions permission-editor-actions' },
        button('返回', () => backToEditor()), button(options.confirm, () => backToEditor(true), { class: 'primary' }))
      openStep(options.title, impactContent(impact, options), footer, resolve)
    })
  }
  modal.addEventListener('cancel', event => {
    if (!step.hidden) { event.preventDefault(); backToEditor() }
  })
  modal.addEventListener('close', () => onLeave?.(false), { once: true })
}
