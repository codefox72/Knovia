import { t, locale, languages } from './i18n.js'
import { api, refreshLanguage, button, element as e, field, form, input, notice, personName, userName } from './dom.js'
import { select } from './select.js'
import { icon } from './icons.js'
import { requestSpaceDeletion, retentionNotice, trashDeadline } from './trash.js'
import { refreshPending, withPending } from './settings-pending.js'
import { settingsLink, settingsPanel } from './settings.js'
import { saveWithPermissionPreview } from './permission-ui.js'
import { loadStorage } from './storage.js'
import { localSettings, roleOptions, summary } from './space-access.js'
import { spaceAISettings } from './answer-limits.js'
import './admin-settings.css'

const personColumns = [[t('姓名')], [t('邮箱'), 'email']]
const accountRoles = [['member', t('成员', 'role')], ['admin', t('管理员')]]
function spaceCreationOptions(user) {
  return [
    ['inherit', user.membersCanCreateSpaces ? t('跟随全局（当前允许）') : t('跟随全局（当前禁止）')],
    ['allow', t('允许创建')], ['deny', t('禁止创建')],
  ]
}

function spaceCreationStatus(user) {
  if (user.admin) return t('始终允许')
  const label = spaceCreationOptions(user).find(([key]) => key === user.spaceCreation)?.[1]
  if (user.spaceCreation !== 'inherit') return label
  return e('span', { class: 'space-creation-inherited', role: 'img', 'aria-label': label, title: label },
    icon('inherit'), user.membersCanCreateSpaces ? t('允许') : t('禁止'))
}

const pageSize = 10
const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' })

const searchText = item => `${item.name} ${item.email || ''}`.toLocaleLowerCase()
const errorMessage = () => e('p', { class: 'workspace-settings-error', role: 'alert' })
const showError = (modal, text = '') => { modal.querySelector('.workspace-settings-error').textContent = text }
const checkbox = (name, label) => e('label', { class: 'workspace-settings-check' }, input(name, { type: 'checkbox' }), label)
const rowButton = (label, name, action, key) => button(label, action, {
  class: 'workspace-settings-row-button', 'aria-label': name, 'data-row-action': key,
})

