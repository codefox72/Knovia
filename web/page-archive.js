import { api, appPath, workspaceScope, button, dialog, element as e, field, input, notice, pageTitle } from './dom.js'
import { t } from './i18n.js'
import { operationNames } from './space-access.js'
import { select } from './select.js'

function watchArchiveAccess(modal, page, userId, stop) {
  const lifetime = new AbortController()
  function checkAccess() {
    if (!document.hidden && modal.open) {
      fetch(appPath('/api/spaces/' + page.space + '/maintenance?userId=' + userId), { method: 'HEAD', headers: { 'X-Knovia-Workspace': workspaceScope }, signal: lifetime.signal })
        .then(response => { if (!response.ok) modal.close() })
        .catch(() => modal.close())
    }
  }
  const timer = setInterval(checkAccess, 30000)
  window.addEventListener('focus', checkAccess, { signal: lifetime.signal })
  document.addEventListener('visibilitychange', checkAccess, { signal: lifetime.signal })
  modal.addEventListener('close', () => {
    clearInterval(timer)
    lifetime.abort()
    stop()
  }, { once: true })
}

function implicitShareNotice(count) {
  return e('p', {}, t`恢复的页面及其附件不会自动加入已有的 ${count} 个个人分享链接，即使以后移入其目录。`)
}

export function archiveDetails(details, plan, restore, submit) {
  const pageName = item => pageTitle(item.title) + ' #' + item.id
  details.append(e('ul', {}, plan.items.map(item => e('li', {}, pageName(item),
    item.draft ? e('strong', {}, ' · ', t('审阅草稿')) : '',
    item.tasks ? ' · ' + t`未完成任务 ${item.tasks} 项` : ''))))
  if (plan.drafts) {
    details.append(e('p', { role: 'alert' }, t('请先发布或放弃标记的审阅草稿。')))
    return
  }
  if (!restore) details.append(e('p', {}, t('归档期间暂停任务、关注摘要、复核提醒和新反馈。')))
  if (plan.implicitShares) details.append(implicitShareNotice(plan.implicitShares))
  if (plan.shares.length) {
    details.append(e('strong', {}, t`受影响的分享 ${plan.shares.length} 个`),
      e('ul', {}, plan.shares.map(link => e('li', {},
        link.revoke ? t('撤销根链接') : t('移除分享章节'), ' · ', link.fixed ? t('固定版本分享') : t('跟随最新版本'),
        ' · ', pageTitle(link.title) + ' #' + link.pageId + ' · ' + t`链接编号 ${link.id}`,
        link.chapters.length ? e('ul', {}, link.chapters.map(item => e('li', {}, pageName(item)))) : null))))
  }
  let approval = null
  if (!restore && (plan.shares.length || plan.tasks)) {
    approval = input('approve', { type: 'checkbox', onchange: () => { submit.disabled = !approval.checked } })
    const consent = !plan.tasks ? t('确认撤销以上分享范围。恢复页面不会重新开放分享。')
      : !plan.shares.length ? t('确认暂停列出的任务。')
        : t('确认暂停列出的任务并撤销以上分享范围。恢复页面不会重新开放分享。')
    details.append(e('label', {}, approval, consent))
  }
  return approval
}

export function showArchive(page, userId, refresh) {
  const restore = Boolean(page.archivedAt)
  const path = '/api/spaces/' + page.space + '/archive'
  const single = input('scope', { type: 'radio', value: 'page', checked: true, autofocus: true })
  const branch = input('scope', { type: 'radio', value: 'branch' })
  const scope = e('fieldset', { onchange: () => preview() }, e('legend', {}, t('操作范围')),
    e('label', {}, single, t('仅此页')), e('label', {}, branch, t('整个分支')))
  const help = e('p')
  const status = e('p', { role: 'status' })
  const details = e('div')
  const retry = button(t('重新预览'), () => preview(), { hidden: true })
  const cancel = button(t('取消'), () => modal.close())
  const submit = button(restore ? t('确认恢复') : t('确认归档'), commit, { class: 'primary', disabled: true })
  const modal = dialog(restore ? t('恢复归档') : t('归档页面'), [
    e('p', {}, restore ? t('恢复到原位置并使用当前权限。已撤销的分享不会恢复。')
      : t('归档后可通过原链接只读访问，默认搜索不再显示。与移入回收站不同，归档不会自动删除，仍占用空间。')),
    scope, help, status, details, e('div', { class: 'actions end-actions' }, retry, cancel, submit),
  ])
  modal.classList.add('archive-dialog')
  let current, approval, loading
  watchArchiveAccess(modal, page, userId, () => loading?.abort())

  function fail(error) {
    current = null
    submit.disabled = true
    details.replaceChildren()
    if ([401, 403, 404].includes(error.status)) {
      modal.close()
      notice(error.message)
      return
    }
    status.textContent = error.message
    retry.hidden = false
    retry.focus()
  }
  async function preview() {
    loading?.abort()
    loading = new AbortController()
    const { signal } = loading
    const request = { userId, pageId: page.id, restore, branch: branch.checked }
    current = null
    retry.hidden = true
    submit.disabled = true
    details.replaceChildren()
    help.textContent = restore
      ? branch.checked ? t('仅恢复此分支中同一次归档的页面。') : t('其他页面保留原状态。')
      : branch.checked ? t('包含所有活动子页面，已归档的页面保留原批次。') : t('活动子页面仍可使用，上级在树中显示为占位项。')
    status.textContent = t('正在检查页面…')
    try {
      const plan = await api(path + '/preview', { method: 'POST', body: request, signal })
      if (!modal.open || signal.aborted) return
      status.textContent = t`页面数 ${plan.count}` + ' · ' + t`未完成任务 ${plan.tasks} 项`
      approval = archiveDetails(details, plan, restore, submit)
      if (plan.drafts) return
      current = { ...request, preview: plan.preview, expires: plan.expires, confirm: true }
      submit.disabled = Boolean(approval)
    } catch (error) {
      if (!signal.aborted && modal.open) fail(error)
    }
  }

  async function commit() {
    if (!current || submit.disabled || (approval && !approval.checked)) return
    scope.disabled = submit.disabled = cancel.disabled = true
    if (approval) approval.disabled = true
    let result
    try {
      result = await api(path, { method: 'POST', body: current })
    } catch (error) {
      scope.disabled = cancel.disabled = false
      if (modal.open) fail(error)
      return
    }
    modal.close()
    notice(restore ? t`已恢复 ${result.count} 页` : t`已归档 ${result.count} 页`)
    await refresh()
  }
  return preview()
}

