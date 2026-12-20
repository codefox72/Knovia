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

2026-12-20 本机 Chromium 159 实测，视口为 1440 × 900，工作区有 20 个顶层页面。下表计时使用前两篇各 40 段的文档，单位为毫秒。第 3 篇 1,200 段文档未参与下表计时。优化后的首屏工作区脚本和样式传输量为 420,187 字节，回访无重复传输，30 轮均成功。

| 操作 | 5b01078 中位数，5 轮 | 8059204 中位数，30 轮 | 8059204 P95 |
| --- | ---: | ---: | ---: |
| 首次打开 | 2,031 | 1,022.5 | 1,612 |
| 再次打开 | 1,951 | 513 | 528 |
| 切换页面 | 700 | 233 | 323 |
| 进入编辑 | 604 | 231 | 321 |

PDF 预览集成测试需要有内置 PDF 查看器的浏览器。无头浏览器缺少该能力时，可用 `KNOVIA_CHROME` 指定完整的 Chrome 可执行文件。通过文档菜单或分享页的「打印为 PDF」操作会等待图表渲染。直接使用浏览器菜单打印时，尚未载入的图表可能显示源码。

### 手机视口与长文回归

```sh
KNOVIA_PERF_PROFILE=mobile npm run test:performance
KNOVIA_PERF_PROFILE=long npm run test:performance
```

两组均保留 80 毫秒、10/5 Mbps、入口资源大小和回访缓存检查。手机场景使用 390 × 844 触控视口、Chromium 四倍 CPU 降速，每篇 40 段，打开导航抽屉后再计切页耗时。长文场景使用桌面视口，前两篇各 1,200 段。附加的 `input` 用时从模拟文本插入触发的 `beforeinput` 到编辑区与本机草稿都包含测试字符串并完成两次动画帧回调。输入时客户端断网，避免修改下一轮的样本。该指标不含上传、服务端保存或输入法选词时间。两组单独报告中位数和 P95，桌面短文的耗时门槛继续单独执行。

2026-12-20 对 `8dd427a` 的程序补测，每组 30 轮，Chromium 159。各组成功 30 轮。下表为中位数和 P95，单位为毫秒。工作区首次传输脚本和样式合计 420,617 字节，回访未重传。三组先后执行，测试机同时还有部分回归用例运行。各组测量的文档长度、处理器降速条件不同，不能用来推算真实手机比电脑快或慢多少。

| 测试场景 | 首次打开 | 再次打开 | 切换页面 | 进入编辑 | 离线输入 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 桌面 40 段 | 991 / 1,026 | 494.5 / 517 | 224.5 / 241 | 224 / 241 | 未测 |
| 手机模拟 40 段 | 1,146 / 1,165 | 527.5 / 532 | 230.5 / 238 | 241 / 257 | 18 / 21 |
| 桌面 1,200 段 | 1,229.5 / 1,245 | 711 / 740 | 525 / 557 | 492.5 / 525 | 29.5 / 32 |

长文切页和进入编辑超过短文的 400 毫秒目标。首段出现、进入可编辑状态和本地草稿落盘分开计时，尚未覆盖长文连续输入、多人协作或整页图表加载。

### 混合读写与在线备份

在已生成前端资源的仓库中运行下列测试。默认会在独立临时目录中生成一万页和两万个小附件，可能需要十多分钟。开发时可给第一条命令配置环境变量 `KNOVIA_LOAD_PAGES=100` 快速核对功能。

```sh
go test -tags knovia_load ./internal/knovia -run '^TestMixedWorkspaceLoad$' -count=1 -timeout 35m -v
go test ./internal/knovia -run '^$' -bench '^BenchmarkArchiveSmallFile$' -benchmem
```

固定十个账号，三个分别保存自己的页面、两个分页搜索、五个阅读。每人最多一个请求在途，两次开始至少间隔 250 毫秒。测试先预热，再分别记录备份前、备份中和结束后的中位数与 P95。备份组持续发出请求直到备份完成，只计开始时间落在备份调用期间的请求。单次耗时达到 500 毫秒时记录该请求相对备份开始的时间。设置 `KNOVIA_LOAD_REPEATS=3` 可在同一个库连续测三轮，每轮都会新增保存记录。十层目录中每十个分支有一个受限分支。特意将一个受限分支排在最前，逐条核对前 30 个可见结果的编号、父页与完整路径。

