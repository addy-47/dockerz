# Contributing to dockerz

dockerz is a Go CLI that builds and pushes Docker images in parallel with
smart change detection.

## Prerequisites

- Go 1.25 or newer (see `go.mod`), Docker for integration tests, and git

## Setup

```bash
git clone https://github.com/addy-47/dockerz.git && cd dockerz
go mod download
go build -o dockerz ./cmd/dockerz
```

## Branch workflow

- Work on `dev`, the integration branch, and open pull requests against it.
- `master` is the release branch. Only maintainers merge into it.

## Before submitting

```bash
gofmt -l .        # must print nothing
go vet ./...
go test ./...
go test -race ./...
```

`make all` runs the tests and the build. Fix all failures first.

## Test layout

- Unit tests live next to the package they test (`*_test.go`).
- End-to-end tests live in `tests/smoke.sh`, with scenarios in
  `tests/scenario.md`.
- Fixtures: `tests/sandbox/` (fast services) and `tests/test-project/`
  (full discovery cases).

Add a test for every behavior change, and a `tests/scenario.md` scenario
for user-facing changes.

## Code conventions

- Keep the module boundaries: entry (`cmd`) -> feature (`internal/*`) ->
  leaf (`internal/logging`, `internal/display`). Do not import upward.
- No silent behavior changes. Explain flag, default or output changes in
  the pull request.
- Update `README.md` and `AGENTS.md` when behavior changes.

## Commit style

History mixes Conventional Commit prefixes (`fix:`, `chore:`, `docs:`,
`feat:`) with plain messages and version tags (`v3.2.2: ...`). Keep the
subject short:

```
fix: registry auth error silently swallowed in TTY mode
```

## Reporting bugs

Open an issue with:

- `dockerz --version` output
- Relevant `build.yaml` excerpt, with secrets redacted
- Tail of `build.log`
- The repro command, first tried with `--dry-run`
- Expected and actual behavior

## Security

- Never commit secrets, tokens, keys or credentials.
- In `build.yaml`, secrets must use `env` / `src` references, never inline
  values.
- Report security issues privately to the maintainer, not in a public issue.
