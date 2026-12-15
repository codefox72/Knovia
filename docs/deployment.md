# 部署与维护

[English](deployment.en.md) · 简体中文

每个工作区使用一个独立的数据目录。首次启动时只监听本机，创建管理员后再开放团队访问。

## 在本机运行

从源码构建需要 Go 1.26.4 或更高版本、Node.js 22.12 或更高版本、npm、Make、curl 和 unzip。构建资源的缓存位置见[开发指南](development.md#编辑器资源)。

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
| `secure_cookie` | `-secure-cookie` | 浏览器通过 HTTPS 访问时启用，包括由代理终止 TLS 的情况 |

SMTP 和自行注册在工作区内配置，详见[注册与通知](notifications.md)。

## 反向代理

如果访问入口是 `https://example.com/knovia/`，可以这样启动服务。

```sh
./knovia -listen 127.0.0.1:8080 -data ./data -base-path /knovia -secure-cookie
```

把以下配置放在负责 HTTPS 的 Nginx `server` 中。保留浏览器访问的 Host，并转发 WebSocket 升级请求。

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

示例中的 `proxy_pass` 末尾有斜杠，代理会剥离路径前缀。Knovia 也接受保留前缀的请求。站点地址、代理路径和 `base_path` 应保持一致。仅在本机通过 HTTP 测试时，使用默认的 `secure_cookie: false`。

## 备份与恢复

先停止使用该数据目录的实例。`-backup` 的目标文件必须尚不存在。以下命令以本地目录为例。

```sh
./knovia -data ./data -backup ./knovia-backup.zip
unzip -t ./knovia-backup.zip
```

若使用上面的 systemd 配置，可以用服务账号生成备份。备份完成后把文件转存到独立位置。备份包含账号、私有文档和邮件配置，应限制访问。

```sh
sudo systemctl stop knovia.service
sudo -u knovia /opt/knovia/bin/knovia -config /opt/knovia/config/knovia.json \
  -backup "/var/lib/knovia/knovia-backup-$(date +%Y%m%d-%H%M%S).zip"
sudo systemctl start knovia.service
```

备份中的 `data/` 包含数据库快照、文档版本和附件。`reading/目录.md` 是离线阅读入口，解压时请保留 `reading/pages/` 和 `reading/files/` 的相对位置。

恢复时解压到新目录，先在独立端口验证登录、权限、文档和附件。恢复的工作区可能含有待发送邮件，请在隔离环境中做恢复演练。

```sh
unzip knovia-backup.zip -d restored
./knovia -listen 127.0.0.1:18080 -data ./restored/data
```

## 升级

停服后保留旧程序、配置和完整的数据目录副本。启动新版时沿用原数据目录，程序会自动执行数据库升级。完成后检查管理员和普通成员登录、受限页面、站外分享及附件。回滚时同时恢复旧程序和升级前的数据副本。

旧实例可能使用 `wiki.db`。程序会在原目录识别旧数据库及其日志，新实例和新备份使用 `knovia.db`。从未记录分享人的旧版本升级时，请重新核对原有链接并按需创建新分享。

## 附件预览

Office 预览组件随程序发布。DOCX、XLSX 和 PPTX 文件超过 5,000 个归档条目或 128 MiB 展开大小时，可直接下载原件。

ZIP 目录预览由程序提供。预览 7z 和 RAR 目录需要服务账号能在 `PATH` 中找到 `lsar`。Debian 和 Ubuntu 可安装 `unar`，macOS 可运行 `brew install unar`。未安装时仍可下载原件。
