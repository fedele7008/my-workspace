# Contributing to my-workspace

my-workspace is a personal workspace-helper CLI written in Go for Linux (bash, zsh and fish). A small core hooks into the shell with one rc line and registers user-named shell functions; add-ons are separate executables that do the real work. This page is the entry point for contributors. The user documentation is a static site: open [docs/site/index.html](docs/site/index.html) straight from disk in a browser.

## Prerequisites

- Go 1.26 or newer (`go.mod` declares `go 1.26.0`).
- Docker, for the shell and end-to-end tests. They run only inside the test containers, never against your real shell.
- On an arm64 machine, such as Docker Desktop on Apple silicon, amd64 emulation enabled if you want `make test-docker-amd64`.
- `git`. The repo add-on and its tests call it.

## Everyday commands

| Command | What it does |
| --- | --- |
| `make test` | Runs `go test ./...` on the host. Host-safe: the shell tests detect that they are not in a lane and skip. |
| `make test-docker` | Builds each lane image (`min`, `fish31`, `latest`) and runs the shell tests in a hardened, non-root container. Every lane runs even after one fails, a per-lane summary is printed, and the exit status is 1 if any lane failed. |
| `make test-docker LANES=latest` | Runs a subset of lanes. An unknown lane fails before anything is built. |
| `make test-docker SHELLTEST_RUN=TestRepoPicker` | Passes a Go `-run` pattern to the shell tests in each lane. |
| `make test-docker-amd64` | Runs the `latest` lane once under `linux/amd64` emulation, because company hosts are amd64. Slower. |
| `make gen-shell-names` | Regenerates the committed builtin and reserved-word lists from the real shells in every lane. Commit the result. |

`DOCKER`, `IMAGE` and `DOCKER_PLATFORM` are also Makefile variables. The [testing guide](docs/dev/testing.md) explains all of this in detail.

## Ground rules

- Shell and end-to-end tests run only inside the Docker lanes. Never point a test at your real rc files, kubeconfig or repositories.
- Add-ons never emit shell code. They return typed directives and the core renders them with one audited quoting implementation (`internal/dialect`).
- stdout is reserved for data that a caller captures or evals (the init script, JSON answers). Messages for humans go to stderr. Every string interpolated into a message from a file or a remote is stripped of control characters.
- Directories come only from `internal/paths`. Do not use `os/user` or `os.UserConfigDir`: they behave differently under LDAP users and on macOS.
- YAML goes only through `internal/yamlio`. Writes to user files are atomic or locked (`internal/fsutil`).
- Makefile recipes are POSIX `sh` with portable tool flags, because the usual development host is macOS.
- Keep the shell safe: a problem at shell start must degrade to a warning, never break the user's shell.

## Developer guide

- [Architecture](docs/dev/architecture.md): components, the shell start path, the command path, queries and the picker.
- [Package map](docs/dev/packages.md): every package and what it is for.
- [Add-on protocol and SDK](docs/dev/addon-protocol.md): the core side of the protocol, compatibility policy and SDK maintenance.
- [Testing](docs/dev/testing.md): the test layers, Docker lanes and how to add a test.
- [Conventions](docs/dev/conventions.md): the stack, output rules and commit style.
- [Workflow](docs/dev/workflow.md): how work is planned and verified, and how the docs are refreshed.

## Documentation

The same developer guide is published as the Contributing section of the static site under `docs/site/`. The Markdown files are the source of truth: edit `CONTRIBUTING.md` or `docs/dev/NAME.md` first, then mirror the change into `docs/site/contributing.html` or `docs/site/dev-NAME.html` with identical headings in the same order. Always finish with:

```
sh docs/check-docs.sh
```

It checks links, the shared menu, heading parity between each Markdown file and its page, `MW_` names against the code, and that the site loads nothing from the network.
