# 04: Support per-service build_args and custom dockerfile path

**Type:** build

**What to build:** Allow each `Service` in `build.yaml` to specify `build_args` (`map[string]string`) and a custom `dockerfile` path (relative to the service directory), passing `--build-arg <k>=<v>` and `-f <path>` to Docker.

**Layer:** `config`, `builder`

**Blocked by:** None (can start immediately)

**Non-goals:** Does not support `.env` file auto-loading into `build_args`.

**Invariants touched:** `build_args` keys must be sorted deterministically when constructing command args so tests and logs are reproducible; `build_args` values should not be logged if marked sensitive, and `dockerfile` must stay within the service context or resolve cleanly relative to `Service.Name`.

**Verify:** `go test ./...` passes; building a service with `build_args: { VITE_MODE: production }` and a non-default `dockerfile` succeeds.

**Status:** ready-for-agent

- [ ] `Service` config accepts `build_args` (`map[string]string`) and `dockerfile` (`string`).
- [ ] `builder` emits sorted `--build-arg key=val` flags and `-f <dockerfile>` when configured.
- [ ] `dockerz config validate` verifies `dockerfile` exists when specified.
- [ ] Unit tests cover deterministic arg ordering and missing-dockerfile validation error.
