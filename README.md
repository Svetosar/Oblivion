# Oblivion CMS

> [!WARNING]
> **AI-authored software:** This project's code, tests, and documentation were written with AI assistance. Review the configuration, test it in a non-critical environment, and keep regular backups before relying on it in production.

A small newspaper and editorial CMS. Go backend, React admin panel, everything is a plugin.
One static binary, SQLite, no CGO. It runs on 1 CPU and 1 GB of RAM.
License: AGPL-3.0-or-later. Version: `v0.2.0` (`sdk/` v1 + `.wpkg` v1 WASM plugin runtime).

The public site and admin panel are in Russian. Technical documentation (English) is published in [`site/`](site/) and on [GitHub Pages](https://svetosar.github.io/Oblivion/).

## Install with Docker / Podman Compose (recommended)

A hardened Compose file is provided in [deploy/docker-compose.yml](deploy/docker-compose.yml) (read-only root filesystem, non-root UID `65532`, no capabilities, 512 MB RAM limit, bound to `127.0.0.1:8080`, works with both `docker compose` and `podman compose`):

```sh
mkdir oblivion && cd oblivion
curl -fLO https://raw.githubusercontent.com/Svetosar/Oblivion/main/deploy/docker-compose.yml
docker compose up -d
```

Create the first administrator and print the secret admin URL (standard `/admin/` returns `404`):

```sh
docker compose exec oblivion /oblivion user create admin admin   # or add --generate
docker compose exec oblivion /oblivion admin-path
```

*(Alternatively, `docker compose logs oblivion` prints a one-time `setup_token` valid for 1 hour while no user exists.)*

- **Reverse proxy & HTTPS:** put Caddy or Nginx in front of `127.0.0.1:8080`. Session cookies are marked `Secure` and do not work over plain HTTP (for local HTTP testing set `OBLIVION_SECURE_COOKIE=false`).
- **Rootless Podman (important):** enable systemd linger and the restart service once so the container stays running after you close SSH and across reboots:
  ```sh
  sudo loginctl enable-linger $USER
  systemctl --user enable --now podman-restart.service
  ```

### Break-glass operator CLI (`/oblivion`)

All emergency and administrative commands run directly inside the container against the live `/data` volume (`SQLite` WAL mode). Optional shell alias for convenience: `alias obl='docker compose exec oblivion /oblivion'`.

| Command | What it does |
|---|---|
| `docker compose exec oblivion /oblivion help` | command overview |
| `docker compose exec oblivion /oblivion doctor [--show-admin-path]` | DB integrity (`PRAGMA quick_check`), active admin count, plugin state, admin URL |
| `docker compose exec oblivion /oblivion user list` | list accounts |
| `docker compose exec oblivion /oblivion user create LOGIN ROLE [--generate]` | create `admin\|editor\|author` (hidden TTY password, pipe, or `--generate`) |
| `docker compose exec oblivion /oblivion user reset-password LOGIN [--generate]` | reset password and end all sessions (asks to type `LOGIN` in TTY) |
| `docker compose exec oblivion /oblivion user revoke-sessions LOGIN \| --all` | immediately end active sessions without changing passwords |
| `docker compose exec oblivion /oblivion user disable LOGIN \| enable LOGIN` | disable/enable account (last active admin cannot be disabled) |
| `docker compose exec oblivion /oblivion plugin list \| enable ID \| disable ID` | list or toggle plugins (WASM plugins toggle live; built-ins after restart) |
| `docker compose exec oblivion /oblivion plugin keygen \| pack \| verify \| inspect` | author & inspect self-signed `.wpkg` v1 plugin packages |
| `docker compose exec oblivion /oblivion plugin install \| update \| remove \| catalog` | decentralized `.wpkg` plugin & signed catalog management |
| `docker compose exec oblivion /oblivion admin-path [--rotate]` | print or rotate the secret admin URL (`--rotate` takes effect after restart) |
| `docker compose exec -T oblivion /oblivion backup - > backup.tar.gz` | live SQLite snapshot and coordinated media copy |
| `docker compose exec -T oblivion /oblivion restore - < backup.tar.gz` | restore into an empty `/data` directory |

Destructive commands require interactive confirmation in a TTY (`yes`, `LOGIN`, or `ALL`), and refuse to run in non-interactive scripts unless `--yes` is passed.
After a password reset the sign-in throttle of that account may delay the next attempt for up to two minutes.

## Install by hand

```sh
podman volume create oblivion-data
podman run -d --name oblivion --restart unless-stopped \
  --read-only --cap-drop=ALL --security-opt no-new-privileges --memory 512m \
  -p 127.0.0.1:8080:8080 -v oblivion-data:/data \
  -e OBLIVION_TRUSTED_PROXIES=127.0.0.1 \
  localhost/oblivion:dev
podman logs oblivion      # prints a one-time setup token (valid one hour) while no user exists
```

Open the secret admin URL printed by `podman run --rm -v oblivion-data:/data localhost/oblivion:dev admin-path` (standard `/admin/` returns 404) and create the first administrator with that token.
Accounts and backups are then managed with the helper, or by one-shot containers of the same image:
`podman run --rm -i -v oblivion-data:/data IMAGE user list` (the password is read from standard input only).

## First steps in the admin panel

1. Settings: set `base_url` to the public address, for example `https://example.com` (no path).
   Without it the sitemap, feed and canonical links are not correct.
2. Write a post. The field "Author" is the public nickname: letters (including Cyrillic and Latin), digits, space and `. _ -`, 2 to 32 characters.
   It can never equal or contain the login of any account (including look-alike homoglyphs), so logins are not published.
3. Passwords: printable ASCII only (no Cyrillic), at least 15 characters. The rule is applied when a password is set.

## Configuration (environment)

| Variable | Default | Meaning |
|---|---|---|
| `OBLIVION_LISTEN` | `127.0.0.1:8080` (`0.0.0.0:8080` in the image) | listen address |
| `OBLIVION_DATA_DIR` | `./data` (`/data` in the image) | SQLite file and media |
| `OBLIVION_SECURE_COOKIE` | `true` | set `false` only for plain HTTP development |
| `OBLIVION_TRUSTED_PROXIES` | empty | IPs or CIDRs whose `X-Forwarded-For` is trusted |
| `OBLIVION_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `OBLIVION_LOG_JSON` | `false` (`true` in the image) | JSON log lines |
| `OBLIVION_PLUGIN_INSTALL_FROM_ADMIN` | `false` | allow `.wpkg` install/remove/catalogs from Admin UI (Zero-Trust default: CLI only) |
| `OBLIVION_MAX_PLUGIN_MB` | `32` | max `.wpkg` payload size in MiB (`1..128`) |

`TRUSTED_PROXIES` matters: without it every visitor behind your proxy has the proxy's address, so the sign-in
throttle treats all visitors as one client. The server logs a warning when it sees `X-Forwarded-For` from a peer it does not trust.
Set it to the address your proxy connects from. If you are not sure which one it is, look at the `client` value in the warning above; I have not verified which address a proxy on the same host presents to a rootless Podman container.

## 512 MB host profile

The default Compose limit is `512m` (intended for a 1 GB host). On a 512 MB VPS, cap the container below host RAM so the OS and container runtime have headroom:

```sh
--memory=384m --cpus=1 -e GOMEMLIMIT=200MiB
```

Measured on `localhost/oblivion:dev` (`--read-only --cap-drop=ALL --security-opt no-new-privileges --memory=384m --cpus=1 -e GOMEMLIMIT=200MiB`):
- 24 MP JPEG upload + 480/960/1600 variant generation: **3.05 s**
- 32 concurrent clients over 3 s (`/`, `/rubric/gorod`, 404): **3208 ok, 0 errors**
- Peak RSS (`VmHWM`): **99,724 kB (~97.4 MiB)**, `OOMKilled: false`

## Backup, restore, update

- Backup: `docker compose exec -T oblivion /oblivion backup - > backup-$(date +%F).tar.gz`. The server may stay running: an advisory file lock coordinates the SQLite snapshot and plugin file copy with deletions so referenced media files are not removed before being archived. Keep copies off the host.
- Restore: `docker compose exec -T oblivion /oblivion restore - < backup.tar.gz` into an empty `/data` directory.
  The archive is checked (checksum, one database, no traversal or links) and the database is integrity-checked before use.
- Update: back up first, then `docker compose pull && docker compose up -d`.

## Sign-in blocks in the log (fail2ban)

When the throttle blocks a sign-in the server writes one warning per block. For a blocked network it includes the client address:

```
level=WARN msg="sign-in blocked" plugin=auth kind=network client=203.0.113.9 retry_after=2m0s
```

With JSON logs (the image default) the same fields are JSON keys. Blocks of a single username (`kind=username`) have no address
and no login name. This line is the only place where a visitor's IP address is written; the access log of successful
`/healthz` checks is silenced.

A fail2ban filter (`/etc/fail2ban/filter.d/oblivion.conf`) for the JSON form:

```
[Definition]
failregex = "msg":"sign-in blocked".*"kind":"network".*"client":"<HOST>"
```

I have only checked the shape of the pattern against sample lines, not inside a running fail2ban. Test it with `fail2ban-regex`.
The built-in throttle already slows guessing; fail2ban is an extra layer, not a requirement.

## Reverse proxy (Caddy / Nginx)

Terminate HTTPS in front of `127.0.0.1:8080`. Cookies use `__Host-`, so serve the site from the root of its own domain.

**Caddy** (`/etc/caddy/Caddyfile`, automatic HTTPS + `X-Forwarded-For`):

```caddyfile
example.com {
	reverse_proxy 127.0.0.1:8080
}
```

**Nginx** (`/etc/nginx/sites-available/oblivion.conf`, with `client_max_body_size 12m` so 10 MB image uploads do not fail with `413`):

```nginx
server {
	listen 443 ssl http2;
	server_name example.com;
	# ssl_certificate / ssl_certificate_key ...

	client_max_body_size 12m;

	location / {
		proxy_pass http://127.0.0.1:8080;
		proxy_set_header Host $host;
		proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
		proxy_set_header X-Forwarded-Proto $scheme;
	}
}
```

If you see a warning in `docker compose logs oblivion` about untrusted forwarding headers, set `OBLIVION_TRUSTED_PROXIES` to the `client` address shown in that warning and run `docker compose up -d`.

## TLS notes

The application sends `Strict-Transport-Security: max-age=63072000` (no `includeSubDomains`, no `preload`).
Terminate TLS in your proxy. Cookies use the `__Host-` prefix, so the site must be served from the root of its own host name.

## Develop

```sh
make check        # vet and race tests, required before every commit
make admin        # build the SPA (Node, npm ci)
make run          # admin + build + run with OBLIVION_SECURE_COOKIE=false
cd admin && npm run typecheck
```

Official plugins may import only `sdk/` from the kernel (enforced by `plugins/boundary_test.go`).
