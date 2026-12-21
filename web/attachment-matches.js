import { t } from './i18n.js'

const reasons = {
  excluded: t('文件名符合排除规则'),
  empty: t('未提取到文字'),
  invalid: t('文件损坏或格式无效'),
  unsupported: t('不支持此格式'),
  encoding: t('无法识别编码'),
  encrypted: t('文件已加密'),
  limit: t('超过提取上限'),
  missing: t('无法读取文件'),
  timeout: t('提取超时'),
  pending: t('正在更新索引'),
  failed: t('提取失败'),
}

export const attachmentReason = reason => reasons[reason] || ''

export function matchLocation(match) {
  if (match?.source !== 'attachmentContent') return ''
  if (match.page) return t`第 ${match.page} 页`
  if (match.line) return t`第 ${match.line} 行`
  return [match.heading, t`第 ${match.paragraph} 段`].filter(Boolean).join(' · ')
}
