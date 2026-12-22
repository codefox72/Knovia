import { t, locale } from './i18n.js'
import { appPath, button, element as e, input, notice, pageTitle } from './dom.js'
import { select } from './select.js'
import { expired, expiryLabel, expiryPicker, shareSnapshot } from './share-expiry.js'
import { stalePreview, visitorPreview } from './share-preview.js'
import { passwordPicker } from './share-password.js'
import { refreshShareBadge } from './page-share-badge.js'

const states = {
  pending: t('等待答复'), approved: t('已同意'), declined: t('已拒绝'), withdrawn: t('已撤回'),
  changed: t('正式版本已变化'), missing: t('文件缺失或无权下载'),
}

function chooseVersions(candidates) {
  const items = new Map()
  const list = e('ul', { class: 'share-page-list fixed-chapters' })
  for (const { id, title: rawTitle, parent, versions } of candidates) {
    const title = pageTitle(rawTitle)
    const box = parent ? input('chapter', { type: 'checkbox', value: id }) : null
    const picker = versions?.length ? select('version' + id,
      [['0', t('当前正式版本')], ...versions.map(v => [v.id, t`版本 ${v.revision} · ${v.name}`])],
      { 'aria-label': t`《${title}》的版本` }) : null
    const depth = parent ? items.get(parent).depth + 1 : 0
    const node = { box, picker, parent, depth }
    items.set(id, node)
    const row = e('li', {}, e('label', { class: 'share-page-choice' }, box, e('strong', {}, title)), picker || e('small', {}, t('当前正式版本')))
    row.style.paddingInlineStart = Math.min(depth, 4) * 12 + 'px'
    if (box) box.addEventListener('change', () => {
      if (box.checked) {
        for (let ancestor = items.get(parent); ancestor?.box; ancestor = items.get(ancestor.parent)) ancestor.box.checked = true
      } else {
        for (const child of items.values()) {
          if (items.get(child.parent)?.box && !items.get(child.parent).box.checked) child.box.checked = false
        }
      }
    })
    list.append(row)
  }
  function read() {
    const pages = []
    const versions = {}
    for (const [id, node] of items) {
      if (node.box && !node.box.checked) continue
      if (node.box) pages.push(id)
      const history = Number(node.picker?.value)
      if (history) versions[id] = history
    }
    return { pages, versions }
  }
  return { list, read }
}

function manifest(data, remove) {
  const { share, chapters, bytes } = data
  const list = e('ol', { class: 'share-page-list fixed-chapters' })
  const titles = new Map(chapters.map(p => [p.id, pageTitle(p.title)]))
  for (const p of chapters) {
    const version = t`版本 ${p.revision} · ${'#' + p.historyId}`
    list.append(e('li', {},
      e('div', { class: 'share-page-info' }, e('strong', {}, pageTitle(p.title)),
        p.parent ? e('small', {}, t`上级「${titles.get(p.parent)}」`) : null,
        e('small', {}, p.canHistory ? e('a', { href: appPath(`/?page=${p.id}&version=${p.historyId}`), target: '_blank', rel: 'noopener' }, version) : version),
        p.state === 'changed' && !p.named ? e('small', {}, t`正式版本 ${p.currentRevision}`) : null,
        e('small', {}, [p.author, states[p.state]].filter(Boolean).join(' · ')),
        p.files?.length ? e('small', {}, p.files.map(file => file.name).join(t('、'))) : null),
      p.parent && share.prepared ? button(t('移除此分支'), () => remove(p.id)) : null))
  }
  return [e('p', { class: 'share-help' }, t`保留占用 ${bytes.toLocaleString(locale)} 字节，共用文件只计一次。`), list]
}

