import { t } from './i18n.js'
import { button, element as e, field } from './dom.js'
import { icon } from './icons.js'
import { select } from './select.js'
import { managePageTemplates } from './page-templates.js'
import { manageTreeTemplates } from './tree-templates.js'

function library(glyph, title, description, open) {
  return button([icon(glyph), e('span', {}, e('strong', {}, title), e('small', {}, description)), icon('chevronRight')],
    open, { class: 'template-library-link', 'aria-label': title, 'aria-haspopup': 'dialog' })
}

export function showTemplateSettings(host, user, spaces, current) {
  const panel = e('section', { class: 'settings-panel template-settings' }, e('h1', {}, t('模板管理')))
  if (spaces.length) {
    const picker = select('space', spaces.map(space => [space.id, space.name]))
    if (spaces.some(space => space.id === current)) picker.value = current
    const target = () => ({ space: Number(picker.value), parent: 0, userId: user.id })
    panel.append(e('section', { class: 'settings-card' },
      field(t('选择空间'), picker),
      library('file', t('管理页面模板'), t('设置单个页面的标题、正文和变量。'), () => managePageTemplates(target())),
      library('folder', t('管理目录模板'), t('设计多级页面结构，绑定已发布的页面模板。'), () => manageTreeTemplates(target(), []))))
  }
  if (user.admin) {
    panel.append(e('section', { class: 'settings-card' }, e('h2', {}, t('工作区')),
      library('home', t('管理空间模板'), t('配置新空间的起始页面和模板库，审核各空间提交的模板副本。'),
        () => manageTreeTemplates({ userId: user.id }, []))))
  }
  host.append(panel)
}
