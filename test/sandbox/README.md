# Manual sandbox

A persistent Linux container for trying my-workspace by hand, the way a newcomer
would: build it, install it, configure it, and use it in bash, zsh or fish. It holds
only this repository's source, copied from your working tree (uncommitted changes
included, but without `.git` and other top-level dotfiles).

The network is on by default, so you can clone from GitHub. `SANDBOX_NET=0` gives an
offline sandbox with only the private network of the local Review Board (no internet),
where a read-only module cache still builds everything. The real RBTools (0.6.3 by default)
is installed as `/usr/local/bin/rbt`; see "Try the rbt wrapper against a local Review Board". There are no
host mounts unless you ask for your SSH agent with `SANDBOX_SSH=1`. All capabilities are
dropped and you work as the non-root user `dev` (no sudo). Go 1.26 lives at
`/usr/local/go`, and `~/.local/bin` and `/usr/local/go/bin` are already on PATH.

This is for manual exploration. The automated test lanes are `make test-docker`.

## Start it

From the repo root on the host:

```sh
make sandbox                      # bash, Debian trixie: bash 5.2, zsh 5.9, fish 4.9.3
make sandbox SANDBOX_SHELL=zsh    # or SANDBOX_SHELL=fish
make sandbox SANDBOX_LANE=min     # Rocky Linux 8: bash 4.4.20, zsh 5.5.1, fish 3.3.1
make sandbox SANDBOX_NET=0        # offline: only the private Review Board network, no internet
make sandbox SANDBOX_SSH=1        # share your SSH agent (Docker Desktop only)
```

The shell is a normal interactive, non-login shell, like a terminal emulator starts.

## Build and install

Inside the sandbox:

```sh
cd ~/my-workspace
CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...
mkdir -p ~/.local/bin ~/.local/lib/my-workspace/addons
install -m 0755 bin/my-workspace ~/.local/bin/
install -m 0755 bin/my-workspace-repo ~/.local/lib/my-workspace/addons/
```

On a real machine you add `~/.local/bin` to PATH yourself; the sandbox already has it.

## Configure

```sh
my-workspace config init
```

It prints the path of the starter file (`~/.config/my-workspace/config.yaml`). Edit it
with `vim` or `nano` and replace the line `addons: {}` with:

```yaml
addons:
  repo:
    enabled: true
```

## Hook into your shell

Add the line for each shell you want to try:

```sh
echo 'eval "$(my-workspace init bash)"' >> ~/.bashrc

echo 'eval "$(my-workspace init zsh)"' >> ~/.zshrc

mkdir -p ~/.config/fish
echo 'my-workspace init fish | source' >> ~/.config/fish/config.fish
```

Start a fresh shell that reads it: `exec bash`, `exec zsh` or `exec fish`, or run
`make sandbox-shell SANDBOX_SHELL=zsh` from another host terminal. Then check:

```sh
mw version
mw addons
repo help
```

## Clone from GitHub

HTTPS URLs work as they are:

```sh
repo clone https://github.com/OWNER/REPO.git 1.0
```

For an SSH URL such as `git@github.com:OWNER/REPO.git`, the sandbox needs your SSH agent.
First check on your Mac that the agent holds a key:

```sh
ssh-add -l
```

Then recreate the sandbox with forwarding on. Inside it, `ssh-add -l` lists the same key,
and the clone works:

```sh
make sandbox-reset SANDBOX_SSH=1
repo clone git@github.com:OWNER/REPO.git 1.0
```

GitHub's published host keys are preinstalled in `/etc/ssh/ssh_known_hosts`, so the first
connection to github.com asks nothing. Other hosts still ask as usual.

A note on safety:

- While forwarding is on, programs in the sandbox can ask your agent to sign, but they
  cannot read or copy your keys.
- Docker Desktop's socket belongs to root with mode 0660. So `SANDBOX_SSH=1` also gives
  the container the root group (gid 0). `dev` keeps uid 1000 and gets no capabilities.
- The feature needs Docker Desktop, which provides `/run/host-services/ssh-auth.sock`.

## Tools

Besides bash, zsh, fish, tmux and vim, the sandbox has everyday tools: `ssh`, `rg`, `fd`,
`jq`, `tree`, `htop`, `dig`, `ip`, `ping`, `strace`, `lsof`, `rsync`, `wget`, `zip` and
`unzip`. Man pages and bash completion work too.

`locate` uses an index built with the image, so it does not know files you create later.

## Try it offline with a local demo repository

```sh
git config --global user.name dev
git config --global user.email dev@example.invalid
git init -q ~/src/demo
git -C ~/src/demo commit -q --allow-empty -m init
git -C ~/src/demo branch 1.2
git -C ~/src/demo branch 1.3

repo clone ~/src/demo 1.2
repo clone ~/src/demo 1.3
cd ~
rj demo 1.2
pwd
repo ls
rj demo
```

