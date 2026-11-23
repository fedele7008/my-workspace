# Manual sandbox

A persistent Linux container for trying my-workspace by hand, the way a newcomer
would: build it, install it, configure it, and use it in bash, zsh or fish. It holds
only this repository's source, copied from your working tree (uncommitted changes
included, but without `.git` and other top-level dotfiles).

The network is on by default, so you can clone from GitHub. `SANDBOX_NET=0` gives an
offline sandbox, where a read-only module cache still builds everything. There are no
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
make sandbox SANDBOX_NET=0        # offline: no network at all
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

## Lifecycle

State persists across `make sandbox` sessions and container restarts.

- `make sandbox` starts or reuses the container and opens a shell. It warns when your
  source changed since the container was created, or when it was created with other
  `SANDBOX_NET` or `SANDBOX_SSH` values.
- `make sandbox-shell` opens another shell in the running sandbox.
- `make sandbox-reset` discards the container (and its home) and starts a fresh one built
  from the current source.
- `make sandbox-clean` removes the container and image of `SANDBOX_LANE`.
- `make docker-clean` removes all project images and containers and the `mw-builder`
  builder with its cache.

## Knobs

| Variable | Values | Meaning |
|---|---|---|
| `SANDBOX_LANE` | `latest` (default), `min` | Which distribution to use. |
| `SANDBOX_SHELL` | `bash` (default), `zsh`, `fish` | Which shell `make sandbox` opens. |
| `SANDBOX_NET` | `1` (default), `0` | `0` creates an offline container. Takes effect when the container is created; switch with `make sandbox-reset SANDBOX_NET=0`. |
| `SANDBOX_SSH` | `0` (default), `1` | `1` shares your SSH agent from Docker Desktop. Takes effect when the container is created; switch with `make sandbox-reset SANDBOX_SSH=1`. |
| `MW_BUILDER` | name, or empty | Project buildx builder (default `mw-builder`); empty means plain `docker build`. |
| `KEEP_IMAGES` | `1` | Test lanes only: keep the lane images a run built. |

## Disk

- Project builds use the dedicated builder `mw-builder`, so its cache can be removed
  alone: `docker buildx prune --builder mw-builder` for the cache only, or
  `make docker-clean` for everything.
- Cache that older runs left in the default builder cannot be separated per project.
  Pruning it is a global decision left to you.
- The `moby/buildkit` image that buildx pulled is shared tooling and is left in place.
