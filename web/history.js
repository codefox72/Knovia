import { t, locale } from './i18n.js'
import './history.css'
import { copyVersionLink, editHistoryLabel, labelSummary } from './history-labels.js'
import { showAttachments } from './attachments.js'
import { canonicalLanguage, codeLanguages } from './code-highlight.js'
import { button, dialog, element as e, personName, personNames, pageTitle } from './dom.js'
import { select } from './select.js'

const date = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' })
const segmenter = typeof Intl.Segmenter === 'function' ? new Intl.Segmenter() : null
const blockElements = new Set([
  'ADDRESS', 'ARTICLE', 'ASIDE', 'BLOCKQUOTE', 'CAPTION', 'DD', 'DIV', 'DL', 'DT', 'FIGCAPTION', 'FIGURE',
  'FOOTER', 'H1', 'H2', 'H3', 'H4', 'H5', 'H6', 'HEADER', 'HR', 'LI', 'MAIN', 'OL', 'P',
  'PRE', 'SECTION', 'TABLE', 'TD', 'TH', 'TR', 'UL',
])

function versionText({ html, body }) {
  if (!html) return (body || '').replace(/\r\n?/g, '\n')
  const template = e('template')
  // The template stays inert while reading text from the saved HTML.
  template.innerHTML = html
  const pieces = []
  function boundary() {
    if (pieces.length && !pieces.at(-1).endsWith('\n')) pieces.push('\n')
  }
  function visit(node, preserveWhitespace) {
    if (node.nodeType === Node.TEXT_NODE) {
      const text = node.nodeValue
      if (text && (preserveWhitespace || !/^\s*\n\s*$/.test(text))) pieces.push(text)
      return
    }
    if (node.nodeType !== Node.ELEMENT_NODE || node.matches('script,style,template,[hidden]')) return
    if (node.tagName === 'BR') { pieces.push('\n'); return }
    const block = blockElements.has(node.tagName)
    if (block) boundary()
    for (const child of node.childNodes) visit(child, preserveWhitespace || node.tagName === 'PRE')
    if (block) boundary()
  }
  for (const node of template.content.childNodes) visit(node, false)
  return pieces.join('').replace(/\n$/, '')
}

function append(parts, kind, text) {
  if (!text) return
  const last = parts.at(-1)
  if (last?.kind === kind) last.text += text
  else parts.push({ kind, text })
}

function backtrack(before, after, trace) {
  const parts = []
  let x = before.length
  let y = after.length
  for (let depth = trace.length - 1; depth > 0; depth--) {
    const frontier = trace[depth]
    const diagonal = x - y
    const index = diagonal + depth + 1
    const insert = diagonal === -depth || (diagonal !== depth && frontier[index - 1] < frontier[index + 1])
    const previousX = frontier[index + (insert ? 1 : -1)]
    const previousY = previousX - diagonal + (insert ? -1 : 1)
    const matchStart = previousX + (insert ? 0 : 1)
    if (x > matchStart) parts.push({ kind: 'equal', tokens: before.slice(matchStart, x) })
    parts.push(insert ? { kind: 'ins', tokens: [after[previousY]] } : { kind: 'del', tokens: [before[previousX]] })
    x = previousX
    y = previousY
  }
  if (x) parts.push({ kind: 'equal', tokens: before.slice(0, x) })
  return parts.reverse()
}

// Myers diff with a bounded edit distance and number of comparison steps.
function shortestEdits(before, after, maxDepth, budget) {
  const depthLimit = Math.min(maxDepth, before.length + after.length)
  if (Math.abs(before.length - after.length) > depthLimit) return null
  const offset = depthLimit + 1
  const frontier = new Int32Array(offset * 2 + 1)
  const trace = []
  for (let depth = 0; depth <= depthLimit; depth++) {
    trace.push(frontier.slice(offset - depth - 1, offset + depth + 2))
    for (let diagonal = -depth; diagonal <= depth; diagonal += 2) {
      if (--budget.steps < 0) return null
      const index = offset + diagonal
      const insert = diagonal === -depth || (diagonal !== depth && frontier[index - 1] < frontier[index + 1])
      let x = insert ? frontier[index + 1] : frontier[index - 1] + 1
      let y = x - diagonal
      while (x < before.length && y < after.length && before[x] === after[y]) {
        if (--budget.steps < 0) return null
        x++
        y++
      }
      frontier[index] = x
      if (x >= before.length && y >= after.length) return backtrack(before, after, trace)
    }
  }
  return null
}

