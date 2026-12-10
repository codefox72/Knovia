# Docmost 迁移

工作区成员可以登录。空间成员名单决定普通成员能进入哪些空间，在「空间设置 → 管理空间成员」维护。页面「更多 → 页面权限」支持用户和用户组授权。页面没有匹配的授权时，从最近的上级页面继续查找，最后使用所在空间的页面默认权限。同一层命中的授权取最高权限。新空间的页面默认不可查看，工作区管理员和空间管理员始终可以编辑。设置页面授权后，其所在分支的公开分享会关闭。

升级已有数据时，原先可进入空间的用户会写入空间成员名单。旧私有空间中的成员和组授权同时转到该空间已有根页面并由子页继承。新根页面使用页面默认权限。Docmost 转换会导入空间成员，并把原空间角色转成已有根页面的授权。Docmost 受限页面需要同时通过所有受限上级，因此转换工具为这些页面生成逐用户授权，保留迁移时的访问结果。之后可在页面权限中重新配置用户组授权。

## 准备暂存目录

在项目目录构建服务器二进制。以下架构适用于 `uname -m` 为 `x86_64` 的 Linux，ARM64 服务器用 `GOARCH=arm64`。

```sh
npm run build
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 ./scripts/build-knovia.sh -o release/knovia-migration-preview
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o release/knovia-import-docmost ./cmd/knovia-import-docmost
```

将两个二进制和 `scripts/export-docmost.sql` 复制到服务器上此前创建的私有备份目录。下列命令假定当前目录就是该目录，已有 `docmost.pgdump`、`storage.tar`、`docmost.tar` 和可选的目标备份 `knovia-before.tar`。示例中的目标备份将应用数据保存在归档的 `data/` 目录。若归档使用其他目录，`-base` 应指向实际包含数据库的目录。如备份已生成校验文件，先运行 `sha256sum -c SHA256SUMS`。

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
tar -xf knovia-before.tar -C target-copy

./knovia-import-docmost -source source.jsonl \
  -storage storage-copy -storage docmost-copy \
  -base target-copy/data -output staged
```

没有目标备份且要生成全新实例时，省略目标备份解包和 `-base`。原备份和现有实例不会被写入。输出目录必须尚不存在。已有目标页面的备份暂不支持合并。若页面中使用源站绝对链接，可传入 `-source-host`，值使用页面 URL 中的主机名和可选端口。

## 验证与切换

先运行 `./knovia-migration-preview -data "$PWD/staged" -listen 127.0.0.1:18080`，用 SSH 转发在本地访问。核对转换报告、账号原密码登录、普通用户对受限页面和附件的访问，以及页面、评论和历史数量。MFA 已启用或源备份含多个工作区时工具会停止，须先确定等价配置。已有公开链接在暂存库中关闭。报告列出原有页面锁、跳过的非页面附件和需要人工复核的富文本节点。页面、空间及附件显示效果应通过实际备份抽查。

验收后停止目标进程，保留原数据目录及旧二进制作为回滚副本。把暂存目录放到目标配置的 `data` 路径，并确保目录由目标服务用户拥有，然后用支持页面权限的新二进制启动。回滚时用旧二进制和原数据目录成对恢复，避免旧服务忽略新权限。
