# Testing

Shell integration is the riskiest part of this project. So the tests that touch a shell run real bash, zsh and fish inside hermetic Docker containers, and never against a developer's machine. This page explains the test layers, how to run them and how to add one.

## Layers

| Layer | Where | Runs |
| --- | --- | --- |
| Unit tests | `*_test.go` next to the code in `internal/`, `pkg/`, `cmd/` | On the host with `make test`, and in the Docker build stage. |
| Shell tests | `test/shelltest` | Only inside a Docker lane. They skip on the host. |
| testscript CLI scripts | `test/shelltest/testdata/script/*.txtar`, run by `script_test.go` | Only inside a lane, against the shipped binaries. |
| Golden init output | `test/shelltest/testdata/golden/` | Compared in `TestRenderGolden`. |

## Host tests

`make test` runs `go test ./...`. It is safe on any machine: every shell test starts with `RequireContainer`, which skips when the container sentinel `/opt/mw/CONTAINER` is missing. Run it before every commit. The Docker build stage runs `go vet ./...` and `go test ./...` too, as root, so no test may depend on permission bits.

## Docker lanes

`make test-docker` builds one image per lane from `test/docker/Dockerfile` and runs the compiled shell tests in it. All lanes build the binaries in a `golang:1.26` stage with `CGO_ENABLED=0`, so the same static binaries run on the oldest base image.

| Lane | Base image | Shells | Purpose |
| --- | --- | --- | --- |
| `latest` | `debian:trixie` | bash 5.2, zsh 5.9, fish 4.9.3 (release tarball, checksum verified) | The current world. |
| `min` | `rockylinux:8` | bash 4.4.20, zsh 5.5.1, fish 3.3.1 (EPEL) | The oldest supported distribution: the floor for bash and zsh. |
| `fish31` | `ubuntu:20.04` | fish 3.1 (bash 5.0 and zsh 5.8 ride along) | The exact fish floor, which the `min` lane's fish does not exercise. |

`TestLaneVersions` fails a lane whose shells drift outside its pins (`min`: bash 4.4, zsh 5.5, fish 3.3; `fish31`: fish 3.1; `latest`: bash 5.2, zsh 5.9, fish 4.9), so a silently updated base image cannot pass as the floor.

Containers run with `--rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges`, tmpfs `/tmp` and `/home/tester`, user 1000 and `MW_REQUIRE_CONTAINER=1`. With that variable set, a missing sentinel is a failure instead of a skip, so a mis-launched run can never quietly pass. The image copies only `go.mod`, `go.sum`, `cmd`, `pkg`, `internal` and `test`; `docs/` and `.planning/` never enter it.

### Makefile variables

| Variable | Default | Meaning |
| --- | --- | --- |
| `LANES` | `min fish31 latest` | Which lanes to run, always in that fixed order. An unknown name or an empty selection fails before any image is built. |
| `SHELLTEST_RUN` | empty | A Go `-test.run` pattern for the shell tests in each lane. Empty runs them all. |
| `DOCKER` | `docker` | The container CLI. |
| `IMAGE` | `mw-test` | Image name prefix. Images are tagged `IMAGE-LANE`. Pass distinct values if two runs share a machine. |
| `DOCKER_PLATFORM` | empty | Passed as `--platform` to build and run, and added to the image tag so an emulated image never overwrites the native one. |

Every selected lane runs even after an earlier one fails. A summary lists `lane NAME: PASS` or `FAIL` for each, and the target exits 1 if any lane failed.

### The amd64 pass

`make test-docker-amd64` runs the `latest` lane once with `DOCKER_PLATFORM=linux/amd64`. Company hosts are amd64 and a developer engine is often arm64, so this catches architecture-specific problems. It runs under emulation and is slow, and Docker Desktop needs amd64 emulation enabled.

## The pty harness

`test/shelltest/harness.go` drives a real shell through a pseudo-terminal. A test makes an isolated home with `NewHome`, writes `config.yaml`, then `Start`s a session for a shell and a mode with an rc file containing only the documented init line.

