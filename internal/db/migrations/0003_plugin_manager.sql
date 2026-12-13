-- Decentralized plugin manager state: installed .wpkg plugins and signed catalogs.
CREATE TABLE installed_plugins (
    id             TEXT PRIMARY KEY,
    version        TEXT NOT NULL,
    source         TEXT NOT NULL DEFAULT '',
    pubkey         TEXT NOT NULL DEFAULT '',
    content_sha256 TEXT NOT NULL,
    wpkg_path      TEXT NOT NULL,
    manifest_json  TEXT NOT NULL,
    installed_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
) STRICT;

CREATE TABLE plugin_catalogs (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    url         TEXT NOT NULL UNIQUE,
    pubkey      TEXT NOT NULL,
    serial      INTEGER NOT NULL DEFAULT 0,
    expires_at  TEXT NOT NULL,
    etag        TEXT NOT NULL DEFAULT '',
    cached_json TEXT NOT NULL DEFAULT '',
    updated_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
) STRICT;
