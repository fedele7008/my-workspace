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

The repo add-on's host tests never run git and never open `/dev/tty`. The doctor tests replace `factsFn` and `onlineFn`, so the drift decision is tested over made-up facts and no `git ls-remote` is ever started. `pendingReader` of the picker is tested over a pipe. Two form tests, `TestFormFullScreen` and `TestProfileFormKeys`, run on the host as well: they drive the form on a pty pair that the test opens itself, with no shell and nothing written to disk.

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
| `KEEP_IMAGES` | empty | Set to `1` to keep the images that `make test-docker`, `make test-docker-amd64`, `make test-install-oneshots` and `make gen-shell-names` build, and the GoReleaser image that `make release-snapshot` pulled with `MW_BUILDER=`. By default each image is removed right after its run. See [Keeping Docker tidy](#keeping-docker-tidy). |
| `MW_BUILDER` | `mw-builder` | The buildx builder that builds every project image. Set it empty to use a plain `docker build`. See [Keeping Docker tidy](#keeping-docker-tidy). |

A `$` in `SHELLTEST_RUN` needs care. `make` reads `$` as the start of its own variable, so the dollar sign vanishes or swallows the next character. The pattern then matches more tests than you meant, or none. A lane that runs no test still prints `PASS`, so you would not notice. Write `$$` instead:

```
make test-docker LANES=latest SHELLTEST_RUN='^TestHookTracer$$'
make test-docker LANES=latest SHELLTEST_RUN='^TestScript$$/^portable_export$$'
```

When a run finishes suspiciously fast, look for the `=== RUN` lines of the tests you expected in the lane's output.

### The amd64 pass

Company hosts are amd64, while a developer's Docker engine is often arm64. `make test-docker-amd64` runs the `latest` lane once with `DOCKER_PLATFORM=linux/amd64` to catch problems that only show up on amd64. It runs under emulation, so it is slow, and Docker Desktop needs amd64 emulation turned on.

### Install one-shots

Two installer cases cannot run in a lane, so `make test-install-oneshots` runs each one in its own one-shot container, locked down like the lanes:

- `TestInstallShBusybox` runs in the `busybox` image (`alpine:3`, user 1000). That image has no curl and no bash, so `install.sh` must get by with busybox `wget`, `sha256sum` and `sh`.
- `TestInstallAsRoot` runs as root in the `latest` and the `min` image, like a `sudo` install with `--prefix`. Root's home `/root` and the prefix `/srv` are tmpfs folders. `MW_ROOT_ONESHOT=1` is the only switch that lets this test run, so it never runs as root anywhere else.

Every run happens even after an earlier one failed. The target prints a summary like the one below and exits 1 if any run failed:

```
== test-install-oneshots summary ==
busybox (wget, ash): PASS
root install (latest): PASS
root install (min): PASS
```

`DOCKER_PLATFORM`, `IMAGE` and `KEEP_IMAGES` work as they do for `make test-docker`, and each image is removed right after its run.

### Release builds

`make release-snapshot` builds a whole release in Docker with GoReleaser, whose image is pinned by digest in `test/release/images.env`. Then it runs `test/release/check-dist.sh` on the result. It never pushes or publishes anything. [Workflow](workflow.md#releasing) explains the release itself. For testing, three variables matter:

| Variable | Default | Meaning |
| --- | --- | --- |
| `RELEASE_DIST` | `dist` | The output folder. It is deleted before every run, so `release-dist-check` accepts only a relative path inside the checkout, of letters, digits and `. _ - /`, that is missing, empty or ignored by git (like `dist` and `build`) and holds no tracked file. |
| `MW_VERSION` | `0.0.0-SNAPSHOT` | The version stamped into the release: letters, digits, `.`, `+` and `-` only. |
| `RELEASE_NO_CACHE` | empty | Set to `1` to rebuild every step instead of reusing the build cache. |

The same commit with the same `MW_VERSION` gives byte-identical files. To check that, build twice into two folders, the second time without the cache, and compare the checksums. A fully cached second run would prove nothing.

```
make release-snapshot RELEASE_DIST=build/dist-a MW_VERSION=0.0.0-check
make release-snapshot RELEASE_DIST=build/dist-b MW_VERSION=0.0.0-check RELEASE_NO_CACHE=1
cmp build/dist-a/checksums.txt build/dist-b/checksums.txt
```

Afterwards, `make release-clean` deletes `dist`, `build` and the staged add-ons in `internal/embedded/assets`.

## Keeping Docker tidy

Docker keeps every image and every bit of build cache until someone removes it. This project cleans up after itself by default, and one command removes the rest.

- **Lane images go away by themselves.** Each lane image is removed right after its run, whether the run passed or failed. Repeated runs never pile up gigabytes of `mw-test-*` images. Set `KEEP_IMAGES=1` when you want to keep them, for example to look inside a failed lane.
- **A builder of its own.** `MW_BUILDER` names the buildx builder that builds every project image. The default is `mw-builder`, a dedicated `docker-container` builder that is created when missing and never made your current builder. Docker cannot tell one project's cache from another's on the shared default builder. A separate builder is the only way to remove exactly this project's cache. Set `MW_BUILDER=` (empty) to fall back to a plain `docker build`. `make release-snapshot` builds on it too, so the GoReleaser image lives only in its cache. With `MW_BUILDER=` a plain `docker build` pulls that image into your image list, and the run removes it again unless it was already there or `KEEP_IMAGES=1` is set.
- **One cleanup command.** `make docker-clean` removes everything this project left in Docker.

```
make test-docker LANES=latest KEEP_IMAGES=1
make docker-clean
```

`make docker-clean` prints one line for each container, image, volume and network it removes. The last line is a count, such as `docker-clean: removed 8 containers, 5 images, 4 volumes, 3 networks`. It removes:

- Containers named `mw-sandbox-*` or `mw-rb-*` (the local Review Board), containers labelled `dev.my-workspace.project=my-workspace` and containers started from a project image.
- Images named `mw-test*`, `mw-uat*`, `mw-sandbox*` or `mwres-*`, images with that label, and dangling images with that label.
- Volumes and networks with that label. They hold the [local Review Board](#a-local-review-board-server)'s data (its database, its repositories and its site files) and its private network `mw-rb-net`.
- The four Review Board images pinned in `test/rb/images.env`. Each one goes by its digest and never by force, so an image that a container still uses stays, and the line says `docker-clean: image memcached@sha256:... kept (in use)`. A tag that you pulled yourself, such as `postgres:17-alpine`, stays even when it points at the same image.
- The GoReleaser image pinned in `test/release/images.env`, also by its digest and never by force.
- The `mw-builder` builder together with its build cache.

It never touches other projects' images, containers, volumes and networks, base images such as `debian` or `golang`, or your current builder. That includes the shared `moby/buildkit` image that buildx pulled. It never runs an unfiltered prune.

Old build cache that earlier runs left in Docker's default builder cannot be separated per project. Pruning it with `docker buildx prune` is your call, because it also removes cache that other projects use.

## Trying my-workspace by hand in a sandbox

The lanes run tests for you. To use the tool the way a newcomer does, start the manual sandbox instead. There you build, install and configure it, then jump around in bash, zsh or fish.

### What the sandbox is

The sandbox is a long-lived Linux container that holds only this repository's source. Your home directory, [rc files](../site/en/glossary.html#rc-file), kubeconfig and repositories are not in it.

- A persistent container named `mw-sandbox-LANE`. Its home and files survive between sessions.
- Built from your working tree, uncommitted changes included. It holds the source only: no `.git`, no `.planning`, no `.claude` and no top-level dotfiles.
- Locked down: no host mounts, all capabilities dropped, `no-new-privileges`, and a non-root user `dev` without sudo. The network is on, and `SANDBOX_NET=0` leaves only the private network of the local Review Board, so there is no internet. Your SSH agent is shared only with `SANDBOX_SSH=1`.
- The real rbt: RBTools 0.6.3 (Python 2.7) is installed for every user at `/usr/local/bin/rbt`, owned by root. It works offline and it is the only `rbt` on `PATH`. my-workspace itself is still built and installed by hand.
- The real kubectl and three local clusters: kubectl v1.37.3 is at `/usr/local/bin/kubectl`, and `mw-sandbox-kube` starts three throwaway clusters (`dev`, `staging`, `prod`) on 127.0.0.1 with fake kwok nodes, without root or internet. The sandbox README walks the kube add-on through them, and `test/sandbox/kube-check.sh` checks it all end to end in a fresh sandbox.
- Ready to build: the source is in `/home/dev/my-workspace`, Go modules are downloaded ahead so builds work offline, and tmux and vim are installed. Everyday tools such as `ssh`, `rg`, `jq` and `locate` are there too.

### Starting the sandbox

Run one of these from the repository root on your machine:

```
make sandbox
make sandbox SANDBOX_SHELL=zsh
make sandbox SANDBOX_LANE=min
make sandbox SANDBOX_NET=0
make sandbox SANDBOX_SSH=1
```

The first command builds the image, starts the container and opens a bash shell in it. The other four open zsh, use the oldest supported distribution, run without internet, or share your SSH agent.

| Variable | Values | Meaning |
| --- | --- | --- |
| `SANDBOX_SHELL` | `bash` (default), `zsh`, `fish` | Which shell `make sandbox` opens. |
| `SANDBOX_LANE` | `latest` (default), `min` | Which distribution to use, with the same base image and shells as the lane of that name. |
| `SANDBOX_NET` | `1` (default), `0` | `1` gives the container the internet, and the private Review Board network too once that exists. `0` leaves only the private network `mw-rb-net`, so there is no internet. It applies when the container is created, so switch it later with `make sandbox-reset SANDBOX_NET=0`. |
| `SANDBOX_SSH` | `0` (default), `1` | `1` shares the SSH agent of Docker Desktop, so SSH clones work. It applies when the container is created. |
| `SANDBOX_RBTOOLS` | `0.6`, `0.6.0`, `0.6.1`, `0.6.2`, `0.6.3` (default) | Which release of the real RBTools the image carries. `0.6.0` is the same release as `0.6`. It applies when the image is built, so switch it later with `make sandbox-reset SANDBOX_RBTOOLS=0.6`. |

### Using it like a newcomer

Inside the sandbox, follow the same steps a new user follows:

1. Build and install: run `CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...` in `~/my-workspace`. Copy `my-workspace` to `~/.local/bin` and `my-workspace-repo` to `~/.local/lib/my-workspace/addons`. To try the installer instead, as a new user would, run `make build-embedded EMBED_ARCH=$(go env GOARCH)`. It builds a core with the add-ons inside. Then run `build/my-workspace_linux_$(go env GOARCH) install --addons repo`, whose questions cover steps 2 and 3.
2. Run `my-workspace config init`, then enable the repo add-on in the config file it names.
3. Add the init line for your shell to its rc file, then start a fresh shell with `exec bash`, `exec zsh` or `exec fish`.
4. Check with `mw version` and `mw addons`, then try the offline demo: `repo clone` a local repository and jump to it with `rj`.

[The sandbox README](../../test/sandbox/README.md) lists every command, including the local demo repository.

### Cloning from GitHub

HTTPS clones work as they are. For `git@github.com:` URLs, first load a key into your agent on the Mac. Then run `make sandbox-reset SANDBOX_SSH=1`. GitHub's host keys are already trusted, so the first clone asks nothing. Programs in the sandbox can use your keys but not copy them, and the sandbox joins the root group to open the agent socket. The sandbox README has the details.

### Sandbox commands

| Target | What it does |
| --- | --- |
| `make sandbox` | Builds the image, starts or reuses the container and opens a shell. It warns when the container was created from older source or with other `SANDBOX_NET` or `SANDBOX_SSH` values. |
| `make sandbox-up` | The same, without opening a shell. |
| `make sandbox-shell` | Opens another shell in the running sandbox, for example from a second terminal. |
| `make sandbox-reset` | Discards the container and its home, then starts a fresh one from the current source. Use it after you change the source. |
| `make sandbox-clean` | Removes the container and the image of `SANDBOX_LANE`. |

`make docker-clean` removes the sandbox images and containers too.

### A local Review Board server

The real rbt needs a real Review Board to talk to. `make rb-up` starts one on your machine, so you can try the rbt wrapper without the work server. It is Review Board 8.1 with its database, cache and web server in separate containers, filled with demo data. None of it is part of `make test-docker`.

| Target | What it does |
| --- | --- |
| `make rb-up` | Starts the local Review Board and seeds it. Running it again adds nothing that is already there. |
| `make rb-down` | Stops it. The data and the private network stay, so `make rb-up` brings the same review requests back. |
| `make rb-clean` | Removes the containers, the data, the private network and the four pulled images. An image that a container uses stays, and so does the network while an offline sandbox uses it. Both are reported. |
| `make rb-smoke` | An opt-in end-to-end check. It builds the sandbox image and starts a separate throwaway Review Board with its own network and port (`RB_SMOKE_PORT`, 18089). One real rbt post runs from a one-shot container. Then it removes the Review Board images it pulled itself, and the sandbox image it built stays. It needs the network and is never part of `make test-docker`. |

`make rb-up` ends with a summary. This one is real:

```
rb-up: seed verified
  web UI on this Mac:   http://127.0.0.1:18088/
  inside the sandbox:   http://reviewboard.test/   (second name: http://rb2.test/)
  demo repositories:    git://git.test/demo-core.git   git://git.test/demo-tools.git
  throwaway logins:     admin/admin (site admin)   dev/dev   alice/alice
  review group:         core
  seeded requests:      #1 by dev, #2 by alice (not saved under any alias)
  The logins are throwaway and reachable only on 127.0.0.1 and the private network mw-rb-net.
rb-up: mw-sandbox-latest joined mw-rb-net; Review Board answers there at http://reviewboard.test/
```

The first line means the seed was checked through Review Board's own API. Both demo repositories have the branches `master` and `with-rc`, and `with-rc` carries a `.reviewboardrc` file. From your machine, open `http://127.0.0.1:18088/` in a browser and log in as `admin` to see what rbt posts. That port is open on `127.0.0.1` only. The logins are throwaway, so never reuse a real password for them.

How the sandbox reaches the Review Board depends on `SANDBOX_NET`:

- `1` (default): the sandbox has the internet and also joins the private network `mw-rb-net`. It joins when it is created, at every `make sandbox-up`, and when `make rb-up` runs after the sandbox started.
- `0`: the sandbox has `mw-rb-net` and nothing else. It reaches the Review Board and the demo repositories, and `go build` still works from the modules that are already in the image.

These variables steer the stack:

| Variable | Default | Meaning |
| --- | --- | --- |
| `RB_PORT` | `18088` | The port of the web page on `127.0.0.1`. |
| `RB_WAIT` | `240` | How many seconds `make rb-up` waits for Review Board to answer. |
| `RB_IMAGE`, `RB_DB_IMAGE`, `RB_MEMCACHED_IMAGE`, `RB_NGINX_IMAGE` | pinned in `test/rb/images.env` | The four images. A value must end in `@sha256:` and a digest, or it is refused. Give an override on the make command line, because the Makefile reads `test/rb/images.env` and ignores an environment variable of the same name. |

The first start is slow, because Docker pulls the four images (Docker Hub must be reachable once) and Review Board sets itself up. When the port is taken or Review Board is not ready after `RB_WAIT` seconds, `make rb-up` names the variable to change, takes the containers down and keeps the data.

`make rb-smoke` builds the sandbox image again under the same tag. A sandbox container that already exists keeps its old image until you recreate it with `make sandbox-reset`.

### Trying the rbt wrapper by hand

With the Review Board running, you can walk the rbt wrapper through a real post, the offer to save it, an update and Ctrl-C at the login prompt. The short path is below. Run `make rb-up` and `make sandbox` on your machine first. The order does not matter. Then, inside the sandbox:

1. Build and install, this time with the rbt add-on as well:

```
cd ~/my-workspace
CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...
mkdir -p ~/.local/bin ~/.local/lib/my-workspace/addons
install -m 0755 bin/my-workspace ~/.local/bin/
install -m 0755 bin/my-workspace-repo bin/my-workspace-rbt ~/.local/lib/my-workspace/addons/
```

2. Configure, hook into bash and enable rbt. The enable command asks whether to turn the add-on on, which function names to use (Enter keeps them) and, once more, whether `rbt` may wrap the real rbt. The original stays reachable as `rbt-ordinary`.

```
my-workspace config init
my-workspace addons enable repo --yes
echo 'eval "$(my-workspace init bash)"' >> ~/.bashrc
exec bash -i
my-workspace addons enable rbt
exec bash -i
```

3. Clone a demo repository, add a profile for the local server and link the clone to it:

```
git config --global user.name dev
git config --global user.email dev@example.invalid
repo clone git://git.test/demo-core.git master
review profile add local --server http://reviewboard.test --target-groups core --publish
cd ~/work/demo-core-master
review link local
```

4. Commit a change and post it. Log in at rbt's own prompts with `dev` and `dev`. rbt prints its output, then a small form offers to save the review request under an alias. Enter saves it and Esc saves nothing.

```
echo '# change 1' >> hello.py
git commit -qam 'change 1'
rbt post
```

5. Commit another change and update the same review request. `review alias ls` shows the alias.

```
echo '# change 2' >> hello.py
git commit -qam 'change 2'
review update demo-core-master-master
```

6. Press Ctrl-C at a login prompt. rbt keeps its login in `~/.rbtools-cookies`, so move that file aside to see the prompt again. Press Ctrl-C at `Username:`. Then `echo $?` prints `130`, the terminal settings are as before and the review records are unchanged. Put the file back afterwards.

```
mv ~/.rbtools-cookies ~/.rbtools-cookies.aside
echo '# change 3' >> hello.py
git commit -qam 'change 3'
review update demo-core-master-master
mv ~/.rbtools-cookies.aside ~/.rbtools-cookies
```

[The sandbox README](../../test/sandbox/README.md) lists these commands too. Doing this by hand showed three things worth knowing:

- Clone exactly `git://git.test/demo-core.git` or `git://git.test/demo-tools.git`. Review Board finds the repository by the address of the clone's origin, so a clone from another address is not recognised.
- Commit something new before each post. Posting the same commit again fails with `HTTP 409`, and the wrapper offers nothing.
- "No terminal" means there is no `/dev/tty`. Redirecting stdin, stdout and stderr is not enough, because tmux or a terminal window still gives the shell a terminal. To see what the wrapper does with none (a hint instead of the form), start the command in a new session. For example: `setsid -w bash -c 'eval "$(my-workspace init bash)"; rbt post </dev/null 2>&1 | cat'`. A script, cron or CI has no terminal either.

Three scripts drive the real thing, for contributors who change `test/rb` or the sandbox networking. All three are slow, and each refuses to start without `--destructive`.

| Command | What it checks | What it removes |
| --- | --- | --- |
| `sh test/rb/check-stack.sh --destructive` | The whole life of the stack: starting twice, stopping, starting again, a browser login, refused overrides, a taken port, a readiness timeout and `make rb-smoke`. | It ends with `make rb-clean`: the stack's data (every review request in it) and the four pulled images. |
| `sh test/rb/check-net.sh --destructive` | The network rules of both `SANDBOX_NET` modes, with `rb-down`, a late `rb-up` and `rb-clean`. It takes the lane `latest` (default) or `min` as a second argument and needs the internet. | It recreates the container `mw-sandbox-LANE`, so everything in its home is lost, and it ends with `make rb-clean`. |
| `sh test/rb/check-clean.sh --destructive` | That `make docker-clean` removes the whole stack and keeps lookalike containers, volumes and networks that carry another project's label. | Everything `make docker-clean` removes. The lookalikes, named `mwx-cleancheck-*`, are removed by the script itself. |

`sh test/rb/check-login.sh` runs that browser login on its own, against the stack that is already up, and removes nothing. It logs in as `dev` the way a browser does, `Origin` header included, and ends with `check-login: OK`. nginx reads `test/rb/nginx_templates/default.conf.template` only when its container is created, so after changing that file run `make rb-down` and `make rb-up` (the data stays) before the check.

The name of the private network, `RB_NET`, is fixed inside the Makefile, so `RB_NET=... make rb-up` does nothing. To try another name, run `sh test/rb/stack.sh up` with `RB_NET` set, as the checks do.

### Trying a move by hand

The lanes prove a move with scripts and a pty. A person should still do it once with a real terminal, because typing a password and answering a checklist feel different from a test. Use the oldest lane, and a second home folder as the new machine, because the sandbox user has no sudo and cannot add a user.

1. Start the sandbox with `make sandbox SANDBOX_LANE=min`, then build and install as in the steps above. Enable the repo add-on and register the local demo repository from the sandbox README.
2. Run `my-workspace export ~/old.mwbundle`. Type the password twice and read the secrets line.
3. Make a new home and run the import against it:

```
OLD=$HOME
mkdir -p $OLD/newhome
HOME=$OLD/newhome MW_ADDON_DIR=$OLD/.local/lib/my-workspace/addons my-workspace import --dry-run $OLD/old.mwbundle
HOME=$OLD/newhome MW_ADDON_DIR=$OLD/.local/lib/my-workspace/addons my-workspace import $OLD/old.mwbundle
```

4. Answer the checklist and the hook question, then start `HOME=$OLD/newhome bash` and run `rj` with your [alias](../site/en/glossary.html#alias).
5. Leave the sandbox and run `make docker-clean` to remove what the check left in Docker.

Four things catch people out here:

- Set `OLD=$HOME` first, as above. In `HOME=$HOME/newhome X=$HOME/...` bash expands the second `$HOME` to the new home too, so the add-ons are not found.
- The bundle password needs at least 12 characters. Use a made-up one.
- `import --dry-run` prints one line that the real import does not, `add-on repo is not enabled in config.yaml`. Ignore it.
- With the [local Review Board](#a-local-review-board-server) running, you can carry a real rbt login across as well. Export with `--with-rbt-cookies`, then run `HOME=$OLD/newhome rbt-ordinary api-get --server http://reviewboard.test /session/` from inside a clone such as `~/work/demo-core-master`, because `rbt api-get` needs a checkout as the current folder. It prints `"authenticated": true` when the login arrived.

## How to add a test

Pick the layer first, because it decides both where the file goes and which command runs it.

1. Decide the layer. Pure logic goes in a unit test next to the code. Command and output behavior goes in a txtar script. Anything that needs a real shell, `cd` or `export` in a live session goes in `test/shelltest`. The scripts of Phase 03.2 (`help_core`, `help_repo`, `names_run`, `addons_enable`, `config_edit`, `export_trees` and `import_trees`) are good models, and scripts run with `LANG=C.UTF-8` unless they set a locale.
2. For a shell test, start with `RequireContainer(t)` (or `NewHome`, which calls it). Use `ForEachShellMode` unless the behavior is shell specific. A test that needs the Tab key uses `RunTab` or `TabList` ([Tab completion](#tab-completion)). Files that use Linux-only terminal calls end in `_linux_test.go`, which Go builds only on Linux, so a macOS host does not compile them.
3. Keep tests hermetic: only paths under the test home, no network, and never your real rc files or repositories.
4. Run it where it belongs: `make test` for unit tests, and `make test-docker LANES=latest SHELLTEST_RUN=TestName` for a shell test. Run the full `make test-docker` before you commit.
5. A new add-on joins the shared help and completion checks by adding one row to `confAddons` ([Add-on conformance](#add-on-conformance)).
6. A script that must see the words a wrapped command received uses the argv-logging fakes: set `MW_FAKE_LOG`, run the command and assert with `argvlog` ([The fake rbt and the RBTools oracle](#the-fake-rbt-and-the-rbtools-oracle)).
7. A new add-on that ships in the release also needs, in the same change: its name in the defaults of `tools/release/stage.go` and `tools/release/assemble.go` (with `TestStageDefaultAddons` and the layout and count in `assemble_test.go`), the loop of `test/release/check-dist.sh`, `internal/embedded/embedded_on_test.go`, the manifest and collect fixtures of `tools/release`, the scripts `release_fixture`, `install_basic` and `addons_list`, the counts in `TestAddonsInstallPickTTY`, `TestInstallAddonChoice` and, for a wrap, `TestInstallShadowFlagRouted`, and `TestInstallArch`. Search the tree for an existing add-on's name to find each place.

The helpers these steps use are described in the Details sections below.

## Details: test helpers

This section describes how the lane containers are sealed and the helpers in `test/shelltest`. Read it when you write or debug a shell test.

A few unit-test helpers are shared too. They run on your machine with `make test`:

- `newGitRepo` in `internal/rbtaddon/gitrepo_test.go` makes a throwaway git repository in `t.TempDir` with one commit on `main`, for the bug detection tests. It calls `isolateGit` first, which points `HOME`, `XDG_CONFIG_HOME` and the system config away from your machine and clears `GIT_DIR` and its friends, so your own git settings never leak in. It uses only what git 2.25 has, the oldest lane's git, and skips the test when git is not installed.
- `knownTail` in `internal/cli/addons_enable_test.go` builds the block of blank known keys, each with its comment, that every core write appends to a `config.yaml` that lacks them. Tests that compare a written file byte for byte add it to their expectation instead of copying the keys by hand.
- `filledBody` in `internal/rbtaddon/profile_test.go` is every key of an rbt profile entry, blank and with its comment, in the order the add-on writes them. The fill and save tests compare with it.

### How the containers are locked down

Containers are locked down: `--rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges`, tmpfs `/tmp` and `/home/tester`, and user 1000. They also set `MW_REQUIRE_CONTAINER=1`, which turns a missing marker file into a failure instead of a skip. So a mis-launched run can never quietly pass. The image copies only `go.mod`, `go.sum`, `cmd`, `pkg`, `internal`, `test` and `tools`; `docs/` and `.planning/` never enter it.

### The pty harness

`test/shelltest/harness.go` drives a real shell through a pseudo-terminal (pty). A test makes an isolated home with `NewHome` and writes `config.yaml`. Then it `Start`s a session for one shell and one mode, with an rc file that holds only the documented init line.

- **Modes:** `Interactive` is a long-lived interactive shell, and `Login` (`-l -i`) also reads the login startup files. `NonInteractive` runs a fresh `<shell> -c` per step that reads the rc through `BASH_ENV`, `.zshenv` or `config.fish`. `ForEachShellMode` runs a test as the subtest `<lane>/<shell>/<mode>` for every combination.
- **Driving it:** `Run` sends a command line and returns its status and working directory. `RunEnv` also reads named variables afterwards. `RunKeys` is for commands that read the terminal: each `Key{WaitFor, Send}` waits for text in the transcript, then sends keys.
- **Tab:** `RunTab`, `RunTabKeys` and `TabList` press Tab in a live shell. [Tab completion](#tab-completion) explains them.
- **Fake add-ons:** `manifestPrelude` in `run_test.go` writes the first lines of a fake add-on script. They answer the `__manifest` handshake that `run` makes for the user's command names and exit, so the rest of the script runs only as the call the test is waiting for.
- **Existing rc:** `StartOpts.KeepRC` starts the shell from the rc file the home already holds, and the harness writes no rc file of its own. Use it to start a shell from the file that an import or `doctor --fix` just wrote.
- **Hostile rc:** `StartOpts.RCPrelude` and `RCPostlude` wrap the init line. `TestHostileRC` uses them to add same-named user commands and the `errexit`, `nounset` and `ksharrays` options, proving init still works in an unfriendly setup.
- **Isolation:** `RequireContainer` refuses to run as root or with a `HOME` outside `/home/tester` or `/tmp`. `TestHarnessIsolation` proves from inside each lane that the box is sealed: non-root, read-only root, tmpfs home, loopback only, no host mounts.
- **Argv fakes:** `test/fixtures/bin/mw-fake-argv` is symlinked as `kubectl`, `rbt` and `git` under `/opt/mw/fixtures/bin`. It appends its name and arguments, NUL separated, to `$MW_FAKE_LOG` and exits `$MW_FAKE_RC`. The fakes are not on the default `PATH`; a test opts in by putting the directory first.

### The testscript layer

`script_test.go` embeds `testdata/script/*.txtar` and runs them with `rogpeppe/go-internal/testscript`. A script `exec`s the shipped core from `/opt/mw/bin` in a closed world. `PATH`, `HOME`, the XDG directories and `MW_ADDON_DIR` all live under the script's `$WORK`, and every inherited `MW_*` variable is dropped.

Two custom commands build git test repositories: `mkremote DIR` makes the bare remote and `mkclones REMOTE ROOT` lays out a tree of clones to scan. A third, `treehash OUT DIR...`, proves that nothing changed. [Moving a workspace](#moving-a-workspace-and-checking-it) shows it in use.

A fourth command, `mkremote2 DIR`, makes a second bare remote with the branches `main`, `1.0.0` and `1.0.0-temp`, for the clone cases where several branches share one version. It is kept apart from `mkremote` so that the branch and tag counts of the shared fixture do not change under the other scripts. `buildVersionRemote` in `gitfixture.go` builds it, and [Packages](packages.md#tests-and-tools) lists the file.

Use a txtar script for behavior about commands and output rather than shell state. Examples are `repo clone`, `repo scan`, config handling and the no-terminal fallback of the [picker](../site/en/glossary.html#picker). The picker is the list you choose from when a jump matches more than one repository.

Three scripts cover the repo add-on's behavior from Phase 03.1:

| Script | What it proves |
| --- | --- |
| `repo_noremote` | A checkout with no remote is registered with only a note on stderr, and it is jumped to like any other. |
| `repo_doctor` | Doctor notices drift offline and with `doctor --online`. Every finding is a warning with a fix, and drift alone exits 1. The lanes have no network, so an unreachable remote fails fast. |
| `repo_clone_collide` | Several branches of one version clone side by side into a fallback folder. When both folders exist, the clone stops before any network call. A second copy of one remote and ref asks for its own alias. |

Scripts run under `LANG=C.UTF-8` unless the environment or the script sets `LANG`, `LC_ALL` or `LC_CTYPE`. The reason is `ui.symbols: auto`, which follows the locale: the lane containers set none, a POSIX locale means ASCII marks, and the scripts assert the unicode ones. To test the ASCII marks, set `LC_ALL` in the script, for example with `env LC_ALL=C`.

Phase 03.2 added these scripts. Each has one question to answer:

| Script | What it proves |
| --- | --- |
| `help_core` | `help` and `-h` list the core's commands and every enabled add-on's functions under the user's own names, and the usage text names the entry the user typed. |
| `help_repo` | The repo add-on's `add`, `clone` and `edit` answer `-h`, `--help` and `help`, and a usage mistake gives three stderr lines and exit 2, all in the user's names. |
| `names_run` | `run` hands the add-on the user's command names, so a renamed user reads `go2` and `rp` and never `rj` and `repo`. A value in the user's own environment never reaches the add-on. |
| `names_everywhere` | With the repo commands renamed, no place where a user reads a command to type names a default: doctor fixes, add-on help and usage errors, the picker title, `help` and the `addons` listing. |
| `addons_enable` | `addons enable` shows what an add-on adds and writes `enabled: true` into the starter `config.yaml` without touching a comment or a blank line. The next init defines the functions. |
| `config_edit` | Without a terminal, `config edit` refuses with exit 1, names the file to edit by hand and writes nothing. |
| `export_trees`, `import_trees` | `--with-trees` carries a checkout byte for byte. See [Working trees](#working-trees). |
| `doctor_ui` | The doctor marks follow `ui.symbols` and the locale, and a bad `ui:` value is a doctor warning, never the broken-config error. |
| `ui_columns` | `addons.repo.settings.columns` chooses and orders the columns of `repo ls` and of the picker's plain list. A hidden column still takes part in the search, and an unknown name falls back to the defaults with one warning. |

Two more things need a terminal. They are Go tests in `*_tty_linux_test.go` files that drive a pty:

| Test | What it proves |
| --- | --- |
| `TestConfigEditTTY` | `config edit` opens the file in `$EDITOR` and checks it afterwards. An unchanged file prints `no changes` and leaves no backup. After a broken edit the user may restore the backup or edit again, and for an add-on file the message names the line of the mistake. With two files to choose from, `config edit repo` opens the picker: Enter takes the first row, the settings block, and Esc exits 1 without an editor. |
| `TestAddonsEnableForm` | `addons enable repo` shows what the add-on adds and asks y/N, then opens a form prefilled with the default names. Enter keeps them, a typed name is written as an override, a name that cannot work reopens the form with the reason, a name that would only hide a command on `PATH` is put to the user as a y/N, and Esc enables nothing. |

## Details: special tests

A few tests guard one specific output or measurement. Each one needs a deliberate step from you when it changes.

### Golden init output

`testdata/golden/{bash,zsh,fish}.golden` pin the generated init text. `TestRenderGolden` compares a fresh render with them, and `TestRenderSyntax` runs each through the shell's syntax-only mode. When you change a template on purpose, update the files from the repository root and review the diff:

```
go test ./test/shelltest -run '^TestRenderGolden$' -update
```

### Pickers and forms

The picker model is unit-tested in `internal/picker`. The real thing is driven through a pty with `RunKeys` in `picker_test.go`: filtering, ambiguous targets, subpaths, cancel, color and a clean stdout. The repo forms (`repo add`, `repo edit`, the clone form, the scan multi-select and their cancellation) are covered the same way in `forms_test.go`.

The picker and the forms read keys that a user may type before they appear, and zsh and bash disagree about what such a key looks like. These tests pin that, and the matching clone and jump behavior. [Packages](packages.md#core-packages) lists the code they cover.

| Test | What it proves |
| --- | --- |
| `TestRepoPickerTypeAhead` | An Enter typed before the picker starts selects the first row, in three cases per shell. `same-burst` sends the command and the Enter in one write. `after-start` sends the Enter while the command is starting. `after-draw` waits for the drawn list, where a line feed is Ctrl-J and moves down one row. The first two cases need `pendingReader`, because a typed-ahead Enter can arrive as a line feed: the zsh line editor keeps ICRNL on and stores it that way, and while a command is starting every shell does. |
| `TestRepoPickerRestoresTerminal` | After the picker exits, the terminal flags that raw mode clears (`icanon`, `echo`, `isig`, `icrnl` and `opost`) read as they did before the picker. |
| `TestRepoFormTypeAhead` | An Enter typed before the `repo add` form appears is thrown away, in full-screen and in line mode, so the form is never submitted unseen. |
| `TestProfileFormKeys` | The movement and submit keys of the full-screen profile form. A character typed after a move lands in the field that move reached. It runs on the host, on a pty pair of its own. `TestProfileFormFilterEnter` covers Enter on a valid and on an invalid form without a terminal. |
| `TestRepoEditFormKeys` | In a live shell, Ctrl-N moves to the next field and Ctrl-K moves up instead of deleting the text, so the stored remote stays unchanged. |
| `TestRepoClonePicker` | `repo clone` without a ref opens the core's picker over the remote's branches and tags with the default branch first. Enter takes it, typing narrows it, and Esc exits with 130 and clones nothing. |
| `TestRepoCloneDuplicateAlias` | A second clone of a remote and ref that is already registered asks for an alias before cloning, prefilled with the first free numbered name. Esc exits with 130 and clones nothing. |
| `TestRepoJumpLine` | Every jump prints where it went. A missing sub-folder falls back to the deepest folder that exists, with a warning. `quiet_jump: true` drops the line and keeps the warning. |
| `TestRepoPickerUI` | The core draws the picker from the `ui:` section of `config.yaml`: `max_rows: 3` and `cursor: ">"` give a three-row window with a `>` gutter. A `max_rows` of 0 only falls back: init warns with the key path, the picker keeps its default window and doctor does not call the file broken. |
| `TestRepoRmPick` | `repo rm` with no target opens the core's picker. Enter on the first row asks `[y/N]` on the terminal, and `y` removes that profile while the folder stays. A second run answered `n` removes nothing and leaves `repo.yaml` byte for byte as it was. |
| `TestAddonsEnablePickTTY` | With no name, `addons enable` opens the picker over the installed add-ons that are not enabled, and `addons disable` over the enabled ones. The picked add-on then goes through the same steps as a typed name. It is in `addons_enable_tty_linux_test.go`. |

### Tab completion

Completion is tested in a live shell, because the line editor of each shell decides what Tab does. The tests are in `complete_test.go` and run in every lane, so bash 4.4 and fish 3.1 are covered as well as the newest shells.

Three helpers in `test/shelltest/harness.go` press Tab for the test. They work on `Interactive` and `Login` sessions only.

| Helper | What it does |
| --- | --- |
| `RunTab(typed, waitFor)` | Types `typed` and one Tab, waits until `waitFor` shows in the transcript, then presses Enter and returns the result like `Run`. A completion arrives as the rest of the word, so `rj no` plus Tab reads `rj notes ` and `waitFor` is `notes`. `waitFor` must not occur in `typed`, because the pty echo would satisfy it. An empty `waitFor` waits for nothing: the Enter queues behind the Tab, so the marker comes only after the completer has returned, which is how a test bounds a slow completer. |
| `TabList(typed, waitFor)` | Types `typed` and two Tabs, which makes the line editor list the candidates of an ambiguous word, waits for `waitFor` and returns the listing. Readline lists on a Tab that follows a Tab that changed nothing. When the first Tab inserted a common prefix (`rj p` becomes `rj p7`), one more Tab is sent if the listing has not shown after a second. Then Ctrl-U drops the line. It is not Ctrl-C, because a SIGINT that reaches bash a moment after the listing sometimes left its line editor half reset. |
| `RunTabKeys(typed, waitFor, keys...)` | `RunTab` for a completed command that opens a picker. Once the line runs, each `Key` waits for its `WaitFor` in the transcript and then sends its keys, as `RunKeys` does. No `WaitFor` may occur in `typed`. |

**zsh and compinit.** zsh has no completion until `compinit` has run, and users run it in different places. So the zsh tests run `autoload -Uz compinit && compinit -u -D` before the init line: `-u` skips the insecure-directories question and `-D` the dump file. `TestCompleteZshCompinitOrder` tries both orders. With `compinit` after the init line, `compdef` does not exist while init runs, so the registration waits for a one-shot precmd hook, and the first prompt must still complete. `TestCompleteNoCompinit` starts zsh with no `compinit` at all and expects a clean shell: no error output, the jump function works and completion is simply absent. A test that needs a zsh without `compdef` at init time starts it through `zshBare`, which sets `no_global_rcs`, because the system zshrc of the `fish31` lane (Ubuntu 20.04) runs `compinit` for every user.

| Test | What it proves |
| --- | --- |
| `TestCompleteBash`, `TestCompleteZsh`, `TestCompleteFish` | `rj no` plus Tab completes the alias to `notes` and Enter jumps there. In bash, `rj p` plus two Tabs lists both aliases. |
| `TestCompleteDescriptions` | zsh and fish list each alias with its project, version and shortened path next to it. bash shows bare candidates. |
| `TestCompleteRepo` | Tab on the repo command knows its sub-commands, their flags with the help lines, the profile targets of `edit` and `rm`, the fixed values of `--ref-type` and the folders of the DIR values. `rm` is never run. |
| `TestCompleteSubfolder` | `rj p72/` plus Tab goes one folder level per Tab, like `cd`. Hidden folders appear only once the user types a dot. |
| `TestCompleteHostile` | The folders of a cloned repository can be named anything. A name with a space, a quote, a double quote or a command substitution completes to a word the shell reads back as exactly that name, and running the line creates no file. Completion is data, never code. |
| `TestCompleteFault` | A slow, failing or lying add-on never makes Tab slow or noisy. Tab comes back well inside two seconds, nothing but the typed text shows, and an escape sequence in a candidate never reaches the terminal. |
| `TestCompleteLive` | Turning an add-on off is felt in a shell that is already open, because the completer asks the core on every Tab. |
| `TestCompleteResource` | An rc that sources init twice leaves exactly one completion per function. |
| `TestCompleteNoSpace` | A candidate that ends in a slash, from an add-on with `no_space` set, leaves the cursor right behind it in zsh and fish. |
| `TestCompleteEntry` | The entry function completes the core's own commands through cobra's `__complete`. A command that takes a file falls back to the shell's file completion, and `--work-root` offers folders only. |

The fault tests need an add-on that misbehaves on purpose. `faultAddon` writes a small POSIX sh script `my-workspace-<name>` into the home's add-on folder. It answers `__manifest` with the complete feature and touches `called-<name>` when it is asked to complete, so a test can tell whether the shell asked at all. Then it runs the body the test hands it: a slow one, a failing one or a lying one.

`testdata/golden/complete-{bash,zsh,fish}.golden` pin the completion text that init writes, next to the init goldens. Each holds the shared completer once, then the stub of an ordinary function, the stub of a function whose names are hostile on purpose, and the stub of the entry function. `TestRenderGolden` compares a fresh render with them and `TestRenderSyntax` runs each through its shell's syntax-only mode. When you change a completion template on purpose, update the files from the repository root and review the diff:

```
go test ./test/shelltest -run '^TestRenderGolden$' -update
```

### Add-on conformance

Every add-on in the repository has to follow the same rules for help and completion, so one test proves them for all of them. `TestAddonConformanceHelp` in `conformance_help_test.go` loops over the `confAddons` table. It runs each add-on binary directly from `/opt/mw/addons`, with the protocol environment, no terminal and an empty stdin. Every command id gets a user name made of the id with an `x` in front, so a message that names a default command instead shows up as a failure.

A row of `confAddons` has the fields `Name`, `Commands` and `ConfigBody`, and an optional `PassThrough`. `Commands` maps a command id to its sub-commands, where the empty string is the command itself, so `"repo": {"", "add"}` checks `repo` and `repo add`. `ConfigBody` is a valid config file for the add-on, written before the run. The rows today are `example`, `repo`, `rbt` and `kube`. The env add-on of Phase 6 adds a row, and no other test code is needed. `PassThrough` lists the command ids whose bare command hands words it does not know to the program it wraps, so a bad flag is that program's to judge and not a usage error. The `rbt` row sets it for `rbt`: the usage-error check is skipped for the bare `rbt` only, and its help checks and every sub-command's bad-flag check still run. The `kube` row sets it for `kubectl` too, and also the optional `HelpToWrapped`, which names the program a command's bare `-h`, `--help` and `help` belong to. The guard hands those to kubectl unchanged, so for `kubectl` the three help checks run with the fakes first on `PATH` and require the call to reach the fake as typed, exit 0 and print nothing of its own.

For every row the test proves:

| Check | What it proves |
| --- | --- |
| Manifest | `__manifest` is JSON and declares the `help` and `complete` features. |
| Help | Every command and sub-command answers `-h`, `--help` and `help` with exit 0. Stdout has a `usage:` line and the user's name for it, and stderr stays empty. |
| Usage error | A bad flag gives exactly three stderr lines and exit 2, with an empty stdout. The second line starts with `usage: ` and the user's name, and the third is `run '<name> -h' for help`. |
| Completion | `__complete` answers exactly one JSON object whose candidates include every sub-command. |
| Validation | When the manifest declares `validate`, it also declares files, and `__validate` accepts the valid file. |

### The rbt wrapper

The rbt add-on is proven in live bash, zsh and fish sessions with a fake rbt on `PATH` ([the fake rbt](#the-fake-rbt-and-the-rbtools-oracle) is described next). The tests are in `wrap_test.go` and the `rbt_*_test.go` files of `test/shelltest`, and each one runs in every shell of the lane.

| Test | What it proves |
| --- | --- |
| `TestWrapOverride` | In the default override mode `rbt` is the wrapper function and `rbt-ordinary` reaches the fake rbt directly. The fake gets exactly the words typed, rbt's exit status comes back, and nothing runs rbt at shell start. |
| `TestWrapSideBySide` | With `wraps.rbt.mode` set to `side-by-side`, `rbt` is left alone, `rbt-enhanced` is the wrapper and there is no escape hatch. |
| `TestWrapNames` | `commands.rbt` renames the wrapper and `wraps.rbt.original` renames the escape hatch. |
| `TestWrapFallback` | A disabled add-on, a removed add-on binary and an unparsable `config.yaml` each still run the real rbt with the same arguments and print one line on stderr. rbt's own non-zero status comes back. |
| `TestWrapStatusAndTTY` | rbt keeps the terminal: the fake prompts and reads a line, and its stdin is a terminal through the wrapper and through the escape hatch. rbt's status comes back from both. |
| `TestWrapCoreGone` | With the core binary deleted after the shell started, `rbt` says the core is not found and runs the real rbt, and `rbt-ordinary` runs it without a word. |
| `TestWrapHostile` | Under the hostile rc, and after sourcing the init line two more times, each call reaches the fake rbt exactly once and no alias runs. |
| `TestWrapPostCapture`, `TestWrapPostRepeat` | `rbt post` through the wrapper shows rbt's own output, then offers a small form that saves the new review request under an alias made of the repo and the branch. `review update ALIAS` posts again without the form and leaves `rbt.reviews.yaml` as it was, and a failed or interrupted post saves nothing. |
| `TestWrapPostPromptOrder` | On a terminal, rbt's login message comes above its `Username:` prompt in three runs out of three, rbt's stdout is a terminal under the wrapper, and the posted lines are still read through it, so the save offer works. |
| `TestWrapPostPTY` | Ctrl-C at rbt's prompt returns 130 and leaves the terminal settings and the records alone, rbt's own status comes back, `rbt post` piped to `cat` keeps the pipe and still offers the post, a stderr redirected to a file stays rbt's own, and rbt sees the window size, also after a resize while it runs. |
| `TestWrapPostBugs` | On a terminal, `rbt post --bug A-1` opens the save form on its `detected bugs` list with the bug ticked, and a branch that the profile's `bug_from_branch` matches is ticked there too. Ctrl-J leaves the list for the new-bug field, and a typed ID is saved with the ticked one, while a recorded bug that was not sent stays unfiled. A post of a saved request that lists a bug its record lacks asks Append, Replace or Skip: Enter appends and Esc leaves the record alone. `review update` asks the same question and sends the new bug. With recorded bugs, the form asks for the new bug first and Ctrl-J reaches the list of existing bugs. |
| `TestRbtProfileSwitch` | `review profile use` switches one terminal through the directive channel, and a second terminal keeps following the default. |
| `TestRbtComplete` | Tab completes rbt's own verbs and the wrapper's, the profile names after `--profile` and the review aliases. The bug flags are offered only after `post` and in `update`, and bug IDs after `update` and after `--bug`. The completed lines are run, and the fake's log must show `-r 4567` and `--bugs-closed=JIRA-1`. |
| `TestRbtSearch` | `review search` opens the picker over the saved review requests, pre-filtered. With stdout redirected or captured, Enter prints one tab-separated line that composes into `review update "$(review search fix)"`, and Esc prints nothing and exits 130. With stdout on the terminal, a picked request prints a labelled block, and a picked bug its block with the tracker link folded in. Redirected, a picked bug prints its tracker link on stderr, and with `--action` a bug that has a link offers `open bug`, which prints the link when there is no display. |
| `TestRbtProfileForm`, `TestRbtLinkOffer` | The profile form creates and edits a profile and its links. After a wrapped call that worked in an unlinked repo, the link offer asks once, remembers a no in `state.json` and asks nothing after a failed call. |
| `TestEnableRbtGuided` | `addons enable rbt` on a terminal says what the override does, asks, and puts the shadow of the real rbt as one question that says it is on purpose. |
| `TestRbtPickers` | A command that takes an existing name and gets none opens the core's picker. `review alias rm` picks the alias, asks `[y/N]` and removes it on `y`, and with a typed name it asks too, where `n` changes nothing. `review update` with no name shows a review requests section and a bugs section, Tab jumps to the bugs and Enter on a bug with one request posts `-r` with its number. `review link` outside any repo picks the repo, then the profile. `review profile use` with no name picks and switches this terminal. |
| `TestRbtBugAddForm` | `review bug add` with no ID opens a form for the ID, the title and the note, then the saved review requests as a list. Ctrl-J moves down to the list, whose hint names `tab/ctrl+j`, Space ticks a request and Enter saves, so `review bug show` lists that request under the new bug. Esc writes nothing and exits 130. |
| `TestWrapPostDetect` | A new post finds bug IDs in the branch name and in the commits since the base, using the lane's own git. With the built-in default the checklist opens before rbt runs, with the branch's ID ticked and the commit's ID not. Enter posts with `--bugs-closed` and the ticked ID, and the save form then lists both IDs in its `detected bugs` list with their origins, the sent one ticked; ticking the other saves both. Esc on the checklist posts without them, so the form lists both unticked, and Ctrl-C ends with status 130 before rbt runs. A lone branch hit of a profile's own pattern is sent with no checklist at all. |

`TestRunChildPTY` in `internal/rbtaddon` checks the same guarantees on a bare pair of pseudo-terminals: the order of rbt's writes, its session and controlling terminal, the terminal settings, the window size, a process that rbt leaves behind and the pipe fallback. It is Linux only, never skips, and runs when each lane image is built.

`wrap-bash.golden`, `wrap-zsh.golden` and `wrap-fish.golden` in `test/shelltest/testdata/golden` pin the rendered wrapper functions. `TestRenderGolden` compares them and `TestRenderSyntax` runs them through each shell's syntax-only mode, and `-update` rewrites them like the [other goldens](#golden-init-output). Scripts named `rbt_*.txtar` in `test/shelltest/testdata/script` cover profile injection, links, records, post capture, search, doctor, export and import through the shipped binaries, using the fake rbt's argument log.

Two of those scripts belong to the bug workflow. Neither needs a terminal:

| Script | What it proves |
| --- | --- |
| `rbt_bugs` | `post --bug A-1 --bug A-2` reaches the fake rbt as one `--bugs-closed=A-1,A-2`, and the new request is saved by itself under those bugs. `--bug` merges with a typed `--bugs-closed` into one token, `--no-bugs` is the wrapper's and never reaches rbt, and a profile's `--bugs-closed` extra is only a default. A post of a saved request appends a new bug, and a branch that matches `bug_from_branch` sends its bug. A post with no bugs prints only the hint, also under a profile that has nothing but a `bug_url`. In a real git checkout without a terminal, the IDs that the built-in default finds would need a question, so none is sent and the post ends with the same hint. |
| `rbt_update_bug` | `review update X` finds the request by alias or by bug and exits 75 with the candidates listed when it would need the picker. It sends the record's bugs as one token merged with `--bug`, skips them under `--no-bugs`, leaves a plain `rbt post -r` alone and learns a new bug without a prompt. |

Three more scripts cover the pickers and the API token. None needs a terminal:

| Script | What it proves |
| --- | --- |
| `rbt_pickers_notty` | `alias edit`, `alias rm`, `bug show`, `bug edit` and `bug rm` with no name, or with a name that matches nothing, list the candidates on stderr and exit 75, and nothing changes. An exact name, with or without its `alias:` or `bug:` prefix, runs without asking, and a prefix of the wrong kind is a usage error (exit 2). With nothing recorded yet there is a hint and exit 1, never a picker. |
| `rbt_profile_pick` | `profile use`, `profile edit` and `profile rm` with no name, or with a name that matches no profile, list the profiles under their header and exit 75. Nothing changes: no directive, and `rbt.yaml` stays byte for byte the same. An exact name runs without asking, and `profile use --auto` never picks. |
| `rbt_portable_tokens` | A profile's `api_token` leaves the machine only with `my-workspace export --with-rbt-tokens`. Without the flag the bundled `rbt.yaml` holds the token as `""`, export warns once per profile and the bundle holds no token anywhere. With the flag the token travels inside the encrypted bundle, the secrets report and `inspect` name it but never show it, and an import restores it. A blank token in a bundle never clears a token the home already has. |

The same promises have unit tests in `internal/rbtaddon`, which run on your machine. `bugs_test.go` holds the tables of `TestSplitBugIDs`, `TestListedBugs` and `TestPlanBugs`. `TestBugFlagPrefix` pins the prefix facts over the generated option table: `--bug` and its abbreviations resolve to `--bugs-closed` on `post` and on no other verb, and `--b` stays ambiguous. `TestOwnFlagsFree` in `oracle_test.go` checks every wrapper flag against every rbt option and allows exactly one overlap, `--bugs-closed` of `post` against `--bug`. An exemption that is never hit fails too, so it cannot go stale. `TestAfterPostSaved` and `TestAfterPostAutoSave` cover the save paths: Append, Replace and Skip, and the retry when another terminal took the alias. `TestPostBugSplit` pins which IDs go to the save form's `detected bugs` list and which start ticked, and `TestOfferFormLineMode` answers that form in line mode through a pty. `TestSearchTerminalBlock` checks the labelled block of `review search`, and `TestStdoutIsTerminal` that a buffer and a pipe are never taken for a terminal. `TestUpdateResolve` and `TestUpdateBugs` cover update. `TestBranchBugPost` covers the branch rule, and `TestBugLinks`, `TestBugLinker` and `TestOpenURL` cover the links. No test starts a real opener. The search environment installs one that fails the test if it is called.

The newer flows have unit tests of their own, all in `internal/rbtaddon` unless named otherwise:

- Names: `TestParseKindPrefix`, `TestNameArg`, `TestResolveName` and `TestConfirmRemove` in `names_test.go`, and `TestLinkPick` and `TestUnlinkPick` in `link_cmd_test.go`.
- Bug detection: `TestCompileBugPatterns`, `TestExtractBugIDs`, `TestNewBugIDPrefix`, `TestGitScan` and `TestDetectBugs` in `detect_test.go`, where the git cases use `newGitRepo`, and `TestDetectPrompt` in `detectform_test.go` for the checklist. `TestPostInertWithoutBugs` is described below.
- The API token: `TestProbeRbtCaps`, `TestRbtCapsCache` and `TestUserPassedAPIToken` in `caps_test.go`. No host test asks your real rbt: a test that needs an answer stubs `rbtAcceptsAPIToken`, and the caps tests drive the probe with small scripts and the shipped fake.
- Forms and listings: `TestBugAddForm` in `bug_cmd_test.go`, `TestListingHeaders`, and in `internal/formrun` `TestListKeys`, `TestChecklistKeys`, `TestHintedListNoFilter` and `TestHintedListNarrow`. `TestTableWrite` and `TestTableWriteBare` cover `internal/table`.
- Key filling: `TestRbtFill`, `TestRepoFill` in `internal/repoaddon` and `TestRunFill` in `internal/addon`.

### The fake rbt and the RBTools oracle

The tests use a fake rbt: the real one is Python 2 code and needs a server. `test/fixtures/bin/mw-fake-argv` is installed once and linked under the names `kubectl`, `rbt` and `git`. Each call appends one record to the file named by `MW_FAKE_LOG` (the name and every argument, each followed by a NUL byte) and exits with `MW_FAKE_RC`. Called as `rbt`, it also answers the way RBTools 0.6.3 does: `--version` prints `RBTools 0.6.3` on stderr, `help` prints `test/fixtures/rbt-help.txt` byte for byte and `post` prints the four lines of a real post. `post --help` prints the real 0.6.3 post help, and `post --api-token x` is refused exactly as 0.6.3 refuses it: the usage text and `rbt: error: unrecognized arguments: --api-token` on stderr, exit 2. `TestFakeRbt06` and `TestFakeRbt06Knobs` pin this.

These variables steer the fake rbt:

| Variable | What it does |
| --- | --- |
| `MW_FAKE_RBT_RR` | `post` succeeds and reports this review request number. Without it, `post` prints nothing. |
| `MW_FAKE_RBT_URL` | The server address in the lines `post` prints. The default is `https://rb.test`. |
| `MW_FAKE_RBT_OUT` | Set to `garbage`, `post` prints only `ok`, for output that the wrapper cannot read. |
| `MW_FAKE_RBT_PROMPT` | Set to `1`, the fake asks `Username: ` on stderr and reads one line from stdin. Set to `auth`, it first prints the login message that RBTools 0.6 prints on stdout, and then asks the same way. With `MW_FAKE_TTY_LOG` it records `stdin-is-tty` or `stdin-not-tty`. |
| `MW_FAKE_STDOUT_LOG` | The fake appends one line when it starts, and one more after `MW_FAKE_RBT_SLEEP`: `stdout-is-tty ROWS COLS` when its stdout is a terminal, else `stdout-not-tty`. |
| `MW_FAKE_ENV_LOG` | The fake appends the values of `PYTHONUNBUFFERED`, `PYTHONIOENCODING` and `MW_RBT_WRAP_ACTIVE` that it was started with. |
| `MW_FAKE_RBT_SLEEP` | Seconds to wait before answering, for slow output and signal tests. |
| `MW_FAKE_RBT_API_TOKEN` | Set to `1`, the fake plays a later rbt that accepts `--api-token TOKEN`: `post --help` lists it among the server options and `post --api-token` is accepted. Unset, it plays 0.6.3, which refuses the option. |
| `MW_FAKE_RBT_POST_HELP` | The file whose text `post --help` prints. The default is `/opt/mw/fixtures/rbt-post-help.txt`, which the lane images copy from `test/fixtures/rbt06-real/post-help-0.6.3.txt`. Host tests point it at that fixture. |

These switches exist only in the fake under `test/fixtures`, which never ships. The shell tests that use them run only inside the Docker lanes, so no test reaches a real rbt, a real server or your home. The fake prints its post help with `cat` and `awk`, so a script that asks for it keeps `/usr/bin:/bin` on `PATH`, as `rbt_inject.txtar` does. The wrapper caches what it learned about an rbt in `rbt-caps.json` under the add-on cache folder for a day, so a script that switches `MW_FAKE_RBT_API_TOKEN` between two calls deletes that file first.

The login message is pinned to real output too. `test/fixtures/rbt06-real/auth-banner-*.txt` holds what real RBTools 0.6 and 0.6.3 print on stdout when `rbt post` has no login cookie. `TestRealRbt06AuthBanner` reads every release, and `TestFakeMatchesRealRbt06` compares the fake's `auth` mode with it byte for byte.

The sandbox carries the real program ([A local Review Board server](#a-local-review-board-server)), and `make rb-smoke` is the one place where a real post runs by itself. A few tests keep the pins and the fake honest.

`TestSandboxPins` in `tools/rbt-oracle` reads `test/sandbox/Dockerfile` and the Makefile. It fails when their RBTools versions or sha256 pins differ from the oracle's. `TestRBStackImagesPinned` fails when a Review Board image of `test/rb` is not pinned by digest.

`test/fixtures/rbt06-real` holds real output of RBTools 0.6 and 0.6.3, captured in the sandbox against the local Review Board. It covers a post, a refused `post -r`, a repeated commit, `--version` and the login message. `post-help-*.txt` and `api-token-rejected-*.txt` were captured in throwaway sandbox containers, outside any repository and without a server: the output of `rbt post --help`, and the stderr of `rbt post --api-token x` with a last `exit status:` line. `TestRealRbt06Posted` and `TestRealRbt06NotPosted` check that the wrapper reads those files correctly. `TestRealRbt06NoAPIToken` checks, for 0.6 and for 0.6.3, that the post help has `--server` but no `--api-token`, and that the refusal says `unrecognized arguments: --api-token` and ends with `exit status: 2`. `TestFakeMatchesRealRbt06` fails when the fake stops printing what the real rbt prints. That includes the post help and the `--api-token` refusal, and with `MW_FAKE_RBT_API_TOKEN=1` the help must list `--api-token TOKEN` among the server options.

No project image has an RBTools 0.7 or later, so whether a later rbt really lists `--api-token` in `rbt <verb> --help` is still unverified (A1 in the phase 04.4 walkthrough). The add-on therefore stays fail-closed: it sends a profile's token only when the installed rbt's own help lists the option. No later rbt's help is pinned yet; once someone has one, it belongs in `test/fixtures/rbt-later/` with a test that the probe accepts it.

In a txtar script, `argvlog FILE` prints the records the fake wrote, one line each, with every argument in its own brackets, like `rbt [post] [--summary] [a b]`. A space inside an argument stays visible and an empty argument shows as `[]`. A log that does not exist prints `no such log` and fails, so `! argvlog FILE` asserts that the fake never ran. Set `MW_FAKE_LOG` to a file under `$WORK` first, as `rbt_inject.txtar` does.

RBTools 0.6 prints nothing about bugs after a post. The four lines are the same with and without `--bugs-closed`. The fake prints nothing about them either, so a test cannot learn what rbt did with a bug from its output. It reads the argv log instead, for example one token `--bugs-closed=A-1,A-2` and no `--bug`.

The promise that people whose branch and commits name no bug see no change has its own tests. `TestPostInertWithoutBugs` runs eight common `post` lines under two profiles, each as typed and with `--dry-run`, against literal expectations. The second profile has a `bug_url` and a `bug_from_branch` that matches nothing. Because a profile without patterns uses the built-in default, both profiles scan the branch once on a new post, and never for `post -r`, a typed `--bugs-closed` or another verb. The branch in the test holds no ID. The scripts' no-bug cases say the same through the shipped binaries.

The wrapper must know which options rbt 0.6 accepts, in every spelling that Python 2.7's argparse allows. That knowledge is generated from the real releases, never written by hand. `make gen-rbt-oracle` downloads RBTools 0.6, 0.6.1, 0.6.2 and 0.6.3 and refuses any tarball whose sha256 differs from the pinned value. It then installs them offline in a `python:2.7-slim` container (no network, no capabilities, a read-only root and no host mount), reads the real argparse parsers and writes `internal/rbtaddon/optable_gen.go`, `internal/rbtaddon/testdata/oracle/optable.json`, `internal/rbtaddon/testdata/oracle/argparse-corpus.json` and `test/fixtures/rbt-help.txt`. It needs the network once. Afterwards it removes the `python:2.7-slim` image, unless that image was already there or `KEEP_IMAGES=1`, and it touches no other image. Run it on purpose and commit the result.

`TestOracleDrift` is the read-only gate. It fails when `optable_gen.go` and `optable.json` disagree, so neither can be edited by hand. `TestOracleCorpus` replays every case that the real argparse answered through the add-on's matcher: the options assigned, the free arguments left and the error it gave. The corpus also records the value argparse kept for each string option (`values`). `TestOracleCorpusValues` replays it on every `post` case: the bug IDs the wrapper reads from your `--bugs-closed` must equal the value rbt itself kept. That pins two facts with the real parser: `--bug` is accepted as an abbreviation of `--bugs-closed`, and when the option is repeated only the last value counts. This is why the wrapper merges all your IDs into one `--bugs-closed` word instead of passing several. All three are unit tests in `internal/rbtaddon`. They need no Docker, and `make test` runs them. To run only the new one, use `go test ./internal/rbtaddon -run TestOracleCorpusValues`.

### The kube guard

The kube add-on is a guard, so its tests prove what it refuses as carefully as what it runs. The unit tests in `internal/kubeaddon` run on your machine with `make test`. They replace every outside effect through a seam: `execKubectl` and `lookKubectl` instead of the real kubectl, `typedName` and `stubConfirm` instead of the terminal, `linkFn` and `nowFn` behind a backup and `kubectlVersion` behind doctor's probe. So no host test runs kubectl, opens `/dev/tty` or reads your `~/.kube`. `TestTypedName` and `TestTypedNameForeground` in `internal/ttyio` drive the typed confirm over fake terminals that offer `SyscallConn`; `fgWith` and `flushWith` give them a foreground group and a no-op input flush. `importCopyFn` stands in for writing a bundle's private copy, so a test can make a copy's name appear meanwhile. `TestRelayKillsGroup` (`procgroup_unix_test.go`, unix build tag) proves that a timed-out Tab relay or doctor probe kills kubectl's whole process group.

The shell tests are the `kube_*_test.go` files of `test/shelltest`. They start from `kubeHome`: a home with the add-on enabled and one cluster whose kubeconfig names `https://api.prod-eu.example.test` with a fake token. They see whether kubectl ran, and with which words, through the argv-logging fake (`mw-fake-argv` linked as `kubectl`).

| Test | What it proves |
| --- | --- |
| `TestKubeTracer` | The whole guard in a live bash: a read-only call reaches kubectl silently, a delete on production shows the banner and runs only after the typed name, Enter cancels with status 1, and with the core removed the wrapper refuses and names the escape hatch. |
| `TestKubeFailClosed` | Every way the core or the add-on can break after the shell started ends in a refusal with a non-zero status, in bash, zsh and fish, and kubectl is never called: the core removed or not executable, no `mktemp`, the add-on disabled, removed or not a program, and `config.yaml` unparsable with no last good snapshot. |
| `TestKubeInitStub` | The shell-start half: the first start writes `failclosed-wraps.json` with mode 0600. With the add-on binary gone, the next start defines a refusing `kubectl`, warns once, keeps `kubectl-ordinary` working and defines `mw_kube_prompt` as the `[k8s:?]` stub. Disabling the add-on gives plain kubectl back. |
| `TestKubeInitGuard`, `TestKubeInitGuardConfig`, `TestKubeInitGuardNeverLoaded` | While kube is enabled, no shell start leaves plain `kubectl` to the real binary, in bash, zsh and fish: an unknown wrap mode, `core.entry_name: kubectl` and an escape hatch named `kubectl` keep the guard; a `config.yaml` over 1 MiB, and a broken one with no snapshot, give the refusing stub from the record; `addons enable kube` writes `fail_closed: true`, and with the binary and the record removed the next start still refuses. `kubectl-ordinary` reaches the fake every time. `wantGuardWrapper`, `wantRefusingStub` and `wantHatch` are the checks to reuse. |
| `TestKubePromptPercent` | In zsh, a `%` in a prompt index name shows as written through `print -P` of `mw_kube_prompt --ps1`, so a name cannot restyle the prompt. |
| `TestKubeWrapOriginal`, `TestKubeScriptRun` | The original kubectl stays reachable in both wrap modes, and a script that calls the guard through the core with no terminal is blocked. |
| `TestKubeConfirmTTY` | Only the person at the terminal can answer the typed confirm. The exact name runs, a trailing space and Ctrl-C cancel with status 1, a pipe on stdin cannot answer, `2>/dev/null` cannot hide the banner, `kubectl apply -f -` still gets its stdin byte for byte, and a background job or a process without a controlling terminal is blocked at once. |
| `TestKubePolicy`, `TestKubeContext` | Policies through the live wrapper (block, warn, allow, a dry run, a cluster that is not production), and the pinned context added at the front of the arguments. |
| `TestKubeSwitchTerminal`, `TestKubeSwitchGlobal` | `kc` switches one terminal only. `kc --global` backs up a real `~/.kube/config`, asks for the typed name, and never leaves the path missing during 20 switches. |
| `TestKubePrompt`, `TestKubePromptLive` | `mw_kube_prompt` from the index alone, every case again with `PATH` set to an empty folder, so the function starts no program, and the index kept by the real commands, including a read-only state folder that `kube status` heals. |
| `TestKubeComplete` | Tab under the user's names, and kubectl's own completion through the guard with no banner. |
| `TestKubeKubercOracle`, `TestKubeKubercFlagOracle`, `TestKubeDryRunBypassOracle`, `TestKubeShorthandOracle`, `TestKubeCobraOracle` | Real-kubectl oracles in `kube_reviewfix_test.go`, on the hit server: kuberc defaults and aliases in both schemas and in multi-document files, `--kuberc` read the way kubectl reads it, dry runs kubectl ignores (`--raw`, `create --edit`, a kuberc `raw` or `edit` default), every shorthand letter of every command up to three words deep (pins `shortKind`), and the command cobra picks for flag-laden argv and every alias it lists (pins `subStep` and `kubectlSubAliases`). A kubectl bump that changes any of these fails here. |

Scripts named `kube_*.txtar` (`kube_registry`, `kube_manage`, `kube_doctor`, `kube_portable` and `kube_enable`) cover the commands that need no terminal, through the shipped binaries.

Answer a typed confirm with `RunKeys`, its `WaitFor` set to `confirmAsk` (the end of the question), in every shell. `TypedName` flushes the terminal's input queue before it asks, so keys typed ahead are thrown away, and zsh's line editor would keep them in its own buffer anyway. `RunTypeAheadKeys` sends keys ahead in the same burst as the command line and then the answer, and a bash case of `TestKubeConfirmTTY` uses it to prove that a name typed ahead never answers.

`MW_FAKE_STDIN_LOG` makes the fake kubectl copy its whole stdin into that file. It is how `TestKubeConfirmTTY` proves that the guard asked its question on `/dev/tty` and left stdin to kubectl. Like the other switches of the fake, it exists only under `test/fixtures`.

A fake can only say what we believe kubectl does. Where the guard must agree with kubectl itself, the tests run the real one. Every lane image holds kubectl v1.37.3 at `/opt/mw/fixtures/real/kubectl`, off the default `PATH`. `test/docker/Dockerfile` downloads it for the image's architecture and keeps it only when its sha256 matches the pin. The lanes have no network, so it can only reach a loopback server.

That server is the hit-server oracle in `kube_oracle_test.go`. `hitServer` listens on 127.0.0.1, and each test kubeconfig names it as `http://127.0.0.1:PORT/<tag>`, so the first path segment of a request tells which cluster kubectl really contacted. `fakeAPI` answers just enough of the Kubernetes API, legacy discovery and pods, for a real `delete pod` to send its DELETE. `TestKubeResolveOracle` runs the real kubectl over a corpus of target cases (`KUBECONFIG` lists, empty entries, missing and broken files, `--kubeconfig`, `--context`, `--server`, target flags after the verb) and checks that `kubeaddon.Resolve` names the server kubectl contacted, or calls the target unknown. `TestKubeGuardBlockedSendsNothing` proves that a delete cancelled at the confirm sends no request at all, while a confirmed delete does send its DELETE, so the empty log is not vacuous. Reuse `hitServer`, `runRealKubectl` and `fakeAPI` for a new oracle case.

The guard's scanner reads argv from tables generated from the same kubectl, never written by hand: `internal/kubeaddon/optable_gen.go` and `internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json`. `make gen-kube-oracle` makes them in three steps:

1. `tools/kube-oracle -fetch` downloads kubectl for linux/amd64 and linux/arm64 from dl.k8s.io. It refuses unless the published `.sha256` file and the binary both match the sha256 pinned in its `pins`, and on a mismatch Docker never starts. A server gets 16 seconds to connect and send its headers (`fetchTimeout`); the whole download may take 10 minutes (`transferTimeout`), so a slow VPN or proxy does not fail it.
2. `tools/kube-oracle -pack` streams the binary for the Docker engine's architecture and `introspect.sh` as one tar into an `alpine:3` container with no network, no capabilities, a read-only root, user 1000 and no host mount. The script only runs kubectl (`options`, `__complete`, `apply --help`) and prints what it saw.
3. `tools/kube-oracle -out .` parses and checks that stream in Go and writes both files, or none.

It needs the network once. Afterwards it removes `alpine:3` when this run pulled it, unless `KEEP_IMAGES=1` is set, and it touches no other image. Run it on purpose and commit the result. `TestOracleDrift` in `internal/kubeaddon` is the read-only gate that the Go tables still match the JSON, and `TestOracleExpectations` pins the kubectl facts the scanner depends on:

```
make gen-kube-oracle
go test ./internal/kubeaddon -run 'TestOracle'
```

To move to another kubectl release, change the version and both sha256 values in `tools/kube-oracle/main.go` (`kubectlVersion` and `pins`) and the same values in `test/docker/Dockerfile` and `test/sandbox/Dockerfile`. Then run `make gen-kube-oracle` and the full `make test-docker`. `TestKubectlPins` fails until the Dockerfile and the tool agree, `TestSandboxKubePins` fails until the sandbox Dockerfile agrees too, and the oracle shell tests show every place where the new kubectl reads arguments differently. The version is also part of names such as `kubectl-v1.37.3.json`, so search for it.

To run only the kube shell tests, select one lane and the `TestKube` prefix:

```
make test-docker LANES=latest SHELLTEST_RUN='^TestKube'
```

The real kubectl arrives inside the lane image, so removing the lane image after the run removes it too, and `make docker-clean` removes whatever a `KEEP_IMAGES=1` run kept.

### Moving a workspace and checking it

Export, import, the shell hook and `doctor` change files in the user's home, so their tests use real files in throwaway homes. Most of them are txtar scripts, and each script has one question to answer. A script that exports or imports sets the password in the environment and checks the result with `grep` and `cmp`:

```
env MW_BUNDLE_PASSWORD=correct-horse-battery
exec my-workspace export out.mwbundle
stderr 'export: wrote'
grep '^age-encryption\.org/v1' out.mwbundle
```

`MW_BUNDLE_PASSWORD` must be at least 12 characters, because export refuses a shorter one. It must also have no spaces, because a txtar `env` line splits on them. Use a made-up password such as `correct-horse-battery`, and never a real one.

The command `treehash OUT DIR...` writes one line for every entry under each directory: its path, mode and a checksum of its content. Run it before and after a command and compare the two files. If they are equal, the command added, removed and changed nothing. The output file must live outside the hashed directories.

```
env MW_BUNDLE_PASSWORD=correct-horse-battery
treehash before.txt home
exec my-workspace import --dry-run old.mwbundle
treehash after.txt home
cmp before.txt after.txt
```

These scripts are in `test/shelltest/testdata/script`:

| Script | What it proves |
| --- | --- |
| `portable_export` | Export writes one encrypted file, refuses before writing when it cannot do that safely, and never replaces a file without `--force`. |
| `portable_secrets` | Export reports the kind and the place of each secret, and no value appears anywhere. |
| `portable_inspect` | `inspect` shows what is inside with secrets masked, and writes only with `--extract`. |
| `portable_merge` | Import onto a machine with its own config and [profiles](../site/en/glossary.html#profile) keeps what is there and backs up what it changes. |
| `portable_idempotent`, `portable_reimport` | A second import changes nothing, and a repository that is still missing is offered again. |
| `portable_dryrun` | A dry run writes no file, no folder and no lock. |
| `portable_workroot` | Profiles, the [work root](../site/en/glossary.html#work-root) and the jump history move without carrying a path of the old home. |
| `portable_clone` | Missing repositories are cloned again with a real git. A kept, a failed and a commit-pinned one are each reported. |
| `portable_notty` | Without a terminal, import does only the safe part and leaves every rc file as it was. |
| `portable_binaries` | `--with-binaries` carries the programs and never replaces an installed one. Without a terminal and without `--yes`, an add-on program from the bundle is neither installed nor run and its data is kept. A dry run says it would ask, and `--yes` installs and runs it. |
| `portable_binaries_resume` | A held program stays out until `import --resume` gets a yes. Then it is installed from the kept bundle and the add-on takes its data. `doctor` names the fix, and resume never installs the core. |
| `portable_pending` | Data for an add-on that is not installed yet is kept encrypted and applied by `import --resume`. |
| `hook_install` | The hook block goes in after a preview and a backup, and no byte outside it changes. |
| `doctor_core`, `doctor_names`, `doctor_addons`, `doctor_fix` | The report, its exit codes, the names section, the add-ons' own checks and `--fix`. |

The scripts run the real binaries, but a few things need a terminal. Those are Go tests in `test/shelltest` that drive a pty:

| Test | What it proves |
| --- | --- |
| `TestBundlePasswordPrompt`, `TestBundlePasswordRetries`, `TestBundlePasswordCtrlC` | The password is typed twice for export, never echoed, retried, and a Ctrl-C leaves the terminal as it was. |
| `TestHookConfirm` | The hook change is shown first and applied only after a `y`. |
| `TestImportChecklist` | Import offers the missing repositories in a checklist, clones only the selected ones and asks before the hook. |
| `TestImportPassthrough` | The add-on runs in its own foreground group, Ctrl-Z is ignored, Ctrl-C and SIGTERM end it and its children, and the terminal comes back. |
| `TestImportBundledPrograms` | On a terminal, import asks before it installs and runs an add-on program from the bundle. `n` leaves no program and runs none of it, `y` installs and runs it, and `import --resume` asks again after a no. |
| `TestImportThenShell`, `TestPortableTracer` | A workspace exported from one home is imported into another, and a live shell there jumps into the clone. |

Unit tests sit next to the code too. Those of `internal/bundle` cover damage and hostile input. Those of `internal/rchook` cover every rc file shape. Those of `internal/doctor` cover the checks and the fixes. Those of `internal/portable` cover the consent gate on every branch (`TestImportGatesBundledPrograms`, `TestResumeGatesBundledPrograms`). `make test` runs them on your machine.

### Working trees

A [working tree](../site/en/glossary.html#working-tree) is the whole folder of a checkout. `export --with-trees` packs it into the bundle, so a repository that was never pushed anywhere survives a move. Two scripts cover this without a terminal and two pty tests cover the questions that need one.

| Script | What it proves |
| --- | --- |
| `export_trees` | Export through the core, the repo add-on and a real git. A checkout with a committed, an untracked and an ignored file goes into the bundle byte for byte, `.git` included. `inspect` lists the tree, `inspect --extract` hands its tar back, and files in a tree that look like secrets are reported by kind and place. |
| `import_trees` | Import on another home, with other `HOME` and XDG folders and no terminal, restores the folder with the same hash, registers the profile and clones nothing. The checkout holds an executable, a relative symlink and a dangling one. |

| Test | What it proves |
| --- | --- |
| `TestExportTreesChecklist` | A bare `--with-trees` asks which repos to pack: all ticked, each with its size and a live total. Unticking one leaves it out of the bundle, and `inspect` shows that. Esc exits with 1 and `cancelled; nothing written`. Ctrl-C while packing, which one 512 MiB sparse file keeps busy, exits with 130 and `interrupted; nothing written`. Neither leaves a bundle or a spool, and the tree is untouched. |
| `TestImportTreesAsk` | When the folder of a restored tree already exists, import asks once per repo. `n` restores the tree next to it as `solo.imported`, `o` moves the old folder into the import's backup session and puts the tree in its place, and an empty answer leaves everything as it was. Each case compares the folders byte for byte. |

Two unit tests spool hundreds of megabytes, so they skip themselves with `-short`. `TestLargeTree` in `internal/portable` packs a 700 MiB sparse file, bigger than the 512 MiB bundle cap, and checks that the heap stays far below its size. `TestBundleDecompressionBomb` in `internal/bundle` feeds a bundle followed by a gzip stream that inflates past the total cap and expects a refusal with bounded memory and time. `go test -short ./...` leaves them out and `make test` runs them.

### The installer

The installer writes into a home, a prefix and rc files, so everything that runs it for real happens in the lanes and the one-shots. The host tests in `internal/install`, `internal/cli` and `tools/release` point `HOME`, the XDG folders and every my-workspace folder at `t.TempDir`, and they turn the terminal off.

**Release fixtures.** The Docker build stage runs `tools/release assemble` twice, so every lane image holds two complete releases for its own CPU: `/opt/mw/release/9.9.8-test` and `/opt/mw/release/9.9.9-test`. Each one has the core with the repo and rbt add-ons embedded, the standalone add-ons, `checksums.txt`, `manifest.json` and `install.sh`. The 9.9.9-test core is also `/opt/mw/embedded/bin/my-workspace`, the release-style core that the scripts install from. The same stage runs `go test -tags embedaddons ./internal/embedded` on the staged add-ons. The fixtures exist only in the test images, never in a release.

**Commands for scripts.** `test/shelltest/release_cmds_test.go` adds four testscript commands. They are compiled only into the test binary.

| Command | What it does |
| --- | --- |
| `serve DIR [VAR]` | Serves `DIR` over HTTP on a `127.0.0.1` port and sets `VAR` (default `MIRROR`) to its address. Each request path is added to `$WORK/serve.log`, so a script can prove that nothing was downloaded. The lanes have no network, and loopback is all it needs. |
| `corrupt FILE` | Flips the bits of the middle byte, so the size stays the same and the sha256 no longer matches. |
| `mkrelease [-protocol N] DIR VERSION` | Writes `checksums.txt` and `manifest.json` for a hand-made release folder. |
| `tarball DIR OUT` | Packs the files in `DIR` into a `.tar.gz`, for `--from FILE`. |

These scripts cover the installer commands:

| Script | What it proves |
| --- | --- |
| `install_tracer` | A release-style core installs itself and the embedded repo add-on, records both and enables the add-on, with no network. |
| `release_fixture` | The fixture releases are complete, and `serve`, `corrupt`, `mkrelease` and `tarball` work. |
| `install_basic` | A first install without a terminal installs only the core. `--addons` places add-ons, `--prefix` puts everything under one folder, and a symlink at the core's path is replaced, never followed. |
| `install_upgrade` | A newer core upgrades in place and keeps config and data byte for byte, the same core repairs, and an older one is a downgrade that needs a terminal or `--yes`. |
| `install_hook` | The hook is offered for the installed core, never for the copy the install runs from. `--yes` writes it, `--no-hook` skips it and `--shell` picks the shells. |
| `addons_list` | One row per add-on with installed, enabled, version and source, without running a disabled add-on or using the network. |
| `addons_install` | An add-on at the core's version comes from the embedded copy with no request. `name@version` comes verified from a mirror, a folder or a `.tar.gz`. A damaged download and an unsupported protocol are refused. |
| `addons_uninstall` | The add-on is disabled and removed, and its data is kept. `--purge` needs `--yes` without a terminal. An add-on found only on `PATH` is never removed. |
| `uninstall_basic` | After an install that hooked all three shells, `uninstall --yes` leaves every rc file byte for byte as it was before the hook and removes the core, the add-on and the record. |
| `uninstall_purge` | `--purge --yes` deletes the config folder and the state except `backups/`, and a config folder that is `$HOME` is refused. |

These Go tests drive real shells and terminals in the lanes:

| Test | What it proves |
| --- | --- |
| `TestInstallSh` | `install.sh`, piped into the lane's `/bin/sh` (dash, or bash as `sh` in `min`), installs from a local mirror. Every refusal installs nothing and leaves no temporary folder. |
| `TestInstallShPipedTTY` | When the script is piped into `sh`, the questions still reach the terminal. |
| `TestInstallConcurrent` | Installer commands started at the same time in one home either both finish or one reports the lock, and `installed.yaml` stays valid. |
| `TestInstallArch` | The core and every add-on record the lane's CPU, and a download fetches only that CPU's files. |
| `TestInstallHookStartsShell` | After `install --addons repo --yes`, a new shell of every kind has the repo add-on's function. |
| `TestInstallTTY`, `TestInstallDowngradeTTY` | The first-install checklist, the guided enable and the hook question, and the y/N before a downgrade. |
| `TestAddonsInstallPickTTY`, `TestAddonsPurgeTTY` | The picker of a bare `addons install`, and the y/N before `--purge` deletes files. |
| `TestUninstallTTY` | `uninstall` asks y/N on a terminal. |
| `TestUninstallWrapFallsThrough` | In live bash, zsh and fish, after `uninstall --yes` removed the core, `rbt` still runs the original rbt, and so does the escape hatch `rbt-ordinary`. |

The busybox and root cases run as one-shots, see [Install one-shots](#install-one-shots). To run only the installer scripts in one lane:

```
make test-docker LANES=latest SHELLTEST_RUN='^TestScript$$/^(install|addons_install|addons_list|addons_uninstall|uninstall|release_fixture)'
```

### Shell-name lists and the drift gate

The builtin and reserved-word lists in `internal/dialect/shellnames` come from the real shells. `make gen-shell-names` builds every lane and runs `TestDumpShellNames` there with `MW_DUMP_NAMES=1`. It pipes the output into `tools/shellnames-gen`, which refuses to write anything unless it saw all 18 lists. Run it on purpose and commit the result. `TestShellNamesDrift` is the read-only check that fails a lane whose shells no longer match the committed lists.

### Latency

`latency_test.go` runs `init` 20 times per shell and logs the median. A median above 20 ms is flagged in the log but never fails the run, because the startup time budget is planned for later.

`TestCompleteLatency` times Tab on a large registry. It is the median of 15 runs of the `__complete-fn repo jump` call that a shell stub makes, with the repo add-on enabled, 200 profiles and a warm manifest cache. It logs the median and the slowest run for each lane and fails only when the median is above 500 ms, the completion deadline. Past that deadline the add-on call is cut off and the shell is given nothing, so Tab would silently stop working.