export function showArchiveDestination(page, pages, userId, refresh) {
  const path = '/api/pages/' + page.id
  const choices = pages.filter(p => !p.archivedAt && p.abilities?.includes('create')).map(p => [p.id, pageTitle(p.title) + ' #' + p.id])
  const locations = [['', t('请选择恢复位置')], [0, t('空间根目录')], ...choices]
  const destination = select('parent', locations)
  const status = e('p', { role: 'status' })
  const details = e('div')
  const submit = button(t('确认恢复'), commit, { class: 'primary', disabled: true })
  const cancel = button(t('取消'), () => modal.close())
  const retry = button(t('重新预览'), preview, { hidden: true })
  const modal = dialog(t('选择恢复位置'), [
    e('p', {}, t('原上级已永久删除。请核对新位置下的成员权限。已归档的页面恢复后仍只读。')),
    field(t('上级页面'), destination), status, details, e('div', { class: 'actions end-actions' }, retry, cancel, submit),
  ])
  modal.classList.add('archive-dialog', 'archive-destination')
  let current, loading
  watchArchiveAccess(modal, page, userId, () => loading?.abort())
  destination.addEventListener('change', preview)
  destination.focus()

  function fail(error) {
    current = null
    submit.disabled = true
    details.replaceChildren()
    if ([401, 403, 404].includes(error.status)) {
      modal.close()
      notice(error.message)
      return
    }
    status.textContent = error.message
    retry.hidden = false
    retry.focus()
  }

  async function preview() {
    current = null
    loading?.abort()
    details.replaceChildren()
    submit.disabled = retry.hidden = true
    status.textContent = ''
    if (!destination.value) return
    loading = new AbortController()
    const { signal } = loading
    const parent = Number(destination.value)
    status.textContent = t('正在检查页面…')
    try {
      const plan = await api(path + '/restore/preview', { method: 'POST', body: { userId, parent }, signal })
      if (!modal.open || signal.aborted) return
      if (parent) {
        const option = locations.find(([id]) => id === parent)
        option[1] = pageTitle(plan.title) + ' #' + parent
        destination.setChoices(locations, parent)
      }
      status.textContent = t`恢复后的权限 · ${pageTitle(plan.title)}`
      if (plan.implicitShares) details.append(implicitShareNotice(plan.implicitShares))
      const grants = new Map(plan.items.map(p => [p.id, []]))
      for (const grant of plan.permissions) {
        const role = grant.role === 'manager' ? t('管理员') : operationNames(grant.abilities) || t('不可读')
        const origin = grant.source ? ' · ' + t`权限来自「${grant.source}」` : ''
        const future = grant.afterUnarchive ? ' · ' + t`解除归档后的权限为「${operationNames(grant.afterUnarchive)}」` : ''
        grants.get(grant.pageId).push(e('li', {}, grant.userName + ' · ' + role + origin + future))
      }
      for (const item of plan.items) {
        details.append(e('strong', {}, pageTitle(item.title) + ' #' + item.id, item.archived ? ' · ' + t('已归档') : ''), e('ul', {}, grants.get(item.id)))
      }
      current = { userId, parent, preview: plan.preview, expires: plan.expires, deleted: false }
      submit.disabled = false
    } catch (error) {
      if (!signal.aborted && modal.open) fail(error)
    }
  }

  async function commit() {
    if (!current || submit.disabled) return
    const picker = destination.querySelector('[role=combobox]')
    picker.disabled = submit.disabled = cancel.disabled = true
    try {
      await api(path, { method: 'PATCH', body: current })
    } catch (error) {
      picker.disabled = cancel.disabled = false
      if (modal.open) fail(error)
      return
    }
    modal.close()
    await refresh()
  }
}
