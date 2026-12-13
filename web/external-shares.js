import { api, appPath, button, dialog, element as e, field, form, htmlView, input, notice } from './dom.js'
import { renderBlocks } from './editor.js'
import './external-shares.css'

const sharePath = (token, page = 0) => appPath('/share/' + encodeURIComponent(token) + (page ? '/' + page : ''))
const shareURL = token => new URL(sharePath(token), location.origin).href
const managerPath = (space, record) => `/api/spaces/${space}/shares/${record.id}`

async function copyLink(token) {
  const url = shareURL(token)
  try {
    await navigator.clipboard.writeText(url)
    notice('分享链接已复制')
  } catch {
    const box = input('url', { readonly: true, value: url, 'aria-label': '分享地址' })
    dialog('复制分享链接', box)
    box.select()
  }
}

async function confirmRevoke(space, recordID, after) {
  const { shares } = await api(`/api/spaces/${space}/shares`)
  const record = shares.find(item => item.id === recordID)
  if (!record) {
    await after()
    notice('这条分享已取消')
    return
  }
  const modal = dialog('取消站外分享', [
    e('p', {}, `取消 ${record.creatorName} 对「${record.title}」的分享？这条链接及其章节地址将立即失效。`),
    e('div', { class: 'actions end-actions' }, button('返回', () => modal.close()), button('确认取消分享', async () => {
      await api(managerPath(space, record), { method: 'DELETE' })
      modal.close()
      await after()
      notice('分享已取消')
    }, { class: 'primary' })),
  ])
}

export async function managePageShare(page) {
  const box = e('div', { class: 'page-share-settings' }, '正在读取分享设置…')
  const modal = dialog('页面分享', box)
  if (page.restricted || !page.writable) {
    box.textContent = page.restricted ? '此页面或其上级页面设置了访问限制，无法生成站外分享链接。' : '需要此页面的编辑权限才能生成站外分享链接。'
    return
  }
  const path = `/api/pages/${page.id}/share`
  function show(record) {
    if (!modal.open) return
    const descendants = input('descendants', { type: 'checkbox', checked: record?.descendants, 'aria-describedby': 'share-children-help' })
    const indexable = input('indexable', { type: 'checkbox', checked: record?.indexable })
    const settings = form(async values => {
      const result = await api(path, { method: 'PUT', body: { id: record?.id, descendants: !!values.descendants, indexable: !!values.indexable } })
      show(result.share)
      notice(record ? '分享设置已保存' : '分享链接已生成')
    }, [
      field('包含当前和以后新增的子页面', descendants),
      e('small', { id: 'share-children-help' }, '开启后，新增或移入的子页面也会自动分享。受限页面不会公开。'),
      field('允许搜索引擎索引', indexable),
    ], record ? '保存分享设置' : '生成分享链接')
    box.replaceChildren(e('p', {}, '持有链接的人无需登录，即可查看最新正式内容。'), settings)
    if (!record) return
    const actions = e('div', { class: 'actions' })
    if (record.token && !record.paused) {
      const url = shareURL(record.token)
      box.append(input('address', { value: url, readonly: true, 'aria-label': '分享地址' }))
      actions.append(button('复制链接', () => copyLink(record.token)), e('a', { href: url, target: '_blank', rel: 'noopener' }, '打开公开页'))
    }
    actions.append(button('取消分享', () => confirmRevoke(page.space, record.id, () => show(null))))
    box.append(actions)
  }
  try { show((await api(path)).share) } catch (error) { box.textContent = error.message }
}

export function spaceShares(space) {
  const box = e('section', { class: 'overview-list space-shares', 'aria-label': '站外分享' })
  const list = e('div', { class: 'space-share-list' })
  box.append(e('h2', {}, '站外分享'), list)
  async function refresh() {
    try {
      const { shares } = await api(`/api/spaces/${space.id}/shares`)
      if (!shares.length) { list.replaceChildren(e('p', {}, '暂无站外分享')); return }
      list.replaceChildren(...shares.map(record => {
        const details = [record.creatorName, record.descendants ? '包含子页面' : '仅本页',
          new Date(record.created * 1000).toLocaleString('zh-CN')]
        if (record.paused) details.push('已暂停')
        const row = e('article', { class: 'space-share-row' }, e('div', {},
          e('strong', {}, record.title), e('small', {}, details.join(' · '))))
        if (record.token && !record.paused) row.append(button('复制链接', () => copyLink(record.token)))
        row.append(button('取消分享', () => confirmRevoke(space.id, record.id, refresh)))
        return row
      }))
    } catch (error) { list.replaceChildren(e('p', {}, error.message), button('重试', refresh)) }
  }
  void refresh()
  return box
}

function watermark(name) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  const text = document.createElementNS(ns, 'text')
  const width = Math.max(260, Math.min(650, (name.length + 6) * 16))
  svg.setAttribute('width', String(width))
  svg.setAttribute('height', '154')
  text.setAttribute('x', '12')
  text.setAttribute('y', '110')
  text.setAttribute('transform', 'rotate(-20 20 105)')
  text.setAttribute('font-size', '16')
  text.setAttribute('font-family', 'sans-serif')
  text.setAttribute('fill', '#777')
  text.textContent = `分享者：${name}`
  svg.append(text)
  const layer = e('div', { class: 'share-watermark', 'aria-hidden': 'true' })
  layer.style.backgroundImage = 'url("data:image/svg+xml,' + encodeURIComponent(new XMLSerializer().serializeToString(svg)) + '")'
  return layer
}

function chapterTree(token, root, current, chapters) {
  const list = e('ul')
  const branches = new Map(chapters.map(chapter => [chapter.id, e('ul')]))
  for (const chapter of chapters) {
    const href = sharePath(token, chapter.id === root ? 0 : chapter.id)
    const target = chapter.id === root ? list : branches.get(chapter.parent)
    target?.append(e('li', {}, e('a', { href, 'aria-current': chapter.id === current ? 'page' : null }, chapter.title), branches.get(chapter.id)))
  }
  return e('nav', { class: 'share-chapters', 'aria-label': '章节目录' }, e('h2', {}, '章节目录'), list)
}

export async function openPublicPage(host, path, brand) {
  const match = /^\/share\/([\w-]+)(?:\/(\d+))?\/?$/.exec(path)
  const unavailable = () => {
    document.title = '分享不可用 · Knovia'
    host.replaceChildren(e('main', { class: 'public-document' }, brand(), e('h1', {}, '此分享链接已失效或页面不可访问')))
  }
  if (!match) { unavailable(); return }
  const [, token, chapter] = match
  try {
    const { page, chapters, rootId, creatorName, descendants } = await api('/api/public/' + token + (chapter ? '/' + chapter : ''))
    const body = htmlView(page.html, { scopedURLs: true })
    renderBlocks(body)
    const parent = page.id !== rootId && page.parent ? e('a', {
      class: 'share-up', href: sharePath(token, page.parent === rootId ? 0 : page.parent),
    }, '返回上级页面') : null
    const documentBody = e('article', { class: 'public-document' }, brand(), parent, e('h1', {}, page.title),
      e('p', { class: 'share-byline' }, `分享者：${creatorName}`), body)
    host.replaceChildren(e('main', { class: 'public-reading' }, descendants ? chapterTree(token, rootId, page.id, chapters) : null,
      documentBody, watermark(creatorName)))
    document.title = `${page.title} · Knovia`
  } catch { unavailable() }
}
