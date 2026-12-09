import { api, button, dialog, element as e, field, form, iconButton, input, notice, select } from './dom.js'
import { icon } from './icons.js'
import './admin-settings.css'

const personColumns = [['姓名'], ['邮箱', 'email']]
const roles = [['edit', '可编辑'], ['view', '可查看'], ['none', '不可查看']]
const pageSize = 50
const dateTime = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'short' })

const searchText = item => `${item.name} ${item.email || ''}`.toLocaleLowerCase()
const errorMessage = () => e('p', { class: 'workspace-settings-error', role: 'alert' })
const showError = (modal, text = '') => { modal.querySelector('.workspace-settings-error').textContent = text }
const checkbox = (name, label) => e('label', { class: 'workspace-settings-check' }, input(name, { type: 'checkbox' }), label)
const rowButton = (label, name, action, key) => button(label, action, {
  class: 'workspace-settings-row-button', 'aria-label': name, 'data-row-action': key,
})

function nameCell(item, { stackEmail = false } = {}) {
  return e('th', { scope: 'row' }, e('span', { class: 'workspace-settings-clip', title: item.name }, item.name),
    stackEmail && item.email ? e('small', { class: 'workspace-settings-inline-email', title: item.email }, item.email) : null)
}

const emailCell = user => e('td', { class: 'workspace-settings-email' },
  e('span', { class: 'workspace-settings-clip', title: user.email }, user.email))

function deletionApplications({ spaces, spaceDeletions = [] }) {
  const byID = new Map(spaces.map(space => [space.id, space]))
  return spaceDeletions.map(request => ({ ...request, space: byID.get(request.space_id) })).filter(request => request.space)
}

function heading(label, action) {
  return e('div', { class: 'workspace-settings-heading' }, e('h2', {}, label), action)
}

function deletionSection(label, controls, content) {
  return e('section', { class: 'workspace-settings-deletions', 'aria-label': label },
    e('div', { class: 'workspace-settings-heading' }, e('h3', {}, label), controls), content)
}

