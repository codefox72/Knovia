import { api, button, dialog, element as e, field, htmlView, input, notice } from './dom.js'
import { t } from './i18n.js'
import { presets, visibilityOptions } from './space-access.js'
import { recheckTemplateAccess, templateNavigationAllowed } from './template-access.js'
import { templateEdits, watchTemplateInputs } from './template-edits.js'
import { bytes } from './storage.js'
import './templates.css'

const pages = [
  ['incident', t('故障复盘')], ['meeting', t('会议纪要')], ['manual', t('操作手册')],
  ['design', t('技术方案')], ['handover', t('项目交接')], ['inspection', t('巡检记录')],
]
const directories = [['project', t('软件项目')], ['launch', t('系统上线')]]
const spaces = [['ops', t('运维团队')], ['engineering', t('软件研发')]]
const branches = [
  ['requirements', t('01 需求分析')], ['design', t('02 系统设计')], ['development', t('03 开发管理')],
  ['testing', t('04 测试管理')], ['operations', t('05 部署运维')], ['handover', t('06 项目交付')],
]

export function templateFiles(result) {
  return e('p', {}, t`复制 ${result.fileCount} 个附件`, ' · ', bytes(result.fileBytes))
}

export function treePreview(result, open) {
  return e('div', {},
    result.fileCount ? templateFiles(result) : null,
    result.starterPages?.length ? e('p', {}, e('strong', {}, t('起始页面模板')), ' · ', result.starterPages.join(' · ')) : null,
    result.starterDirectories?.length ? e('p', {}, e('strong', {}, t('起始目录模板')), ' · ', result.starterDirectories.join(' · ')) : null,
    e('div', { class: 'template-tree' }, result.pages.map(item => e('details', { open },
      e('summary', { style: 'padding-inline-start:' + item.depth + 'em' }, item.title,
        item.tags ? e('small', {}, ' · ' + item.tags) : null), htmlView(item.html)))))
}

