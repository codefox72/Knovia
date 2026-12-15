import { api, button, element as e, field, form, input, notice } from './dom.js'
import { select } from './select.js'
import { icon } from './icons.js'
import { requestSpaceDeletion, retentionNotice, trashDeadline } from './trash.js'
import { settingsLink, settingsPanel } from './settings.js'
import { saveWithPermissionPreview } from './permission-ui.js'
import './admin-settings.css'

const personColumns = [['姓名'], ['邮箱', 'email']]
const accountRoles = [['member', '成员'], ['admin', '管理员']]
function spaceCreationOptions(user) {
  return [
    ['inherit', user.membersCanCreateSpaces ? '跟随全局（当前允许）' : '跟随全局（当前禁止）'],
    ['allow', '允许创建'], ['deny', '禁止创建'],
  ]
}

function spaceCreationStatus(user) {
  if (user.admin) return '始终允许'
  const label = spaceCreationOptions(user).find(([key]) => key === user.spaceCreation)?.[1]
  if (user.spaceCreation !== 'inherit') return label
  return e('span', { class: 'space-creation-inherited', role: 'img', 'aria-label': label, title: label },
    icon('inherit'), user.membersCanCreateSpaces ? '允许' : '禁止')
}
const roles = [['edit', '可编辑'], ['view', '可查看'], ['none', '不可查看']]
const pageSize = 10
const dateTime = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })

const searchText = item => `${item.name} ${item.email || ''}`.toLocaleLowerCase()
const errorMessage = () => e('p', { class: 'workspace-settings-error', role: 'alert' })
const showError = (modal, text = '') => { modal.querySelector('.workspace-settings-error').textContent = text }
const checkbox = (name, label) => e('label', { class: 'workspace-settings-check' }, input(name, { type: 'checkbox' }), label)
const rowButton = (label, name, action, key) => button(label, action, {
  class: 'workspace-settings-row-button', 'aria-label': name, 'data-row-action': key,
})

function nameCell(item) {
  return e('th', { scope: 'row' }, e('span', { class: 'workspace-settings-clip', title: item.name }, item.name))
}

const emailCell = user => e('td', { class: 'workspace-settings-email' },
  e('span', { class: 'workspace-settings-clip', title: user.email }, user.email))

function deletionApplications({ spaces, spaceDeletions = [] }) {
  const byID = new Map(spaces.map(space => [space.id, space]))
  return spaceDeletions.map(request => ({ ...request, space: byID.get(request.space_id) })).filter(request => request.space)
}

function heading(label, action) {
  return e('div', { class: 'workspace-settings-heading' }, e('h1', {}, label), action)
}

function spaceSection(label, ...children) {
  return e('section', { class: 'space-section', 'aria-label': label }, e('h2', {}, label), children)
}

function spaceRole(label, glyph, description, ...controls) {
  return e('section', { class: 'space-role', 'aria-label': label },
    e('div', { class: 'space-role-info' }, icon(glyph), e('div', {}, e('h3', {}, label), description)),
    e('div', { class: 'actions' }, controls))
}

function spaceDeletionRow(description, ...controls) {
  return e('section', { class: 'space-removal', 'aria-label': '删除空间' },
    e('div', {}, e('h2', {}, '删除空间'), description), e('div', { class: 'actions' }, controls))
}

function directory({ label, search, columns, entries, row, empty, noMatches, filterState = { query: '' } }) {
  let currentPage = filterState.page || 0
  let records = entries
  const filter = input('filter', {
    type: 'search', 'aria-label': search, placeholder: search, value: filterState.query,
    oninput: () => {
      filterState.query = filter.value
      goToPage(0)
    },
  })
  const count = e('span', { class: 'workspace-settings-count', role: 'status' })
  const body = e('tbody')
  const table = e('table', { class: 'workspace-settings-table', 'aria-label': label },
    e('thead', {}, e('tr', {}, columns.map(([title, className]) =>
      e('th', { scope: 'col', class: className ? `workspace-settings-${className}` : null }, title)))), body)
  const frame = e('div', { class: 'workspace-settings-table-frame' }, table)
  const pageLabel = e('span', { class: 'workspace-settings-count' })
  const previous = button('上一页', () => goToPage(currentPage - 1))
  const next = button('下一页', () => goToPage(currentPage + 1))
  const pages = e('nav', { class: 'workspace-settings-pages', 'aria-label': `${label}分页` }, previous, pageLabel, next)
  const node = e('div', { class: 'workspace-settings-directory' },
    e('div', { class: 'workspace-settings-toolbar' }, e('div', { class: 'workspace-settings-search' }, icon('search'), filter), count),
    frame, pages)

  function goToPage(page) {
    currentPage = page
    render()
  }

  function focusRow(key) {
    const action = body.querySelector(`[data-row-action="${CSS.escape(key)}"]`)
    if (action) action.focus({ preventScroll: true })
    else filter.focus({ preventScroll: true })
  }

  function render() {
    const query = filter.value.trim().toLocaleLowerCase()
    const matches = query ? records.filter(item => searchText(item).includes(query)) : records
    const pageCount = Math.max(1, Math.ceil(matches.length / pageSize))
    currentPage = Math.max(0, Math.min(currentPage, pageCount - 1))
    filterState.page = currentPage
    const start = currentPage * pageSize
    const visible = matches.slice(start, start + pageSize)
    const active = body.contains(document.activeElement) ? document.activeElement.dataset.rowAction : null
    body.replaceChildren(...(visible.length ? visible.map(row) : [e('tr', {},
      e('td', { class: 'workspace-settings-empty', colspan: columns.length }, query ? noMatches : empty))]))
    count.textContent = `${matches.length} 条${query ? '结果' : '记录'}`
    pages.hidden = pageCount === 1
    previous.disabled = currentPage === 0
    next.disabled = currentPage === pageCount - 1
    pageLabel.textContent = `${currentPage + 1} / ${pageCount}`
    if (active) focusRow(active)
    else if (document.activeElement === previous && previous.disabled) (pages.hidden ? filter : next).focus()
    else if (document.activeElement === next && next.disabled) (pages.hidden ? filter : previous).focus()
  }

  render()
  return { node, focusRow, update(items) { records = items; render() } }
}

