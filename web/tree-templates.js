import { api, button, element as e, field, input } from './dom.js'
import { t } from './i18n.js'
import { templateFields, templateLibrary, templateStatus } from './page-templates.js'
import { templateBody } from './rich-template-body.js'
import { treePreview, templateFiles } from './templates.js'
import { approvedStarters } from './template-submissions.js'

const templateName = value => input('name', { required: true, maxlength: 80, value })
const pageTitle = value => input('title', { required: true, maxlength: 240, value })

// Each item owns its descendants. Moving it moves the branch as a unit.
// Flatten only when submitting so sibling order and depth stay in sync.
function branchEditor(nodes, multiple, choices, changed) {
  const roots = e('div', { class: 'template-node-list' })
  let dragged
  function add(parent, depth, data = {}) {
    const root = !multiple && !depth
    const title = pageTitle(data.title)
    const body = templateBody(data, changed)
    const tags = input('tags', { maxlength: 1000, value: data.tags, placeholder: t('多个标签用逗号分隔') })
    const optional = input('optional', { type: 'checkbox', checked: data.optional })
    const children = e('div', { class: 'template-node-list' })
    const binding = e('select', { name: 'binding' })
    const bodyField = body
    const heading = e('summary')
    const group = e('details', { class: 'template-node', open: true })
    group.refreshBinding = initial => {
      const list = choices()
      const selected = initial
        ? list.find(p => data.pageId ? p.pageId === data.pageId && p.version === data.version : data.starter && p.starter === data.starter)?.key
        : binding.value
      const stale = initial ? !selected && (data.pageId || data.starter) : selected && !list.some(p => p.key === selected)
      binding.replaceChildren(e('option', { value: '' }, t('自行填写正文')),
        ...list.map(item => e('option', { value: item.key }, item.label)))
      if (stale) binding.append(e('option', { value: 'stale' }, t('版本已变化，请重新选择')))
      binding.value = stale ? 'stale' : selected || ''
      update()
    }
    function update() {
      binding.setCustomValidity(binding.value === 'stale' ? t('版本已变化，请重新选择') : '')
      title.required = !binding.value
      title.placeholder = binding.value ? t('留空沿用页面模板标题') : ''
      bodyField.hidden = !!binding.value
      heading.textContent = title.value.trim() || (binding.value && binding.selectedOptions[0]?.textContent) || t('未命名页面')
    }
    group.refreshBinding(true)
    binding.addEventListener('change', update)
    title.addEventListener('input', update)
    function move(before) {
      parent.insertBefore(group, before)
      changed()
      heading.focus()
    }
    if (!root) {
      heading.draggable = true
      heading.title = t('拖动调整同级顺序')
      heading.addEventListener('dragstart', event => {
        dragged = group
        event.dataTransfer.effectAllowed = 'move'
        event.dataTransfer.setData('text/plain', '')
      })
      heading.addEventListener('dragend', () => { dragged = null })
      heading.addEventListener('dragover', event => {
        if (dragged?.parentElement === parent) event.preventDefault()
      })
      heading.addEventListener('drop', event => {
        if (dragged?.parentElement !== parent || dragged === group) return
        event.preventDefault()
        const after = dragged.compareDocumentPosition(group) & Node.DOCUMENT_POSITION_FOLLOWING
        parent.insertBefore(dragged, after ? group.nextSibling : group)
        dragged = null
        changed()
      })
    }
    group.append(heading, e('div', { class: 'template-node-form' },
      field(t('页面标题'), title), field(t('绑定页面模板'), binding), bodyField, field(t('标签'), tags),
      root ? null : e('label', { class: 'check-line' }, optional, t('可选分支')),
      e('div', { class: 'template-node-actions' },
        depth < 10 ? button(t('添加子页面'), () => {
          add(children, depth + 1).titleInput.focus()
          changed()
        }) : null,
        root ? null : [
          button(t('上移'), () => { if (group.previousElementSibling) move(group.previousElementSibling) }),
          button(t('下移'), () => { if (group.nextElementSibling) move(group.nextElementSibling.nextElementSibling) }),
          button(t('移除分支'), () => {
            group.querySelectorAll('.template-body').forEach(node => node.destroy?.())
            group.remove()
            changed()
          }),
        ])), children)
    group.titleInput = title
    group.childNodesList = children
    group.readTree = () => {
      const item = choices().find(item => item.key === binding.value)
      return [{ depth, title: title.value.trim(), tags: tags.value, optional: optional.checked,
        source: data.source, ...(item ? { body: '' } : body.read()), pageId: item?.pageId, version: item?.version, starter: item?.starter },
      ...read(children)]
    }
    parent.append(group)
    return group
  }
  const read = parent => Array.from(parent.children).flatMap(row => row.readTree())
  const parents = [roots]
  for (const data of nodes || [{ depth: 0 }]) {
    parents[data.depth + 1] = add(parents[data.depth], data.depth, data).childNodesList
  }
  return {
    controls: [roots, multiple ? button(t('添加顶层页面'), () => { add(roots, 0).titleInput.focus(); changed() }) : null],
    read: () => read(roots),
  }
}

