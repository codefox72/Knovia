#!/usr/bin/env bash
set -euo pipefail

if [[ ${1:-} == --help || ${1:-} == -h ]]; then
  printf '用法: %s [输出目录]\n' "${0##*/}"
  exit 0
fi
if (( $# > 1 )); then
  printf '用法: %s [输出目录]\n' "${0##*/}" >&2
  exit 2
fi
for tool in go node npm tar unzip; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf '缺少构建工具 %s\n' "$tool" >&2
    exit 1
  fi
done

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
output=${1:-"$root/release"}
mkdir -p -- "$output"
output=$(cd -- "$output" && pwd -P)
work=$(mktemp -d "$output/.knovia-build.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

name=knovia-linux-amd64
source_dir="$work/source"
bundle="$work/bundle"
mkdir -p -- "$source_dir" "$bundle/bin" "$bundle/etc" "$bundle/service"

# Stage only build inputs. Local data, binaries and development dependencies are excluded.
cp -- "$root"/*.go "$root/go.mod" "$root/go.sum" "$root/index.html" "$root/LICENSE" \
  "$root/package.json" "$root/package-lock.json" "$root/vite.config.js" "$source_dir/"
cp -R -- "$root/internal" "$root/web" "$root/scripts" "$root/public" "$source_dir/"

(
  cd -- "$source_dir"
  npm ci --omit=dev --no-audit --no-fund
  npm run build
)

install -m 0644 -- "$root/deploy/knovia.json" "$bundle/etc/"
install -m 0644 -- "$root/deploy/knovia.service" "$bundle/service/"
install -m 0644 -- "$root/LICENSE" "$bundle/"

(
  cd -- "$source_dir"
  GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 KNOVIA_BUILD_LDFLAGS="-s -w" \
    ./scripts/build-knovia.sh -buildvcs=false -o "$bundle/bin/knovia"
)

COPYFILE_DISABLE=1 tar -C "$bundle" -czf "$work/$name.tar.gz" bin etc service LICENSE
mv -f -- "$work/$name.tar.gz" "$output/$name.tar.gz"
printf '发布包已生成 %s\n' "$output/$name.tar.gz"
