# 用开放 API 读取和更新空间内容

[English](api.en.md) · [部署指南](deployment.md) · [接口定义](../public/assets/openapi.json)

可以通过 API 把已发布的文档接入内部检索或值班机器人。一个凭证属于签发它的成员。先挑选所需空间，再选择允许的操作。成员失去页面权限时，凭证也会失去这部分访问权。若成员重新获得相应授权，仍在有效期内且未撤销的凭证也会恢复这部分访问权。要永久停用某份凭证，请撤销它。

## 启用和签发

1. 工作区管理员打开「设置 → 工作区 → 开放 API」。默认关闭。确认使用范围后启用。可参阅[工作区开关](images/api-settings.png)。
2. 成员打开[「设置 → 个人 → API 凭证」](images/api-credentials.png)，选择[「新建凭证」](images/api-issue.png)。例如，为值班机器人填入用途“值班手册目录”，只选值班空间，保持默认的只读权限。需要搜索附件名、搜索附件正文或下载文件时，勾选「搜索与下载附件」。
3. 选择本地到期时间，默认 30 天。每人最多持有 10 个有效凭证，每个凭证最多选 30 个空间。最长有效期 365 天。
4. 点击「创建凭证」，在[一次性结果页](images/api-result.png)选择「复制凭证」，保存到调用程序的密钥管理工具后点击「已保存，返回列表」。请勿写入文档、源代码、网址和日志。离开当前页或切到其他标签页后，完整值会隐藏。此后可查看辨识前缀、用途、到期及上次使用时间。

## 调用

使用部署的完整根网址，包括反向代理路径前缀。例如，站点位于 `https://docs.example.org/wiki/` 时，接口根路径为 `https://docs.example.org/wiki/api/v1/`。程序通过 HTTPS 在请求头中发送 `Authorization: Bearer <凭证>`。接口独立于浏览器登录和第三方登录。

下面的 Node.js 示例在获授权的第一个空间中搜索“交接”，再读取第一个匹配页面。预先由运行环境注入 `KNOVIA_SITE` 和 `KNOVIA_TOKEN`。示例禁用重定向，错误只输出状态码和请求编号。

```js
const base = new URL(process.env.KNOVIA_SITE)
if (base.protocol !== 'https:' || !process.env.KNOVIA_TOKEN) throw Error('请配置 HTTPS 站点和 API 凭证')
if (!base.pathname.endsWith('/')) base.pathname += '/'
async function get(path) {
  const response = await fetch(new URL('api/v1/' + path, base), {
    headers: { Authorization: 'Bearer ' + process.env.KNOVIA_TOKEN },
    redirect: 'error'
  })
  if (!response.ok) throw Error([response.status, response.headers.get('x-request-id')].join(' '))
  return response.json()
}
const { spaces } = await get('spaces')
if (spaces.length) {
  const query = new URLSearchParams({ space: spaces[0].id, q: '交接' })
  const { results } = await get('search?' + query)
  if (results.length) {
    const page = await get('pages/' + results[0].id)
    console.log(page.id, page.title)
  }
}
```

| GET 路径 | 结果 | 使用条件 |
| --- | --- | --- |
| `spaces` | 空间编号与名称 | 仅返回授权且当前仍属于的空间 |
| `search?space=1&q=交接` | 命中列表和下一页游标 | 支持按目录、类型、时间筛选。附件名及文本还须下载权 |
| `pages/42` | 正式页标题、版本、更新时间和正文 | 凭证与持有人均须能阅读。审阅中的改动待正式发布后出现 |
| `pages/42?format=markdown` | Markdown 导出 | 需要导出权。`body` 供阅读使用，省略自动引用和内部文件地址 |
| `files/<文件编号>` | 原始文件 | 额外要求下载权，按文件及当前可用来源复核 |

用实际编号替换表中的示例。搜索时每页最多 30 项。响应中如有 `nextCursor`，下一次保留查询和筛选条件，增加 `cursor` 参数。每一页都会重新检查可见范围。可传多个 `space` 限定空间。未指定时查询凭证所选的可访问空间。上述接口仅提供读取。服务的 `assets/openapi.json` 随版本发布。

## 授权程序新建或修改页面

例如，值班机器人每天创建一份交接记录，交接结束后填写结果。新建凭证时只选择值班空间，在[写入操作](images/api-write-scopes.png)中勾选「新建纯文本页面」和「更新纯文本页面」。原有只读凭证即使轮换也不会获得写入权。每次请求都要同时满足凭证范围和成员当前权限。

