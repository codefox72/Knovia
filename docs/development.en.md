# Development and testing

[简体中文](development.md) · [English documentation](../README.en.md#documentation)

Run commands at the repository root. Examples use a POSIX shell. Release scripts also require Bash. See the [README](../README.en.md#quick-start) for build requirements.

## Build

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

`make build` uses `npm ci` to install locked dependencies, generates `dist/` and compiles the Go program. Since `main.go` embeds the frontend through `go:embed`, generate `dist/` before running `go build .` directly for the first time.

| Directory | Contents |
| --- | --- |
| `internal/knovia/` | HTTP endpoints, SQLite, permissions, document versions, attachments and email jobs |
| `web/` | Browser interface, editor, collaboration and settings |
| `public/assets/` | Application icons and Office preview page |
| `cmd/knovia-import-docmost/` | Offline migration command |
| `scripts/` | Editor assets, license inventory and Linux packaging |
| `deploy/` | Sample JSON configuration and systemd service |
| `tests/` | Playwright tests, mock mail service and test files |

For frontend changes with dependencies already installed, run `npm run build`. Run `./scripts/build-knovia.sh -o knovia` to embed the new assets. The version is the Beijing build date in `yy.mm.dd` format. Direct builds with `go build` use `dev`.

## Translation files

The server sets the HTML language from the account override or workspace default. English (`en`) is the initial default. Simplified Chinese (`zh-CN`) supplies the source strings. Add browser messages with `t('保存')` or a tagged template in [web/i18n.js](../web/i18n.js). Add matching entries in [English](../web/locales/en.js) and [Traditional Chinese](../web/locales/zh-TW.js). Number template substitutions from `{0}`. Translate the template before inserting user content.

Server strings and mail templates use [messages.json](../internal/knovia/messages.json). Preserve Go format verbs and line breaks. The language tests cover preferences, inheritance, template substitutions and the browser workflow.

## Tests

```sh
make frontend
go vet ./...
go test -race ./...
npx playwright install chromium
npm test
```

If Chrome is already installed, set `KNOVIA_CHROME` to the absolute path of its executable to skip the browser download. Once the browser is available, `make test` rebuilds the frontend and runs Go race tests and browser tests. Use `make check` for Go formatting and static analysis.

Browser tests start independent services in temporary directories. Registration, invitation and notification tests use a local SMTP stub. After changing permissions or collaboration logic, you can run focused tests first.

```sh
go test ./internal/knovia -run 'Test(SpaceCreation|SpaceCreator|ReadPool)'
node --test tests/admin-settings.test.js tests/space-settings.test.js
```

## Editor assets

The [asset script](../scripts/bundle-assets.mjs) copies Excalidraw fonts and the static Draw.io editor into the build directory. Draw.io releases are cached by version in `$XDG_CACHE_HOME/knovia/`, which defaults to `~/.cache/knovia/`. If GitHub Releases is unavailable, point `KNOVIA_DRAWIO_WAR` to a previously downloaded `draw.war`. Both sources use the same SHA-256 check.

## Copyright and license inventory

At build time, the [inventory generator](../scripts/licenses.mjs) reads notices from installed npm packages, Go modules, Draw.io and fonts. It creates `dist/assets/licenses/index.json` and local text files. The inventory depends on the platform and installed development dependencies. Release scripts use `npm ci --omit=dev`, which excludes test-only Playwright.

When upgrading dependencies, check bundled upstream notices, especially for projects with no license file, an author credit alone or additional terms. Verify copyrights, versions, license links and local texts for that build under **Settings → About → Open source components**.
