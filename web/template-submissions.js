import { refreshPending } from './settings-pending.js'
import { button, element as e, field, input } from './dom.js'
import { t } from './i18n.js'

const status = {
  pending: t('待审核'), approved: t('已通过'), rejected: t('已拒绝'),
}
const type = kind => kind === 'page' ? t('页面模板') : t('目录模板')
const scope = () => e('p', { class: 'template-sharing' },
  t('副本仅供工作区管理员审核。通过后可加入空间模板，另行发布后所有有权新建空间的成员都可使用。源模板的修改或停用不会影响副本。'))

// Both parties see the same unexpanded snapshot. Literal template text never
// goes through an HTML renderer or loads a resource from the source space.
function inspect({ kind, copy }, showScope = true) {
  return e('section', { class: 'template-copy' },
    e('h3', {}, copy.name), e('small', {}, type(kind)), showScope ? scope() : null,
    copy.fields?.map(item => e('p', {}, item.label, ' · ', item.required ? t('必填') : t('选填'),
      ' · ', t('最大长度'), ' ', item.limit)),
    copy.nodes.map(node => e('div', { class: 'template-copy-node', style: 'margin-inline-start:' + node.depth * 6 + 'px' },
      e('strong', {}, node.title), node.optional ? e('small', {}, ' · ', t('可选分支')) : null,
      node.body ? e('p', {}, node.body) : null)))
}

function receipt(item) {
  return e('section', { role: 'status' },
    e('strong', {}, item.name), ' · #', item.id, ' · ', e('span', {}, status[item.status]),
    e('p', {}, item.status === 'pending' ? t('可在「我的提交」查看审核结果。')
      : item.status === 'approved' ? t('可在空间模板草稿中添加这个副本。尚未发布。') : t('未加入可用副本。')))
}

// The source view lists only the signed-in manager's receipts for this
// library. Workspace views never receive a source space or template ID.
function listing(path, request, host, choose) {
  const list = e('div', { class: 'template-node-list' })
  const more = button(t('加载更多'), () => load(next))
  let next
  function load(before) {
    return request(path + (before ? '&before=' + before : ''), items => {
      if (!before) {
        list.replaceChildren()
        host.replaceChildren(button(t('刷新'), () => load()), list, more)
        if (!items.length) list.append(e('p', {}, t('暂无记录')))
      }
      for (const item of items) {
        list.append(e('div', { class: 'template-row' },
          choose ? button(item.name, () => choose(item.id)) : e('strong', {}, item.name),
          e('small', {}, type(item.kind), ' · #', item.id, ' · ', e('span', {}, status[item.status]))))
      }
      next = items.at(-1)?.id
      more.hidden = items.length < 50
    })
  }
  return load()
}

export function submissionViews({ userId, space, kind, content, request, library, access }) {
  const endpoint = (space ? '/api/spaces/' + space : '/api') + '/template-submissions'
  const list = endpoint + '?userId=' + userId + (space ? '&kind=' + kind : '')
  const label = space ? t('我的提交') : t('审核模板副本')
  const back = () => button(t('返回模板列表'), library)
  function showReceipt(item) {
    void refreshPending()
    access(list)
    content.replaceChildren(back(), receipt(item), button(label, open))
  }
  function review(id) {
    request(list + '&id=' + id, item => {
      const decide = action => request(endpoint, showReceipt, { userId, id, action, token: item.token })
      content.replaceChildren(button(t('返回列表'), open), inspect(item), e('p', {}, status[item.status]))
      if (item.status === 'pending') content.append(
        button(t('通过审核'), () => decide('approve'), { class: 'primary' }),
        button(t('拒绝副本'), () => decide('reject')))
    })
  }
  function open() {
    access(list)
    const host = e('section', { class: 'template-node-list' })
    content.replaceChildren(back(), e('h3', {}, label), host)
    return listing(list, request, host, space ? null : review)
  }
  function submit({ id, version }) {
    access(list + '&id=' + id + '&version=' + version)
    const name = input('copyName', { required: true, maxlength: 80, autocomplete: 'off' })
    const preview = e('section', { class: 'template-node-list' })
    name.addEventListener('input', () => preview.replaceChildren())
    function check() {
      if (!name.reportValidity()) return
      preview.replaceChildren()
      const command = { userId, id, version, kind, scope: 'workspace', name: name.value.trim() }
      return request(endpoint, item => {
        const agreed = input('confirmed', { type: 'checkbox' })
        const confirm = button(t('确认提交副本'), () => {
          if (agreed.checked && name.value.trim() === command.name) {
            return request(endpoint, showReceipt, { ...command, action: 'submit', confirmed: true, token: item.token })
          }
        }, { class: 'primary', disabled: true })
        agreed.addEventListener('change', () => { confirm.disabled = !agreed.checked })
        preview.replaceChildren(inspect(item, false),
          e('small', {}, t('请检查所有标题、正文和变量名。系统无法识别所有人名或机密。如有敏感内容，请先修改并重新发布源模板。')),
          e('label', { class: 'check-line' }, agreed, t('我已逐页核对并清除敏感信息，同意按上述范围使用副本。')), confirm)
        preview.scrollIntoView({ block: 'start' })
      }, { ...command, action: 'preview' })
    }
    content.replaceChildren(back(), e('h3', {}, t('提交副本'), ' · v', version), scope(),
      e('small', {}, t('仅提交已发布版本的文字、变量和层级。移除链接、附件、标签、变量默认值和任务指派。请为副本另取名称。')),
      field(t('副本名称'), name), button(t('预览副本'), check), preview)
    name.focus()
  }
  return {
    open, review, browse: button(label, open),
    action: row => space && row.version ? button(t('提交副本'), () => submit(row)) : null,
  }
}

export function approvedStarters(userId, request, add) {
  const path = '/api/template-submissions?userId=' + userId + '&accepted=1'
  const host = e('section', { class: 'template-node-list' })
  const cancel = () => button(t('取消'), () => host.replaceChildren())
  function open() {
    const choices = e('div', { class: 'template-node-list' })
    host.replaceChildren(choices, cancel())
    return listing(path, request, choices, id => {
      const detail = path + '&id=' + id
      return request(detail, item => {
        host.replaceChildren(button(t('返回列表'), open), inspect(item),
          button(t('作为起始模板添加'), () => request(detail, ({ kind, copy }) => {
            host.replaceChildren()
            const directory = kind === 'directory'
            add(directory, directory ? copy : { name: copy.name, fields: copy.fields, ...copy.nodes[0] })
          })), cancel())
      })
    })
  }
  return [button(t('添加已通过的副本'), open), host]
}
