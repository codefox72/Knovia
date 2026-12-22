import { api, button, dialog, element as e, field, htmlView, input, notice } from './dom.js'
import { t } from './i18n.js'
import { recheckTemplateAccess } from './template-access.js'
import { watchTemplateInputs } from './template-edits.js'
import { templateBody } from './rich-template-body.js'
import { templateFiles } from './templates.js'
import { submissionViews } from './template-submissions.js'
import './templates.css'

export function templateStatus(record) {
  if (!record.version) return record.disabled ? t('已停用') : t('草稿')
  return record.version === record.revision ? t('已发布') : t('已发布，另有草稿')
}

export function templateFields(data, changed) {
  const fields = e('div', { class: 'template-fields' })
  const add = button(t('添加变量'), () => {
    addField({}).focus()
    changed()
  })
  function addField(data) {
    const label = input('label', { maxlength: 32, required: true, value: data.label })
    const initial = input('default', { maxlength: 200, value: data.default })
    const limit = input('limit', { required: true, type: 'number', min: 1, max: 200, value: data.limit ?? 100 })
    const required = input('required', { type: 'checkbox', checked: data.required })
    const row = e('div', { class: 'template-field' },
      field(t('变量名称'), label), field(t('默认值'), initial), field(t('最大长度'), limit),
      e('label', { class: 'check-line' }, required, t('必填')),
      button(t('移除变量'), () => {
        row.remove()
        add.disabled = false
        changed()
        add.focus()
      }))
    row.readField = () => ({ label: label.value.trim(), default: initial.value.trim(), limit: Number(limit.value), required: required.checked })
    fields.append(row)
    add.disabled = fields.childElementCount >= 12
    return label
  }
  data?.forEach(addField)
  return { controls: [fields, add], read: () => Array.from(fields.children, row => row.readField()) }
}

export function templateLibrary({ title, createLabel, path, userId, space, kind, source, refreshChoices, review }, renderEditor) {
  const listPath = `${path}?userId=${userId}&manage=1`
  const content = e('div', { class: 'template-picker' })
  const error = e('p', { role: 'alert', hidden: true })
  const modal = dialog(title, [content, error])
  modal.classList.add('template-manager')
  modal.templateAccessPath = listPath
  modal.invalidateTemplate = () => recheckTemplateAccess(modal)
  let pending = false
  let revoked = false
  let refreshAfterRequest = false
  watchTemplateInputs(content)
  const release = () => content.querySelectorAll('.template-body').forEach(node => node.destroy?.())
  modal.addEventListener('close', release)
  modal.revokeTemplate = () => {
    if (revoked || !modal.open) return
    revoked = true
    const kept = []
    for (const control of content.querySelectorAll('input, textarea, .template-body')) {
      const value = control.templateEdits?.retained()
      if (!value) continue
      const attributes = { readonly: true, 'aria-label': t`填写内容 ${kept.length + 1}` }
      const copy = value.includes('\n') ? e('textarea', attributes) : input('value', attributes)
      copy.value = value
      kept.push(copy)
    }
    if (!kept.length) return modal.close()
    release()
    modal.templateAccessPath = null
    modal.classList.remove('template-manager')
    content.replaceChildren(...kept)
    content.inert = false
    error.textContent = t('目标位置的访问权限已变化。你可以复制保留的输入。')
    error.hidden = false
  }
  async function request(url, render, body) {
    if (pending || revoked || !modal.open) return
    pending = true
    // Our PUT can advance the revision before its response arrives. Ignore
    // earlier probes, keep checking source access and recheck the revision
    // returned by this request, including after a failed mutation.
    const previous = modal.templateAccessPath
    if (body) {
      modal.templateCheck = null
      modal.templateAccessPath = previous.replace(/&revision=\d+$/, '')
      refreshAfterRequest = true
    }
    error.hidden = true
    content.inert = true
    try {
      if (url === listPath || url === sourcePath) await refreshChoices?.()
      const result = await api(url, body ? { method: 'PUT', body } : {})
      content.inert = false
      if (modal.open && !revoked) render(result)
    } catch (reason) {
      if (!modal.open || revoked) return
      if (body) modal.templateAccessPath = previous
      if ([401, 403, 404].includes(reason.status)) {
        modal.revokeTemplate()
        notice(reason.message)
        return
      }
      error.hidden = false
      error.textContent = reason.message
      error.scrollIntoView({ block: 'nearest' })
    } finally {
      content.inert = pending = false
      if (refreshAfterRequest && !revoked) {
        refreshAfterRequest = false
        void recheckTemplateAccess(modal)
      }
    }
  }
  function onRefresh(refresh) {
    modal.refreshTemplate = async function update() {
      if (pending) {
        refreshAfterRequest = true
        return
      }
      if (!refresh) return
      // Refreshing binding choices in place must preserve the reason the
      // last save failed. A new editor or a fresher error takes priority.
      const warning = !error.hidden && error.textContent
      await refresh()
      if (warning && !revoked && modal.refreshTemplate === update && error.hidden) {
        error.textContent = warning
        error.hidden = false
      }
    }
  }
  const submissions = submissionViews({ userId, space, kind, content, request, library, access: path => {
    onRefresh(null)
    modal.templateAccessPath = path
    error.hidden = true
  } })
  function library() {
    return request(listPath, rows => {
      release()
      onRefresh(library)
      modal.templateAccessPath = listPath
      const create = button(createLabel, () => edit({ draft: {} }), { class: 'primary' })
      content.replaceChildren(create, submissions.browse, ...rows.map(row => e('div', { class: 'template-row' },
        button(row.name, () => request(listPath + '&edit=' + row.id, edit)), e('small', {}, templateStatus(row)), submissions.action(row))))
      create.focus()
    })
  }
  function edit(record) {
    release()
    onRefresh(null)
    modal.templateAccessPath = record.id ? listPath + '&edit=' + record.id + '&revision=' + record.revision : sourcePath
    renderEditor(record, { content, error, library, request, onRefresh, submit: body => request(path, edit, body) })
  }
  const sourcePath = source ? listPath + '&source=' + source + '&rich=auto' : listPath
  onRefresh(library)
  if (!space && review) review === true ? submissions.open() : submissions.review(review)
  else if (source) request(sourcePath, edit)
  else library()
  return modal
}