计时覆盖服务端 HTTP 处理，包含会话和权限检查，不含网络与浏览器。实际上传量、文档长度、磁盘和其他进程会影响结果。测内存时可先用 `go test -c -tags knovia_load -o /tmp/knovia-load.test ./internal/knovia` 编译，在 `internal/knovia` 下用 macOS 的 `/usr/bin/time -l /tmp/knovia-load.test -test.run '^TestMixedWorkspaceLoad$' -test.v -test.timeout 35m` 记录整个测试进程的峰值常驻内存，包含造数阶段。

### 万页实测

2026-12-20，Apple M4 本机，服务端基于 `0342743`，使用 `b27b582` 的连续采样逻辑，额外记录备份阶段用时。测试库含 10 层目录、受限分支、10,000 页和 20,000 个小附件。三轮复用该库。下表每格依次为**阅读、搜索、保存**的 P95，单位为毫秒。每轮备份前和结束后各采样 200 次阅读、80 次搜索和 120 次保存。三轮备份期间共采样 1,760 次阅读、690 次搜索和 1,048 次保存。

| 轮次 | 备份前 | 备份期间 | 结束后 | 备份秒数 | 保存 P95 较备份前 |
| --- | --- | --- | --- | ---: | ---: |
| 1 | 17.7 / 333.0 / 496.0 | 5.3 / 180.3 / 127.7 | 9.8 / 445.4 / 361.2 | 29.4 | −74.2% |
| 2 | 28.7 / 144.0 / 94.4 | 31.0 / 176.4 / 112.3 | 15.3 / 551.4 / 555.1 | 20.5 | +19.0% |
| 3 | 20.9 / 417.0 / 245.7 | 17.0 / 273.2 / 163.0 | 34.8 / 150.3 / 71.3 | 42.5 | −33.7% |

峰值常驻内存 217.3 MiB，含造数。三轮备份期间的搜索 P95 均低于 500 毫秒，第二轮结束后为 551.4 毫秒。保存 P95 的最大增幅为 19.0%。各轮对照值差异很大，另一次较短的备份初段采样曾测得搜索和保存 P95 各为 645 和 605 毫秒。机器同时运行过开发测试，这些数据不足以证明生产环境能稳定达标。建议在独立测试机上用实际文档和大附件重复测试。

小文件复制的 `BenchmarkArchiveSmallFile` 在 512 字节输入下，每次分配从 32,816 字节降至 64 字节。该指标只衡量复制步骤。

### 批量交接候选人

运行 `go test ./internal/knovia -run '^TestHandoverCandidatesBoundQueriesFor1000Members100Pages$' -count=1 -v`。用 1,000 名均有资格的成员和 100 个独立的页面授权范围，核对返回人数和读取次数。相同构造数据下，原算法单次读取 300,101 次 SQL，耗时 24.28 秒。合并查询后读取 3 次，耗时约 3.26 毫秒。仅计候选人计算函数，不含建库、网络、列表渲染或提交交接。耗时来自单次测量，回归测试以查询次数和结果为准。

## 编辑器资源

[资源脚本](../scripts/bundle-assets.mjs) 把 Excalidraw 字体和 Draw.io 静态编辑器复制到构建目录。Draw.io 发布包按版本缓存在 `$XDG_CACHE_HOME/knovia/`，默认目录为 `~/.cache/knovia/`。无法直接访问 GitHub Releases 时，可用 `KNOVIA_DRAWIO_WAR` 指定预先下载的 `draw.war`。本地文件和网络下载使用同一 SHA-256 校验值。

## 版权与许可清单

[清单生成器](../scripts/licenses.mjs) 在构建时读取安装的 npm 包、Go 模块、Draw.io 和字体的声明，生成 `dist/assets/licenses/index.json` 和本地文本文件。清单取决于安装平台及构建时是否包含开发依赖。发布脚本使用 `npm ci --omit=dev`，因此发布包中不含仅用于测试的 Playwright。

升级依赖时检查上游随包声明，尤其是未附许可文件、仅声明作者或使用额外条款的项目。确认「设置 → 关于 → 开源组件」中的版权、版本、许可链接和本地原文均对应本次构建。