function subdialog(title, content, wide = false) {
  const modal = dialog(title, [errorMessage(), content])
  modal.classList.add('workspace-settings-subdialog')
  if (wide) modal.classList.add('workspace-settings-picker')
  return modal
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
  const frame = e('div', { class: 'workspace-settings-table-frame', tabindex: '0', role: 'region', 'aria-label': `${label}表格` }, table)
  const pageLabel = e('span', { class: 'workspace-settings-count' })
  const previous = button('上一页', () => goToPage(currentPage - 1))
  const next = button('下一页', () => goToPage(currentPage + 1))
  const pages = e('nav', { class: 'workspace-settings-pages', 'aria-label': `${label}分页` }, previous, pageLabel, next)
  const node = e('div', { class: 'workspace-settings-directory' },
    e('div', { class: 'workspace-settings-toolbar' }, e('div', { class: 'workspace-settings-search' }, icon('search'), filter), count),
    frame, pages)

  function goToPage(page) {
    currentPage = page
    frame.scrollTop = 0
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

export async function showAdminSettings({ spaceID, scoped = false, currentUserID, onDeleteSpace, onUpdateSpace } = {}) {
  const title = scoped ? '空间设置' : '工作区设置'
  const endpoint = scoped ? `/api/spaces/${spaceID}/settings` : '/api/admin'
  const navigation = scoped ? null : e('nav', { class: 'workspace-settings-nav', 'aria-label': '设置分区' })
  const content = e('div', { class: 'workspace-settings-content' }, e('p', { role: 'status' }, `正在加载${title}…`))
  const scroll = e('section', { class: 'workspace-settings-scroll' }, errorMessage(), content)
  const modal = dialog(title, [navigation, scroll])
  modal.classList.add('workspace-settings')
  let data
  try {
    data = await api(endpoint)
  } catch (error) {
    content.replaceChildren()
    showError(modal, error.message)
    return modal
  }
  if (!modal.open) return modal

  let saving = false
  let refresh
  let requests = deletionApplications(data)
  let selectedGroup = null
  let selectedSpace = spaceID
  const userFilter = { query: '' }
  const groupFilter = { query: '' }
  if (scoped) {
    renderSpaces()
  } else {
    const views = [
      ['成员', 'person', renderMembers], ['用户组', 'list', renderGroups],
      ['空间与权限', 'folder', renderSpaces], ['系统设置', 'indent', renderSystem],
    ]
    const navButtons = views.map(([label, symbol, display], index) => button([icon(symbol), label], () => {
      for (const item of navButtons) item.removeAttribute('aria-current')
      navButtons[index].setAttribute('aria-current', 'true')
      scroll.scrollTop = 0
      showError(modal)
      refresh = null
      display()
    }))
    navigation.append(...navButtons)
    navButtons[0].setAttribute('aria-current', 'true')
    renderMembers()
  }

  async function change(body, host = modal) {
    if (saving) return false
    saving = true
    showError(host)
    try {
      data = await api(endpoint, { method: 'POST', body })
      requests = deletionApplications(data)
      if (body.action === 'space' && onUpdateSpace) {
        const updated = data.spaces.find(space => space.id === body.space)
        if (updated) onUpdateSpace(updated)
      }
      refresh?.(body.action)
      notice('设置已保存')
      return true
    } catch (error) {
      showError(host, error.message)
      return false
    } finally {
      saving = false
    }
  }

  async function refreshDeletionRequests() {
    requests = deletionApplications(await api(endpoint))
    refresh?.()
  }

  function refreshDeletionButton() {
    const reload = button('刷新申请状态', async () => {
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
    })
    return reload
  }

  function renderMembers() {
    const list = directory({
      label: '工作区成员', search: '搜索成员', columns: [...personColumns, ['角色', 'short'], ['状态', 'short'], ['操作', 'action']],
      entries: data.users, filterState: userFilter, empty: '暂无成员', noMatches: '没有匹配的成员',
      row: user => e('tr', {}, nameCell(user, { stackEmail: true }), emailCell(user), e('td', {}, user.admin ? '管理员' : '成员'),
        e('td', {}, e('span', { class: `workspace-settings-state${user.suspended ? ' is-suspended' : ''}` }, user.suspended ? '已停用' : '正常')),
        e('td', {}, user.id === currentUserID ? e('span', { class: 'workspace-settings-muted' }, '当前账号') :
          rowButton('管理', `管理 ${user.name}`, () => manageMember(user, list), `manage-${user.id}`))),
    })
    content.replaceChildren(heading('成员', button([icon('plus'), '添加成员'], addMember, { class: 'primary' })), list.node)
    refresh = () => list.update(data.users)
  }

  function addMember() {
    const editor = subdialog('添加成员', form(async values => {
      if (await change({ action: 'user', ...values }, editor)) editor.close()
    }, [field('姓名', input('name', { required: true, maxlength: 100, autofocus: true, autocomplete: 'off' })),
      field('邮箱', input('email', { type: 'email', required: true, autocomplete: 'off' })),
      field('初始密码', input('password', { type: 'password', required: true, maxlength: 72, autocomplete: 'new-password' })),
    ], '添加成员'))
  }

  function manageMember(user, list) {
    function closeManagement() {
      editor.close()
      list.focusRow(`manage-${user.id}`)
    }

    const editor = subdialog('管理成员', [
      e('div', { class: 'workspace-settings-identity' }, e('strong', {}, user.name), e('span', {}, user.email)),
      form(async ({ password }) => {
        if (await change({ action: 'resetPassword', user: user.id, password }, editor)) closeManagement()
      }, [field('新密码', input('password', { type: 'password', required: true, maxlength: 72, autocomplete: 'new-password', autofocus: true }))], '重置密码'),
      e('div', { class: 'workspace-settings-account-status' },
        e('span', {}, user.suspended ? '账号已停用' : '账号正常'),
        user.suspended ? button('启用账号', async () => {
          if (await change({ action: 'status', user: user.id, suspended: false }, editor)) closeManagement()
        }) : button('停用账号', () => {
          const confirm = subdialog('停用账号', [e('p', {}, '停用后，', e('strong', {}, user.name), ' 将退出登录且无法重新登录。'),
            e('div', { class: 'actions end-actions' }, button('取消', () => confirm.close(), { autofocus: true }),
              button('确认停用', async () => {
                if (await change({ action: 'status', user: user.id, suspended: true }, confirm)) {
                  confirm.close()
                  closeManagement()
                }
              }, { class: 'danger' }))])
        }, { class: 'workspace-settings-suspend' })),
    ])
  }

  function renderGroups() {
    const group = data.groups.find(entry => entry.id === selectedGroup)
    if (group) {
      renderGroup(group)
      return
    }
    const withCounts = () => {
      const counts = new Map()
      for (const member of data.members) counts.set(member.group_id, (counts.get(member.group_id) || 0) + 1)
      return data.groups.map(entry => ({ ...entry, count: counts.get(entry.id) || 0 }))
    }
    const list = directory({
      label: '工作区用户组', search: '搜索用户组', columns: [['组名'], ['成员数', 'short'], ['操作', 'action']],
      entries: withCounts(), filterState: groupFilter, empty: '暂无用户组', noMatches: '没有匹配的用户组',
      row: entry => e('tr', {}, nameCell(entry), e('td', {}, entry.count), e('td', {},
        rowButton('管理成员', `管理 ${entry.name} 成员`, () => {
          selectedGroup = entry.id
          renderGroup(entry)
        }, `group-${entry.id}`))),
    })
    content.replaceChildren(heading('用户组', button([icon('plus'), '创建用户组'], () => {
      const editor = subdialog('创建用户组', form(async values => {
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
      row: user => e('tr', {}, nameCell(user, { stackEmail: true }), emailCell(user), e('td', {},
        rowButton('移出', `移出 ${user.name}`, () => change({ action: 'member', group: group.id, user: user.id, remove: true }), `remove-${user.id}`))),
    })
    const back = button('‹ 用户组', () => {
      selectedGroup = null
      renderGroups()
      content.querySelector(`[data-row-action="group-${group.id}"]`)?.focus()
    }, { class: 'workspace-settings-back', 'aria-label': '返回用户组' })
    content.replaceChildren(back, heading(group.name, button([icon('plus'), '添加组成员'], () => {
      const picker = directory({
        label: '可添加成员', search: '搜索成员', columns: [...personColumns, ['操作', 'action']], entries: members(false),
        empty: '暂无可添加的成员', noMatches: '没有匹配的成员',
        row: user => e('tr', {}, nameCell(user, { stackEmail: true }), emailCell(user), e('td', {},
          rowButton('添加', `添加 ${user.name}`, async () => {
            if (await change({ action: 'member', group: group.id, user: user.id }, editor)) picker.update(members(false))
          }, `add-${user.id}`))),
      })
      const editor = subdialog('添加组成员', picker.node, true)
      picker.node.querySelector('input').focus()
    }, { class: 'primary' })), list.node)
    refresh = () => list.update(members(true))
    back.focus({ preventScroll: true })
  }

  function renderSpaces() {
    if (!data.spaces.length) {
      content.replaceChildren(heading('空间与权限'), e('p', { class: 'workspace-settings-muted' }, '暂无空间'))
      return
    }
    const picker = scoped ? null : select('space', data.spaces.map(space => [space.id, space.name]))
    picker?.setAttribute('aria-label', '要修改的空间')
    const name = input('name', { required: true })
    const permission = select('defaultRole', roles)
    const policy = e('p', { id: 'workspace-space-policy', class: 'workspace-settings-muted workspace-settings-policy' })
    permission.setAttribute('aria-describedby', policy.id)
    const selected = () => data.spaces.find(space => space.id === selectedSpace) || data.spaces[0]
    const trash = !scoped && onDeleteSpace ? iconButton('trash', '删除空间', () => viewDeletion(selected()),
      { class: 'icon-button workspace-settings-delete' }) : null
    const settings = form(values => change({ action: 'space', space: selectedSpace, name: values.name, defaultRole: values.defaultRole }),
      [picker ? field('空间', picker) : null, field('名称', name), field('空间默认权限', permission)], '更新空间')
    settings.classList.add('workspace-settings-space-form')
    settings.classList.toggle('is-scoped', scoped)
    const administrator = scoped ? null : spaceAdministrator(selected)
    const deletion = scoped ? spaceDeletionApplication(selected) : spaceDeletionQueue(viewDeletion)
    function syncSpaceFields() {
      const space = selected()
      selectedSpace = space.id
      if (picker) {
        picker.value = String(space.id)
        picker.selectedOptions[0].textContent = space.name
      }
      name.value = space.name
      permission.value = space.defaultRole
      policy.textContent = '页面可单独为用户或用户组设置权限。工作区管理员和空间管理员始终可编辑。'
      if (trash) {
        trash.setAttribute('aria-label', `删除空间 ${space.name}`)
        trash.title = `删除空间 ${space.name}`
        syncDeleteButton()
      }
      administrator?.sync()
    }

    function viewDeletion(space, request = null) {
      return onDeleteSpace?.(space, { request, onDeleted: () => modal.close(), onRefresh: refreshDeletionRequests })
    }

    function syncDeleteButton() {
      if (trash) trash.hidden = requests.some(request => request.space_id === selectedSpace)
    }

    picker?.addEventListener('change', () => {
      selectedSpace = Number(picker.value)
      syncSpaceFields()
    })
    syncSpaceFields()
    content.replaceChildren(heading('空间与权限', trash), settings, policy, ...(administrator ? [administrator.node] : []))
    if (administrator) administrator.node.after(deletion.node)
    else content.append(deletion.node)
    deletion.sync()
    refresh = action => {
      if (action === 'space') syncSpaceFields()
      if (action === 'spaceAdmin') administrator?.sync()
      syncDeleteButton()
      deletion.sync()
    }
  }

  function spaceDeletionApplication(selected) {
    const status = e('p', { class: 'workspace-settings-muted', role: 'status' })
    const apply = button('申请删除空间', () => applyForDeletion(selected()), { class: 'workspace-settings-delete' })
    const reload = refreshDeletionButton()
    const node = deletionSection('删除空间', e('div', { class: 'actions' }, reload, apply), status)

    function sync() {
      const pending = requests.some(request => request.space_id === selected().id)
      const active = document.activeElement
      status.textContent = pending ? '等待系统管理员确认。此空间和页面仍可使用。' : '系统管理员确认申请后，此空间及其页面将被永久删除。'
      apply.hidden = pending
      reload.hidden = !pending
      if (pending && active === apply) reload.focus({ preventScroll: true })
      if (!pending && active === reload) apply.focus({ preventScroll: true })
    }

    return { node, sync }
  }

  function applyForDeletion(space) {
    const submit = button('提交删除申请', async () => {
      if (submit.disabled) return
      submit.disabled = true
      showError(editor)
      try {
        const request = await api(`/api/spaces/${space.id}/deletion`, { method: 'POST' })
        requests = [...requests.filter(entry => entry.space_id !== space.id), { ...request, space }]
        editor.close()
        refresh?.()
        notice('已提交删除申请')
      } catch (error) {
        showError(editor, error.message)
      } finally {
        submit.disabled = false
      }
    }, { class: 'danger' })
    const editor = subdialog('申请删除空间', [
      e('p', {}, '提交删除空间「', e('strong', {}, space.name), '」的申请后，需由系统管理员确认。'),
      e('div', { class: 'actions end-actions' }, button('取消', () => editor.close(), { autofocus: true }), submit),
    ])
  }

  function spaceDeletionQueue(viewDeletion) {
    const entries = e('div')
    const reload = refreshDeletionButton()
    const node = deletionSection('空间删除申请', reload, entries)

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
      e('div', { class: 'actions' }, button('查看并确认', () => viewDeletion(space, request), { 'aria-label': `查看并确认删除 ${space.name}` }), revoke))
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
    const choose = button('', () => showSpaceAdminPicker(selected(), choose.textContent))
    const remove = button('移除空间管理员', async () => {
      if (await change({ action: 'spaceAdmin', space: selected().id, user: 0 })) choose.focus({ preventScroll: true })
    })
    const node = e('section', { class: 'workspace-settings-space-admin', 'aria-label': title },
      e('div', {}, e('h3', {}, title), identity), e('div', { class: 'actions' }, choose, remove))

    function sync() {
      const { admin_id: adminID } = selected()
      const user = data.users.find(entry => entry.id === adminID)
      identity.replaceChildren(e('span', {}, user?.name || '未设置'))
      if (user?.suspended) identity.append(e('small', { class: 'workspace-settings-state is-suspended' }, '已停用'))
      choose.textContent = adminID ? '更换空间管理员' : '设置空间管理员'
      remove.hidden = !adminID
    }

    return { node, sync }
  }

  function showSpaceAdminPicker(space, title) {
    const picker = directory({
      label: '可选成员', search: '搜索成员', columns: [...personColumns, ['操作', 'action']],
      entries: data.users.filter(user => !user.suspended && user.id !== space.admin_id),
      empty: '暂无可选成员', noMatches: '没有匹配的成员',
      row: user => e('tr', {}, nameCell(user, { stackEmail: true }), emailCell(user), e('td', {},
        rowButton('设为管理员', `设为管理员 ${user.name}`, async () => {
          if (await change({ action: 'spaceAdmin', space: space.id, user: user.id }, editor)) editor.close()
        }, `assign-${user.id}`))),
    })
    const editor = subdialog(title, picker.node, true)
    picker.node.querySelector('input').focus()
  }

  function renderSystem() {
    const history = e('section', { class: 'workspace-settings-system', 'aria-label': '版本快照' }, e('p', { role: 'status' }, '正在加载快照设置…'))
    const mail = e('section', { class: 'workspace-settings-system', 'aria-label': '邮件与注册' }, e('p', { role: 'status' }, '正在加载邮件设置…'))
    content.replaceChildren(heading('系统设置'), history, mail)
    void loadHistorySettings(history)
    void loadSMTP(mail, data.users.find(user => user.id === currentUserID)?.email)
  }

  return modal
}

async function loadHistorySettings(section) {
  const path = '/api/admin/history'
  const title = e('h3', {}, '版本快照')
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
  section.replaceChildren(title, settings, e('p', { class: 'workspace-settings-muted workspace-settings-policy' },
    `停笔 ${config.idleMinutes} 分钟后，有尚未记录的内容变化时会再生成一个快照。`))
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
  const from = input('from', { type: 'email', placeholder: 'wiki@example.com' })
  const baseURL = input('baseURL', { type: 'url', placeholder: 'https://wiki.example.com' })
  const signup = checkbox('signupEnabled', '启用邮箱验证注册')
  const footer = e('div', { class: 'workspace-settings-smtp-footer' }, signup)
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
    signup.querySelector('input').checked = Boolean(settings.signupEnabled)
    dirty = false
    syncTestButton()
  }

  const editor = form(async values => {
    error.textContent = ''
    saved.textContent = ''
    const body = { ...values, port: Number(values.port), signupEnabled: Boolean(values.signupEnabled) }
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
  section.replaceChildren(e('h3', {}, '邮件与注册'), editor, test)
}