function sequenceDiff(before, after, maxDepth, budget) {
  let start = 0
  let left = before.length
  let right = after.length
  while (start < left && start < right && before[start] === after[start]) start++
  while (left > start && right > start && before[left - 1] === after[right - 1]) { left--; right-- }

  const parts = []
  if (start) parts.push({ kind: 'equal', tokens: before.slice(0, start) })
  const removed = before.slice(start, left)
  const inserted = after.slice(start, right)
  const edits = removed.length && inserted.length ? shortestEdits(removed, inserted, maxDepth, budget) : null
  if (edits) parts.push(...edits)
  else {
    if (removed.length) parts.push({ kind: 'del', tokens: removed })
    if (inserted.length) parts.push({ kind: 'ins', tokens: inserted })
  }
  if (left < before.length) parts.push({ kind: 'equal', tokens: before.slice(left) })
  return parts
}

function tokenDiff(before, after, maxDepth, budget) {
  const parts = []
  for (const { kind, tokens } of sequenceDiff(before, after, maxDepth, budget)) append(parts, kind, tokens.join(''))
  return parts
}

function textDiff(before, after) {
  if (before === after) return [{ kind: 'equal', text: before }]
  if (before.length + after.length > 2_000_000) return [{ kind: 'del', text: before }, { kind: 'ins', text: after }]

  const lines = text => text.match(/[^\n]*\n|[^\n]+/g) || []
  const graphemes = text => segmenter ? Array.from(segmenter.segment(text), item => item.segment) : Array.from(text)
  const budget = { steps: 450_000 }
  let characters = 40_000
  const parts = []
  let removed = ''
  let inserted = ''
  function flush() {
    if (removed && inserted && budget.steps > 0 && removed.length + inserted.length <= characters) {
      characters -= removed.length + inserted.length
      for (const { kind, text } of tokenDiff(graphemes(removed), graphemes(inserted), 160, budget)) append(parts, kind, text)
    } else {
      append(parts, 'del', removed)
      append(parts, 'ins', inserted)
    }
    removed = inserted = ''
  }
  for (const { kind, text } of tokenDiff(lines(before), lines(after), 256, budget)) {
    if (kind === 'equal') {
      flush()
      append(parts, kind, text)
    } else if (kind === 'del') removed += text
    else inserted += text
  }
  flush()
  return parts
}

function diffSection(label, before, after, changes) {
  const content = e('div', { class: 'history-text' })
  const parts = textDiff(before, after)
  let change
  for (const [index, { kind, text }] of parts.entries()) {
    if (kind === 'equal') {
      // Keep nearby edits on the same line together, including both halves of replacements.
      if (change && index < parts.length - 1 && text.length <= 48 && !text.includes('\n')) change.append(text)
      else {
        content.append(text)
        change = null
      }
    } else {
      if (!change) {
        change = e('span', { class: 'history-change' })
        changes.push([change])
        content.append(change)
      }
      change.append(e(kind, {}, text))
    }
  }
  return e('section', { class: 'history-diff-section' }, e('h4', {}, label), content)
}

export function renderReviewDiff(before, after) {
  const fragment = document.createDocumentFragment()
  const changes = []
  const from = versionText(before)
  const to = versionText(after)
  if (before.title !== after.title) fragment.append(diffSection(t('标题'), before.title ?? '', after.title ?? '', changes))
  if (from !== to) fragment.append(diffSection(t('正文', 'history'), from, to, changes))
  if (!fragment.childNodes.length) fragment.append(e('p', { class: 'history-unchanged' }, t('文字相同。')))
  return fragment
}

function contentBlocks(root) {
  return Array.from(root.childNodes).filter(node =>
    node.nodeType === Node.ELEMENT_NODE || (node.nodeType === Node.TEXT_NODE && node.nodeValue.trim()))
}