export async function showAdminSettings(host, { section, spaceID, managedSpaces, deletionRequest, signupRequest, currentUserID, adminEmail, onDeleteSpace, onUpdateSpace }) {
  const scoped = managedSpaces != null
  let selectedSpace = scoped && !managedSpaces.some(space => space.id === spaceID) ? managedSpaces[0].id : spaceID
  const spaceEndpoint = id => `/api/spaces/${id}/settings`
  let endpoint = scoped ? spaceEndpoint(selectedSpace) : '/api/admin'
  const content = e('div', { class: 'workspace-settings-content' }, e('p', { role: 'status' }, '正在加载设置…'))
  const modal = e('section', { class: 'settings-panel' }, errorMessage(), content)
  host.append(modal)

  const systemViews = {
    system: ['系统设置', loadSystemSettings],
    snapshots: ['快照设置', loadHistorySettings],
    mail: ['邮件设置', node => loadSMTP(node, adminEmail)],
  }
  const system = systemViews[section]
  if (system) {
    const [label, load] = system
    const body = e('section', { class: 'workspace-settings-system', 'aria-label': label }, e('p', { role: 'status' }, '正在加载设置…'))
    content.replaceChildren(heading(label), body)
    await load(body)
    return
  }

  const subpage = (title, fields, options) => settingsPanel(host, title, [errorMessage(), fields], options)
  let data
  try {
    data = await api(endpoint)
  } catch (error) {
    content.replaceChildren()
    showError(modal, error.message)
    return
  }
  if (!modal.isConnected) return

  let saving = false
  let refresh
  let requests = deletionApplications(data)
  const userFilter = { query: '' }
  const groupFilter = { query: '' }
  if (section === 'members') renderMembers()
  else if (section === 'groups') renderGroups()
  else renderSpaces()

  async function change(body, host = modal) {
    if (saving) return false
    saving = true
    showError(host)
    try {
      const previous = body.action === 'space' ? data.spaces.find(item => item.id === body.space) : null
      const request = previous && previous.defaultRole === body.defaultRole
        ? { action: 'space', space: body.space, name: body.name, nameOnly: true }
        : body
      const saved = previous && !request.nameOnly
        ? await saveWithPermissionPreview(`/api/spaces/${body.space}/settings/preview`, { defaultRole: body.defaultRole },
          preview => api(endpoint, { method: 'POST', body: { ...body, preview } }),
          { title: `保存空间设置 · ${previous.name}`, confirm: '确认保存' })
        : await api(endpoint, { method: 'POST', body: request })
      if (!saved) return false
      data = saved
      requests = deletionApplications(data)
      if (body.action === 'space' && onUpdateSpace) {
        const updated = data.spaces.find(space => space.id === body.space)
        if (updated) onUpdateSpace(updated)
      }
      refresh?.(body.action)
      if (data.mailWarning) showError(modal, data.mailWarning)
      else notice(({ invite: '邀请邮件已发送', approveSignup: '已通过注册申请', declineSignup: '已拒绝注册申请' })[body.action] || '设置已保存')
      return true
    } catch (error) {
      showError(host, error.message)
      return false
    } finally {
      saving = false
    }
  }

  async function generatePassword(body, host, email, after) {
    if (saving) return
    saving = true
    showError(host)
    try {
      const { password } = await api(endpoint, { method: 'POST', body })
      if (!host.isConnected) return
      await host.close()
      await after?.()
      const value = input('generatedPassword', { value: password, readonly: true, autocomplete: 'off', spellcheck: 'false' })
      const result = subpage('随机密码', [
        e('p', {}, email, ' 的密码已生成。请复制后私下交给用户，关闭后无法再次查看。'),
        field('生成的密码', value),
        e('div', { class: 'actions end-actions' }, button('完成', () => result.close()),
          button('复制密码', async () => {
            try {
              await navigator.clipboard.writeText(value.value)
              notice('密码已复制')
            } catch {
              value.select()
              notice('请手动复制选中的密码')
            }
          }, { class: 'primary' })),
      ])
      result.addEventListener('close', () => { value.value = '' }, { once: true })
      value.select()
      try {
        data = await api(endpoint)
        requests = deletionApplications(data)
        refresh?.()
      } catch (error) {
        showError(modal, error.message)
      }
    } catch (error) {
      showError(host, error.message)
    } finally {
      saving = false
    }
  }

  async function refreshDeletionRequests() {
    const path = endpoint
    const updated = await api(path)
    if (path !== endpoint) return
    requests = deletionApplications(updated)
    refresh?.()
  }

  function refreshDeletionButton() {
    const reload = button([icon('refresh'), '刷新'], async () => {
      if (reload.disabled) return
      reload.disabled = true
      showError(modal)
      try {
        await refreshDeletionRequests()
      } catch (error) {
        showError(modal, error.message)
      } finally {
        reload.disabled = false
      }
    }, { class: 'has-icon', 'aria-label': '刷新申请状态', title: '刷新申请状态' })
    return reload
  }

  function renderMembers() {
    const list = directory({
      label: '工作区成员', search: '搜索成员', columns: [...personColumns, ['角色', 'short'], ['状态', 'short'], ['创建空间', 'creation'], ['操作', 'action']],
      entries: data.users, filterState: userFilter, empty: '暂无成员', noMatches: '没有匹配的成员',
      row: user => e('tr', {}, nameCell(user), emailCell(user), e('td', {}, user.admin ? '管理员' : '成员'),
        e('td', {}, e('span', { class: `workspace-settings-state${user.suspended ? ' is-suspended' : ''}` }, user.suspended ? '已停用' : '正常')),
        e('td', { class: 'workspace-settings-creation' },
          e('span', { class: 'space-creation-caption' }, '创建空间'), spaceCreationStatus(user)),
        e('td', {}, user.id === currentUserID ? e('span', { class: 'workspace-settings-muted' }, '当前账号') :
          settingsLink(`manage-${user.id}`, '管理', () => manageMember(user, list), { class: 'workspace-settings-row-button', 'aria-label': `管理 ${user.name}`, 'data-row-action': `manage-${user.id}` }))),
    })
    const signups = e('section', { class: 'workspace-settings-deletions', 'aria-label': '待审批注册申请' })
    function renderSignups() {
      const entries = data.pendingSignups || []
      signups.hidden = !entries.length
      signups.replaceChildren(e('h3', {}, '待审批注册申请'),
        e('ul', { class: 'invitation-list' }, entries.map(item => e('li', {},
          e('div', {}, e('strong', {}, item.name), e('small', {}, item.email, ' · ', dateTime.format(item.created * 1000))),
          settingsLink(`signup-${item.id}`, '审批', () => reviewSignup(item), { 'aria-label': `审批 ${item.name}` })))))
    }
    const pending = e('section', { class: 'workspace-settings-deletions', 'aria-label': '待接受邀请' })
    function renderInvitations() {
      const entries = data.invitations || []
      pending.replaceChildren(e('h3', {}, '待接受邀请'), entries.length
        ? e('ul', { class: 'invitation-list' }, entries.map(item => e('li', {},
          e('div', {}, e('strong', {}, item.email),
            e('small', {}, [item.admin ? '管理员' : '成员', item.groups, dateTime.format(item.expires * 1000) + ' 到期'].filter(Boolean).join(' · '))),
          e('div', { class: 'actions' }, settingsLink(`approve-${item.id}`, '审批通过', () => approveInvitation(item)),
            settingsLink(`revoke-${item.id}`, '撤销邀请', () => revokeInvitation(item)))))) : e('p', { class: 'workspace-settings-muted' }, '暂无待接受邀请'))
    }
    content.replaceChildren(heading('成员', settingsLink('invite', [icon('plus'), '邀请成员'], inviteMember, { class: 'primary' })), signups, list.node, pending)
    refresh = () => {
      list.update(data.users)
      renderSignups()
      renderInvitations()
    }
    refresh()
    if (signupRequest) {
      const item = data.pendingSignups.find(entry => entry.id === signupRequest)
      if (item) reviewSignup(item)
      else showError(modal, '注册申请已处理或已失效。')
    }
  }

  function reviewSignup(item) {
    const panel = subpage('审批注册申请', [
      e('div', { class: 'workspace-settings-identity' }, e('strong', {}, item.name), e('span', {}, item.email)),
      e('p', { class: 'workspace-settings-muted' }, dateTime.format(item.created * 1000), ' 提交，邮箱已验证。'),
      e('p', {}, '通过后，申请人可使用注册时的密码登录，成为工作区成员。拒绝后将删除本次申请。'),
      e('div', { class: 'actions end-actions' },
        button('拒绝申请', () => decide('declineSignup'), { class: 'danger' }),
        button('通过申请', () => decide('approveSignup'), { class: 'primary' })),
    ], { key: `signup-${item.id}` })

    async function decide(action) {
      if (await change({ action, signupRequest: item.id }, panel)) panel.close()
    }
  }

  function inviteMember() {
    const groups = data.groups.length ? e('fieldset', { class: 'invite-groups' }, e('legend', {}, '添加到用户组（可选）'),
      data.groups.map(group => e('label', { class: 'check-line' }, input('groups', { type: 'checkbox', value: group.id }), group.name))) : null
    const editor = subpage('邀请成员', form(async ({ email, role }, values) => {
      const groups = values.getAll('groups').map(Number)
      if (await change({ action: 'invite', email, role, groups }, editor)) editor.close()
    }, [field('邮箱', input('email', { type: 'email', required: true, autocomplete: 'email', autofocus: true })),
      field('角色', select('role', accountRoles)), groups], '发送邀请'))
  }

  function revokeInvitation(item) {
    const confirm = subpage('撤销邀请', [e('p', {}, '撤销后，', item.email, ' 收到的链接将立即失效。'),
      e('div', { class: 'actions end-actions' }, button('取消', () => confirm.close()),
        button('确认撤销', async () => {
          if (await change({ action: 'revokeInvitation', invitation: item.id }, confirm)) confirm.close()
        }, { class: 'danger' }))])
  }

  function approveInvitation(item) {
    const editor = subpage('审批邀请', [
      e('div', { class: 'workspace-settings-identity' }, e('strong', {}, item.email),
        e('span', {}, [item.admin ? '管理员' : '成员', item.groups].filter(Boolean).join(' · '))),
      form(({ name }) => generatePassword({ action: 'approveInvitation', invitation: item.id, name }, editor, item.email),
        [field('姓名', input('name', { required: true, maxlength: 100, autofocus: true, autocomplete: 'off' }))], '确认通过'),
    ])
  }

  function manageMember(user, list) {
    async function closeManagement() {
      await editor.close()
      list.focusRow(`manage-${user.id}`)
    }

    const rolePicker = select('role', accountRoles)
    rolePicker.value = user.admin ? 'admin' : 'member'
    const creationPicker = select('spaceCreation', spaceCreationOptions(user))
    creationPicker.value = user.spaceCreation
    const editor = subpage('管理成员', [
      e('div', { class: 'workspace-settings-identity' }, e('strong', {}, user.name), e('span', {}, user.email)),
      form(async ({ role }) => {
        if (await change({ action: 'role', user: user.id, role }, editor)) closeManagement()
      }, [field('角色', rolePicker)], '保存角色'),
      user.admin ? e('p', { class: 'workspace-settings-muted' }, '工作区管理员始终可以创建空间。') :
        form(async ({ spaceCreation }) => {
          if (await change({ action: 'spaceCreation', user: user.id, spaceCreation }, editor)) await closeManagement()
        }, [field('空间创建权限', creationPicker)], '保存空间创建权限'),
      user.suspended ? null : settingsLink('reset-password', '重置密码', () => {
        const confirm = subpage('重置密码', [
          e('p', {}, '系统将为 ', user.email, ' 生成新密码。旧密码和现有登录会话会失效。'),
          e('div', { class: 'actions end-actions' }, button('取消', () => confirm.close(), { autofocus: true }),
            button('确认重置', () => generatePassword({ action: 'resetPassword', user: user.id }, confirm, user.email, closeManagement),
              { class: 'primary' })),
        ])
      }),
      e('div', { class: 'workspace-settings-account-status' },
        e('span', {}, user.suspended ? '账号已停用' : '账号正常'),
        user.suspended ? button('启用账号', async () => {
          if (await change({ action: 'status', user: user.id, suspended: false }, editor)) closeManagement()
        }) : settingsLink('suspend', '停用账号', () => {
          const confirm = subpage('停用账号', [e('p', {}, '停用后，', e('strong', {}, user.name), ' 将退出登录且无法重新登录。'),
            e('div', { class: 'actions end-actions' }, button('取消', () => confirm.close(), { autofocus: true }),
              button('确认停用', async () => {
                if (await change({ action: 'status', user: user.id, suspended: true }, confirm)) {
                  await confirm.close()
                  await closeManagement()
                }
              }, { class: 'danger' }))])
        }, { class: 'workspace-settings-suspend' })),
    ])
  }

  function renderGroups() {
    const withCounts = () => {
      const counts = new Map()
      for (const member of data.members) counts.set(member.group_id, (counts.get(member.group_id) || 0) + 1)
      return data.groups.map(entry => ({ ...entry, count: counts.get(entry.id) || 0 }))
    }
    const list = directory({
      label: '工作区用户组', search: '搜索用户组', columns: [['组名'], ['成员数', 'short'], ['操作', 'action']],
      entries: withCounts(), filterState: groupFilter, empty: '暂无用户组', noMatches: '没有匹配的用户组',
      row: entry => e('tr', {}, nameCell(entry), e('td', {}, `${entry.count} 位成员`), e('td', {},
        settingsLink(`group-${entry.id}`, '管理成员', () => renderGroup(entry), {
          'aria-label': `管理 ${entry.name} 成员`, class: 'workspace-settings-row-button',
        }))),
    })
    content.replaceChildren(heading('用户组', settingsLink('create-group', [icon('plus'), '创建用户组'], () => {
      const editor = subpage('创建用户组', form(async values => {
        if (await change({ action: 'group', ...values }, editor)) editor.close()
      }, [field('组名', input('name', { required: true, autofocus: true }))], '创建组'))
    }, { class: 'primary' })), list.node)
    refresh = () => list.update(withCounts())
  }

  function renderGroup(group) {
    const members = member => {
      const IDs = new Set(data.members.filter(entry => entry.group_id === group.id).map(entry => entry.user_id))
      return data.users.filter(user => IDs.has(user.id) === member)
    }
    const list = directory({
      label: '组成员', search: '搜索组成员', columns: [...personColumns, ['操作', 'action']], entries: members(true),
      empty: '暂无组成员', noMatches: '没有匹配的成员',
      row: user => e('tr', {}, nameCell(user), emailCell(user), e('td', {},
        rowButton('移出', `移出 ${user.name}`, () => change({ action: 'member', group: group.id, user: user.id, remove: true }), `remove-${user.id}`))),
    })
    const add = settingsLink('add-group-member', [icon('plus'), '添加组成员'], () => {
      const picker = directory({
        label: '可添加成员', search: '搜索成员', columns: [...personColumns, ['操作', 'action']], entries: members(false),
        empty: '暂无可添加的成员', noMatches: '没有匹配的成员',
        row: user => e('tr', {}, nameCell(user), emailCell(user), e('td', {},
          rowButton('添加', `添加 ${user.name}`, async () => {
            if (await change({ action: 'member', group: group.id, user: user.id }, editor)) picker.update(members(false))
          }, `add-${user.id}`))),
      })
      const editor = subpage('添加组成员', picker.node)
      picker.node.querySelector('input').focus()
    }, { class: 'primary' })
    const parentRefresh = refresh
    const panel = subpage(group.name, [add, list.node], { backLabel: '返回用户组' })
    refresh = () => { parentRefresh(); list.update(members(true)) }
    panel.addEventListener('close', () => { refresh = parentRefresh }, { once: true })
  }

  function renderSpaces() {
    const header = heading('空间', scoped ? null : settingsLink('space-trash', [icon('trash'), '空间回收站'], openSpaceTrash,
      { class: 'has-icon space-trash-link' }))
    if (!data.spaces.length) {
      content.replaceChildren(header, e('p', { class: 'workspace-settings-muted' }, '暂无空间'))
      return
    }
    const picker = managedSpaces?.length === 1 ? null : select('space', [], { 'aria-label': '要修改的空间' })
    const current = picker || e('strong')
    const context = e('div', { class: 'space-context' }, e('span', {}, '当前空间'), current)
    const name = input('name', { required: true })
    const policy = e('p', { id: 'workspace-space-policy', class: 'space-policy' },
      '默认权限适用于空间成员，可按页调整。')
    const permission = select('defaultRole', roles, { 'aria-describedby': policy.id })
    const selected = () => data.spaces.find(space => space.id === selectedSpace) || data.spaces[0]
    const target = e('strong')
    const trash = !scoped && onDeleteSpace ? settingsLink('delete-space', [icon('trash'), '删除空间'], () => viewDeletion(selected()),
      { class: 'has-icon workspace-settings-delete' }) : null
    const removal = trash ? spaceDeletionRow(e('p', {}, '「', target, '」移入空间回收站后保留 30 天，到期自动永久删除。'), trash) : null
    const settings = form(values => change({ action: 'space', space: selectedSpace, name: values.name, defaultRole: values.defaultRole }),
      [field('名称', name), field('页面默认权限', permission), policy], '更新空间')
    settings.classList.add('space-form')
    const migration = e('section', { class: 'space-migration', 'aria-label': '页面权限规则', hidden: true },
      e('p', {}, '此空间正在使用原有的页面授权规则。'), button('预览新规则', previewNewRules))
    let policyRequest = 0
    const administrator = scoped ? null : spaceAdministrator(selected)
    const membership = spaceMembership(selected)
    const deletion = scoped ? spaceDeletionApplication(selected) : spaceDeletionQueue(viewDeletion)
    function syncSpaceFields() {
      const space = selected()
      selectedSpace = space.id
      if (picker) {
        const choices = (managedSpaces ?? data.spaces).map(item => [item.id, item.id === space.id ? space.name : item.name])
        picker.setChoices(choices, selectedSpace)
      } else current.textContent = space.name
      current.title = space.name
      name.value = space.name
      permission.value = space.defaultRole
      if (trash) {
        target.textContent = space.name
        trash.setAttribute('aria-label', `删除空间 ${space.name}`)
        trash.title = `删除空间 ${space.name}`
        trash.dataset.settingsLink = `delete-space-${space.id}`
        syncRemoval()
      }
      administrator?.sync()
      membership.sync()
      void refreshPermissionPolicy(space.id)
    }

    async function refreshPermissionPolicy(spaceID) {
      const request = ++policyRequest
      migration.hidden = true
      try {
        const { legacy } = await api(`/api/spaces/${spaceID}/permission-policy`)
        if (request === policyRequest && selectedSpace === spaceID) migration.hidden = !legacy
      } catch (error) {
        if (request === policyRequest && modal.isConnected && selectedSpace === spaceID) showError(modal, error.message)
      }
    }

    async function previewNewRules() {
      if (saving) return
      const space = selected()
      const path = `/api/spaces/${space.id}/permission-policy`
      saving = true
      showError(modal)
      try {
        const saved = await saveWithPermissionPreview(`${path}/preview`, {},
          preview => api(path, { method: 'POST', body: { preview } }),
          { title: `预览新规则 · ${space.name}`, confirm: '确认切换', force: true })
        if (saved && selectedSpace === space.id) {
          policyRequest++
          migration.hidden = true
          notice('已切换到新的页面权限规则')
        }
      } catch (error) {
        showError(modal, error.message)
      } finally {
        saving = false
      }
    }

    function viewDeletion(space, request = null) {
      return onDeleteSpace?.(space, {
        request, onRefresh: refreshDeletionRequests,
        onDeleted: async () => {
          if (space.id === spaceID) return
          try {
            data = await api(endpoint)
            requests = deletionApplications(data)
            if (modal.isConnected) renderSpaces()
          } catch (error) {
            showError(modal, error.message)
          }
        },
        openPanel: (title, fields) => settingsPanel(host, title, fields, request ? { key: `deletion-${request.id}` } : {}),
      })
    }

    function syncRemoval() {
      if (removal) removal.hidden = requests.some(request => request.space_id === selectedSpace)
    }

    const sections = e('div', { class: 'space-sections' },
      spaceSection('基本设置', settings, migration),
      spaceSection('成员与角色', administrator?.node, membership.node),
      removal, deletion.node)
    const loading = e('p', { role: 'status' }, '正在加载空间设置…')
    let selectionRequest = 0
    picker?.addEventListener('change', async () => {
      if (saving) {
        picker.value = selectedSpace
        return
      }
      const next = Number(picker.value)
      showError(modal)
      if (scoped) {
        // The member endpoint returns settings for one authorized space at a time.
        const request = ++selectionRequest
        const path = spaceEndpoint(next)
        sections.replaceWith(loading)
        try {
          const updated = await api(path)
          if (request !== selectionRequest || !modal.isConnected) return
          endpoint = path
          data = updated
          requests = deletionApplications(data)
        } catch (error) {
          if (request !== selectionRequest || !modal.isConnected) return
          picker.value = selectedSpace
          showError(modal, error.message)
          return
        } finally {
          if (request === selectionRequest) loading.replaceWith(sections)
        }
      }
      selectedSpace = next
      syncSpaceFields()
      deletion.sync()
    })
    syncSpaceFields()
    header.append(context)
    content.replaceChildren(header, sections)
    deletion.sync()
    refresh = action => {
      if (action === 'space') syncSpaceFields()
      if (action === 'spaceAdmin') administrator?.sync()
      if (action === 'spaceMember' || action === 'spaceAdmin') membership.sync()
      syncRemoval()
      deletion.sync()
    }
    if (!scoped && deletionRequest) {
      const request = requests.find(entry => entry.id === deletionRequest)
      deletionRequest = 0
      if (request) viewDeletion(request.space, request)
      else showError(modal, '删除申请已处理或撤销。')
    }
  }

  function openSpaceTrash() {
    const list = e('div', { class: 'space-requests', 'aria-live': 'polite' })
    const panel = subpage('空间回收站', [
      e('p', {}, retentionNotice, '仅系统管理员可以恢复或永久删除空间。'),
      e('div', { class: 'space-sections' }, list),
    ])

    function renderTrash() {
      const items = data.spaceTrash.map(space => e('li', {},
        e('div', {}, e('strong', {}, space.name), e('small', {}, trashDeadline(space.expiresAt))),
        e('div', { class: 'actions' },
          button('恢复', () => updateTrash(space), { 'aria-label': `恢复空间 ${space.name}` }),
          settingsLink(`purge-space-${space.id}`, '永久删除', () => confirmPurge(space),
            { class: 'workspace-settings-delete', 'aria-label': `永久删除空间 ${space.name}` }))))
      list.replaceChildren(items.length ? e('ul', {}, items) : e('p', {}, '空间回收站为空。'))
    }

    function confirmPurge(space) {
      const confirm = subpage('永久删除空间', e('div', { class: 'destructive-dialog' },
        e('p', {}, '将立即永久删除「', e('strong', {}, space.name), '」及其所有页面、附件、历史版本和回收站内容。此操作无法撤销。'),
        e('div', { class: 'actions end-actions' },
          button('取消', () => confirm.close(), { autofocus: true }),
          button('永久删除', () => updateTrash(space, confirm), { class: 'danger' }))))
    }

    async function updateTrash(space, confirm) {
      if (saving) return
      saving = true
      showError(confirm || panel)
      const path = `/api/admin/space-trash/${space.id}`
      try {
        if (confirm) await api(path, { method: 'DELETE' })
        else await api(`${path}/restore`, { method: 'POST' })
        await confirm?.close()
        notice(confirm ? '空间已永久删除' : '空间已恢复')
      } catch (error) {
        showError(confirm || panel, error.status === 404 ? '空间已恢复或已永久删除。' : error.message)
        if (error.status !== 404) return
      } finally {
        saving = false
      }
      try {
        data = await api(endpoint)
        requests = deletionApplications(data)
        if (modal.isConnected) renderSpaces()
        if (panel.isConnected) renderTrash()
      } catch (error) {
        showError(panel, error.message)
      }
    }

    renderTrash()
  }

  function spaceMembership(selected) {
    const count = e('p', { role: 'status' })
    const openMembers = settingsLink('space-members', ['管理空间成员', icon('chevronRight')], manage, { class: 'has-icon' })
    const node = spaceRole('空间成员', 'person', count, openMembers)
    let updateList

    function members(space) {
      const assigned = new Set(data.spaceMembers.filter(row => row.space_id === space).map(row => row.user_id))
      return data.users.filter(user => assigned.has(user.id))
    }

    function sync() {
      openMembers.dataset.settingsLink = `space-members-${selected().id}`
      count.textContent = `${members(selected().id).length} 位成员`
      updateList?.()
    }

    function manage() {
      const space = selected()
      const columns = scoped ? [['姓名']] : personColumns
      const roster = directory({
        label: '空间成员', search: '搜索空间成员',
        columns: [...columns, ['空间角色'], ['操作', 'action']], entries: members(space.id),
        empty: '暂无空间成员', noMatches: '没有匹配的空间成员',
        row: user => {
          const manager = data.spaces.find(item => item.id === space.id)?.admin_id === user.id
          return e('tr', {}, nameCell(user), scoped ? null : emailCell(user),
            e('td', {}, manager ? '空间管理员' : '成员', user.suspended ? '（已停用）' : ''),
            e('td', {}, manager ? null : rowButton('移除', `移除 ${user.name}`,
              () => change({ action: 'spaceMember', space: space.id, user: user.id, remove: true }, panel), `remove-${user.id}`)))
        },
      })
      const panel = subpage('空间成员', [
        e('p', { class: 'workspace-settings-muted' }, space.name),
        e('div', { class: 'workspace-settings-heading' }, settingsLink('add-space-member', [icon('plus'), '添加空间成员'], add, { class: 'primary' })),
        roster.node,
      ])
      updateList = () => roster.update(members(space.id))
      panel.addEventListener('close', () => { updateList = undefined })

      function add() {
        const assigned = new Set(members(space.id).map(user => user.id))
        const picker = directory({
          label: '可添加的工作区成员', search: '搜索工作区成员',
          columns: [...columns, ['操作', 'action']],
          entries: data.users.filter(user => !user.suspended && !assigned.has(user.id)),
          empty: '暂无可添加的工作区成员', noMatches: '没有匹配的工作区成员',
          row: user => e('tr', {}, nameCell(user), scoped ? null : emailCell(user),
            e('td', {}, rowButton('添加', `添加 ${user.name}`, async () => {
              if (await change({ action: 'spaceMember', space: space.id, user: user.id }, pickerPanel)) pickerPanel.close()
            }, `add-${user.id}`))),
        })
        const pickerPanel = subpage('添加空间成员', picker.node)
        picker.node.querySelector('input').focus()
      }
    }

    return { node, sync }
  }

  function spaceDeletionApplication(selected) {
    const status = e('p', { class: 'workspace-settings-muted', role: 'status' })
    const apply = settingsLink('apply-deletion', [icon('trash'), '申请删除空间'], () => applyForDeletion(selected()),
      { class: 'has-icon workspace-settings-delete' })
    const reload = refreshDeletionButton()
    const node = spaceDeletionRow(status, reload, apply)

    function sync() {
      apply.dataset.settingsLink = `apply-deletion-${selected().id}`
      const pending = requests.some(request => request.space_id === selected().id)
      const active = document.activeElement
      status.textContent = pending ? '等待系统管理员确认。此空间和页面仍可使用。' : '系统管理员确认后，空间将移入空间回收站，保留 30 天。'
      apply.hidden = pending
      reload.hidden = !pending
      if (pending && active === apply) reload.focus({ preventScroll: true })
      if (!pending && active === reload) apply.focus({ preventScroll: true })
    }

    return { node, sync }
  }

  function applyForDeletion(space) {
    requestSpaceDeletion(space, (title, fields) => settingsPanel(host, title, fields), request => {
      requests = [...requests.filter(entry => entry.space_id !== space.id), { ...request, space }]
      refresh?.()
    })
  }

  function spaceDeletionQueue(viewDeletion) {
    const entries = e('div')
    const reload = refreshDeletionButton()
    const node = e('section', { class: 'space-requests', 'aria-label': '空间删除申请' },
      e('header', {}, e('h2', {}, '空间删除申请'), e('span', {}, '全部空间'), reload), entries)

    function row(request) {
      const { space } = request
      const revoke = button('撤销申请', async () => {
        if (revoke.disabled) return
        revoke.disabled = true
        showError(modal)
        try {
          await api(`/api/spaces/${space.id}/deletion/${request.id}`, { method: 'DELETE' })
          requests = requests.filter(entry => entry.id !== request.id)
          refresh?.()
          if (document.activeElement === document.body) reload.focus()
          notice('已撤销删除申请')
        } catch (error) {
          showError(modal, error.status === 409 || error.status === 404 ? '删除申请已变更，请刷新申请状态后再操作。' : error.message)
        } finally {
          revoke.disabled = false
        }
      }, { 'aria-label': `撤销删除申请 ${space.name}` })
      return e('li', {}, e('div', {}, e('strong', {}, space.name),
        e('small', { class: 'workspace-settings-muted' }, `${request.requester} · ${dateTime.format(new Date(request.requested_at * 1000))}`)),
      e('div', { class: 'actions' }, settingsLink(`deletion-${request.id}`, '查看并确认', () => viewDeletion(space, request), { 'aria-label': `查看并确认删除 ${space.name}` }), revoke))
    }

    function sync() {
      entries.replaceChildren(requests.length ? e('ul', {}, requests.map(row))
        : e('p', { class: 'workspace-settings-muted' }, '暂无删除申请'))
    }

    return { node, sync }
  }

  function spaceAdministrator(selected) {
    const title = '空间管理员'
    const identity = e('div', { class: 'workspace-settings-admin-identity', 'aria-live': 'polite' })
    const choose = settingsLink('space-admin', '', () => showSpaceAdminPicker(selected(), choose.getAttribute('aria-label')))
    const remove = button('移除', async () => {
      if (await change({ action: 'spaceAdmin', space: selected().id, user: 0 })) choose.focus({ preventScroll: true })
    }, { 'aria-label': '移除空间管理员', class: 'workspace-settings-delete' })
    const node = spaceRole(title, 'key', identity, choose, remove)

    function sync() {
      choose.dataset.settingsLink = `space-admin-${selected().id}`
      const { admin_id: adminID } = selected()
      const user = data.users.find(entry => entry.id === adminID)
      identity.replaceChildren(e('span', {}, user?.name || '未设置'))
      if (user?.suspended) identity.append(e('small', { class: 'workspace-settings-state is-suspended' }, '已停用'))
      choose.textContent = adminID ? '更换' : '设置管理员'
      choose.setAttribute('aria-label', adminID ? '更换空间管理员' : '设置空间管理员')
      remove.hidden = !adminID
    }

    return { node, sync }
  }

  function showSpaceAdminPicker(space, title) {
    const picker = directory({
      label: '可选成员', search: '搜索成员', columns: [...personColumns, ['操作', 'action']],
      entries: data.users.filter(user => !user.suspended && user.id !== space.admin_id),
      empty: '暂无可选成员', noMatches: '没有匹配的成员',
      row: user => e('tr', {}, nameCell(user), emailCell(user), e('td', {},
        rowButton('设为管理员', `设为管理员 ${user.name}`, async () => {
          if (await change({ action: 'spaceAdmin', space: space.id, user: user.id }, editor)) editor.close()
        }, `assign-${user.id}`))),
    })
    const editor = subpage(title, picker.node)
    picker.node.querySelector('input').focus()
  }

}

