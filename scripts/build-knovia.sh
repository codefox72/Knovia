#!/bin/sh
set -eu

node --input-type=module -e 'import { verifyAssets } from "./scripts/prepare-assets.mjs"; verifyAssets("dist")'
build_version=$(TZ=Asia/Shanghai date +%y.%m.%d)
go build -trimpath -ldflags="${KNOVIA_BUILD_LDFLAGS:+$KNOVIA_BUILD_LDFLAGS }-X main.buildVersion=$build_version" "$@" .