function formattedPane(version, preview) {
  const title = e('h4', {}, pageTitle(version.title))
  const body = preview(version)
  const label = description(version)
  const section = e('section', { 'aria-label': label, tabindex: 0 },
    e('div', { class: 'history-format-heading' }, e('p', {}, label), title,
      button(t('附件'), () => showAttachments({ html: version.html }))), body)
  if (!version.html) {
    return { section, title, rawTitle: version.title, body, blocks: version.body ? [body] : [], keys: version.body ? [`body:${version.body}`] : [] }
  }

  // Read saved markup in an inert document before view-only transforms such as highlighting or live embeds.
  const saved = e('template').content.ownerDocument.createElement('div')
  saved.innerHTML = version.html
  const keys = contentBlocks(saved).map(node => node.outerHTML ?? `text:${node.nodeValue}`)
  return { section, title, rawTitle: version.title, body, blocks: contentBlocks(body), keys }
}

function markFormatBlock(node, side) {
  if (node.nodeType === Node.TEXT_NODE) {
    const span = e('span')
    node.replaceWith(span)
    span.append(node)
    node = span
  }
  node.classList.add('history-format-change', `history-format-${side}`)
  for (const code of node.querySelectorAll('pre > code')) {
    const language = [...code.classList].find(name => name.startsWith('language-'))?.slice(9)
    const label = codeLanguages.find(([value]) => value === canonicalLanguage(language))?.[1] || language
    code.parentElement.before(e('span', { class: 'history-format-language' }, label))
  }
  return node
}

function formatChanges(beforePane, afterPane) {
  const changes = []
  if (beforePane.rawTitle !== afterPane.rawTitle) {
    changes.push([markFormatBlock(beforePane.title, 'before'), markFormatBlock(afterPane.title, 'after')])
  }
  if ([beforePane, afterPane].some(({ blocks, keys }) => blocks.length !== keys.length)) {
    // A renderer that restructures its top-level nodes can still mark the body as a whole.
    if (beforePane.keys.length !== afterPane.keys.length || beforePane.keys.some((key, index) => key !== afterPane.keys[index])) {
      changes.push([
        beforePane.keys.length ? markFormatBlock(beforePane.body, 'before') : null,
        afterPane.keys.length ? markFormatBlock(afterPane.body, 'after') : null,
      ])
    }
    return changes
  }
  let left = 0
  let right = 0
  let removed = []
  let inserted = []
  function flush() {
    for (let i = 0; i < Math.max(removed.length, inserted.length); i++) changes.push([removed[i], inserted[i]])
    removed = []
    inserted = []
  }
  for (const { kind, tokens } of sequenceDiff(beforePane.keys, afterPane.keys, 256, { steps: 450_000 })) {
    if (kind === 'equal') {
      flush()
      left += tokens.length
      right += tokens.length
    } else {
      for (let index = 0; index < tokens.length; index++) {
        if (kind === 'del') removed.push(markFormatBlock(beforePane.blocks[left++], 'before'))
        else inserted.push(markFormatBlock(afterPane.blocks[right++], 'after'))
      }
    }
  }
  flush()
  return changes
}

function changeArrow(direction) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns, 'svg')
  const path = document.createElementNS(ns, 'path')
  for (const [name, value] of Object.entries({
    viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', 'stroke-width': 1.7,
    'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true', focusable: 'false',
  })) svg.setAttribute(name, value)
  path.setAttribute('d', direction === 'up' ? 'M12 19V5m-5 5 5-5 5 5' : 'M12 5v14m-5-5 5 5 5-5')
  svg.append(path)
  return svg
}

const description = version => version.id ? t`版本 ${version.revision} · ${date.format(version.created * 1000)}` : t('当前版本')

function editingAttribution(intervals) {
  const editors = new Map()
  const recordedAuthors = new Map()
  const identity = person => JSON.stringify([person.name, !!person.suspended])
  let complete = true
  for (const version of intervals) {
    for (const person of version.editors ?? []) editors.set(person.id, person)
    if (!version.editorsComplete) {
      complete = false
      if (version.author?.name) recordedAuthors.set(identity(version.author), version.author)
    }
  }
  const names = [...editors.values()].sort((a, b) => a.id - b.id)
  for (const person of names) recordedAuthors.delete(identity(person))
  return { names, recordedAuthors: [...recordedAuthors.values()], complete }
}

