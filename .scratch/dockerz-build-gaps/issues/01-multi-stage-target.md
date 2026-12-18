# 01: Support multi-stage target per service

**Type:** build

**What to build:** Allow each service in `build.yaml` to specify a `target` stage (e.g. `production`), and pass `--target <stage>` to both BuildKit (`docker buildx build`) and traditional `docker build` so multi-stage Dockerfiles do not silently build a trailing `development` stage.

**Layer:** `config`, `builder`, `cmd/dockerz`

**Blocked by:** None (can start immediately)

**Non-goals:** Does not add a global `--target` CLI override or auto-detect stage names inside Dockerfiles.

**Invariants touched:** Preserves existing behavior when `target` is omitted; `dockerz config validate` must accept the new field.

**Verify:** `go test ./...` passes; `dockerz build --dry-run` shows the configured target and a multi-stage Dockerfile with a trailing `development` stage builds `production` when `target: production` is set.

**Status:** ready-for-agent

- [ ] `Service` config struct and YAML schema accept `target` (`string`, optional).
- [ ] `builder` appends `--target <stage>` when `Service.Target` is non-empty for both BuildKit and traditional `docker build`.
- [ ] `config` and `builder` unit tests cover `target` parsing and command arg construction.
