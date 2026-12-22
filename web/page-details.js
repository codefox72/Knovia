import { t, locale } from './i18n.js'
import { openDrawerPane } from './page-drawer.js'
import { api, appPath, button, dialog, element as e, field, form, iconButton, input, openFloatingPanel, run, personName, pageTitle } from './dom.js'
import { icon } from './icons.js'
import { select } from './select.js'
import { verificationSection } from './page-verification.js'
import './page-details.css'

const number = new Intl.NumberFormat(locale)
const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })
const relativeTime = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
const characters = new Intl.Segmenter(locale)
const tagKey = name => name.trim().toLowerCase().replace(/\s+/gu, '-')

export function pageWordCount(body) {
  return body.replace(/\p{Script=Han}/gu, ' $& ').match(/[\p{L}\p{N}]+/gu)?.length ?? 0
}

export function pagePerson(person, pageID, role, updated) {
  if (!person?.name) return t('未记录')
  const avatar = e('span', { class: 'page-person-avatar', 'aria-hidden': 'true' }, Array.from(person.name).slice(0, 2).join(''))
  if (person.hasAvatar) {
    const image = e('img', {
      src: appPath(`/api/pages/${pageID}/details/avatar/${role}${updated ? `?v=${updated}` : ''}`),
      alt: '', onerror: () => image.remove(),
    })
    avatar.append(image)
  }
  return e('span', { class: 'page-person' }, avatar, e('span', { class: 'page-person-name', title: person.name }, personName(person)))
}

function time(unix, relative = false) {
  if (!unix) return t('未记录')
  const date = new Date(unix * 1000)
  const full = dateTime.format(date)
  let text = full
  if (relative) {
    const seconds = (date.getTime() - Date.now()) / 1000
    const [unit, size] = [
      ['year', 31536000], ['month', 2592000], ['day', 86400], ['hour', 3600], ['minute', 60], ['second', 1],
    ].find(([, size]) => Math.abs(seconds) >= size) || ['second', 1]
    text = relativeTime.format(Math.trunc(seconds / size), unit)
  }
  return e('time', { datetime: date.toISOString(), title: full }, text)
}

function row(label, value) {
  return e('div', {}, e('dt', {}, label), e('dd', {}, value))
}

function section(title, ...children) {
  return e('section', { class: 'page-details-section', 'aria-label': title },
    e('h3', {}, title), children)
}

