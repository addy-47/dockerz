# 05: Add --service filter to dockerz build

**Type:** build

**What to build:** Add a repeatable `--service` (alias `--only`) flag to `dockerz build` so a user can build and push one or more named services from `build.yaml` (e.g. `dockerz build --config infra/local/build.yaml --service webapp`) without editing `build.yaml` or relying on `--git-track`.

**Layer:** `cmd/dockerz`, `config`, `discovery`

**Blocked by:** None (can start immediately)

**Non-goals:** Does not change `--git-track` or `--services-dir` discovery semantics when `--service` is omitted.

**Invariants touched:** Must match against either `Service.Name` or `Service.ImageName` (or discovered directory name) and fail fast with a clear error if any requested service name is not found.

**Verify:** `go test ./...` passes; `dockerz build --dry-run --service webapp` selects only `frontend/webapp`, and `--service does-not-exist` exits non-zero before starting any build.

**Status:** ready-for-agent

- [ ] Repeatable `--service` / `--only` flag added to `dockerz build`.
- [ ] Filters the resolved service list by `name` or `image_name`, preserving error-on-unknown-service.
- [ ] Works cleanly with `--dry-run` and `--push-to-registry`.
- [ ] Unit tests cover single match, multiple matches, and unknown service error.
