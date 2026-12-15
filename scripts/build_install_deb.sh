#!/usr/bin/env bash
set -euo pipefail

usage() { printf '用法: %s [输出目录]\n' "${0##*/}"; }
if [[ ${1:-} == --help || ${1:-} == -h ]]; then usage; exit 0; fi
if (( $# > 1 )); then usage >&2; exit 2; fi
if ! command -v dpkg-deb >/dev/null && ! command -v bsdtar >/dev/null; then
  printf '打包需要 dpkg-deb 或 bsdtar。\n' >&2
  exit 1
fi

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
output=${1:-"$root/release"}
mkdir -p -- "$output"
output=$(cd -- "$output" && pwd -P)
work=$(mktemp -d "$output/.knovia-deb.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
umask 022

# The release builder cross-compiles the service and embeds its assets and licenses.
"$root/scripts/package-linux-amd64.sh" "$work"
tar -xzf "$work/knovia-linux-amd64.tar.gz" -C "$work" bin/knovia etc/knovia.json service/knovia.service
stage="$work/package"
prefix="$stage/opt/knovia"
mkdir -p -- "$stage/DEBIAN" "$prefix/bin" "$prefix/config" "$prefix/service"
install -m 0755 "$work/bin/knovia" "$prefix/bin/knovia"
mkdir -p "$stage/usr/share/doc/knovia"
install -m 0644 "$root/LICENSE" "$stage/usr/share/doc/knovia/copyright"
install -m 0644 "$work/etc/knovia.json" "$prefix/config/knovia.json.sample"
install -m 0644 "$work/service/knovia.service" "$prefix/service/knovia.service.sample"

version=$(TZ=Asia/Shanghai date +%y.%m.%d)
filename="knovia_${version}_amd64.deb"
cat > "$stage/DEBIAN/control" <<EOF
Package: knovia
Version: $version
Architecture: amd64
Maintainer: Knovia <root@localhost>
Section: web
Priority: optional
Installed-Size: $(du -sk "$prefix" | awk '{print $1}')
Suggests: unar
Description: Self-hosted collaborative knowledge base
 Knovia serves pages, attachments and document history from a single executable.
EOF

if command -v dpkg-deb >/dev/null; then
  dpkg-deb --root-owner-group -Zgzip --build "$stage" "$work/$filename"
else
  # macOS ships bsdtar, which can write both the Debian ar container and its tar members.
  export COPYFILE_DISABLE=1
  archive_opts=(--format ustar --uid 0 --gid 0 --uname root --gname root --no-xattrs --no-acls --no-fflags)
  printf '2.0\n' > "$work/debian-binary"
  bsdtar -czf "$work/control.tar.gz" "${archive_opts[@]}" -C "$stage/DEBIAN" ./control
  bsdtar -czf "$work/data.tar.gz" "${archive_opts[@]}" -C "$stage" ./opt ./usr
  bsdtar -cf "$work/$filename" --format arsvr4 --uid 0 --gid 0 -C "$work" debian-binary control.tar.gz data.tar.gz
fi

mv -f -- "$work/$filename" "$output/$filename"
printf 'Debian 安装包已生成 %s\n' "$output/$filename"