export function showPageDetails({ host, page, trigger, editor, openPage, openTag, pageURL, verification }) {
  const path = `/api/pages/${page.id}`
  const people = e('dl')
  const stats = e('dl')
  const linkRows = [[t('传入链接'), 'incoming'], [t('传出链接'), 'outgoing']].map(([label, direction]) => {
    const count = e('span')
    const control = button([label, e('span', { class: 'page-details-link-count' }, count, icon('chevronRight'))],
      async () => {
        const latest = await refresh()
        if (latest) showLinkedPages(latest, openPage, pageURL)
      }, { class: 'page-details-link-row', 'aria-haspopup': 'dialog', disabled: true })
    return { direction, count, control }
  })
  const links = e('div', { class: 'page-details-links' }, linkRows.map(row => row.control))
  const error = e('div', { class: 'page-details-status', role: 'status', hidden: true })
  const pills = e('div', { class: 'page-tags-chips' })
  const add = button([icon('plus'), t('添加')], openPicker, {
    class: 'page-tag-add', 'aria-label': t('添加标签'), 'aria-haspopup': 'listbox', 'aria-expanded': 'false',
  })
  const tagsSection = section(t('标签'), e('div', { class: 'page-tags' }, pills, add))
  const manageAliases = button([t('管理别名'), icon('chevronRight')], () => {
    aliasesDialog = showSearchAliases(path, pageTitle(page.title))
  }, { class: 'page-details-link-row', 'aria-haspopup': 'dialog' })
  const aliasesSection = section(t('搜索别名'), e('div', { class: 'page-details-links' }, manageAliases))
  const review = verificationSection({ path, row, refresh, ...verification })
  const panel = openDrawerPane(host, 'page-details', t('页面详情'), [
    people, review.panel, section(t('统计'), stats), section(t('反向链接'), links), tagsSection, aliasesSection, error,
  ], t('详情'))
  panel.classList.add('page-details')
  trigger.setAttribute('aria-expanded', 'true')

  let data = { creator: { name: page.creator, suspended: page.creatorSuspended, hasAvatar: page.creatorHasAvatar }, created: page.created, updated: page.updated }
  let tags = []
  let refreshRequest
  let picker
  let writing = false
  let tagVersion = 0
  let renderedTags
  let aliasesDialog

  function renderStats() {
    const body = editor?.getText({ blockSeparator: '\n' }) ?? page.body ?? ''
    let count = 0
    for (const _ of characters.segment(body.replace(/\n/g, ''))) count++
    stats.replaceChildren(
      row(t('字数'), number.format(pageWordCount(body))), row(t('字符数'), number.format(count)),
      row(t('创建时间'), time(data.created)), row(t('最后更新'), time(data.updated, true)),
    )
  }

  function renderTags() {
    const next = JSON.stringify([data.writable, tags])
    if (next === renderedTags) return
    renderedTags = next
    add.hidden = !data.writable
    if (!data.writable) picker?.close()
    add.lastChild.textContent = tags.length ? t('添加') : t('添加标签')
    pills.replaceChildren(...tags.map(name => e('span', { class: 'page-tag' },
      button(name, () => openTag(name), { class: 'page-tag-name', 'aria-label': t`查看标签 ${name}`, title: name }),
      data.writable ? iconButton('close', t`移除标签 ${name}`, () => changeTag(name, true), { class: 'page-tag-remove' }) : null)))
    tagsSection.hidden = !data.writable && !tags.length
  }

  function render() {
    people.replaceChildren(
      row(t('创建者'), pagePerson(data.creator, page.id, 'creator')),
      row(t('最后更新者'), pagePerson(data.lastUpdatedBy, page.id, 'editor', data.updated)),
    )
    renderStats()
    review.render(data.verification)
    for (const { direction, count, control } of linkRows) {
      const entries = data[direction]
      count.textContent = entries ? number.format(entries.length) : '…'
      control.disabled = !entries
    }
    renderTags()
    aliasesSection.hidden = !data.writable
    if (!data.writable && aliasesDialog?.open) aliasesDialog.close()
  }

  async function refresh() {
    if (!panel.isConnected) return
    review.cancelCandidates()
    refreshRequest?.abort()
    const request = new AbortController()
    refreshRequest = request
    const version = writing ? null : tagVersion
    try {
      const latest = await api(`${path}/details`, { signal: request.signal })
      if (request.signal.aborted || !panel.isConnected) return
      if (latest.userId != null && latest.userId !== verification.userId) {
        data = {}
        tags = []
        render()
        return
      }
      data = latest
      if (!writing && version === tagVersion) tags = latest.tags
      error.hidden = true
      render()
      return latest
    } catch (failure) {
      if (request.signal.aborted || !panel.isConnected) return
      if (failure.status === 401 || failure.status === 404) {
        data = {}
        tags = []
        render()
      }
      error.replaceChildren(failure.message, button(t('重试'), refresh))
      error.hidden = false
    }
  }

  async function changeTag(name, remove = false) {
    if (writing || !data.writable) return false
    writing = true
    tagVersion++
    tagsSection.setAttribute('aria-busy', 'true')
    const focused = remove && pills.contains(document.activeElement) ? document.activeElement : null
    try {
      tags = await api(`${path}/tags`, { method: 'PATCH', body: { name, remove } })
      if (panel.isConnected) {
        const restoreFocus = focused === document.activeElement
        renderTags()
        if (restoreFocus) add.focus({ preventScroll: true })
      }
      return true
    } catch (failure) {
      if (failure.status === 404) void refresh()
      throw failure
    } finally {
      writing = false
      tagsSection.removeAttribute('aria-busy')
    }
  }

  function openPicker() {
    if (picker) {
      picker.close(true)
      return
    }
    picker = showTagPicker({
      trigger: add, path, applied: () => tags, select: changeTag, closed: () => { picker = undefined },
    })
  }

  panel.addEventListener('close', () => {
    review.close()
    picker?.close()
    if (aliasesDialog?.open) aliasesDialog.close()
    refreshRequest?.abort()
    editor?.off('update', renderStats)
    trigger.setAttribute('aria-expanded', 'false')
    if (trigger.isConnected && !host.querySelector('.side-panel[open]')) trigger.focus({ preventScroll: true })
  })
  editor?.on('update', renderStats)
  render()
  void refresh()
  return { panel, refresh }
}

