import { api, button, dialog, element as e, field, form, input, notice, personName, popoverMenu } from './dom.js'
import { bytes, spaceMemberSettings } from './storage.js'
import { icon } from './icons.js'
import { select } from './select.js'
import { t, locale } from './i18n.js'
import { sharePolicyForm } from './share-policy.js'
import './space-access.css'

export const visibilityOptions = [['private', t('私有 · 仅限邀请')], ['approval', t('可发现 · 需审批')], ['open', t('开放 · 自行加入')]]
export const presets = [['view', t('只读')], ['edit', t('可编辑')], ['none', t('不可读')]]
export const roleOptions = (sets = []) => [...presets, ...sets.map(set => [`set:${set.id}`, set.name])]
export const can = (item, action) => item?.abilities?.includes(action)
const operations = {
  read: t('阅读正文'), history: t('查看历史'), download: t('下载附件'), export: t('导出'),
  comment: t('评论'), edit: t('编辑正文'), properties: t('修改标题和标签'), upload: t('上传附件'),
  restore: t('恢复历史版本'), create: t('创建及移除本人页面'), move: t('移动本人页面'), copy: t('复制页面'),
  sort: t('排序'), import: t('导入文件'), share: t('站外分享'),
}
export const operationNames = ops => ops?.map(key => operations[key]).join(locale === 'en' ? ', ' : '、')
const check = (key, label, checked, disabled = false) => e('label', { class: 'access-check' },
  input(key, { type: 'checkbox', checked, disabled }), label)
const stack = (...children) => e('div', { class: 'access-stack' }, children)
const hint = text => e('p', { class: 'access-hint' }, text)
const row = (name, details, ...actions) => e('div', { class: 'access-row' },
  e('div', {}, e('strong', {}, name), details ? hint(details) : null),
  e('div', { class: 'actions' }, actions))
const visibility = space => new Map(visibilityOptions).get(space.visibility)
const panel = (title, ...items) => e('section', { class: 'space-section', 'aria-label': title }, e('h2', {}, title), stack(items))
export function summary(space) {
  const usage = n => n ? (n / 1048576).toLocaleString(locale, { maximumFractionDigits: 2 }) + ' MB' : '0 MB'
  return [visibility(space), space.managers || t('冻结'), t`${space.memberCount} 名成员`,
    t`${space.pageCount} 页`, t`回收站 ${space.trashCount} 页`, t`${space.fileCount} 个附件`,
    usage(space.bytes) + (space.quota ? ' / ' + usage(space.quota) : ''), t`${space.shareCount} 个站外链接`].join(' · ')
}

export function spaceFields(space = {}) {
  const type = select('visibility', visibilityOptions)
  type.value = space.visibility || 'private'
  return [field(t('开放性'), type), field(t('空间介绍'), input('introduction', { maxlength: 300, value: space.introduction || '' })),
    check('sharing', t('允许有分享权限的成员发起站外分享'), !!space.sharing),
    hint(t('工作区管理员可查看空间名称、管理员和用量。开放和需审批空间的介绍对工作区成员可见。'))]
}

export function leaveSpace(space, visit) {
  const resign = space.manageable
  const action = resign ? 'resign' : 'leave'
  const title = resign ? t('退出空间管理') : t('退出空间')
  const modal = dialog(title, stack(e('strong', {}, space.name),
    hint(resign ? t('离任后仍是普通成员。必须有另一名有效管理员。') : t('退出后将无法访问空间内容，你发起的站外链接将失效。')),
    button(title, async () => {
      await api(`/api/spaces/${space.id}/participation`, { method: 'POST', body: { action } })
      modal.close()
      await visit(0, resign ? space.id : 0)
    }, { class: 'danger' })))
}

