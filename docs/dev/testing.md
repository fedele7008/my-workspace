# Testing

> 한국어: [testing.md](ko/testing.md)

my-workspace changes the state of the shell you type in, so a bug here can break someone's terminal. This page shows how the project tests that safely: the kinds of tests, how to run each one, and how to add your own. Every test that starts a real shell runs in a throwaway Docker container, never on your machine.

## Layers

Knowing the three kinds of tests tells you where a new test belongs and which command runs it.

| Layer | What it checks | Where it lives | How to run it |
| --- | --- | --- | --- |
| Unit tests | Go logic, one package at a time | `*_test.go` next to the code in `internal/`, `pkg/` and `cmd/` | `make test` on your machine |
| Shell tests | Real bash, zsh and fish sessions, driven through a terminal | `test/shelltest` | `make test-docker` (they skip on your machine) |
| End-to-end scripts | The shipped binaries, command by command, with their output | `test/shelltest/testdata/script/*.txtar`, run by `script_test.go` | `make test-docker` |

The shipped binaries are the [core](../site/en/glossary.html#core), `my-workspace`, and the [add-ons](../site/en/glossary.html#add-on), separate programs such as `my-workspace-repo` that plug into it. The shell tests also compare the generated init script with saved copies in `test/shelltest/testdata/golden/`. [Golden init output](#golden-init-output) explains how to update them.

Shell tests and scripts run in lanes. A lane is a Docker image with pinned versions of bash, zsh and fish, so a test run always sees the same shells.

## Host tests

Run these before every commit. They are fast and safe on any machine.

`make test` runs `go test ./...`, which prints one line per package: `ok` when its tests pass and `FAIL` when one fails. Every shell test starts with `RequireContainer`, which skips the test when the container marker file `/opt/mw/CONTAINER` is missing. So on your machine only the unit tests do real work.

The Docker build stage runs `go vet ./...` and `go test ./...` as well. It runs them as root, so no test may depend on file permission bits.

## Docker lanes

Shells behave differently from version to version, so the project tests the oldest and the newest shells it supports. Run the lanes before you push:

```
make test-docker
make test-docker LANES=latest SHELLTEST_RUN=TestHostileRC
```

`make test-docker` builds one image per lane from `test/docker/Dockerfile` and runs the compiled shell tests in it. Every lane builds the binaries in a `golang:1.26` stage with `CGO_ENABLED=0`. So the same static binaries run even on the oldest base image.

| Lane | Base image | Shells | Purpose |
| --- | --- | --- | --- |
| `latest` | `debian:trixie` | bash 5.2, zsh 5.9, fish 4.9.3 (release tarball, checksum verified) | The current world. |
| `min` | `rockylinux:8` | bash 4.4.20, zsh 5.5.1, fish 3.3.1 (EPEL) | The oldest supported distribution: the floor for bash and zsh. |
| `fish31` | `ubuntu:20.04` | fish 3.1 (bash 5.0 and zsh 5.8 ride along) | The exact fish floor, which the `min` lane's fish does not exercise. |

Every selected lane runs, even after an earlier one fails. At the end the target prints a summary like the one below, and it exits 1 if any lane failed.

```
== test-docker summary ==
lane min: PASS
lane fish31: PASS
lane latest: PASS
```

`TestLaneVersions` fails a lane whose shells drift outside its pins. The pins are bash 4.4, zsh 5.5 and fish 3.3 for `min`, fish 3.1 for `fish31`, and bash 5.2, zsh 5.9 and fish 4.9 for `latest`. A silently updated base image therefore cannot pass as the floor.

How the containers are locked down is described in Details below.

### Makefile variables

| Variable | Default | Meaning |
| --- | --- | --- |
| `LANES` | `min fish31 latest` | Which lanes to run, always in that fixed order. An unknown name or an empty selection fails before any image is built. |
| `SHELLTEST_RUN` | empty | A Go `-test.run` pattern for the shell tests in each lane. Empty runs them all. |
| `DOCKER` | `docker` | The container CLI. |
| `IMAGE` | `mw-test` | Image name prefix. Images are tagged `IMAGE-LANE`. Pass distinct values if two runs share a machine. |
| `DOCKER_PLATFORM` | empty | Passed as `--platform` to build and run, and added to the image tag so an emulated image never overwrites the native one. |
| `KEEP_IMAGES` | empty | Set to `1` to keep the lane images that `make test-docker`, `make test-docker-amd64` and `make gen-shell-names` build. By default each image is removed right after its run. See [Keeping Docker tidy](#keeping-docker-tidy). |
| `MW_BUILDER` | `mw-builder` | The buildx builder that builds every project image. Set it empty to use a plain `docker build`. See [Keeping Docker tidy](#keeping-docker-tidy). |

### The amd64 pass

Company hosts are amd64, while a developer's Docker engine is often arm64. `make test-docker-amd64` runs the `latest` lane once with `DOCKER_PLATFORM=linux/amd64` to catch problems that only show up on amd64. It runs under emulation, so it is slow, and Docker Desktop needs amd64 emulation turned on.

## Keeping Docker tidy

Docker keeps every image and every bit of build cache until someone removes it. This project cleans up after itself by default, and one command removes the rest.

- **Lane images go away by themselves.** Each lane image is removed right after its run, whether the run passed or failed. Repeated runs never pile up gigabytes of `mw-test-*` images. Set `KEEP_IMAGES=1` when you want to keep them, for example to look inside a failed lane.
- **A builder of its own.** `MW_BUILDER` names the buildx builder that builds every project image. The default is `mw-builder`, a dedicated `docker-container` builder that is created when missing and never made your current builder. Docker cannot tell one project's cache from another's on the shared default builder. A separate builder is the only way to remove exactly this project's cache. Set `MW_BUILDER=` (empty) to fall back to a plain `docker build`.
- **One cleanup command.** `make docker-clean` removes everything this project left in Docker.

```
make test-docker LANES=latest KEEP_IMAGES=1
make docker-clean
```

`make docker-clean` prints one line for each container and image it removes, and ends with a count such as `docker-clean: removed 0 containers, 3 images`. It removes:

- Containers named `mw-sandbox-*`, containers labelled `dev.my-workspace.project=my-workspace` and containers started from a project image.
- Images named `mw-test*`, `mw-uat*`, `mw-sandbox*` or `mwres-*`, images with that label, and dangling images with that label.
- The `mw-builder` builder together with its build cache.

It never touches other projects' images, containers and volumes, base images such as `debian` or `golang`, or your current builder. That includes the shared `moby/buildkit` image that buildx pulled. It never runs an unfiltered prune.

Old build cache that earlier runs left in Docker's default builder cannot be separated per project. Pruning it with `docker buildx prune` is your call, because it also removes cache that other projects use.

## Trying my-workspace by hand in a sandbox

The lanes run tests for you. To use the tool the way a newcomer does, start the manual sandbox instead. There you build, install and configure it, then jump around in bash, zsh or fish.

### What the sandbox is

The sandbox is a long-lived Linux container that holds only this repository's source. Your home directory, [rc files](../site/en/glossary.html#rc-file), kubeconfig and repositories are not in it.

- A persistent container named `mw-sandbox-LANE`. Its home and files survive between sessions.
- Built from your working tree, uncommitted changes included. It holds the source only: no `.git`, no `.planning`, no `.claude` and no top-level dotfiles.
- Locked down: no network by default, no host mounts, all capabilities dropped, `no-new-privileges`, and a non-root user `dev` without sudo.
- Ready to build: the source is in `/home/dev/my-workspace`, Go modules are downloaded ahead so builds work offline, and tmux and vim are installed.

### Starting the sandbox

Run one of these from the repository root on your machine:

```
make sandbox
make sandbox SANDBOX_SHELL=zsh
make sandbox SANDBOX_LANE=min
make sandbox SANDBOX_NET=1
```

The first command builds the image, starts the container and opens a bash shell in it. The other three open zsh, use the oldest supported distribution, or switch the network on.

| Variable | Values | Meaning |
| --- | --- | --- |
| `SANDBOX_SHELL` | `bash` (default), `zsh`, `fish` | Which shell `make sandbox` opens. |
| `SANDBOX_LANE` | `latest` (default), `min` | Which distribution to use, with the same base image and shells as the lane of that name. |
| `SANDBOX_NET` | `1` | Turns the network on. It applies when the container is created, so switch it later with `make sandbox-reset SANDBOX_NET=1`. |

### Using it like a newcomer

Inside the sandbox, follow the same steps a new user follows:

1. Build and install: run `CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...` in `~/my-workspace`. Copy `my-workspace` to `~/.local/bin` and `my-workspace-repo` to `~/.local/lib/my-workspace/addons`.
2. Run `my-workspace config init`, then enable the repo add-on in the config file it names.
3. Add the init line for your shell to its rc file, then start a fresh shell with `exec bash`, `exec zsh` or `exec fish`.
4. Check with `mw version` and `mw addons`, then try the offline demo: `repo clone` a local repository and jump to it with `rj`.

[The sandbox README](../../test/sandbox/README.md) lists every command, including the local demo repository.

### Sandbox commands

| Target | What it does |
| --- | --- |
| `make sandbox` | Builds the image, starts or reuses the container and opens a shell. It warns when the container was created from older source. |
| `make sandbox-up` | The same, without opening a shell. |
| `make sandbox-shell` | Opens another shell in the running sandbox, for example from a second terminal. |
| `make sandbox-reset` | Discards the container and its home, then starts a fresh one from the current source. Use it after you change the source. |
| `make sandbox-clean` | Removes the container and the image of `SANDBOX_LANE`. |

`make docker-clean` removes the sandbox images and containers too.

## How to add a test

Pick the layer first, because it decides both where the file goes and which command runs it.

1. Decide the layer. Pure logic goes in a unit test next to the code. Command and output behavior goes in a txtar script. Anything that needs a real shell, `cd` or `export` in a live session goes in `test/shelltest`.
2. For a shell test, start with `RequireContainer(t)` (or `NewHome`, which calls it). Use `ForEachShellMode` unless the behavior is shell specific.
3. Keep tests hermetic: only paths under the test home, no network, and never your real rc files or repositories.
4. Run it where it belongs: `make test` for unit tests, and `make test-docker LANES=latest SHELLTEST_RUN=TestName` for a shell test. Run the full `make test-docker` before you commit.

The helpers these steps use are described in the Details sections below.

## Details: test helpers

This section describes how the lane containers are sealed and the helpers in `test/shelltest`. Read it when you write or debug a shell test.

### How the containers are locked down

Containers are locked down: `--rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges`, tmpfs `/tmp` and `/home/tester`, and user 1000. They also set `MW_REQUIRE_CONTAINER=1`, which turns a missing marker file into a failure instead of a skip. So a mis-launched run can never quietly pass. The image copies only `go.mod`, `go.sum`, `cmd`, `pkg`, `internal` and `test`; `docs/` and `.planning/` never enter it.

### The pty harness

`test/shelltest/harness.go` drives a real shell through a pseudo-terminal (pty). A test makes an isolated home with `NewHome` and writes `config.yaml`. Then it `Start`s a session for one shell and one mode, with an rc file that holds only the documented init line.

- **Modes:** `Interactive` is a long-lived interactive shell, and `Login` (`-l -i`) also reads the login startup files. `NonInteractive` runs a fresh `<shell> -c` per step that reads the rc through `BASH_ENV`, `.zshenv` or `config.fish`. `ForEachShellMode` runs a test as the subtest `<lane>/<shell>/<mode>` for every combination.
- **Driving it:** `Run` sends a command line and returns its status and working directory. `RunEnv` also reads named variables afterwards. `RunKeys` is for commands that read the terminal: each `Key{WaitFor, Send}` waits for text in the transcript, then sends keys.
- **Hostile rc:** `StartOpts.RCPrelude` and `RCPostlude` wrap the init line. `TestHostileRC` uses them to add same-named user commands and the `errexit`, `nounset` and `ksharrays` options, proving init still works in an unfriendly setup.
- **Isolation:** `RequireContainer` refuses to run as root or with a `HOME` outside `/home/tester` or `/tmp`. `TestHarnessIsolation` proves from inside each lane that the box is sealed: non-root, read-only root, tmpfs home, loopback only, no host mounts.
- **Argv fakes:** `test/fixtures/bin/mw-fake-argv` is symlinked as `kubectl`, `rbt` and `git` under `/opt/mw/fixtures/bin`. It appends its name and arguments, NUL separated, to `$MW_FAKE_LOG` and exits `$MW_FAKE_RC`. The fakes are not on the default `PATH`; a test opts in by putting the directory first.

### The testscript layer

`script_test.go` embeds `testdata/script/*.txtar` and runs them with `rogpeppe/go-internal/testscript`. A script `exec`s the shipped core from `/opt/mw/bin` in a closed world. `PATH`, `HOME`, the XDG directories and `MW_ADDON_DIR` all live under the script's `$WORK`, and every inherited `MW_*` variable is dropped.

Two custom commands build git test repositories: `mkremote DIR` makes the bare remote and `mkclones REMOTE ROOT` lays out a tree of clones to scan. Use a txtar script for behavior about commands and output rather than shell state. Examples are `repo clone`, `repo scan`, config handling and the no-terminal fallback of the [picker](../site/en/glossary.html#picker). The picker is the list you choose from when a jump matches more than one repository.

## Details: special tests

A few tests guard one specific output or measurement. Each one needs a deliberate step from you when it changes.

### Golden init output

`testdata/golden/{bash,zsh,fish}.golden` pin the generated init text. `TestRenderGolden` compares a fresh render with them, and `TestRenderSyntax` runs each through the shell's syntax-only mode. When you change a template on purpose, update the files from the repository root and review the diff:

```
go test ./test/shelltest -run '^TestRenderGolden$' -update
```

### Pickers and forms

The picker model is unit-tested in `internal/picker`. The real thing is driven through a pty with `RunKeys` in `picker_test.go`: filtering, ambiguous targets, subpaths, cancel, color and a clean stdout. The repo forms (`repo add`, `repo edit`, the clone form, the scan multi-select and their cancellation) are covered the same way in `forms_test.go`.

### Shell-name lists and the drift gate

The builtin and reserved-word lists in `internal/dialect/shellnames` come from the real shells. `make gen-shell-names` builds every lane and runs `TestDumpShellNames` there with `MW_DUMP_NAMES=1`. It pipes the output into `tools/shellnames-gen`, which refuses to write anything unless it saw all 18 lists. Run it on purpose and commit the result. `TestShellNamesDrift` is the read-only check that fails a lane whose shells no longer match the committed lists.

### Latency

`latency_test.go` runs `init` 20 times per shell and logs the median. A median above 20 ms is flagged in the log but never fails the run, because the startup time budget is planned for later.