export function templates(target, done, manageable = false, managedSpaces = []) {
  const newSpace = !target.space
  const body = e('div', { class: 'template-picker' })
  const modal = dialog(t('从模板创建'), body)
  modal.classList.add('template-catalog')
  const query = `?userId=${target.userId}` + (newSpace ? '' : '&parent=' + target.parent)
  let pagePath, treePath
  const source = e('select', { name: 'librarySpace' },
    managedSpaces.map(item => e('option', { value: item.id, selected: item.id === target.space }, item.name)))
  const libraries = manageable && managedSpaces.length > 1 ? field(t('模板来源空间'), source) : null
  source.addEventListener('change', library)
  let foreign
  modal.invalidateTemplate = () => recheckTemplateAccess(modal)
  const search = input('query', { type: 'search', 'aria-label': t('搜索模板'), placeholder: t('搜索模板') })
  const list = e('div')
  let generation = 0
  let pending = false
  let manager
  modal.addEventListener('cancel', event => { if (pending) event.preventDefault() })
  modal.addEventListener('close', () => {
    generation++
    manager?.close()
  })
  let custom = []
  let trees = []
  const entered = new Map()
  const denied = reason => [401, 403, 404].includes(reason.status)
  function currentFailure(current, reason) {
    if (!modal.open) return false
    if (current === generation) return true
    // An edit makes the response obsolete, but a denial can still affect
    // the active form. Recheck its destination without applying stale data.
    if (denied(reason)) void recheckTemplateAccess(modal)
    return false
  }
  function library() {
    const current = ++generation
    custom = []
    trees = []
    const space = libraries ? Number(source.value) : target.space
    foreign = space !== target.space
    const suffix = query + (foreign ? '&forSpace=' + target.space : '')
    pagePath = `/api/spaces/${space}/templates` + suffix
    treePath = (newSpace ? '/api/space-templates' : `/api/spaces/${space}/directory-templates`) + suffix
    modal.templateAccessPath = newSpace ? treePath : pagePath
    body.replaceChildren(search, list)
    if (libraries) body.prepend(libraries)
    async function manage(tree) {
      const module = tree ? await import('./tree-templates.js') : await import('./page-templates.js')
      if (!modal.open || current !== generation) return
      let published = []
      if (tree && !newSpace) {
        try { published = await api(pagePath) } catch (reason) { return libraryFailure(reason) }
      }
      if (!modal.open || current !== generation || manager?.open) return
      manager = tree ? module.manageTreeTemplates(target, published) : module.managePageTemplates(target)
      manager.addEventListener('close', () => { if (modal.open && current === generation) library() })
    }
    const actions = e('div', { class: 'template-choices' },
      newSpace ? null : button(t('管理页面模板'), () => manage(false)),
      button(newSpace ? t('管理空间模板') : t('管理目录模板'), () => manage(true)))
    if (manageable && !foreign) body.append(actions)
    search.focus()
    filter()
    modal.invalidateTemplate = () => recheckTemplateAccess(modal)
    modal.revokeTemplate = () => {
      generation++
      manager?.revokeTemplate?.()
      modal.refreshTemplate = null
      modal.templateAccessPath = null
      custom = []
      trees = []
      entered.clear()
      actions.remove()
      libraries?.remove()
      filter()
    }
    function libraryFailure(reason) {
      if (!currentFailure(current, reason)) return
      if (denied(reason)) modal.revokeTemplate()
      body.append(e('p', { role: 'alert' }, reason.message))
    }
    // One slow or unavailable library should not delay the others. A
    // destination denial still revokes the entire generation, including
    // responses that have not arrived yet.
    let refreshId = 0
    async function load(path, kind, id) {
      try {
        const result = await api(path)
        if (current !== generation || id !== refreshId || !modal.open) return
        const entries = result.map(row => [kind + ':' + row.id, row.name, row])
        if (kind === 'custom') custom = entries
        else trees = entries
        filter()
      } catch (error) {
        libraryFailure(error)
      }
    }
    modal.refreshTemplate = () => {
      const id = ++refreshId
      return Promise.all([newSpace ? null : load(pagePath, 'custom', id),
        load(treePath, newSpace ? 'space' : 'directory', id)])
    }
    void modal.refreshTemplate()
  }
  function filter() {
    list.replaceChildren()
    const query = search.value.trim().toLowerCase()
    const groups = newSpace ? [[t('工作区的空间模板'), trees], [t('空间模板'), spaces]] : [
      [foreign ? t('页面模板') : t('本空间的页面模板'), custom],
      [foreign ? t('目录模板') : t('本空间的目录模板'), trees],
      ...(foreign ? [] : [[t('页面模板'), pages], [t('目录模板'), directories]]),
    ]
    for (const [heading, entries] of groups) {
      const matches = heading.toLowerCase().includes(query) ? entries : entries.filter(([, label]) => label.toLowerCase().includes(query))
      if (matches.length) list.append(e('h3', {}, heading), e('div', { class: 'template-choices' },
        matches.map(([key, label, row]) => button(label, () => choose(key, label, row)))))
    }
    if (!list.childElementCount) list.append(e('p', {}, t('未找到匹配模板')))
  }
  search.addEventListener('input', filter)
  library()

  function choose(template, title, customPage) {
    generation++
    const tree = customPage?.branches
    modal.refreshTemplate = null
    modal.templateCheck = null
    const selectionPath = (newSpace || tree ? treePath : pagePath) +
      (customPage ? '&selection=' + customPage.id + '&version=' + customPage.version : '')
    modal.templateAccessPath = selectionPath
    let revoked = false
    const values = entered.get(template) || new Map()
    if (customPage) entered.set(template, values)
    const variables = (customPage?.fields || []).map(({ label, required, limit, default: initial }, i) => {
      const previous = values.get(label)
      const same = previous?.version === customPage.version
      const value = same ? previous.edits.text : previous?.edits.retained() ?? initial
      const control = input('variable-' + i, { required, maxlength: limit, value })
      if (previous) {
        control.templateEdits = same ? previous.edits : templateEdits('')
        control.templateEdits.update(value)
      }
      watchTemplateInputs(control)
      control.addEventListener('input', () => {
        control.setCustomValidity('')
        values.set(label, { version: customPage.version, edits: control.templateEdits })
      })
      return { label, control, limit }
    })
    const label = ['project', 'handover'].includes(template) ? t('项目名称')
      : ['incident', 'inspection', 'launch'].includes(template) ? t('系统名称') : t('文档主题')
    const name = input('name', { required: !tree, maxlength: 100, value: values.get('') })
    if (tree && !newSpace) name.addEventListener('input', () => { values.set('', name.value) })
    const sections = tree ? tree.map(({ depth, title, optional }, i) =>
      e('label', { class: 'check-line', style: 'padding-inline-start:' + depth + 'em' },
        input(String(i), { type: 'checkbox', checked: true, disabled: !optional }), title))
      : branches.map(([key, text]) => e('label', { class: 'check-line' },
        input(key, { type: 'checkbox', checked: true }), text))
    const count = e('output', { 'aria-live': 'polite' })
    const missing = e('small', { role: 'alert', hidden: true }, t('有链接指向未选中的分支，请重新勾选。'))
    const omitted = new Set()
    if (tree) sections.forEach((row, i) => {
      row.firstChild.addEventListener('input', event => {
        if (event.target.checked) omitted.delete(i)
        else omitted.add(i)
      })
    })
    const skippedBranches = () => sections.map(row => row.firstChild).filter(c => !c.disabled && !c.checked).map(c => c.name)
    function recount() {
      const sizes = [3, 4, 3, 3, 3, 3]
      const selected = []
      const labels = new Map(variables.map(({ label, control }) => [label, control.value.trim()]))
      if (newSpace) for (const label of ['space', '空间名称', '空間名稱']) labels.set(label, target.name)
      const total = sections.reduce((sum, row, i) => {
        const box = row.firstChild
        if (!tree) return sum + (box.checked ? sizes[i] : 0)
        const { depth, optional } = tree[i]
        const included = !depth || selected[depth - 1]
        box.disabled = !included || !optional
        selected[depth] = box.checked = included && !omitted.has(i)
        const title = tree[i].title.replace(/\{\{([^{}]+)\}\}/g, (marker, label) => labels.get(label) || marker)
        row.lastChild.nodeValue = i === 0 && !newSpace && name.value.trim() || title
        return sum + Number(selected[depth])
      }, tree ? 0 : 2)
      count.textContent = t`预计 ${total} 个页面`
      if (!tree) return
      const path = selectionPath + skippedBranches().map(index => '&skip=' + index).join('')
      if (modal.templateAccessPath !== path) {
        modal.templateAccessPath = path
        modal.templateCheck = null
      }
      const selectedBranch = i => sections[i].firstChild.checked
      const included = tree.filter((_, i) => selectedBranch(i))
      const fileCount = included.reduce((sum, node) => sum + (node.fileCount || 0), 0)
      if (tree.some(node => node.fileCount)) {
        const size = included.reduce((sum, node) => sum + (node.fileBytes || 0), 0)
        count.textContent += ' · ' + t`复制 ${fileCount} 个附件` + ' · ' + bytes(size)
      }
      missing.hidden = !included.some(node => node.requires?.some(index => !selectedBranch(index)))
    }
    if (tree || template === 'project') recount()
    const fields = e('fieldset', {},
      button(t('重新选择模板'), library), e('h3', {}, title),
      newSpace ? e('div', {}, e('strong', {}, target.name), e('p', {}, [
        visibilityOptions.find(([key]) => key === target.visibility)?.[1],
        presets.find(([key]) => key === target.defaultRole)?.[1],
        target.sharing ? t('允许有分享权限的成员发起站外分享') : t('站外分享已关闭'),
      ].filter(Boolean).join(' · ')), target.introduction ? e('p', {}, target.introduction) : null) : null,
      customPage ? variables.map(({ label, control }) => field(label, control)) : newSpace ? null : field(label, name),
      tree && !newSpace ? field(t('目录名称（留空沿用根页标题）'), name) : null,
      tree ? e('fieldset', { class: 'template-branches' }, e('legend', {}, t('选择分支')), sections, count, missing) : null,
      template === 'project' ? e('fieldset', { class: 'template-choices' }, e('legend', {}, t('选择分支')), sections, count) : null,
      e('button', { type: 'submit' }, t('预览创建内容')))
    const preview = e('div', { class: 'template-preview', 'aria-live': 'polite' })
    const error = e('p', { role: 'alert', hidden: true })
    const controls = e('form', { class: 'form', onsubmit: event => { event.preventDefault(); inspect() } }, fields)
    body.replaceChildren(controls, preview, error)
    if (customPage) (variables[0]?.control || fields.querySelector('[type=submit]')).focus()
    else if (!newSpace) name.focus()
    modal.invalidateTemplate = () => {
      // A response may still report a successful creation. Keep its handler
      // alive, but remove the old destination and contents immediately.
      if (pending) preview.replaceChildren()
      else invalidate()
      return recheckTemplateAccess(modal)
    }
    modal.revokeTemplate = (receipt = false) => {
      revoked = true
      custom = []
      trees = []
      list.replaceChildren()
      entered.clear()
      if (!customPage && !receipt) {
        if (pending) preview.replaceChildren()
        else invalidate()
        return
      }
      // Keep only explicit edits. Replacing the form also removes labels,
      // defaultValue attributes and unedited defaults from the dialog.
      generation++
      const kept = []
      for (const { control } of variables) {
        const value = control.templateEdits?.retained()
        if (!value) continue
        const copy = input(control.name, { readonly: true, 'aria-label': t`填写内容 ${kept.length + 1}` })
        copy.value = value
        kept.push(copy)
      }
      if (!newSpace && (tree || !customPage) && name.value) {
        const copy = input('name', { readonly: true, 'aria-label': t`填写内容 ${kept.length + 1}` })
        copy.value = name.value
        kept.push(copy)
      }
      body.replaceChildren(...kept)
      if (!receipt) body.prepend(e('p', { role: 'alert' }, t('目标位置的访问权限已变化。你可以复制保留的输入。')))
      modal.invalidateTemplate = modal.revokeTemplate = () => {}
      modal.classList.remove('template-catalog')
      modal.templateAccessPath = null
    }
    fields.addEventListener('input', invalidate)
    fields.addEventListener('change', invalidate)
    function invalidate() {
      generation++
      if (tree || template === 'project') recount()
      preview.replaceChildren()
      error.hidden = true
    }
    function failure(reason) {
      if (!modal.open) return
      if (customPage && denied(reason)) return modal.revokeTemplate()
      error.hidden = false
      error.textContent = reason.message
      error.scrollIntoView({ block: 'nearest' })
    }
    async function inspect() {
      if (pending) return
      invalidate()
      const current = generation
      const command = { ...target, template }
      if (customPage) {
        for (const { control, limit } of variables) {
          const value = control.value.trim()
          if ((control.required && !value) || [...value].length > limit || /[{}]/.test(value)) {
            control.setCustomValidity(t('请检查必填项、长度和花括号'))
            control.reportValidity()
            return
          }
        }
        if (tree && !newSpace) command.name = name.value.trim()
        if (foreign) command.librarySpace = Number(source.value)
        command.version = customPage.version
        command.values = Object.fromEntries(variables.map(({ label, control }) => [label, control.value.trim()]))
      } else if (!newSpace) command.name = name.value.trim()
      if (tree || template === 'project') command.skip = skippedBranches()
      try {
        const result = await api('/api/templates/preview', { method: 'POST', body: command })
        if (current !== generation || !modal.open) return
        const message = e('strong', {}, t`将创建 ${result.pages.length} 个页面`)
        const confirm = button(t('确认创建'), async () => {
          if (pending || current !== generation || !modal.open) return
          const close = modal.querySelector('header button')
          fields.disabled = confirm.disabled = close.disabled = pending = true
          error.hidden = true
          let created, navigate
          try {
            created = await api('/api/templates', { method: 'POST', body: { ...command, token: result.token } })
            // A concurrent access check may finish on either side of the
            // commit response. Acknowledge success even if the form is gone.
            navigate = await templateNavigationAllowed(modal)
          } catch (reason) {
            if ([400, 401, 403, 404, 409].includes(reason.status)) invalidate()
            failure(reason)
            return
          } finally {
            fields.disabled = confirm.disabled = close.disabled = pending = false
          }
          if (!navigate || revoked || current !== generation || !modal.open) {
            const message = revoked ? t('内容已创建，当前权限已变化。') : t('内容已创建。')
            if (modal.open) modal.revokeTemplate(true)
            if (modal.open) body.prepend(e('p', { role: 'status' }, message))
            else notice(message)
            return
          }
          modal.close()
          await done(created)
        }, { class: 'primary' })
        const access = result.restricted ? t('沿用上级页面的独立权限')
          : presets.find(([key]) => key === result.defaultRole)?.[1] || t('自定义权限集合')
        preview.replaceChildren(...[message, e('p', {}, result.destination),
          newSpace ? null : e('p', {}, [
            visibilityOptions.find(([key]) => key === result.visibility)?.[1], access,
            result.sharing ? t('允许有分享权限的成员发起站外分享') : t('站外分享已关闭'),
          ].join(' · ')),
          e('small', {}, newSpace ? t('新空间由你管理，使用创建表单中的权限和站外分享设置。')
            : result.fileCount ? t('附件将独立复制，沿用目标位置的权限。') : t('按目标位置继承权限，未附带文件。')),
          foreign ? e('p', { class: 'template-sharing' }, t('即将跨空间复制。请核对目标空间的可见范围并清除敏感内容。')) : null,
          result.shared ? e('p', { class: 'template-sharing' }, t('现有站外链接将允许访客阅读本次创建的所有页面。')) : null,
          treePreview(result, !!customPage), confirm].filter(Boolean))
        message.scrollIntoView({ block: 'nearest' })
      } catch (reason) {
        if (currentFailure(current, reason)) failure(reason)
      }
    }
  }
}