export function manageTreeTemplates({ space, parent, userId, review }, pages, source) {
  const workspace = !space
  const pagePath = `/api/spaces/${space}/templates?userId=${userId}&parent=${parent}`
  return templateLibrary({
    space, review, kind: 'directory', refreshChoices: workspace ? null : async () => { pages = await api(pagePath) },
    path: workspace ? '/api/space-templates' : `/api/spaces/${space}/directory-templates`, userId, source,
    title: workspace ? t('管理空间模板') : t('管理目录模板'),
    createLabel: workspace ? t('新建空间模板') : t('新建目录模板'),
  }, (record, { content, error, library, request, submit, onRefresh }) => {
    const { id, revision, draft } = record
    const name = templateName(draft.name)
    const variables = templateFields(draft.fields, changed)
    const preview = e('section', { class: 'template-preview', 'aria-live': 'polite' })
    const save = e('button', { type: 'submit', class: 'primary', disabled: !!id }, t('保存模板草稿'))
    const starterPages = e('div', { class: 'template-node-list' })
    const starterDirs = e('div', { class: 'template-node-list' })
    const form = e('form', { class: 'form', oninput: changed, onchange: changed, onsubmit: event => {
      event.preventDefault()
      change('draft')
    } })
    let nextKey = 0
    const choices = () => workspace
      ? Array.from(starterPages.children, row => ({ key: row.key, label: row.nameInput.value.trim(), starter: row.nameInput.value.trim() })).filter(item => item.starter)
      : pages.map(p => ({ key: p.id + ':' + p.version, pageId: p.id, version: p.version, label: p.name + ' · v' + p.version }))
    function changed() {
      error.hidden = true
      preview.replaceChildren()
      save.disabled = false
    }
    function refreshBindings() {
      for (const node of form.querySelectorAll('.template-node')) node.refreshBinding(false)
    }
    if (!workspace) onRefresh(() => refreshVersions(true))
    function refreshVersions(background = false) {
      return request(pagePath, latest => {
        // A choice includes the pinned version. Refreshing the options
        // never silently binds a replacement, even with the same page ID.
        pages = latest
        refreshBindings()
        const stale = form.querySelector('select:invalid')
        if (!stale) return
        changed()
        if (background) return
        for (let node = stale.closest('details'); node; node = node.parentElement.closest('details')) node.open = true
        stale.reportValidity()
      })
    }
    function addStarter(directory, data = {}) {
      const label = templateName(data.name)
      const fields = templateFields(data.fields, changed)
      const title = pageTitle(data.title)
      const body = templateBody(data, changed)
      const tree = directory && branchEditor(data.nodes, false, choices, changed)
      const row = e('fieldset', { class: 'template-starter' },
        e('legend', {}, directory ? t('起始目录模板') : t('起始页面模板')),
        field(t('模板名称'), label), fields.controls,
        directory ? tree.controls : [field(t('页面标题'), title), body],
        button(t('移除起始模板'), () => {
          row.querySelectorAll('.template-body').forEach(node => node.destroy?.())
          row.remove()
          if (!directory) refreshBindings()
          changed()
        }))
      row.nameInput = label
      row.key = String(++nextKey)
      row.readStarter = () => ({
        name: label.value.trim(), fields: fields.read(),
        ...(directory ? { nodes: tree.read() } : { title: title.value.trim(), ...body.read() }),
      })
      const list = directory ? starterDirs : starterPages
      list.append(row)
      if (!directory) label.addEventListener('change', refreshBindings)
      return label
    }
    draft.starterPages?.forEach(page => addStarter(false, page))
    draft.starterDirectories?.forEach(dir => addStarter(true, dir))
    const tree = branchEditor(draft.nodes, workspace, choices, changed)
    function change(action) {
      const data = { userId, id, revision, action }
      if (action === 'draft') data.draft = {
        name: name.value.trim(), fields: variables.read(), nodes: tree.read(),
        starterPages: Array.from(starterPages.children, row => row.readStarter()),
        starterDirectories: Array.from(starterDirs.children, row => row.readStarter()),
      }
      return submit(data)
    }
    if (id) {
      const sample = record.preview
      preview.append(e('h3', {}, t('草稿预览')))
      if (sample.pages?.length) {
        preview.append(e('small', {}, t('未填写的必填变量以变量名示例显示。')), treePreview(sample, false))
      } else if (!record.disabled) {
        preview.append(e('p', { role: 'alert' }, t('请检查页面模板版本和变量后重新保存。')))
        save.disabled = false
      }
      preview.append(e('p', { role: 'status' }, templateStatus(record)))
      if (sample.pages?.length && record.version !== revision) {
        preview.append(button(workspace ? t('发布空间模板') : t('发布目录模板'), () => change('publish'), { class: 'primary' }))
      }
      if (record.version) preview.append(button(workspace ? t('停用空间模板') : t('停用目录模板'), () => change('disable')))
    }
    if (source || draft.nodes?.some(node => node.source)) form.append(e('small', {}, t('来自已保存的正式页。请清除敏感内容。任务将重置，不带入指派和提醒。')))
    if (!id && record.preview?.fileCount) form.append(templateFiles(record.preview))
    form.append(field(t('模板名称'), name),
      e('small', {}, t('标题和正文可填 {{日期}}、{{当前用户}}、{{空间名称}} 或 {{变量名称}}。')))
    form.append(e('div', { class: 'template-node-list' }, variables.controls),
      e('h3', {}, t('页面结构')),
      e('small', {}, t('默认保留所有页面。勾选可选分支，创建时可跳过该页及其子页。绑定模板后，发布时固定所选版本及变量。')),
      e('div', { class: 'template-node-list' }, tree.controls))
    if (workspace) form.append(e('h3', {}, t('新空间的模板库')),
      e('small', {}, t('每个新空间都能独立修改这些模板。可按名称将起始页面模板绑定到上方页面或起始目录中。')),
      ...approvedStarters(userId, request, (directory, copy) => {
        const label = addStarter(directory, copy)
        if (!directory) refreshBindings()
        changed()
        label.focus()
      }),
      starterPages, button(t('添加起始页面模板'), () => { addStarter(false).focus(); changed() }),
      starterDirs, button(t('添加起始目录模板'), () => { addStarter(true).focus(); changed() }))
    if (!workspace) form.append(button(t('刷新页面模板版本'), refreshVersions))
    form.append(e('small', {}, workspace
      ? t('仅工作区管理员可查看草稿。发布后，有权创建空间的成员可使用这个版本。请先移除敏感信息。')
      : t('保存后仅空间管理员可查看草稿。发布后，有权创建页面的成员可使用这个版本。')), save)
    content.replaceChildren(button(t('返回模板列表'), library), form, preview)
    if (id) preview.scrollIntoView({ block: 'nearest' })
    else name.focus()
  })
}
