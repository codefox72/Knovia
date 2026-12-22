import { t } from './i18n.js'
import { api, button, dialog, element as e, form, iconButton, input, notice, personName, pageTitle } from './dom.js'
import { icon } from './icons.js'
import { select } from './select.js'
import './page-permissions.css'

import { roleOptions, presets, operationNames } from './space-access.js'
const roleNames = new Map([...presets, ['inherit', t('继承上级')]])
const roleName = role => (role || 'none').split(',').map(key => roleNames.get(key) ?? key).join(' + ')
const keyOf = grant => grant.user ? `user:${grant.user}` : `group:${grant.group}`
const inheritanceLabel = grant => grant?.sourceTitle ? t`继承自「${grant.sourceTitle}」` : t('继承上级')
const sourceLabel = text => e('span', { class: 'permission-source-label', title: text }, text)
const groupOrigin = source => `${source.sourceTitle ? t`「${source.sourceTitle}」` : ''} ${source.principalName}`.trim()

function describeChange({ userName, pageTitle: rawTitle, before, after, treeEntry, beforeAbilities, afterAbilities }) {
  const display = (role, ops) => ops?.length ? operationNames(ops) : roleName(role)
  const change = t`${userName}在「${pageTitle(rawTitle)}」的权限从「${display(before, beforeAbilities)}」变为「${display(after, afterAbilities)}」`
  return treeEntry ? t`${change}。${userName}可以从页面树顶层进入「${pageTitle(rawTitle)}」` : change
}

export function impactContent(impact, { target }) {
  const changes = impact.changes ?? []
  const kept = impact.kept ?? []
  const summary = changes.length === 1 ? describeChange(changes[0])
    : changes.length ? t`${new Set(changes.map(change => change.userId)).size} 位成员的页面权限会变化`
    : impact.changed && target ? t('移动后访问范围会变化') : t('请确认本次权限设置')
  const details = changes.length > 1 || kept.length ? e('details', { class: 'permission-impact-details' },
    e('summary', {}, t('查看影响')),
    e('ul', {}, changes.map(change => e('li', {}, describeChange(change))), kept.map(change =>
      e('li', {}, t`${change.userName}仍可访问单独授权的「${pageTitle(change.pageTitle)}」（${roleName(change.after)}）`)))) : null
  return e('div', { class: 'permission-impact-copy' },
    e('p', {}, summary),
    target ? e('p', {}, target) : null,
    (impact.revokedLinks || impact.publicLinks) ? e('p', {}, t`保存会关闭 ${impact.revokedLinks || impact.publicLinks} 个公开链接。`) : null,
    impact.pausedLinks ? e('p', {}, t`${impact.pausedLinks} 条分享链接将暂停访问。`) : null,
    impact.resumedLinks ? e('p', {}, t`${impact.resumedLinks} 条已暂停的分享链接将恢复公开访问。`) : null,
    impact.removedLinks ? e('p', {}, t`${impact.removedLinks} 条分享链接将移除受影响的章节。`) : null,
    impact.addedLinks ? e('p', {}, t`${impact.addedLinks} 条分享链接将新增可访问的章节。`) : null,
    details)
}