function nameCell(item) {
  return e('th', { scope: 'row' }, e('span', { class: 'workspace-settings-clip', title: item.name }, personName(item)))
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

function spaceDeletionRow(description, ...controls) {
  return e('section', { class: 'space-removal', 'aria-label': t('删除空间') },
    e('div', {}, e('h2', {}, t('删除空间')), description), e('div', { class: 'actions' }, controls))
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
  const previous = button(t('上一页'), () => goToPage(currentPage - 1))
  const next = button(t('下一页'), () => goToPage(currentPage + 1))
  const pages = e('nav', { class: 'workspace-settings-pages', 'aria-label': t`${label}分页` }, previous, pageLabel, next)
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
    count.textContent = t`${matches.length} 条${query ? t('结果') : t('记录')}`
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

export async function showAdminSettings(host, { section, spaceID, application, initial, deletionRequest, signupRequest, currentUserID, adminEmail, onDeleteSpace, onUpdateSpace }) {
  const scoped = !!spaceID
  const endpoint = scoped ? `/api/spaces/${spaceID}/settings` : '/api/admin'
  const content = e('div', { class: 'workspace-settings-content' }, e('p', { role: 'status' }, t('正在加载设置…')))
  const modal = e('section', { class: 'settings-panel' }, errorMessage(), content)
  host.append(modal)

  const systemViews = {
    registration: [t('注册规则'), loadSignupSettings],
    system: [t('系统设置'), loadSystemSettings],
    storage: [t('存储管理'), node => loadStorage(node, directory)],
    'attachment-index': [t('附件全文检索'), async node => {
      const { loadAttachmentIndex } = await import('./attachment-index.js')
      await loadAttachmentIndex(node, currentUserID)
    }],
    snapshots: [t('快照设置'), loadHistorySettings],
    backups: [t('自动备份'), async node => {
      const { loadBackupSettings } = await import('./backup-settings.js')
      await loadBackupSettings(node, currentUserID)
    }],
    mail: [t('邮件设置'), node => loadSMTP(node, adminEmail)],
  }
  const system = systemViews[section]
  if (system) {
    const [label, load] = system
    const body = e('section', { class: 'workspace-settings-system', 'aria-label': label }, e('p', { role: 'status' }, t('正在加载设置…')))
    content.replaceChildren(heading(label), body)
    await load(body)
    return
  }

  const subpage = (title, fields, options) => settingsPanel(host, title, [errorMessage(), fields], options)
  let data
  try {
    data = initial || await api(endpoint)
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
  const memberFilter = { query: '', offset: 0 }
  if (section === 'signups') renderSignups()
  else if (section === 'members') renderMembers()
  else if (section === 'groups') renderGroups()
  else renderSpaces()

  const queue = { signups: row => row.signups, 'space-deletions': row => row.deletions,
    'space-requests': row => row.applications?.[spaceID] || 0 }[section]
  if (queue) withPending(modal, (next, previous) => {
    if (!previous || saving || queue(next) === queue(previous)) return
    if (modal.hidden || document.querySelector('dialog[open]')) return
    void reloadQueue().catch(error => showError(modal, error.message))
  })

  let revision = 0
  async function change(body, host = modal) {
    if (saving) return false
    saving = true
    modal.dataset.saving = ''
    revision++
    showError(host)
    try {
      const previous = body.action === 'space' ? data.spaces.find(item => item.id === (body.space || spaceID)) : null
      const request = previous && previous.defaultRole === body.defaultRole
        ? { action: 'space', space: body.space, name: body.name, nameOnly: true }
        : body
      const preview = scoped && (['deleteSet', 'profile'].includes(body.action) || body.action === 'set' && body.set)
      const deleted = body.action === 'deleteSet' && data.sets.find(set => set.id === body.set)
      const saved = preview
        ? await saveWithPermissionPreview(endpoint + '/preview', body,
          token => api(endpoint, { method: 'POST', body: { ...body, preview: token } }),
          { title: deleted ? t`删除「${deleted.name}」及 ${deleted.refs} 处授权` : t('确认权限变更'),
            target: deleted ? t('相关授权将一并删除。页面会重新继承，访问范围可能扩大。') : null,
            force: true, confirm: deleted ? t('确认删除') : t('确认保存') })
        : previous && !request.nameOnly
        ? await saveWithPermissionPreview(`/api/spaces/${body.space}/settings/preview`, { defaultRole: body.defaultRole },
          preview => api(endpoint, { method: 'POST', body: { ...body, preview } }),
          { title: t`保存空间设置 · ${previous.name}`, confirm: t('确认保存') })
        : await api(endpoint, { method: 'POST', body: request })
      if (!saved) return false
      data = saved
      requests = deletionApplications(data)
      if (scoped && onUpdateSpace) {
        const updated = data.spaces.find(space => space.id === body.space)
        if (updated) onUpdateSpace(updated)
      }
      refresh?.(body.action)
      void refreshPending()
      if (data.mailWarning) showError(modal, data.mailWarning)
      else notice(scoped ? t('设置已保存') : ({ invite: t('邀请邮件已发送'), approveSignup: t('已通过注册申请'), declineSignup: t('已拒绝注册申请') })[body.action] || t('设置已保存'))
      return true
    } catch (error) {
      showError(host, error.message)
      if (scoped && host === modal && document.querySelector('dialog[open]')) notice(error.message)
      return false
    } finally {
      saving = false
      delete modal.dataset.saving
    }
  }

  async function generatePassword(body, host, email) {
    if (saving) return
    saving = true
    modal.dataset.saving = ''
    revision++
    showError(host)
    try {
      const { password } = await api(endpoint, { method: 'POST', body })
      if (!host.isConnected) return
      const value = input('generatedPassword', { value: password, readonly: true, autocomplete: 'off', spellcheck: 'false' })
      const result = subpage(t('随机密码'), [
        e('p', {}, email, t(' 的密码已生成。请复制后私下交给用户，关闭后无法再次查看。')),
        e('div', { class: 'form' },
          field(t('生成的密码'), value),
          e('div', { class: 'actions end-actions' }, button(t('完成'), () => result.close()),
            button(t('复制密码'), async () => {
              try {
                await navigator.clipboard.writeText(value.value)
                notice(t('密码已复制'))
              } catch {
                value.select()
                notice(t('请手动复制选中的密码'))
              }
            }, { class: 'primary' }))),
      ], { replace: host })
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
      delete modal.dataset.saving
    }
  }

  async function refreshDeletionRequests() {
    await reloadQueue()
    void refreshPending()
  }

  async function reloadQueue() {
    const start = ++revision
    const updated = await api(endpoint)
    if (start !== revision || saving || !modal.isConnected) return
    data = updated
    requests = deletionApplications(updated)
    refresh?.()
  }

  function refreshDeletionButton() {
    const reload = button([icon('refresh'), t('刷新')], async () => {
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
    }, { class: 'has-icon', 'aria-label': t('刷新申请状态'), title: t('刷新申请状态') })
    return reload
  }

  function renderMembers() {
    const list = directory({
      label: t('工作区成员'), search: t('搜索成员'), columns: [...personColumns, [t('角色'), 'short'], [t('状态'), 'short'], [t('创建空间'), 'creation'], [t('操作'), 'action']],
      entries: data.users, filterState: userFilter, empty: t('暂无成员'), noMatches: t('没有匹配的成员'),
      row: user => e('tr', {}, nameCell(user), emailCell(user), e('td', {}, user.admin ? t('管理员') : t('成员', 'role')),
        e('td', {}, e('span', { class: `workspace-settings-state${user.suspended ? ' is-suspended' : ''}` }, user.suspended ? t('已停用') : t('正常'))),
        e('td', { class: 'workspace-settings-creation' },
          e('span', { class: 'space-creation-caption' }, t('创建空间')), spaceCreationStatus(user)),
        e('td', {}, user.id === currentUserID ? e('span', { class: 'workspace-settings-muted' }, t('当前账号')) :
          settingsLink(`manage-${user.id}`, t('管理'), () => manageMember(user, list), { class: 'workspace-settings-row-button', 'aria-label': t`管理 ${user.name}`, 'data-row-action': `manage-${user.id}` }))),
    })
    const pending = e('section', { class: 'workspace-settings-deletions', 'aria-label': t('待接受邀请') })
    function renderInvitations() {
      const entries = data.invitations || []
      pending.replaceChildren(e('h3', {}, t('待接受邀请')), entries.length
        ? e('ul', { class: 'invitation-list' }, entries.map(item => e('li', {},
          e('div', {}, e('strong', {}, item.email),
            e('small', {}, [item.admin ? t('管理员') : t('成员', 'role'), item.groups, t`${dateTime.format(item.expires * 1000)} 到期`].filter(Boolean).join(' · '))),
          e('div', { class: 'actions' }, settingsLink(`approve-${item.id}`, t('审批通过'), () => approveInvitation(item)),
            settingsLink(`revoke-${item.id}`, t('撤销邀请'), () => revokeInvitation(item)))))) : e('p', { class: 'workspace-settings-muted' }, t('暂无待接受邀请')))
    }
    content.replaceChildren(heading(t('成员'), settingsLink('invite', [icon('plus'), t('邀请成员')], inviteMember, { class: 'primary has-icon' })), list.node, pending)
    refresh = () => {
      list.update(data.users)
      renderInvitations()
    }
    refresh()
  }

  function renderSignups() {
    const entries = data.pendingSignups || []
    const signups = e('section', { class: 'workspace-settings-deletions', 'aria-label': t('待审批注册申请') },
      e('h3', {}, t('待审批注册申请')), entries.length
        ? e('ul', { class: 'invitation-list' }, entries.map(item => e('li', {},
          e('div', {}, e('strong', {}, item.name), e('small', {}, item.email, ' · ', dateTime.format(item.created * 1000))),
          settingsLink(`signup-${item.id}`, t('审批'), () => reviewSignup(item), { 'aria-label': t`审批 ${item.name}` }))))
        : e('p', { class: 'workspace-settings-muted' }, t('暂无待审批的注册申请')))
    content.replaceChildren(signups)
    refresh = renderSignups
    if (signupRequest) {
      const item = entries.find(entry => entry.id === signupRequest)
      signupRequest = 0
      if (item) reviewSignup(item)
      else showError(modal, t('注册申请已处理或已失效。'))
    }
  }

  function reviewSignup(item) {
    const panel = subpage(t('审批注册申请'), [
      e('div', { class: 'workspace-settings-identity' }, e('strong', {}, item.name), e('span', {}, item.email)),
      e('p', { class: 'workspace-settings-muted' }, t`${dateTime.format(item.created * 1000)} 提交，邮箱已验证。`),
      e('p', {}, t('通过后，申请人可使用注册时的密码登录，成为工作区成员。拒绝后将删除本次申请。')),
      e('div', { class: 'actions end-actions' },
        button(t('拒绝申请'), () => decide('declineSignup'), { class: 'danger' }),
        button(t('通过申请'), () => decide('approveSignup'), { class: 'primary' })),
    ], { key: `signup-${item.id}` })

    async function decide(action) {
      if (await change({ action, signupRequest: item.id }, panel)) panel.close()
    }
  }

  function inviteMember() {
    const groups = data.groups.length ? e('fieldset', { class: 'invite-groups' }, e('legend', {}, t('添加到用户组（可选）')),
      data.groups.map(group => e('label', { class: 'check-line' }, input('groups', { type: 'checkbox', value: group.id }), group.name))) : null
    const editor = subpage(t('邀请成员'), form(async ({ email, role }, values) => {
      const groups = values.getAll('groups').map(Number)
      if (await change({ action: 'invite', email, role, groups }, editor)) editor.close()
    }, [field(t('邮箱'), input('email', { type: 'email', required: true, autocomplete: 'email', autofocus: true })),
      field(t('角色'), select('role', accountRoles)), groups], t('发送邀请')))
  }

  function revokeInvitation(item) {
    const confirm = subpage(t('撤销邀请'), [e('p', {}, t('撤销后，'), item.email, t(' 收到的链接将立即失效。')),
      e('div', { class: 'actions end-actions' }, button(t('取消'), () => confirm.close()),
        button(t('确认撤销'), async () => {
          if (await change({ action: 'revokeInvitation', invitation: item.id }, confirm)) confirm.close()
        }, { class: 'danger' }))])
  }

  function approveInvitation(item) {
    const editor = subpage(t('审批邀请'), [
      e('div', { class: 'workspace-settings-identity' }, e('strong', {}, item.email),
        e('span', {}, [item.admin ? t('管理员') : t('成员', 'role'), item.groups].filter(Boolean).join(' · '))),
      form(({ name }) => generatePassword({ action: 'approveInvitation', invitation: item.id, name }, editor, item.email),
        [field(t('姓名'), input('name', { required: true, maxlength: 100, autofocus: true, autocomplete: 'off' }))], t('确认通过')),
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
    const editor = subpage(t('管理成员'), [
      e('div', { class: 'workspace-settings-identity' }, e('strong', {}, personName(user)), e('span', {}, user.email)),
      form(async ({ role }) => {
        if (await change({ action: 'role', user: user.id, role }, editor)) closeManagement()
      }, [field(t('角色'), rolePicker)], t('保存角色')),
      user.admin ? e('p', { class: 'workspace-settings-muted' }, t('工作区管理员始终可以创建空间。')) :
        form(async ({ spaceCreation }) => {
          if (await change({ action: 'spaceCreation', user: user.id, spaceCreation }, editor)) await closeManagement()
        }, [field(t('空间创建权限'), creationPicker)], t('保存空间创建权限')),
      user.suspended ? null : settingsLink('reset-password', t('重置密码'), () => {
        const confirm = subpage(t('重置密码'), [
          e('p', {}, t('重置链接仅发送到成员本人的邮箱。'), user.email),
          e('div', { class: 'actions end-actions' }, button(t('取消'), () => confirm.close(), { autofocus: true }),
            button(t('确认重置'), async () => {
              try {
                await api(endpoint, { method: 'POST', body: { action: 'resetPassword', user: user.id } })
                await confirm.close()
                notice(t('重置邮件已请求发送'))
              } catch (error) { showError(confirm, error.message) }
            },
              { class: 'primary' })),
        ])
      }),
      e('div', { class: 'workspace-settings-account-status' },
        e('span', {}, user.suspended ? t('账号已停用') : t('账号正常')),
        user.suspended ? button(t('启用账号'), async () => {
          if (await change({ action: 'status', user: user.id, suspended: false }, editor)) closeManagement()
        }) : settingsLink('suspend', t('停用账号'), () => {
          const confirm = subpage(t('停用账号'), [e('p', {}, t('停用后，'), e('strong', {}, user.name), t(' 将退出登录且无法重新登录。')),
            e('div', { class: 'actions end-actions' }, button(t('取消'), () => confirm.close(), { autofocus: true }),
              button(t('确认停用'), async () => {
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
      label: t('工作区用户组'), search: t('搜索用户组'), columns: [[t('组名')], [t('成员数'), 'members'], [t('操作'), 'action']],
      entries: withCounts(), filterState: groupFilter, empty: t('暂无用户组'), noMatches: t('没有匹配的用户组'),
      row: entry => e('tr', {}, nameCell(entry), e('td', { class: 'workspace-settings-members' }, t`${entry.count} 位成员`), e('td', {},
        settingsLink(`group-${entry.id}`, t('管理成员'), () => renderGroup(entry), {
          'aria-label': t`管理 ${entry.name} 成员`, class: 'workspace-settings-row-button',
        }))),
    })
    content.replaceChildren(heading(t('用户组'), settingsLink('create-group', [icon('plus'), t('创建用户组')], () => {
      const editor = subpage(t('创建用户组'), form(async values => {
        if (await change({ action: 'group', ...values }, editor)) editor.close()
      }, [field(t('组名'), input('name', { required: true, autofocus: true }))], t('创建组')))
    }, { class: 'primary has-icon' })), list.node)
    refresh = () => list.update(withCounts())
  }

  function renderGroup(group) {
    const members = member => {
      const IDs = new Set(data.members.filter(entry => entry.group_id === group.id).map(entry => entry.user_id))
      return data.users.filter(user => IDs.has(user.id) === member)
    }
    const list = directory({
      label: t('组成员'), search: t('搜索组成员'), columns: [...personColumns, [t('操作'), 'action']], entries: members(true),
      empty: t('暂无组成员'), noMatches: t('没有匹配的成员'),
      row: user => e('tr', {}, nameCell(user), emailCell(user), e('td', {},
        rowButton(t('移出'), t`移出 ${user.name}`, () => change({ action: 'member', group: group.id, user: user.id, remove: true }), `remove-${user.id}`))),
    })
    const add = settingsLink('add-group-member', [icon('plus'), t('添加组成员')], () => {
      const picker = directory({
        label: t('可添加成员'), search: t('搜索成员'), columns: [...personColumns, [t('操作'), 'action']], entries: members(false),
        empty: t('暂无可添加的成员'), noMatches: t('没有匹配的成员'),
        row: user => e('tr', {}, nameCell(user), emailCell(user), e('td', {},
          rowButton(t('添加'), t`添加 ${user.name}`, async () => {
            if (await change({ action: 'member', group: group.id, user: user.id }, editor)) picker.update(members(false))
          }, `add-${user.id}`))),
      })
      const editor = subpage(t('添加组成员'), picker.node)
      picker.node.querySelector('input').focus()
    }, { class: 'primary' })
    const parentRefresh = refresh
    const panel = subpage(group.name, [add, list.node], { backLabel: t('返回用户组') })
    refresh = () => { parentRefresh(); list.update(members(true)) }
    panel.addEventListener('close', () => { refresh = parentRefresh }, { once: true })
  }

  function renderSpaces() {
    const header = heading(scoped ? t('空间设置') : t('空间统计'), section !== 'space-deletions' ? null :
      settingsLink('space-trash', [icon('trash'), t('空间回收站')], openSpaceTrash, { class: 'has-icon space-trash-link' }))
    const sections = e('div', { class: 'space-sections' })
    refresh = renderSpaces
    content.replaceChildren(header, sections)
    // A space manager receives the deletion policy only if they are also
    // a workspace administrator. Both settings views share the confirmation.
    const retentionPolicy = data.retention?.[0]
    function viewDeletion(space, request = null) {
      return onDeleteSpace(space, { request, onRefresh: refreshDeletionRequests,
        onDeleted: scoped ? undefined : refreshDeletionRequests,
        openPanel: (title, fields) => settingsPanel(host, title, fields, request ? { key: `deletion-${request.id}` } : {}) })
    }
    if (scoped) {
      const space = data.spaces[0]
      if (application) {
        header.append(e('div', { class: 'space-context' }, e('span', {}, t('当前空间')), e('strong', {}, space.name)))
        sections.append(...localSettings(data, change, memberFilter, currentUserID, application))
        const target = sections.querySelector('.access-row, [role=status]')
        target.tabIndex = -1
        target.focus()
        return
      }
      if (section === 'space-ai') {
        sections.append(spaceSection(t('AI 问答'), spaceAISettings(space.id)))
        return
      }
      if (section !== 'managed') {
        sections.append(...localSettings(data, change, memberFilter, currentUserID, null, section))
        return
      }
      const permission = select('defaultRole', roleOptions(data.sets))
      permission.value = space.defaultRole
      const settings = form(values => change({ action: 'space', space: space.id, ...values }),
        [field(t('名称'), input('name', { required: true, value: space.name })), field(t('页面默认权限'), permission)], t('更新空间'))
      settings.classList.add('space-form')
      sections.append(spaceSection(t('基本设置'), settings,
        e('p', { class: 'access-hint' }, t('此权限决定成员能否创建顶层页面。子页面继承父页权限，个人和用户组请在页面上授权。'))),
        ...localSettings(data, change, memberFilter, currentUserID, null, section))
      if (retentionPolicy) {
        const request = requests.find(entry => entry.space_id === space.id)
        const key = request ? `deletion-${request.id}` : `delete-space-${space.id}`
        const remove = settingsLink(key, [icon('trash'), t('删除整个空间')],
          () => viewDeletion(space, request), { class: 'has-icon workspace-settings-delete' })
        const mode = retentionPolicy.immediate ? t('立即永久删除') : t('移入回收站，保留 30 天')
        sections.append(spaceDeletionRow(e('p', {}, t('空间删除方式'), ' · ', mode), remove))
      } else {
        const deletion = spaceDeletionApplication(() => space)
        sections.append(deletion.node)
        deletion.sync()
      }
      return
    }
    const mode = select('retention', [['trash', t('移入回收站，保留 30 天')], ['immediate', t('立即永久删除')]])
    mode.value = retentionPolicy.immediate ? 'immediate' : 'trash'
    const retention = form(({ retention }) => change({ action: 'retention', immediate: retention === 'immediate' }),
      [field(t('删除空间时'), mode), e('p', {}, t('更改设置不会清空回收站。'))], t('保存设置'))
    const filter = select('state', [['all', t('全部空间')], ['one', t('仅一名管理员')], ['zero', t('冻结')], ['over', t('超出配额')]])
    const list = e('div')
    const renderList = () => {
      const items = data.spaces.filter(s => ({ all: true, one: s.adminCount === 1, zero: !s.adminCount, over: s.quota && s.bytes > s.quota })[filter.value])
      list.replaceChildren(...items.sort((a,b) => b.bytes - a.bytes).map(s => e('div', { class: 'access-row' },
        e('div', {}, e('strong', {}, s.name), e('p', {}, summary(s))),
        settingsLink(`delete-space-${s.id}`, t('删除整个空间'), () => viewDeletion(s),
          { class: 'workspace-settings-delete', 'aria-label': t`删除空间 ${s.name}` }))))
      if (!items.length) list.append(e('p', {}, t('暂无空间')))
    }
    filter.addEventListener('change', renderList)
    renderList()
    if (section === 'spaces') {
      sections.append(spaceSection(t('空间用量'), filter, list))
      return
    }
    const deletion = spaceDeletionQueue(viewDeletion)
    const actions = { trashSpace: t('移入空间回收站'), restoreSpace: t('恢复空间'), purgeSpace: t('永久删除空间') }
    const log = e('details', { class: 'space-section' }, e('summary', {}, t('最近操作')),
      data.spaceLog.map(item => e('p', {}, dateTime.format(item.created * 1000), ' · ', userName(item.actor, item.suspended), ' · ', actions[item.action], ' · ', item.spaceName)))
    sections.append(deletion.node, spaceSection(t('空间删除方式'), retention), log)
    deletion.sync()
    if (deletionRequest) {
      const request = requests.find(entry => entry.id === deletionRequest)
      deletionRequest = 0
      if (request) viewDeletion(request.space, request)
      else showError(modal, t('删除申请已处理或撤销。'))
    }
  }

  function openSpaceTrash() {
    const list = e('div', { class: 'space-requests', 'aria-live': 'polite' })
    const panel = subpage(t('空间回收站'), [
      e('p', {}, retentionNotice, t('仅系统管理员可以恢复或永久删除空间。')),
      e('div', { class: 'space-sections' }, list),
    ])

    function renderTrash() {
      const items = data.spaceTrash.map(space => e('li', {},
        e('div', {}, e('strong', {}, space.name), e('p', {}, summary(space)), e('small', {}, userName(space.deletedBy, space.deletedBySuspended), ' · ', trashDeadline(space.expiresAt))),
        e('div', { class: 'actions' },
          button(t('恢复'), () => updateTrash(space), { 'aria-label': t`恢复空间 ${space.name}` }),
          settingsLink(`purge-space-${space.id}`, t('永久删除'), () => confirmPurge(space),
            { class: 'workspace-settings-delete', 'aria-label': t`永久删除空间 ${space.name}` }))))
      list.replaceChildren(items.length ? e('div', {}, e('ul', {}, items), button(t('清空回收站'), () => confirmPurge(null), { class: 'danger' })) : e('p', {}, t('空间回收站为空。')))
    }

    function confirmPurge(space) {
      const all = [...data.spaceTrash].sort((a, b) => a.id - b.id)
      const expected = space ? space.name : t('清空回收站')
      const confirm = subpage(t('永久删除空间'), form(async values => {
        if (values.name !== expected) return showError(confirm, t('输入的名称不匹配'))
        if (!space) values.name = all.map(item => `${item.id}@${item.expiresAt},`).join('')
        await updateTrash(space, confirm, values)
      }, [e('p', {}, space ? space.name : all.map(item => item.name).join('、')), e('p', {}, t('此操作无法撤销。')),
        field(t`输入「${expected}」`, input('name', { required: true })), field(t('当前密码'), input('password', { type: 'password', required: true }))], t('永久删除')))
    }

    async function updateTrash(space, confirm, body) {
      if (saving) return
      saving = true
      showError(confirm || panel)
      const path = `/api/admin/space-trash/${space?.id ?? 'empty'}`
      try {
        if (confirm) await api(path, { method: space ? 'DELETE' : 'POST', body })
        else await api(`${path}/restore`, { method: 'POST' })
        await confirm?.close()
        notice(confirm ? t('空间已永久删除') : t('空间已恢复'))
      } catch (error) {
        showError(confirm || panel, error.status === 404 ? t('空间已恢复或已永久删除。') : error.message)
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

  function spaceDeletionApplication(selected) {
    const status = e('p', { class: 'workspace-settings-muted', role: 'status' })
    const apply = settingsLink('apply-deletion', [icon('trash'), t('申请删除空间')], () => applyForDeletion(selected()),
      { class: 'has-icon workspace-settings-delete' })
    const reload = refreshDeletionButton()
    const node = spaceDeletionRow(status, reload, apply)

    function sync() {
      apply.dataset.settingsLink = `apply-deletion-${selected().id}`
      const pending = requests.some(request => request.space_id === selected().id)
      const active = document.activeElement
      status.textContent = pending ? t('等待系统管理员确认。此空间和页面仍可使用。') : t('同意申请后，工作区管理员将按工作区设置删除空间。')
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
    const node = e('section', { class: 'space-requests', 'aria-label': t('空间删除申请') },
      e('header', {}, e('h2', {}, t('空间删除申请')), e('span', {}, t('全部空间')), reload), entries)

    function row(request) {
      const { space } = request
      const revoke = button(t('撤销申请'), async () => {
        if (revoke.disabled) return
        revoke.disabled = true
        showError(modal)
        try {
          await api(`/api/spaces/${space.id}/deletion/${request.id}`, { method: 'DELETE' })
          requests = requests.filter(entry => entry.id !== request.id)
          refresh?.()
          void refreshPending()
          if (document.activeElement === document.body) reload.focus()
          notice(t('已撤销删除申请'))
        } catch (error) {
          showError(modal, error.status === 409 || error.status === 404 ? t('删除申请已变更，请刷新申请状态后再操作。') : error.message)
        } finally {
          revoke.disabled = false
        }
      }, { 'aria-label': t`撤销删除申请 ${space.name}` })
      return e('li', {}, e('div', {}, e('strong', {}, space.name),
        e('small', { class: 'workspace-settings-muted' }, userName(request.requester, request.suspended), ' · ', dateTime.format(new Date(request.requested_at * 1000)))),
      e('div', { class: 'actions' }, settingsLink(`deletion-${request.id}`, t('查看并确认'), () => viewDeletion(space, request), { 'aria-label': t`查看并确认删除 ${space.name}` }), revoke))
    }

    function sync() {
      entries.replaceChildren(requests.length ? e('ul', {}, requests.map(row))
        : e('p', { class: 'workspace-settings-muted' }, t('暂无删除申请')))
    }

    return { node, sync }
  }


}

async function loadSystemSettings(section) {
  const space = e('div')
  const language = e('div')
  section.replaceChildren(language, space)
  await Promise.all([loadLanguageSettings(language), loadSpaceCreationSettings(space)])
}

async function loadLanguageSettings(section) {
  const path = '/api/admin/language'
  const error = errorMessage()
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const language = select('defaultLanguage', languages)
  try {
    language.value = (await api(path)).defaultLanguage
  } catch (failure) {
    error.textContent = failure.message
    section.replaceChildren(error, button(t('重试'), () => loadLanguageSettings(section)))
    return
  }
  section.replaceChildren(e('section', { class: 'settings-card' },
    e('h2', {}, t('语言设置')),
    e('p', {}, t('适用于访客和未单独选择语言的成员。成员可在偏好设置中更改界面语言。')),
    form(async ({ defaultLanguage }) => {
      error.textContent = saved.textContent = ''
      try {
        await api(path, { method: 'PUT', body: { defaultLanguage } })
        saved.textContent = t('默认语言已保存')
        await refreshLanguage()
      } catch (failure) {
        error.textContent = failure.message
      }
    }, [field(t('默认语言'), language), error, saved], t('保存默认语言'))))
}

async function loadSpaceCreationSettings(section) {
  const path = '/api/admin/space-creation'
  const error = errorMessage()
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const enabled = checkbox('membersCanCreateSpaces', t('允许所有用户创建空间'))
  try {
    const settings = await api(path)
    enabled.querySelector('input').checked = settings.membersCanCreateSpaces
  } catch (failure) {
    error.textContent = failure.message
    section.replaceChildren(error, button(t('重试'), () => loadSpaceCreationSettings(section)))
    return
  }
  section.replaceChildren(e('section', { class: 'settings-card' },
    e('h2', {}, t('空间创建权限')),
    e('p', {}, t('此设置适用于跟随全局的普通成员。可在「成员 → 管理」中单独允许或禁止创建空间。工作区管理员始终可以创建空间。')),
    form(async values => {
      error.textContent = ''
      saved.textContent = ''
      try {
        await api(path, { method: 'PUT', body: { membersCanCreateSpaces: !!values.membersCanCreateSpaces } })
        saved.textContent = t('空间创建设置已保存')
      } catch (failure) {
        error.textContent = failure.message
      }
    }, [enabled, error, saved], t('保存空间创建设置'))))
}

async function loadSignupSettings(section) {
  const path = '/api/admin/signup'
  const error = errorMessage()
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const enabled = checkbox('signupEnabled', t('允许通过邮箱验证自行注册'))
  const approval = checkbox('signupApprovalRequired', t('自行注册需工作区管理员审批'))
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
    section.replaceChildren(error, button(t('重试'), () => loadSignupSettings(section)))
    return
  }
  section.replaceChildren(e('section', { class: 'settings-card' },
    e('h2', {}, t('开放注册')),
    e('p', {}, t('开放注册前，请先在邮件设置中配置邮件服务。')),
    form(async values => {
      error.textContent = ''
      saved.textContent = ''
      try {
        const settings = await api(path, { method: 'PUT', body: {
          signupEnabled: !!values.signupEnabled, signupApprovalRequired: !!values.signupApprovalRequired,
          signupAllowedDomains: values.signupAllowedDomains.split(/[\s,，;；、]+/).filter(Boolean),
        } })
        domains.value = settings.signupAllowedDomains.join('\n')
        saved.textContent = t('注册设置已保存')
      } catch (failure) {
        error.textContent = failure.message
      }
    }, [enabled, approval,
      e('small', { class: 'workspace-settings-muted' }, t('请在「成员」中审批注册申请。关闭审批后，新用户验证邮箱并完成注册即可登录，已有申请仍需审批。')),
      field(t('允许注册的邮箱域名'), domains),
      e('small', { id: 'signup-domains-help', class: 'workspace-settings-muted' },
        t('留空允许所有域名。多个域名用逗号、空格或换行分隔。子域名需单独填写。保存后对新注册和待审批申请生效。')),
      error, saved], t('保存注册设置'))))
}

async function loadHistorySettings(section) {
  const path = '/api/admin/history'
  const title = e('h2', {}, t('版本快照'))
  const error = errorMessage()
  let config
  try {
    config = await api(path)
  } catch (failure) {
    error.textContent = failure.message
    section.replaceChildren(title, error, button(t('重试'), () => loadHistorySettings(section)))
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
      saved.textContent = t('快照设置已保存')
    } catch (failure) {
      error.textContent = failure.message
    }
  }, [field(t('快照间隔（分钟）'), interval), error, saved], t('保存快照设置'))
  settings.classList.add('workspace-settings-history-form')
  section.replaceChildren(e('section', { class: 'settings-card' }, title,
    e('p', {}, t`停笔 ${config.idleMinutes} 分钟后，有尚未记录的内容变化时会再生成一个快照。`), settings))
}

async function loadSMTP(section, adminEmail = '') {
  const path = '/api/admin/smtp'
  let settings
  try {
    settings = await api(path)
  } catch (error) {
    section.replaceChildren(e('p', { class: 'workspace-settings-error', role: 'alert' }, error.message),
      button(t('重试'), () => loadSMTP(section, adminEmail)))
    return
  }
  const host = input('host', { placeholder: 'smtp.example.com' })
  const port = input('port', { type: 'number', min: 1, max: 65535, required: true, placeholder: '587' })
  const security = select('security', [['starttls', 'STARTTLS'], ['tls', 'TLS'], ['none', t('不加密')]])
  const username = input('username', { autocomplete: 'off' })
  const password = input('password', { type: 'password', autocomplete: 'new-password' })
  const from = input('from', { type: 'email', placeholder: 'knovia@example.com' })
  const baseURL = input('baseURL', { type: 'url', placeholder: 'https://knovia.example.com' })
  const footer = e('div', { class: 'workspace-settings-smtp-footer' })
  const passwordHelp = e('small', { class: 'workspace-settings-muted' })
  const error = errorMessage()
  const saved = e('p', { class: 'workspace-settings-saved', role: 'status' })
  const recipient = input('email', { type: 'email', required: true, value: adminEmail })
  const testControls = e('div', { class: 'workspace-settings-smtp-footer' }, field(t('测试收件邮箱'), recipient))
  const testError = errorMessage()
  const testStatus = e('p', { class: 'workspace-settings-saved', role: 'status' })
  let dirty = false
  let sending = false
  const test = form(async ({ email }) => {
    if (sendButton.disabled) return
    sending = true
    syncTestButton()
    testError.textContent = ''
    testStatus.textContent = t('正在发送测试邮件…')
    try {
      await api(`${path}/test`, { method: 'POST', body: { email } })
      testStatus.textContent = t('SMTP 服务器已接受测试邮件，请检查收件箱。')
    } catch (failure) {
      testStatus.textContent = ''
      testError.textContent = failure.message
    } finally {
      sending = false
      syncTestButton()
    }
  }, [testControls,
    e('small', { class: 'workspace-settings-muted workspace-settings-span' }, t('测试使用已保存的 SMTP 设置。修改后请先保存。')),
    testError, testStatus], t('发送测试邮件'))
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
    passwordHelp.textContent = settings.passwordSet ? t('留空可保留已保存的密码。清空用户名可移除身份验证。') : t('SMTP 服务商要求身份验证时填写。')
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
      saved.textContent = t('邮件设置已保存')
    } catch (failure) {
      error.textContent = failure.message
    }
  }, [field(t('SMTP 主机'), host), field(t('端口'), port), field(t('连接加密'), security),
    e('small', { class: 'workspace-settings-muted workspace-settings-span' }, t('请按邮件服务商提供的端口选择加密方式。TLS 在连接时立即加密，STARTTLS 在连接后升级为加密传输。')),
    field(t('SMTP 用户名'), username),
    e('div', {}, field(t('SMTP 密码'), password), passwordHelp), field(t('发件人地址'), from),
    e('div', { class: 'workspace-settings-span' }, field(t('公开站点地址'), baseURL),
      e('small', { class: 'workspace-settings-muted' }, t('验证邮件中的链接使用此地址，并自动附上应用子路径。'))),
    footer, error, saved], t('保存邮件设置'))
  footer.append(editor.querySelector('button[type=submit]'))
  editor.classList.add('workspace-settings-smtp-form')
  editor.addEventListener('input', () => {
    dirty = true
    syncTestButton()
  })
  syncFields()
  section.replaceChildren(e('h2', {}, t('SMTP 配置')), editor, e('h2', {}, t('发送测试邮件')), test)
}
