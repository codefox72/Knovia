# Storage and collaboration

[简体中文](architecture.md) · [English documentation](../README.en.md#documentation)

One Knovia process manages one workspace. A workspace contains spaces, each with its own members and page tree. A process lock protects the data directory. Run only one instance per directory.

## Data layout

| Path | Contents |
| --- | --- |
| `knovia.db` | Accounts, sessions, membership, page trees, permissions, comments, search text, version references and notifications |
| `documents/<page ID>/<version ID>/page.md` | Markdown for that version |
| `documents/<page ID>/<version ID>/state.json` | Rich text and collaboration state |
| `uploads/` | Original attachments, diagram sources and previews |

SQLite determines the current version and who can see it. Editing individual version files by hand can leave the document, search index and collaboration state inconsistent. Use a [workspace backup](deployment.en.md#backup-and-restore) to move an instance.

## How an edit is saved

1. The browser uses Tiptap for editing and Yjs for collaboration. A save request includes the revision number, editing epoch, full state, HTML and searchable text.
2. The server prepares new version files. Inside a transaction, it rechecks permissions, epoch and revision before updating the version reference and search content.
3. After commit, the server broadcasts the revision over WebSocket. Clients apply the incremental update when they can validate it. Otherwise they fetch the full state. They also resynchronize after a disconnection.
4. When two clients submit against the same revision, the second may receive HTTP 409. The editor reads the latest content, merges the Yjs state and retries.

An authenticated workspace session advertises `pageSaveGzip`. The editor tries the browser's gzip encoder on larger collaborative saves to live pages. It sends ordinary JSON if the capability or encoder is missing, compression fails locally, or the result is larger. Review drafts and source replacements keep their existing format. A reverse proxy must pass the request body and `Content-Encoding` together. Test a long page through the proxy after upgrading.

The [save handler](../internal/knovia/page_save.go) checks access before decompressing. Both the request and the expanded JSON have a 24 MiB limit. The server checks permissions and revisions again before committing. For gzip uploads with nonempty HTML, text and Yjs state, clients can request a compact acknowledgment.

| Saved fields | `X-Knovia-Page-Ack: 1` | `X-Knovia-Page-Ack: 2` |
| --- | --- | --- |
| All three match the submission | Metadata and `submittedContent: true` | Same as v1 |
| Only HTML changed during sanitization | Full page | Metadata, sanitized HTML and `submittedBodyAndState: true` |
| Other changes | Full page | Full page |

Missing and unknown versions receive a full page. The editor checks the reply and reconstructs only confirmed fields from the original submission. Later edits remain dirty. Conflicts still return the current page for merging.

Current clients send `X-Knovia-Page-Ack: 3.<32 lowercase hex digits>`. A fresh random ID for each attempt distinguishes saves based on the same revision. Both v3 compact responses add `saveAck` to the v2 format. Its value must equal the exact request header. A full page still works if the client cannot generate a random ID, a proxy removes the header or an older server does not recognize v3. Older clients can continue using the first two versions.

For compressed saves, the editor checks the acknowledgment, revision, collaboration state and title before clearing the matching draft. Another tab can change the account language. When the submitted title is blank, the editor accepts the default title in any supported language. Other titles must match the submission.

Restoring an earlier version increments the editing epoch. Unsubmitted changes in old tabs cannot overwrite the restored document. Users can export their local drafts from the original browser. Search and read-only views use the text and HTML submitted by the editing client. Markdown export simplifies some complex formatting.

When a legacy client replaces a document using only HTML, the server records the base revision as `htmlBase` in that version's `state.json`. Later collaborative saves preserve it. An editor that missed both the replacement and subsequent Yjs edits keeps drafts from the previous base separate for export. The marker cannot reconstruct missing history from before the upgrade or identify a valid nonempty Yjs state submitted directly from an unrelated document.

See [page saves](../internal/knovia/pages.go), [version files](../internal/knovia/document_store.go), [collaboration broadcasts](../internal/knovia/collaboration.go) and the [editor](../web/editor.js).

## SQLite and concurrency

Knovia enables foreign keys and WAL. The write pool has one connection and the read-only pool has up to three. Document searches can use at most two, leaving capacity for short requests such as session checks. Read connections use `mode=ro` and `query_only`. Both pools use a five-second busy timeout. Writes queue up. The application resolves version conflicts when multiple editors work on one page.

Bulk imports and copies prepare files first, then validate the source and destination before publishing. Uploads write the file and recheck permissions before committing metadata. Downloads check page access or the scope of the current public link.

To diagnose latency, compare connection wait counts and cumulative wait times in the [SQLite logs](../internal/knovia/sqlite_metrics.go) with operation durations. Logs count requests over roughly a minute. P95 and P99 use up to the latest 128 samples per operation. Write queue time is recorded separately from transaction execution time.

[Concurrency tests](../internal/knovia/sqlite_concurrency_test.go) cover slow clients, concurrent edits, permission revocation, canceled exports and busy databases. [Read pool tests](../internal/knovia/sqlite_read_pool_test.go) check connection settings, parallel reads and writes, and presence updates.

## Deployment under a subpath

The entry HTML sets the browser base URL from `-base-path`. Frontend requests, session cookies and public links use this prefix. Stored internal links retain their internal paths. The proxy can preserve or strip the prefix. See [Reverse proxy](deployment.en.md#reverse-proxy).
