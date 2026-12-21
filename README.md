# Knovia

[English](README.en.md) · 简体中文

Knovia 是面向个人和小团队的自托管知识库。团队可以在浏览器中共同编辑文档、讨论修改、审阅草稿，并把选定的章节分享给工作区外的读者。

一个 Go 可执行文件运行一个工作区。前端、绘图编辑器和 Office 预览组件随程序一起发布。SQLite、文档版本和附件保存在同一数据目录，运行时无需另装数据库或 Node.js。

[快速启动](#快速启动) · [部署与备份](docs/deployment.md) · [使用指南](docs/workspace.md) · [开发与测试](docs/development.md) · [许可证](LICENSE)

![Knovia 的文档阅读界面，左侧为项目目录，右侧为布展指南、展区表格和布展日程](docs/images/workspace.png)

## 功能

- 使用**页面、目录和空间模板**创建资料。按空间、目录、标签或时间筛选，直接跳到正文命中位置，或从最近访问继续阅读。
- **协同编辑**。支持富文本、Markdown、公式、代码、表格、选区评论和成员提及。可对比历史版本并恢复正文。
- **审阅与发布**。同一页面可由多人起草、审阅和退回修改。送审期间，读者仍能查看上一次发布的内容。
- 在**维护中心**检查失效链接，批量更新标签、交接负责人。按复核周期确认正式内容，给重要版本命名并保留。
- 通过**空间成员、用户组和页面授权**控制站内访问。站外链接可指定公开章节和截止时间，在 HTTPS 站点还可设置独立访问密码。
- 管理员可在「设置 → 系统 → 身份与登录」为已激活成员开启[第三方登录](docs/deployment.md#第三方登录)。支持 GitHub OAuth 2.0 和 OIDC，成员确认绑定后仍按本地账号权限访问。
- 在[统一 Webhook 设置](docs/deployment.md#webhook)中添加通用 HTTPS、飞书、Mattermost、Slack 或 Rocket.Chat。选择个人私信时，管理员按成员或组授权，成员[验证本人账号、选择转发类型](docs/notifications.md#个人私信)。
- [空间群推送](docs/deployment.md#空间群推送)支持多个飞书群、Mattermost、Slack、Rocket.Chat 频道和签名 HTTPS 接收端。按目录和事件订阅，每个目标可单独试发、暂停和重试。
- **导入与导出**。导入 Markdown 和 Notion 导出包，按页或按目录导出 Markdown、HTML 和附件。整站备份另附可离线阅读的 Markdown 副本。
- **界面语言**。默认使用英文，也可选择简体中文或繁体中文。管理员和成员可分别设置[默认语言和个人偏好](docs/workspace.md#界面语言)。

## 快速启动

在仓库根目录运行以下命令。构建需要 Go 1.27.5 或更高版本、Node.js 22.12 或更高版本、npm、Make、curl 和 unzip。首次构建会下载 Go 模块、npm 依赖及经过校验的 Draw.io 编辑器。

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

打开 [http://127.0.0.1:8080](http://127.0.0.1:8080)，创建首个工作区管理员。完成初始化后再向其他用户开放服务。

`make build` 先编译页面、打包本地依赖并预压缩静态文件，再生成可执行程序。更新前端后请重新构建。浏览器加载工作区无需访问第三方脚本网站。用户主动嵌入的外部内容可能仍需联网。

1. 在「设置 → 工作区 → 成员」邀请同事，或先在默认空间中创建文档。
2. 如需开放自行注册，先在「设置 → 系统 → 邮件设置」配置 SMTP 和站点地址，再到「系统设置」开启注册。新用户默认需要管理员审批，可限制允许注册的邮箱域名。
3. 通过 HTTPS 反向代理提供服务时，设置 `-secure-cookie`。如果站点部署在子路径，还需指定 `-base-path`。详见[反向代理配置](docs/deployment.md#反向代理)。

## 部署与备份

| 任务 | 命令 |
| --- | --- |
| 查看构建版本 | `./knovia -v` |
| 生成 Linux amd64 发布包 | `./scripts/package-linux-amd64.sh` |
| 生成 Debian amd64 安装包 | `./scripts/build_install_deb.sh` |
| 停服后备份工作区 | `./knovia -data ./data -backup ./knovia-backup.zip` |
| 校验备份并隔离演练 | `./knovia -verify-backup ./knovia-backup.zip -drill` |

**备份时请保留完整数据目录。** `knovia.db` 记录工作区元数据和版本引用，正文与附件分别在 `documents/` 和 `uploads/`。只复制数据库无法恢复完整文档。同一数据目录一次只能由一个实例打开。

## 文档

| 文档 | 内容 |
| --- | --- |
| [工作区使用指南](docs/workspace.md) | 成员与权限、审阅、站外分享、导出和回收站 |
| [注册与通知](docs/notifications.md) | 注册审批、邮箱域名、站内事件和邮件订阅 |
| [部署与维护](docs/deployment.md) | Linux 安装、systemd、HTTPS 代理、升级和恢复 |
| [操作审计](docs/deployment.md#查看审计记录) | 区分系统与空间事件，追查权限变更、分享和导出，设置保留期 |
| [第三方登录](docs/deployment.md#第三方登录) | 配置文件示例、回调地址、测试、启用、绑定及停用 |
| [开放 API](docs/api.md) | 按权限查询正式内容，授权程序新建或更新纯文本页面、提交审阅和上传附件 |
| [知识库问答](docs/workspace.md#从原文中找答案) | 在 AI 设置中选择模型，跨文档综合回答、查看出处并追问。外部服务需逐级授权 |
| [从 Docmost 迁移](docs/docmost-migration.md) | 备份转换、权限核对和切换 |
| [存储与协作](docs/architecture.md) | 版本文件、并发控制、同步和搜索 |
| [开发与测试](docs/development.md) | 代码目录、构建、浏览器测试和依赖清单 |

## 开源组件与版权

以下为主要组件的版权署名摘要。完整声明、版本和间接依赖可在应用内查询。

| 用途 | 组件 | 上游版权署名 |
| --- | --- | --- |
| 服务与网络 | [Go](https://go.dev/)、[x/crypto](https://pkg.go.dev/golang.org/x/crypto)、[x/net](https://pkg.go.dev/golang.org/x/net)、[x/sys](https://pkg.go.dev/golang.org/x/sys) | © 2009 The Go Authors |
| 数据库驱动 | [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) | © 2017 The Sqlite Authors |
| 富文本 | [Tiptap](https://github.com/ueberdosis/tiptap)、[ProseMirror](https://prosemirror.net/) | © 2025 Tiptap GmbH，© Marijn Haverbeke 及其他贡献者 |
| 协作 | [Yjs](https://github.com/yjs/yjs) | © 2023 Kevin Jahns、Chair of Computer Science 5 (Databases & Information Systems), RWTH Aachen University |
| Markdown | [Goldmark](https://github.com/yuin/goldmark)、[html-to-markdown](https://github.com/JohannesKaufmann/html-to-markdown)、[Marked](https://github.com/markedjs/marked) | © Yusuke Inuzuka、Johannes Kaufmann、MarkedJS、Christopher Jeffrey 及其他贡献者 |
| HTML 清理 | [Bluemonday](https://github.com/microcosm-cc/bluemonday)、[DOMPurify](https://github.com/cure53/DOMPurify) | © David Kitchen、Cure53 及其他贡献者 |
| 流程图 | [Draw.io](https://github.com/jgraph/drawio)、[Mermaid](https://github.com/mermaid-js/mermaid) | © JGraph Holdings Ltd、draw.io AG、Knut Sveidqvist |
| 白板 | [Excalidraw](https://github.com/excalidraw/excalidraw) | © 2020 Excalidraw |
| 公式与代码 | [KaTeX](https://github.com/KaTeX/KaTeX)、[highlight.js](https://github.com/highlightjs/highlight.js)、[lowlight](https://github.com/wooorm/lowlight) | © Khan Academy 及其他贡献者、Ivan Sagalaev、Titus Wormer |
| Office 预览 | [@js-preview/docx](https://www.npmjs.com/package/@js-preview/docx)、[@js-preview/excel](https://www.npmjs.com/package/@js-preview/excel)、[pptx-preview](https://github.com/501351981/pptx-preview#关于授权) | npm 包标注作者为 `_hit757_`，未单列版权声明 |
| 前端渲染 | [React、React DOM](https://github.com/facebook/react) | © Facebook, Inc. and its affiliates |
| 构建与测试 | [Vite](https://github.com/vitejs/vite)、[Playwright](https://github.com/microsoft/playwright) | © VoidZero Inc. 及 Vite 贡献者、Microsoft Corporation |

在「设置 → 关于 → 开源组件」中可按名称、版权人或许可证搜索当前构建的依赖，查阅版本、上游声明和随包许可文件。构建输入见 [go.mod](go.mod) 和 [package-lock.json](package-lock.json)。

Knovia 采用 [Apache License 2.0](LICENSE)。第三方代码、字体和图形素材保留各自的版权和许可条款。`pptx-preview` 的 npm 元数据标注为 ISC，上游另有[源码使用说明](https://github.com/501351981/pptx-preview#关于授权)。