async function loadSystemSettings(section) {
  const signup = e('div')
  const space = e('div')
  section.replaceChildren(signup, space)
  await Promise.all([loadSignupSettings(signup), loadSpaceCreationSettings(space)])
}

async function loadSpaceCreationSettings(section) {
  const path = '/api/admin/space-creation'
  const error = errorMessage()
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const enabled = checkbox('membersCanCreateSpaces', '允许所有用户创建空间')
  try {
    const settings = await api(path)
    enabled.querySelector('input').checked = settings.membersCanCreateSpaces
  } catch (failure) {
    error.textContent = failure.message
    section.replaceChildren(error, button('重试', () => loadSpaceCreationSettings(section)))
    return
  }
  section.replaceChildren(e('section', { class: 'settings-card' },
    e('h2', {}, '空间创建权限'),
    e('p', {}, '此设置适用于跟随全局的普通成员。可在「成员 → 管理」中单独允许或禁止创建空间。工作区管理员始终可以创建空间。'),
    form(async values => {
      error.textContent = ''
      saved.textContent = ''
      try {
        await api(path, { method: 'PUT', body: { membersCanCreateSpaces: !!values.membersCanCreateSpaces } })
        saved.textContent = '空间创建设置已保存'
      } catch (failure) {
        error.textContent = failure.message
      }
    }, [enabled, error, saved], '保存空间创建设置')))
}

