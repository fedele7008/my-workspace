# Contributing to my-workspace

> 한국어: [CONTRIBUTING.ko.md](CONTRIBUTING.ko.md)

my-workspace is a small Go program that takes your shell to the right place, such as the right repository checkout, with one short command. A tiny [core](docs/site/en/glossary.html#core) adds [shell functions](docs/site/en/glossary.html#shell-function) to bash, zsh and fish, and separate [add-on](docs/site/en/glossary.html#add-on) programs do the real work.

This page is the front door for contributors. It covers what you need, the commands you will run most, the rules the code keeps and where to read next. It assumes you know Go, but nothing about this project.

The user documentation is a static site in English and Korean. Open [docs/site/index.html](docs/site/index.html) (English) or [docs/site/index.ko.html](docs/site/index.ko.html) (Korean) straight from disk in a browser.

## Prerequisites

You need Go to build the programs and Docker to run the shell tests away from your own shell.

- Go 1.26 or newer (`go.mod` declares `go 1.26.0`).
- Docker, for the shell and end-to-end tests. They run only inside test containers, never against your real shell.
- On an arm64 machine, such as Docker Desktop on Apple silicon, amd64 emulation turned on if you want `make test-docker-amd64`.
- `git`. The repo add-on and its tests call it.

## Everyday commands

The shell tests run in lanes. A lane is a Docker image with pinned versions of bash, zsh and fish, so every test sees exactly the shells it was written for. These five commands cover most days:

| Command | What it is for |
| --- | --- |
| `make test` | Runs `go test ./...` on the host. Safe on any machine: the shell tests notice they are not in a lane and skip. |
| `make test-docker` | Builds each lane image (`min`, `fish31`, `latest`) and runs the shell tests in a locked-down, non-root container. Every lane runs even after one fails, and the exit status is 1 if any lane failed. |
| `make sandbox` | Opens a shell in a throwaway Linux container that holds only this repository's source, so you can build, install and try my-workspace by hand. |
| `make docker-clean` | Removes every container, image, volume, network and builder this project left in Docker, including the local Review Board and its pinned images, and nothing else. |
| `sh docs/check-docs.sh` | Checks the documentation. Run it after every docs change; it prints `docs check: OK` when all is well. |

The [testing guide](docs/dev/testing.md) explains all of this in detail. It also shows [how to try the tool in the sandbox](docs/dev/testing.md#trying-my-workspace-by-hand-in-a-sandbox) and [how to keep Docker tidy](docs/dev/testing.md#keeping-docker-tidy). Less frequent targets are listed under [Other make targets](#other-make-targets) at the end of this page.

## Ground rules

These rules protect the user's shell and keep the code consistent. Reviews check them first.

- Shell and end-to-end tests run only inside the Docker lanes. Never point a test at your real [rc files](docs/site/en/glossary.html#rc-file), kubeconfig or repositories.
- Add-ons never emit shell code. They return typed [directives](docs/site/en/glossary.html#directive), and the core renders them with one audited quoting implementation (`internal/dialect`).
- stdout is reserved for data that a caller captures or evals, such as the init script and JSON answers. Messages for people go to stderr.
- Any string from a file or a remote has its control characters stripped before it goes into a message.
- Directories come only from `internal/paths`. Do not use `os/user` or `os.UserConfigDir`: they behave differently for LDAP users and on macOS.
- YAML goes only through `internal/yamlio`. Writes to user files are atomic or locked (`internal/fsutil`).
- Makefile recipes are POSIX `sh` with portable tool flags, because the usual development host is macOS.
- Keep the shell safe: a problem at shell start must become a warning, never a broken shell.

## Developer guide

Read the architecture page first; the others make more sense after it.

- [Architecture](docs/dev/architecture.md): the parts of the program, what happens at shell start and on each command, and the [picker](docs/site/en/glossary.html#picker).
- [Package map](docs/dev/packages.md): every package and what it is for.
- [Add-on protocol and SDK](docs/dev/addon-protocol.md): the core's side of the contract with add-ons, the compatibility policy and SDK maintenance.
- [Testing](docs/dev/testing.md): the test layers, the Docker lanes and how to add a test.
- [Conventions](docs/dev/conventions.md): the stack, the output rules and the commit style.
- [Workflow](docs/dev/workflow.md): how work is planned and verified, and how the docs are refreshed.

## Documentation

Every docs change lands in both languages, and the Markdown files are the source. The static site under `docs/site/` has one folder per language, `docs/site/en/` and `docs/site/ko/`, and publishes this developer guide as its Contributing section.

Edit `CONTRIBUTING.md` or `docs/dev/NAME.md` first. Then mirror the change into `docs/site/en/contributing.html` or `docs/site/en/dev-NAME.html`, with identical headings in the same order. The Korean twins, `CONTRIBUTING.ko.md` and the files in `docs/dev/ko/`, change in the same commit. Always finish with:

```
sh docs/check-docs.sh
```

It checks links, the shared menu, heading parity between each Markdown file and its page, and `MW_` names against the code. It also checks that the site loads nothing from the network. The [workflow guide](docs/dev/workflow.md#what-the-docs-check-enforces) lists every check.

## Other make targets

You need these less often. The testing guide describes each test target in full, and the workflow guide the release targets.

| Command | What it is for |
| --- | --- |
| `make test-docker LANES=latest` | Runs a subset of lanes. An unknown lane fails before anything is built. |
| `make test-docker SHELLTEST_RUN=TestRepoPicker` | Passes a Go `-run` pattern to the shell tests in each lane. |
| `make test-docker-amd64` | Runs the `latest` lane once under `linux/amd64` emulation, because company hosts are amd64. Slower. |
| `make gen-shell-names` | Regenerates the committed lists of shell builtins and reserved words from the real shells in every lane. Commit the result. |
| `make rb-up` | Starts a local Review Board for trying the rbt wrapper by hand. See [A local Review Board server](docs/dev/testing.md#a-local-review-board-server). |
| `make rb-down` | Stops it and keeps its data. |
| `make rb-clean` | Removes it with its data and its pulled images. |
| `make rb-smoke` | An opt-in end-to-end check with the real rbt. It needs the network and is not part of `make test-docker`. |
| `make build-embedded` | Builds a Linux core with the add-ons inside it as `build/my-workspace_linux_<arch>`, on the host and without Docker. `EMBED_ARCH` picks `amd64` or `arm64`. Its `install` works like a release core's. |
| `make release-snapshot` | Builds and checks a complete release in Docker. [Releasing](docs/dev/workflow.md#releasing) in the workflow guide covers both release targets. |

`DOCKER`, `IMAGE` and `DOCKER_PLATFORM` are Makefile variables too; the testing guide lists them all.