export async function fixedShareEditor({ box, page, settings, sources, timers, back, revoke, reload, show, initial }) {
  const path = `/api/pages/${page.id}/delivery`
  const body = e('div', { class: 'share-form-body' }, ...sources, e('h3', {}, t('固定版本分享')))
  const footer = e('footer', { class: 'share-footer' })
  const error = e('div', { class: 'share-error', role: 'alert', hidden: true })
  const editor = e('div', { class: 'page-share-form' }, body, footer)
  box.replaceChildren(editor)
  let preview
  function failed(failure) {
    if (stalePreview(failure)) preview?.invalidate()
    error.hidden = false
    error.replaceChildren(e('span', {}, failure.message), button(t('重新加载'), reload))
    body.append(error)
    error.scrollIntoView({ block: 'nearest' })
  }
  async function save(options, updateSettings = false) {
    if (editor.inert) return
    editor.inert = true
    try {
      const result = updateSettings
        ? await shareSnapshot(`/api/pages/${page.id}/share`, { method: 'PUT', body: options })
        : await shareSnapshot(path, { method: 'POST', body: options })
      if (!editor.isConnected) return
      show({ ...settings, ...result }, true, '', updateSettings ? null : result)
      if (options.action === 'publish') {
        void refreshShareBadge()
        notice(t('分享链接已生成'))
      }
    } catch (failure) { failed(failure) } finally { editor.inert = false }
  }
  const current = settings.share
  footer.append(current ? button(t('取消分享'), revoke, { class: 'share-revoke' }) : button(t('返回'), back, { class: 'share-cancel' }))
  if (expired(current, settings.now)) {
    body.append(e('p', { class: 'share-reset' }, t('链接已到期。请先取消分享，再生成新清单。')))
    return
  }
  try {
    const data = initial || await shareSnapshot(path)
    if (!editor.isConnected) return
    const { share } = data
    if (share?.id !== current?.id || share?.accessGeneration !== current?.accessGeneration || share?.expiresAt !== current?.expiresAt || share?.prepared !== current?.prepared) {
      return reload()
    }
    const policy = settings.sharePolicy
    let picker
    body.append(e('p', { class: 'share-help' }, t('锁定正式版本、章节顺序和附件。后续修改和新增章节不会加入。其他作者需逐版同意。')))
    if (share) {
      const action = { id: share.id, confirmation: data.confirmation }
      body.append(e('p', { class: 'share-help' }, expiryLabel(share.expiresAt), share.passwordProtected ? ' · ' + t('需要访问密码') : ''),
        ...manifest(data, id => save({ ...action, action: 'remove', pages: [id] })))
      if (share.prepared) {
        if (data.policyBlocked) body.append(e('p', { class: 'share-reset' }, t('空间规则已变化。请取消分享，再按新规则设置期限与密码并生成清单。')))
        else if (!data.ready) body.append(e('p', { class: 'share-reset' }, t('发布前需获全部授权并备齐文件。可移除受影响分支，或取消后重新选择版本。')))
        if (!data.policyBlocked && data.chapters.some(p => p.state === 'changed' && !p.named)) {
          body.append(button(t('使用最新版本并重新邀请受影响的作者'), () => save({ ...action, action: 'refresh' })))
        }
        const publish = button(t('确认发布'), () => save({ ...action, action: 'publish' }), { class: 'primary', disabled: true })
        if (data.ready) {
          preview = visitorPreview(page, ready => { publish.disabled = !ready }, timers)
          body.append(preview.node)
          preview.update(action)
        }
        footer.append(button(t('刷新清单'), reload), publish)
        return
      }
    } else {
      picker = chooseVersions(data.candidates)
      body.append(picker.list, e('p', { class: 'share-help' }, t('生成清单后会向相关作者发送邀请，确认发布前无法公开访问。')))
    }
    const expiry = expiryPicker(share, data.now, policy?.maxDays)
    const password = passwordPicker(share, policy?.requirePassword)
    body.append(expiry.node, password.node)
    const submit = button(share ? t('保存更改') : t('生成交付清单'), () => {
      const deadline = expiry.read()
      const protection = password.read()
      if (!deadline.valid || !protection.valid) return
      const options = { ...deadline.options, ...protection.options, expectedPolicyRevision: policy?.revision }
      if (share) return save({ ...options, id: share.id, expectedExpiresAt: share.expiresAt }, true)
      return save({ ...options, action: 'prepare', expectedAbsent: true, ...picker.read() })
    }, { class: 'primary' })
    function update() {
      const deadline = expiry.read()
      const protection = password.read()
      submit.disabled = !deadline.valid || !protection.valid || (!!share && !deadline.changed && !protection.changed)
    }
    editor.addEventListener('input', update)
    editor.addEventListener('change', update)
    footer.append(submit)
    update()
  } catch (failure) { failed(failure) }
}
