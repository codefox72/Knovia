import { api, button, dialog, element as e, field, htmlView, input } from './dom.js'
import { t } from './i18n.js'
import { presets, visibilityOptions } from './space-access.js'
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

export function templates(target, done) {
  const newSpace = !target.space
  const body = e('div', { class: 'template-picker' })
  const modal = dialog(t('从模板创建'), body)
  if (newSpace) modal.classList.add('space-template-dialog')
  const search = input('query', { type: 'search', 'aria-label': t('搜索模板'), placeholder: t('搜索模板') })
  const list = e('div')
  let generation = 0
  let pending = false
  modal.addEventListener('cancel', event => { if (pending) event.preventDefault() })
  modal.addEventListener('close', () => { generation++ })
  function library() {
    generation++
    body.replaceChildren(search, list)
    search.focus()
    filter()
  }
  function filter() {
    list.replaceChildren()
    const query = search.value.trim().toLowerCase()
    const groups = newSpace ? [[t('空间模板'), spaces]] : [[t('页面模板'), pages], [t('目录模板'), directories]]
    for (const [heading, entries] of groups) {
      const matches = entries.filter(([, label]) => label.toLowerCase().includes(query))
      if (matches.length) list.append(e('h3', {}, heading), e('div', { class: 'template-choices' },
        matches.map(([key, label]) => button(label, () => choose(key, label)))))
    }
    if (!list.childElementCount) list.append(e('p', {}, t('未找到匹配模板')))
  }
  search.addEventListener('input', filter)
  library()

  function choose(template, title) {
    const label = ['project', 'handover'].includes(template) ? t('项目名称')
      : ['incident', 'inspection', 'launch'].includes(template) ? t('系统名称') : t('文档主题')
    const name = input('name', { required: true, maxlength: 100 })
    const sections = branches.map(([key, text]) => e('label', { class: 'check-line' },
      input(key, { type: 'checkbox', checked: true }), text))
    const fields = e('fieldset', {},
      button(t('重新选择模板'), library), e('h3', {}, title),
      newSpace ? e('div', {}, e('strong', {}, target.name), e('p', {}, [
        visibilityOptions.find(([key]) => key === target.visibility)?.[1],
        presets.find(([key]) => key === target.defaultRole)?.[1],
        target.sharing ? t('允许有分享权限的成员发起站外分享') : '',
      ].filter(Boolean).join(' · '))) : field(label, name),
      template === 'project' ? e('fieldset', { class: 'template-choices' }, e('legend', {}, t('选择分支')), sections) : null,
      e('button', { type: 'submit' }, t('预览创建内容')))
    const preview = e('div', { class: 'template-preview', 'aria-live': 'polite' })
    const error = e('p', { role: 'alert', hidden: true })
    const controls = e('form', { class: 'form', onsubmit: event => { event.preventDefault(); inspect() } }, fields)
    body.replaceChildren(controls, preview, error)
    if (!newSpace) name.focus()
    fields.addEventListener('input', invalidate)
    fields.addEventListener('change', invalidate)
    function invalidate() {
      generation++
      preview.replaceChildren()
      error.hidden = true
    }
    function failure(reason) {
      if (!modal.open) return
      error.hidden = false
      error.textContent = reason.message
      error.scrollIntoView({ block: 'nearest' })
    }
    async function inspect() {
      if (pending) return
      invalidate()
      const current = generation
      const command = { ...target, template }
      if (!newSpace) command.name = name.value.trim()
      if (template === 'project') command.skip = sections.map(row => row.firstChild).filter(c => !c.checked).map(c => c.name)
      try {
        const result = await api('/api/templates/preview', { method: 'POST', body: command })
        if (current !== generation || !modal.open) return
        const message = e('strong', {}, t`将创建 ${result.pages.length} 个页面`)
        const confirm = button(t('确认创建'), async () => {
          if (pending || current !== generation || !modal.open) return
          const close = modal.querySelector('header button')
          fields.disabled = confirm.disabled = close.disabled = pending = true
          error.hidden = true
          let created
          try {
            created = await api('/api/templates', { method: 'POST', body: { ...command, token: result.token } })
          } catch (reason) {
            if ([400, 401, 403, 404, 409].includes(reason.status)) invalidate()
            failure(reason)
            return
          } finally {
            fields.disabled = confirm.disabled = close.disabled = pending = false
          }
          if (current !== generation || !modal.open) return
          modal.close()
          await done(created)
        }, { class: 'primary' })
        preview.replaceChildren(message, e('p', {}, result.destination),
          e('small', {}, newSpace ? t('新空间由你管理，使用创建表单中的权限和站外分享设置。') : t('按目标位置继承权限，未附带文件。')),
          result.shared ? e('p', { class: 'template-sharing' }, t('该目录已启用自动分享，新增页面可能对外公开。'),
            result.indexable ? t('其中有允许搜索引擎收录的链接。') : null) : null,
          e('div', { class: 'template-tree' }, result.pages.map(item => e('details', {},
            e('summary', { style: 'padding-inline-start:' + item.depth + 'em' }, item.title,
              item.tags ? e('small', {}, ' · ' + item.tags) : null), htmlView(item.html)))), confirm)
        message.scrollIntoView({ block: 'nearest' })
      } catch (reason) {
        if (current === generation) failure(reason)
      }
    }
  }
}
