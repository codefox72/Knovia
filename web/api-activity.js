import { t } from './i18n.js'

export const apiActions = {
  'api.spaces': t('API 空间列表'), 'api.search': t('API 搜索'), 'api.page': t('API 阅读页面'), 'api.export': t('API 导出 Markdown'),
  'api.file': t('API 文件下载'), 'api.request': t('API 请求'),
  'api.createPage': t('API 新建页面'), 'api.update': t('API 更新页面'),
  'api.draft': t('API 审阅草稿'), 'api.upload': t('API 上传附件'),
}

const writeErrors = {
  409: t('请求与当前状态冲突'),
  412: t('页面版本已变化'),
  413: t('超过大小或配额限制'),
  422: t('无法用纯文本无损替换'),
  428: t('缺少页面版本条件'),
  503: t('上传服务繁忙'),
  507: t('可用存储空间不足'),
}

export function apiFailureDetail(detail) {
  const [action, status] = detail.split(' ')
  return [apiActions[action], writeErrors[status], detail].filter(Boolean).join(' · ')
}
