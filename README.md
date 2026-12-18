<div align="center">

<img src="assets/logo.png" alt="dockerz logo" width="180">

# dockerz

**Build and push many Docker images in parallel, with smart change detection for monorepos and CI.**

[![Go](https://img.shields.io/badge/Go-1.25-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![Module](https://img.shields.io/badge/module-github.com%2Faddy--47%2Fdockerz-2496ED?style=flat-square)](go.mod)
[![Release](https://img.shields.io/badge/release-v3.3.0-6f42c1?style=flat-square)](https://github.com/addy-47/dockerz/releases)
[![License](https://img.shields.io/badge/license-MIT-green?style=flat-square)](LICENSE)

</div>

## What it is

`dockerz` is a Go CLI that turns a repository full of Dockerfiles into a
parallel build pipeline. It discovers services, builds their images
concurrently, optionally pushes them, and decides per service whether a build
is needed at all.

Change detection is opt-in: no flags builds every service; `--smart` decides
per service, and `--git-track` uses Git history to find changes.

## Features

- **Parallel builds and pushes.** `max_processes` build workers; `push_concurrency` for pushes.
- **Smart decisions per service.** `--force` > image in registry (`docker manifest inspect`) > Git change > skip.
- **Monorepo discovery.** Explicit entries, directory scans, auto-discovery, and changed-services files, deduplicated by path.
- **Per-service configuration.** Target, platform, build args, Dockerfile, secrets, tag, and image name.
- **BuildKit cache modes.** `none`, `inline`, or `registry`; plus `--dry-run`, changed-services files, and a live TTY display.
- **Multi-registry URLs.** Any OCI registry; auth hints for GAR, ECR, ACR, and generic hosts.

## Install

Requires Go 1.25 or newer and Git for source builds.

```bash
go install github.com/addy-47/dockerz/cmd/dockerz@latest
# or from a clone:
git clone https://github.com/addy-47/dockerz.git && cd dockerz
go build -o dockerz ./cmd/dockerz
```

Prebuilt releases come from GoReleaser for Linux, macOS, and Windows on `amd64` and `arm64`: `tar.gz` archives (`zip` on Windows) plus `checksums.txt`, on the [releases page](https://github.com/addy-47/dockerz/releases). Verify with `dockerz --version`.

## Quick start

Minimal `build.yaml`:

```yaml
registry_url: registry.example.com/my-team   # optional; omit for local images
global_tag: latest                          # optional; defaults to short Git commit
push_to_registry: true
cache_type: inline

services:
  - name: services/api
    image_name: my-api
    target: production
    build_args:
      VITE_MODE: production
  - name: services/worker
```

```bash
dockerz init                              # write a sample build.yaml
dockerz config validate                   # check build.yaml
dockerz build --smart --git-track --dry-run
dockerz build --smart --git-track --registry-url registry.example.com/my-team --push-to-registry
```

`dockerz init` refuses to overwrite an existing `build.yaml`.

## Configuration reference

`build.yaml` is loaded with strict key checking: an unknown key or wrong type
is an error. Environment variables are not used; CLI flags override the file
only when explicitly set.

### Global fields

| Field | Type | Default | Description |
|---|---|---|---|
| `services_dir` | string or list | empty | Directories to scan. A comma-separated string is accepted for compatibility. |
| `registry_url` | string | empty | Any OCI registry (`host[:port][/path]`). Empty means local `image:tag` names. |
| `project`, `gar`, `region` | string | empty | Deprecated GAR fields. Combined into `registry_url` when `use_gar` is true. |
| `use_gar`, `push_to_gar` | bool | false | Deprecated. GAR-specific alternatives to `registry_url` / `push_to_registry`. |
| `global_tag` | string | short Git commit | Tag for every image unless a service sets `tag`. |
| `max_processes` | int | 4 | Parallel builds. `0` becomes 4. |
| `platform` | string | host default | Global target platform, e.g. `linux/amd64`. |
| `push_to_registry` | bool | false | Push after successful builds. Requires `registry_url`. |
| `push_concurrency` | int | 2 | Concurrent pushes. |
| `enable_buildkit` | bool | true | Use `docker buildx`. An explicit `false` is kept. |
| `cache_type` | string | `inline` | `none`, `inline`, or `registry`. |
| `enable_resource_monitoring` | bool | false | Track CPU, memory, and disk while building. |
| `max_cpu_threshold`, `max_memory_threshold`, `max_disk_threshold` | float | 80/85/90 bare metal, 65/70/75 container, 70/75/80 WSL | Percent thresholds. |
| `smart` | bool | false | Enable per-service build decisions. |
| `git_track` | bool | false | Enable Git change detection. |
| `git_track_depth` | int | 2 | Commits analyzed. `0` means full history; `1` is rejected. |
| `force` | bool | false | Build everything, ignoring smart decisions. |
| `cache`, `cache_ttl` | bool / duration | false / `24h` | Deprecated no-ops. They do not affect build decisions. |
| `git_cache_ttl` | duration | `5m` | TTL for cached Git operations. |
| `input_changed_services` | string | empty | `.txt` file listing service paths to include. |
| `output_changed_services` | string | empty | `.txt` file where selected services are written. |
| `secrets` | list | empty | Global BuildKit secrets. See below. |

### Per-service fields (`services[]`)

| Field | Type | Default | Description |
|---|---|---|---|
| `name` | string | required | Service path, also its display name. |
| `image_name` | string | normalized directory name | Image repository name. |
| `tag` | string | `global_tag` | Overrides the global tag for this service. |
| `target` | string | empty | Multi-stage Dockerfile target. |
| `platform` | string | `platform` | Overrides the global platform. |
| `build_args` | map | empty | `--build-arg` values. Key case is preserved. |
| `dockerfile` | string | `Dockerfile` | Custom Dockerfile path inside the service. |
| `secrets` | list | empty | Service BuildKit secrets. |

Platform precedence: CLI `--platform` > service `platform` > global `platform`.

### Secrets

```yaml
secrets:                      # global
  - { id: npm_token, env: NPM_TOKEN }      # value read from the environment
services:
  - name: services/web
    secrets:
      - { id: npm_token, src: secrets/.npmrc }   # relative to the service dir
```

Each entry sets exactly one of `env` or `src`. `src` must stay inside the
service directory; absolute paths and `..` escapes are rejected. Service
entries with the same `id` override global entries, and other service entries
are appended. Secrets require active BuildKit (`enable_buildkit: true` and
`cache_type` not `none`). Values are never written to logs or `build.log`.

## CLI reference

Commands: `dockerz` (banner, `--version` / `-v`), `dockerz build [flags]`,
`dockerz init`, `dockerz config validate [-c path]`, and
`dockerz completion bash|zsh|fish`.

### `dockerz build` flags

| Flag | Default | Description |
|---|---|---|
| `--config`, `-c` | `build.yaml` | Configuration file. |
| `--max-processes`, `-m` | 0 (-> 4) | Parallel builds. |
| `--registry-url` | empty | OCI registry URL. |
| `--push-to-registry` | false | Push after successful builds. |
| `--push-concurrency` | 0 (-> 2) | Concurrent pushes. |
| `--global-tag` | empty | Tag override; otherwise `global_tag` or the short commit. |
| `--platform` | empty | Target platform; wins over service and global values. |
| `--service` | empty | Restrict by name, `image_name`, or path. Repeatable or comma-separated, case-insensitive. `--only` is a hidden alias. |
| `--services-dir` | empty | Comma-separated directories, overriding the file. |
| `--input-changed-services` | empty | `.txt` input list. |
| `--output-changed-services` | empty | `.txt` output list. |
| `--smart` | false | Enable smart orchestration. |
| `--git-track` | false | Enable Git change tracking. |
| `--depth` | 2 | Git depth. `0` = full history; `1` is invalid. Does not enable tracking by itself. |
| `--force` | false | Rebuild everything. |
| `--dry-run` | false | Preview only. |
| `--cache-type` | empty (-> `inline`) | `none`, `inline`, or `registry`. |
| `--git-cache-ttl` | empty | Go duration for the Git cache. |
| `--cache`, `--cache-ttl` | false / empty | **Deprecated no-ops.** |
| `--project`, `--region`, `--gar`, `--use-gar`, `--push-to-gar` | empty/false | **Deprecated** GAR alternatives to `--registry-url` / `--push-to-registry`. |

## Smart builds

With `--smart`, each service gets one decision:

1. `--force` is set -> **build**.
2. `registry_url` is set and the image tag exists -> **skip**.
3. Git tracking is on and files changed -> **build**.
4. Otherwise -> **skip**.

The registry check runs only when `registry_url` is set, Git tracking is on,
and force is off. Without `--smart`, every service builds; `--git-track` alone
only logs changes. Depth `0` means full history (diff against the root
commit), the default is `2`, and `1` is rejected because it compares HEAD with
itself.

## CI example

```yaml
# .github/workflows/images.yml
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0          # needed for Git change detection
      - uses: actions/setup-go@v5
        with:
          go-version: '1.25'
      - run: go build -o dockerz ./cmd/dockerz
      - name: Build changed images
        run: |
          ./dockerz build --smart --git-track --depth 2 \
            --registry-url "$REGISTRY" --push-to-registry \
            --output-changed-services changed.txt
        env:
          REGISTRY: ${{ secrets.REGISTRY_URL }}
```

Authenticate Docker to your registry first (for example
`gcloud auth configure-docker`, `aws ecr get-login-password`, or
`docker login`). `dockerz` checks registry auth before building unless
`--dry-run` is set.

## Exit semantics

- Exit `0` when all builds and pushes succeed.
- Exit `1` when any build fails, any push fails, or configuration is invalid.
- Exit `130` on Ctrl+C while the live display is active.

A `build.log` file with timestamped, categorized messages is written in the
working directory.

## Troubleshooting

| Symptom | Check |
|---|---|
| "registry authentication failed" | Run `docker login <host>` for the `registry_url` host, or the provider hint in the error. |
| No services discovered | Each service path needs a real `Dockerfile`. Check `services_dir` and `--service` filters. |
| Everything builds despite `--smart` | Change detection needs `--git-track`; the registry check also needs `registry_url`. |
| Git changes are missed | Increase `--depth`, or use `0`. CI checkouts often need `fetch-depth: 0`. |
| Secrets rejected | Set `enable_buildkit: true`, a non-`none` `cache_type`, and export any `env:` variable. |
| `--cache` does nothing | It is deprecated. Use `--git-track` and `--cache-type`. |

## Architecture

Entry point `cmd` -> feature packages -> leaf packages. Imports never point
upward.

| Module | Path | Purpose |
|---|---|---|
| builder | `internal/builder/` | Parallel builds, push manager, registry checks |
| smart | `internal/smart/` | Per-service build decisions |
| discovery | `internal/discovery/` | Service discovery and input-file parsing |
| config | `internal/config/` | YAML loading, validation, secrets |
| git | `internal/git/` | Change detection and diff analysis |
| cache | `internal/cache/` | Layer, hash, file, memory, and registry caches |
| display, logging | `internal/display/`, `internal/logging/` | Live TTY display, console output, and `build.log` |

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for setup, test layout, and branch
workflow. Run `make all` before opening a pull request.

## License

[MIT](LICENSE) (c) 2026 addy-47
