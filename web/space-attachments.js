import { locale, t } from './i18n.js'
import { api, appPath, button, dialog, element as e, iconButton, input, notice, run, pageTitle } from './dom.js'
import { attachmentListPreview } from './attachments.js'
import { icon } from './icons.js'
import { select } from './select.js'
import { bytes } from './storage.js'
import './space-attachments.css'

const batchSize = 60
const collator = new Intl.Collator(locale, { numeric: true })
const statusLabels = {
  ok: t('正常'), missing: t('文件缺失'), mismatch: t('大小不符'), unavailable: t('无法读取'),
}
const refLabels = { current: t('当前正文'), history: t('历史版本'), review: t('审阅') }
const fileSize = item => item.size < 0 ? '—' : bytes(item.size)
const totalBytes = items => bytes(items.reduce((sum, item) => sum + Math.max(item.size, 0), 0))

export function showSpaceAttachments(space, openPage, onCleaned) {
  const path = '/api/spaces/' + space.id + '/attachments'
  const search = input('name', { type: 'search', placeholder: t('搜索文件名或页面'), 'aria-label': t('搜索文件名或页面') })
  const filter = select('reference', [
    ['all', t('全部附件')], ['current', t('当前正文')], ['history', t('历史版本')],
    ['review', t('审阅')], ...(space.manageable ? [['trash', t('回收站')], ['unused', t('无引用')]] : []),
    ['invalid', t('文件异常')],
  ], { 'aria-label': t('筛选附件') })
  const order = select('order', [['name', t('按名称')], ['large', t('从大到小')], ['small', t('从小到大')]],
    { 'aria-label': t('附件排序') })
  const preview = attachmentListPreview()
  const results = e('div', { class: 'inventory-results' })
  const list = e('div', { class: 'inventory-list' },
    e('div', { class: 'inventory-head' }, [t('文件名'), t('大小'), t('引用页面'), t('状态'), t('操作')].map(title => e('span', {}, title))),
    results)
  const summary = e('strong', { role: 'status' })
  const quick = button('', () => {
    filter.value = filter.value === 'unused' ? 'all' : 'unused'
    render()
  }, { class: 'inventory-unused-filter', hidden: true })
  const clean = button([icon('trash'), t('清理无引用附件')], () => confirmCleanup(unused),
    { class: 'has-icon inventory-clean', hidden: true })
  const refresh = iconButton('refresh', t('刷新'), reload)
  const modal = dialog(t('空间附件'), [
    e('div', { class: 'inventory-filters' }, search, filter, order, refresh),
    e('div', { class: 'inventory-summary' }, summary, quick, clean), list,
  ])
  modal.classList.add('space-inventory')
  let files = [], matches = [], unused = [], manager = false, changed = false
  const next = button(t('显示更多'), appendBatch, { class: 'inventory-more' })
  const request = new AbortController()
  modal.addEventListener('close', () => {
    request.abort()
    preview.close()
    if (changed) run(onCleaned)
  }, { once: true })
  search.addEventListener('input', render)
  for (const control of [order, filter]) control.addEventListener('change', render)
  list.addEventListener('scroll', () => {
    if (next.isConnected && list.scrollTop + list.clientHeight >= list.scrollHeight - 400) appendBatch()
  }, { passive: true })

  function jump(target) {
    const label = refLabels[target.kind] || t('所属页面')
    return button([e('small', {}, label, target.deleted ? ' · ' + t('回收站') : ''), e('span', {}, pageTitle(target.title))], () => {
      changed = false
      modal.close()
      return openPage(target)
    }, { class: 'inventory-page', title: pageTitle(target.title) })
  }

  function references(item) {
    const refs = [...item.references]
    if (item.owner && !refs.some(ref => ref.id === item.owner.id && ref.kind === 'current')) refs.push(item.owner)
    const primary = refs.findIndex(ref => filter.value === 'trash' ? ref.deleted : ref.kind === filter.value)
    const [first] = refs.splice(Math.max(0, primary), 1)
    const flag = item.unused ? e('strong', { class: 'inventory-unused' }, t('无引用'))
      : !item.references.length ? e('small', {}, item.draft ? t('草稿附件') : t('未发现可见引用')) : null
    const links = e('div', { class: 'inventory-refs' }, flag, first ? jump(first) : null)
    if (refs.length) {
      const rest = e('div', { class: 'inventory-extra', hidden: true })
      const toggle = button(['+' + refs.length, icon('chevron')], () => {
        if (!rest.childElementCount) rest.append(...refs.map(jump))
        rest.hidden = !rest.hidden
        toggle.setAttribute('aria-expanded', String(!rest.hidden))
        toggle.title = rest.hidden ? t('展开其他页面') : t('收起')
        toggle.setAttribute('aria-label', toggle.title)
      }, { class: 'inventory-toggle', 'aria-expanded': 'false', 'aria-label': t('展开其他页面'), title: t('展开其他页面') })
      links.append(toggle, rest)
    }
    return links
  }

  function row(item) {
    const available = item.status === 'ok'
    const name = available ? preview.fileButton(item) : e('strong', { title: item.name }, item.name)
    const image = /\.(png|jpe?g|gif|bmp|webp|avif|ico)$/i.test(item.name)
    return e('article', { class: 'inventory-row' },
      e('div', { class: 'inventory-name' }, icon(image ? 'image' : 'file'), name),
      e('span', { class: 'inventory-size' }, fileSize(item)),
      references(item),
      e('span', { class: 'inventory-state', 'data-status': item.status }, statusLabels[item.status]),
      e('div', { class: 'inventory-actions' },
        available ? e('a', { href: appPath('/files/' + item.id + '?download=1'), download: item.name,
          title: t('下载附件'), 'aria-label': t('下载附件'), class: 'icon-button' }, icon('download')) : null,
        item.unused && manager ? iconButton('trash', t('清理此附件'), () => confirmCleanup([item]), { class: 'icon-button inventory-clean' }) : null))
  }

  function appendBatch() {
    const start = results.childElementCount
    results.append(...matches.slice(start, start + batchSize).map(row))
    if (results.childElementCount < matches.length) list.append(next)
    else next.remove()
  }

  function render() {
    const term = search.value.trim().toLocaleLowerCase()
    const type = filter.value
    const found = term ? files.filter(item => [item.name, item.owner?.title, ...item.references.map(ref => ref.title)]
      .some(text => text?.toLocaleLowerCase().includes(term))) : files
    matches = found.filter(item => {
      if (type === 'all') return true
      if (type === 'invalid') return item.status !== 'ok'
      if (type === 'unused') return item.unused
      if (type === 'trash') return item.owner?.deleted || item.references.some(ref => ref.deleted)
      return type === 'review' && item.draft || item.references.some(ref => ref.kind === type)
    })
    const sort = order.value
    matches.sort((a, b) => (sort === 'large' ? b.size - a.size : sort === 'small' ? a.size - b.size : 0)
      || collator.compare(a.name, b.name))
    unused = manager ? matches.filter(item => item.unused) : []
    clean.hidden = !unused.length
    quick.hidden = !manager
    quick.setAttribute('aria-pressed', String(type === 'unused'))
    quick.replaceChildren(t('无引用'), e('b', {}, found.filter(item => item.unused).length))
    summary.textContent = t`${matches.length} 个附件` + ' · ' + totalBytes(matches)
    preview.close()
    results.replaceChildren()
    next.remove()
    list.scrollTop = 0
    if (matches.length) appendBatch()
    else results.append(e('p', {}, files.length ? t('没有匹配的结果') : t('暂无可访问的附件。')))
  }

  function confirmCleanup(items) {
    if (!manager || !items.length) return
    const error = e('p', { role: 'alert' })
    const cancel = button(t('取消'), () => confirm.close())
    const remove = button(t('永久删除'), async () => {
      remove.disabled = cancel.disabled = true
      try {
        await api(path + '/cleanup', { method: 'POST', body: { ids: items.map(item => item.id) } })
        changed = true
        confirm.close()
        notice(t('附件清理已提交'))
        if (modal.open) await reload()
        else await onCleaned()
      } catch (failure) {
        error.textContent = failure.message
        cancel.disabled = false
        remove.disabled = failure.status === 409
        if (failure.status === 409) await reload()
      }
    }, { class: 'primary' })
    const confirm = dialog(t('清理无引用附件'), [
      e('strong', {}, t`将永久删除 ${items.length} 个附件，共 ${totalBytes(items)}。`),
      e('p', {}, t('不经过回收站。请确认没有尚未保存的编辑正在使用这些文件。')),
      e('ul', { class: 'inventory-selection' }, items.map(item => e('li', {},
        item.name, ' · ', fileSize(item), item.owner ? ' · ' + pageTitle(item.owner.title) : ''))),
      error, e('div', { class: 'actions' }, cancel, remove),
    ])
    confirm.addEventListener('cancel', event => { if (cancel.disabled) event.preventDefault() })
  }

  async function reload() {
    refresh.disabled = true
    clean.hidden = true
    manager = false
    files = []
    summary.textContent = t('正在加载…')
    quick.hidden = true
    preview.close()
    results.replaceChildren()
    matches = []
    next.remove()
    try {
      const result = await api(path, { signal: request.signal })
      if (!modal.open) return
      files = result.files
      manager = result.manage
      render()
    } catch (error) {
      if (modal.open) summary.textContent = error.message
    } finally {
      refresh.disabled = false
    }
  }
  void reload()
}
