import { t, locale } from './i18n.js'
import { api, button, dialog, element as e, field, form, input } from './dom.js'
import { attachmentReason } from './attachment-matches.js'

const endpoint = '/api/admin/attachment-index'
const states = { pending: t('待处理'), success: t('成功'), skipped: t('已跳过'), failed: t('失败') }

export async function loadAttachmentIndex(section, userId) {
  let busy = false
  async function update(offset = 0, body, followup = false) {
    if (busy || !section.isConnected) return
    busy = true
    section.setAttribute('aria-busy', 'true')
    for (const button of section.querySelectorAll('button')) button.disabled = true
    try {
      const data = await api(endpoint + '?offset=' + offset, body ? { method: 'POST', body } : {})
      if (!section.isConnected) return
      if (data.userId !== userId) {
        section.replaceChildren(e('p', { role: 'alert' }, t('账号已切换，请刷新页面')))
        return
      }
      show(data, offset, followup)
    } catch (error) {
      section.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('刷新'), () => update()))
    } finally {
      busy = false
      section.removeAttribute('aria-busy')
    }
  }

  function show(data, offset, followup) {
    const { enabled, revision, jobs } = data
    const change = (action, other = {}) => update(action === 'retry' ? offset : 0, { action, userId, revision, ...other })
    const limit = input('maxMiB', { type: 'number', required: true, min: 1, max: 20, value: data.maxMiB })
    function confirm(rebuild) {
      const maxMiB = Number(limit.value)
      const title = rebuild ? t('重建附件索引') : t('清空附件索引')
      const explanation = rebuild
        ? t`将清空整个工作区的索引，启用全文检索并重新提取不超过 ${maxMiB} MiB 的附件。重建期间部分结果暂不可用。`
        : t('将停用整个工作区的全文检索并清空已提取的文字。原文件、名称和别名不受影响。')
      const modal = dialog(title, form(() => {
        modal.close()
        if (limit.isConnected) return rebuild ? change('rebuild', { maxMiB }) : change('clear')
      }, [e('p', {}, explanation)], rebuild ? t('确认重建') : t('确认清空')))
    }

    const controls = e('section', { class: 'settings-card' },
      e('h2', {}, enabled ? t('已启用') : t('已停用')),
      e('p', {}, t('提取正式页面中 PDF、DOCX、TXT 和 Markdown 附件的文字。停用后保留索引，仍可按文件名或别名搜索。')),
      e('div', { class: 'attachment-index-actions' },
        button(enabled ? t('停用全文检索') : t('启用全文检索'), () => change(enabled ? 'disable' : 'enable')),
        button(t('清空索引'), () => confirm(false))),
      form(() => confirm(true), [
        field(t('单个附件上限（MiB）'), limit),
        e('small', {}, t('可设为 1–20 MiB，重建后生效。此设置不影响上传配额。')),
      ], t('应用并重建')))
    const rows = jobs.map(job => {
      const reason = attachmentReason(job.reason)
      return e('li', {},
        e('div', {}, e('strong', {}, job.name),
          e('small', {}, [states[job.status], reason, t`尝试 ${job.attempts} 次`].filter(Boolean).join(' · '))),
        enabled && ['failed', 'skipped'].includes(job.status)
          ? button(t('重试'), () => change('retry', { id: job.id })) : null)
    })
    const report = e('section', { class: 'settings-card' },
      e('div', { class: 'workspace-settings-toolbar' }, e('h2', {}, t('提取进度')), button(t('刷新'), () => update(offset))),
      e('p', {}, t('仅统计当前可下载且仍被正式页面引用的附件。')),
      e('p', { role: 'status' }, Object.entries(states).map(([key, label]) => label + ' ' + data[key]).join(' · ')),
      e('small', {}, t`文字与定位信息占用 ${data.bytes.toLocaleString(locale)} 字节`),
      e('ul', { class: 'attachment-index-jobs' }, rows),
      offset || data.more ? e('div', { class: 'workspace-settings-pages' },
        button(t('上一页'), () => update(offset - 30), { disabled: !offset }),
        button(t('下一页'), () => update(offset + 30), { disabled: !data.more })) : null)
    section.replaceChildren(controls, report)
    // Resolving new document links also happens in the background. Recheck
    // a freshly empty queue once, without replacing an edited setting.
    if (enabled && (data.pending || (!jobs.length && !followup))) {
      setTimeout(() => {
        if (report.isConnected && !section.contains(document.activeElement) && limit.value === String(data.maxMiB)) {
          update(offset, null, true)
        }
      }, 1600)
    }
  }
  await update()
}
