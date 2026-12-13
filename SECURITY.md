# Security Policy

## Supported Versions

This project is in pre-1.0 alpha/beta development. Security fixes are applied to the active development branch and the latest tagged release only.

| Version | Supported |
| --- | --- |
| `main` (development) | Yes |
| Latest `0.1.x` release | Yes |
| Older tags | No |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Report vulnerabilities privately through GitHub Security Advisories:
- **Advisory form:** https://github.com/Svetosar/Oblivion/security/advisories/new

Please include:
- The commit hash or release tag you tested.
- Clear steps to reproduce the issue (or a minimal proof of concept).
- Expected vs. actual behavior and estimated security impact.

### Response Expectations

This is a solo-maintained project:
- **Initial acknowledgement:** within 7 days.
- **Triage & status updates:** as fixes are investigated and verified.
- **Coordinated disclosure:** please allow reasonable time to prepare and release a fix before public disclosure.

## Security Model & Implemented Controls

The CMS follows a privacy- and security-first, fail-closed design for constrained single-node deployments (512 MB–1 GB RAM, 1 CPU):

- **Authentication & Sessions (`auth` essential plugin):**
  - The kernel refuses to start if the `auth` plugin (`sdk.ServiceIdentity`) is missing or disabled (fail closed; errors never fall back to anonymous access).
  - Passwords are hashed with `Argon2id` behind a bounded concurrency semaphore; session tokens are stored only as `SHA-256` hashes.
  - Cookies use the `__Host-` prefix when `Secure` is enabled, `HttpOnly`, and `SameSite=Strict`.
  - State-changing API requests require CSRF header + `Origin`/`Sec-Fetch-Site` verification.
- **Stealth Admin & Brute-Force Protection:**
  - The admin panel is served under a random `/<32-char>/admin/` prefix; direct hits to `/admin/` or un-gated `/api/v1/auth/*`, `/api/v1/kernel/*`, and `/api/v1/ext/*` endpoints return `404`.
  - Login protection combines per-network (`IPv6 /64`) and per-user rate limiting, an invisible `SHA-256` proof-of-work challenge, and a procedural puzzle CAPTCHA triggered on suspicious activity.
- **Content, Media & HTTP Hardening:**
  - Rendered Markdown is sanitized with `bluemonday`; output from `content.html` filter hooks is treated as untrusted and re-sanitized.
  - Media uploads are validated by magic bytes, capped at 24 MP, and stripped of EXIF metadata.
  - Responses with `Cache-Control: no-store` are never gzip-compressed (BREACH mitigation).
  - Strict `Content-Security-Policy` and `Permissions-Policy` headers are applied at the outermost middleware layer.
- **WASM Plugin Sandbox (`wazero`, `wasip1` + JSON ABI) & `.wpkg` v1 Supply Chain:**
  - Third-party WASM plugins run with linear memory page caps, execution timeouts, per-plugin KV quotas, strict capability allowlist (`storage.kv`/`kv`, `http.api`, `hooks` only), and no raw SQL access.
  - WASM hook subscriptions are restricted to `content.*` and `media.*` (never `auth.*` or `kernel.*`).
  - Third-party plugins are distributed in the canonical single-file `.wpkg` v1 binary format (fixed 128-byte header, strict verify-before-parse `Ed25519ph` over `SHA-512`, no trailing bytes, zero-metadata gzip for signed packages only).
  - Network installs and updates enforce `Ed25519ph` signatures, TOFU public-key pinning, anti-downgrade protection, SSRF-safe HTTPS downloads (blocking private/loopback/link-local IPs after DNS), and signed `catalog.json` anti-rollback/anti-freeze (`serial` + `expires_at`).
  - Web-based plugin installation/removal is disabled by default (`OBLIVION_PLUGIN_INSTALL_FROM_ADMIN=false`, Zero-Trust) and requires admin password re-verification via the rate-limited `PasswordVerifier` when enabled.
  - Admin plugin settings are rendered strictly from a validated JSON Schema—no third-party JavaScript runs in the admin UI.
  - *Trust boundary note:* compiled-in native plugins (`plugins/*`) run in-process and are treated as trusted code; capability boundaries are a hard sandbox only for WASM plugins.
- **Container & Runtime Hardening:**
  - Static `CGO_ENABLED=0` binary in a `FROM scratch` image running as non-root UID `65532` with a read-only root filesystem, `cap_drop: ALL`, `no-new-privileges`, and `pids_limit: 128`.

## Scope

### In Scope
- Authentication, session, CSRF, or `adminGate` bypasses.
- XSS, HTML sanitization bypasses (including via `content.html` filters), or CSP bypasses.
- WASM sandbox escapes, capability/hook allowlist bypasses, or host-call privilege escalation.
- Unintended PII or credential leakage (logs, API responses, session storage).
- Unauthenticated resource exhaustion / DoS on 512 MB–1 GB hosts.

### Out of Scope
- Running in production with `OBLIVION_SECURE_COOKIE=false` or without a TLS-terminating reverse proxy.
- Compromise of the host OS / `root` account or physical access to the server.
- Social engineering, phishing, or denial-of-service requiring already-compromised admin credentials (except where explicitly bounded by sandbox/DoS limits).
