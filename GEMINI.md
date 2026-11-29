# Oblivion CMS (codename) — Project Rules for Gemini (Antigravity)

Small, privacy/security-first newspaper CMS. Go backend + React admin, "everything is a plugin".
Target: 1 GB RAM, 1 CPU, Ubuntu amd64, Podman/Docker. **Beta deadline: 2026-12-04.**
License: AGPL-3.0-or-later (SPDX header in every Go file).

## Mandatory Working Rules (from the user — ABSOLUTE)
- Deviating from these rules is categorically forbidden. If a rule blocks you, stop and ask.
- Merge into `main` ONLY after the user explicitly agrees to that specific merge.
- The public site must be in Russian. Admin UI is in Russian (or English where explicitly requested).
- Never state what you haven't verified (run it, test it, `go doc`, official docs). If unverified, say "не уверен / не проверял".
- Criticize everything hard: user's ideas, your own plan/code, libraries. Don't just agree.
- No flattery. If a solution is bad, say so at once and plainly. Criticism must be on the merits: specific, with the reason and a better alternative.
- Do not touch or mention `docs/GUIDE.ru.md` until the user asks (it is on hold).
- Use matching Antigravity skills (e.g. `container-scanning`, `sast-scanning`, `dast-scanning`, `dependency-scanning`, `vulnerability-scanning`, `llm-app-security`, etc.) when relevant before doing security/infra reviews by hand.
- Use `invoke_subagent` sparingly (focused prompts, e.g. `flash` / `flash_lite` for isolated lookups or `browser` for UI verification).
- Talk to the user in Russian. Code, comments, and commit messages in English.
- Web research: use `search_web` (and `curl`/`wget` when needed). No project secrets or personal data in search queries. Downloading dependencies and build tools (Go modules, npm packages, container images) is allowed without limits.
- Server setup is handled by the user (no root, don't plan host root setup).
- Check that the license of every new dependency (Go and npm) is AGPL-3.0-or-later compatible before adding it.
- Git: small logical commits, every commit ends with `Co-Authored-By:` naming the model that actually authored the commit (`Co-Authored-By: Gemini <noreply@google.com>` or `Co-Authored-By: Claude <noreply@anthropic.com>`) ONLY. NEVER add a `Claude-Session:` trailer or any session URL. Never push unless asked. Keep `main` green on every commit (`make check`); work in feature branches.
- Never commit untracked local planning/lock files (`planv4.md`, `planv5.md`, `skills-lock.json`, `*.test`, `*.out`).
- The name "oblivion" is a codename: keep it centralized (`internal/brand`), never bake it into cookie names, headers, or plugin-visible strings.
- No CGO (`CGO_ENABLED=0`). Keep RAM low (`GOMEMLIMIT=256MiB`).
- Project memory dir: `~/.claude/projects/-home-svetosar-oblivion/memory/` — read `progress-and-decisions.md` first on resume and update it when state changes.
- Keep memory files `gotchas.md` (traps) and `bugs.md` (open defects) concise (one line per entry). Read both before a review and before proposing a fix; check whether there is a simpler cause or fix.
- The user is new to Go: explain in plain Russian which part of the project is affected. On resume, say what you will work on and wait for the go-ahead.

## Commands
- `make check` — `go vet ./...` + `go test -race ./...` (required before every commit)
- `go test -race -run <Name> ./plugins/<id>/` — single test
- `make admin` — build the SPA (needs Node; wipes `internal/admin/dist`, runs `npm ci && npm run build`)
- `make build` — static binaries `bin/oblivion` & `bin/oblivionctl`; embeds whatever is in `internal/admin/dist`
- `make run` — admin + build + run with `OBLIVION_SECURE_COOKIE=false`
- `make image` — Podman image (`--format docker` keeps `HEALTHCHECK`)
- `cd admin && npm run typecheck` — TypeScript check (there are no admin unit tests or linter yet)
- Environment variables: `docs/GUIDE.ru.md` section 9 (do not edit or mention `docs/GUIDE.ru.md` unless asked).

## Architecture
- `sdk/` — public plugin API (v0, unstable in beta). The ONLY kernel package official plugins may import (enforced by `plugins/boundary_test.go`).
- `internal/{brand,config,db,httpx,plugins,server,admin}` — kernel: HTTP, SQLite + migrations, plugin manager, hook bus; `admin` serves the embedded SPA. Kernel stays tiny.
- `admin/` — React + TypeScript + Vite sources of the admin SPA.
- `plugins/<id>/` — official native plugins (`auth`, `content`, `media`…). `auth` provides `sdk.ServiceIdentity` and is *essential*: kernel refuses to start without it (fail closed).
- `cmd/oblivion`, `cmd/oblivionctl` — server & operator CLI binaries. `deploy/Containerfile` — `FROM scratch` image.
- Plugin enable/disable takes effect after restart.

## Beta Scope (MVP)
- Done: `auth` (incl. `default_byline`), `content` (newspaper theme «Ракушки», rubrics, RSS/SEO, caches, list filters), `media` (24 MP limit, 480/960/1600 variants + `srcset`), React admin (newspaper editor, Rubrics, Toast, AlertDialog).
- Remaining: Alpine-sourced `FROM scratch` container (`deploy/Containerfile`), M0 plugin manager + B4 dynamic menu + `README.md`.
- Cut to post-beta: TOTP, passkeys, WASM, audit, theme system, WYSIWYG editor, Stage 6 extras (`A2`, `A4`, `M2`, `O1`, `M1`).

## Security Conventions
- Fail closed; never silently anonymous on identity errors. Constant-time compares for secrets. Store only hashes of tokens.
- Cookies: `__Host-` prefix when Secure, `HttpOnly`, `SameSite=Strict`. CSRF header + `Origin`/`Sec-Fetch-Site` checks on mutations.
- Sanitize rendered Markdown (`bluemonday`). Detect uploads by magic bytes, strip EXIF.
- Output of `content.html` filters is untrusted: sanitize it again.
- Never gzip `Cache-Control: no-store` responses (BREACH); `sdk.WriteJSON` marks API replies `no-store`.
- Login and password-change checks go through `attempt` (limiter reservation before hashing).

## Code Gotchas
- `content` plugin: every write that changes sitemap/feed/front-page bumps `Plugin.version` before responding.
- Test through the real middleware chain (`plugins/integration_test.go`).
