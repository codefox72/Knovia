import { t } from './i18n.js'
import { button, element as e } from './dom.js'
import { icon } from './icons.js'
import { pendingMarker } from './settings-pending.js'
import { managePageTemplates } from './page-templates.js'
import { manageTreeTemplates } from './tree-templates.js'

function library(glyph, title, description, open) {
  return button([icon(glyph), e('span', {}, e('strong', {}, title), e('small', {}, description)), icon('chevronRight')],
    open, { class: 'template-library-link', 'aria-label': title, 'aria-haspopup': 'dialog' })
}

export function showTemplateSettings(host, user, space, submission) {
  const panel = e('section', { class: 'settings-panel template-settings' })
  host.append(panel)
  const target = { space: space?.id, parent: 0, userId: user.id }
  if (space) {
    panel.append(e('section', { class: 'settings-card' },
      library('file', t('管理页面模板'), t('设置单个页面的标题、正文和变量。'), () => managePageTemplates(target)),
      library('folder', t('管理目录模板'), t('设计多级页面结构，绑定已发布的页面模板。'), () => manageTreeTemplates(target, []))))
  } else if (user.admin) {
    const review = id => manageTreeTemplates({ ...target, review: id }, [])
    const pending = library('check', t('审核模板副本'), t('审核各空间提交的副本。审核通过后仍需加入空间模板并发布。'), () => review(true))
    pending.insertBefore(pendingMarker(['templates'], true), pending.lastChild)
    panel.append(e('section', { class: 'settings-card' },
      library('home', t('管理空间模板'), t('配置新空间的起始页面和模板库，审核各空间提交的模板副本。'),
        () => manageTreeTemplates(target, [])), pending))
    if (submission) review(submission)
  }
}
