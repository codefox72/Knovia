import { t } from './i18n.js'

// Keep the searchable labels, route permissions and sidebar in one place.
// The first tab is also the landing page for its group.
export function settingsCatalog(admin, managesSpaces) {
  const scopes = []
  function scope(id, label) {
    const entries = []
    scopes.push({ id, label, entries })
    return (group, glyph, name, description, tabs, keywords = '') => {
      const pages = typeof tabs === 'string' ? [[tabs, name]] : tabs
      entries.push({ group, glyph, name, description, pages, keywords })
    }
  }

  const personal = scope('personal', t('个人'))
  const account = t('我的账号')
  const preferences = t('使用偏好')
  personal(account, 'person', t('个人资料'), t('更新其他成员看到的姓名、职位、简介和头像。'), 'profile', t('退出登录 导出本地草稿'))
  personal(account, 'key', t('登录与安全'), t('修改登录密码，管理绑定到当前账号的第三方登录方式。'), 'identities', admin ? t('登录方式') : 'GitHub OIDC ' + t('登录方式'))
  personal(account, 'table', t('我的用量'), t('查看各空间的个人存储、今日 AI 用量及合计。'), 'usage', 'Token')
  personal(preferences, 'monitor', t('界面与编辑'), t('调整自己的语言、主题、页面宽度和编辑习惯。'), 'preferences', t('偏好设置'))
  personal(preferences, 'bell', t('通知偏好'), t('选择哪些通知通过邮件或私信接收，管理私信收件账号。'), 'notifications', 'Slack Rocket.Chat Mattermost')
  personal(preferences, 'code', t('API 凭证'), t('为以你身份访问 Knovia 的应用创建或撤销凭证。请妥善保管密钥。'), 'tokens', 'Token')

  if (managesSpaces) {
    const space = scope('space', t('空间'))
    const manage = t('空间管理')
    const content = t('内容与协作')
    space(manage, 'settings', t('基本设置'), t('修改所选空间的名称、页面默认权限，或发起空间删除。'), 'managed', t('空间设置'))
    space(manage, 'person', t('成员与用量'), t('管理空间成员、存储和 AI 配额，审批加入申请或邀请新成员。'),
      [['space-members', t('空间成员')], ['space-requests', t('申请与邀请'), t('加入空间申请 禁止加入')]], 'Token')
    space(manage, 'key', t('权限与分享'), t('设置空间简介、加入方式和站外分享规则，管理自定义权限集合。'), 'space-permissions', t('开放与分享'))
    space(content, 'file', t('页面与目录模板'), t('维护本空间的单页内容和多级目录模板，发布后供有创建权限的成员使用。'), 'space-templates', t('模板管理'))
    space(content, 'comment', t('AI 问答'), t('决定是否允许本空间使用 AI，查看今日用量和空间上限。'), [['space-ai', t('AI 问答')], ['space-embeddings', t('文档向量化')]], 'Token Embeddings')
    space(content, 'search', t('全文检索'), t('查看本空间的附件提取进度和排除规则，重试暂时失败的提取任务。'), 'space-attachment-index', t('索引 可读文本'))
    space(content, 'bell', t('群推送'), t('选择推送的页面和频道。优先使用本空间频道，留空时依次使用工作区默认频道和 Webhook 自带频道。'), 'space-hooks', 'Slack Mattermost Rocket.Chat')
    space(t('记录'), 'clock', t('空间审计'), t('按时间、操作和对象筛选本空间的管理与页面记录。'), 'space-audit', 'CSV')
  }

  if (admin) {
    const workspace = scope('workspace', t('工作区'))
    const access = t('组织与访问')
    const services = t('服务与集成')
    const data = t('数据与审计')
    workspace(access, 'settings', t('通用设置'), t('设置工作区默认语言，决定哪些成员可以创建空间。'), 'system', t('系统设置'))
    workspace(access, 'person', t('成员与用户组'), t('邀请和管理工作区成员，维护用户组，审批新账号的注册申请。'),
      [['members', t('成员'), t('邀请成员')], ['groups', t('用户组')], ['signups', t('注册申请'), t('审批注册申请')]])
    workspace(access, 'folder', t('空间与模板'), t('查看所有空间的用量，管理新建空间的模板、删除申请和回收站。'),
      [['spaces', t('全部空间'), t('空间统计')], ['templates', t('空间模板'), t('审核模板副本')], ['space-deletions', t('删除与回收站'), t('空间删除申请')]])
    workspace(access, 'key', t('登录与注册'), t('配置第三方登录，设置邮箱注册范围和审批要求。'),
      [['providers', t('身份提供方'), 'OIDC OpenID Connect GitHub OAuth SSO'], ['registration', t('注册规则'), t('自行注册 邮箱域名')]])
    workspace(services, 'mail', t('邮件与 Webhook'), t('设置工作区发信服务，管理可用于私信和群推送的连接及授权范围。'),
      [['mail', t('邮件服务'), 'SMTP TLS STARTTLS'], ['webhooks', 'Webhook', 'Mattermost Slack Rocket.Chat ' + t('群推送 私信 频道')]])
    workspace(services, 'comment', t('AI 与检索'), t('管理问答与向量化服务、使用额度和附件检索范围。'),
      [['ai', t('AI 服务'), 'Token Embeddings ' + t('文档向量化') + ' ' + t('模型 每日调用上限')], ['attachment-index', t('附件全文检索'), t('索引 可读文本')]])
    workspace(services, 'code', t('开放 API'), t('决定工作区成员能否创建个人 API 凭证。'), 'api-access', 'Token')
    workspace(data, 'table', t('存储与配额'), t('查看成员与空间占用，设置工作区默认配额和单独上限。'), 'storage', t('存储管理'))
    workspace(data, 'clock', t('快照与备份'), t('版本快照用于恢复单页历史。自动备份按计划保存整套数据，即使内容没有变化也会执行。'),
      [['snapshots', t('版本快照'), t('快照设置')], ['backups', t('自动备份'), t('备份目录')]])
    workspace(data, 'list', t('操作审计'), t('查询和导出工作区级操作记录。页面操作请在对应空间的审计中查看。'), 'audit', 'CSV')
  }
  const about = { name: t('关于 Knovia'), glyph: 'info', description: t('查看当前版本、GitHub 仓库和开源组件的许可信息。'), pages: [['licenses', t('开源组件')]] }
  return { scopes, about }
}