`rj demo 1.2` jumps to `~/work/demo-1.2`. `rj demo` matches two profiles and opens the
picker. tmux is available if you want to try several shells side by side.

## Try the rbt wrapper against a local Review Board

The sandbox carries the real RBTools, and `make rb-up` starts a throwaway Review Board 8.1
with two demo git repositories on your machine (the first start pulls four images and is
slow). From the repo root on the host:

```sh
make rb-up       # start and seed it; prints URLs, logins and the seeded review requests
make sandbox     # joins the private network mw-rb-net by itself
```

The sandbox reaches it at `http://reviewboard.test/` (second name `http://rb2.test/`) and the
demo repositories at `git://git.test/demo-core.git` and `git://git.test/demo-tools.git`, both
with the branches `master` and `with-rc`. On your Mac the web page is
`http://127.0.0.1:18088/`. The logins `admin/admin`, `dev/dev` and `alice/alice` are
throwaway. Inside the sandbox, build and install with the rbt add-on too:

```sh
cd ~/my-workspace
CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...
install -m 0755 bin/my-workspace-repo bin/my-workspace-rbt ~/.local/lib/my-workspace/addons/
my-workspace addons enable repo --yes    # after config init and the hook, as above
my-workspace addons enable rbt           # answer y; then exec bash -i
```

Then clone exactly the address the summary prints, add a profile, link it and post:

```sh
git config --global user.name dev
git config --global user.email dev@example.invalid
repo clone git://git.test/demo-core.git master
review profile add local --server http://reviewboard.test --target-groups core --publish
cd ~/work/demo-core-master
review link local
echo '# change 1' >> hello.py && git commit -qam 'change 1'
rbt post                                  # log in as dev / dev at rbt's own prompts
```

`rbt post` offers to save the review request under an alias. After another commit,
`review update ALIAS` posts again. Commit something new before every post: the same commit
twice gives `HTTP 409`. "No terminal" for the wrapper means no `/dev/tty`, so to see the
no-terminal hint start the command with `setsid -w`; redirecting the three streams is not
enough. The contributor guide (`docs/dev/testing.md`) has the details.

- `make rb-down` stops the Review Board and keeps its data; `make rb-up` brings it back.
- `make rb-clean` removes it with its data, the private network and the four pulled images.
- `make rb-smoke` is an opt-in end-to-end check (needs the network, never part of
  `make test-docker`). Variables: `RB_PORT` (18088), `RB_WAIT` (240 seconds) and the four
  pinned images in `test/rb/images.env`.

## Lifecycle

State persists across `make sandbox` sessions and container restarts.

- `make sandbox` starts or reuses the container and opens a shell. It warns when your
  source changed since the container was created, or when it was created with other
  `SANDBOX_NET` or `SANDBOX_SSH` values.
- `make sandbox-shell` opens another shell in the running sandbox.
- `make sandbox-reset` discards the container (and its home) and starts a fresh one built
  from the current source.
- `make sandbox-clean` removes the container and image of `SANDBOX_LANE`.
- `make docker-clean` removes all project images and containers, the local Review Board's
  volumes and networks and its four pinned images (never forced), and the `mw-builder`
  builder with its cache.

## Knobs

| Variable | Values | Meaning |
|---|---|---|
| `SANDBOX_LANE` | `latest` (default), `min` | Which distribution to use. |
| `SANDBOX_SHELL` | `bash` (default), `zsh`, `fish` | Which shell `make sandbox` opens. |
| `SANDBOX_NET` | `1` (default), `0` | `0` creates a container with only the private Review Board network (no internet). Takes effect when the container is created; switch with `make sandbox-reset SANDBOX_NET=0`. |
| `SANDBOX_SSH` | `0` (default), `1` | `1` shares your SSH agent from Docker Desktop. Takes effect when the container is created; switch with `make sandbox-reset SANDBOX_SSH=1`. |
| `SANDBOX_RBTOOLS` | `0.6`, `0.6.0`, `0.6.1`, `0.6.2`, `0.6.3` (default) | The real RBTools release in the image. Takes effect when the image is built; switch with `make sandbox-reset SANDBOX_RBTOOLS=0.6`. |
| `MW_BUILDER` | name, or empty | Project buildx builder (default `mw-builder`); empty means plain `docker build`. |
| `KEEP_IMAGES` | `1` | Test lanes only: keep the lane images a run built. |

## Disk

- Project builds use the dedicated builder `mw-builder`, so its cache can be removed
  alone: `docker buildx prune --builder mw-builder` for the cache only, or
  `make docker-clean` for everything.
- Cache that older runs left in the default builder cannot be separated per project.
  Pruning it is a global decision left to you.
- The `moby/buildkit` image that buildx pulled is shared tooling and is left in place.
