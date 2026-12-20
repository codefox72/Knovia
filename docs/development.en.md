# Development and testing

[简体中文](development.md) · [English documentation](../README.en.md#documentation)

Run commands at the repository root. Examples use a POSIX shell. Release scripts also require Bash. See the [README](../README.en.md#quick-start) for build requirements.

The [implementation and verification tracker](implementation-2026-12-20.md) lists feature coverage, measured performance and remaining environment checks in Chinese.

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

Sign-in, registration, invitation, password reset and protected share prompts import translation helpers from [entry-i18n.js](../web/entry-i18n.js). During the build, the [extraction script](../scripts/translation-keys.mjs) follows static imports from the entry point and the share password screen. It generates small files from the same dictionaries. Use literals or tagged templates here. For messages selected by error code, call `t('提示文字')` in each branch. Dynamically constructed keys can fail the build. The workspace and public document reader use the full dictionary.

After changing these messages or their dependencies, run `npm run build` and `node --test tests/language.test.js tests/entry-performance.test.js`. Check decoded sign-in script sizes for each language, the messages shown after third-party sign-in and the menus inside the workspace.

Server strings and mail templates use [messages.json](../internal/knovia/messages.json). Preserve Go format verbs and line breaks. The language tests cover preferences, inheritance, template substitutions and the browser workflow.

## Tests

```sh
make frontend
go vet ./...
go test -race -timeout 60m ./...
npx playwright install chromium
npm test
```

If Chrome is already installed, set `KNOVIA_CHROME` to the absolute path of its executable to skip the browser download. Once the browser is available, `make test` rebuilds the frontend and runs Go race tests and browser tests. Use `make check` for Go formatting and static analysis.

The Go race suite defaults to 60 minutes per package. Use `make GO_TEST_TIMEOUT=75m test` on slower machines. `npm test` runs up to three test files concurrently. Test workspaces allow 30 seconds for startup and one second per readiness probe. Page performance is measured separately.

Browser tests start independent services in temporary directories. Registration, invitation and notification tests use a local SMTP stub. After changing permissions or collaboration logic, you can run focused tests first.

```sh
go test ./internal/knovia -run 'Test(SpaceCreation|SpaceCreator|ReadPool)'
node --test tests/admin-settings.test.js tests/space-settings.test.js
```

## Startup and offline regression tests

`npm run build` splits the local frontend by entry point, language and feature. The [asset preparation script](../scripts/prepare-assets.mjs) creates `dist/static.json` and gzip representations. It keeps originals for range requests and clients that cannot use gzip. Only fingerprinted files listed by the bundler receive long-lived caching. Fixed URLs require revalidation. Entry HTML, sessions and private APIs remain non-storable. A tab keeps at most one directory snapshot and reuses it after the server rechecks current permissions.

Run `make build` for releases. With a complete `dist/`, `./scripts/build-knovia.sh -o knovia` verifies assets and compiles the server. Calling `go build` directly embeds the current directory without checking those assets. Keep the frontend and binary together when rolling back. External embeds, user-requested website previews and email still depend on their network services.

```sh
npm run build
node --test tests/asset-build.test.js tests/entry-performance.test.js tests/offline-assets.test.js
node --test tests/navigation-performance.test.js tests/editor-drafts.test.js
npm run test:performance
```

The [throttled test](../scripts/performance.mjs) uses a temporary database and signed-in Chromium with 80 ms latency, 10 Mbps down and 5 Mbps up. Each of 30 rounds checks the workspace JS and CSS budget of 500,000 bytes and verifies zero repeat transfers on a warm visit. The median limits for first open, revisit, navigation and entering edit mode are 1,300, 800, 400 and 400 ms respectively. The report also covers P95 and failed rounds. Use `KNOVIA_PERF_ROUNDS=3 npm run test:performance` for a smoke test. These timings cover first text and edit readiness. First keystroke latency, full diagram rendering and concurrent writes require separate measurements.

Local run on December 20, 2026 with Chromium 159 at 1440 × 900. The workspace contained 20 top-level pages. Timings in milliseconds cover the first two documents of 40 paragraphs each. The 1,200-paragraph document was outside the timed path. Workspace scripts and styles transferred 420,187 bytes on first open and zero on revisit. All 30 rounds succeeded.

| Action | 5b01078 median, 5 rounds | 8059204 median, 30 rounds | 8059204 P95 |
| --- | ---: | ---: | ---: |
| First open | 2,031 | 1,022.5 | 1,612 |
| Revisit | 1,951 | 513 | 528 |
| Navigate | 700 | 233 | 323 |
| Start editing | 604 | 231 | 321 |

The PDF preview tests exercise both browser capabilities, simulating the viewer flag when necessary. They check the preview frame, fallback message and download link in the modal and sidebar flows. They do not check PDF decoding. Set `KNOVIA_CHROME` to a full Chrome executable for an additional run. The Print to PDF action in the workspace and public reader waits for diagrams. The browser's native print menu may show source for diagrams that are still loading.

### Mobile viewport and long articles

```sh
KNOVIA_PERF_PROFILE=mobile npm run test:performance
KNOVIA_PERF_PROFILE=long npm run test:performance
```

Both profiles retain the 80 ms, 10/5 Mbps simulation and the asset size and cache checks. Mobile uses a 390 × 844 touch viewport, Chromium's 4× CPU slowdown and 40 paragraphs per article. Navigation timing starts after the drawer opens. Long uses a desktop viewport with 1,200 paragraphs in each of the first two articles. The extra `input` measurement starts at the synthetic insertion's `beforeinput` and checks the editor and local draft over two animation frames. The client goes offline before typing to preserve the server fixtures. This excludes upload, server save and input method composition. Both profiles report medians and P95 independently. Timing limits apply to the short desktop scenario.

On 2026-12-20, Chromium 159 completed all 30 rounds per profile against the application at `8dd427a`. The table shows median / P95 in milliseconds. The first workspace JS and CSS transfers totaled 420,617 bytes. Revisits reused all these assets. The profiles ran in sequence alongside some regression tests. Device emulation and different document lengths limit comparisons to real devices.

| Profile | Cold | Warm | Navigate | Edit | Offline input |
| --- | ---: | ---: | ---: | ---: | ---: |
| Desktop, 40 paragraphs | 991 / 1,026 | 494.5 / 517 | 224.5 / 241 | 224 / 241 | Unmeasured |
| Mobile simulation, 40 paragraphs | 1,146 / 1,165 | 527.5 / 532 | 230.5 / 238 | 241 / 257 | 18 / 21 |
| Desktop, 1,200 paragraphs | 1,229.5 / 1,245 | 711 / 740 | 525 / 557 | 492.5 / 525 | 29.5 / 32 |

Long-document navigation and entry into edit mode exceeded the short-document goal of 400 ms. First paragraph, edit readiness and local draft persistence have separate timings. Sustained typing, concurrent editing and full diagram rendering remain unmeasured here.

### Rerun after large page compression

The run on `58c4ecc` used the same device profiles, fixtures and network limits. All 30 rounds of each profile succeeded. Values are median / P95 in milliseconds. Workspace scripts and styles transferred 422,403 bytes on first open and zero on revisit.

| Profile | First open | Revisit | Navigation | Edit | Offline input |
| --- | ---: | ---: | ---: | ---: | ---: |
| Desktop, 40 paragraphs | 988 / 995 | 491 / 506 | 223 / 239 | 224 / 239 | Unmeasured |
| Mobile emulation, 40 paragraphs | 1,147.5 / 1,200 | 527.5 / 541 | 234.5 / 244 | 241 / 256 | 18 / 23 |
| Desktop, 1,200 paragraphs | 1,006.5 / 1,030 | 493 / 505 | 224 / 238 | 239.5 / 242 | 27 / 32 |

[Page responses](../internal/knovia/page_response.go) can use gzip on authenticated, workspace-checked GET requests for live pages. The combined HTML, searchable text and collaborative state must reach 8 KiB and the client must accept gzip. Responses with a share token, a range request or an existing encoding skip this step. When both encoders are busy, the server sends the original data immediately. Private responses retain `no-store`.

The long fixture contains many repeated paragraphs and compresses well. Navigation medians were close in this run. Results depend on the content, network and server load. Profiles ran sequentially on a single machine alongside other regression tests.

### Unthrottled loopback

Use `KNOVIA_PERF_NETWORK=loopback npm run test:performance` to skip network emulation. Transfer size and cache checks remain active. The default throttled profile also enforces the four median timing limits.

On `13560ee` with this test option added, all 30 short desktop rounds succeeded. Median / P95 in milliseconds were 106 / 128 for first open, 71 / 80 for revisit, 42.5 / 55 for navigation and 40 / 53 for edit. The server and browser ran on one machine. A LAN or a deployed site may behave differently.

### Concurrent reads, saves and online backup

Build the frontend first. By default the opt-in test creates 10,000 pages and 20,000 small files in temporary storage and can take over ten minutes. Prefix the first command with `KNOVIA_LOAD_PAGES=100` for a smoke test.

```sh
go test -tags knovia_load ./internal/knovia -run '^TestMixedWorkspaceLoad$' -count=1 -timeout 35m -v
go test ./internal/knovia -run '^$' -bench '^BenchmarkArchiveSmallFile$' -benchmem
```

Ten separate accounts participate. Three save their own pages, two run paged searches and five read. Each user has at most one outstanding request, with starts spaced at least 250 ms apart. After warming up, the test records medians and P95 before, during and after a backup. Clients continue sending requests until the backup finishes. The middle group only counts requests started within the backup call. Requests taking at least 500 ms are logged with their start time relative to the backup. Use `KNOVIA_LOAD_REPEATS=3` for three passes against one workspace. New edits accumulate between runs. One of every ten branches in a ten-level tree is restricted. A hidden branch is deliberately sorted first, and the first 30 visible IDs, parent IDs and complete paths are checked.

Timings include the HTTP handler, session and access checks. Network and browser time are excluded. File sizes, content length, disk performance and other processes affect the results. For memory measurements, compile with `go test -c -tags knovia_load -o /tmp/knovia-load.test ./internal/knovia`. From `internal/knovia` on macOS, run `/usr/bin/time -l /tmp/knovia-load.test -test.run '^TestMixedWorkspaceLoad$' -test.v -test.timeout 35m`. Peak resident memory covers the entire test process, including setup.

### Results for 10,000 pages

Local Apple M4 run on December 20, 2026. The server used `0342743`, continuous sampling from `b27b582` and additional timestamps for backup stages. The same workspace with ten-level branches, restricted pages, 10,000 pages and 20,000 small uploads was used for all three runs. Each cell shows P95 in milliseconds for **read / search / save**, in that order. Each before and after period included 200 reads, 80 searches and 120 saves. The three backup windows together contained 1,760 reads, 690 searches and 1,048 saves.

| Run | Before | During backup | After | Backup seconds | Save P95 vs. before |
| --- | --- | --- | --- | ---: | ---: |
| 1 | 17.7 / 333.0 / 496.0 | 5.3 / 180.3 / 127.7 | 9.8 / 445.4 / 361.2 | 29.4 | −74.2% |
| 2 | 28.7 / 144.0 / 94.4 | 31.0 / 176.4 / 112.3 | 15.3 / 551.4 / 555.1 | 20.5 | +19.0% |
| 3 | 20.9 / 417.0 / 245.7 | 17.0 / 273.2 / 163.0 | 34.8 / 150.3 / 71.3 | 42.5 | −33.7% |

Peak resident memory including setup was 217.3 MiB. Search P95 stayed below 500 ms during each backup but reached 551.4 ms after the second. The largest increase in save P95 was 19.0%. Baselines varied widely. A separate shorter sample of the start of a backup recorded 645 ms for search P95 and 605 ms for save P95. Other development tests ran on the same machine. Repeat on a dedicated host with representative documents and large uploads before drawing conclusions about production latency.

For a 512-byte input, `BenchmarkArchiveSmallFile` measured a reduction from 32,816 to 64 allocated bytes per copy. This measures only the copying step.

### Finding candidates for an ownership transfer

Run `go test ./internal/knovia -run '^TestHandoverCandidatesBoundQueriesFor1000Members100Pages$' -count=1 -v` to check the candidate count and SQL read count with 1,000 eligible members and 100 independent page permission boundaries. With the same synthetic data, one run of the original function performed 300,101 SQL reads in 24.28 seconds. The batched implementation performed three reads in about 3.26 milliseconds. Both timings exclude fixture setup, network, rendering and committing a transfer. The test checks results and query counts. Single-run timings are indicative only.

### Save latency with two authors

Run the [collaboration benchmark](../scripts/collaboration-performance.mjs) after building. Two signed-in Chromium contexts alternate edits in a temporary workspace using local SMTP, 80 ms latency and 10/5 Mbps down/up. The script excludes the first edit, measures 30 changes from text input through the last byte of the PUT response and checks when the other author sees each edit by polling at 20 ms. It verifies the complete saved text and the order of the first paragraph in both tabs. These numbers cover alternating writes with repeated sample text. Concurrent conflict resolution and real network variation need separate tests.

```sh
KNOVIA_PERF_PARAGRAPHS=40 node --test scripts/collaboration-performance.mjs
KNOVIA_PERF_PARAGRAPHS=1200 node --test scripts/collaboration-performance.mjs
```

Initial median / P95 · Chromium 159

| Paragraphs | Save (ms) | Visible to peer (ms) | PUT body (B) | Response body (B) |
| ---: | ---: | ---: | ---: | ---: |
| 40 | 546.5 / 864 | 491 / 854 | 20,322 / 20,826 | 21,437.5 / 21,946 |
| 1,200 | 2,046 / 2,583 | 1,563 / 2,097 | 597,558 / 598,082 | 621,868.5 / 622,395 |

With negotiated gzip uploads and compact acknowledgments · median / P95

| Paragraphs | Save (ms) | Visible to peer (ms) | PUT body (B) | Response body (B) |
| ---: | ---: | ---: | ---: | ---: |
| 40 | 499 / 585 | 440.5 / 600 | 2,406.5 / 2,526 | 465 / 510 |
| 1,200 | 570.5 / 780 | 528.5 / 797 | 42,924 / 43,134 | 465 / 510 |

Request sizes come from the browser's Content-Length header when available. Playwright can report zero for a binary Blob. Both sets of results include the autosave delay. The test text is highly repetitive. Real documents with varied content and long edit histories may compress less. The 20 ms polling interval and browser scheduling add noise to peer visibility times.

Run `KNOVIA_PERF_TEXT=mixed node --test scripts/collaboration-performance.mjs` to fill 1,200 paragraphs with the English and Chinese guides in this repository. Keep the files identical across runs. With guides from `88d6092` there were 1,199 distinct paragraphs. The uncompressed median was 2,356.5 ms to save, 1,686 ms until the peer saw the edit and 758,392 bytes uploaded. In `41cdd89` these fell to 1,552.5 ms, 883 ms and 257,240.5 bytes. The server escaped apostrophes in HTML and returned the complete response of 784,274.5 bytes in both runs. Each profile ran for 30 rounds.

After enabling partial acknowledgments (`26259a3`), all three fixtures completed another 30 rounds. The bilingual sample received sanitized HTML and reused the submitted text and Yjs state. Separate forced conflicts for both long documents passed the merge, per-author undo, redo and persistence checks on both clients and the server. Values below are median / P95.

| Paragraphs | Save (ms) | Visible to peer (ms) | PUT body (B) | Response body (B) |
| --- | ---: | ---: | ---: | ---: |
| 40 | 500 / 666 | 442.5 / 680 | 2,410 / 2,532 | 465 / 510 |
| 1,200 | 532.5 / 597 | 499 / 575 | 42,924 / 43,133 | 465 / 510 |
| 1,200 bilingual | 1,077.5 / 1,518 | 853.5 / 1,328 | 257,246 / 257,481 | 261,058.5 / 261,203 |

With per-attempt IDs in v3 (`adee399`), compact acknowledgments grew by 47 bytes. Each fixture completed 30 rounds with the same guides from `88d6092`. A startup timeout prevented the first bilingual run from collecting data. An isolated rerun succeeded. Both long documents passed forced conflict, merge and per-author undo/redo checks. Values are median / P95.

| Paragraphs | Save (ms) | Visible to peer (ms) | PUT body (B) | Response body (B) |
| --- | ---: | ---: | ---: | ---: |
| 40 | 499.5 / 947 | 441 / 964 | 2,418.5 / 2,529 | 512 / 557 |
| 1,200 | 573.5 / 937 | 532 / 945 | 42,887.5 / 43,121 | 512 / 557 |
| 1,200 bilingual | 1,109 / 1,432 | 884 / 1,232 | 257,245.5 / 257,482 | 261,105.5 / 261,250 |

Run `KNOVIA_PERF_CONFLICT=1 node --test scripts/collaboration-performance.mjs` for a separate conflict check. One author continues typing while their save waits. The other saves a different paragraph. The first writer must receive HTTP 409 and merge both changes. The test checks that undo and redo by the second author preserve the first author’s edits in storage and in both editors.

## Editor assets

The [asset script](../scripts/bundle-assets.mjs) copies Excalidraw fonts and the static Draw.io editor into the build directory. Draw.io releases are cached by version in `$XDG_CACHE_HOME/knovia/`, which defaults to `~/.cache/knovia/`. If GitHub Releases is unavailable, point `KNOVIA_DRAWIO_WAR` to a previously downloaded `draw.war`. Both sources use the same SHA-256 check.

Excalidraw 0.18.1 appends an external fallback to its local font URLs. The [Vite configuration](../vite.config.js) removes that step during production builds. A change to the dependency version, target file or matched code stops the build. Before an upgrade, check whether the new release can disable external fallbacks directly. After updating the build configuration, run `npm run build` and `node --test tests/offline-assets.test.js`. Confirm that local Latin and Chinese fonts load at both the root path and `/wiki` without any font policy violations. Save and reopen a drawing in the editor.

## Copyright and license inventory

At build time, the [inventory generator](../scripts/licenses.mjs) reads notices from installed npm packages, Go modules, Draw.io and fonts. It creates `dist/assets/licenses/index.json` and local text files. The inventory depends on the platform and installed development dependencies. Release scripts use `npm ci --omit=dev`, which excludes test-only Playwright.

When upgrading dependencies, check bundled upstream notices, especially for projects with no license file, an author credit alone or additional terms. Verify copyrights, versions, license links and local texts for that build under **Settings → About → Open source components**.
