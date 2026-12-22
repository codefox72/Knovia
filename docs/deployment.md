# 部署与维护

[English](deployment.en.md) · 简体中文

每个工作区使用一个独立的数据目录。首次启动时只监听本机，创建管理员后再开放团队访问。

## 在本机运行

从源码构建需要 Go 1.27.5 或更高版本、Node.js 22.12 或更高版本、npm、Make、curl 和 unzip。构建资源的缓存位置见[开发指南](development.md#编辑器资源)。

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

默认地址为 [http://127.0.0.1:8080](http://127.0.0.1:8080)。在服务器上初始化时，可以用 SSH 转发本地端口。应用运行时只需要可执行文件和可写的数据目录。

## Linux amd64

两种构建脚本都需要 Bash 和 tar。任选一种安装方式，安装完成后按下一节启用服务。

### tar.gz 发布包

在构建机的仓库根目录执行 `./scripts/package-linux-amd64.sh`。将 `release/knovia-linux-amd64.tar.gz` 复制到目标主机，在空目录中解压并安装。

```sh
tar -xzf knovia-linux-amd64.tar.gz
sudo install -d /opt/knovia/bin /opt/knovia/config /opt/knovia/service /usr/share/doc/knovia
sudo install -m 0755 bin/knovia /opt/knovia/bin/knovia
sudo install -m 0644 etc/knovia.json /opt/knovia/config/knovia.json.sample
sudo install -m 0644 service/knovia.service /opt/knovia/service/knovia.service.sample
sudo install -m 0644 LICENSE /usr/share/doc/knovia/copyright
```

### Debian 安装包

构建机还需要 `dpkg-deb` 或 `bsdtar`。运行 `./scripts/build_install_deb.sh`，将生成的 `release/knovia_<版本>_amd64.deb` 复制到目标主机。以下命令假设当前目录只有一个 Knovia 安装包。

```sh
sudo dpkg -i ./knovia_*_amd64.deb
```

安装包提供程序、配置样例和服务样例。安装完成后需手动创建服务账号并启用服务。

## 启用 systemd 服务

以下步骤适用于上述两种安装方式，配置与[服务样例](../deploy/knovia.service)的路径一致。已有配置会保留。

```sh
if ! id -u knovia >/dev/null 2>&1; then
  sudo useradd --system --user-group --home-dir /var/lib/knovia --shell /usr/sbin/nologin knovia
fi
if ! sudo test -e /opt/knovia/config/knovia.json; then
  sudo install -m 0644 /opt/knovia/config/knovia.json.sample /opt/knovia/config/knovia.json
fi
sudo install -m 0644 /opt/knovia/service/knovia.service.sample /etc/systemd/system/knovia.service
sudo systemctl daemon-reload
sudo systemctl enable --now knovia.service
sudo systemctl status knovia.service
```

systemd 会创建默认数据目录 `/var/lib/knovia`。更改目录时，请确保服务账号 `knovia` 能够读写新目录。更新配置后使用 `sudo systemctl restart knovia.service` 重启，使用 `sudo journalctl -u knovia.service -f` 查看日志。

## 配置

通过 `-config` 指定 [JSON 配置文件](../deploy/knovia.json)。命令行中显式设置的参数优先。

| JSON 字段 | 命令行参数 | 用途 |
| --- | --- | --- |
| `listen` | `-listen` | 默认监听 `127.0.0.1:8080` |
| `data` | `-data` | JSON 中的相对路径基于配置文件所在目录，命令行中的相对路径基于工作目录 |
| `base_path` | `-base-path` | 站点子路径，例如 `/knovia`。根路径部署时留空 |
| `trusted_proxies` | `-trusted-proxies` | 直接相连且覆盖 `X-Real-IP` 的可信代理 CIDR，多个值用逗号分隔。默认留空 |
| `secure_cookie` | `-secure-cookie` | 浏览器通过 HTTPS 访问时启用，包括由代理终止 TLS 的情况 |
| `backup_directories` | 仅 JSON | 允许在线备份使用的目录别名与绝对路径，默认未配置 |
| `local_answers` | 界面或 JSON | [本机知识库问答](#本机知识库问答)，默认关闭 |
| `external_answers` | 界面或 JSON | [外部模型问答](#外部模型问答)，默认关闭 |

SMTP 和自行注册在工作区内配置，详见[注册与通知](notifications.md)。

### 本机知识库问答

[工作区的提问入口](workspace.md#从原文中找答案)默认关闭。启用后，所有已登录成员都能提交问题。Knovia 按提问人当前的权限查找正式内容。可选择逐条引用的综合回答或原文摘录。服务器检查来源编号和访问权限，引用能否支持结论需读者核实。没有匹配片段时不会调用模型。普通关键词搜索可以独立使用。

先在同一主机运行可信的本地模型服务，核对其网络出口、请求日志、存储位置和清理策略。即使地址在本机，服务也可能自行转发请求或保存输入。不要把地址指向外部服务的转发器。Knovia 不附带模型。

工作区管理员打开「设置 → 工作区 → AI 与检索 → AI 服务」，选择「本机模型」，填写服务地址（如 `http://127.0.0.1:11434/v1`）和当前 Knovia 密码。可手填模型 ID，也可点「获取模型列表」。系统向同一路径前缀下的 `/models` 接口发起 GET 请求。测试和保存各发送一次固定样例，检查连接、引用格式和 token 返回能力，不发送工作区资料。保存失败保留原设置。使用启动文件配置时，需先在界面测试当前模型。

界面设置优先于启动配置。模型连接保存在数据目录的 `connections/` 受保护文件中。数据库只保存连接引用，在线备份恢复后需重新配置界面连接。选择「关闭」并保存会清除界面中的连接和密钥。已有文件配置时，选择「使用服务器配置」并保存可切回启动时加载的设置。

也可以将下面的 `local_answers` 加到已有配置的顶层，按实际服务替换端口、路径和模型名，保留原有的 `data` 等字段，重启 Knovia。

```json
{
  "local_answers": {
    "endpoint": "http://127.0.0.1:11434/v1/chat/completions",
    "model": "my-local-model",
    "timeout_seconds": 8
  }
}
```

- 地址只接受 HTTP、回环 IP 和明确端口。使用 IPv6 时可写 `[::1]`。主机名、凭证、查询串和片段不可用。请求不经过系统代理，不跟随重定向，也不附带登录凭证。
- 服务须接受非流式 Chat Completions 请求。问题最多 512 个字符。追问可带入最近 3 个问题。每轮重新检索，模型最多接收 12 段资料。每段有临时编号、标题或文件名、最多 480 个字符的原文、复核状态和过期标记。文件还要满足下载权限和[附件检索条件](workspace.md#在附件中查找文字)。
- 模型必须在唯一一条 `choices[0].message.content` 中返回 JSON 字符串。综合回答示例为 `{"status":"answer","points":[{"text":"先检查备份。","ids":[1]}]}`。最多 8 条要点，每条最多 800 字，必须逐条标注出处。存在分歧时用 `conflict` 并引用双方，证据不足用 `{"status":"unknown","points":[]}`。原文摘录可用 `{"status":"answer","ids":[1]}` 选择一段原文，`{"status":"conflict","ids":[1,2]}` 列出不同说法，`{"status":"unknown","ids":[]}` 表示证据不足。编号须来自本次候选，最多 6 个不同来源，同一条要点内不能重复。模型没有写入、分享或执行操作的工具。整个响应最多 16 KiB。
- 运行中的 Knovia 同时只处理一个提问，每个账号可连续提交 12 次，此后每 5 秒补回一次额度。模型超时默认 8 秒，可设置为 1 至 30 的整数。超时、格式不符或服务中断时只展示仍有权限的相关资料，不自动重试或切换服务。
- Knovia 默认不保存问答历史。成员主动开启[个人历史](workspace.md#管理个人问答历史)后，数据库会保留该成员最近 50 条记录，包括问题原文、追问带入的先前问题、范围、所选片段编号与来源校验信息。生成的回答不写入历史。历史记录与偏好随工作区备份和恢复。清空当前历史不会改写已有备份。关闭问答后历史入口也会隐藏，重新启用时原有偏好仍有效。
- 应用日志以 `local_answers` 记录调用次数、耗时和状态。代理、主机和模型服务的日志需分别检查。问答不发送站内、邮件或群通知。

用两种权限的测试账号检查同名文档、过期材料、附件、无依据和说法冲突的情况。在推理期间撤销阅读或下载权限，或更新原文，确认结果会失效。逐项打开引用核实它确实回答了问题。要停用问答，可在「AI 服务」中选择「关闭」并保存。

### 外部模型问答

没有模型配置时只提供普通搜索。每台服务器可指定一个外部服务。`external_answers` 与 `local_answers` 只能配置一项。工作区授权、空间授权和提问人当次确认缺一不可。本机服务不可用时，Knovia 不会自动切换到外部服务。

在「设置 → 工作区 → AI 与检索 → AI 服务」中选择「外部模型」。填写服务地址、模型 ID 和 API 密钥（无需 Bearer 前缀），也可获取模型列表。服务名称是外发确认时显示的名称，可留空，届时只显示目标主机。界面接受 `https://inference.example.org`、`https://inference.example.org/v1` 和完整的 `https://inference.example.org/v1/chat/completions`，三者使用同一接口。其他路径请填写以 `/chat/completions` 结尾的完整地址。更换地址后不会转用旧密钥。内网 HTTPS 服务可用下方文件配置指定固定地址。

局域网服务没有 HTTPS 时，可在界面填 `http://192.168.1.20:11434/v1` 或 `http://model.lan:8000/v1`。无需认证的服务可留空密钥。更换已有连接时，可勾选「不使用 API 密钥，保存后清除旧密钥」。HTTP 会以明文传输问题、原文片段和密钥，仅在可信网络中使用。工作区授权、空间授权和每次提问确认仍然有效。

HTTP 支持域名和 IP，不限制内网地址段。界面会显示明文传输提示。每次连接由服务器解析域名，填写密钥前请确认接收地址。

选用支持[相同问答协议](#本机知识库问答)的非流式 Chat Completions 服务。先用独立的测试资料核实服务方的存储、转发、保留和删除规则。以下示例需要换成已批准的实际值。保留已有配置，在顶层添加 `external_answers`。

```json
{
  "external_answers": {
    "key": "team-reader",
    "name": "Team Reader",
    "host": "inference.example.org",
    "url_env": "KNOVIA_ANSWER_URL",
    "secret_env": "KNOVIA_ANSWER_KEY",
    "model": "reader",
    "timeout_seconds": 8,
    "daily_calls": 100
  }
}
```

1. 为运行进程设置两个独立的环境变量。示例中的 `KNOVIA_ANSWER_URL` 对应完整地址 `https://inference.example.org/v1/chat/completions`，`KNOVIA_ANSWER_KEY` 只填服务凭证，由程序加上 Bearer 前缀。地址的域名和端口须与 `host` 一致。路径以 `/chat/completions` 结尾，每段使用字母、数字、连字符或下划线。请求不经代理，不跟随重定向。内网地址还需用 `private_ip` 指定允许连接的准确地址。
2. `daily_calls` 是工作区外部问答每日调用总上限，最大为 1,000,000，省略或填 0 表示不限。每天按 UTC 计数，已预留的请求即使超时或失败也占用额度。重启不会重置额度。`timeout_seconds` 为 1 至 30 秒，默认 8 秒。
3. 重启后，在「AI 服务」测试当前模型。由工作区管理员允许工作区外发，再由目标空间管理员[授权具体空间](workspace.md#允许向外部模型提交问题)。授权、撤销和目的地配置变化留有审计记录。日志中的 `external_answers` 记录次数、耗时及结果。问答不触发站内通知、邮件或群推送。
4. 用两种权限的测试账号核对同名页面、跨空间内容、无依据、相互矛盾及过期资料。核对每条结论是否有可打开且支持结论的引用。分别撤销阅读、导出和附件下载权，确认新问题不会送出失权资料。试验推理期间撤权、服务超时和额度用尽，确认旧结果不会重新显示，仍能用普通搜索。发现越权时立即停止外发。
5. 更改服务配置、地址或凭证，以及从备份恢复后，需要再次授权。暂停全站外发可点「停止工作区外发」，已有的各空间授权会一并撤销。可在「AI 服务」中关闭该服务。已发送给服务商的数据仍受其保留规则约束。

模型列表可用但测试返回 HTTP 503 时，先核对网关同一时间的聊天请求记录。列表只说明模型可见。若出现「无可用渠道」，在 New API 或 One API 中核对令牌实际分组、已启用渠道的分组和所选模型 ID。网关未给出具体原因时，还需检查上游服务状态。Knovia 不展示网关返回的原始错误正文。

### AI 每日上限

在「设置 → 工作区 → AI 与检索 → AI 服务」的「空间每日 AI 上限」中设置工作区默认值。表格按空间列出今天的用量和生效上限，可搜索空间并在对应行点「设置上限」。具有该空间管理权限的管理员还可以点「成员配额」，进入「成员与用量」。每项留空或填 0 表示该项不限。「恢复工作区默认」会撤销单独设置。次数和 token 同时生效，先用完哪项就暂停后续请求。外部问答还受工作区总调用上限约束。每天 UTC 00:00（北京时间 08:00）重置。修改上限、重启或更换模型不会清零当天的空间用量。

空间管理员可在「设置 → 空间 → 成员与用量 → 空间成员」设置成员每日 AI 配额。成员默认不限，留空或填 0 表示该项不限。各空间独立计算同一成员的用量。成员共用空间额度，成员上限不预留空间额度。成员、空间和工作区中任一适用上限用尽，对应范围内的后续调用就会暂停。修改配额或退出后重新加入空间不会重置当日用量。升级前的空间用量保留，无法追溯到个人。

样例返回 `usage.total_tokens` 或同时返回 `usage.prompt_tokens` 与 `usage.completion_tokens` 时，才能设置 token 上限。否则仅限制次数，已保存的 token 上限暂停生效。实际请求缺少用量时会提示统计不完整。用量在回答后返回，最后一次可能超过上限。本机跨空间问答按实际提供资料的空间各记一次调用，token 均分，余数按空间编号从小到大分配。每个空间记入提问成员的次数和 token 与记入该空间的数量相同。获取模型列表、固定样例和无匹配资料的搜索不占 Knovia 额度。

## 反向代理

如果访问入口是 `https://example.com/knovia/`，可以这样启动服务。

```sh
./knovia -listen 127.0.0.1:8080 -data ./data -base-path /knovia -secure-cookie -trusted-proxies 127.0.0.1/32
```

把以下配置放在负责 HTTPS 的 Nginx `server` 中。保留浏览器访问的 Host，并转发 WebSocket 升级请求。

```nginx
location = /knovia {
    return 308 /knovia/;
}

location = /knovia/api/setup {
    return 404;
}

location /knovia/ {
    client_max_body_size 25m;

    proxy_pass http://127.0.0.1:8080/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

示例中的 `proxy_pass` 末尾有斜杠，代理会剥离路径前缀。Knovia 也接受保留前缀的请求。站点地址、代理路径和 `base_path` 应保持一致。仅在本机通过 HTTP 测试时，使用默认的 `secure_cookie: false`。

调整代理后请试存长文。浏览器和工作区均支持[压缩保存](architecture.md#一次编辑如何保存)时，页面 PUT 请求可能带 `Content-Encoding: gzip`。请完整透传请求体、编码和 `X-Knovia-Workspace`、`X-Knovia-Page-Ack` 请求头。确认保存成功后重新打开页面核对最新文字。保存异常时保留编辑标签页，先导出未保存的草稿。

## 公网访问与登录保护

在服务器上使用回环地址或 localhost 创建首位管理员，也可通过 SSH 转发回环端口。完成初始化后再开放代理。程序初始化时检查直连地址、有效客户端地址和 Host。代理应始终封闭初始化路径。已初始化的工作区会在密码计算前拒绝再次初始化。

只信任最后一跳代理，限制上游端口的访问来源，要求代理覆盖整个 `X-Real-IP` 请求头。缺失、格式错误或重复的头都会回退到 TCP 对端地址。限速不使用 `X-Forwarded-For`。不配置信任列表时，同一代理后面的用户共享该代理的 IP 额度。示例假设 Nginx 直接连接访客，前面还有 CDN 时需要先在 Nginx 正确验证和还原来源地址。

登录和初始化各自按 IP 限制，允许突发 5 次，每分钟恢复 20 次。申请注册邮件和重置密码邮件各自每小时恢复 10 次，注册验证、确认重置、接受邀请和修改密码各自每分钟恢复 10 次。这些接口的请求体上限为 8 KiB。登录失败按规范化邮箱累计，跨 IP 生效。连续失败达 5、7、10、15 次时分别冷却 30 秒、2 分钟、5 分钟、15 分钟。登录成功或 15 分钟没有新失败后清零。计数器有容量上限，保存在单进程内存中，重启后重置。限速返回 HTTP 429，bcrypt 计算槽用尽返回 HTTP 503，可按 `Retry-After` 重试。并发计算槽为 GOMAXPROCS 的一半，向下取整且至少为 1。

公开分享入口、正文和附件与成员读取共用三个 SQLite 只读连接。文档搜索最多同时占用两个，给会话校验等短请求留出容量。仍需在网关限制匿名访问频率、并发下载和带宽，并从日志中排除分享令牌、查询串和 Cookie。

### 受密码保护的站外分享

站点须使用 HTTPS。如果 TLS 在代理处终止，请启用 `secure_cookie`，只允许代理连接上游端口。服务端信任这个配置，不会根据转发头决定是否接受密码。限制尝试次数时同时检查来源地址和链接。请确认代理传递真实来源，避免多人共用代理额度。

访客验证使用两枚独立于成员登录的 Cookie，分别限于该链接的页面和资源接口路径。两者均设有 `Secure`、`HttpOnly` 和 `SameSite=Strict`。代理须保持站点子路径一致，禁用分享页及文件缓存，避免在访问日志中记录分享令牌、Cookie 或请求体。重启或恢复后，所有访客需要重新验证密码。

## 第三方登录

工作区管理员使用本地密码登录，打开「设置 → 系统 → 身份与登录 → 新增提供方」。选择 GitHub OAuth 2.0 或 OpenID Connect，填写实例标识、含部署路径的站点地址、客户端 ID 和客户端密钥。OIDC 还需填写发行者、授权地址、令牌地址和公钥地址。用当前密码确认保存，复制回调地址并在提供方登记，再回到站内测试和启用。请保留一个可用的本地管理员账号。

测试需从配置的 HTTPS 站点进入。反向代理终止 TLS 时请启用 `secure_cookie`。HTTP 试用站可保存配置，无法完成第三方登录。修改或删除前先停用。删除后保留已有账号绑定，更换身份源请使用新的实例标识。凭据保存与恢复方式见 [Webhook](#webhook)。

### 可选的服务器预设

将以下选项并入 `-config` 读取的 JSON。可只保留其中一种服务。先在提供方创建应用，录入准确的 HTTPS 回调地址，再把客户端密钥放入 Knovia 服务进程可读取的环境变量。`secret_env` 填变量名。不要把服务器预设的密钥写入示例或命令行参数。

```json
{
  "base_path": "/wiki",
  "secure_cookie": true,
  "identity_site": "https://kb.example.org/wiki",
  "identity_providers": [
    {
      "key": "github-com",
      "name": "GitHub",
      "type": "github",
      "client_id": "replace-with-github-client-id",
      "secret_env": "KNOVIA_GITHUB_SECRET"
    },
    {
      "key": "company",
      "name": "Company SSO",
      "type": "oidc",
      "client_id": "knovia",
      "secret_env": "KNOVIA_COMPANY_SECRET",
      "issuer": "https://login.example.org",
      "authorization_url": "https://login.example.org/authorize",
      "token_url": "https://login.example.org/token",
      "jwks_url": "https://login.example.org/keys"
    }
  ]
}
```

| 实例 | 示例回调地址 | 接入条件 |
| --- | --- | --- |
| GitHub OAuth 2.0 | `https://kb.example.org/wiki/auth/callback/github-com` | 使用 [GitHub OAuth App](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/authorizing-oauth-apps)，固定连接 GitHub.com。通过当前用户接口的数字 ID 判断身份 |
| OpenID Connect | `https://kb.example.org/wiki/auth/callback/company` | 按提供方公布的元数据手动填写发行者、授权、换码与公钥地址。使用 `openid`、RS256 和 `client_secret_basic`，仅接受受众为当前客户端 ID 的单一受众令牌。以发行者和主体标识确认身份。参阅 [OIDC 校验要求](https://openid.net/specs/openid-connect-core-1_0.html#IDTokenValidation) |

- `identity_site` 必须是浏览器访问的 HTTPS 站点，路径与 `base_path` 一致。代理需保留外部 Host，避免记录回调参数。部署在域名根目录时省略 `base_path`，回调也去掉 `/wiki`。
- 邮件设置里的站点地址只填写协议、主机和端口。例如这里填 `https://kb.example.org`，生成邮件链接时程序会加上 `/wiki`。身份配置里的 `identity_site` 须写全路径。
- 两种流程都使用授权码和 PKCE S256。请在 5 分钟内完成授权。服务端只请求已配置的目标，拒绝网络重定向。OIDC 另检查 ID Token 签名、受众、有效期和本次请求的 nonce。已有实例键不能改指其他身份源，更换发行者请建立新实例。
- 在「设置 → 系统 → 身份与登录」测试并启用前，保留一个可用的本地管理员账号。测试用的授权不产生账号或绑定。更换配置或密钥后，重新测试并启用。未启用的身份源如果复测遇到服务故障，原通过记录失效，须重新测试成功后才能启用。用户主动取消授权不会改变测试结果。

### 从绑定到停用

1. 已激活成员先使用本地邮箱登录，打开「设置 → 账号 → 登录方式」，输入本人密码，选择已启用的服务。授权返回后核对身份并明确确认。
2. 下次可在登录页选择已绑定的服务。账号改名不会改变其主体标识。未绑定时，即使邮箱相同也不会自动合并或开户。新成员仍须完成原有邀请或注册流程。
3. 成员可重新验证本人后解绑。管理员停用实例前可检查涉及的成员数和会话数。停用使该实例签发的登录会话失效，保留本地账号和已有文档权限。外部登录会话最长 8 小时。恢复到新目录后，所有第三方入口默认关闭，须重新测试并启用。外部系统单独停用账号未必会立即通知 Knovia，离职时应同步停用本地成员。

取消授权、身份服务不可用或未绑定本地账号时，Knovia 保留已通过校验的站内目标。可使用本地账号登录后继续，访问页面仍需相应权限。账号安全邮件的条件见[注册与通知](notifications.md)。

## Webhook

工作区管理员进入「设置 → 系统 → Webhook → 新增 Webhook」。选择平台，填写连接名称和对应凭据。群推送和个人私信各最多 32 条。服务器预设、停用和待测试连接均计入对应类别。多个空间或成员使用同一连接只占一个名额。实例标识留空可自动生成。通用 HTTPS 须提供至少 32 字节的签名密钥，飞书按机器人设置选填。Mattermost 和 Rocket.Chat 可以选择「群推送」或「个人私信」，两种用途可以共用同一条 Incoming Webhook，也可以各用独立地址。已有另一种用途的界面连接时，在「地址来源」选择复用，或手动填写地址。复用只复制地址，仍要分别测试、授权和启用。后续在 Knovia 修改或删除一条连接不影响另一条。在外部平台撤销共用令牌会同时影响两条连接。

用当前密码保存。保存时不会外发，展开「测试与授权」后才会发送虚构事件或私信验证码。测试通过后勾选范围和事件，再启用。群推送由[空间管理员订阅](#空间群推送)，私信由成员在「账号 → 通知偏好 → 绑定私信」选择并验证。仅修改 Webhook 名称会保留授权。更换地址或凭据会清除旧授权、订阅、绑定和队列，删除连接也会移除相应投递设置。

[查看连接列表示例](images/webhook-connections.png)

身份提供方和 Webhook 的界面配置都保存在数据目录的 `connections/` 下。目录权限为 0700，文件权限为 0600，文件内含原始凭据，请保护整个目录。界面不回显凭据，数据库只记录凭据引用和配置指纹。Knovia 备份包不包含凭据文件，恢复时会清理引用。恢复后重新配置、测试和授权。要沿用已有身份绑定，可由运维人员用原标识和原发行者重新预设对应提供方。

公网 HTTPS 目标可直接在界面配置。内网接收端请由运维人员在服务器配置中指定 `private_ip`。标有「由服务器管理」的项目仍在配置文件中修改，修改文件后重启服务。旧的 `group_webhooks`、`mattermost_webhooks` 数组继续兼容。每条连接使用独立的实例标识。同一用途下不要重复登记地址。

### Slack 和 Rocket.Chat

| 平台 | 群推送 | 个人私信 |
| --- | --- | --- |
| Slack | 在目标频道安装 [Incoming Webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/)，填写 `https://hooks.slack.com/services/…` 地址。 | 填写授予 `chat:write` 的 Bot Token（`xoxb-` 开头）。Knovia 通过 [chat.postMessage](https://docs.slack.dev/reference/methods/chat.postMessage/) 发送。测试和绑定填写成员 ID，例如 `U0123456789`。 |
| Rocket.Chat | 在[入站集成](https://docs.rocket.chat/docs/integrations)中选择默认频道，填写 `https://chat.example.org/hooks/集成ID/令牌`。 | 在 Rocket.Chat 开启 **Allow to overwrite destination channel in the body parameters**，收件人填写 `@用户名`。若未开启，验证码和私信可能进入默认频道。请先在受控频道测试，并确认验证码只出现在本人私信中。 |

管理员展开「测试与授权」，测试通过后在「私信授权范围」切换成员、用户组和空间。标签上的数字分别表示直接勾选的成员数、用户组数和空间数。搜索、翻页和切换标签会保留选择。勾选「仅看已选」可核对名单。

- **谁可以使用**　单独勾选成员，或选择用户组以授权组内所有成员和以后加入的人。任一授权有效即可使用，同时命中不会重复推送。
- **允许转发通知的空间**　只转发成员本来就有权收到的通知。这里不会授予空间访问权限。跨空间个人存储用量提醒需要单独授权。
- **通知类型**　新连接默认开放全部空间通知类型，成员在「账号 → 通知偏好」中选择需要的通知。需要限制时，展开「高级设置 · 限制空间通知类型」。移除某类授权会一并取消该类已有私信订阅和待发消息。已有连接保留原授权。
- **启用此私信连接**　请先选定允许转发通知的空间，或单独允许跨空间个人存储用量提醒。开关关闭时，预览会显示授权名单中去重后的有效成员人数。「仅保存设置」会保留名单，成员仍无法绑定。打开开关、预览并确认保存后，获授权成员可在「账号 → 通知偏好 → 绑定私信」验证收件账号。每人同时只能绑定一条连接。停用会取消待发私信，重新启用后成员须重新验证。个人临时停收请在「通知偏好」中暂停私信。

服务器预设使用 `platform` 值 `slack` 或 `rocketchat`。Slack 私信设置 `purpose` 为 `direct`，用 `secret_env` 指向 Bot Token 环境变量，接口固定，省略 `host`、`url_env` 和 `private_ip`。Slack 群推送和 Rocket.Chat 两种用途均使用 `host` 和 `url_env`。内网 Rocket.Chat 可另设 `private_ip`。

## Mattermost 个人私信

1. 用专用服务账号在 Mattermost 创建允许发送私信的 Incoming Webhook。根据 [Mattermost 的接入说明](https://docs.mattermost.com/developer/webhooks-incoming)，把 `@用户名` 放在 `channel` 字段即可指定私信，消息会出现在收件人和 Webhook 创建者之间。限制服务账号访问权，使用另一个账号试收验证码。如果站点只允许发到固定群，请保持该限制，停用这条个人连接。
2. 在统一 Webhook 设置中选择 Mattermost 和「个人私信」。内网实例参考[服务器配置示例](#预设接收端)中的 `direct` 条目。
3. 展开「测试与授权」，逐条用本人的 Mattermost 账号试收验证码并完成验证。确认验证码只出现在预期的私信后，再选择允许使用此连接的成员或用户组及允许转发通知的空间。打开「启用此私信连接」，点「预览授权」，核对可用成员数和将取消的队列条数后确认。
4. 使用两个测试成员分别[验证账号并开启个人转发](notifications.md#个人私信)。在已选空间仅回复其中一人的评论，检查另一人收不到私信，再复测未选类别、范围外页面、暂停与撤权。正式使用前应在目标 Mattermost 实例验证私信能力。

更换凭据或目标会使原连接授权失效，待发消息不转送到新地址。恢复备份后重新检查所有授权和个人绑定。私信只带通用提醒。配置了站点地址时附上需登录的通知中心入口，站点地址使用邮件设置里的站点根地址，程序会自行追加 `base_path`。没有该地址时仍可发文字提醒。

## 空间群推送

一个空间可以同时使用多个飞书群、Mattermost、Slack、Rocket.Chat 频道和内部系统。群推送默认关闭，适合向一个固定团队发布动态。需要把本人的站内通知发到私信时，请使用[个人私信连接](#mattermost-个人私信)。共用地址时，私信仍用 `@用户名` 指定收件人。

### 选择推送频道

[Mattermost](https://docs.mattermost.com/developers/integrate/webhooks/incoming) 和 [Rocket.Chat](https://docs.rocket.chat/docs/integrations) 依次使用以下设置，取第一个非空值。

1. 空间管理员在「设置 → 空间 → 空间群推送」中为当前空间的每条订阅填写「空间推送频道」。
2. 工作区管理员在「设置 → 系统 → Webhook → 群推送」中新增连接或编辑配置，填写「默认推送频道」。服务器管理的连接可在「测试与授权」中填写并保存。
3. 两处均留空时，请求会省略 `channel`，由接收端使用创建 Webhook 时选定的频道。

填写单个频道名，可带 `#`。Mattermost 请使用网址中的频道名（如 `town-square`），确认 Webhook 允许更改目标。Rocket.Chat 需允许覆盖目标频道。请试发并在目标频道核对，尤其要注意接收端可能忽略覆盖。测试新填的空间频道不会自动保存。修改连接默认频道会取消沿用旧默认频道的待发和失败任务，已单独指定频道的订阅保持不变。[Slack Incoming Webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/) 使用安装时选定的频道。

### 预设接收端

主机运维人员在服务运行环境中设置完整 HTTPS 地址，按平台设置密钥。把下面的 `webhooks` 合入现有配置。用途 `group` 表示群推送，`direct` 表示个人私信。只保留要使用的条目。每条连接使用独立的标识。复用 Mattermost 或 Rocket.Chat 令牌时，两条连接使用相同的完整地址和网络配置，可以共用同一个 `url_env`。配置文件仅记录环境变量名。请勿把真实地址、密钥或请求体写入日志。

```json
{
  "webhooks": [
    {
      "key": "engineering",
      "name": "研发群",
      "purpose": "group",
      "platform": "feishu",
      "host": "open.feishu.cn",
      "url_env": "KNOVIA_FEISHU_DEV_URL",
      "secret_env": "KNOVIA_FEISHU_DEV_KEY"
    },
    {
      "key": "delivery",
      "name": "交付群",
      "purpose": "group",
      "platform": "feishu",
      "host": "open.feishu.cn",
      "url_env": "KNOVIA_FEISHU_DELIVERY_URL"
    },
    {
      "key": "operations",
      "name": "运维频道",
      "purpose": "group",
      "platform": "mattermost",
      "host": "chat.example.org",
      "url_env": "KNOVIA_MM_OPERATIONS_URL"
    },
    {
      "key": "issues",
      "name": "内部工单",
      "purpose": "group",
      "platform": "generic",
      "host": "events.example.org",
      "url_env": "KNOVIA_ISSUES_URL",
      "secret_env": "KNOVIA_ISSUES_KEY"
    },
    {
      "key": "staff-inbox",
      "name": "Staff inbox",
      "purpose": "direct",
      "platform": "mattermost",
      "host": "chat.example.org",
      "url_env": "KNOVIA_MM_INBOX",
      "private_ip": "10.40.0.12"
    }
  ]
}
```

| 平台 | 接收端 | 接收成功的条件 |
| --- | --- | --- |
| 飞书 | [自定义机器人](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=zh-CN)的 `/open-apis/bot/v2/hook/…` 地址。若启用了签名校验，`secret_env` 指向机器人签名密钥 | HTTP 2xx 且 JSON 含数值 `code: 0`。业务码 `11232` 按限流处理 |
| Slack | 目标频道的 Incoming Webhook | HTTP 200 且响应内容为 `ok` |
| Rocket.Chat | [入站 Webhook](https://docs.rocket.chat/apidocs/execute-incoming-webhook) 的默认频道 | HTTP 2xx 且 JSON 中 `success` 为 `true` |
| Mattermost | [Incoming Webhook](https://docs.mattermost.com/developer/webhooks-incoming) 的 `/hooks/…` 地址。按空间、连接或 Webhook 配置选择频道 | HTTP 200 且响应内容为 `ok` |
| 通用 HTTPS | 如 `https://events.example.org/events`。每个接收端用独立随机密钥，至少 32 字节 | 完成签名校验和持久化后返回 HTTP 2xx |

`host` 必须与完整地址中的主机及端口一致。内网接收端另配 `private_ip` 固定实际连接地址，证书仍需匹配主机名。程序不跟随重定向。接收端响应体应保持在 4 KiB 以内。

### 一个空间向四个目标推送

1. 工作区管理员打开「设置 → 系统 → Webhook → 群推送 → 测试与授权」，逐条测试虚构事件。收件方确认后勾选允许推送的空间和事件，启用并保存。[查看授权界面](images/webhook-connections.png)
2. 空间管理员打开「设置 → 空间 → 空间群推送」，选择空间和已批准的目标。填写名称，指定现任空间管理员作为授权人。选择目录和子页，最多 100 个根页。**不选目录时订阅整个空间**。含上级和下级的重叠范围只投递一次。超过 100 个选项时，按名称或 `#编号` 查找，候选项每页 50 个，切换条件会保留已选项。
3. 勾选事件、语言、模板和重试策略。核对外发字段后启用。复制配置时应重新检查目标和授权人。复制后的订阅默认停用。[查看手机设置界面](images/webhook-subscription.png)

| 连接 | 订阅范围 | 事件 |
| --- | --- | --- |
| 研发群 | 全部页面 | 正式发布、审阅结果 |
| 交付群 | 交付手册及子页 | 正式发布、命名版本 |
| 运维频道 | 交付手册下的安装指南及子页 | 正式发布、评论动态 |
| 内部工单 | 交付手册及子页 | 四种事件 |

例如，在「交付手册 → 安装指南 → 检查步骤」发布正式内容，四个目标各收到一次。若再给该版本命名，只有交付群和内部工单收到命名事件。在目录之外发布的内容只通知研发群。推送只含事件种类、时间、编号和可选的登录入口。标题、正文、评论、作者、附件和站外分享链接都不会发出。

### 停用和故障处理

- 标准模板可以附加登录入口，地址由邮件设置中的站点根地址与 `base_path` 拼成。精简模板省去入口。通用接收端始终使用固定事件码。
- 选择 0 到 3 次自动重试。间隔依次为 1、5、30 分钟。限流按目标独立等待。每次正式发布都有独立编号。不同目标收到同一次发布的编号相同，重试也沿用原编号。直接编辑页面时，自动保存会产生正式变更。需要减少频繁通知时，可只选审阅结果和命名版本。
- 「投递记录」可以查看或导出最近 50 次的编号、类别、时间、结果、耗时和尝试次数。主机和空间的记录分开，分别最多保留 100 条。超出自动重试次数后，管理员可在核对接收方记录后重试失败的投递。
- 指定频道的正式推送被明确拒绝时，仅暂停当前订阅。使用 Webhook 自带频道的推送被明确拒绝时，该连接的关联订阅会暂停。各空间须试发成功后再启用。新的授权也要遵守复测要求。空间订阅失败时，相关空间管理员会收到[站内通知](notifications.md)。工作区管理员复测已启用的目标遭明确拒绝时，授权暂停，只提醒能恢复该授权的工作区管理员。
- 授权人离任、暂停或删除订阅会取消相应队列。更换接收地址或密钥，或从备份恢复，须重新测试并授权。以前的待发事件不会转交给新目标。

### 通用接收端验签

请求正文为 JSON，字段为 `id`、`kind`、`time` 和 `link`。事件种类依次为 `test`、`published`、`review`、`version`、`comment`。测试事件只用于确认连接。时间字段按 Unix 秒记录事件发生时间，验签使用请求头中的本次发送时间。

签名原文依次拼接 `X-Knovia-Timestamp`、英文句点、`X-Knovia-Event-ID`、英文句点和请求体原始字节。使用密钥的原始值计算 HMAC-SHA256，`X-Knovia-Signature` 为 `sha256=` 加小写十六进制结果。下面的 Node.js 示例读取小写头名和未解析的 Buffer，允许 5 分钟时差。

```js
import { createHmac, timingSafeEqual } from 'node:crypto'

export function verifyGroupEvent(headers, raw, secret) {
  const timestamp = headers['x-knovia-timestamp']
  const id = headers['x-knovia-event-id']
  const signature = headers['x-knovia-signature']
  if (typeof secret !== 'string' || Buffer.byteLength(secret) < 32 ||
      !Buffer.isBuffer(raw) || raw.length > 20000 ||
      typeof id !== 'string' || !id || id.length > 256 ||
      typeof timestamp !== 'string' || !/^[0-9]{1,12}$/.test(timestamp) ||
      Math.abs(Date.now() / 1000 - Number(timestamp)) > 300 ||
      typeof signature !== 'string' || !/^sha256=[a-f0-9]{64}$/.test(signature)) {
    return null
  }
  const mac = createHmac('sha256', secret)
    .update(timestamp + '.' + id + '.')
    .update(raw)
    .digest()
  if (!timingSafeEqual(mac, Buffer.from(signature.slice(7), 'hex'))) return null
  try {
    const event = JSON.parse(raw.toString('utf8'))
    return event?.id === id ? event : null
  } catch {
    return null
  }
}
```

校验失败就拒绝请求。校验成功后按连接和事件编号去重，记录去重键和处理结果应在同一事务内完成。接收过的事件再次到达时返回成功，避免重复创建工单。发送超时可能导致重试。撤销连接可阻止后续发送，无法撤回已被外部服务接收的消息。

## 存储配额与保留期限

管理员可在 **设置 → 存储管理** 配置总容量、默认配额、提醒比例和单附件上限。默认每人 5 GiB、每空间 20 GiB、单附件最多 20 MiB，80% 提醒，90% 起加强提醒。工作区初始不设逻辑上限，请按实际磁盘容量设置，给数据库、备份和其他服务留出余量。配额填 0 表示不限。成员和空间列表可单独设置或恢复默认值。成员可在 **个人资料** 查看自己的用量。

**跨空间个人总额**由系统管理员设置，按账号合并所有空间的上传、附件预留和头像。**本空间成员配额**仅统计同一账号在当前空间的附件和附件预留。系统成员缺省初始不限，空间管理员可在「空间设置 → 存储管理」指定本空间缺省和单独成员例外。成员退出后保留例外与用量，重入时继续生效。工作区、空间、跨空间个人和本空间成员四项上限分别校验。

变更前需预览并确认。其他管理员先保存或预览失效时，重新加载后再试。管理员修改自己的本地额度会通知另一位空间管理员。个人和空间用量达到提醒阈值时，站内通知分别发给本人和空间管理员。同一对象同一提醒级别在 24 小时内最多发送一次。

- 普通附件和评审附件计入上传人、空间及工作区。头像计入用户和数据库。当前文档、去重后的历史版本、草稿正文和评审轮次计入空间。工作区包含数据库和 WAL 文件，数据库占用会波动，检查后仍可能增长。建议同时使用独立卷、文件系统配额和磁盘监控。
- 引用文件和评审发布复用文件 ID。复制生成新 ID，即使用硬链接也按逻辑大小计入复制人。移动时整个子树转入目标空间。无法确认上传人的旧附件仍计入工作区，能确定所属空间的也计入该空间。
- 上传中的预留计入配额。附件、复制和导入共享 512 MiB 临时预留额度，最多同时接收 8 个附件上传和 2 个导入请求。配额不足时会拒绝增长并返回 HTTP 413，临时额度不足或触及 512 MiB 磁盘保留线时返回 HTTP 507。降低配额会保留已有内容，仍可读取、移入回收站和彻底删除。
- 回收站保留原有的 30 天期限，彻底删除前继续计费。启动时及每日核对存储记录。每 30 分钟回收无引用且已超过 30 分钟的文档版本，重试清理中断的上传。待清理版本计入工作区，直到物理删除。默认历史保留天数为 0，永久保留。启用过期删除前请先备份。每轮最多清理 1000 个超期历史版本，保留每页最新版本、评审基线及关注对比依赖的版本。

## 备份与恢复

### 在线备份

在线备份默认关闭。先为服务账号创建独立的私有目录，例如在 Linux 上运行 `sudo install -d -o knovia -g knovia -m 0700 /srv/knovia-backups`。把以下字段合入现有 JSON 配置，保留原有数据目录等设置，再重启服务。

```json
{
  "backup_directories": {
    "vault": "/srv/knovia-backups"
  }
}
```

别名可用 1 到 48 个字母、数字、下划线或短横线。使用解析过符号链接的绝对路径，目的地与数据目录不能相同或互相包含。为临时目录和目标卷留足数据库、附件、文档、离线阅读副本及校验所需空间。备份包含私有数据，只允许受信任的主机账号管理。另在其他主机留存一份已验证的备份。

1. 工作区管理员打开「设置 → 自动备份」，选择别名，保存设置。即使不开定时任务，也可点「立即备份」。管理页面只提供状态和目录别名，下载、转存由主机管理员负责。
2. 如需定时执行，勾选「启用定时备份」，按北京时间选择每天或每周的执行时间，保存后检查下次执行时间。初始值为每天 02:00，保留 7 份，可设置 1 至 365 份。停机期间错过的执行合并补跑一次。
3. 手动和定时备份共用保留规则。运行中的服务取得数据库快照，暂缓回收相关文件，独立暂存并校验后发布 ZIP。新包成功后才会清理此部署在该目录登记的旧包。文件信息不符时停止清理。备份失败及连续异常会通知工作区管理员，可排查后手动重试。

在线备份按批次检查前台读写。服务繁忙时会短暂等待，再处理下一批文件，备份总用时可能增加。建议在低峰期运行，并为暂存副本留出磁盘空间。执行上限为两小时。遇到持续超时，先检查负载和磁盘空间，再安排低峰重试或停服备份。

数据目录中的 `.backup-host` 不进入备份。计划绑定本部署、别名及路径。恢复到新目录或变更目标配置后，请重新选择目录，核对保留份数并保存计划。不要复制旧部署的激活文件。在线备份无法完成时，请保留已有备份并安排停服备份。

### 停服备份和独立校验

先停止使用该数据目录的实例。`-backup` 的目标文件必须尚不存在。以下命令以本地目录为例。

```sh
./knovia -data ./data -backup ./knovia-backup.zip
./knovia -verify-backup ./knovia-backup.zip
./knovia -verify-backup ./knovia-backup.zip -json
./knovia -verify-backup ./knovia-backup.zip -drill -json
```

新版备份在发布前自动复查。独立的 `-verify-backup` 命令只读取指定 ZIP，把数据库复制到私有临时目录进行只读检查。它不会打开工作区、启动服务或发送邮件。临时目录须容纳一份数据库。报告中的字节数按解压后计算，校验上限为 1 TiB、100 万项，单个清单或正文状态 JSON 上限为 128 MiB。

| 退出码 | 报告 | 处理 |
| --- | --- | --- |
| 0 | `verified` | 清单和逐文件 SHA-256、数据库完整性、外键、页面树、历史和当前版本、附件原件检查通过。另看 `missingLinks`，了解正文或审阅内容中指向未登记附件的本地链接数 |
| 1 | `failed` | 按 `stage` 和错误信息排查。保留上一份通过校验的备份 |
| 2 | `partial` | 兼容的旧包缺少清单，无法核对逐文件摘要。核对来源并做隔离恢复演练 |

只使用来源可信的备份。包内摘要可发现内容损坏，无法证明来源。恢复前仍须在隔离环境中验证权限、历史、附件和登录。

`-drill` 在校验后将恢复所需的文件提取到私有临时目录，重建索引，核对存储，使用临时成员验证登录、编辑、评论、旧版附件和撤权。演练不监听端口，不启动投递和定时任务。检查 JSON 的 `drill.status` 是否为 `passed`。缺清单的旧包跳过演练，清单注明版本时须使用同一构建版本。建议每月及重大升级前演练，另存报告。临时目录须能容纳解压数据和演练写入。正常结束或收到可处理的中断信号会清理副本，强制终止后需检查临时目录。

若使用上面的 systemd 配置，可以用服务账号生成备份。备份完成后把文件转存到独立位置。备份包含账号、私有文档和邮件配置，应限制访问。

```sh
sudo systemctl stop knovia.service
sudo -u knovia /opt/knovia/bin/knovia -config /opt/knovia/config/knovia.json \
  -backup "/var/lib/knovia/knovia-backup-$(date +%Y%m%d-%H%M%S).zip"
sudo systemctl start knovia.service
```

备份中的 `data/` 包含数据库快照、文档版本和附件。`reading/目录.md` 是离线阅读入口，解压时请保留 `reading/pages/` 和 `reading/files/` 的相对位置。

### 恢复到新目录

先保留原目录，隔离旧实例，阻断公网访问及对外投递。只使用来源可信、有完整清单的 ZIP。清单包含构建版本时，请使用同一版本的程序。新目录的父级须存在，目标不能位于现有工作区内。

```sh
./knovia -restore-backup ./knovia-backup.zip -into ./restored -json
```

确认命令成功后使用 `./restored/data`。恢复过程不启动服务。校验、重建索引、核对存储和隔离授权均在私有暂存目录执行。报告的 `restore` 字段给出已失效会话、暂停分享和暂缓投递的邮件数。原 ZIP 保留不变。**直接解压会绕过这些隔离措施。**

- 会话、旧邀请、注册验证、重置密码和更换邮箱的旧链接失效。暂停站外分享并更换分享令牌。即使重新允许分享，旧网址也无法访问。暂停原备份计划、关闭自行注册并清除 SMTP 登录配置。
- 用户及权限仍以备份时点为准。先在隔离环境执行 `./knovia -listen 127.0.0.1:18080 -data ./restored/data`，核对备份后发生的账号停用、密码变更、权限及作者授权撤销，确认登录、文档、历史、附件、站点地址和分享范围，再切换入口。
- 还原时在队列中的通知邮件保持暂停。即使重新配置 SMTP，这些旧邮件也不会自动发出。停止恢复后的实例，按核对结果**只选一种**处理方式。无需重发时执行 `./knovia -restored-mail discard -data ./restored/data`。确需恢复投递时，先确认收件范围并配置好 SMTP，停服后执行 `./knovia -restored-mail resume -data ./restored/data`。两个命令都不发邮件，下一次正常启动后才会按现有权限和偏好处理获准继续投递的邮件。

### 恢复后的浏览器与离线草稿

恢复前请在原工作区登录并导出需保留的本地草稿。每次执行 `-restore-backup` 都会更新工作区的恢复标识。旧标签页无法继续保存、上传或恢复协作连接。重新载入并登录后，浏览器只自动合并本次恢复后、当前账号的草稿。原草稿保留在旧浏览器的本地存储中，新工作区不会自动取用或导出。导出草稿需要在线复核当前会话。

使用反向代理时保留 `X-Knovia-Workspace` 请求头与 WebSocket 的 `Sec-WebSocket-Protocol`。每次恢复后，用当前发布包的网页验证编辑、上传、协作和审阅草稿。

## 查看审计记录

先根据要查的操作选择范围。记录从相应功能接入审计时开始，界面显示当前仍保留的最早事件。升级不会补写过去的操作。

| 要查的事 | 入口 | 可核对的记录 |
| --- | --- | --- |
| 谁停用了账号或改了系统设置 | 工作区管理员打开「设置 → 操作审计」 | 登录异常、注册审批、账号角色与状态、邮件设置、备份、恢复和保留期调整 |
| 谁改了成员权限或导出了页面 | 空间管理员打开「设置 → 空间审计」，选中相应空间 | 成员和管理员变更、配额、页面授权、移动、分享、导出、移入回收站、还原和永久删除 |
| 是否预留过外部问答额度 | 同一空间的「空间审计」 | 操作人编号、时间和预留结果。实际请求的耗时和结果见[外部模型日志](#外部模型问答) |

例如，排查误授权时，先选空间和日期，在「更多筛选条件」里按页面编号查询。展开[电脑上的记录](images/space-audit.png)或[手机上的记录](images/space-audit-mobile.png)，查看操作人、动作和变更字段。`defaultRole:inherit->view` 表示默认权限由继承改为可阅读。单次直接授权变更超过 16 项时，事件列出前 16 项和总数。继承导致的变化可从上级页面或空间设置查起。页面永久删除后仍能按编号查到保留期内的记录。仅有工作区管理权限无法查询空间内的页面事件。

审计只记录必要的编号、状态和字段摘要。一般阅读和自动保存不会逐次记录。相同范围、操作人和动作的重复拒绝每分钟最多记录一次，不能据此统计实际尝试次数。导出事件记录系统批准交付的时间，无法证明接收方已经保存文件。测试邮件发送后才记录结果。若随后记录失败，请先向收件人确认，再决定是否重试。

要查某一章何时对外开放，按页面编号筛选「分享页面变更」。例如 `share:7,root:42,decision:withdrawn` 表示作者撤回了对该章节的分享同意，链接编号为 7，根页面编号为 42。链接撤销后，保留期内的记录仍可查询。审批页面访问申请时，「查看同一请求」能同时查到审批结果和对应的授权变更。

查询群推送或个人私信时，用请求编号核对同一次尝试和结果，用批次编号查同一连接。这里的批次编号是连接代号，不含 Webhook 地址和收件人账号。替换目标地址或凭据后，后续投递可使用新的代号。群推送按授权或投递所在的范围查询，私信只在工作区查询。成功表示接收服务已接受请求，无法据此确认收件人已读。只有尝试记录或结果未知时，重试前应先向接收方核对，以免重复发送。

默认查询本地最近 7 个自然日，可按动作、结果、操作人和对象编号、请求编号或批次筛选。「查看同一请求」可展开关联事件。例如，调整空间分享规则时，可以一并查看此次缩短期限和撤销链接的记录。CSV 导出采用同样的权限和筛选，时间统一为 UTC，单次最多 5,000 条。超出上限时缩短日期范围或增加条件。导出动作本身也会记录。

默认保留 180 天。工作区管理员可在 1 到 3,650 天内调整，先预览再确认。清理范围覆盖整个工作区及所有空间，确认会永久删除超期记录。**调整保留期不会清除已有备份里的记录。** 请单独管理历史备份。

提交[模板副本](workspace.md#把模板副本交给工作区管理员审核)会在源空间留下审计事件。通过和拒绝记录在工作区。按「模板副本」筛选可查看相应范围的操作，审计字段不包含正文、变量值或附件。副本本身按工作区数据备份。修改或停用源模板不会撤回已提交的副本。

## 升级

支持任务指派的版本会把工作区最低读取版本升到 3。原有复选框不会自动指派，也不会因为升级而发送提醒。首次指派可能发生在草稿中。清空最后一个指派后，历史版本仍可能保留任务信息。旧程序可能报告 `unsupported Knovia workspace schema` 或 `Knovia data requires a task-aware version`。请保留升级前完整副本，在隔离环境启动新版两次，核对任务、审阅草稿、通知与历史恢复，再切换正式服务。

有归档页、被排除的分享章节、待选恢复位置或保留的段落标识时，部分旧版启动会报 `Knovia data requires an archive-aware version`。即使所有页面都已恢复，也可能仍需保留旧段落链接的定位信息。请使用支持当前数据格式的程序，或按下方说明回滚完整副本。更早的版本可能没有这项保护。

**不要让旧程序直接读取升级后的数据目录。** 旧版程序可能忽略分享截止时间、访客验证、固定版本或恢复后的工作区标识。例如，旧程序可能把交付给客户的固定版本当作普通分享，向访客显示后来修改的正文和附件。旧版程序不会自动检测所有这类差异。

停服后将旧程序、配置和完整数据目录副本一起保存。启动新版时沿用原数据目录，程序会自动执行数据库升级。完成后检查管理员和普通成员登录、受限页面、站外分享及附件。对固定分享，核对交付时的标题、章节顺序和附件内容。

回滚时先停止写入并保留当前现场，恢复同一备份时点的旧程序、配置和完整数据目录。备份后新增的内容可能缺失，已撤销的权限和链接可能再次生效。先在隔离环境核对备份后的变更，重新落实撤权，逐条确认站外分享范围，再开放访问。

使用过第三方登录的工作区在切换版本前，先确认本地管理员能够登录，停用身份源并撤销相应会话。恢复备份后先阻断外部访问和邮件发送，对照备份之后的变更，逐项复查账号停用、解绑、身份源启用状态和登录会话。重新落实撤权后再开放访问。目标版本支持第三方登录时，逐个重新测试后再启用。

旧实例可能使用 `wiki.db`。程序会在原目录识别旧数据库及其日志，新实例和新备份使用 `knovia.db`。从未记录分享人的旧版本升级时，请重新核对原有链接并按需创建新分享。

## 附件全文检索

工作区管理员可在「设置 → 系统 → 附件全文检索」管理索引。默认开启。新上传的文件和升级前已有的文件都需要正式页面直接引用。已有文件在后台逐步处理，无需再次上传。参阅[设置示例](images/file-settings.png)。

升级后，系统会自动重试之前因格式或编码跳过的附件，保留已成功提取的文字。除 PDF 和 DOCX 外，程序根据文件内容识别文本。JSON、配置文件、日志、源代码等可能包含凭据。已允许 AI 问答的空间可把匹配的附件片段作为模型输入。

在「排除规则」中每行输入一个文件名或通配模式。初始规则是 `.env`、`.env.*`、`*.key` 和 `*.pem`。规则不区分大小写，`*` 匹配零个或多个字符，`?` 匹配一个字符。最多 64 条，每条最多 128 个字符。留空并保存可取消排除。保存后立即移除匹配的正文索引，文件名、别名、下载和原有权限不变。取消排除后，已启用的索引会在后台补齐。规则无法撤回此前发给模型的片段，也不会清理已有备份。

- 查看待处理、成功、跳过和失败四种状态。文件名、计数和已提取内容大小按当前管理员实际有权访问的范围计算。数据库本身、检索结构和日志还会占用额外空间。个别文件处理失败时可单独重试。
- 停用后按文件名和别名查找，已有索引仍保留。清空会同时停用并删除当前索引记录。原始附件及已有备份不会随之删除。数据库文件占用空间可能不会立即减少。
- 重建会清空并启用索引。可把单个文件的上限调整为 1 至 20 MiB，默认 20 MiB。该值只控制检索，原来的上传和预览限制各自生效。重建完成前可能查不到部分文件内的文字。

确保服务账号可以启动同一可执行文件的子进程。每次只处理一个文件，通过标准输入传入数据。提取过程无需远程文档服务。单件处理最多 30 秒，解包上限 100 MiB，文字上限 100 万字符，位置上限 5 万条。复杂文档还可能受格式和内存限制。子进程会定期检查 Go 运行时内存，瞬时占用可能超过阈值。部署时请为服务和子进程一起预留资源。

文本索引含可读内容，请按正文的保密级别保护数据目录和备份。恢复备份后，系统会在后台重新核对正式引用。若某个页面的版本文件损坏，请先修复数据，再重建索引。

## 附件预览

Office 预览组件随程序发布。DOCX、XLSX 和 PPTX 文件超过 5,000 个归档条目或 128 MiB 展开大小时，可直接下载原件。

ZIP 目录预览由程序提供。预览 7z 和 RAR 目录需要服务账号能在 `PATH` 中找到 `lsar`。Debian 和 Ubuntu 可安装 `unar`，macOS 可运行 `brew install unar`。未安装时仍可下载原件。
