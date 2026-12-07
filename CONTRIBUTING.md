# Contributing to Oblivion CMS

Thank you for contributing! Please follow the workflow and technical constraints below so changes stay small, reviewable, and safe for constrained single-node deployments.

## Branching Model

- `main` — verified stable releases and SemVer tags (`v0.1.x`, `v0.2.0`) only.
- `develop` — active integration branch for completed work.
- Feature/fix branches — short-lived branches created from `develop` using `<type>/<short-kebab-topic>`:
  - `feat/<topic>` — new features
  - `fix/<topic>` — bug fixes
  - `security/<topic>` — security fixes and hardening
  - `docs/<topic>` — documentation updates
  - `chore/<topic>` — CI, dependencies, maintenance
- Open pull requests against `develop`, and delete the feature branch after merge.

## Commits & Code Style

- Keep commits small and logical.
- Use Conventional Commits (`feat:`, `fix:`, `security:`, `docs:`, `chore:`).
- Write code, comments, and commit messages in English (the public site UI is in Russian).

## Required Checks Before Opening a PR

Run all checks locally before submitting changes:

```sh
make check                    # go vet ./... + go test -race ./...
npm --prefix admin run typecheck
make admin && make build
```

## Project Constraints & Architecture

- **License:** `AGPL-3.0-or-later`. Every Go source file must begin with `// SPDX-License-Identifier: AGPL-3.0-or-later`. Every new Go or npm dependency must be compatible with `AGPL-3.0-or-later`.
- **Resource & Build Targets:** Static builds with `CGO_ENABLED=0`, targeting 512 MB–1 GB RAM and 1 CPU (`GOMEMLIMIT=256MiB`).
- **Centralized Codename:** Keep the project codename centralized in `internal/brand`; never hardcode it into cookie names, HTTP headers, or plugin-visible formats.
- **Plugin Boundary:** Official native plugins in `plugins/*` may import **only** `sdk/` from the kernel (enforced by `plugins/boundary_test.go`).

## Security Vulnerabilities

Please **do not** open public GitHub issues for security vulnerabilities. Follow the private reporting process in [SECURITY.md](SECURITY.md).
