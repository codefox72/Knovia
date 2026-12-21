import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, field, form, input, notice } from './dom.js'
import { attachmentReason } from './attachment-matches.js'

const endpoint = '/api/admin/attachment-index'
const states = { pending: t('待处理'), success: t('成功'), skipped: t('已跳过'), failed: t('失败') }

// The module is loaded once. Only the currently mounted settings panel
// owns a refresh, even after several trips through settings history.
function recheckIndex() {
  document.querySelector('.settings-layout[data-active="attachment-index"] .workspace-settings-system')?.checkIndex?.()
}
window.addEventListener('focus', recheckIndex)
document.addEventListener('visibilitychange', () => { if (!document.hidden) recheckIndex() })

export async function loadAttachmentIndex(section, userId) {
  let offset = 0
  let generation = 0
  let writing = false
  let timer, report, confirmation, settings, editRevision
  const title = e('h2')
  const toggle = button('', () => change(settings.enabled ? 'disable' : 'enable'))
  const limit = input('maxMiB', { type: 'number', required: true, min: 1, max: 20 })
  limit.addEventListener('input', () => {
    if (limit.value === String(settings.maxMiB)) editRevision = undefined
    else editRevision ??= settings.revision
  })
  let ruleRevision
  const patterns = e('textarea', { name: 'exclusions', rows: 4, spellcheck: 'false', autocapitalize: 'off',
    placeholder: '.env\n.env.*\n*.key\n*.pem' })
  const ruleError = e('p', { role: 'alert', hidden: true })
  patterns.addEventListener('input', () => {
    ruleError.hidden = true
    if (patterns.value === settings.exclusions) ruleRevision = undefined
    else ruleRevision ??= settings.revision
  })
  const policy = e('section', { class: 'settings-card attachment-index-policy' },
    e('h2', {}, t('排除规则')),
    e('p', {}, t('符合规则的附件不参与全文检索和 AI 问答。保存后会移除对应的正文索引，仍可按文件名和别名搜索。')),
    form(() => change('exclude', { exclusions: patterns.value }, ruleRevision ?? settings.revision), [
      field(t('排除的文件名'), patterns),
      e('small', {}, t('每行一个文件名，不区分大小写。* 匹配任意数量的字符，? 匹配一个字符。留空表示不排除。')),
      ruleError,
    ], t('保存排除规则')))
  const controls = e('section', { class: 'settings-card' },
    title,
    e('p', {}, t('提取正式页面中的 PDF、DOCX 和可读文本，包括 JSON、日志、源代码等。停用后保留索引，仍可按文件名或别名搜索。')),
    e('div', { class: 'attachment-index-actions' }, toggle, button(t('清空索引'), () => confirm(false))),
    form(() => confirm(true), [
      field(t('单个附件上限（MiB）'), limit),
      e('small', {}, t('可设为 1–20 MiB，重建后生效。此设置不影响上传配额。')),
    ], t('应用并重建')))

  function change(action, other = {}, revision = settings.revision) {
    if (writing || !controls.isConnected || section.hasAttribute('aria-busy')) return
    return update(action === 'retry' ? offset : 0, { action, userId, revision, ...other })
  }
  function confirm(rebuild) {
    // A refresh must never rebase an edit or an open confirmation onto
    // another administrator's intervening settings change.
    const revision = rebuild ? editRevision ?? settings.revision : settings.revision
    const maxMiB = Number(limit.value)
    const heading = rebuild ? t('重建附件索引') : t('清空附件索引')
    const explanation = rebuild
      ? t`将清空整个工作区的索引，启用全文检索并重新提取不超过 ${maxMiB} MiB 的附件。重建期间部分结果暂不可用。`
      : t('将停用整个工作区的全文检索并清空已提取的文字。原文件、名称和别名不受影响。')
    confirmation = dialog(heading, form(() => {
      if (writing || section.hasAttribute('aria-busy')) return
      confirmation.close()
      return rebuild ? change('rebuild', { maxMiB }, revision) : change('clear', {}, revision)
    }, [e('p', {}, explanation)], rebuild ? t('确认重建') : t('确认清空')))
  }

  section.checkIndex = () => {
    report?.remove()
    report = null
    return update(offset, null, true)
  }

  function clearPanel(message) {
    confirmation?.close()
    section.removeAttribute('aria-busy')
    settings = undefined
    patterns.value = ''
    ruleRevision = undefined
    ruleError.hidden = true
    editRevision = undefined
    report = null
    limit.value = ''
    section.replaceChildren(e('p', { role: 'alert' }, message), button(t('刷新'), () => update()))
  }

  async function update(next = 0, body, followup = false) {
    if (!section.isConnected) return
    const current = ++generation
    clearTimeout(timer)
    offset = next
    if (body) writing = true
    section.setAttribute('aria-busy', 'true')
    for (const button of section.querySelectorAll('button')) button.disabled = true
    try {
      const data = await api(endpoint + '?offset=' + next, body ? { method: 'POST', body } : {})
      if (!section.isConnected) return
      if (body?.action === 'rebuild' && data.userId === userId && limit.value === String(body.maxMiB)) {
        editRevision = undefined
      }
      if (body?.action === 'exclude' && data.userId === userId) {
        if (patterns.value === body.exclusions) ruleRevision = undefined
        ruleError.hidden = true
        notice(t('排除规则已保存'))
      }
      if (current !== generation) return
      if (data.userId !== userId) return clearPanel(t('账号已切换，请刷新页面'))
      show(data, followup)
    } catch (error) {
      if (current !== generation || !section.isConnected) return
      if (body?.action === 'exclude' && error.status === 400) {
        ruleError.textContent = error.message
        ruleError.hidden = false
        for (const button of section.querySelectorAll('button')) button.disabled = false
      } else clearPanel(error.message)
    } finally {
      if (body) writing = false
      if (current === generation && !writing) {
        section.removeAttribute('aria-busy')
        for (const button of [...controls.querySelectorAll('button'), ...policy.querySelectorAll('button')]) button.disabled = false
      } else if (body && controls.isConnected) {
        // A focus check overtook a mutation. Read once after it settles,
        // without replaying the write or showing its older report.
        section.checkIndex()
      }
    }
  }

  function show(data, followup) {
    const { enabled, revision, jobs, maxMiB, exclusions = '' } = data
    settings = { enabled, revision, maxMiB, exclusions }
    if (ruleRevision === undefined && patterns.value !== exclusions) patterns.value = exclusions
    title.textContent = enabled ? t('已启用') : t('已停用')
    toggle.textContent = enabled ? t('停用全文检索') : t('启用全文检索')
    if (editRevision === undefined && limit.value !== String(maxMiB)) limit.value = maxMiB
    if (!controls.isConnected) section.replaceChildren(controls, policy)
    report?.remove()
    const rows = jobs.map(job => {
      const reason = attachmentReason(job.reason)
      return e('li', {},
        e('div', {}, e('strong', {}, job.name),
          e('small', {}, [states[job.status], reason, t`尝试 ${job.attempts} 次`].filter(Boolean).join(' · '))),
        enabled && job.reason !== 'excluded' && ['failed', 'skipped'].includes(job.status)
          ? button(t('重试'), () => change('retry', { id: job.id })) : null)
    })
    report = e('section', { class: 'settings-card' },
      e('div', { class: 'workspace-settings-toolbar' }, e('h2', {}, t('提取进度')), button(t('刷新'), () => update(offset))),
      e('p', {}, t('仅统计当前可下载且仍被正式页面引用的附件。')),
      e('p', { role: 'status' }, Object.entries(states).map(([key, label]) => label + ' ' + data[key]).join(' · ')),
      e('small', {}, t`文字与定位信息占用 ${data.bytes.toLocaleString(locale)} 字节`),
      e('ul', { class: 'attachment-index-jobs' }, rows),
      offset || data.more ? e('div', { class: 'workspace-settings-pages' },
        button(t('上一页'), () => update(offset - 30), { disabled: !offset }),
        button(t('下一页'), () => update(offset + 30), { disabled: !data.more })) : null)
    section.append(report)
    // Resolving new document links also happens in the background. Recheck
    // a freshly empty queue once, without replacing an edited setting.
    if (enabled && (data.pending || (!jobs.length && !followup))) {
      timer = setTimeout(() => {
        if (report?.isConnected && !section.contains(document.activeElement) && limit.value === String(data.maxMiB)) {
          update(offset, null, true)
        }
      }, 1600)
    }
  }
  await update()
}
