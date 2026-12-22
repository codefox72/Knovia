import { t } from './i18n.js'
import { api, appPath, element as e, input } from './dom.js'
import { select } from './select.js'
import { icon } from './icons.js'
import './licenses.css'

const groups = [
  ['web', t('前端组件')], ['go', t('服务端')], ['fonts', t('字体')],
  ['tools', t('开发工具')], ['indirect', t('间接依赖')],
]

function link(href, text) {
  return e('a', { href, target: '_blank', rel: 'noopener noreferrer' }, text)
}

function component(item) {
  const attribution = item.copyright || (item.author ? t('作者信息 · ') + item.author : '')
  return e('li', {},
    e('div', {},
      e('div', { class: 'component-name' }, link(item.url, item.name), e('small', {}, item.version)),
      attribution ? e('p', {}, attribution) : null,
      item.copyright ? null : e('p', {}, t('随包资料未单列版权声明')),
      item.note ? e('p', {}, t(item.note)) : null),
    e('div', { class: 'component-terms' },
      item.license ? e('span', {}, item.license) : null,
      item.file ? link(appPath('/assets/licenses/' + item.file), item.group === 'fonts' ? t('字体声明') : t('许可原文')) : null))
}

export async function showLicenses(host, version) {
  const search = input('component', { type: 'search', 'aria-label': t('搜索开源组件'), placeholder: t('搜索名称、版权人或许可证') })
  const category = select('category', [['', t('全部类别')], ...groups], { 'aria-label': t('组件类别') })
  const result = e('div')
  const status = e('p', { role: 'status' }, t('正在加载组件清单…'))
  host.replaceChildren(e('section', { class: 'settings-panel component-list' },
    e('h1', {}, t('开源组件')),
    e('p', { class: 'component-project' },
      e('span', {}, 'Knovia ' + version + ' · ', link(appPath('/assets/licenses/knovia.txt'), 'Apache-2.0')),
      link('https://github.com/codefox72/Knovia', [t('GitHub 仓库'), e('span', { 'aria-hidden': 'true' }, '↗')])),
    e('p', {}, t('点击名称访问项目。组件和字体的版权声明及随包许可原文可在本地查阅。')),
    e('div', { class: 'component-tools' }, e('label', {}, icon('search'), search), category),
    status, result))
  let entries
  try {
    entries = await api('/assets/licenses/index.json')
  } catch {
    status.textContent = t('无法读取组件清单，请刷新页面重试。')
    return
  }
  function update() {
    const query = search.value.trim().toLowerCase()
    const matches = entries.filter(item => (!category.value || category.value === item.group) &&
      [item.name, item.copyright, item.author, item.license, item.version].some(value => value?.toLowerCase().includes(query)))
    status.textContent = matches.length ? t`共 ${matches.length} 项` : t('没有匹配的组件')
    result.replaceChildren()
    for (const [id, title] of groups) {
      const rows = matches.filter(item => item.group === id)
      if (!rows.length) continue
      const list = e('ul', { 'aria-label': title }, rows.map(component))
      const heading = e('h2', {}, title, e('small', {}, rows.length))
      if (id === 'indirect' && !query && !category.value) {
        result.append(e('details', {}, e('summary', {}, heading), list))
      } else result.append(heading, list)
    }
  }
  search.addEventListener('input', update)
  category.addEventListener('change', update)
  update()
}
