import { api, button, dialog, element as e, field, form, notice, pageTitle } from './dom.js'
import { t, locale } from './i18n.js'
import { operationNames, presets } from './space-access.js'
import { impactContent } from './permission-ui.js'
import { select } from './select.js'
import './page-access.css'

const operation = key => key === 'read' ? t('申请阅读') : t('申请编辑')
const status = { pending: t('待处理'), approved: t('已同意'), declined: t('已拒绝'), expired: t('已到期'), withdrawn: t('已撤回') }
const endpoint = page => '/api/pages/' + page + '/access-requests'
const withdraw = (page, query) => api(endpoint(page) + '?' + new URLSearchParams(query), { method: 'DELETE' })
const when = seconds => new Date(seconds * 1000).toLocaleString(locale, { dateStyle: 'medium', timeStyle: 'short' })
const actions = (...controls) => e('div', { class: 'actions end-actions' }, controls)
const textarea = name => e('textarea', { name, maxlength: 500, rows: 3, required: true })

// Never query progress on a blind link. Withdrawal is always available, even
// on a subsequent visit or for an ID that never matched any private page.
export function requestAccess(page, op) {
  const content = e('section')
  const error = e('div', { role: 'alert' })
  const modal = dialog(operation(op), [content, error])
  modal.classList.add('page-access-dialog')
  const cancel = button(t('撤回申请'), () => submit(true))
  const purpose = textarea('purpose')
  const hint = t('仅处理空间成员的有效申请。申请 7 天后到期，等待期间权限不变。')
  async function submit(cancelled) {
    if (content.inert) return
    content.inert = true
    error.textContent = ''
    try {
      if (cancelled) await withdraw(page, { operation: 'read' })
      else await api(endpoint(page), { method: 'POST', body: { operation: op, purpose: purpose.value } })
      content.replaceChildren(e('p', { class: 'page-access-receipt', role: 'status' },
        cancelled ? t('如有待处理的申请，已撤回。') : t('已收到提交。如申请有效，空间管理员将收到通知。')))
      // An edit receipt has no request ID. Show the current card before
      // withdrawing, in case another session replaced the original request.
      if (!cancelled) content.append(actions(op === 'read' ? cancel : button(t('访问申请'), () => {
        modal.close()
        return accessRequests({ page })
      })))
    } catch (err) {
      error.textContent = err.message
    } finally {
      content.inert = false
    }
  }
  content.append(form(() => submit(false), [e('small', {}, hint), field(t('申请用途（最多 500 字）'), purpose)], t('提交申请')))
  if (op === 'read') content.append(actions(cancel))
  purpose.focus()
}

function currentSource(item) {
  const source = item.source
  const names = { user: t('个人授权'), group: t('用户组授权'), page: t('页面默认权限'), space: t('空间默认权限') }
  const groups = source.groupSources?.map(g => g.principalName).join(t('、'))
  return [names[source.sourceType], groups || source.principalName, source.sourceTitle].filter(Boolean).join(' · ')
}

function grantPreview(impact, preview) {
  const selector = select('role', impact.options.map(o => [o.role, o.name || new Map(presets).get(o.role)]))
  selector.value = impact.role
  selector.addEventListener('change', () => preview(selector.value))
  const details = impactContent(impact, {})
  const list = details.querySelector('details')
  if (list) list.open = true
  const first = impact.changes[0]
  const added = first.afterAbilities.filter(op => !first.beforeAbilities?.includes(op))
  return e('section', { class: 'page-access-preview' }, field(t('个人授权'), selector),
    e('strong', {}, t`新增权限 · ${operationNames(added)}`),
    e('small', {}, t`影响 1 位成员，共 ${impact.changes.length} 页。子页可能继承本次授权。`), details)
}

