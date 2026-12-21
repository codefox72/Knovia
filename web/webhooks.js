import { button, element as e } from './dom.js'
import { t } from './i18n.js'
import { configurationActions, editConnection, webhookPlatforms } from './connection-editor.js'
import { showGroupHooks } from './group-hooks.js'
import { showMattermost } from './mattermost.js'

export async function showWebhooks(host, route) {
  const legacy = { 'group-hooks': 'group', integrations: 'direct' }[route]
  let filter = legacy || 'all'
  const expanded = new Set()
  const sources = new Map()
  const filters = e('div', { class: 'connection-filters' })
  const empty = e('div', { class: 'settings-card connection-empty', hidden: true })
  const groups = e('div')
  const direct = e('div')
  const panel = e('section', { class: 'settings-panel webhook-settings', 'aria-label': 'Webhook' },
    e('div', { class: 'workspace-settings-heading' }, e('h1', {}, 'Webhook'),
      button(t('新增 Webhook'), () => editConnection(filter === 'direct' ? 'direct' : 'group', reload, null, { sources }), { class: 'primary' })),
    e('p', {}, t('支持通用 HTTPS、飞书、Mattermost、Slack 和 Rocket.Chat。每条连接单独测试和授权。')),
    filters, empty, groups, direct)
  host.append(panel)
  const options = { all: t('全部'), group: t('群推送'), direct: t('个人私信') }
  for (const [kind, label] of Object.entries(options)) {
    filters.append(button(label, () => { filter = kind; update() }, { 'data-filter': kind }))
  }
  const heading = e('h2')
  filters.after(heading)
  function update() {
    for (const tab of filters.children) tab.setAttribute('aria-pressed', String(tab.dataset.filter === filter))
    groups.hidden = filter === 'direct'
    direct.hidden = filter === 'group'
    heading.hidden = filter === 'all'
    heading.textContent = filter === 'group' ? t('群推送授权') : t('私信授权')
    empty.hidden = [groups, direct].some(node => !node.hidden && node.querySelector('.settings-card, [role=alert]:not(:empty)'))
    empty.replaceChildren(e('strong', {}, filter === 'all' ? t('尚未添加 Webhook。') : t('此分类暂无连接。')),
      e('p', {}, t('选择“新增 Webhook”添加连接。Mattermost、Slack 和 Rocket.Chat 支持群推送和个人私信。')))
  }
  async function reload(kind, key) {
    if (!host.isConnected) return
    if (key) {
      expanded.add(key)
      if (filter !== 'all') filter = kind
    }
    empty.hidden = true
    sources.clear()
    groups.replaceChildren()
    direct.replaceChildren()
    await Promise.all([showGroupHooks(groups, null, null, manager), showMattermost(direct, true, manager)])
    update()
    if (key) panel.querySelector('[data-connection="' + CSS.escape(key) + '"]')?.scrollIntoView({ block: 'nearest' })
  }
  const manager = {
    update,
    card(kind, item, details, status) {
      const name = item.name || item.destination
      if (['mattermost', 'rocketchat'].includes(item.platform) && item.configVersion) {
        sources.set(item.key, { kind, platform: item.platform, version: item.configVersion, label: [name, item.host, item.key].join(' · ') })
      }
      const caption = item.enabled ? t('已启用') : t('未启用') + ' · ' + (item.tested ? t('测试通过') : t('待测试'))
      const body = e('details', { class: 'connection-details', open: expanded.has(item.key) || legacy === kind },
        e('summary', {}, t('测试与授权')), details)
      body.addEventListener('toggle', () => {
        if (body.open) expanded.add(item.key)
        else expanded.delete(item.key)
      })
      return e('section', { class: 'settings-card', 'aria-label': name, 'data-connection': item.key },
        e('div', { class: 'connection-heading' }, e('h2', {}, name), e('span', { 'data-active': item.enabled }, caption)),
        e('p', {}, [webhookPlatforms[item.platform], options[kind], item.host, item.key].join(' · ')),
        kind === 'group' && ['mattermost', 'rocketchat'].includes(item.platform)
          ? e('p', {}, item.defaultChannel ? t('工作区默认频道') + ' · #' + item.defaultChannel : t('使用 Webhook 自带频道')) : null,
        status,
        e('div', { class: 'connection-actions' }, configurationActions(kind, item, reload, sources)), body)
    },
  }
  await reload()
}
