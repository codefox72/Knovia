# Knovia

[简体中文](README.md) · English

Knovia is a self-hosted knowledge base for individuals and small teams. Write together in the browser, discuss changes, review drafts and share selected chapters with readers outside your workspace.

One Go executable runs one workspace. It includes the web interface, diagram editors and Office preview tools. The SQLite database, document versions and attachments live in one data directory. You can run Knovia without installing a database server or Node.js.

[Quick start](#quick-start) · [Deployment and backups](docs/deployment.en.md) · [Workspace guide](docs/workspace.en.md) · [Development and testing](docs/development.en.md) · [License](LICENSE)

![Knovia with the project tree, exhibition guide, table of exhibit areas and setup schedule](docs/images/workspace.en.png)

## Features

- **Organize documents** with page, branch and space templates. Filter by space, branch, tag or date, jump to a match or resume reading from recent pages.
- **Edit together** with rich text, Markdown, equations, code, tables, comments on selections and member mentions. Compare and restore previous versions.
- **Review and publish** drafts with other members. Readers can still see the last published version during review.
- **Maintain published pages** by checking broken links, updating tags in bulk and handing pages to another owner. Schedule verification and name important versions for retention.
- **Control access** through space membership, groups and page permissions. Select chapters and set an expiry for each external link. HTTPS sites can also require a separate password.
- In **Settings → System → Identity and sign-in**, **enable [third-party sign-in](docs/deployment.en.md#third-party-sign-in)** for activated members with GitHub OAuth 2.0 or OIDC. Members confirm their own links and retain their local permissions.
- Use [Webhook settings](docs/deployment.en.md#webhook) for HTTPS, Feishu, Mattermost, Slack and Rocket.Chat. For [direct messages](docs/notifications.en.md#direct-messages), members verify their identity and select which notifications to forward.
- [Space webhooks](docs/deployment.en.md#space-webhooks) route events by branch to Feishu groups, Mattermost, Slack, Rocket.Chat and signed HTTPS receivers. Each destination has independent tests, pausing and retries.
- **Import and export** Markdown and Notion exports. Export individual pages or entire branches as Markdown, HTML and attachments. Workspace backups also include an offline Markdown copy.
- **Choose your language** from English, Simplified Chinese and Traditional Chinese. Administrators set the default and members can override it in Preferences.

## Quick start

Run these commands at the repository root. Building requires Go 1.27.5 or later, Node.js 22.12 or later, npm, Make, curl and unzip. The first build downloads Go modules, npm dependencies and a verified Draw.io release.

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080) and create the first workspace administrator before opening access to others. English is the default. Choose another language during setup or later in [System settings](docs/workspace.en.md#language).

1. Invite colleagues under **Settings → Workspace → Members**, or start writing in the initial space.
2. To allow registration, set up SMTP and the public site URL under **Settings → System → Mail settings**, then enable registration in **System settings**. New registrations require approval by default. You can restrict email domains.
3. Set `-secure-cookie` behind an HTTPS reverse proxy. For a subpath, also set `-base-path`. See [Reverse proxy](docs/deployment.en.md#reverse-proxy).

`make build` compiles the frontend, bundles local dependencies and precompresses static files before building the executable. Rebuild after frontend changes. The workspace loads without third-party script hosts. External content embedded by users may still require network access.

## Deployment and backups

| Task | Command |
| --- | --- |
| Show build version | `./knovia -v` |
| Build a Linux amd64 archive | `./scripts/package-linux-amd64.sh` |
| Build a Debian amd64 package | `./scripts/build_install_deb.sh` |
| Back up a stopped workspace | `./knovia -data ./data -backup ./knovia-backup.zip` |
| Verify a backup and run an isolated restore drill | `./knovia -verify-backup ./knovia-backup.zip -drill` |

**Keep the complete data directory.** The database `knovia.db` holds metadata and version references. Restoring full documents also requires `documents/` and `uploads/`. Only one instance can open a data directory at a time.

## Documentation

| Guide | Topics |
| --- | --- |
| [Workspace guide](docs/workspace.en.md) | Languages, membership, permissions, review, external sharing, exports and trash |
| [Registration and notifications](docs/notifications.en.md) | Approval, allowed domains, in-app events and email subscriptions |
| [Deployment and maintenance](docs/deployment.en.md) | Linux installation, systemd, HTTPS proxy, upgrades and recovery |
| [Audit log](docs/deployment.en.md#checking-audit-events) | Trace permission changes, shares and exports by scope, filter events and manage retention |
| [Third-party sign-in](docs/deployment.en.md#third-party-sign-in) | Configuration examples, callback URLs, tests, activation, account linking and deactivation |
| [API access](docs/api.en.md) | Read published content and optionally create or update plain-text pages, submit drafts and upload files |
| [Knowledge base answers](docs/workspace.en.md#find-answers-in-published-sources) | Configure a model in AI settings, ask across documents, follow citations and ask follow-ups. External models require explicit approvals |
| [Migration from Docmost](docs/docmost-migration.en.md) | Backup conversion, permission checks and cutover |
| [Storage and collaboration](docs/architecture.en.md) | Version files, concurrency, synchronization and search |
| [Development and testing](docs/development.en.md) | Source tree, builds, browser tests and dependency inventory |

## Open source components and copyright

The table summarizes the main credits. The application lists full notices, versions and indirect dependencies.

| Purpose | Components | Upstream credits |
| --- | --- | --- |
| Service and networking | [Go](https://go.dev/), [x/crypto](https://pkg.go.dev/golang.org/x/crypto), [x/net](https://pkg.go.dev/golang.org/x/net), [x/sys](https://pkg.go.dev/golang.org/x/sys) | © 2009 The Go Authors |
| Database driver | [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) | © 2017 The Sqlite Authors |
| Rich text | [Tiptap](https://github.com/ueberdosis/tiptap), [ProseMirror](https://prosemirror.net/) | © 2025 Tiptap GmbH, © Marijn Haverbeke and other contributors |
| Collaboration | [Yjs](https://github.com/yjs/yjs) | © 2023 Kevin Jahns, Chair of Computer Science 5 (Databases & Information Systems), RWTH Aachen University |
| Markdown | [Goldmark](https://github.com/yuin/goldmark), [html-to-markdown](https://github.com/JohannesKaufmann/html-to-markdown), [Marked](https://github.com/markedjs/marked) | © Yusuke Inuzuka, Johannes Kaufmann, MarkedJS, Christopher Jeffrey and other contributors |
| HTML sanitization | [Bluemonday](https://github.com/microcosm-cc/bluemonday), [DOMPurify](https://github.com/cure53/DOMPurify) | © David Kitchen, Cure53 and other contributors |
| Diagrams | [Draw.io](https://github.com/jgraph/drawio), [Mermaid](https://github.com/mermaid-js/mermaid) | © JGraph Holdings Ltd, draw.io AG, Knut Sveidqvist |
| Whiteboard | [Excalidraw](https://github.com/excalidraw/excalidraw) | © 2020 Excalidraw |
| Equations and code | [KaTeX](https://github.com/KaTeX/KaTeX), [highlight.js](https://github.com/highlightjs/highlight.js), [lowlight](https://github.com/wooorm/lowlight) | © Khan Academy and other contributors, Ivan Sagalaev, Titus Wormer |
| Office previews | [@js-preview/docx](https://www.npmjs.com/package/@js-preview/docx), [@js-preview/excel](https://www.npmjs.com/package/@js-preview/excel), [pptx-preview](https://github.com/501351981/pptx-preview#关于授权) | The npm packages name `_hit757_` as author and include no separate copyright notice |
| Rendering | [React, React DOM](https://github.com/facebook/react) | © Facebook, Inc. and its affiliates |
| Build and test | [Vite](https://github.com/vitejs/vite), [Playwright](https://github.com/microsoft/playwright) | © VoidZero Inc. and Vite contributors, Microsoft Corporation |

Under **Settings → About → Open source components**, search by name, copyright holder or license to see versions, upstream notices and bundled license files for the current build. See [go.mod](go.mod) and [package-lock.json](package-lock.json) for build inputs.

Knovia uses the [Apache License 2.0](LICENSE). Third-party code, fonts and artwork retain their respective copyrights and licenses. The npm metadata for `pptx-preview` lists ISC. The upstream project also provides [source use terms](https://github.com/501351981/pptx-preview#关于授权).