export function managePageTemplates({ space, userId }, source) {
  return templateLibrary({
    space, kind: 'page', title: t('管理页面模板'), createLabel: t('新建页面模板'), path: `/api/spaces/${space}/templates`, userId, source,
  }, (record, { content, error, library, submit }) => {
    const { id, revision, draft } = record
    const name = input('name', { required: true, maxlength: 80, value: draft.name })
    const title = input('title', { required: true, maxlength: 240, value: draft.title })
    const body = templateBody(draft, changed, true)
    const variables = templateFields(draft.fields, changed)
    const preview = e('section', { class: 'template-preview', 'aria-live': 'polite' })
    const save = e('button', { type: 'submit', class: 'primary' }, t('保存模板草稿'))
    function changed() {
      error.hidden = true
      preview.replaceChildren()
      save.disabled = false
    }
    function change(action) {
      const data = { userId, id, revision, action }
      if (action === 'draft') data.draft = {
        name: name.value, title: title.value, ...body.read(), source: draft.source,
        fields: variables.read(),
      }
      return submit(data)
    }
    if (id) {
      save.disabled = true
      preview.append(e('h3', {}, t('草稿预览')))
      if (record.fileCount) preview.append(templateFiles(record))
      if (record.preview.title) {
        preview.append(e('small', {}, t('未填写的必填变量以变量名示例显示。')),
          e('h3', {}, record.preview.title), htmlView(record.preview.html))
      } else {
        preview.append(e('p', { role: 'alert' }, t('当前示例无法生成，请检查变量和展开后的长度。')))
      }
      preview.append(e('p', { role: 'status' }, templateStatus(record)))
      if (record.preview.title && record.version !== revision) preview.append(button(t('发布页面模板'), () => change('publish'), { class: 'primary' }))
      if (record.version) preview.append(button(t('停用页面模板'), () => change('disable')))
    }
    content.replaceChildren(button(t('返回模板列表'), library),
      e('form', { class: 'form', oninput: changed, onsubmit: event => { event.preventDefault(); change('draft') } },
        draft.source ? e('small', {}, t('来自已保存的正式页。请清除敏感内容。任务将重置，不带入指派和提醒。')) : null,
        !id && record.fileCount ? templateFiles(record) : null,
        field(t('模板名称'), name), field(t('页面标题'), title), body,
        e('small', {}, t('标题和正文可填 {{日期}}、{{当前用户}}、{{空间名称}} 或 {{变量名称}}。')),
        variables.controls, e('small', {}, t('保存后仅空间管理员可查看草稿。发布后，有权创建页面的成员可使用这个版本。')), save),
      preview)
    if (id) preview.scrollIntoView({ block: 'nearest' })
    else name.focus()
  })
}