function showSearchAliases(path, title) {
  const request = new AbortController()
  const target = select('aliasTarget', [], { 'aria-label': t('别名对象') })
  const values = e('textarea', { name: 'aliases', rows: 6, spellcheck: 'false', 'aria-describedby': 'search-alias-instructions' })
  const status = e('div', { role: 'status', class: 'page-details-status' }, t('正在读取别名…'))
  const drafts = new Map()
  const edit = form(async () => {
    const file = target.value
    const previous = drafts.get(file)
    const aliases = previous.split(/\r?\n/u).map(value => value.trim()).filter(Boolean)
    const endpoint = file ? `${path}/files/${encodeURIComponent(file)}/aliases` : `${path}/aliases`
    try {
      const saved = await api(endpoint, { method: 'PUT', body: { aliases } })
      if (!modal.open || drafts.get(file) !== previous) return
      drafts.set(file, saved.aliases.join('\n'))
      if (target.value === file) {
        values.value = drafts.get(file)
        status.textContent = t('已保存')
      }
    } catch (error) {
      if (modal.open && target.value === file) status.textContent = error.message
    }
  }, [field(t('页面或附件'), target), field(t('搜索别名'), values),
    e('small', { id: 'search-alias-instructions' }, t('每行一个别名。最多 20 个，每个 100 字符。'))], t('保存别名'))
  edit.hidden = true
  const modal = dialog(t('搜索别名'), [edit, status])
  modal.classList.add('search-alias-dialog')
  modal.addEventListener('close', () => request.abort())
  target.addEventListener('change', () => {
    values.value = drafts.get(target.value)
    status.textContent = ''
  })
  values.addEventListener('input', () => {
    drafts.set(target.value, values.value)
    status.textContent = ''
  })

  async function load() {
    status.textContent = t('正在读取别名…')
    try {
      const { aliases, attachments } = await api(`${path}/aliases`, { signal: request.signal })
      if (!modal.open) return
      drafts.set('', aliases.join('\n'))
      for (const file of attachments) drafts.set(file.id, file.aliases.join('\n'))
      target.setChoices([['', t`页面 · ${title}`], ...attachments.map(file => [file.id, t`附件 · ${file.name}`])])
      values.value = drafts.get('')
      edit.hidden = false
      status.textContent = ''
      values.focus({ preventScroll: true })
    } catch (error) {
      if (!request.signal.aborted && modal.open) status.replaceChildren(error.message, button(t('重试'), load))
    }
  }
  void load()
  return modal
}

function showLinkedPages(data, openPage, pageURL) {
  const groups = [
    [t('传入链接'), data.incoming, t('暂无页面链接到此页')],
    [t('传出链接'), data.outgoing, t('此页暂无指向其他页面的链接')],
  ]
  const modal = dialog(t('反向链接'), groups.map(([label, pages, empty]) =>
    section(t`${label}（${number.format(pages.length)}）`, pages.length ? pages.map(page =>
      e('a', { class: 'linked-page', href: pageURL(page.id), onclick: event => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
        event.preventDefault()
        modal.close()
        run(() => openPage(page.id))
      } }, icon('file'), e('span', {}, e('strong', {}, pageTitle(page.title)), e('small', {}, page.path?.map(pageTitle).join(' / ') || page.spaceName))))
      : e('p', { class: 'linked-page-empty' }, empty))))
  modal.classList.add('linked-pages-dialog')
}