async function loadSignupSettings(section) {
  const path = '/api/admin/signup'
  const error = errorMessage()
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const enabled = checkbox('signupEnabled', '允许通过邮箱验证自行注册')
  const approval = checkbox('signupApprovalRequired', '自行注册需工作区管理员审批')
  const domains = e('textarea', {
    name: 'signupAllowedDomains', class: 'signup-domains', rows: 3, placeholder: 'gmail.com\nexample.com',
    spellcheck: 'false', autocapitalize: 'none', autocomplete: 'off', 'aria-describedby': 'signup-domains-help',
  })
  try {
    const settings = await api(path)
    enabled.querySelector('input').checked = settings.signupEnabled
    approval.querySelector('input').checked = settings.signupApprovalRequired
    domains.value = settings.signupAllowedDomains.join('\n')
  } catch (failure) {
    error.textContent = failure.message
    section.replaceChildren(error, button('重试', () => loadSignupSettings(section)))
    return
  }
  section.replaceChildren(e('section', { class: 'settings-card' },
    e('h2', {}, '开放注册'),
    e('p', {}, '开放注册前，请先在邮件设置中配置邮件服务。'),
    form(async values => {
      error.textContent = ''
      saved.textContent = ''
      try {
        const settings = await api(path, { method: 'PUT', body: {
          signupEnabled: !!values.signupEnabled, signupApprovalRequired: !!values.signupApprovalRequired,
          signupAllowedDomains: values.signupAllowedDomains.split(/[\s,，;；、]+/).filter(Boolean),
        } })
        domains.value = settings.signupAllowedDomains.join('\n')
        saved.textContent = '注册设置已保存'
      } catch (failure) {
        error.textContent = failure.message
      }
    }, [enabled, approval,
      e('small', { class: 'workspace-settings-muted' }, '请在「成员」中审批注册申请。关闭审批后，新用户验证邮箱并完成注册即可登录，已有申请仍需审批。'),
      field('允许注册的邮箱域名', domains),
      e('small', { id: 'signup-domains-help', class: 'workspace-settings-muted' },
        '留空允许所有域名。多个域名用逗号、空格或换行分隔。子域名需单独填写。保存后对新注册和待审批申请生效。'),
      error, saved], '保存注册设置')))
}

