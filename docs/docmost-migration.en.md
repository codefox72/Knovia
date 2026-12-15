# Migration from Docmost

[简体中文](docmost-migration.md) · [English documentation](../README.en.md#documentation)

The converter reads a PostgreSQL backup and attachment archives and writes a new Knovia data directory. Keep the original backups. Merging into a Knovia workspace that already contains pages is unsupported.

Check that the source contains a single workspace and review MFA usage. The converter stops if it finds multiple workspaces or accounts with MFA enabled. Existing public links are disabled on the target. Recreate shares as needed after migration.

## Permission mapping

Docmost space members join the corresponding Knovia space. Their old space roles become grants on existing root pages. For restricted pages, the converter combines restrictions from all ancestors and writes the effective permission of each user at migration time. Later group changes in the source system have no effect on those grants.

Verify page and attachment access for regular members, then recreate group grants in Knovia as needed. New root pages use the space’s default page access. See [Members and permissions](workspace.en.md#members-and-permissions).

## Prepare a staging directory

Build the server binaries in the project directory. These commands target Linux hosts where `uname -m` returns `x86_64`. Use `GOARCH=arm64` for ARM64 servers.

```sh
mkdir -p release
make frontend
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 ./scripts/build-knovia.sh -o release/knovia-migration-preview
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o release/knovia-import-docmost ./cmd/knovia-import-docmost
```

On the server, create a directory accessible only to the migration team. Copy both executables and [export-docmost.sql](../scripts/export-docmost.sql) there. Add the following backups.

- `docmost.pgdump` is a PostgreSQL backup readable by `pg_restore`.
- `storage.tar` and `docmost.tar` contain the storage volume and application directory. The converter searches both for attachments.
- Optionally include `knovia-before.tar`, an archive of the empty target workspace taken while its service was stopped.

The example assumes that the target archive stores application data under `data/`. Adjust `-base` to the actual directory containing the database. If checksums are available, run `sha256sum -c SHA256SUMS` first.

## Convert the backup

Run these commands in the private directory on the server. The temporary PostgreSQL container restores the backup using a Unix socket inside Docker. It publishes no network ports.

```sh
set -eu
umask 077
(
  pg=$(docker run --rm -d --network none -e POSTGRES_HOST_AUTH_METHOD=trust postgres:16-alpine)
  trap 'docker stop "$pg" >/dev/null' EXIT
  attempt=0
  until docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres -q; do
    attempt=$((attempt + 1))
    test "$attempt" -lt 30
    sleep 1
  done
  docker exec "$pg" createdb -U postgres docmost_restore
  docker exec -i "$pg" pg_restore -U postgres -d docmost_restore \
    --exit-on-error --no-owner --no-acl < docmost.pgdump
  docker exec -i "$pg" psql -XAtq -v ON_ERROR_STOP=1 -U postgres -d docmost_restore \
    < export-docmost.sql > source.jsonl
)

mkdir storage-copy docmost-copy target-copy
tar -xf storage.tar -C storage-copy
tar -xf docmost.tar -C docmost-copy
tar -xf knovia-before.tar -C target-copy  # Skip for a new workspace

./knovia-import-docmost -source source.jsonl \
  -storage storage-copy -storage docmost-copy \
  -base target-copy/data -output staged
```

For a new instance without a target backup, skip extracting the target archive and omit `-base`. The converter leaves original backups and existing instances untouched. The output directory must be new. Targets with existing pages cannot be merged. For absolute links to the source site, pass the hostname and optional port from the page URL with `-source-host`.

## Validate and switch over

Start `./knovia-migration-preview -data "$PWD/staged" -listen 127.0.0.1:18080` and connect through SSH port forwarding. Check the conversion report, sign-in with existing passwords, regular members’ access to restricted pages and attachments, and counts of pages, comments and versions. The report lists existing page locks, skipped non-page attachments and rich-text nodes needing manual review. Spot-check pages, spaces and attachment rendering against a real backup.

After acceptance, stop the target process and retain the old data directory and executable for rollback. Move the staging directory to the configured `data` path and make the target service account its owner. Start the new version. Roll back with the original executable and data directory together to prevent an older service from ignoring newer permission rules.
