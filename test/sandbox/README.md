# Manual sandbox

A persistent Linux container for trying my-workspace by hand, the way a newcomer
would: build it, install it, configure it, and use it in bash, zsh or fish. It holds
only this repository's source, copied from your working tree (uncommitted changes
included, but without `.git` and other top-level dotfiles). There are no host mounts,
no network by default, all capabilities are dropped, and you work as the non-root
user `dev` (no sudo). Go 1.26 lives at `/usr/local/go` and a read-only module cache
makes builds work offline. `~/.local/bin` and `/usr/local/go/bin` are already on PATH.

This is for manual exploration. The automated test lanes are `make test-docker`.

## Start it

From the repo root on the host:

```sh
make sandbox                      # bash, Debian trixie: bash 5.2, zsh 5.9, fish 4.9.3
make sandbox SANDBOX_SHELL=zsh    # or SANDBOX_SHELL=fish
make sandbox SANDBOX_LANE=min     # Rocky Linux 8: bash 4.4.20, zsh 5.5.1, fish 3.3.1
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
  source changed since the container was created.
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
| `SANDBOX_NET` | `1` | Enable networking. Takes effect when the container is created; switch with `make sandbox-reset SANDBOX_NET=1`. |
| `MW_BUILDER` | name, or empty | Project buildx builder (default `mw-builder`); empty means plain `docker build`. |
| `KEEP_IMAGES` | `1` | Test lanes only: keep the lane images a run built. |

## Disk

- Project builds use the dedicated builder `mw-builder`, so its cache can be removed
  alone: `docker buildx prune --builder mw-builder` for the cache only, or
  `make docker-clean` for everything.
- Cache that older runs left in the default builder cannot be separated per project.
  Pruning it is a global decision left to you.
- The `moby/buildkit` image that buildx pulled is shared tooling and is left in place.
