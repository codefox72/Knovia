# Knovia

Knovia 由 Know 和 via 组成，意为「知识之路」。它是面向个人和小团队的单机协作知识库。Go 提供服务和内嵌前端，SQLite 保存工作区、权限、页面关系、评论和索引。正文及版本存放在 `documents/`，每个版本提供 Markdown 正文与富文本协作状态。附件原文件集中存放在 `uploads/`。

## 本地运行

构建需要 Go 1.26.4 和 Node.js 22.12 或更新版本。启动服务需要 Go 二进制和可写的数据目录。Office 附件预览已内置。安装 `unar` 可启用 7z 和 RAR 附件目录预览，未安装时可直接下载原件。

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

登录后可在左侧导航顶部的 Knovia 名称下方查看版本号，手机端展开导航即可查看。运行 `./knovia -v` 可查询同一版本号。构建按北京时间写入日期，格式为 `yy.mm.dd`，例如 `26.12.10`。

打开 [http://127.0.0.1:8080](http://127.0.0.1:8080)，首次访问创建管理员。工作区设置可以添加成员、创建用户组和管理空间权限。

通过反向代理部署在 `/knovia/` 等子路径时，使用 `-base-path /knovia`，详见[反向代理配置](docs/04-deployment.md#反向代理的-url-前缀)。

## Linux amd64 打包

```sh
./scripts/package-linux-amd64.sh
```

产物为 `release/knovia-linux-amd64.tar.gz`，包含内嵌前端的可执行文件、JSON 配置和 systemd unit。[部署步骤](docs/04-deployment.md#linux-amd64-发布包)

运行 `./scripts/build_install_deb.sh` 可生成 `release/knovia_<版本>_amd64.deb`，也可传入输出目录。安装后，主程序位于 `/opt/knovia/bin/knovia`，配置和服务样例分别位于 `/opt/knovia/config/knovia.json.sample` 和 `/opt/knovia/service/knovia.service.sample`。

## 验证

```sh
npm ci
npx playwright install chromium
make test
```

也可用 `KNOVIA_CHROME` 指向本机 Chromium 或 Chrome 可执行文件。测试会在临时目录启动服务。

## 阶段文档

- [设计](docs/01-design.md)
- [实现](docs/02-implementation.md)
- [测试](docs/03-testing.md)
- [部署与维护](docs/04-deployment.md)
