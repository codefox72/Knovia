# Reading spaces with the API

[简体中文](api.md) · [Deployment](deployment.en.md) · [OpenAPI definition](../public/assets/openapi.json)

Use the API to look up published documents from an internal search tool or an on-call bot. Each credential belongs to the member who issued it. Select the spaces and operations needed for that integration. If the member loses access to a page, the credential loses it too. Restoring the member's rights also restores that access for valid, unrevoked credentials. To retire a credential permanently, revoke it.

## Enable access and issue a credential

1. A workspace administrator enables **Settings → System → API access**. It is off by default. See the [administrator setting](images/api-settings.png) in Chinese.
2. Open [**Settings → Account → API credentials**](images/api-issue.png). For example, enter “On-call handbook index” as the purpose, choose the on-call space and keep read-only access. Enable attachment access to search file names and contents or download files.
3. Choose an expiry in local time. The default is 30 days. A member may hold up to 10 active credentials, each covering at most 30 spaces and valid for up to 365 days.
4. Copy the complete value when it appears. It is shown only once. Save it in the calling application's secret manager. Keep it out of documentation, source code, URLs and logs. Leaving the page or switching tabs hides the complete value. You can still review the prefix, purpose, expiry and last use.

## Make a request

Include the path prefix of the deployment. For a site at `https://docs.example.org/wiki/`, the API base is `https://docs.example.org/wiki/api/v1/`. Send `Authorization: Bearer <credential>` over HTTPS. The API uses its own credentials independently of browser sessions and external sign-in.

The Node.js example below lists spaces. Have your runtime supply `KNOVIA_SITE` and `KNOVIA_TOKEN`. The example declines redirects and reports HTTP errors using only the status and request identifier.

```js
const base = new URL(process.env.KNOVIA_SITE)
if (base.protocol !== 'https:' || !process.env.KNOVIA_TOKEN) throw Error('Configure the HTTPS site and API credential')
if (!base.pathname.endsWith('/')) base.pathname += '/'
const response = await fetch(new URL('api/v1/spaces', base), {
  headers: { Authorization: 'Bearer ' + process.env.KNOVIA_TOKEN },
  redirect: 'error'
})
if (!response.ok) throw Error([response.status, response.headers.get('x-request-id')].join(' '))
const { spaces } = await response.json()
for (const space of spaces) console.log(space.id, space.name)
```

| GET path | Result | Access |
| --- | --- | --- |
| `spaces` | Space IDs and names | Only granted spaces where the owner is still a member |
| `search?space=1&q=handover` | Matches and a cursor for the next page | Filter by directory, kind and time. Attachment names and text also require download access |
| `pages/42` | Published title, revision, update time and body | Both the member and credential need read access. Draft revisions appear after publication |
| `pages/42?format=markdown` | Markdown export | Requires export permission. The `body` is intended for reading and omits automatic references and internal file URLs |
| `files/<file-id>` | Original file | Also requires download permission. Knovia checks the file and its current references |

Replace sample IDs with the actual ones. Search returns up to 30 results per page. When the response includes `nextCursor`, repeat the query with the same filters and add that value as `cursor`. Access is rechecked for each page. Repeat `space` to choose several spaces. Omitting it searches all accessible spaces granted to the credential. These endpoints are read-only. The service includes its OpenAPI definition at `assets/openapi.json`.

## Rotation and troubleshooting

- Rotating a credential invalidates its previous value immediately. To avoid an interruption, create a new one with the same or narrower scope, switch the application and revoke the earlier credential.
- Revocation applies to new requests and to files awaiting transfer. It cannot recall content already delivered to the application.
- Disabling API access revokes existing credentials. Issue new ones after re-enabling. Restored workspaces start with API access off. Verify members, spaces and permissions before enabling it again.
- For errors, keep the HTTP status, `code` and `requestId`. A 401 requires a valid credential. A 400 indicates an invalid request. A 404 can mean the object is unavailable or outside your access. Each credential allows up to 60 calls per minute. The server also limits requests by source. For a 429, wait for the interval in `Retry-After`.
- The owner receives [in-app notifications](notifications.en.md) about credential changes and certain failures. For troubleshooting, share the request identifier and omit the credential value and document content.
