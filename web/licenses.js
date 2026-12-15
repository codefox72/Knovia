import { api, appPath, element as e, input } from './dom.js'
import { select } from './select.js'
import { icon } from './icons.js'
import './licenses.css'

const groups = [
  ['web', '前端组件'], ['go', '服务端'], ['fonts', '字体'],
  ['tools', '开发工具'], ['indirect', '间接依赖'],
]

function link(href, text) {
  return e('a', { href, target: '_blank', rel: 'noopener noreferrer' }, text)
}

function component(item) {
  const attribution = item.copyright || (item.author ? '作者信息 · ' + item.author : '')
  return e('li', {},
    e('div', {},
      e('div', { class: 'component-name' }, link(item.url, item.name), e('small', {}, item.version)),
      attribution ? e('p', {}, attribution) : null,
      item.copyright ? null : e('p', {}, '随包资料未单列版权声明'),
      item.note ? e('p', {}, item.note) : null),
    e('div', { class: 'component-terms' },
      item.license ? e('span', {}, item.license) : null,
      item.file ? link(appPath('/assets/licenses/' + item.file), item.group === 'fonts' ? '字体声明' : '许可原文') : null))
}

export async function showLicenses(host, version) {
  const search = input('component', { type: 'search', 'aria-label': '搜索开源组件', placeholder: '搜索名称、版权人或许可证' })
  const category = select('category', [['', '全部类别'], ...groups], { 'aria-label': '组件类别' })
  const result = e('div')
  const status = e('p', { role: 'status' }, '正在加载组件清单…')
  host.replaceChildren(e('section', { class: 'settings-panel component-list' },
    e('h1', {}, '开源组件'),
    e('p', {}, 'Knovia ' + version + ' · ', link(appPath('/assets/licenses/knovia.txt'), 'Apache-2.0')),
    e('p', {}, '点击名称访问项目。组件和字体的版权声明及随包许可原文可在本地查阅。'),
    e('div', { class: 'component-tools' }, e('label', {}, icon('search'), search), category),
    status, result))
  let entries
  try {
    entries = await api('/assets/licenses/index.json')
  } catch {
    status.textContent = '无法读取组件清单，请刷新页面重试。'
    return
  }
  function update() {
    const query = search.value.trim().toLowerCase()
    const matches = entries.filter(item => (!category.value || category.value === item.group) &&
      [item.name, item.copyright, item.author, item.license, item.version].some(value => value?.toLowerCase().includes(query)))
    status.textContent = matches.length ? '共 ' + matches.length + ' 项' : '没有匹配的组件'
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
