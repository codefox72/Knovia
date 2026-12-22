import { t, locale } from './i18n.js'
import { api, appPath, button, dialog, element as e, field, form, input, notice } from './dom.js'
import { attachmentReason } from './attachment-matches.js'

const states = { failed: t('提取失败'), skipped: t('已跳过'), pending: t('待处理'), success: t('已索引') }

// The module is loaded once. Only the currently mounted settings panel
// owns a refresh, even after several trips through settings history.
function recheckIndex() {
  document.querySelector('.settings-layout .attachment-index')?.checkIndex?.()
}
window.addEventListener('focus', recheckIndex)
document.addEventListener('visibilitychange', () => { if (!document.hidden) recheckIndex() })

function showSpacePolicy(card, { enabled, maxMiB, exclusions }) {
  const patterns = exclusions ? exclusions.split('\n') : []
  const open = card.querySelector('details')?.open
  card.replaceChildren(
    e('div', { class: 'attachment-index-state' },
      e('h2', {}, t('检索状态')),
      e('strong', { 'data-enabled': String(enabled) }, enabled ? t('已启用') : t('已停用'))),
    e('p', {}, enabled ? t('检索开关和提取上限由工作区管理员设置，不受空间 AI 开关影响。')
      : t('工作区已停用全文检索。已有索引会保留，仍可按文件名和别名搜索。')),
    e('div', { class: 'attachment-index-limit' }, t('单个附件上限'), e('strong', {}, maxMiB + ' MiB')),
    patterns.length ? e('details', { open },
      e('summary', {}, t('工作区排除规则'), ' (', patterns.length, ') · ', t('只读')),
      e('p', {}, t('文件名匹配以下规则的附件不参与全文检索和 AI 问答。')),
      e('ul', {}, patterns.map(pattern => e('li', {}, e('code', {}, pattern))))) : e('p', {}, t('工作区未设置排除规则')))
}

