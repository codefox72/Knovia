import { t } from './i18n.js'
import { api, button, dialog, element as e, input, notice, pageTitle } from './dom.js'
import { icon } from './icons.js'

export function pageWatchAction(path, userId) {
  const label = e('span', {}, t('关注页面'))
  // The menu's state and its action share one read, even on a fast click.
  const current = api(path + '?userId=' + userId)
  void current.then(status => {
    if (!status.inherited && status.watching) label.textContent = t('取消关注')
  }).catch(() => {})
  return button([icon('bell'), label], async () => {
    const status = await current
    if (!status.inherited) {
      // Support servers on the original page-only API during upgrades.
      const { watching } = await api(path, { method: 'PUT', body: { userId, watching: !status.watching } })
      return notice(watching ? t('已关注页面') : t('已取消关注'))
    }
    showWatchScopes(path, status, userId)
  }, { 'aria-haspopup': 'dialog' })
}

function showWatchScopes(path, status, userId) {
  const scopes = [
    ['page', t('仅此页')], ['tree', t('此页及子页')], ['space', t('整个空间')], ['muted', t('静音此页')],
  ]
  const summary = e('p', { role: 'status', class: 'access-hint' })
  const toggles = scopes.map(([key, name]) => {
    const box = input(key, { type: 'checkbox' })
    box.addEventListener('change', () => save(key, box.checked))
    return e('label', { class: 'access-check' }, box, name)
  })
  const modal = dialog(t('关注范围'), e('div', { class: 'access-stack' },
    ...toggles.slice(0, 3), summary, toggles.at(-1),
    e('p', { class: 'access-hint' }, t('每天汇总正式更新。静音仅影响此页，保留原有关注设置。'))))
  render(false)

  function render(removed) {
    for (const label of toggles) {
      const box = label.firstElementChild
      box.checked = status[box.name]
      box.disabled = false
    }
    const sources = status.inherited.map(source => t`目录「${pageTitle(source.title)}」`)
    for (const [key, name] of scopes) if (key !== 'muted' && status[key]) sources.push(name)
    const list = sources.join(t('、'))
    if (status.muted) summary.textContent = sources.length ? t`此页已静音。已保留的关注来源为${list}。` : t('此页已静音')
    else if (!status.watching) summary.textContent = t('未关注此页')
    else summary.textContent = removed ? t`仍通过${list}关注此页。` : t`关注来源为${list}。`
  }

  async function save(scope, watching) {
    for (const label of toggles) label.firstElementChild.disabled = true
    try {
      const body = scope === 'muted' ? { muted: watching } : { scope, watching }
      status = await api(path, { method: 'PUT', body: { userId, ...body } })
      render(!watching && scope !== 'muted')
    } catch (error) {
      render(false)
      if (modal.open) summary.replaceChildren(e('span', { role: 'alert' }, error.message))
    }
  }
}
