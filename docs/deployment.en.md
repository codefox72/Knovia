# Deployment and maintenance

[简体中文](deployment.md) · [English documentation](../README.en.md#documentation)

Give each workspace a separate data directory. On first startup, listen on localhost and create the administrator before opening access to the team.

## Run locally

Building from source requires Go 1.27.5 or later, Node.js 22.12 or later, npm, Make, curl and unzip. See [Editor assets](development.en.md#editor-assets) for cache locations.

```sh
make build
./knovia -listen 127.0.0.1:8080 -data ./data
```

The default URL is [http://127.0.0.1:8080](http://127.0.0.1:8080). For initial setup on a server, forward a local port over SSH. At runtime the application needs only the executable and a writable data directory.

## Linux amd64

Both build scripts require Bash and tar. Choose one installation method and follow the next section to enable the service.

### tar.gz release

Run `./scripts/package-linux-amd64.sh` at the repository root on the build host. Copy `release/knovia-linux-amd64.tar.gz` to the target host. Extract it into an empty directory and install the files.

```sh
tar -xzf knovia-linux-amd64.tar.gz
sudo install -d /opt/knovia/bin /opt/knovia/config /opt/knovia/service /usr/share/doc/knovia
sudo install -m 0755 bin/knovia /opt/knovia/bin/knovia
sudo install -m 0644 etc/knovia.json /opt/knovia/config/knovia.json.sample
sudo install -m 0644 service/knovia.service /opt/knovia/service/knovia.service.sample
sudo install -m 0644 LICENSE /usr/share/doc/knovia/copyright
```

### Debian package

The build host also needs `dpkg-deb` or `bsdtar`. Run `./scripts/build_install_deb.sh` and copy `release/knovia_<version>_amd64.deb` to the target host. This command assumes the current directory contains one Knovia package.

```sh
sudo dpkg -i ./knovia_*_amd64.deb
```

The package supplies the executable, a sample configuration and a sample service unit. Create the service account and enable the service manually.

## Enable the systemd service

These steps work for both installation methods and use the paths in the [sample unit](../deploy/knovia.service). They preserve the existing application configuration.

```sh
if ! id -u knovia >/dev/null 2>&1; then
  sudo useradd --system --user-group --home-dir /var/lib/knovia --shell /usr/sbin/nologin knovia
fi
if ! sudo test -e /opt/knovia/config/knovia.json; then
  sudo install -m 0644 /opt/knovia/config/knovia.json.sample /opt/knovia/config/knovia.json
fi
sudo install -m 0644 /opt/knovia/service/knovia.service.sample /etc/systemd/system/knovia.service
sudo systemctl daemon-reload
sudo systemctl enable --now knovia.service
sudo systemctl status knovia.service
```

systemd creates the default data directory at `/var/lib/knovia`. For a custom directory, grant read and write access to the `knovia` service account. Restart after configuration changes with `sudo systemctl restart knovia.service`. Follow the logs with `sudo journalctl -u knovia.service -f`.

## Configuration

Pass a [JSON configuration file](../deploy/knovia.json) with `-config`. Explicit command-line options take precedence.

| JSON field | Option | Meaning |
| --- | --- | --- |
| `listen` | `-listen` | Listen address, default `127.0.0.1:8080` |
| `data` | `-data` | Relative paths in JSON resolve from the configuration file directory. Command-line paths resolve from the working directory. |
| `base_path` | `-base-path` | Site subpath such as `/knovia`. Leave blank for the site root. |
| `trusted_proxies` | `-trusted-proxies` | Comma-separated CIDRs for immediate proxies that overwrite `X-Real-IP`. Empty by default. |
| `secure_cookie` | `-secure-cookie` | Enable for HTTPS access, including TLS termination at a proxy. |
| `backup_directories` | JSON only | Authorized aliases and absolute paths for online backups. Empty by default. |
| `local_answers` | UI or JSON | [Local knowledge base answers](#local-knowledge-base-answers), off by default |
| `external_answers` | UI or JSON | [External model answers](#external-model-answers), off by default |

Configure SMTP and registration in the workspace. See [Registration and notifications](notifications.en.md).

### Answer and embedding services

In **Settings → Workspace → AI and search → AI service**, select **Ask the knowledge base** or **Document embeddings**, then **Enable**. Both services start off. Set the model, endpoint, timeout, credentials, proxy, budget and trust separately. You can use answers without an index or index pages before enabling answers.

**Trust this AI service** starts unchecked, even for `127.0.0.1`. It applies to all members of spaces that approve the service. Check whether the provider, gateway or proxy retains data, forwards it or uses it for training. Knovia cannot verify how recipients handle data.

| Service | Unchecked | Checked |
| --- | --- | --- |
| Knowledge base answers | After workspace and space approval, members confirm once per visit before sending questions, included previous questions and matching excerpts they can export. Consent ends when they leave the page or clear the checkbox. | Once the space approves, the service receives this information directly. It may include material members can read but cannot export. Attachments still require download permission. |
| Document embeddings | For a single space, members can send the question and included previous questions or skip this step and continue with keyword matching. | When an index is available, Knovia sends the questions directly to find similar passages. |

**Indexing requires separate approval.** A workspace administrator must approve document processing when enabling the service. After saving, the settings show that space managers can select documents and enable indexing. Quota and batch size changes keep this approval. Changes that clear the index require confirmation before saving.

Regardless of trust, a space manager must confirm the scope and quota impact for each space. Knovia then automatically sends the selected page text, any approved attachment text and future updates. Disabling answers leaves indexing active.

Prefer HTTPS and provide an API key. You can pin a private IP for an internal HTTPS endpoint. The certificate must still match the hostname. HTTP allows an empty key and transmits questions, source text and keys in cleartext regardless of trust. Editing the address, pinned IP, proxy or model of a trusted service clears the checkbox for review. Re-enter a saved key when changing trust or explicitly clear it for HTTP.

#### Connect an embedding model

Supply a root URL, a base ending in `/v1` or a full endpoint ending in `/embeddings`. The OpenAI-compatible service must accept an array of strings with `encoding_format` set to `float`. Each item in `data` must contain an `index` and a nonzero `embedding` of the same dimension, up to 8192. Testing and saving each send two fixed samples in one request. Batches contain 1–32 excerpts of up to 320 characters each, prefixed by up to 96 characters from the title or filename. Check your provider's input limits.

Set workspace, background and default space limits under **Daily limits**. Search the **Space embedding quota** table to check usage and indexing status. Choose **Set limits** to override the defaults for one space or restore them. Editing a limit leaves indexing off in spaces where it is disabled.

Blank or zero means unlimited. Indexing and questions share the embedding quota. A lower background limit reserves capacity for questions. Failed attempts and timeouts count. Only reported tokens can be counted and the last batch may overshoot. A cross-space query counts once for the workspace and once per participating space, with tokens divided among spaces. Pending work resumes after the daily reset at 00:00 UTC. Changes to quotas or batch size preserve the index.

Space managers must [approve the scope](workspace.en.md#manage-document-embeddings). Start with a small collection. This version stores normalized vectors in SQLite and computes cosine similarity locally. Protect the database and backups containing derived vectors. Changing the connection, model, trust setting, timeout, key, proxy or dimensions revokes the affected service's space approvals. For embeddings this also clears the index. Reconfigure and approve again after backup restoration. If the provider replaces weights without changing the name or dimension, disable and reconfigure the service to rebuild the index.

### Local knowledge base answers

[Ask the knowledge base](workspace.en.md#find-answers-in-published-sources) is off by default. Enabling it lets all signed-in members ask questions. Knovia retrieves published content using the current permissions of the member asking. Members can request a synthesis with inline citations or just excerpts. Knovia checks source IDs and permissions. Readers should check that the sources support each claim. An empty candidate list skips inference. Keyword search works independently.

For a model on the same host, check its outbound network access, request logging, storage location and deletion policy. A local address can still forward or store inputs. Knovia does not include a model.

As a workspace administrator, open **Settings → Workspace → AI and search → AI service**. Choose **Ask the knowledge base → Enable**, enter the endpoint (for example `http://127.0.0.1:11434/v1`) and your current Knovia password. Type the model ID or choose **Load models**. Discovery sends a GET request to the corresponding `/models` endpoint, preserving the path prefix. Testing and saving each send one fixed sample without workspace content to verify connectivity, citations and token reporting. A failed save keeps the previous settings. For startup configuration, test the active model in the UI before enabling a space.

UI settings override startup defaults. Connections are stored in protected files under `connections/` in the data directory. Only references enter the database. Reconfigure these connections after an online backup restore. Choosing **Off** and saving clears the UI connection and its key. Choose **Use server configuration** to return to the model loaded at startup if one was supplied.

For file configuration, add the top-level `local_answers` property to your existing configuration, preserving `data` and other fields. Replace the port, path and model name, then restart Knovia. This startup preset retains its trusted loopback behavior.

```json
{
  "local_answers": {
    "endpoint": "http://127.0.0.1:11434/v1/chat/completions",
    "model": "my-local-model",
    "timeout_seconds": 8
  }
}
```

- The `local_answers` address must use HTTP, a loopback IP and an explicit port. For IPv6 use `[::1]`. Hostnames, credentials, query strings and fragments are unsupported. The client bypasses system proxies, declines redirects and sends no login credentials.
- Serve a non-streaming Chat Completions endpoint. It receives the question (up to 512 characters), up to three previous questions for follow-ups and up to 12 freshly retrieved excerpts. Each has a temporary number, a title or file name, up to 480 characters of text, review status and an expiry flag. Files also require download access and [an eligible attachment index entry](workspace.en.md#searching-inside-attachments).
- Return exactly one choice. Its `choices[0].message.content` string must contain JSON. For synthesis, return a response such as `{"status":"answer","points":[{"text":"Check backups first.","ids":[1]}]}`. Return up to eight points of 800 characters each with citations for every point. Use `conflict` and cite both sides for disagreements or `{"status":"unknown","points":[]}` for insufficient evidence. For excerpts, use `{"status":"answer","ids":[1]}` to select one passage, `{"status":"conflict","ids":[1,2]}` for conflicting accounts and `{"status":"unknown","ids":[]}` for insufficient evidence. Use at most six distinct numbers from this request. The model has no tools to write, share or execute actions. The whole response is limited to 16 KiB.
- Knovia processes one question at a time per instance. Each account can submit a burst of 12 questions, replenished by one every five seconds. Inference times out after eight seconds by default. Set a whole number from 1 to 30 seconds. If a response times out, is malformed or fails, only still-authorized related sources are shown. Knovia does not retry automatically or switch providers.
- History is off by default. When a member enables [personal history](workspace.en.md#manage-personal-answer-history), the database keeps up to 50 entries for that member, including questions, previous questions included in follow-ups, scope, passage numbers and information for verifying sources. Generated text stays out of history. Workspace backups include the preference and saved entries. Clearing current history leaves earlier backups intact. Disabling answers hides the history controls. Existing preferences apply again if answers are re-enabled.
- The `local_answers` log entries report call count, elapsed time and status. Check proxy, host and inference logs separately. Questions and answers do not trigger inbox, email or group notifications.

Test with two accounts with different permissions. Include documents with the same title, expired content, attachments, insufficient evidence and conflicting accounts. Revoke read or download access or edit the source during inference and check that the response is discarded. Open each citation and verify that it supports the answer. To disable answers, select **Off** in AI settings and save.

### External model answers

Choose only one startup preset, `external_answers` or `local_answers`. The `external_answers` preset requires workspace approval, space approval and member confirmation once per visit to the answer page. For services configured directly in the UI, the trust checkbox controls member confirmation.

In **Settings → Workspace → AI and search → AI service**, choose **Ask the knowledge base → Enable**. Leave trust unchecked to require member confirmation. Enter the URL and model ID, or load the model list. The optional service name is a display label for members. Leaving it blank shows the destination host. Enter the API key without a Bearer prefix. The settings form accepts `https://inference.example.org`, `https://inference.example.org/v1` and `https://inference.example.org/v1/chat/completions` for the same endpoint. For a different path, enter the full URL ending in `/chat/completions`. Changing the URL never transfers the saved key. For private HTTPS endpoints, enter a pinned private IP.

For a LAN service without HTTPS, enter `http://192.168.1.20:11434/v1` or `http://model.lan:8000/v1` in the settings form. Leave the API key blank for a service without authentication. To remove an existing key, select the option to save without a key. Use HTTP only on a trusted network. Questions, excerpts and keys travel unencrypted.

HTTP accepts both hostnames and IP addresses. The form warns about cleartext transmission without restricting HTTP to private networks. Check the destination before entering a key.

Leave **Proxy URL (optional)** blank for a direct connection. To use a proxy, enter an address reachable from the Knovia server, such as `socks5h://127.0.0.1:1080` or `http://127.0.0.1:7890`. Model discovery, connection tests, the sample sent on save and live questions all use this proxy. If the proxy fails, Knovia does not retry directly. The other service has its own proxy settings.

The proxy resolves the model hostname. HTTP proxies must support CONNECT for HTTPS models. Knovia still verifies the model certificate. Use a trusted proxy and network. Both protocols send proxy credentials without encryption, and a proxy can read questions, excerpts and API keys sent to HTTP models. For authentication, use a URL such as `socks5h://user:password@proxy.example.org:1080` and percent-encode special characters. The form hides saved credentials and reuses them for the same proxy address. Changing the proxy requires new approvals. For HTTP models with a saved API key, re-enter the key or choose to use no key.

Use non-streaming Chat Completions with the [same answer protocol](#local-knowledge-base-answers). Check storage, forwarding, retention and deletion with the provider using separate test material first. Replace the example values with approved ones. Keep existing settings and add the top-level `external_answers` property.

```json
{
  "external_answers": {
    "key": "team-reader",
    "name": "Team Reader",
    "host": "inference.example.org",
    "url_env": "KNOVIA_ANSWER_URL",
    "secret_env": "KNOVIA_ANSWER_KEY",
    "model": "reader",
    "timeout_seconds": 8,
    "daily_calls": 100,
    "daily_tokens": 200000
  }
}
```

1. Set two separate environment variables for the service process. In this example `KNOVIA_ANSWER_URL` holds `https://inference.example.org/v1/chat/completions`. Put only the credential in `KNOVIA_ANSWER_KEY`. Knovia supplies the Bearer prefix. The URL must match `host`, including any port. End the path with `/chat/completions` and use letters, digits, hyphens or underscores in each segment. The client connects directly by default and ignores redirects. To use a proxy, add `"proxy_env": "KNOVIA_ANSWER_PROXY"` to `external_answers` and set that variable to a proxy URL as described above. An empty or invalid value prevents startup. For private HTTPS destinations, set `private_ip` to the exact IP address the proxy must connect to.
2. This example allows up to 100 calls per day. If the model reports usage during the connection test, reaching 200,000 tokens also stops subsequent calls. See [Daily AI limits](#daily-ai-limits). `timeout_seconds` accepts 1 to 30 seconds, defaulting to 8.
3. After restarting, test the active model in **AI service**. A workspace administrator allows external sharing first. Each space manager then [authorizes the selected space](workspace.en.md#allow-questions-to-an-external-model). The audit trail covers approvals, revocations and destination changes. The `external_answers` log reports attempts, duration and outcome. Questions and answers do not trigger inbox, email or group notifications.
4. Test with two accounts with different permissions. Include duplicate page titles, multiple spaces, missing evidence, conflicting statements and expired material. Open each citation and check that it supports the answer. Revoke read, export and attachment download rights separately and verify that excluded content stays out of requests. Test a revocation during inference, a timeout and a depleted allowance. Stale answers should disappear and ordinary search should remain available. Stop sharing if any unauthorized data appears.
5. Provider configuration, URL or credential changes and recovery from a backup require new approvals. **Stop workspace sharing** also revokes approvals in all spaces. Disable the service under **AI service**. Data already sent is subject to the provider’s retention policy.

If model discovery works but the connection test returns HTTP 503, check the chat request in the gateway logs at the same time. A listed model may have no available route. For a missing channel in New API or One API, check the token’s effective group, the enabled channel groups and the exact model ID. If the gateway gives no specific reason, check upstream availability. Knovia omits raw error bodies from diagnostics.

### Daily AI limits

In **AI service**, workspace administrators can set a daily call limit shared by all spaces. **Daily workspace token limit** appears when the model reports usage during a connection test or save. Set the two limits independently. Leave a field blank or enter 0 for unlimited use of that resource. The first limit reached stops further calls. The usage summary shows today's totals alongside each limit. Editing only the limits preserves approvals.

Both `local_answers` and `external_answers` accept optional `daily_calls` (up to 1,000,000) and `daily_tokens` settings. Omit a setting or use 0 for no limit. Answers and embeddings are metered separately. Each request counts once for the workspace, even across multiple spaces. Failures and timeouts count. Usage resets at 00:00 UTC. Editing limits, changing trust, restarting or replacing a model does not reset today's usage.

Under **AI service → Daily AI limits per space**, set the workspace default or choose an individual space. **Restore workspace defaults** removes an override. Space and member limits remain in place when AI is off and become editable again after the model passes a connection test.

Space managers can set daily member limits under **Space settings → Members and usage**. Members start with no individual limit. A blank field or 0 leaves that resource unlimited. Each space counts a member's usage separately. Member limits do not reserve any of the shared space quota. Reaching a member, space or workspace limit stops subsequent calls within its scope. Editing a limit or leaving and rejoining a space does not reset usage. Space totals from before the upgrade are preserved but cannot be attributed to individual members.

Token limits are available only if the sample returns `usage.total_tokens` or both `usage.prompt_tokens` and `usage.completion_tokens`. Otherwise call limits still apply and saved token limits are paused. Missing reports are marked as incomplete. Reports arrive with the response, so the last request can exceed the token limit. For questions across spaces, each contributing space counts one call and receives an equal share of the reported tokens. Remainders are assigned in ascending space ID order. Each space charges the person asking the question the same calls and tokens it records for that space. Model discovery, sample requests and searches without matches do not consume the Knovia quota.

## Reverse proxy

For a public URL of `https://example.com/knovia/`, start the service as follows.

```sh
./knovia -listen 127.0.0.1:8080 -data ./data -base-path /knovia -secure-cookie -trusted-proxies 127.0.0.1/32
```

Add the following to the HTTPS `server` block in Nginx. Preserve the browser’s Host header and forward WebSocket upgrades.

```nginx
location = /knovia {
    return 308 /knovia/;
}

location = /knovia/api/setup {
    return 404;
}

location /knovia/ {
    client_max_body_size 25m;

    proxy_pass http://127.0.0.1:8080/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

The trailing slash in `proxy_pass` strips the prefix. Knovia also accepts requests with the prefix intact. Keep the public URL, proxy path and `base_path` consistent. Use the default `secure_cookie: false` for local HTTP testing only.

Test a long page after any change to this proxy. If the workspace and browser support [compressed saves](architecture.en.md#how-an-edit-is-saved), a page PUT may include `Content-Encoding: gzip`. Preserve the complete body, its encoding and the `X-Knovia-Workspace` and `X-Knovia-Page-Ack` request headers. Check for successful saves and reopen the page to verify the latest text. When investigating a failed save, keep the editor tab open and export any unsaved draft first.

## Public access and authentication

Create the first administrator on the server using a loopback address or localhost. An SSH tunnel to the loopback port also works. Enable public access only after setup. The executable checks the peer address, effective client address and Host during setup. Keep the setup path blocked at the proxy. Existing workspaces reject initialization before hashing a password.

Trust only the last proxy, restrict access to the upstream port and have that proxy replace the entire `X-Real-IP` header. Missing, malformed or duplicate headers fall back to the TCP peer. Knovia ignores `X-Forwarded-For` for rate limiting. With an empty trust list, users behind a proxy share its IP budget. The example assumes Nginx connects directly to the visitor. For a CDN, configure verified client address handling there first.

Login and setup each allow a burst of five per IP and refill at 20 requests per minute. Signup and password reset emails each refill at 10 per hour. Signup verification, reset confirmation, invitation acceptance and password changes each refill at 10 per minute. These endpoints have an 8 KiB body limit. Failed logins for a normalized email share a cooldown across IPs. At 5, 7, 10 and 15 failures the delays are 30 seconds, 2 minutes, 5 minutes and 15 minutes. Success or 15 minutes of inactivity clears the count. The bounded counters are local to one process and reset on restart. Respect `Retry-After` on HTTP 429 and on HTTP 503 when all bcrypt slots are busy. The slot count is half of GOMAXPROCS rounded down, with a minimum of one.

Public share pages, JSON and files share three read-only SQLite connections with member reads. Document searches use at most two at a time to leave capacity for short requests such as session checks. Limit anonymous requests, concurrent downloads and bandwidth at the edge. Exclude share tokens, query strings and cookies from logs.

### Password-protected external links

Serve the site over HTTPS. When a proxy terminates TLS, enable `secure_cookie` and restrict the upstream port to that proxy. Knovia relies on this setting instead of forwarded headers when deciding whether to accept a password. The rate limiter checks both the client address and the link. Pass the correct client address so visitors do not share a proxy's quota.

Visitor verification sets two cookies separate from the member session. Their paths cover only the link's page and its resource API respectively. Both use `Secure`, `HttpOnly` and `SameSite=Strict`. Preserve the public path prefix, disable caching for guest pages and files, and keep link tokens, cookies and request bodies out of proxy logs. Visitors must verify again after a restart or restore.

## Third-party sign-in

Sign in locally as a workspace administrator. Go to **Settings → System → Identity and sign-in → Add provider**. Choose GitHub OAuth 2.0 or OpenID Connect. Enter an instance key, site URL including the deployment path, client ID and client secret. For OIDC, also enter the issuer, authorization, token and JWKS URLs. Confirm with your current password. Copy the callback URL to the provider, then test and enable sign-in. Keep a local administrator account available.

Use the configured HTTPS origin when testing and enable `secure_cookie` behind TLS termination. An HTTP demo can save a configuration but cannot complete third-party sign-in. Disable the provider before editing or deleting. Links to local accounts survive removal. Use a new key when changing identity sources. See [credential storage and recovery](#webhook).

### Optional server configuration

Merge these options into the JSON file read by `-config`. Keep either provider or both. Register the exact HTTPS callback with each provider and supply its client secret through the Knovia process environment. Set `secret_env` to the variable name. Keep server-managed secrets out of examples and command arguments.

```json
{
  "base_path": "/wiki",
  "secure_cookie": true,
  "identity_site": "https://kb.example.org/wiki",
  "identity_providers": [
    {
      "key": "github-com",
      "name": "GitHub",
      "type": "github",
      "client_id": "replace-with-github-client-id",
      "secret_env": "KNOVIA_GITHUB_SECRET"
    },
    {
      "key": "company",
      "name": "Company SSO",
      "type": "oidc",
      "client_id": "knovia",
      "secret_env": "KNOVIA_COMPANY_SECRET",
      "issuer": "https://login.example.org",
      "authorization_url": "https://login.example.org/authorize",
      "token_url": "https://login.example.org/token",
      "jwks_url": "https://login.example.org/keys"
    }
  ]
}
```

| Instance | Example callback | Supported configuration |
| --- | --- | --- |
| GitHub OAuth 2.0 | `https://kb.example.org/wiki/auth/callback/github-com` | Use a [GitHub OAuth App](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/authorizing-oauth-apps). The built-in GitHub.com adapter uses the numeric ID from the authenticated user endpoint. |
| OpenID Connect | `https://kb.example.org/wiki/auth/callback/company` | Enter the issuer, authorization, token and key set URLs from your provider's metadata. Use `openid`, RS256 and `client_secret_basic`. Configure a single audience matching this client ID. The issuer and subject identify the account. See [OIDC validation](https://openid.net/specs/openid-connect-core-1_0.html#IDTokenValidation). |

- Set `identity_site` to the public HTTPS site with a path matching `base_path`. Forward the original Host and exclude callback parameters from access logs. For a root deployment, omit `base_path` and remove `/wiki` from the example URLs.
- In mail settings, enter only the origin, such as `https://kb.example.org`. Knovia appends `/wiki` when creating email links. Include the full public path in `identity_site`.
- Both integrations use authorization codes and PKCE S256. Complete authorization within five minutes. Server requests stay on configured endpoints and reject redirects. OIDC also checks the ID token signature, audience, expiry and nonce. Register a new key to change issuers. An existing key cannot switch identity sources.
- Keep a working local administrator account. Go to **Settings → System → Identity and sign-in**. A test authorization creates no account or binding. Repeat the test and re-enable the provider after changing its configuration or secret. If a retest of an inactive provider fails due to a service fault, a new successful test is required before activation. Canceling authorization leaves the previous result unchanged.

### Link and disable

1. Activated members sign in locally, open **Settings → Account → Sign-in methods**, confirm their password and choose an enabled provider. Check both identities on return and explicitly confirm the link.
2. On subsequent visits, select the linked provider on the sign-in page. Renaming an account leaves its stable ID unchanged. Matching email addresses never merge or create accounts. New members follow the existing invitation or registration flow.
3. Members can reauthenticate to unlink. Administrators can check affected member and session counts before disabling a provider. Disabling revokes its sessions and preserves local accounts and document permissions. External sessions last up to eight hours. Restoring to a new directory disables providers until retested and re-enabled. Changes at the external provider may take time to reach Knovia. Disable departing members locally as well.

If you cancel authorization, the provider is unavailable or the identity has no local link, Knovia preserves the validated internal destination. Sign in locally to continue. Page permissions still apply. See [account notices and verified mailboxes](notifications.en.md) for delivery rules.

## Webhook

Open **Settings → System → Webhook → Add webhook** as a workspace administrator. Choose a platform, name and credentials. A workspace can have up to 32 group connections and 32 direct message connections, including server presets, disabled and untested entries. Sharing a connection among spaces or members counts once. Leave the key blank to generate it. Generic webhooks require a signing secret of at least 32 bytes. Feishu signing is optional. Mattermost and Rocket.Chat support group delivery and direct messages. The two connections can use the same incoming webhook or different ones. Under **URL source**, select a connection of the other type to copy its URL, or enter a URL manually. Test and approve each connection separately. Changes and deletions in Knovia affect only one connection. Revoking a shared token at the provider affects both.

Save with your current password. Saving sends nothing. Expand **Test and authorize** to send a sample event or verify a direct message code. After testing, approve the scope and enable the connection. [Space managers](#space-webhooks) subscribe to events. Members opt in under **Account → Notification preferences → Connect**. Changing a credential or URL clears the old approval, bindings, subscriptions and queued messages. A name-only change preserves them. Deleting a connection removes its delivery configuration.

Both identity and webhook editors store credentials in the server data directory under `connections/` (directory mode 0700, file mode 0600). The files contain the original credentials. Protect the entire directory. Credentials cannot be read back through the UI. The database stores opaque references and fingerprints. Knovia backup archives omit the credential files, and restoration clears the references. Reconfigure, test and authorize destinations before resuming delivery. For an existing identity binding, a server operator can restore the original provider with its original key and issuer.

Public HTTPS destinations can be configured in the UI. For internal networks use the server configuration with a pinned `private_ip` for webhooks. Server-managed entries are labeled and remain editable in the server configuration only. Restart after changing that file. Existing `group_webhooks` and `mattermost_webhooks` lists remain supported. Use a unique key per connection. Register a URL only once per purpose.

### Slack and Rocket.Chat

| Platform | Group notifications | Direct messages |
| --- | --- | --- |
| Slack | Install an [incoming webhook](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/) for the target channel and enter the `https://hooks.slack.com/services/…` URL. | Supply a bot token starting with `xoxb-` with the `chat:write` scope for [chat.postMessage](https://docs.slack.dev/reference/methods/chat.postMessage/). Verify using your member ID, for example `U0123456789`. |
| Rocket.Chat | Configure the default channel in the [incoming integration](https://docs.rocket.chat/docs/integrations). Enter `https://chat.example.org/hooks/integrationId/token`. | Enable **Allow to overwrite destination channel in the body parameters** and use `@username`. Otherwise the default channel may receive verification codes and private notifications. Test in a controlled channel first and confirm the code arrives only in your DM. |

Open **Test and authorize**. After a successful test, use the **Members**, **Groups** and **Spaces** tabs under **Direct message permissions**. The counts show individual selections in each tab. Searching, paging and switching tabs preserve your choices. Use **Selected only** to review them.

- **Who can use it**. Select members individually or grant access to everyone in a group, including future members. Either grant is sufficient. Overlapping grants do not duplicate messages.
- **Spaces**. Members can forward their own notifications from selected spaces. This grants no space access. Personal storage alerts across spaces require separate permission.
- **Notification types**. New connections allow all space notification types. Members choose subscriptions under **Account → Notification preferences**. Use **Advanced · Limit space notifications** only for exceptions. Removing a type cancels its existing DM subscriptions and pending messages. Existing approvals stay in place on upgrade.
- **Enable this DM connection**. Select a space or explicitly allow personal storage alerts across spaces. While the connection is off, the preview counts each active member on the access list once. **Save settings only** keeps the list with account linking disabled. After you enable the connection, preview and confirm, authorized members can verify their recipient account under **Account → Notification preferences → Connect**. Each member can link one connection at a time. Disabling cancels pending messages and requires members to verify again when re-enabled. To pause only your own DMs, use Notification preferences.

Server presets accept `slack` or `rocketchat` as the platform. For Slack direct messages set `purpose` to `direct` and point `secret_env` at the bot token. Omit `host`, `url_env` and `private_ip` because the endpoint is fixed. For Slack group delivery and both Rocket.Chat modes use `host` and `url_env`. Pin `private_ip` for internal Rocket.Chat servers.

## Mattermost direct messages

1. Create an incoming webhook using a dedicated service account. [Mattermost documents](https://docs.mattermost.com/developer/webhooks-incoming) how a `channel` of `@username` delivers a direct message between the webhook creator and the recipient. Restrict access to the service account. Use a separate account for verification. If the site enforces a fixed channel, leave the policy in place and keep this connection disabled.
2. In Webhook settings, choose Mattermost and **Direct messages**. For an internal server, see the `direct` entry in the [server example](#register-destinations-on-the-host).
3. Expand **Test and authorize**. Test each connection with your own username and confirm the code arrived in the expected direct message. Choose members or groups and the spaces whose notifications may be forwarded. Turn on **Enable this DM connection** and select **Preview access**. Review the number of eligible members and deliveries to be cancelled before confirming.
4. Have two test members [verify their accounts and opt in](notifications.en.md#direct-messages). Reply to just one member in an allowed space. Check both inboxes and recipients. Test an unselected event, an excluded space, pause and revocation. Verify actual delivery on your Mattermost instance before general use.

Changing a credential or destination invalidates the previous approval. Queued messages stay off the new target. Review and reauthorize connections and member bindings after restoring a backup. Direct messages contain a generic alert. If the mail settings contain a site origin, Knovia adds `base_path` and a link to the authenticated inbox. Without an origin, delivery still works with text alone.

## Space webhooks

A space can send events to Feishu groups, Mattermost, Slack and Rocket.Chat channels and internal systems. Delivery is off by default. To forward your own inbox notifications, use [Mattermost direct messages](#mattermost-direct-messages). When sharing a Mattermost webhook, confirm the default channel for group notifications and allow recipient overrides for direct messages.

### Select a delivery channel

[Mattermost](https://docs.mattermost.com/developers/integrate/webhooks/incoming) and [Rocket.Chat](https://docs.rocket.chat/docs/integrations) use the first nonempty setting in this order.

1. A space manager sets **Space channel** on the subscription in **Settings → Space → Space group delivery**.
2. A workspace administrator sets **Default channel** when adding or editing a connection under **Settings → System → Webhook → Group delivery**. For server-managed connections use **Test and authorize**.
3. Leave both blank to omit `channel` and use the destination selected when creating the webhook.

Enter one channel name with or without `#`. In Mattermost use the name in the URL, such as `town-square`. Confirm the webhook permits channel overrides. Rocket.Chat requires the destination override option. Verify a test message in the intended channel because the receiver may ignore the override. Testing an edited space channel leaves the draft unsaved. Changing the workspace default cancels pending and failed jobs that inherit it. Explicit space channels keep their queues. [Slack incoming webhooks](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/) use the channel selected at installation.

### Register destinations on the host

Set the full HTTPS URLs and any signing keys in the service environment. Use `group` for channel posts and `direct` for direct messages. Merge the following `webhooks` array into the configuration, keeping only the entries you need. Use distinct keys. To share a Mattermost or Rocket.Chat token between the two purposes, use the same full URL and network settings. Both entries can use the same `url_env`. The configuration file contains environment variable names. Keep real URLs, keys and payloads out of logs.

```json
{
  "webhooks": [
    {
      "key": "engineering",
      "name": "Engineering",
      "purpose": "group",
      "platform": "feishu",
      "host": "open.feishu.cn",
      "url_env": "KNOVIA_FEISHU_DEV_URL",
      "secret_env": "KNOVIA_FEISHU_DEV_KEY"
    },
    {
      "key": "delivery",
      "name": "Delivery",
      "purpose": "group",
      "platform": "feishu",
      "host": "open.feishu.cn",
      "url_env": "KNOVIA_FEISHU_DELIVERY_URL"
    },
    {
      "key": "operations",
      "name": "Operations",
      "purpose": "group",
      "platform": "mattermost",
      "host": "chat.example.org",
      "url_env": "KNOVIA_MM_OPERATIONS_URL"
    },
    {
      "key": "issues",
      "name": "Internal issues",
      "purpose": "group",
      "platform": "generic",
      "host": "events.example.org",
      "url_env": "KNOVIA_ISSUES_URL",
      "secret_env": "KNOVIA_ISSUES_KEY"
    },
    {
      "key": "staff-inbox",
      "name": "Staff inbox",
      "purpose": "direct",
      "platform": "mattermost",
      "host": "chat.example.org",
      "url_env": "KNOVIA_MM_INBOX",
      "private_ip": "10.40.0.12"
    }
  ]
}
```

| Platform | Receiver | Successful response |
| --- | --- | --- |
| Feishu | [Custom bot](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=en-US) at `/open-apis/bot/v2/hook/…`. Set `secret_env` to the name of the variable holding the bot key if signing is enabled. | HTTP 2xx and a numeric `code: 0` in JSON. Code `11232` indicates throttling. |
| Slack | Incoming webhook for the selected channel | HTTP 200 with `ok` |
| Rocket.Chat | Default channel of an [incoming webhook](https://docs.rocket.chat/apidocs/execute-incoming-webhook) | HTTP 2xx with JSON `success` set to `true` |
| Mattermost | [Incoming webhook](https://docs.mattermost.com/developer/webhooks-incoming) at `/hooks/…`. Routing follows the space, connection and webhook defaults in that order. | HTTP 200 with `ok` in the response body. |
| Generic HTTPS | For example, `https://events.example.org/events`. Use a separate random secret of at least 32 bytes per destination. | Return HTTP 2xx after verifying the signature and storing the event. |

Set `host` to match the hostname and port in the URL. For an internal receiver, set `private_ip` to pin the connection to its approved address. TLS still checks the hostname. Knovia does not follow redirects. Keep response bodies within 4 KiB.

### Route one space to four destinations

1. As a workspace administrator, open **Settings → System → Webhook → Group delivery → Test and authorize**. Send a synthetic test to each destination. After confirming receipt, choose spaces and events, enable the destination and save. [Approval example in Chinese](images/webhook-connections.png)
2. As a space manager, open **Settings → Space → Space group delivery**. Choose the space and an approved destination. Enter a name and select a current space manager to authorize delivery. Choose up to 100 branch roots. **An empty selection subscribes the entire space.** Overlapping branches yield one delivery per subscription. When there are more than 100 options, search by name or `#ID`. Results come in pages of 50. Selections persist across searches.
3. Choose events, language, template and retry policy. Review the outgoing fields before enabling delivery. When copying a subscription, check the new destination and authorizing manager. Copies start disabled. [Mobile example in Chinese](images/webhook-subscription.png)

| Connection | Scope | Events |
| --- | --- | --- |
| Engineering | All pages | Publications and review outcomes |
| Delivery | Delivery manual and descendants | Publications and named versions |
| Operations | Installation guide in the manual and its descendants | Publications and comment activity |
| Internal issues | Delivery manual and descendants | All four types |

For example, publishing **Delivery manual → Installation guide → Checklist** delivers one event to each destination. Naming that version also notifies Delivery and Internal issues. Publishing outside the manual notifies Engineering alone. Only the event type, time, ID and an optional sign-in link leave the site. Titles, page content, comment text, author names, files and public share links stay private.

### Pausing and troubleshooting

- The standard template can include a sign-in link built from the site URL in email settings and `base_path`. The compact template omits it. Generic receivers always get stable event codes.
- Select zero to three retries at intervals of 1, 5 and 30 minutes. Rate limits apply per destination. Each publication gets its own event ID. All destinations and retries use that ID. Autosaves of directly edited pages can trigger publication events. Subscribe only to review outcomes and named versions to reduce traffic.
- The delivery log shows and exports the latest 50 attempts with event ID, type, time, outcome, duration and attempt count. Workspace tests and each space have separate histories capped at 100 records each. Check the receiver's log before manually retrying exhausted deliveries.
- Explicit rejection of a live delivery with a channel override pauses just that subscription. A rejected delivery using the webhook’s own channel pauses subscriptions on the connection. Retest and resume separately in each space. New approvals also require a successful retest. Affected space managers receive an [inbox alert](notifications.en.md) for a failed subscription. Rejection of a workspace test on a live destination suspends approval and alerts the workspace administrators who can restore it.
- Losing the authorizing manager, pausing or deleting a subscription cancels its queue. Changing the receiver URL or signing key or restoring a backup requires a fresh test and authorization. Earlier events cannot transfer to a new destination.

### Verify generic deliveries

The JSON body contains `id`, `kind`, `time` and `link`. Possible values of `kind` are `test`, `published`, `review`, `version` and `comment`. A test event only verifies the connection. The body time is the event time in Unix seconds. The timestamp header identifies the delivery attempt.

Join `X-Knovia-Timestamp`, a period, `X-Knovia-Event-ID`, another period and the raw body bytes in this order. Compute HMAC-SHA256 using the literal secret. `X-Knovia-Signature` contains `sha256=` followed by lowercase hexadecimal digits. The Node.js example takes lowercase header names and an unparsed Buffer. It allows five minutes of clock skew.

```js
import { createHmac, timingSafeEqual } from 'node:crypto'

export function verifyGroupEvent(headers, raw, secret) {
  const timestamp = headers['x-knovia-timestamp']
  const id = headers['x-knovia-event-id']
  const signature = headers['x-knovia-signature']
  if (typeof secret !== 'string' || Buffer.byteLength(secret) < 32 ||
      !Buffer.isBuffer(raw) || raw.length > 20000 ||
      typeof id !== 'string' || !id || id.length > 256 ||
      typeof timestamp !== 'string' || !/^[0-9]{1,12}$/.test(timestamp) ||
      Math.abs(Date.now() / 1000 - Number(timestamp)) > 300 ||
      typeof signature !== 'string' || !/^sha256=[a-f0-9]{64}$/.test(signature)) {
    return null
  }
  const mac = createHmac('sha256', secret)
    .update(timestamp + '.' + id + '.')
    .update(raw)
    .digest()
  if (!timingSafeEqual(mac, Buffer.from(signature.slice(7), 'hex'))) return null
  try {
    const event = JSON.parse(raw.toString('utf8'))
    return event?.id === id ? event : null
  } catch {
    return null
  }
}
```

Reject failed verification. For valid messages, deduplicate by connection and event ID. Store that key and the handling result in a single transaction. Return success on duplicates to avoid creating multiple issues after timeouts. Revoking a connection prevents future deliveries. It cannot recall messages already received.

## Storage and retention

In **Settings → Workspace → Storage and quotas**, configure workspace capacity, default quotas, warning percentage and the attachment limit. The defaults are 5 GiB per person, 20 GiB per space, 20 MiB per attachment and an 80% warning. Strong warnings start at 90%. The workspace has no logical cap until configured. Set one for the actual volume, leaving space for the database, backups and other services. A quota of 0 means unlimited. Custom quotas in the member and space lists take precedence until reset.

**Settings → Personal → My usage** lists personal totals and a breakdown by joined space. Storage includes the account avatar and files still charged to the account outside the listed spaces. AI totals cover currently accessible spaces. A question that uses several spaces counts once in each contributing space, with tokens split between them. Missing token reports are flagged. Daily AI usage resets at 00:00 UTC.

The workspace administrator controls the overall personal quota across spaces. It covers uploads, attachment reservations and the account avatar. A separate per-space member quota covers attachments and reservations in one space. It starts unlimited. Space administrators can change the inherited default and individual overrides under **Settings → Space → Members and usage → Space members**. Leaving and rejoining preserves usage and overrides. An upload must fit all applicable workspace, space, personal and local member limits.

Review and confirm quota changes before saving. Reload stale previews. Changing your own member quota as a manager notifies the other manager. In-app usage warnings go to the account holder or the relevant space managers, at most once per warning level and scope in 24 hours.

- Uploads, including review files, count toward the uploader, space and workspace. Avatars count toward the user and the database. Current documents, unique history versions, draft content and review rounds count toward the space. The workspace includes the database and its WAL. Database size fluctuates and can grow between checks. Use volume monitoring and filesystem limits as well.
- Links and review publication keep the same file ID. A copy receives its own ID and counts toward the copier, even on a hard link. A move transfers the entire subtree to the destination space. Older uploads with unknown owners still count toward workspace usage and their space where known.
- In-flight bytes count toward quotas. A shared 512 MiB staging budget applies to attachment, copy and import reservations. Uploads use at most eight concurrent streams and imports use at most two slots. Growth can return HTTP 413 when a quota is exhausted or HTTP 507 when the temporary budget or 512 MiB disk reserve would be exceeded. Reducing a quota preserves data. Reading, trashing and purging remain available.
- Trash counts until purge or the existing 30-day expiry. Startup and daily checks reconcile storage records. Every 30 minutes, maintenance reclaims unreferenced document versions older than 30 minutes and retries abandoned uploads. Retired versions count toward workspace usage until removed. History retention defaults to 0 days, keeping all snapshots. Back up before enabling expiration. Each pass deletes at most 1,000 eligible snapshots, preserving the latest snapshot per page, review baselines and watch comparisons.

## Backup and restore

### Online backups

Online backups start disabled. Create a private destination for the service account. On Linux you can run `sudo install -d -o knovia -g knovia -m 0700 /srv/knovia-backups`. Merge this field into your existing JSON configuration, keeping the original data path and other settings, then restart the service.

```json
{
  "backup_directories": {
    "vault": "/srv/knovia-backups"
  }
}
```

Use 1 to 48 letters, digits, underscores or hyphens per alias and absolute paths with symlinks resolved. The destination and data directory must be separate, with neither inside the other. Allow temporary and destination space for the database, uploads, documents, offline reading copy and verification. Limit host access to trusted operators. Keep another verified copy on a separate host.

1. As a workspace administrator, open **Settings → Automatic backups**, select the alias and save. **Back up now** also works with scheduling disabled. The UI displays status and aliases. Host operators handle archive transfers.
2. Enable scheduled backups and choose a daily or weekly time in Beijing time (UTC+8). Save and check the next run. The defaults are 02:00 daily and seven copies. Keep between 1 and 365. Missed runs during downtime are combined into one catch-up run.
3. Manual and scheduled runs share retention rules. The running service snapshots the database, defers file reclamation while staging independent copies, then verifies the ZIP before publishing. Only then will it rotate older copies registered by this deployment in that destination. A file metadata mismatch stops cleanup. Workspace administrators receive in-app warnings on initial and repeated failures and can retry manually.

Online backups check for foreground activity between batches. A busy service may briefly delay the next batch and take longer to complete the backup. Schedule runs for quieter periods and reserve space for staged copies. Each run has a two-hour deadline. If timeouts persist, check system load and free disk space, then retry off peak or arrange a stopped-service backup.

Schedules depend on the local activation file `.backup-host` in the data directory, the alias and the path. The archive excludes this file. After restoring into a new directory or changing the destination configuration, select a destination again, check retention and save the schedule. Keep activation files local to their original deployments. If online backups fail, keep the last good copy and arrange a stopped-service backup.

### Stopped-service backup and independent verification

Stop the instance using the data directory first. Choose a new path for the `-backup` file. This example uses a local directory.

```sh
./knovia -data ./data -backup ./knovia-backup.zip
./knovia -verify-backup ./knovia-backup.zip
./knovia -verify-backup ./knovia-backup.zip -json
./knovia -verify-backup ./knovia-backup.zip -drill -json
```

New backups are checked before publication. Standalone verification reads the ZIP and checks the database read-only in a private temporary directory. It never opens the workspace, starts a service or sends mail. Allow temporary space for one database. The report counts uncompressed bytes. Limits are 1 TiB, one million entries and 128 MiB per manifest or document state JSON file.

| Exit | Report | Action |
| --- | --- | --- |
| 0 | `verified` | The manifest, file hashes, SQLite integrity and foreign keys, page tree, current and historical versions, and registered uploads passed. Review `missingLinks` for references to unregistered local uploads in documents and reviews |
| 1 | `failed` | Inspect the stage and error. Keep the last verified backup |
| 2 | `partial` | A compatible older archive has no manifest. File hashes could not be checked. Check its origin and test an isolated restore |

Use backups from trusted sources only. Embedded SHA-256 hashes detect damage but cannot authenticate the source. Rehearse login, permissions, history and attachments in isolation before restoring.

After verification, `-drill` extracts recovery files to a private temporary directory, rebuilds indexes, reconciles storage and uses a temporary member to exercise login, edits, comments, historical attachments and access revocation. It opens no listener and starts no delivery or scheduled workers. Look for `passed` in `drill.status`. Older archives without a manifest skip the drill. A version recorded in the manifest must match the running build. Rehearse monthly and before major upgrades, and keep the report. Allow temporary space for extracted data and trial writes. Normal exits and handled interrupts clean up the copy. Inspect temporary storage after a forced shutdown.

For the systemd configuration above, run the backup as the service account. Move the finished archive to separate storage and restrict access. It contains accounts, private documents and mail configuration.

```sh
sudo systemctl stop knovia.service
sudo -u knovia /opt/knovia/bin/knovia -config /opt/knovia/config/knovia.json \
  -backup "/var/lib/knovia/knovia-backup-$(date +%Y%m%d-%H%M%S).zip"
sudo systemctl start knovia.service
```

The archive’s `data/` directory contains the database snapshot, document versions and attachments. Open `reading/目录.md` for the offline reading copy. Keep the relative paths to `reading/pages/` and `reading/files/` intact during extraction.

### Restoring to a fresh directory

Preserve the original data, isolate the old instance and block public access and outbound delivery. Use a trusted ZIP with a complete manifest. Match the recorded build version when present. Use a new directory outside existing workspaces under an existing parent.

```sh
./knovia -restore-backup ./knovia-backup.zip -into ./restored -json
```

After success, use `./restored/data`. The command verifies the archive, rebuilds indexes, checks storage and isolates access in private staging without starting a service. The `restore` report counts invalidated sessions, paused shares and held messages. The original ZIP stays unchanged. **Manual extraction bypasses these safeguards.**

- Restoring invalidates sessions, invitations, registration codes, password resets and email change links. It pauses public sharing and rotates share tokens. Old URLs remain invalid even after sharing resumes. It also disables backup schedules and registration and clears SMTP login settings.
- Accounts and permissions still reflect the time of backup. In isolation run `./knovia -listen 127.0.0.1:18080 -data ./restored/data`. Reconcile subsequent suspensions, password changes, permission changes and withdrawals of author consent. Check sign-in, documents, history, attachments, site URL and public access before switching traffic.
- Restored notification emails stay on hold even after SMTP is configured. Stop the restored instance and **choose one** decision. To cancel held messages, run `./knovia -restored-mail discard -data ./restored/data`. To continue delivery after reviewing recipients and configuring SMTP, stop the instance and run `./knovia -restored-mail resume -data ./restored/data`. Neither command sends mail. The next normal startup applies current permissions and preferences to resumed deliveries.

### Browsers and offline drafts after a restore

Sign in to the original workspace and export local drafts you need before restoring. Each `-restore-backup` operation assigns a fresh workspace generation. Old tabs cannot continue saving, uploading or reconnecting to live editing. Reload and sign in again. Automatic draft recovery now uses only drafts from the restored generation and the current account. Earlier drafts remain in the original browser storage and are excluded from recovery and export in the new workspace. Export requires a live session check.

Preserve the `X-Knovia-Workspace` request header and the WebSocket `Sec-WebSocket-Protocol` header at your reverse proxy. Test editing, uploads, collaboration and review drafts with the new web client after each restore.

## Checking audit events

Choose a scope according to the action you want to investigate. The UI shows the earliest retained event. Each feature starts recording when audit support is introduced. Upgrades leave earlier activity unrecorded.

| Question | Where to look | Examples |
| --- | --- | --- |
| Who suspended an account or changed system settings? | Workspace administrators open **Settings → Audit log** | Failed sign-ins, registration decisions, account roles and status, mail settings, backups, restores and retention changes |
| Who changed access or exported a page? | Space managers open **Settings → Space audit** and select a space | Membership, manager changes, quotas, permission changes, moves, shares, exports, trash, recovery and permanent deletion |
| Was an external answer call reserved? | **Space audit** for the selected space | Actor ID, time and reservation result. Check the [external model logs](#external-model-answers) for duration and outcome |

To investigate an unintended grant, select the space and date range, then filter by page ID under the additional filters. Expand an event on [desktop](images/space-audit.png) or [mobile](images/space-audit-mobile.png) to see the actor, action and changed fields. For example, `defaultRole:inherit->view` means the default changed from inherited access to read access. If more than 16 direct rules change at once, the event lists the first 16 and the total count. Check parent pages or space settings for changes to inherited permissions. Retained events remain searchable by ID even after permanent deletion. Workspace administrator rights alone give no access to page events.

Events contain limited identifiers, statuses and field summaries. Routine reads and autosaves do not generate individual audit events. Repeated rejections in the same scope for the same actor and action are recorded at most once per minute, so the log cannot provide an exact attempt count. An export event records authorization for release. It cannot confirm that the recipient saved the file. Test email results are logged after sending. If logging fails, check with the recipient before retrying.

To check when a chapter was shared, filter by page ID and look for changes to shared pages. For example, `share:7,root:42,decision:withdrawn` means the author withdrew consent for this chapter on link 7, rooted at page 42. Retained events remain searchable after the link is revoked. For a page access approval, **View related events** shows both the decision and the permission change.

For group webhooks and direct messages, use the request ID to match one attempt with its outcome. Use the batch ID to find other attempts on that connection. This opaque ID omits the webhook address and recipient account. Replacing the destination or its credentials can change this ID. Check the relevant workspace or space for group webhooks. Direct message results are visible only in the workspace audit log. Success indicates acceptance by the receiving service. It does not prove that a recipient read the message. When only an attempt is recorded or the outcome is unknown, check with the receiving service before retrying to avoid duplicates.

The default range covers seven local calendar days. Filter by action, result, actor or object ID, request ID or batch. Choose **View related events** to follow a request. For a space sharing rule change, this includes the shortening and revocation of individual links under that rule. CSV exports use the same permissions and filters, with UTC timestamps and a 5,000-row limit. Narrow the range or add filters for larger results. Each export is also recorded.

The default retention period is 180 days. Workspace administrators can preview and confirm a period from 1 to 3,650 days. Confirming permanently removes expired records across the workspace and all spaces. **Existing backup archives keep their copies of audit events.** Manage archive retention separately.

Submitting a [template copy](workspace.en.md#submitting-a-template-for-workspace-review) records an event in the source space. Approval and rejection are workspace events. Filter by **Template copy** in the corresponding audit log. Event details exclude the content, variable values and attachments. Workspace backups include the submitted copies. Editing or disabling the source does not withdraw them.

## Upgrades

Task assignment support raises the minimum workspace reader version to 3. Existing checkboxes stay unassigned and generate no upgrade notices. A first assignment can occur in a draft, and history can retain tasks even after all current assignments are cleared. Older builds may report `unsupported Knovia workspace schema` or `Knovia data requires a task-aware version`. Keep the complete pre-upgrade copy. Start the new build twice in isolation and check tasks, review drafts, notifications and history restoration before switching the live service.

Some older versions stop at startup with `Knovia data requires an archive-aware version` if the workspace contains archived pages, excluded share chapters, pending restore destinations or saved paragraph identifiers. The workspace may need those identifiers for existing links even after the last page is restored. Use a version compatible with the data format or follow the full rollback procedure below. Earlier releases may lack this safeguard.

**Never run an older binary on an upgraded data directory.** Older versions may ignore link deadlines, guest verification, fixed versions or the workspace identity set during recovery. For example, an older binary may treat a fixed delivery as a live link and expose later changes to the text and attachments. Older binaries cannot detect every incompatibility automatically.

Stop the service and save the previous executable, configuration and a full copy of the data directory together. Start the new version against the original data directory. Knovia upgrades the database automatically. Verify administrator and member sign-in, restricted pages, external shares and attachments. For fixed deliveries, compare the titles, chapter order and file contents with the original delivery.

To roll back, stop writes, preserve the current state and restore the executable, configuration and full data directory from the same pre-upgrade backup. Later edits may be missing. Permissions and links revoked since the backup may become active again. In isolation, reconcile changes, repeat revocations and check the scope of every external link before reopening access.

Before restoring a workspace that used external sign-in, confirm a local administrator can log in. Disable identity providers and end their active sessions before switching versions. Keep ingress and outbound mail closed on the recovered copy while you review account suspensions, unlinked identities, provider approvals and sessions against the changes since the snapshot. Reapply revocations before admitting users. If the target version supports external sign-in, test each provider again before enabling it.

Older installations may use `wiki.db`. Knovia recognizes the existing database and its journal files in place. New instances and backups use `knovia.db`. If the old version did not record who created share links, review those links after upgrading and recreate them as needed.

## Attachment text search

Manage indexing for the workspace under **Settings → AI and search → Attachment full-text search**. It is enabled by default. A published page must link to each file. Existing files are processed in the background without another upload. See the [settings example](images/file-settings.png) in Chinese.

When upgrading from an extension-only text detector, the indexer rechecks files skipped for format or encoding and keeps existing successful extractions. Alongside dedicated PDF and DOCX readers, content detection recognizes text regardless of extension. JSON, configuration files, logs and source code may contain credentials. Spaces with AI enabled can send matching excerpts to the model.

Under **Exclusion rules**, enter one filename pattern per line. The defaults are `.env`, `.env.*`, `*.key` and `*.pem`. Matching ignores case. Use `*` for zero or more characters and `?` for one character. The workspace and each space can have up to 64 patterns each, with up to 128 characters per pattern. A match at either level excludes the file. Clearing a list only removes the rules at that level. Saving removes newly excluded text from full-text search and AI answers immediately. Filenames, aliases, downloads and access rights remain unchanged. When indexing is enabled, previously excluded files are processed in the background after you remove a rule. This cannot recall excerpts already sent to a model or remove existing backups.

- Space administrators can open **Settings → Space → Full-text search** to see progress for the selected space and inspect the workspace indexing status, extraction limit and exclusions. Expand **Space exclusions** to add rules. If the workspace excludes `*.key` and a space excludes `*.log`, both patterns apply there. Other spaces are unaffected by the additional rule. Space rule changes and retries of temporary failures appear in that space’s audit log. Workspace administrators manage the workspace rules, file size limit, and actions to enable, disable, clear and rebuild the index. Search works independently of the space AI setting.
- Under **Extraction progress**, select failed, skipped, pending or indexed files. Failures appear first by default. Failed and skipped files count toward the total needing attention. Only files the administrator can download that a published page still links to are counted. Select a filename to open its owning page in a new tab. The byte count next to each indexed filename includes extracted text and location data. Database structures, search tables and logs take additional space.
- Unsupported and excluded files appear only as separate totals outside the progress counts and lists. Exclusions take precedence when both apply. Rebuilding reuses known unsupported format results until the parser changes.
- While indexing is enabled, retry timeouts, read errors and temporary worker failures. Damaged, encrypted, oversized, empty or undecodable files show the reason without a retry action.
- Disabling keeps the index and limits attachment search to names and aliases. Clearing disables indexing and removes the current index entries. Originals and existing backups are unaffected. The database file may retain its size.
- Rebuilding clears and enables indexing. Choose a per-file limit from 1 to 20 MiB, with a default of 20 MiB. Upload and preview limits stay independent. Text results may be incomplete during a rebuild.

The service account needs permission to start a child process using the same executable. It processes one file at a time over standard input without a remote document service. Limits per file are 30 seconds, 100 MiB unpacked, one million characters and 50,000 locations. Complex documents can also exceed format or memory limits. The worker samples Go runtime memory, so usage can briefly exceed its threshold. Allow capacity for both the service and its worker.

The index contains readable text. Protect the data directory and backups as you would the original documents. After a restore, Knovia rechecks published references in the background. If a document version is unreadable, repair the data first and then rebuild the index.

## Attachment previews

Office preview components ship with Knovia. Download the original DOCX, XLSX or PPTX if it exceeds 5,000 archive entries or 128 MiB unpacked.

ZIP directory previews are built in. For 7z and RAR directory previews, make `lsar` available on the service account’s `PATH`. Install `unar` on Debian or Ubuntu, or run `brew install unar` on macOS. Original downloads remain available without it.
