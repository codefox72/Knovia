# Deployment and maintenance

[简体中文](deployment.md) · [English documentation](../README.en.md#documentation)

Give each workspace a separate data directory. On first startup, listen on localhost and create the administrator before opening access to the team.

## Run locally

Building from source requires Go 1.26.4 or later, Node.js 22.12 or later, npm, Make, curl and unzip. See [Editor assets](development.en.md#editor-assets) for cache locations.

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
| `secure_cookie` | `-secure-cookie` | Enable for HTTPS access, including TLS termination at a proxy. |

Configure SMTP and registration in the workspace. See [Registration and notifications](notifications.en.md).

## Reverse proxy

For a public URL of `https://example.com/knovia/`, start the service as follows.

```sh
./knovia -listen 127.0.0.1:8080 -data ./data -base-path /knovia -secure-cookie
```

Add the following to the HTTPS `server` block in Nginx. Preserve the browser’s Host header and forward WebSocket upgrades.

```nginx
location = /knovia {
    return 308 /knovia/;
}

location /knovia/ {
    proxy_pass http://127.0.0.1:8080/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

The trailing slash in `proxy_pass` strips the prefix. Knovia also accepts requests with the prefix intact. Keep the public URL, proxy path and `base_path` consistent. Use the default `secure_cookie: false` for local HTTP testing only.

## Backup and restore

Stop the instance using the data directory first. Choose a new path for the `-backup` file. This example uses a local directory.

```sh
./knovia -data ./data -backup ./knovia-backup.zip
unzip -t ./knovia-backup.zip
```

For the systemd configuration above, run the backup as the service account. Move the finished archive to separate storage and restrict access. It contains accounts, private documents and mail configuration.

```sh
sudo systemctl stop knovia.service
sudo -u knovia /opt/knovia/bin/knovia -config /opt/knovia/config/knovia.json \
  -backup "/var/lib/knovia/knovia-backup-$(date +%Y%m%d-%H%M%S).zip"
sudo systemctl start knovia.service
```

The archive’s `data/` directory contains the database snapshot, document versions and attachments. Open `reading/目录.md` for the offline reading copy. Keep the relative paths to `reading/pages/` and `reading/files/` intact during extraction.

Restore into a new directory and verify sign-in, permissions, documents and attachments on a separate port. Use an isolated environment for drills because a restored workspace can contain queued email.

```sh
unzip knovia-backup.zip -d restored
./knovia -listen 127.0.0.1:18080 -data ./restored/data
```

## Upgrades

Stop the service and keep the previous executable, configuration and a full copy of the data directory. Start the new version against the original data directory. Knovia upgrades the database automatically. Verify administrator and member sign-in, restricted pages, external shares and attachments. To roll back, restore both the previous executable and the pre-upgrade data.

Older installations may use `wiki.db`. Knovia recognizes the existing database and its journal files in place. New instances and backups use `knovia.db`. If the old version did not record who created share links, review those links after upgrading and recreate them as needed.

## Attachment previews

Office preview components ship with Knovia. Download the original DOCX, XLSX or PPTX if it exceeds 5,000 archive entries or 128 MiB unpacked.

ZIP directory previews are built in. For 7z and RAR directory previews, make `lsar` available on the service account’s `PATH`. Install `unar` on Debian or Ubuntu, or run `brew install unar` on macOS. Original downloads remain available without it.
