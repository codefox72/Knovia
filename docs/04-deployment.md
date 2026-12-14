# 部署与维护

## 构建与启动

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

Go 二进制内嵌前端资源。生产机器使用 `knovia` 和可写的数据目录启动服务。运行时无需启动 Node.js、PostgreSQL 或 Redis。局域网访问可设置监听地址，公网访问可通过同源 HTTPS 反向代理提供。保留浏览器访问时的 Host，保证来源检查正常。

Office 附件预览的前端库已嵌入 `knovia`，服务器无需安装 Microsoft Office 或 LibreOffice。DOCX、XLSX 和 PPTX 的预览上限为 5,000 个归档条目和 128 MiB 展开大小，超过时可下载原件。

7z 和 RAR 的附件目录预览使用 `unar` 软件包中的 `lsar` 命令。Debian 和 Ubuntu 可运行 `sudo apt install unar`，macOS 可运行 `brew install unar`。将 `lsar` 放入运行 Knovia 的服务账号的 `PATH`。服务账号找不到 `lsar` 时，7z 和 RAR 附件仅提供下载。ZIP 目录预览由 Knovia 内置支持。

默认监听本机。首次访问前应先完成管理员初始化，再对团队开放。

## Linux amd64 发布包

构建机需要 Go 1.26.4、Node.js 22.12 或更新版本，以及 `bash`、`tar`、`unzip`。脚本安装锁定版本的依赖，首次构建使用 `curl` 下载固定版本的绘图资源。随后编译前端，再交叉编译 Linux amd64 二进制。

```sh
./scripts/package-linux-amd64.sh
tar -tzf release/knovia-linux-amd64.tar.gz
```

```text
bin/knovia
etc/knovia.json
service/knovia.service
```

前端依赖、绘图编辑器和字体资源内嵌在二进制中。页面中自行添加的在线嵌入，以及配置启用的 SMTP，仍连接各自的外部服务。

在 Linux 目标机上解压，并从解压目录安装。

```sh
if ! id -u knovia >/dev/null 2>&1; then
  sudo useradd --system --user-group --home-dir /var/lib/knovia --shell /usr/sbin/nologin knovia
fi
sudo install -m 0755 bin/knovia /usr/local/bin/knovia
sudo install -m 0644 etc/knovia.json /etc/knovia.json
sudo install -m 0644 service/knovia.service /etc/systemd/system/knovia.service
sudo systemctl daemon-reload
sudo systemctl enable --now knovia.service
```

示例配置默认监听 `127.0.0.1:8080`。systemd 会创建默认数据目录 `/var/lib/knovia`。使用其他目录时，授予 `knovia` 用户读写权限。升级时可沿用已有配置及数据目录。[systemd StateDirectory 文档](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#StateDirectory=)

| 配置项 | 用途 |
| --- | --- |
| `listen` | HTTP 监听地址 |
| `data` | 数据目录，配置中的相对路径基于配置文件所在目录 |
| `base_path` | 对外子路径，如 `/knovia` |
| `secure_cookie` | 通过 HTTPS 访问时设为 `true` |

配置修改后运行 `sudo systemctl restart knovia.service`。可以使用 `sudo journalctl -u knovia.service -f` 查看日志。

## 数据目录

```text
data/
  knovia.db
  knovia.db-wal
  knovia.db-shm
  uploads/
  documents/<页面 ID>/<版本 ID>/page.md
  documents/<页面 ID>/<版本 ID>/state.json
```

SQLite 保存元数据、搜索索引与文档版本引用。Markdown 可离线阅读，状态文件保留富文本和协作内容。附件由下载接口授权访问，原文件集中存放在 `uploads/`。

从使用页面级公开链接、没有记录分享人的旧版本升级时，全部旧地址永久失效。若原版本已记录分享人，升级会撤销由非页面创建者发出的链接。页面创建者自己的链接保留原地址，范围重置为仅本页。需要公开章节时，由创建者重新打开「分享」，勾选「包含我创建的子页面」，再按需邀请其他章节的作者。在「空间概览 → 站外分享」中可以查看和撤销链接。

更名升级时，先停止现有服务，然后将 Knovia 配置指向原 `data` 目录或已备份的完整数据副本。程序会原地识别旧数据库及其 SQLite 日志。新实例和新备份使用 `knovia.db`。使用原访问地址时，浏览器中已保存的草稿会在首次打开时迁移。

## 备份和恢复

停止实例后生成备份，输出路径使用尚不存在的文件名。

```sh
./knovia -data ./data -backup ./knovia-backup.zip
```

解压后先打开 `reading/目录.md`。`reading/pages/` 是可直接用 Markdown 阅读器打开的页面树，附件统一位于 `reading/files/`。保留两者的相对位置。在同一个备份中的本地页面和附件可离线访问。在线嵌入依赖外部服务。

恢复整站时，把 ZIP 中的 `data/` 解压到新目录，使用 `-data` 指向该目录启动。该目录同时包含 SQLite 快照、文档与附件。整理数据时停止应用，避免复制期间有编辑提交。备份包含账号和私有文档，应按原数据的权限保存。

升级旧实例前，先停止服务并归档整个旧数据目录。新版本首次启动时保存 `knovia-before-file-storage.db`，随后分批迁移正文与历史。回滚旧二进制时恢复升级前归档。升级后的新编辑应先用新版本备份保存。

## 反向代理的 URL 前缀

如果外部入口是 `https://example.com/knovia/index.html`，而代理把请求转给 `http://127.0.0.1:8080/index.html`，使用以下启动参数。

```sh
./knovia -listen 127.0.0.1:8080 -data ./data -base-path /knovia -secure-cookie
```

Nginx 配置放在终止 HTTPS 的 `server` 中。

```nginx
location = /knovia {
    return 308 /knovia/;
}

location /knovia/ {
    proxy_pass http://127.0.0.1:8080/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

`proxy_pass` 末尾的斜杠会将外部前缀剥离。程序也接受代理保留前缀的转发方式。前端资源、API、附件、页面路由和公开链接使用同一个外部前缀。Cookie 限定在该前缀。HTTPS 在代理终止时，`-secure-cookie` 仍会给 Cookie 设置 Secure。HTTP 本地测试可以省略该标记。根路径部署可省略 `-base-path`。