export function localSettings(data, change, memberFilter, userId, application, section) {
  const space = data.spaces[0]
  const memberIDs = new Set(data.spaceMembers.map(m => m.user_id))
  const users = new Map(data.users.map(u => [u.id, u]))
  const memberName = (id, fallback) => users.has(id) ? personName(users.get(id)) : fallback
  const managers = data.admins.map(a => a.user_id)
  const waiting = new Map(data.requests.map(r => [r.user_id, r]))
  const banned = new Set(data.bans.map(b => b.user_id))
  const choices = data.users.filter(u => !u.suspended && !memberIDs.has(u.id) && !waiting.has(u.id) &&
    !banned.has(u.id)).map(u => [u.id, u.name])
  const invite = choices.length ? form(({ user }) => change({ action: 'invite', user: Number(user) }),
    [field(t('工作区成员'), select('user', choices))], t('发送邀请')) : null
  const incoming = data.requests.filter(r => application
    ? space.id === application.spaceId && r.kind === 'apply' && r.id === application.id
    : r.kind !== 'manager').map(r => {
    const act = (action, note) => change({ action, request: r.id, note })
    return r.kind === 'apply' ? row(memberName(r.user_id, r.name), r.note || t('申请加入'), button(t('通过'), () => act('approve')),
      button(t('拒绝'), () => {
        const editor = dialog(t('拒绝申请'), form(async ({ note }) => {
          if (await act('reject', note)) editor.close()
        }, [field(t('说明'), input('note', { maxlength: 300 }))], t('确认拒绝')))
      })) : row(memberName(r.user_id, r.name), t('邀请待接受'), button(t('撤销邀请'), () => act('cancel')))
  })
  if (application) return [panel(t('申请与邀请'), incoming.length ? incoming : e('p', { role: 'status' }, t('事项已处理或权限已变化。')))]
  function memberActions(u, settings) {
    const protectedMember = u.suspended || managers.includes(u.id)
    if (protectedMember && !settings.length) return null
    const pending = waiting.get(u.id)
    const act = action => change({ action, user: u.id })
    const remove = action => {
      const title = action === 'ban' ? t('移除并禁止再次加入') : t('移除成员')
      const modal = dialog(title, stack(e('strong', {}, u.name), hint(t('成员将失去空间访问权，发起的分享将失效。')),
        button(title, async () => { if (await act(action)) modal.close() }, { class: 'danger' })))
    }
    const label = t`管理 ${u.name}`
    const manage = button([t('管理'), icon('chevron')], () => popoverMenu(manage, label, [settings, protectedMember ? null : [
      pending?.kind === 'manager' ? button(t('撤销邀请'), () => change({ action: 'cancel', request: pending.id })) : null,
      managers.length < 2 && !pending ? button(t('邀请共同管理'), () => act('manager')) : null,
      button(t('移除成员'), () => remove('remove')), button(t('移除并禁止再次加入'), () => remove('ban')),
    ]], 'end'), { class: 'has-icon', 'aria-label': label, 'aria-haspopup': 'menu', 'aria-expanded': 'false' })
    return manage
  }
  if (section === 'space-requests') return [panel(t('申请与邀请'),
    incoming.length ? incoming : hint(t('暂无申请与邀请')), invite,
    data.bans.map(b => row(memberName(b.user_id), t('禁止加入'), button(t('解除禁止'), () => change({ action: 'unban', user: b.user_id })))))]
  if (section === 'space-members') return [spaceMemberSettings(space, {
    members: data.users.filter(u => memberIDs.has(u.id)), managers, memberActions, filter: memberFilter,
    pending: id => waiting.get(id)?.kind === 'manager',
  })]
  const sets = data.sets.map(item => row(item.name, [item.description, operationNames(JSON.parse(item.abilities)), t`引用 ${item.refs} 处`].filter(Boolean).join(' · '),
    button(t('编辑'), () => editPermissionSet(change, item)), button(t('删除'), () =>
      change({ action: 'deleteSet', set: item.id }))))
  const actions = {
    cleanAttachments: t('清理无引用附件'),
    memberQuota: t('成员配额变更'), invite: t('邀请成员'), apply: t('申请加入'), approve: t('通过申请'), reject: t('拒绝申请'), manager: t('邀请共同管理'),
    join: t('加入空间'), accept: t('接受邀请'), decline: t('拒绝邀请'), withdraw: t('撤回申请'), cancel: t('撤销邀请'),
    ban: t('禁止加入'), unban: t('解除禁止'), remove: t('移除成员'), leave: t('退出空间'), resign: t('退出空间管理'),
    profile: t('开放与分享'), space: t('更新空间'), set: t('保存集合'), deleteSet: t('删除集合'),
    groupAdd: t('添加组成员'), groupRemove: t('移除组成员'), permissions: t('页面权限'), trashPage: t('移入回收站'), restorePage: t('恢复页面'), purgePage: t('永久删除页面'), restoreSpace: t('恢复空间'), trashSpace: t('移入空间回收站'),
  }
  const events = data.events.map(ev => {
    const pageEvent = ['permissions', 'trashPage', 'restorePage', 'purgePage'].includes(ev.action)
    let subject = pageEvent ? '#' + ev.subject : memberName(ev.subject)
    let detail = ev.detail
    if (ev.action === 'memberQuota') {
      if (!ev.subject) subject = t('成员配额缺省')
      detail = detail.split(' → ').map(value => value === '-1' ? (ev.subject ? t('跟随空间') : t('跟随系统'))
        : value === '0' ? t('不限') : bytes(Number(value))).join(' → ')
    }
    return row(memberName(ev.actor, ev.name), [new Date(ev.created * 1000).toLocaleString(locale), ' · ', actions[ev.action] || ev.action,
      subject ? [' · ', subject] : null, detail ? [' · ', detail] : null])
  })
  if (section === 'managed') return [e('details', { class: 'space-section' }, e('summary', {}, t('最近操作')), stack(events))]
  return [
    panel(t('开放与分享'), form(v => change({ action: 'profile', visibility: v.visibility, introduction: v.introduction, sharing: !!v.sharing }),
      [...spaceFields(space), hint(t('关闭分享会撤销现有链接。离开需审批模式将终止待处理的加入申请。'))], t('保存设置'))),
    space.sharePolicy ? panel(t('站外分享规则'), sharePolicyForm(space, userId)) : null,
    panel(t('自定义权限集合'), hint(t('保存后，可在页面默认权限或单个页面的权限设置中选用。')), sets,
      button([icon('plus'), t('新建权限集合')], () => editPermissionSet(change), { class: 'has-icon' })),
  ].filter(Boolean)
}

