import { t } from './i18n.js'
import { api, button, dialog, element as e, field, form, iconButton, input, watchStatus, pageTitle } from './dom.js'
import { icon } from './icons.js'
import { select } from './select.js'
import './space-shortcuts.css'

const heading = t('空间快捷入口')
const manage = t('管理快捷入口')
const unavailable = error => [401, 403, 404].includes(error.status)

function externalHost(raw) {
  try {
    const url = new URL(raw)
    if (/^https?:\/\//i.test(raw) && !/[\\\s]/.test(raw) && !url.username && !url.password) return url.host
  } catch {}
  return ''
}

// Poll only the visible dashboard. Never retain a previous account's section.
watchStatus(async () => document.querySelector('.overview-home > .space-shortcuts')?.refresh?.(), 30000)

export function spaceShortcuts(space, visit, userId) {
  const path = `/api/spaces/${space.id}/shortcuts`
  const section = e('section', { class: 'space-shortcuts', 'aria-label': heading, hidden: true })
  let current, modal, sequence = 0, expanded = false

  function clear() {
    current = null
    modal?.close()
    section.hidden = true
    section.replaceChildren()
  }

  async function open(id) {
    try {
      await visit(id)
    } finally {
      if (section.isConnected) await section.refresh()
    }
  }

  function link(item) {
    const label = e('span', {}, pageTitle(item.title))
    return e('li', {}, item.pageId
      ? button([icon('file'), label], () => open(item.pageId), { title: pageTitle(item.title) })
      : e('a', { href: item.url, target: '_blank', rel: 'noopener noreferrer', title: item.url },
        icon('link'), e('span', {}, label, e('small', { dir: 'ltr' }, externalHost(item.url)))))
  }

  function render() {
    const visible = current.items.filter(item => !item.broken && (item.pageId || externalHost(item.url)))
    const canManage = space.manageable && current.manageable
    if (!visible.length && !canManage) return clear()
    const list = e('ul')
    const toggle = button('', () => { expanded = !expanded; draw() })
    function draw() {
      toggle.setAttribute('aria-expanded', String(expanded))
      toggle.textContent = expanded ? t('收起') : t('展开')
      list.replaceChildren(...(expanded ? visible : visible.slice(0, 6)).map(link))
    }
    draw()
    section.replaceChildren(e('div', { class: 'actions' },
      visible.length ? e('h2', {}, heading) : null,
      canManage && current.items.some(item => item.broken) ? e('small', {}, t('有失效入口，请修复或移除。')) : null,
      canManage ? button([icon('settings'), manage], edit, { class: 'has-icon', 'aria-haspopup': 'dialog' }) : null,
      visible.length > 6 ? toggle : null))
    if (visible.length) section.append(list)
    section.hidden = false
  }

  async function save(revision, items) {
    const request = ++sequence
    try {
      const result = await api(path, { method: 'PUT', body: { userId, revision, items } })
      if (!section.isConnected) return
      if (request !== sequence) return section.refresh()
      current = result
      render()
    } catch (error) {
      if (unavailable(error)) return clear()
      if (error.status === 409) void section.refresh()
      throw error
    }
  }

  function edit() {
    modal = shortcutEditor(space, current, save, section.refresh)
  }

  section.refresh = async () => {
    const request = ++sequence
    try {
      const result = await api(path)
      if (!section.isConnected || request !== sequence) return
      if (result.userId !== userId) return clear()
      if (JSON.stringify(result) === JSON.stringify(current)) {
        if (modal?.open) await modal.refreshChoices?.()
        return
      }
      // Changed targets may no longer be visible. Discard both the copied
      // labels and the picker before publishing the new snapshot.
      if (modal?.open) modal.close()
      current = result
      render()
    } catch (error) {
      if (!section.isConnected || request !== sequence) return
      clear()
      if (!unavailable(error)) {
        section.hidden = false
        section.append(e('span', { role: 'alert' }, t('无法加载快捷入口。')), button(t('重试'), section.refresh))
      }
    }
  }
  void section.refresh()
  return section
}

function shortcutEditor(space, { revision, items: initial }, save, refresh) {
  const items = [...initial]
  const body = e('div', { class: 'shortcut-editor' })
  const modal = dialog(manage, body)
  let choices
  modal.refreshChoices = async () => {
    if (!choices && !items.some(item => item.pageId && !item.broken && !initial.includes(item))) return
    const updated = await api(`/api/pages?space=${space.id}`)
    if (!modal.open) return
    const labels = updated.map(page => [page.id, page.title])
    const current = new Map(labels)
    if ((choices && JSON.stringify(labels) !== choices) ||
        items.some(item => item.pageId && !item.broken && current.get(item.pageId) !== (item.title ?? ''))) modal.close()
  }
  const cancel = button(t('取消'), () => modal.close())
  const error = e('p', { role: 'alert' })
  const submit = button(t('保存'), async () => {
    body.inert = true
    try {
      await save(revision, items.map(item => item.pageId ? { pageId: item.pageId } : item))
      modal.close()
    } catch (failure) {
      error.textContent = failure.message
    } finally {
      body.inert = false
    }
  }, { class: 'primary' })
  let dragging

  function move(from, to, control) {
    if (from === undefined || from === to) return
    items.splice(to, 0, items.splice(from, 1)[0])
    render(to, control)
  }

  function row(item, index) {
    const name = item.broken ? t('失效入口') : pageTitle(item.title)
    const detail = item.pageId ? '#' + item.pageId : externalHost(item.url)
    return e('li', {
      draggable: 'true', 'aria-label': name + ' · ' + detail,
      ondragstart: event => {
        dragging = index
        event.dataTransfer.setData('text/plain', String(index))
        event.dataTransfer.effectAllowed = 'move'
      },
      ondragover: event => {
        if (dragging === undefined) return
        event.preventDefault()
        event.currentTarget.classList.add('drop')
      },
      ondragleave: event => event.currentTarget.classList.remove('drop'),
      ondrop: event => { event.preventDefault(); move(dragging, index); dragging = undefined },
      ondragend: () => { dragging = undefined },
    }, icon('move'), e('span', {}, e('span', {}, name), e('small', {}, detail)),
    iconButton('chevron', t('上移'), () => move(index, index - 1, 0), { disabled: !index }),
    iconButton('chevron', t('下移'), () => move(index, index + 1, 1), { disabled: index === items.length - 1 }),
    iconButton('settings', t('编辑'), () => change(!!item.url, index)),
    iconButton('trash', t('移除'), () => { items.splice(index, 1); render(Math.min(index, items.length - 1), 3) }))
  }

  function render(index, control = 2) {
    choices = undefined
    error.textContent = ''
    const list = e('ol', {}, items.map(row))
    const addPage = button([icon('plus'), t('添加页面链接')], () => change(false), { class: 'has-icon', disabled: items.length >= 50 })
    const addURL = button([icon('plus'), t('添加网页链接')], () => change(true), { class: 'has-icon', disabled: items.length >= 50 })
    body.replaceChildren(e('p', {}, t('默认显示前 6 个可用入口，可拖动或用箭头按钮排序。')),
      list, items.length >= 50 ? e('p', {}, t('最多可添加 50 个快捷入口。')) : e('div', { class: 'actions' }, addPage, addURL),
      error, e('div', { class: 'actions end-actions' }, cancel, submit))
    if (index !== undefined) {
      const buttons = list.children[index]?.querySelectorAll('button')
      const target = buttons?.[control]
      const selected = target?.disabled ? buttons[2] : target || addPage
      selected.focus()
    }
  }

  async function change(web, index = items.length) {
    const item = items[index]
    const back = button(t('返回'), () => render(item ? index : -1))
    const fields = []
    const invalid = e('p', { role: 'alert' })
    let pages, picker
    if (web) {
      fields.push(field(t('名称'), input('title', { value: item?.title, maxlength: 120, required: true })),
        field(t('链接地址'), input('url', { type: 'url', value: item?.url, placeholder: 'https://', maxlength: 4096, required: true })))
    } else {
      body.replaceChildren(e('p', { role: 'status' }, t('正在加载…')), back)
      try {
        pages = await api(`/api/pages?space=${space.id}`)
        await refresh()
      } catch (failure) {
        if (unavailable(failure)) return modal.close()
        if (back.isConnected) body.replaceChildren(e('p', { role: 'alert' }, failure.message),
          button(t('重试'), () => change(web, index)), back)
        return
      }
      if (!modal.open || !back.isConnected) return
      if (!pages.length) return body.replaceChildren(e('p', {}, t('暂时没有可查看的页面')), back)
      picker = select('pageId', pages.map(page => [page.id, pageTitle(page.title) + ' · #' + page.id]))
      if (item && !item.broken) {
        if (!pages.some(page => page.id === item.pageId)) return modal.close()
        picker.value = item.pageId
      }
      choices = JSON.stringify(pages.map(page => [page.id, page.title]))
      fields.push(field(t('页面链接'), picker))
    }
    const editor = form(values => {
      if (web) {
        if (!values.title.trim() || !externalHost(values.url)) {
          invalid.textContent = t('请填写名称和不含登录信息的 HTTP 或 HTTPS 网址')
          return
        }
        items[index] = { title: values.title.trim(), url: values.url }
      } else {
        const page = pages.find(page => page.id === Number(values.pageId))
        if (!page) return modal.close()
        items[index] = { pageId: page.id, title: page.title }
      }
      render(index)
    }, [...fields, invalid], item ? t('完成') : t('添加'))
    editor.append(e('div', { class: 'actions end-actions' }, back, editor.querySelector('[type=submit]')))
    body.replaceChildren(editor)
    const first = picker || editor.elements.title
    first.focus()
  }
  render()
  return modal
}