function attributionRows({ names, recordedAuthors, complete }, label) {
  const rows = []
  if (names.length) rows.push(e('p', {}, e('strong', {}, label), ' ', personNames(names)))
  if (recordedAuthors.length) rows.push(e('p', {}, e('strong', {}, t('旧版本记录人')), ' ', personNames(recordedAuthors)))
  if (!complete) {
    rows.push(e('p', {}, names.length ? t('部分编辑缺少记录，无法确认每处改动的编辑者。') : t('此范围缺少编辑者记录，无法确认每处改动的编辑者。')))
  } else if (names.length > 1) {
    rows.push(e('p', {}, t('这些成员参与了此版本范围的编辑，具体改动无法逐处归属。')))
  } else if (!names.length) {
    rows.push(e('p', {}, t('此范围没有可用的编辑者记录。')))
  }
  return rows
}

export async function showVersionHistory({ page, current, currentSnapshot, versions, olderLabels, currentEditors, currentEditorsComplete, renderContent, onRestore, onLabel, onOpenVersion, initialFrom, initialTo, version }) {
  const snapshots = (versions ?? []).map(item => ({
    id: item.ID, revision: item.Revision, created: item.Created, author: { name: item.Author, suspended: item.authorSuspended },
    title: item.Title ?? '', html: item.HTML ?? '', body: item.Body ?? '',
    editors: item.Editors, editorsComplete: item.EditorsComplete,
    label: item.label, latest: item.latest, referenced: item.referenced,
  }))
  const latest = {
    title: current.title ?? '', html: current.html ?? '', body: current.body ?? '',
    editors: currentEditors, editorsComplete: currentEditorsComplete,
  }
  let modal
  const error = e('p', { class: 'history-error', role: 'alert', hidden: true })
  let request = 0
  async function openVersion(id) {
    const sequence = ++request
    const active = () => sequence === request && modal.open && modal.isConnected
    if (!active()) return
    try {
      if (await onOpenVersion(id, active)) modal.close()
    } catch (failure) {
      if (!active()) return
      error.textContent = failure.message
      error.hidden = false
    }
  }
  const saveCurrent = onLabel && !version && !initialTo && !currentSnapshot
    ? button(t('保存当前正式版并命名'), () => {
      request++
      editHistoryLabel({ current, onLabel, onSaved: ({ id }) => openVersion(id) })
    }, { class: 'history-save-current' }) : null
  if (!snapshots.length) {
    const attribution = editingAttribution([latest])
    modal = dialog(t('版本历史'), e('div', {}, e('p', {}, t('暂无历史版本可对照。')), saveCurrent, error,
      attribution.names.length ? e('div', { class: 'history-attribution' }, attributionRows(attribution, t('当前参与编辑者'))) : null))
    return modal
  }

  const firstTarget = snapshots.findIndex(version => version.id === initialTo)
  const initialRange = firstTarget >= 0 && snapshots.slice(firstTarget + 1).some(version => version.id === initialFrom)
  let selected = initialRange ? firstTarget : 0
  let mode = 'text'
  const changes = []
  let activeChange = -1
  let formattedChanges = []
  const narrowLayout = matchMedia('(max-width: 720px)')
  const versionList = e('ol', {})
  const heading = e('h3', {})
  const attribution = e('div', { class: 'history-attribution', 'aria-live': 'polite', hidden: true })
  const compare = select('compare', [])
  const modes = e('div', { class: 'history-modes', role: 'group', 'aria-label': t('对照方式') },
    button(t('文字差异'), () => { mode = 'text'; render() }),
    button(t('格式对照'), () => { mode = 'format'; render() }))
  const attachments = button(t('附件'), () => showAttachments({ html: snapshots[selected].html }))
  const position = e('span', { class: 'history-change-position', role: 'status' })
  const previousChange = button(changeArrow('up'), () => jumpChange(-1), { 'aria-label': t('上一个差异'), title: t('上一个差异') })
  const nextChange = button(changeArrow('down'), () => jumpChange(1), { 'aria-label': t('下一个差异'), title: t('下一个差异') })
  const changeNav = e('div', { class: 'history-change-nav', role: 'group', 'aria-label': t('定位差异'), hidden: true },
    position, previousChange, nextChange)
  const view = e('div', { class: 'history-view', tabindex: 0, role: 'region', 'aria-label': t('版本内容') })
  const summary = e('div', { class: 'history-summary', 'aria-live': 'polite' })
  const status = e('small', { 'aria-live': 'polite' })
  const copy = page.id && !page.deleted ? button(t('复制版本链接'), () => copyVersionLink(page, snapshots[selected], status),
    { title: t('站内版本链接仍需历史查看权限。') }) : null
  const edit = onLabel ? button('', () => {
    request++
    const snapshot = snapshots[selected]
    editHistoryLabel({ snapshot, current, onLabel, onSaved: ({ label }) => {
      snapshot.label = label
      rows[selected].replaceChildren(...rowContent(snapshot))
      renderLabel(snapshot)
    } })
  }) : null
  function renderLabel(snapshot) {
    summary.replaceChildren(...labelSummary(snapshot))
    if (edit) edit.textContent = snapshot.label?.name || snapshot.label?.retained ? t('编辑版本信息') : t('命名')
    status.textContent = ''
  }
  const restore = page.writable && !page.deleted && onRestore ? button(t('恢复这个版本'), async () => {
    restore.disabled = true
    error.hidden = true
    try {
      if (await onRestore(snapshots[selected].id) === false) return
      modal.close()
    } catch (failure) {
      error.textContent = failure.message || t('恢复版本失败')
      error.hidden = false
    } finally {
      restore.disabled = false
    }
  }, { class: 'primary' }) : null

  const rowContent = version => [
    e('strong', {}, t`版本 ${version.revision}`),
    version.label?.name ? e('span', { class: 'history-label', title: version.label.name }, version.label.name) : null,
    e('time', { datetime: new Date(version.created * 1000).toISOString() }, date.format(version.created * 1000)),
    e('span', {}, personName(version.author)),
  ].filter(Boolean)
  const rows = snapshots.map((version, index) => button(rowContent(version), () => {
    request++
    selected = index
    updateTargets(compare.value)
    render()
  }))
  versionList.append(...rows.map(row => e('li', {}, row)))

  for (const item of olderLabels || []) {
    versionList.append(e('li', {}, button([
      e('strong', {}, t`版本 ${item.Revision}`),
      e('span', { class: 'history-label', title: item.Name }, item.Name || t('长期保留')),
    ], () => openVersion(item.ID))))
  }
  modal = dialog(t('版本历史'), e('div', { class: 'history-layout' },
    e('aside', { class: 'history-index', 'aria-label': t('历史版本列表') }, e('h3', {}, t('历史版本')), saveCurrent, versionList),
    e('section', { class: 'history-detail', 'aria-label': t('所选版本') },
      e('div', { class: 'history-toolbar' }, heading, summary,
        e('div', { class: 'history-controls' }, e('label', {}, e('span', {}, t('比较版本')), compare), modes, attachments, changeNav), attribution),
      view,
      copy || edit || restore ? e('footer', { class: 'history-footer' }, error, status, copy, edit, restore) : null)))
  modal.classList.add('history-dialog')
  compare.addEventListener('change', render)
  narrowLayout.addEventListener('change', resetFormatNavigation)
  modal.addEventListener('close', () => narrowLayout.removeEventListener('change', resetFormatNavigation), { once: true })
  updateTargets(version ? 'preview' : initialRange ? String(initialFrom) : 'current')
  render()
  return modal

  function updateTargets(previous) {
    const options = [
      ...(initialRange ? [] : [['current', t('当前版本')]]),
      ...snapshots.slice(selected + 1).map(version => [String(version.id), description(version)]),
      ['preview', t('预览所选版本')]]
    compare.setChoices(options, options.some(([key]) => key === previous) ? previous : options[0][0])
  }

  function preview(version) {
    return version.html ? renderContent(version.html) : e('div', { class: 'history-text' }, version.body || t('正文为空'))
  }

  function showAttribution(intervals, hasChanges, highlights) {
    const details = editingAttribution(intervals)
    attribution.hidden = !hasChanges && !details.names.length
    if (attribution.hidden) return
    const modifier = hasChanges && details.complete && details.names.length === 1 ? details.names[0].name : ''
    attribution.replaceChildren(...attributionRows(details, modifier ? t('修改者') : t('参与编辑者')))
    if (modifier) {
      for (const group of highlights) {
        for (const node of group) if (node && !node.hasAttribute('title')) node.title = t`修改者 ${modifier}`
      }
    }
  }

  function updateChangeNav() {
    changeNav.hidden = !changes.length
    previousChange.setAttribute('aria-disabled', String(activeChange <= 0))
    nextChange.setAttribute('aria-disabled', String(activeChange >= changes.length - 1))
    position.textContent = activeChange < 0 ? t`共 ${changes.length} 处差异` : t`差异 ${activeChange + 1} / ${changes.length}`
  }

  function resetFormatNavigation() {
    if (mode !== 'format' || modes.hidden) return
    for (const node of changes[activeChange] || []) node.removeAttribute('aria-current')
    activeChange = -1
    changes.length = 0
    if (narrowLayout.matches) {
      // When the versions are stacked, visit each pane in reading order.
      for (const side of [0, 1]) {
        for (const pair of formattedChanges) if (pair[side]) changes.push([pair[side]])
      }
    } else {
      for (const pair of formattedChanges) changes.push(pair.filter(Boolean))
    }
    updateChangeNav()
  }

  function jumpChange(offset) {
    const target = changes[activeChange + offset]
    if (!target) return
    for (const node of changes[activeChange] || []) node.removeAttribute('aria-current')
    activeChange += offset
    for (const node of target) {
      node.setAttribute('aria-current', 'true')
      const scroller = mode === 'format' && !narrowLayout.matches ? node.closest('.history-formatted > section') : view
      const firstLine = node.getClientRects()[0]
      if (firstLine) {
        const center = scroller.getBoundingClientRect().top + scroller.clientHeight / 2
        scroller.scrollTop += firstLine.top + Math.min(firstLine.height, 32) / 2 - center
      }
    }
    updateChangeNav()
  }

  function render() {
    changes.length = 0
    activeChange = -1
    formattedChanges = []
    changeNav.hidden = true
    attribution.hidden = true
    const chosen = snapshots[selected]
    heading.textContent = heading.title = pageTitle(chosen.title)
    renderLabel(chosen)
    for (const [index, row] of rows.entries()) row.setAttribute('aria-pressed', String(index === selected))
    modes.hidden = compare.value === 'preview'
    attachments.hidden = mode === 'format' && !modes.hidden
    modes.children[0].setAttribute('aria-pressed', String(mode === 'text'))
    modes.children[1].setAttribute('aria-pressed', String(mode === 'format'))
    view.classList.toggle('history-format-view', mode === 'format' && !modes.hidden)
    view.scrollTop = 0

    if (modes.hidden) { view.replaceChildren(preview(chosen)); return }
    const towardCurrent = compare.value === 'current'
    const baselineIndex = towardCurrent ? selected : snapshots.findIndex(version => version.id === Number(compare.value))
    const [before, after] = towardCurrent ? [chosen, latest] : [snapshots[baselineIndex], chosen]
    // Attribution belongs to the interval ending at each included version, so exclude the baseline.
    const intervals = towardCurrent ? [...snapshots.slice(0, selected), latest] : snapshots.slice(selected, baselineIndex)
    if (mode === 'format') {
      const beforePane = formattedPane(before, preview)
      const afterPane = formattedPane(after, preview)
      formattedChanges = formatChanges(beforePane, afterPane)
      view.replaceChildren(
        formattedChanges.length ? e('p', { class: 'history-key history-format-key' },
          e('span', { class: 'history-format-before' }, t('旧版变更')), e('span', { class: 'history-format-after' }, t('新版变更')))
          : e('p', { class: 'history-unchanged' }, t('两个版本的格式和内容相同。')),
        e('div', { class: 'history-formatted' }, beforePane.section, afterPane.section))
      showAttribution(intervals, formattedChanges.length > 0, formattedChanges)
      resetFormatNavigation()
      return
    }

    const previousText = versionText(before)
    const nextText = versionText(after)
    const changedTitle = before.title !== after.title
    const changedText = previousText !== nextText
    view.replaceChildren(...[
      e('p', { class: 'history-direction' }, t('从 '), e('strong', {}, description(before)), t(' 到 '), e('strong', {}, description(after))),
      changedTitle || changedText ? e('p', { class: 'history-key' },
        e('span', { class: 'history-deleted' }, t('删除')), e('span', { class: 'history-inserted' }, t('新增')))
        : e('p', { class: 'history-unchanged' }, before.html === after.html ? t('两个版本的内容相同。') : t('文字相同，可切换到格式对照查看排版和附件。')),
      changedTitle ? diffSection(t('标题'), before.title, after.title, changes) : null,
      changedText ? diffSection(t('正文', 'history'), previousText, nextText, changes) : null,
    ].filter(Boolean))
    showAttribution(intervals, changedTitle || changedText || before.html !== after.html, changes)
    updateChangeNav()
  }
}
