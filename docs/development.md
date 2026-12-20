# 开发与测试

[English](development.en.md) · 简体中文

在仓库根目录执行命令。示例使用 POSIX shell，发布脚本另需 Bash。构建环境要求见 [README](../README.md#快速启动)。

## 构建

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

`make build` 先用 `npm ci` 按锁文件安装依赖，再生成 `dist/`，最后编译 Go 程序。`main.go` 用 `go:embed` 嵌入前端，首次直接执行 `go build .` 前也要先生成 `dist/`。

| 目录 | 主要内容 |
| --- | --- |
| `internal/knovia/` | HTTP 接口、SQLite、权限、文档版本、附件和邮件任务 |
| `web/` | 浏览器界面、编辑器、协作和设置 |
| `public/assets/` | 应用图标和 Office 附件预览页 |
| `cmd/knovia-import-docmost/` | 离线迁移命令 |
| `scripts/` | 编辑器资源、许可清单和 Linux 打包 |
| `deploy/` | JSON 配置及 systemd 服务样例 |
| `tests/` | Playwright 测试、邮件模拟服务和测试文件 |

只改前端时，在已安装依赖的目录运行 `npm run build`。用 `./scripts/build-knovia.sh -o knovia` 重新嵌入资源。版本号取构建当天的北京时间，格式为 `yy.mm.dd`。直接用 `go build` 构建的版本号为 `dev`。

## 翻译文件

服务端按个人偏好或工作区默认值设置 HTML 语言。初始默认值为英文（`en`），文案以简体中文（`zh-CN`）为源。前端使用 [web/i18n.js](../web/i18n.js) 的 `t('保存')` 或标签模板，并在[英文](../web/locales/en.js)和[繁体中文](../web/locales/zh-TW.js)词表中补齐译文。模板变量从 `{0}` 开始编号，先翻译模板再插入用户内容。

服务端文案和邮件模板使用 [messages.json](../internal/knovia/messages.json)，请保留 Go 格式占位符和换行。语言测试覆盖个人偏好、继承、模板变量和浏览器操作。

## 测试

```sh
make frontend
go vet ./...
go test -race -timeout 30m ./...
npx playwright install chromium
npm test
```

如果已有 Chrome，可将 `KNOVIA_CHROME` 设置为可执行文件的绝对路径，跳过浏览器下载。配置好浏览器后，`make test` 会重新构建前端、运行 Go 竞态测试和浏览器测试。`make check` 用于检查 Go 格式和静态分析结果。

浏览器测试在临时目录启动独立服务，无需启动开发实例。注册、邀请和通知测试使用本地模拟 SMTP 服务。修改页面权限或协作逻辑后，可以先运行相关测试。

```sh
go test ./internal/knovia -run 'Test(SpaceCreation|SpaceCreator|ReadPool)'
node --test tests/admin-settings.test.js tests/space-settings.test.js
```

## 首屏与离线回归

`npm run build` 按入口、语言和功能生成本地分块。[资源准备脚本](../scripts/prepare-assets.mjs) 生成 `dist/static.json` 和 gzip 副本，保留原文件供不接受压缩的客户端和范围请求使用。只有构建清单中的指纹文件可以长期缓存。固定名称文件须重新验证，入口 HTML、会话和私人 API 沿用禁止存储策略。目录仅在当前标签页内保留一份，服务端按最新权限复查后才能复用。

发布前运行 `make build`。已有完整的 `dist/` 时也可以用 `./scripts/build-knovia.sh -o knovia` 校验资源并编译。直接调用 `go build` 只嵌入现有目录，会跳过资源校验。发布时保留匹配的前端与程序，回退时一并换回上个版本。外部嵌入、用户指定的网页预览和邮件服务仍取决于其网络环境。

```sh
npm run build
node --test tests/asset-build.test.js tests/entry-performance.test.js tests/offline-assets.test.js
node --test tests/navigation-performance.test.js tests/editor-drafts.test.js
npm run test:performance
```

[限速测试](../scripts/performance.mjs) 使用独立临时库和已登录的 Chromium，模拟 80 毫秒延迟、下行 10 Mbps、上行 5 Mbps。默认测 30 轮，逐轮检查工作区 JS 和 CSS 的传输总量不超过 500,000 字节，以及回访不重传。首开、回访、切页和进入编辑的中位数上限分别是 1,300、800、400、400 毫秒。报告也列出 P95 和失败轮数。可用 `KNOVIA_PERF_ROUNDS=3 npm run test:performance` 快速检查。首段出现和可编辑状态的计时不能代表真实用户的首次输入、图形全部加载或多人写入时延。

2026-12-20 本机 Chromium 159 实测，视口为 1440 × 900，工作区有 20 个顶层页面。下表计时使用前两篇各 40 段的文档，单位为毫秒。第 3 篇 1,200 段文档未参与下表计时。优化后的首屏工作区脚本和样式传输量为 413,620 字节，回访无重复传输，30 轮均成功。

| 操作 | 5b01078 中位数，5 轮 | 7038217 中位数，30 轮 | 7038217 P95 |
| --- | ---: | ---: | ---: |
| 首次打开 | 2,031 | 1,005 | 1,026 |
| 再次打开 | 1,951 | 511.5 | 518 |
| 切换页面 | 700 | 228.5 | 237 |
| 进入编辑 | 604 | 224 | 241 |

PDF 预览集成测试需要有内置 PDF 查看器的浏览器。无头浏览器缺少该能力时，可用 `KNOVIA_CHROME` 指定完整的 Chrome 可执行文件。通过文档菜单或分享页的「打印为 PDF」操作会等待图表渲染。直接使用浏览器菜单打印时，尚未载入的图表可能显示源码。

## 编辑器资源

[资源脚本](../scripts/bundle-assets.mjs) 把 Excalidraw 字体和 Draw.io 静态编辑器复制到构建目录。Draw.io 发布包按版本缓存在 `$XDG_CACHE_HOME/knovia/`，默认目录为 `~/.cache/knovia/`。无法直接访问 GitHub Releases 时，可用 `KNOVIA_DRAWIO_WAR` 指定预先下载的 `draw.war`。本地文件和网络下载使用同一 SHA-256 校验值。

## 版权与许可清单

[清单生成器](../scripts/licenses.mjs) 在构建时读取安装的 npm 包、Go 模块、Draw.io 和字体的声明，生成 `dist/assets/licenses/index.json` 和本地文本文件。清单取决于安装平台及构建时是否包含开发依赖。发布脚本使用 `npm ci --omit=dev`，因此发布包中不含仅用于测试的 Playwright。

升级依赖时检查上游随包声明，尤其是未附许可文件、仅声明作者或使用额外条款的项目。确认「设置 → 关于 → 开源组件」中的版权、版本、许可链接和本地原文均对应本次构建。