| 权限 | 接口 | 使用条件 |
| --- | --- | --- |
| `create` | `POST pages` | 提供 `space`、`title` 和可选的 `parent`、`body`。上级为 0 表示根目录。须有目标位置的创建权，并发送 `Idempotency-Key` |
| `update` | `PUT pages/42` | 提供完整的纯文本 `body`。改标题时另传 `title`，需有修改属性的权限。使用普通 JSON 读取时返回的 `ETag` |
| `draft` | `POST pages/42/drafts` | 按审阅流程创建、保存或提交草稿。需要正式页的 `ETag`，保存和提交还要检查草稿修订号 |
| `upload` | `POST pages/42/files` | 通过 `multipart/form-data` 的 `file` 字段上传一个附件。要传到可写草稿，加 `?draftId=123` 并授予 `draft`。服务检查附件大小、权限和可用额度 |

### 创建后有条件地更新

接在前面的 Node.js 示例后运行。把空间编号存入 `KNOVIA_SPACE`，每份交接记录分配一个独立的 `KNOVIA_JOB_ID`，例如 `handover-2026-12-21-day`。同一次任务重试时保留编号和原请求内容。该示例会在目标空间实际创建并更新页面，试验时请用测试空间。

```js
const space = Number(process.env.KNOVIA_SPACE)
const job = process.env.KNOVIA_JOB_ID
if (!Number.isSafeInteger(space) || space < 1 || !/^[A-Za-z0-9._:-]{1,128}$/.test(job || '')) {
  throw Error('Check KNOVIA_SPACE and KNOVIA_JOB_ID')
}
async function call(method, path, headers, data) {
  const r = await fetch(new URL('api/v1/' + path, base), {
    method,
    redirect: 'error',
    headers: {
      Authorization: 'Bearer ' + process.env.KNOVIA_TOKEN,
      'Content-Type': 'application/json',
      ...headers
    },
    body: JSON.stringify(data)
  })
  if (!r.ok) throw Error([r.status, r.headers.get('x-request-id')].join(' '))
  return { data: await r.json(), etag: r.headers.get('etag') }
}
const entry = { space, parent: 0, title: 'On-call handover', body: 'Pending' }
const created = await call('POST', 'pages', { 'Idempotency-Key': job }, entry)
const path = 'pages/' + created.data.id
const current = await call('GET', path)
if (current.etag && current.data.body === entry.body && current.data.title === entry.title) {
  await call('PUT', path, { 'If-Match': current.etag }, { body: 'Handover completed' })
}
```

- 请求键在同一凭证内区分新建任务。使用 1–128 个英文字母、数字、点、下划线、冒号或连字符。首次创建返回 201，相同内容重试返回 200 和原页面编号。同一键换了内容会返回 409。
- 读取时保留响应头 `ETag` 的双引号。将这个值原样放入 `If-Match`。缺少版本条件返回 428，版本过旧返回 412。发生冲突时重新读取、比较差异，确认后再更新。
- 只接受纯文本。用 LF 换行，标题最多 240 个字符，正文最多 4,096 行，JSON 请求体最多 1 MiB。无法安全替换的富文本、图表、任务或协作状态会返回 422。遇到这种情况请用编辑器处理。
- 超过请求、上传或配额限制时返回 413，临时存储空间不足时返回 507。上传成功会返回文件编号、名称和媒体类型。上传动作本身不会在正文中插入链接。下载仍需有权访问引用该文件的正式内容。
- 收到 405 时先检查请求方法，再检查凭证是否勾选了对应的写入操作。若成员已失去页面权限，请求可能返回 404。

### 提交审阅

需要审阅的页面直接更新会返回 409。以下三步均向 `pages/42/drafts` 发送 JSON，并在 `If-Match` 中传入正式页的版本标识。示例中的草稿编号和修订号要替换成上一步的实际返回值。

1. 用 `{"action":"create"}` 从正式页创建草稿。省略 `body` 时，初始修订号为 1。
2. 用 `{"action":"save","draftId":123,"revision":1,"body":"已核对值班记录"}` 保存修订。
3. 用 `{"action":"submit","draftId":123,"revision":2,"note":"请复核值班记录"}` 提交。审阅人会收到站内提醒。正式页和普通搜索要等发布后才会出现新内容。

## 轮换和故障处理

- **轮换不会延长有效期。** 轮换只更换密钥，旧值立即失效，已选空间、权限和到期时间均保持不变。
- **到期后需要新建凭证。** 已到期的凭证不能轮换。为避免调用中断，建议在到期前新建一个同样或更小范围的凭证，更新调用程序并验证成功后再撤销旧凭证。
- 撤销后，新的请求和还在等候传输的文件会按最新权限检查。已交付给调用程序的内容无法远程收回。
- 管理员停用开放 API 会撤销现有凭证。再次启用后须重新签发。恢复备份后集成默认关闭，管理员应先核对成员、空间及授权范围。
- 发生错误时保留 HTTP 状态码、响应中的 `code` 和 `requestId`。401 表示需要有效凭证。400 表示参数无效。404 可能对应无权查看或已不存在的对象。每个凭证每分钟最多 60 次调用。服务还按请求来源限流。收到 429 时，请按 `Retry-After` 等待。
- [站内通知](notifications.md)会告知本人凭证变更及部分失败情况。排查时请提供请求编号，省略凭证值及文档内容。
