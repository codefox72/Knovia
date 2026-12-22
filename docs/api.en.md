# Reading and updating content with the API

[简体中文](api.md) · [Deployment](deployment.en.md) · [OpenAPI definition](../public/assets/openapi.json)

Use the API to look up published documents from an internal search tool or an on-call bot. Each credential belongs to the member who issued it. Select the spaces and operations needed for that integration. If the member loses access to a page, the credential loses it too. Restoring the member's rights also restores that access for valid, unrevoked credentials. To retire a credential permanently, revoke it.

## Enable access and issue a credential

1. A workspace administrator enables **Settings → Workspace → API access**. It is off by default. See the [administrator setting](images/api-settings.png) in Chinese.
2. Open [**Settings → Personal → API credentials**](images/api-credentials.png) and select [**New credential**](images/api-issue.png). For example, enter “On-call handbook index” as the purpose, choose the on-call space and keep read-only access. Enable attachment access to search file names and contents or download files.
3. Choose an expiry in local time. The default is 30 days. A member may hold up to 10 active credentials, each covering at most 30 spaces and valid for up to 365 days.
4. Select **Create credential**. On the [one-time result page](images/api-result.png), select **Copy credential**, store the value in the calling application's secret manager, then return to the list. Keep it out of documentation, source code, URLs and logs. Leaving the page or switching tabs hides the complete value. You can still review the prefix, purpose, expiry and last use.

## Make a request

Include the path prefix of the deployment. For a site at `https://docs.example.org/wiki/`, the API base is `https://docs.example.org/wiki/api/v1/`. Send `Authorization: Bearer <credential>` over HTTPS. The API uses its own credentials independently of browser sessions and external sign-in.

This Node.js example searches the first authorized space for “handoff” and reads the first matching page. Have your runtime supply `KNOVIA_SITE` and `KNOVIA_TOKEN`. The example declines redirects and reports HTTP errors using only the status and request identifier.

```js
const base = new URL(process.env.KNOVIA_SITE)
if (base.protocol !== 'https:' || !process.env.KNOVIA_TOKEN) throw Error('Configure the HTTPS site and API credential')
if (!base.pathname.endsWith('/')) base.pathname += '/'
async function get(path) {
  const response = await fetch(new URL('api/v1/' + path, base), {
    headers: { Authorization: 'Bearer ' + process.env.KNOVIA_TOKEN },
    redirect: 'error'
  })
  if (!response.ok) throw Error([response.status, response.headers.get('x-request-id')].join(' '))
  return response.json()
}
const { spaces } = await get('spaces')
if (spaces.length) {
  const query = new URLSearchParams({ space: spaces[0].id, q: 'handoff' })
  const { results } = await get('search?' + query)
  if (results.length) {
    const page = await get('pages/' + results[0].id)
    console.log(page.id, page.title)
  }
}
```

| GET path | Result | Access |
| --- | --- | --- |
| `spaces` | Space IDs and names | Only granted spaces where the owner is still a member |
| `search?space=1&q=handover` | Matches and a cursor for the next page | Filter by directory, kind and time. Attachment names and text also require download access |
| `pages/42` | Published title, revision, update time and body | Both the member and credential need read access. Draft revisions appear after publication |
| `pages/42?format=markdown` | Markdown export | Requires export permission. The `body` is intended for reading and omits automatic references and internal file URLs |
| `files/<file-id>` | Original file | Also requires download permission. Knovia checks the file and its current references |

Replace sample IDs with the actual ones. Search returns up to 30 results per page. When the response includes `nextCursor`, repeat the query with the same filters and add that value as `cursor`. Access is rechecked for each page. Repeat `space` to choose several spaces. Omitting it searches all accessible spaces granted to the credential. These endpoints are read-only. The service includes its OpenAPI definition at `assets/openapi.json`.

## Allow an application to create or update pages

Suppose an on-call bot creates a daily handover entry and records the result once the handover is complete. Issue a credential for the on-call space. Under [Write access](images/api-write-scopes.png), select **Create plain text pages** and **Update plain text pages**. Rotating existing read-only credentials keeps them read-only. Each request must satisfy both the selected scopes and the member's current permissions.

| Scope | Endpoint | Requirements |
| --- | --- | --- |
| `create` | `POST pages` | Send `space`, `title` and optional `parent` and `body`. Use 0 for the root. Requires create permission at the destination and an `Idempotency-Key` header |
| `update` | `PUT pages/42` | Supply the entire plain-text `body`. Include `title` only when changing it, which requires permission to edit properties. Use the `ETag` from a regular JSON read |
| `draft` | `POST pages/42/drafts` | Create, save or submit a review draft. Supply the published page's `ETag`. Saving and submitting also require the draft revision |
| `upload` | `POST pages/42/files` | Upload one file in a `multipart/form-data` field named `file`. For an editable draft, add `?draftId=123` and grant the `draft` scope. File size, permissions and quotas apply |

