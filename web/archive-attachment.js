import { t, locale } from './i18n.js'
import { api, element as e } from './dom.js'
import { icon } from './icons.js'

// Some older ZIP writers store local-encoding names without a Unicode field.
const cp437 = 'ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■ '

function entryPath(entry) {
  if (!entry.rawName) return entry.name || ''
  const bytes = Uint8Array.from(atob(entry.rawName), char => char.charCodeAt(0))
  try {
    return new TextDecoder('gb18030', { fatal: true }).decode(bytes)
  } catch {
    return Array.from(bytes, byte => byte < 128 ? String.fromCharCode(byte) : cp437[byte - 128]).join('')
  }
}

export async function archiveAttachmentPreview(file, signal, fileSize) {
  const format = file.name.split('.').at(-1).toUpperCase()
  const entries = await api(`/api/files/${file.id}/archive`, { signal })
  const root = { folders: new Map(), files: [] }
  let folderCount = 0
  let fileCount = 0
  for (const entry of entries) {
    const path = entryPath(entry).replaceAll('\\', '/')
    const parts = path.split('/').filter(part => part && part !== '.')
    if (!parts.length) continue
    const name = entry.directory || path.endsWith('/') ? null : parts.pop()
    let parent = root
    for (const part of parts) {
      if (!parent.folders.has(part)) {
        // Implicit folders can far outnumber the records in the archive.
        if (++folderCount > 20000) throw new Error(t`${format} 目录过大，无法在线预览。可下载原文件查看。`)
        parent.folders.set(part, { name: part, folders: new Map(), files: [] })
      }
      parent = parent.folders.get(part)
    }
    if (name != null) {
      parent.files.push({ name, size: entry.unknownSize ? null : entry.size })
      fileCount++
    }
  }
  if (!folderCount && !fileCount) return e('p', { class: 'preview-status' }, t`这个 ${format} 压缩包是空的。`)

  const collator = new Intl.Collator(locale, { numeric: true })
  const byName = (a, b) => collator.compare(a.name, b.name)
  function children(folder, depth) {
    const list = e('ul', { class: 'archive-list' })
    list.style.setProperty('--archive-depth', Math.min(depth, 6))
    for (const child of [...folder.folders.values()].sort(byName)) {
      const label = e('span', { class: 'archive-name', dir: 'auto' }, child.name)
      const count = child.folders.size + child.files.length
      const summary = e('summary', { class: 'archive-row' }, icon('chevronRight'), icon('folder'), label,
        e('small', {}, count ? t`${count} 项` : t('空文件夹')))
      const details = e('details', {}, summary)
      // Build child rows the first time the user expands the folder.
      details.addEventListener('toggle', () => {
        if (details.open && details.childElementCount === 1 && count) details.append(children(child, depth + 1))
      })
      list.append(e('li', {}, details))
    }
    for (const child of folder.files.sort(byName)) {
      list.append(e('li', { class: 'archive-row archive-file' }, icon('file'),
        e('span', { class: 'archive-name', dir: 'auto' }, child.name), e('small', {}, child.size == null ? t('大小未知') : fileSize(child))))
    }
    return list
  }
  return e('section', { class: 'archive-scroll', tabindex: 0, 'aria-label': t`${format} 文件结构` },
    e('div', { class: 'archive-directory' }, e('header', {}, e('h3', {}, t('文件结构')),
      e('span', {}, t`${folderCount} 个文件夹 · ${fileCount} 个文件`)), children(root, 0)))
}