export async function loadAttachmentIndex(section, userId, spaceId = 0) {
  const endpoint = spaceId ? `/api/spaces/${spaceId}/attachment-index` : '/api/admin/attachment-index'
  section.classList.add('attachment-index')
  let offset = 0
  let filter = 'auto'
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
  const ruleAction = spaceId ? 'space-exclude' : 'exclude'
  let ruleDraft
  const patterns = e('textarea', { name: 'exclusions', rows: 4, spellcheck: 'false', autocapitalize: 'off',
    placeholder: spaceId ? '*.log\nprivate-*.json' : '.env\n.env.*\n*.key\n*.pem' })
  const ruleError = e('p', { role: 'alert', hidden: true })
  const localSummary = e('summary')
  patterns.addEventListener('input', () => {
    ruleError.hidden = true
    if (patterns.value === settings.exclusions) ruleDraft = undefined
    else ruleDraft ??= settings
  })
  function saveRules() {
    const base = ruleDraft ?? settings
    const scope = spaceId ? { spaceId, spaceRevision: base.spaceRevision } : {}
    return change(ruleAction, { ...scope, exclusions: patterns.value }, base.revision)
  }
  const policy = e(spaceId ? 'details' : 'section', {
    class: 'settings-card attachment-index-policy' + (spaceId ? ' attachment-index-local' : ''),
  }, spaceId ? localSummary : e('h2', {}, t('排除规则')),
  e('p', {}, spaceId
    ? t('工作区规则始终生效。下方规则只追加到本空间，清空后仍会遵守工作区规则。')
    : t('工作区规则适用于所有空间。空间管理员可追加本空间的规则。')),
  e('p', {}, t('符合规则的附件不参与全文检索和 AI 问答。保存后会移除对应的正文索引，仍可按文件名和别名搜索。')),
  form(saveRules, [
    field(spaceId ? t('本空间排除的文件名') : t('排除的文件名'), patterns),
    e('small', {}, t('每行一个文件名，最多 64 条，不区分大小写。* 匹配任意数量的字符，? 匹配一个字符。')),
    ruleError,
  ], spaceId ? t('保存空间规则') : t('保存排除规则')))
  const controls = spaceId ? e('section', { class: 'settings-card attachment-index-space' }) : e('section', { class: 'settings-card' },
    title,
    e('p', {}, t('提取正式页面中的 PDF、DOCX 和可读文本，包括 JSON、日志、源代码等。停用后保留索引，仍可按文件名或别名搜索。')),
    e('div', { class: 'attachment-index-actions' }, toggle, button(t('清空索引'), () => confirm(false))),
    form(() => confirm(true), [
      field(t('单个附件上限（MiB）'), limit),
      e('small', {}, t('可设为 1–20 MiB，重建后生效。此设置不影响上传配额。')),
    ], t('应用并重建')))

  function change(action, other = {}, revision = settings.revision) {
    if ((spaceId && action !== 'retry' && action !== ruleAction) || writing || !controls.isConnected || section.hasAttribute('aria-busy')) return
    if (action !== 'retry') filter = 'auto'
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
    if (spaceId) {
      controls.remove()
      policy.remove()
    }
    report?.remove()
    report = null
    return update(offset, null, true)
  }

  function clearPanel(message) {
    confirmation?.close()
    section.removeAttribute('aria-busy')
    settings = undefined
    patterns.value = ''
    ruleDraft = undefined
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
    const buttons = section.querySelectorAll('button:enabled')
    for (const button of buttons) button.disabled = true
    try {
      let data = await api(endpoint + '?offset=' + next + '&status=' + filter, body ? { method: 'POST', body } : {})
      if (!section.isConnected) return
      if (body?.action === 'rebuild' && data.userId === userId && limit.value === String(body.maxMiB)) {
        editRevision = undefined
      }
      if (body?.action === ruleAction && data.userId === userId) {
        if (patterns.value === body.exclusions) ruleDraft = undefined
        ruleError.hidden = true
        notice(t('排除规则已保存'))
      }
      if (current !== generation) return
      if (data.userId !== userId) return clearPanel(t('账号已切换，请刷新页面'))
      // A retry, a completed queue or a permission change can empty a page.
      // Fetch the new details without ever replaying the mutation.
      if (!data.jobs.length && (offset || (filter !== 'auto' && !data[filter]))) {
        offset = 0
        if (!data[filter]) filter = 'auto'
        data = await api(endpoint + '?offset=0&status=' + filter)
        if (current !== generation || !section.isConnected) return
        if (data.userId !== userId) return clearPanel(t('账号已切换，请刷新页面'))
      }
      if ((data.spaceId ?? 0) !== spaceId) return clearPanel(t('请求与当前状态冲突'))
      show(data, followup, body?.action)
    } catch (error) {
      if (current !== generation || !section.isConnected) return
      if (body?.action === ruleAction && [400, 409].includes(error.status)) {
        ruleError.textContent = error.message
        if (error.status === 409) {
          ruleError.append(button(t('放弃编辑并加载最新规则'), () => {
            ruleDraft = undefined
            ruleError.hidden = true
            return update()
          }))
        }
        ruleError.hidden = false
        for (const button of buttons) button.disabled = false
      } else clearPanel(error.message)
    } finally {
      if (body) writing = false
      if (current === generation && !writing) {
        section.removeAttribute('aria-busy')
        for (const button of [...controls.querySelectorAll('button'), ...policy.querySelectorAll('button')]) button.disabled = false
      } else if (body && section.isConnected && settings) {
        // A focus check overtook a mutation. Read once after it settles,
        // without replaying the write or showing its older report.
        section.checkIndex()
      }
    }
  }

  function show(data, followup, action) {
    const { enabled, revision, jobs, maxMiB, spaceRevision } = data
    const exclusions = (spaceId ? data.spaceExclusions : data.exclusions) ?? ''
    settings = { enabled, revision, maxMiB, exclusions, spaceRevision }
    if (!ruleDraft && patterns.value !== exclusions) patterns.value = exclusions
    if (spaceId) {
      showSpacePolicy(controls, data)
      const count = exclusions ? exclusions.split('\n').length : 0
      localSummary.replaceChildren(e('strong', {}, t('本空间排除规则'), ' (', count, ')'),
        e('span', {}, count ? t('编辑规则') : t('添加规则')))
    } else {
      title.textContent = enabled ? t('已启用') : t('已停用')
      toggle.textContent = enabled ? t('停用全文检索') : t('启用全文检索')
      if (editRevision === undefined && limit.value !== String(maxMiB)) limit.value = maxMiB
    }
    if (!controls.isConnected) section.replaceChildren(controls, policy)
    report?.remove()
    function page(next) {
      filter = data.filter
      return update(next)
    }
    const attention = data.failed + data.skipped
    const filters = Object.entries(states).map(([key, label]) =>
      button([e('span', {}, label), ' ', e('strong', {}, data[key].toLocaleString(locale))], () => {
        filter = key
        return update()
      }, { 'aria-pressed': String(data.filter === key), disabled: !data[key] }))
    const rows = jobs.map(job => {
      const name = job.pageId ? e('a', { href: appPath(`/?page=${job.pageId}`), target: '_blank',
        rel: 'noopener', title: job.name + ' · ' + t('在新标签页查看正式页面') }, job.name) : e('strong', {}, job.name)
      if (job.status === 'success') {
        const size = job.bytes.toLocaleString(locale)
        return e('li', { class: 'attachment-index-entry' }, name,
          e('small', { title: t`文字与定位信息占用 ${size} 字节` }, t`${size} 字节`))
      }
      const reason = attachmentReason(job.reason) || states[job.status]
      return e('li', {},
        e('div', {}, name,
          e('small', {}, job.attempts ? [reason, t`尝试 ${job.attempts} 次`].join(' · ') : reason)),
        enabled && job.retryable ? button(t('重试'), () => change('retry', { id: job.id })) : null)
    })
    const summary = [
      data.unsupported ? t`已自动忽略 ${data.unsupported} 个不支持全文提取的附件。` : '',
      data.excluded ? t`已按排除规则忽略 ${data.excluded} 个附件。` : '',
    ].filter(Boolean).join(' ')
    report = e('section', { class: 'settings-card attachment-index-report' },
      e('div', { class: 'workspace-settings-toolbar' },
        e('h2', {}, t('提取进度')),
        attention ? e('span', { role: 'status' }, t`需要关注 ${attention} 项`) : null,
        button(t('刷新'), () => update(offset))),
      e('p', {}, spaceId ? t('仅统计本空间内可下载且仍被正式页面引用的附件。点击文件名可打开所属页面。')
        : t('仅统计当前可下载且仍被正式页面引用的附件。')),
      e('div', { class: 'attachment-index-filters', role: 'group', 'aria-label': t('提取进度') }, filters),
      rows.length ? e('ul', { class: 'attachment-index-jobs' }, rows) : !summary ? e('p', {}, t('暂无记录')) : null,
      offset || data.more ? e('div', { class: 'workspace-settings-pages' },
        button(t('上一页'), () => page(offset - 30), { disabled: !offset }),
        button(t('下一页'), () => page(offset + 30), { disabled: !data.more })) : null,
      summary ? e('p', { class: 'attachment-index-ignored' }, summary) : null,
      e('small', {}, t`文字与定位信息占用 ${data.bytes.toLocaleString(locale)} 字节`))
    section.append(report)
    // Resolving new document links also happens in the background. Recheck
    // a freshly empty queue once, without replacing an edited setting.
    if (enabled && (data.pending || action === ruleAction || (!jobs.length && !followup))) {
      timer = setTimeout(() => {
        if (report?.isConnected && !section.contains(document.activeElement) && (spaceId || limit.value === String(data.maxMiB))) {
          update(offset, null, true)
        }
      }, 1600)
    }
  }
  await update()
}