### Create a page and update it conditionally

Append the following code to the Node.js example above. Set `KNOVIA_SPACE` to the space ID. Assign a distinct `KNOVIA_JOB_ID` to each handover, such as `handover-2026-12-21-day`. Reuse the same key and request body for retries. This example creates and updates a real page, so use a test space when trying it out.

```js
const space = Number(process.env.KNOVIA_SPACE)
const job = process.env.KNOVIA_JOB_ID
if (!Number.isSafeInteger(space) || space < 1 || !/^[A-Za-z0-9._:-]{1,128}$/.test(job || '')) {
  throw Error('Check KNOVIA_SPACE and KNOVIA_JOB_ID')
}
async function call(method, path, headers, data) {
  const r = await fetch(new URL('api/v1/' + path, base), {
    method,
    redirect: 'error',
    headers: {
      Authorization: 'Bearer ' + process.env.KNOVIA_TOKEN,
      'Content-Type': 'application/json',
      ...headers
    },
    body: JSON.stringify(data)
  })
  if (!r.ok) throw Error([r.status, r.headers.get('x-request-id')].join(' '))
  return { data: await r.json(), etag: r.headers.get('etag') }
}
const entry = { space, parent: 0, title: 'On-call handover', body: 'Pending' }
const created = await call('POST', 'pages', { 'Idempotency-Key': job }, entry)
const path = 'pages/' + created.data.id
const current = await call('GET', path)
if (current.etag && current.data.body === entry.body && current.data.title === entry.title) {
  await call('PUT', path, { 'If-Match': current.etag }, { body: 'Handover completed' })
}
```

- A create key is specific to the credential. Use 1–128 ASCII letters, digits, dots, underscores, colons or hyphens. The initial call returns 201. Repeating the same creation request returns 200 and the original page ID. Reusing the key for different content returns 409.
- Preserve the double quotes around the `ETag` when sending it as `If-Match`. A missing precondition returns 428. A stale version returns 412. Read the current document and reconcile differences before trying the update again.
- Supply plain text with LF line breaks. The title limit is 240 characters, the body limit is 4,096 lines, and the JSON request limit is 1 MiB. A 422 means a replacement may lose formatting, diagrams, tasks or collaborative state. Use the editor for these documents.
- A request, upload or quota limit returns 413. Insufficient temporary storage returns 507. A successful upload returns the file ID, name and media type. It leaves the document body unchanged. Downloading requires access to published material that references the file.
- For a 405, check the HTTP method and the credential's write scopes. A 404 can mean the member has lost access to the page.

### Submit a draft for review

Updating a page that requires review returns 409. For each of the following steps, send JSON to `pages/42/drafts` with the published page's version in `If-Match`. Replace the draft ID and revision with the values from the preceding response.

1. Create a draft from the published page with `{"action":"create"}`. Omitting `body` starts the draft at revision 1.
2. Save it with `{"action":"save","draftId":123,"revision":1,"body":"Checked the on-call record"}`.
3. Submit it with `{"action":"submit","draftId":123,"revision":2,"note":"Please review the record"}`. The reviewer receives an in-app notification. The published page and regular search results change only after publication.

## Rotation and troubleshooting

- **Rotation does not extend the expiry date.** The previous key stops working immediately. Spaces, permissions and the expiry date stay the same.
- **Expired credentials cannot be rotated.** Create a new credential and update the application. To avoid an interruption, create a new credential with the same or narrower scope before expiry, switch the application, verify access and revoke the old credential.
- Revocation applies to new requests and to files awaiting transfer. It cannot recall content already delivered to the application.
- Disabling API access revokes existing credentials. Issue new ones after re-enabling. Restored workspaces start with API access off. Verify members, spaces and permissions before enabling it again.
- For errors, keep the HTTP status, `code` and `requestId`. A 401 requires a valid credential. A 400 indicates an invalid request. A 404 can mean the object is unavailable or outside your access. Each credential allows up to 60 calls per minute. The server also limits requests by source. For a 429, wait for the interval in `Retry-After`.
- The owner receives [in-app notifications](notifications.en.md) about credential changes and certain failures. For troubleshooting, share the request identifier and omit the credential value and document content.
