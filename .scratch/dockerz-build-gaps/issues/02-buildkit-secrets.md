# 02: Support BuildKit --secret mounts (global and per-service)

**Type:** build

**What to build:** Allow `build.yaml` (at both top-level `Config` and per-`Service` level, with per-service overriding/extending global) to declare BuildKit secrets (`id`, `env`, `src`) so `RUN --mount=type=secret,...` Dockerfiles (such as private npm registry auth) can build and push through `dockerz`.

**Layer:** `config`, `builder`, `cmd/dockerz`

**Blocked by:** None (can start immediately)

**Non-goals:** Does not support `--build-arg` secrets or automatic secret resolution from external cloud secret managers inside `dockerz`.

**Invariants touched:** Secret values must never be printed to stdout, `build.log`, or `--dry-run` output; validation must fail fast if secrets are configured while `enable_buildkit` is false or `cache_type: none` falls back to non-BuildKit `docker build`.

**Verify:** `go test ./...` passes; a service using `RUN --mount=type=secret,id=gcp_access_token,env=GCP_ACCESS_TOKEN` builds cleanly via `dockerz build` without `401 Unauthorized`.

**Status:** ready-for-agent

- [ ] `SecretSpec` (`id`, `env`, `src`) added to `Config` and `Service` with validation (requires `id` and exactly one of `env` or `src`).
- [ ] `builder` passes `--secret id=...,env=...` or `--secret id=...,src=...` to `docker buildx build`.
- [ ] Config validation and `--dry-run` fail clearly if secrets are set without BuildKit active.
- [ ] Unit tests verify secret validation, per-service precedence, and redaction in logs/errors.