const permissionGroups = [
  ['file', t('阅读与导出'), ['read', 'history', 'download', 'export']],
  ['clock', t('编辑与版本'), ['edit', 'properties', 'upload', 'restore']],
  ['folder', t('页面管理'), ['create', 'import', 'move', 'copy', 'sort']],
  ['comment', t('协作与分享'), ['comment', 'share']],
]

const prerequisites = {
  upload: ['edit'],
  import: ['create'],
  restore: ['history', 'edit', 'properties'],
}

function editPermissionSet(change, item = {}) {
  const enabled = new Set(JSON.parse(item.abilities || '[]'))
  const boxes = new Map()
  const count = e('span', { class: 'set-count' })
  const message = e('span', { 'aria-live': 'polite' })
  const groups = permissionGroups.map(([glyph, label, keys]) =>
    e('section', { class: 'set-group', role: 'group', 'aria-label': label },
      e('h3', {}, icon(glyph), label),
      e('div', { class: 'set-options' }, keys.map(key => {
        const mandatory = key === 'read'
        const box = input(key, { type: 'checkbox', checked: mandatory || enabled.has(key), disabled: mandatory, 'aria-label': operations[key] })
        boxes.set(key, box)
        return e('label', { class: 'set-option' }, e('span', { class: 'set-check' }, box, icon('tick')), operations[key],
          mandatory ? e('small', {}, t('必选')) : null)
      }))))
  const selected = () => [...boxes].filter(([, box]) => box.checked).map(([key]) => key)
  function updateCount() {
    count.textContent = t`已选 ${selected().length} / ${boxes.size} 项`
  }
  function adjust({ target: { name, checked } }) {
    const related = checked ? prerequisites[name] ?? []
      : Object.keys(prerequisites).filter(key => prerequisites[key].includes(name))
    const adjusted = related.filter(key => boxes.get(key).checked !== checked)
    for (const key of adjusted) boxes.get(key).checked = checked
    message.textContent = !adjusted.length ? '' : checked
      ? t`已同时勾选「${operationNames(adjusted)}」`
      : t`已同时取消「${operationNames(adjusted)}」`
    updateCount()
  }
  updateCount()
  const identity = e('div', { class: 'set-identity' },
    field(t('名称'), input('name', { required: true, maxlength: 64, autofocus: true, value: item.name || '', placeholder: t('例如，内容校对') })),
    field(t('说明'), input('description', { maxlength: 300, value: item.description || '', placeholder: t('选填，简述适用场景') })))
  const categories = e('div', { class: 'set-categories' }, permissionGroups.map(([glyph, label], index) =>
    button([icon(glyph), label], () => selectCategory(index), { class: 'has-icon' })))
  function selectCategory(index) {
    groups.forEach((group, i) => {
      group.toggleAttribute('data-selected', i === index)
      categories.children[i].setAttribute('aria-pressed', String(i === index))
    })
  }
  selectCategory(0)
  const body = e('div', { class: 'set-body' }, identity, categories,
    e('div', { class: 'set-groups', onchange: adjust }, groups))
  const fields = form(async ({ name, description }) => {
    if (await change({ action: 'set', set: item.id, name, description, abilities: selected() }, editor)) editor.close()
  }, [body], t('保存集合'))
  const submit = fields.querySelector('[type=submit]')
  fields.append(e('footer', { class: 'set-footer' },
    e('div', { class: 'workspace-settings-error', role: 'alert' }),
    e('div', { class: 'set-feedback' }, count, message),
    button(t('取消'), () => editor.close()), submit))
  const editor = dialog(item.id ? t('编辑权限集合') : t('新建权限集合'), fields)
  editor.classList.add('permission-set-editor')
  editor.querySelector('h2').prepend(icon('key'))
}