function confirmImpact(impact, options) {
  const { title, confirm } = options
  return new Promise(resolve => {
    const modal = dialog(title, [impactContent(impact, options),
      e('div', { class: 'actions end-actions' }, button(t('返回'), () => modal.close(), { autofocus: true }),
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
      if (error.status !== 409 || error.value?.code !== 'permission_impact_changed') throw error
      refreshed = true
    }
  }
}

function paginatedPrincipals(searchLabel, entries, render) {
  const search = input('query', { type: 'search', placeholder: searchLabel, 'aria-label': searchLabel })
  const count = e('span', { role: 'status' })
  const previous = button(t('上一页'), () => { pageIndex--; refresh() })
  const next = button(t('下一页'), () => { pageIndex++; refresh() })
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
    count.textContent = items.length ? `${start + 1}–${start + items.length} / ${filtered.length}` : t('0 项')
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
  e('strong', {}, personName(principal)), principal.email ? e('span', {}, principal.email) : null,
  principal.eligible === false ? e('span', {}, t('当前不在可授权范围内')) : null)

function principalPicker(openStep, title, label, entries, choose, details = null) {
  const results = e('div', { class: 'permission-picker-results' })
  const picker = paginatedPrincipals(label, entries, items => {
    results.replaceChildren(...items.map(([key, principal]) => button(
      [identity(principal), e('span', { class: 'permission-type' }, principal.type,
        typeof principal.memberCount === 'number' ? t` · ${principal.memberCount} 位空间成员` : null)],
      () => choose(key, principal), { class: 'permission-picker-option' })))
    if (!items.length) results.append(e('p', { class: 'permission-picker-empty' }, t('没有匹配的对象')))
  })
  picker.refresh()
  openStep(title, e('section', { class: 'permission-pick' }, details, picker.search, results, picker.navigation))
  picker.search.focus()
}

function inspectPermissions(openStep, endpoint, entries) {
  const output = e('div', { class: 'permission-inspection', role: 'status' }, t('选择成员，查看已保存的权限。'))
  let currentRequest = 0
  principalPicker(openStep, t('查看某人的权限'), t('搜索空间成员'), entries, async (_key, person) => {
    const request = ++currentRequest
    output.textContent = t`正在查询 ${person.name} 的权限…`
    try {
      const { role, source, abilities } = await api(`${endpoint}/inspect`, { method: 'POST', body: { user: person.id } })
      if (request !== currentRequest || !output.isConnected) return
      const location = source?.sourceTitle ? t`「${source.sourceTitle}」` : ''
      const reason = source?.principalName ? t`${groupOrigin(source)}的授权`
        : ({ space: t`${location}的成员默认权限`, page: t`${location}的成员默认权限`, administrator: t('管理员权限') }[source?.sourceType] ?? '')
      const origins = source?.groupSources ?? []
      output.replaceChildren(e('strong', {}, `${person.name} · ${roleName(role)}`), e('span', {}, operationNames(abilities)), origins.length > 1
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
  const roles = roleOptions(data.sets)
  for (const [id, name] of roles) roleNames.set(id, name)
  const principals = new Map([
    ...data.users.map(user => [`user:${user.id}`, { ...user, type: t('用户') }]),
    ...data.groups.map(group => [`group:${group.id}`, { ...group, type: t('用户组', 'role') }]),
  ])
  const grants = new Map(data.grants.map(grant => [keyOf(grant), grant.role]))
  const inherited = new Map((data.inheritedGrants ?? []).map(grant => [keyOf(grant), grant]))
  const rows = e('ul', { class: 'permission-grants', 'aria-label': t('页面授权') })
  const defaultSource = e('span')
  const defaultChoice = select('defaultRole', [
    ['inherit', t`继承上级 · ${roleName(data.inheritedDefault?.role)}`], ...roles,
  ], { 'aria-label': t('空间成员默认权限') })
  defaultChoice.value = data.defaultRole ?? 'inherit'
  function updateDefaultSource() {
    defaultSource.replaceChildren(sourceLabel(defaultChoice.value === 'inherit' ? inheritanceLabel(data.inheritedDefault) : t('本页设置')))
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
    const source = localRole ? t('本页设置') : inheritanceLabel(inheritedGrant)
    function controls(mobile) {
      const availableRoles = [
        ['inherit', inheritedGrant ? t`继承上级 · ${roleName(inheritedGrant.role)}` : t('继承上级')], ...roles,
      ]
      const choice = select('role', availableRoles, { 'aria-label': t`${principal.name}的权限` })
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
      const label = inheritedGrant ? t('恢复继承') : t('移除授权')
      const remove = localRole ? (mobile ? button(label, () => update('inherit')) :
        iconButton(inheritedGrant ? 'back' : 'trash', label, () => update('inherit'))) : null
      return e('div', { class: 'permission-grant-controls' }, choice, remove)
    }
    const details = button([e('strong', {}, personName(principal)), e('strong', {}, roleName(localRole ?? inheritedGrant?.role)),
      sourceLabel(principal.type + ' · ' + source), icon('chevronRight')], () => {
      openStep(t('授权详情'), e('section', { class: 'permission-grant-detail' },
        identity(principal), sourceLabel(source), controls(true)))
    }, { class: 'permission-card' })
    return e('li', { 'data-principal': key },
      e('div', { class: 'permission-grant-line' }, e('div', { class: 'permission-grant-person' },
        identity(principal), sourceLabel(principal.type + ' · ' + source)), controls(false)), details)
  }
  const add = button([icon('plus'), t('添加授权')], () => principalPicker(openStep, t('添加授权'), t('搜索用户或用户组'), choices, key => {
    grants.set(key, 'view')
    list.show(key)
    backToEditor()
  }), { class: 'permission-add' })
  const list = paginatedPrincipals(t('搜索已授权对象'), listEntries, items => {
    add.disabled = !choices().length
    rows.replaceChildren(...items.map(([key, principal]) => grantRow(key, principal)))
    if (!items.length) rows.append(e('li', { class: 'permission-picker-empty' },
      listEntries().length ? t('没有匹配的授权') : t('暂无单独授权')))
  })
  list.refresh()

  const assess = button(t('查看某人的权限'), () => inspectPermissions(openStep, endpoint, () => [...principals]
    .filter(([key, principal]) => key.startsWith('user:') && principal.eligible !== false)), { class: 'permission-assess' })
  const defaultRow = e('section', { class: 'permission-default', 'aria-label': t('空间成员默认权限') },
    e('div', {}, e('strong', {}, t('空间成员默认权限')), defaultSource), defaultChoice)

  const editor = form(async () => {
    const changes = [...grants].map(([key, role]) => {
      const [kind, id] = key.split(':')
      return { [kind]: Number(id), role }
    })
    const draft = { restricted: changes.length > 0, grants: changes }
    draft.defaultRole = defaultChoice.value
    draft.restricted ||= draft.defaultRole !== 'inherit'
    editor.inert = true
    try {
      const saved = await saveWithPermissionPreview(`${endpoint}/preview`, draft,
        preview => modal.open ? api(endpoint, { method: 'PUT', body: { ...draft, preview } }) : null,
        { title: t('确认权限变更'), confirm: t('确认保存'), confirmImpact: confirmInEditor })
      if (!saved) return
      modal.close()
      notice(t('页面权限已保存'))
      await afterSave()
    } finally {
      editor.inert = false
      if (modal.open) submit.focus({ preventScroll: true })
    }
  }, [defaultRow, e('div', { class: 'permission-list-heading' }, e('h3', {}, t('单独授权')), add),
    list.search, e('div', { class: 'permission-grant-scroll' }, rows), list.navigation], t('保存权限'))
  const submit = editor.lastElementChild
  editor.append(e('footer', { class: 'actions end-actions permission-editor-actions' }, assess,
    button(t('取消'), () => modal.close(), { class: 'permission-cancel' }), submit))
  const step = e('div', { class: 'permission-step', hidden: true })
  const modal = dialog(t('页面权限'), [editor, step])
  modal.classList.add('page-permission-dialog')
  const header = modal.querySelector('header')
  const heading = header.querySelector('h2')
  const pageName = e('span', { id: `${heading.id}-page`, class: 'permission-dialog-page-name', title: pageTitle(page.title) }, pageTitle(page.title))
  const back = iconButton('back', t('返回权限设置'), () => backToEditor(), { hidden: true })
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
    heading.textContent = t('页面权限')
    onLeave?.(confirmed)
    onLeave = undefined
    if (restoreFocus?.isConnected && !restoreFocus.disabled) restoreFocus.focus({ preventScroll: true })
    else list.search.focus({ preventScroll: true })
  }
  function confirmInEditor(impact, options) {
    if (!modal.open) return false
    return new Promise(resolve => {
      const footer = e('footer', { class: 'actions end-actions permission-editor-actions' },
        button(t('返回'), () => backToEditor()), button(options.confirm, () => backToEditor(true), { class: 'primary' }))
      openStep(options.title, impactContent(impact, options), footer, resolve)
    })
  }
  modal.addEventListener('cancel', event => {
    if (!step.hidden) { event.preventDefault(); backToEditor() }
  })
  modal.addEventListener('close', () => onLeave?.(false), { once: true })
}
