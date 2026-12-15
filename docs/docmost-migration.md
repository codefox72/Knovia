# 从 Docmost 迁移

[English](docmost-migration.en.md) · 简体中文

转换工具从 PostgreSQL 备份和附件归档读取数据，写入一个新的 Knovia 数据目录。迁移前保留原始备份。已有页面的 Knovia 工作区不能用作合并目标。

先确认源备份只包含一个工作区，并检查 MFA 使用情况。遇到多工作区或启用 MFA 的账号时，工具会停止。原公开链接在目标工作区中关闭，迁移后需要按需重新分享。

## 权限如何转换

Docmost 空间成员会加入对应的 Knovia 空间，原空间角色转换为现有根页面上的授权。对受限页面，工具综合各级上级限制，按用户写入迁移时实际生效的权限。之后修改源系统的组成员不会更新这些授权。

核对普通成员对页面和附件的访问后，可以在 Knovia 中重新设置用户组授权。新建根页面使用空间的页面默认权限。详见[成员与权限](workspace.md#成员与权限)。

## 准备暂存目录

在项目目录构建服务器二进制。以下架构适用于 `uname -m` 为 `x86_64` 的 Linux，ARM64 服务器用 `GOARCH=arm64`。

```sh
mkdir -p release
make frontend
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 ./scripts/build-knovia.sh -o release/knovia-migration-preview
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o release/knovia-import-docmost ./cmd/knovia-import-docmost
```

在服务器上新建一个仅迁移人员可读的目录，复制两个可执行文件和 [export-docmost.sql](../scripts/export-docmost.sql)，再放入以下备份。

- `docmost.pgdump` 是可以用 `pg_restore` 读取的 PostgreSQL 备份。
- `storage.tar` 和 `docmost.tar` 是存储卷与应用目录归档，用于查找附件。
- 可选的 `knovia-before.tar` 是停服后归档的空目标工作区。

示例中的目标备份将应用数据保存在归档的 `data/` 目录。若归档使用其他目录，`-base` 应指向实际包含数据库的目录。如备份已生成校验文件，先运行 `sha256sum -c SHA256SUMS`。

## 从备份转换

在服务器上的私有目录中执行以下命令。临时 PostgreSQL 容器仅用于恢复备份，使用 Docker 内的 Unix socket，不发布网络端口。

```sh
set -eu
umask 077
(
  pg=$(docker run --rm -d --network none -e POSTGRES_HOST_AUTH_METHOD=trust postgres:16-alpine)
  trap 'docker stop "$pg" >/dev/null' EXIT
  attempt=0
  until docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres -q; do
    attempt=$((attempt + 1))
    test "$attempt" -lt 30
    sleep 1
  done
  docker exec "$pg" createdb -U postgres docmost_restore
  docker exec -i "$pg" pg_restore -U postgres -d docmost_restore \
    --exit-on-error --no-owner --no-acl < docmost.pgdump
  docker exec -i "$pg" psql -XAtq -v ON_ERROR_STOP=1 -U postgres -d docmost_restore \
    < export-docmost.sql > source.jsonl
)

mkdir storage-copy docmost-copy target-copy
tar -xf storage.tar -C storage-copy
tar -xf docmost.tar -C docmost-copy
tar -xf knovia-before.tar -C target-copy  # 新建工作区时跳过

./knovia-import-docmost -source source.jsonl \
  -storage storage-copy -storage docmost-copy \
  -base target-copy/data -output staged
```

没有目标备份且要生成全新实例时，省略目标备份解包和 `-base`。原备份和现有实例不会被写入。输出目录必须尚不存在。已有目标页面的备份暂不支持合并。若页面中使用源站绝对链接，可传入 `-source-host`，值使用页面 URL 中的主机名和可选端口。

## 验证与切换

先运行 `./knovia-migration-preview -data "$PWD/staged" -listen 127.0.0.1:18080`，用 SSH 转发在本地访问。核对转换报告、账号原密码登录、普通用户对受限页面和附件的访问，以及页面、评论和历史数量。报告列出原有页面锁、跳过的非页面附件和需要人工复核的富文本节点。页面、空间及附件显示效果应通过实际备份抽查。

验收后停止目标进程，保留原数据目录及旧二进制作为回滚副本。把暂存目录放到目标配置的 `data` 路径，并确保目录由目标服务用户拥有，然后启动新版本。回滚时用旧二进制和原数据目录成对恢复，避免旧服务忽略新权限。