function showTagPicker({ trigger, path, applied, select, closed }) {
  const list = e('div', { id: 'page-tag-options', role: 'listbox', 'aria-label': t('可用标签'), class: 'page-tag-options' })
  const status = e('div', { role: 'status', class: 'page-tag-message', hidden: true })
  const query = input('tag', {
    role: 'combobox', 'aria-label': t('搜索或创建标签'), 'aria-expanded': 'true', 'aria-autocomplete': 'list',
    'aria-controls': list.id, placeholder: t('搜索或创建…'), autocomplete: 'off', spellcheck: 'false', maxlength: 100,
  })
  const panel = e('div', { class: 'page-tag-picker' }, query, list, status)
  let options = []
  let active = 0
  let pending
  let timer
  let busy = false
  const close = openFloatingPanel(panel, trigger.getBoundingClientRect(), {
    trigger, align: 'end', trackSize: true, onClose: () => {
      pending?.abort()
      clearTimeout(timer)
      closed()
    },
  })

  function activate(index, scroll) {
    active = index
    for (const [i, option] of options.entries()) option.node.setAttribute('aria-selected', String(i === index))
    const item = options[index]?.node
    if (item) {
      query.setAttribute('aria-activedescendant', item.id)
      if (scroll) item.scrollIntoView({ block: 'nearest' })
    } else query.removeAttribute('aria-activedescendant')
  }

  function render(names, message) {
    const value = tagKey(query.value)
    const duplicate = applied().some(name => tagKey(name) === value)
    const valid = value && !/[,，\p{Cc}]/u.test(query.value)
    const canCreate = valid && !duplicate && !names.some(name => tagKey(name) === value)
    options = names.map(name => ({ name }))
    if (canCreate && !message) options.push({ name: query.value, preview: value })
    list.replaceChildren(...options.map((item, index) => {
      item.node = button(item.preview ? [icon('plus'), t`创建「${item.preview}」`] : item.name,
        () => choose(item.name), { id: `page-tag-option-${index}`, role: 'option', tabindex: -1,
          onpointermove: () => activate(index, false), onmousedown: event => event.preventDefault() })
      return item.node
    }))
    activate(0, false)
    status.hidden = options.length > 0
    status.textContent = message ?? (duplicate ? t('已添加此标签') : value ? t('标签名称不能包含逗号或控制字符') : t('暂无可用标签'))
  }

  function search(delay = 120) {
    pending?.abort()
    clearTimeout(timer)
    render([], t('正在查找…'))
    timer = setTimeout(async () => {
      const request = new AbortController()
      pending = request
      try {
        const names = await api(`${path}/tags?${new URLSearchParams({ q: query.value })}`, { signal: request.signal })
        if (!request.signal.aborted) render(names.filter(name => !applied().some(tag => tagKey(tag) === tagKey(name))))
      } catch (failure) {
        if (!request.signal.aborted) render([], failure.message)
      }
    }, delay)
  }

  async function choose(name) {
    if (busy) return
    busy = true
    try {
      if (await select(name) && panel.isConnected) {
        query.value = ''
        query.focus({ preventScroll: true })
        search(0)
      }
    } finally {
      busy = false
    }
  }

  query.addEventListener('input', event => { if (!event.isComposing) search() })
  query.addEventListener('compositionend', () => search())
  query.addEventListener('keydown', event => {
    if (event.isComposing) return
    if (event.key === 'Tab') {
      close(true)
      return
    }
    if (!options.length) return
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      activate(Math.max(0, Math.min(options.length - 1, active + (event.key === 'ArrowDown' ? 1 : -1))), true)
    } else if (event.key === 'Enter') {
      event.preventDefault()
      run(() => choose(options[active].name))
    }
  })
  query.focus({ preventScroll: true })
  search(0)
  return { close }
}
