import { api, button, dialog, element as e, input, notice, pageTitle } from './dom.js'
import { t, locale } from './i18n.js'
import { switchIndicator, switchState } from './switch.js'
import { limitReset } from './answer-limits.js'
import { embeddingUsage } from './embedding-settings.js'

const note = text => e('p', { class: 'ai-note' }, text)
const line = (checkbox, text) => e('label', { class: 'check-line' }, checkbox, text)
const format = n => n.toLocaleString(locale)

export async function showSpaceEmbeddings(host, space) {
  const url = '/api/spaces/' + space + '/embeddings'
  const panel = e('section', { class: 'settings-panel embedding-space' }, t('正在加载设置…'))
  host.replaceChildren(panel)
  let data, timer, pages, generation = 0, configuring = false
  const label = t('允许此空间使用文档向量化')
  const toggle = button([], () => {
    if (data.enabled) return update('disable')
    configuring = !configuring
    draw()
    if (configuring) scope.scrollIntoView({ block: 'nearest' })
    else toggle.focus()
  }, { class: 'mode-switch', role: 'switch', 'aria-label': label, 'aria-describedby': 'index-help' })
  const help = note('')
  help.id = 'index-help'
  const header = e('section', { class: 'space-ai' }, toggle, help)
  const report = e('section', { class: 'settings-card ai-settings' })
  const status = e('p', { role: 'status' })
  const scope = e('section', { class: 'settings-card ai-settings' })

  function progress() {
    toggle.disabled = !data.target
    toggle.setAttribute('aria-checked', String(data.enabled))
    toggle.replaceChildren(label, switchIndicator(configuring ? t('待确认') : switchState(data.enabled)))
    help.textContent = !data.target ? t('工作区尚未配置向量服务。请联系工作区管理员在 AI 服务中设置。')
      : configuring ? t('请在下方选择处理范围，确认后才会开启。')
        : data.enabled ? t('关闭后停止建库和语义检索，保留已有索引。原问答仍可使用。')
          : data.retained ? t('已保留索引。重新开启时需确认范围，未变更的内容可复用。')
            : t('默认关闭。开启后，知识库问答会自动使用已建索引。')
    if (!data.target) {
      report.replaceChildren(e('h2', {}, t('文档向量化')), header)
      return
    }
    const { done = 0, pending = 0, failed = 0, skipped = 0 } = data.counts
    const processed = done + skipped + failed
    const total = processed + pending
    const waiting = { workspace: t('工作区向量额度已用完'), space: t('空间向量额度已用完'), background: t('后台建库额度已用完') }
    const state = data.paused ? t('已暂停') : pending ? waiting[data.waiting] || t('正在建库') : failed ? t('部分失败') : t('处理完成')
    const controls = e('section', { class: 'ai-actions' })
    if (data.enabled) {
      controls.append(button(data.paused ? t('继续建库') : t('暂停建库'), () => update(data.paused ? 'resume' : 'pause')))
      if (failed) controls.append(button(t('重试失败项'), () => update('retry')))
    }
    if (data.retained && !configuring) {
      controls.append(button(t('清除索引'), () => {
        const popup = dialog(t('清除索引'), [
          note(t('将停止处理并删除本空间的向量索引，保留原始文档。已外发的内容无法撤回。')),
          button(t('确认清除'), () => { popup.close(); return update('clear') }, { class: 'primary' }),
        ])
      }))
    }
    if (!configuring) controls.append(button(t('刷新'), () => refresh(true)))
    report.replaceChildren(e('h2', {}, t('文档向量化'), data.enabled ? ' · ' + state : ''), header,
      note((data.external ? t('提问需逐次确认') : t('已信任')) + ' · ' + data.target))
    if (data.enabled) {
      report.append(e('progress', { max: total || 1, value: processed, 'aria-label': t('建库进度') }),
        e('p', {}, t`成功 ${done} · 待处理 ${pending} · 失败 ${failed} · 跳过 ${skipped}`))
      if (data.failed?.length) report.append(note(t('处理失败') + ' · ' + data.failed.join('、')))
      if (data.paused) report.append(note(t('暂停期间仍会使用已完成且有效的索引。')))
      else if (pending && data.waiting) report.append(note(t('额度重置后自动继续，问答仍可使用。')))
    }
    report.append(embeddingUsage(data.meter, data.reports), note(limitReset()), controls)
  }

  function draw(keepDraft = false) {
    progress()
    if (!data.target || !data.enabled && !configuring) {
      panel.replaceChildren(report, status)
      return
    }
    // Refreshing the page list under the same grant must not discard unsaved scope edits.
    const draft = keepDraft ? pages : null
    const root = { children: [] }
    pages = new Map(data.pages.map(p => [p.id, { ...p, selected: draft?.get(p.id)?.selected ?? p.selected, children: [] }]))
    for (const page of pages.values()) (pages.get(page.parent) || root).children.push(page)
    const files = input('files', { type: 'checkbox', checked: keepDraft ? scope.querySelector('[name=files]').checked : data.files })
    const list = e('section', { class: 'embedding-list' })
    const confirm = button(t('预览处理范围'), preview, { class: 'primary' })
    const count = e('strong')
    const order = []
    // A branch can be mixed while its own page is selected. Keep that choice
    // separate from the aggregate checkbox and submit only explicit page IDs.
    function changed() {
      let n = 0
      for (let i = order.length - 1; i >= 0; i--) {
        const { selected, children, box, own } = order[i]
        if (selected) n++
        box.checked = selected && children.every(child => child.box.checked)
        box.indeterminate = !box.checked && (selected || children.some(child => child.box.checked || child.box.indeterminate))
        if (own) {
          own.hidden = !box.indeterminate
          own.textContent = selected ? t('本页已选') : t('本页未选')
        }
      }
      count.textContent = t`已选 ${n} 页`
      confirm.disabled = n === 0
    }
    function mark(page, value, only = false) {
      const branch = [page]
      for (const item of branch) {
        item.selected = value && (!only || item === page)
        for (const child of item.children) branch.push(child)
      }
      changed()
    }
    const stack = root.children.map(p => [p, 0]).reverse()
    while (stack.length) {
      const [p, depth] = stack.pop()
      order.push(p)
      const title = pageTitle(p.title)
      p.box = input('page', { type: 'checkbox', value: p.id, onchange: () => mark(p, p.box.checked) })
      const row = e('div', { class: 'embedding-item' }, line(p.box, title))
      row.style.setProperty('--level', Math.min(depth, 5))
      if (p.children.length) {
        for (let i = p.children.length - 1; i >= 0; i--) stack.push([p.children[i], depth + 1])
        p.own = e('small', { class: 'ai-note' })
        row.append(p.own, button(t('仅选本页'), () => mark(p, true, true), {
          'aria-label': t('仅选本页：') + title, title: t('仅选择本页，清除该分支下的待选项'),
        }))
      }
      list.append(row)
    }
    const search = input('filter', { type: 'search', placeholder: t('筛选页面'), 'aria-label': t('筛选页面') })
    search.addEventListener('input', () => {
      for (const item of list.children) item.hidden = !item.firstChild.textContent.toLowerCase().includes(search.value.trim().toLowerCase())
    })
    scope.replaceChildren(e('h2', {}, t('处理范围')),
      note(t('勾选或取消父页会同时选择或取消全部子页，包括筛选隐藏的页面。横杠表示部分选中。')),
      note(t('仅处理选中的正式页面及后续发布的更新。新增或移动的页面需重新选择。未选页面仍可能参与原有问答。')),
      search, e('section', { class: 'ai-actions' }, button(t('全部选中'), () => mark(root, true)), button(t('全部取消'), () => mark(root, false)), count),
      list, line(files, t('同时处理已提取的附件文字')), note(t('需同时选中附件归属页和引用页。仅处理预览中的附件文字，不上传原文件。新增或后续提取的附件需重新确认。')),
      e('section', { class: 'ai-actions' }, confirm, configuring ? button(t('取消'), () => toggle.click()) : null))
    changed()
    panel.replaceChildren(report, scope, status)
  }

  async function preview() {
    const selection = { pages: [...pages.values()].filter(p => p.selected).map(p => p.id),
      files: scope.querySelector('[name=files]').checked, revision: data.revision }
    scope.inert = true
    try {
      const result = await api(url + '/preview', { method: 'POST', body: selection })
      if (!panel.isConnected || selection.revision !== data.revision) return
      const approve = input('approve', { type: 'checkbox', required: true })
      const allow = input('allowExternal', { type: 'checkbox', required: true })
      const proceed = button(t('确认处理'), () => {
        popup.close()
        return update('enable', { ...selection, preview: result.preview, approve: approve.checked, allowExternal: allow.checked })
      }, { class: 'primary', disabled: true })
      function sync() { proceed.disabled = !approve.checked || data.external && !allow.checked }
      for (const box of [approve, allow]) box.addEventListener('change', sync)
      const popup = dialog(t('确认处理范围'), e('section', { class: 'space-ai' },
        e('strong', {}, t`${result.pages} 页 · ${result.files} 个附件 · 约 ${format(result.characters)} 字符`),
        selection.files && !result.files ? note(t('当前没有符合条件的附件。确认后会保留勾选，后续附件需重新预览确认。')) : null,
        note(data.target), embeddingUsage(data.meter, data.reports),
        e('p', { class: 'ai-warning' }, t('标题、正文、所选附件的文件名与提取文字将发送给上述服务。服务方可能留存内容，已发送的内容无法撤回。')),
        data.target.includes('http://') ? e('strong', {}, t('HTTP 明文传输，问题、文档片段和密钥均未加密。')) : null,
        note(t('首次处理和后续更新可能大量消耗向量额度。达到每日上限后自动等待额度重置。缩小范围会删除被移除项的索引。')),
        line(approve, t('我了解额度消耗并同意处理所选内容。')),
        data.external ? line(allow, t('我有权并同意将所选内容和后续更新发送到上述服务。')) : null,
        proceed))
    } finally { scope.inert = false }
  }

  function schedule() {
    clearTimeout(timer)
    if (panel.isConnected && data?.enabled) timer = setTimeout(() => refresh(false), data.counts.pending && !data.waiting && !data.paused ? 3000 : 15000)
  }
  async function update(action, body = {}) {
    generation++
    clearTimeout(timer)
    panel.inert = true
    try {
      const next = await api(url, { method: 'PUT', body: { revision: data.revision, action, ...body } })
      if (!panel.isConnected) return
      data = next
      configuring = false
      if (['enable', 'disable', 'clear'].includes(action)) draw()
      else progress()
      notice(t('向量设置已保存'))
    } finally { panel.inert = false; schedule() }
  }
  async function refresh(force) {
    if (!panel.isConnected) return
    if (!force && document.hidden) return schedule()
    const current = ++generation
    try {
      const next = await api(url)
      if (generation !== current || !panel.isConnected) return
      const sameRevision = data?.revision === next.revision
      data = next
      status.textContent = ''
      if (force || !sameRevision) {
        configuring = false
        draw(sameRevision && scope.isConnected)
      }
      else progress()
    } catch (error) {
      if (generation !== current) return
      panel.replaceChildren(e('p', { role: 'alert' }, error.message), button(t('重试'), () => refresh(true)))
      data = null
    } finally { if (generation === current) schedule() }
  }
  await refresh(true)
}