async function loadHistorySettings(section) {
  const path = '/api/admin/history'
  const title = e('h2', {}, '版本快照')
  const error = errorMessage()
  let config
  try {
    config = await api(path)
  } catch (failure) {
    error.textContent = failure.message
    section.replaceChildren(title, error, button('重试', () => loadHistorySettings(section)))
    return
  }
  const interval = input('intervalMinutes', {
    type: 'number', min: 1, max: 1440, step: 1, value: config.intervalMinutes, required: true,
  })
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const settings = form(async values => {
    error.textContent = ''
    saved.textContent = ''
    try {
      const updated = await api(path, { method: 'PUT', body: { intervalMinutes: Number(values.intervalMinutes) } })
      interval.value = updated.intervalMinutes
      saved.textContent = '快照设置已保存'
    } catch (failure) {
      error.textContent = failure.message
    }
  }, [field('快照间隔（分钟）', interval), error, saved], '保存快照设置')
  settings.classList.add('workspace-settings-history-form')
  section.replaceChildren(e('section', { class: 'settings-card' }, title,
    e('p', {}, `停笔 ${config.idleMinutes} 分钟后，有尚未记录的内容变化时会再生成一个快照。`), settings))
}

async function loadSMTP(section, adminEmail = '') {
  const path = '/api/admin/smtp'
  let settings
  try {
    settings = await api(path)
  } catch (error) {
    section.replaceChildren(e('p', { class: 'workspace-settings-error', role: 'alert' }, error.message),
      button('重试', () => loadSMTP(section, adminEmail)))
    return
  }
  const host = input('host', { placeholder: 'smtp.example.com' })
  const port = input('port', { type: 'number', min: 1, max: 65535, required: true, placeholder: '587' })
  const security = select('security', [['starttls', 'STARTTLS'], ['tls', 'TLS'], ['none', '不加密']])
  const username = input('username', { autocomplete: 'off' })
  const password = input('password', { type: 'password', autocomplete: 'new-password' })
  const from = input('from', { type: 'email', placeholder: 'knovia@example.com' })
  const baseURL = input('baseURL', { type: 'url', placeholder: 'https://knovia.example.com' })
  const footer = e('div', { class: 'workspace-settings-smtp-footer' })
  const passwordHelp = e('small', { class: 'workspace-settings-muted' })
  const error = errorMessage()
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const recipient = input('email', { type: 'email', required: true, value: adminEmail })
  const testControls = e('div', { class: 'workspace-settings-smtp-footer' }, field('测试收件邮箱', recipient))
  const testError = errorMessage()
  const testStatus = e('p', { class: 'workspace-settings-saved', role: 'status' })
  let dirty = false
  let sending = false
  const test = form(async ({ email }) => {
    if (sendButton.disabled) return
    sending = true
    syncTestButton()
    testError.textContent = ''
    testStatus.textContent = '正在发送测试邮件…'
    try {
      await api(`${path}/test`, { method: 'POST', body: { email } })
      testStatus.textContent = 'SMTP 服务器已接受测试邮件，请检查收件箱。'
    } catch (failure) {
      testStatus.textContent = ''
      testError.textContent = failure.message
    } finally {
      sending = false
      syncTestButton()
    }
  }, [testControls,
    e('small', { class: 'workspace-settings-muted workspace-settings-span' }, '测试使用已保存的 SMTP 设置。修改后请先保存。'),
    testError, testStatus], '发送测试邮件')
  const sendButton = test.querySelector('button[type=submit]')
  testControls.append(sendButton)
  test.classList.add('workspace-settings-smtp-form')

  function syncTestButton() {
    sendButton.disabled = sending || dirty || !settings.host || !settings.from
  }

  function syncFields() {
    host.value = settings.host || ''
    port.value = settings.port || ''
    security.value = settings.security || 'starttls'
    username.value = settings.username || ''
    password.value = ''
    passwordHelp.textContent = settings.passwordSet ? '留空可保留已保存的密码。清空用户名可移除身份验证。' : 'SMTP 服务商要求身份验证时填写。'
    from.value = settings.from || ''
    baseURL.value = settings.baseURL || ''
    dirty = false
    syncTestButton()
  }

  const editor = form(async values => {
    error.textContent = ''
    saved.textContent = ''
    const body = { ...values, port: Number(values.port) }
    if (!body.password) delete body.password
    try {
      settings = await api(path, { method: 'PUT', body })
      syncFields()
      saved.textContent = '邮件设置已保存'
    } catch (failure) {
      error.textContent = failure.message
    }
  }, [field('SMTP 主机', host), field('端口', port), field('连接加密', security), field('SMTP 用户名', username),
    e('div', {}, field('SMTP 密码', password), passwordHelp), field('发件人地址', from),
    e('div', { class: 'workspace-settings-span' }, field('公开站点地址', baseURL),
      e('small', { class: 'workspace-settings-muted' }, '验证邮件中的链接使用此地址，并自动附上应用子路径。')),
    footer, error, saved], '保存邮件设置')
  footer.append(editor.querySelector('button[type=submit]'))
  editor.classList.add('workspace-settings-smtp-form')
  editor.addEventListener('input', () => {
    dirty = true
    syncTestButton()
  })
  syncFields()
  section.replaceChildren(e('h2', {}, 'SMTP 配置'), editor, e('h2', {}, '发送测试邮件'), test)
}
