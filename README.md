# my-workspace

A small workspace helper for day-to-day work in Linux terminals. Type one short
command you choose, and your shell lands in the right state: the right repository
checkout, the right ReviewBoard profile and the right Kubernetes cluster.

```sh
rj prod 7.2        # cd to the checkout of project "prod", version 7.2
rbt post           # post a review, with your profile's options filled in
kc dev-us          # this terminal's kubectl now talks to cluster dev-us
```

A small Go core hooks into your shell (bash, zsh or fish) and defines shell
functions whose names you pick. The features ship as add-ons, which start
switched off. Your original `rbt` and `kubectl` stay reachable, and every function
name can be changed.

> **Status:** 0.x. It works and is tested, but commands and file formats may still
> change before 1.0.0. Linux only (amd64 and arm64).

## Install

```sh
curl -fsSL https://github.com/fedele7008/my-workspace/releases/latest/download/install.sh | sh -s -- --addons repo,rbt,kube
```

You may name fewer, such as `--addons repo`. The rbt add-on needs RBTools (`rbt`)
and the kube add-on needs `kubectl` on your `PATH`.

`wget -qO- … | sh -s -- …` works too. The installer checks every download against
the release's `checksums.txt`, puts the core in `~/.local/bin` and the add-ons in
`~/.local/lib/my-workspace/addons`, and asks before it turns anything on or edits
your shell startup file. To review the script first, download it, read it, then
run it.

Then add the hook to your shell, if the installer didn't do it for you:

```sh
eval "$(my-workspace init bash)"    # ~/.bashrc
eval "$(my-workspace init zsh)"     # ~/.zshrc
my-workspace init fish | source     # ~/.config/fish/config.fish
```

There's more in the install guide: offline installs (`install --from DIR`),
picking add-ons, upgrading and uninstalling.

## Add-ons

| Add-on | Gives you | Example |
|---|---|---|
| `repo` | Repository profiles and jumps: clone or register checkouts, then `cd` to one by project and version, with a fuzzy picker when the name is ambiguous | `repo clone ssh://git@example.com/acme/prod.git 7.2`, then `rj prod 7.2` |
| `rbt` | A ReviewBoard (`rbt`) wrapper with per-repository profiles, review-request aliases, bug ID detection and pickers | `review profile add work --server https://rb.example.com`, then `rbt post` |
| `kube` | Kubernetes cluster switching for one terminal or all of them, the cluster in your prompt, and a production guard on `kubectl` that fails closed | `kube add prod-eu ~/kc/prod-eu.yaml`, then `kc prod-eu` |

Manage add-ons at any time after installing:

```sh
my-workspace addons list
my-workspace addons install kube
my-workspace addons enable repo --name jump=go2   # rename a function
my-workspace addons uninstall kube
my-workspace doctor                               # check the setup
```

The `rbt` add-on wraps your existing RBTools (0.6 or newer), so install RBTools
first. The `kube` add-on wraps your `kubectl` the same way, so install `kubectl`
first.

## Documentation

The user guide and developer guide are in English and Korean (한국어) under
[`docs/site`](docs/site/):

- [Getting started](docs/site/en/getting-started.html) · [시작하기](docs/site/ko/getting-started.html)
- [Install](docs/site/en/install.html) · [설치](docs/site/ko/install.html)
- [Configuration](docs/site/en/configuration.html) · [설정](docs/site/ko/configuration.html)
- [repo add-on](docs/site/en/addon-repo.html) · [rbt add-on](docs/site/en/addon-rbt.html) · [kube add-on](docs/site/en/addon-kube.html)
- [repo 애드온](docs/site/ko/addon-repo.html) · [rbt 애드온](docs/site/ko/addon-rbt.html) · [kube 애드온](docs/site/ko/addon-kube.html)
- [Troubleshooting](docs/site/en/troubleshooting.html) · [Glossary](docs/site/en/glossary.html)
- [Writing an add-on](docs/site/en/authoring.html)

GitHub shows these HTML files as source code. To read them as pages, clone the
repository and open `docs/site/index.html` (or `index.ko.html`) in a browser.

## Development

You need Go (see `go.mod`) and Docker. The integration and shell tests run only
inside Docker containers, never against your real shell setup.

```sh
make test                  # host unit tests
make test-docker           # bash, zsh and fish lanes in containers
make release-snapshot      # reproducible release build in Docker
sh docs/check-docs.sh      # docs gate (English and Korean stay in sync)
make docker-clean          # remove this project's Docker images and containers
```

Read [CONTRIBUTING.md](CONTRIBUTING.md) ([한국어](CONTRIBUTING.ko.md)) and the
[developer workflow](docs/dev/workflow.md) before sending changes.

## Versioning

Releases are tagged `v0.x.y` until the roadmap is complete. Then the project moves
to `1.0.0`. See the [releases page](https://github.com/fedele7008/my-workspace/releases).

## License

[MIT](LICENSE) © 2026 John Yoon
