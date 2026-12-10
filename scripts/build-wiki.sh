#!/bin/sh
set -eu

build_version=$(TZ=Asia/Shanghai date +%y.%m.%d)
go build -trimpath -ldflags="${WIKI_BUILD_LDFLAGS:+$WIKI_BUILD_LDFLAGS }-X main.buildVersion=$build_version" "$@" .
