# 03: Support --platform (global, per-service, and CLI flag)

**Type:** build

**What to build:** Allow configuring target image architecture via `platform` in `build.yaml` (top-level `Config` and per-`Service` override) and `--platform` on `dockerz build`, passing `--platform <os/arch>` to Docker so builds from ARM64 hosts target `linux/amd64` Cloud Run environments reliably.

**Layer:** `config`, `builder`, `cmd/dockerz`

**Blocked by:** None (can start immediately)

**Non-goals:** Does not implement multi-arch manifest list builds (`linux/amd64,linux/arm64`) with `--load` (which Docker `buildx --load` rejects).

**Invariants touched:** Preserves host-native default when `platform` is unset; CLI `--platform` overrides `build.yaml` values.

**Verify:** `go test ./...` passes; `dockerz build --platform linux/amd64` produces an `amd64` image manifest.

**Status:** ready-for-agent

- [ ] `platform` field added to `Config` and `Service`, plus `--platform` flag on `dockerz build`.
- [ ] Precedence enforced: CLI flag > service `platform` > global `platform` > omitted.
- [ ] `builder` passes `--platform <value>` to both BuildKit and traditional `docker build`.
- [ ] Unit tests cover flag/config precedence and arg generation.