- **Modes:** `Interactive` (a long-lived interactive shell), `Login` (`-l -i`, reading the profile files) and `NonInteractive` (a fresh `<shell> -c` per step that reads the rc through `BASH_ENV`, `.zshenv` or `config.fish`). `ForEachShellMode` runs a test as the subtest `<lane>/<shell>/<mode>` for every combination.
- **Driving it:** `Run` sends a command line and returns its status and working directory, `RunEnv` also reads named variables afterwards, and `RunKeys` is for commands that read the terminal: each `Key{WaitFor, Send}` waits for text in the transcript, then sends keys.
- **Hostile rc:** `StartOpts.RCPrelude` and `RCPostlude` wrap the init line. `TestHostileRC` uses them for same-named aliases and `errexit`, `nounset` and `ksharrays` options, to prove init still works in a hostile user setup.
- **Isolation:** `RequireContainer` refuses to run as root or with a `HOME` outside `/home/tester` or `/tmp`. `TestHarnessIsolation` proves from inside each lane that the box is hermetic: non-root, read-only root, tmpfs home, loopback only, no host mounts.
- **Argv fakes:** `test/fixtures/bin/mw-fake-argv` is symlinked as `kubectl`, `rbt` and `git` under `/opt/mw/fixtures/bin`. It appends its name and arguments, NUL separated, to `$MW_FAKE_LOG` and exits `$MW_FAKE_RC`. The fakes are not on the default `PATH`; a test opts in by putting the directory first.

## The testscript layer

`script_test.go` embeds `testdata/script/*.txtar` and runs them with `rogpeppe/go-internal/testscript`. A script `exec`s the shipped core from `/opt/mw/bin`, in a closed world: `PATH`, `HOME`, the XDG directories and `MW_ADDON_DIR` all live under the script's `$WORK`, and every inherited `MW_*` variable is dropped. Two custom commands build git fixtures: `mkremote DIR` makes the fixture bare remote and `mkclones REMOTE ROOT` lays out the scan tree. Use a txtar script for behaviour that is about commands and output rather than shell state, such as `repo clone`, `repo scan`, config handling and the no-terminal picker.

## Golden init output

`testdata/golden/{bash,zsh,fish}.golden` pin the rendered init text. `TestRenderGolden` compares a fresh render with them, and `TestRenderSyntax` runs each through the shell's syntax-only mode. When you change a template on purpose, update the files from the repository root and review the diff:

```
go test ./test/shelltest -run '^TestRenderGolden$' -update
```

## Pickers and forms

The picker model is unit-tested in `internal/picker`, and the real thing is driven through a pty with `RunKeys` in `picker_test.go` (filtering, ambiguous targets, subpaths, cancel, colour and a clean stdout). The repo forms (`repo add`, `repo edit`, the clone form, the scan multi-select and their cancellation) are covered the same way in `forms_test.go`.

## Shell-name lists and the drift gate

The builtin and reserved-word lists in `internal/dialect/shellnames` come from the real shells. `make gen-shell-names` builds every lane, runs `TestDumpShellNames` there with `MW_DUMP_NAMES=1`, and pipes the output into `tools/shellnames-gen`, which refuses to write anything unless it saw all 18 lists. It is a deliberate developer step: commit the result. `TestShellNamesDrift` is the read-only gate that fails a lane whose shells no longer match the committed lists.

## Latency

`latency_test.go` runs `init` 20 times per shell and logs the median. A median above 20 ms is flagged in the log but never fails the run, because the startup budget is a later piece of work.

## How to add a test

1. Decide the layer. Pure logic goes in a unit test next to the code. Command and output behaviour goes in a txtar script. Anything that needs a real shell, `cd` or `export` in a live session goes in `test/shelltest` using the harness.
2. For a shell test, start with `RequireContainer(t)` (or `NewHome`, which calls it) and use `ForEachShellMode` unless the behaviour is shell specific.
3. Keep tests hermetic: only paths under the test home, no network, and never your real rc files or repositories.
4. Run it where it belongs: `make test` for unit tests, `make test-docker LANES=latest SHELLTEST_RUN=TestName` for a shell test, then the full `make test-docker` before you commit.