function review(item, modal, fail, reason) {
  const path = '/api/access-requests/' + item.id
  const changes = e('div')
  const accept = button(t('同意'), () => save('approved'), { class: 'primary', hidden: true })
  let grant, generation = 0, busy = false
  function clear() {
    grant = null
    changes.replaceChildren()
    accept.hidden = true
  }
  async function preview(role) {
    const current = ++generation
    clear()
    try {
      const data = await api(path + '/preview', { method: 'POST', body: { role } })
      if (!changes.isConnected || generation !== current || busy) return
      grant = data
      changes.append(grantPreview(data, preview))
      accept.hidden = false
    } catch (err) {
      if (generation === current && changes.isConnected) fail(err)
    }
  }
  async function save(decision) {
    if (!changes.isConnected || !reason.reportValidity() || busy) return
    busy = true
    generation++
    const body = { decision, reason: reason.value, preview: grant?.preview, role: grant?.role }
    try {
      await api(path + '/decision', { method: 'POST', body })
      modal.close()
      notice(t('处理结果已保存'))
    } catch (err) {
      if (err.status === 409) clear()
      fail(err)
    } finally {
      busy = false
    }
  }
  const ops = list => operationNames(list) || t('不可读')
  return e('section', {}, e('small', {}, t`申请时 · ${ops(item.original)}`),
    e('small', {}, t`当前 · ${ops(item.abilities)}`), e('small', {}, currentSource(item)),
    actions(button(t('预览授权'), () => preview())), changes,
    field(t('审批理由（最多 500 字）'), reason),
    actions(button(t('拒绝'), () => save('declined')), accept))
}

export function accessRequests({ page, id }) {
  const content = e('section')
  const error = e('div', { role: 'alert' })
  const modal = dialog(t('访问申请'), [content, error])
  modal.classList.add('page-access-dialog')
  const events = new AbortController()
  const { signal } = events
  let generation = 0, snapshot
  function fail(err) {
    if ([401, 403, 404].includes(err.status)) {
      content.replaceChildren()
      modal.close()
      return notice(t('访问权限已变更'))
    }
    error.textContent = err.message
  }
  function entry(item) {
    const card = e('section', { class: 'page-access-item' },
      e('strong', {}, pageTitle(item.title)), e('div', {}, item.name, ' · ', operation(item.operation)),
      e('p', {}, item.purpose), e('strong', {}, status[item.status]),
      e('small', {}, when(item.created), item.status === 'pending' ? ' – ' + when(item.expiresAt) : ''))
    if (item.reason) card.append(e('p', {}, item.reason))
    if (item.canHandle) {
      // Reuse only the reason input for a continuing assignment. Rebuild the
      // preview controls and let detached cards take obsolete drafts with them.
      const key = [item.id, item.page, item.requester].join('-')
      const reason = content.querySelector('[data-decision="' + key + '"]') || textarea('reason')
      reason.dataset.decision = key
      card.append(review(item, modal, fail, reason))
    } else if (item.status === 'pending') card.append(actions(button(t('撤回申请'), async () => {
      try {
        await withdraw(item.page, { operation: item.operation, id: item.id })
        await load()
      } catch (err) { fail(err) }
    })))
    return card
  }
  async function load() {
    const current = ++generation
    if (document.hidden) {
      content.hidden = true
      return
    }
    try {
      const { items } = await api('/api/access-requests?' + new URLSearchParams(id ? { id } : { page }), { signal })
      if (generation !== current || !modal.open) return
      const next = JSON.stringify(items)
      if (snapshot !== next) {
        const focused = document.activeElement
        content.replaceChildren(...items.map(entry))
        if (content.contains(focused)) focused.focus({ preventScroll: true })
        error.textContent = ''
        if (!items.length) content.append(e('p', {}, t('暂无访问申请')))
        snapshot = next
      }
      content.hidden = false
    } catch (err) {
      if (generation === current && modal.open) {
        content.replaceChildren()
        snapshot = undefined
        fail(err)
      }
    }
  }
  window.addEventListener('focus', load, { signal })
  document.addEventListener('visibilitychange', load, { signal })
  window.addEventListener('popstate', () => modal.close(), { signal })
  const timer = setInterval(load, 30000)
  modal.addEventListener('close', () => { clearInterval(timer); events.abort() }, { once: true })
  return load()
}
