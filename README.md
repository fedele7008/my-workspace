# my-workspace

A small workspace helper for day-to-day work in Linux terminals. Type one short
command you choose, and your shell lands in the right state: the right repository
checkout, the right ReviewBoard profile.

```sh
rj prod 7.2        # cd to the checkout of project "prod", version 7.2
rbt post           # post a review with your profile's server, groups and bug IDs filled in
```

A small Go core hooks into your shell (bash, zsh or fish) and defines shell
functions whose names you pick. The features ship as add-ons, which start
switched off. Your original `rbt` stays reachable, and every function name can be
changed.

> **Status:** 0.x. It works and is tested, but commands and file formats may still
> change before 1.0.0. Linux only (amd64 and arm64).

## Install

```sh
curl -fsSL https://github.com/fedele7008/my-workspace/releases/latest/download/install.sh | sh -s -- --addons repo
```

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

Manage add-ons at any time after installing:

```sh
my-workspace addons list
my-workspace addons install rbt
my-workspace addons enable repo --name jump=go2   # rename a function when enabling
my-workspace addons uninstall rbt
my-workspace doctor                               # check the shell hook, config and add-ons
```

The `rbt` add-on wraps your existing RBTools (0.6 or newer), so install RBTools first.

## Documentation

The user guide and developer guide are in English and Korean (한국어) under
[`docs/site`](docs/site/):

- [Getting started](docs/site/en/getting-started.html) · [시작하기](docs/site/ko/getting-started.html)
- [Install](docs/site/en/install.html) · [설치](docs/site/ko/install.html)
- [Configuration](docs/site/en/configuration.html) · [설정](docs/site/ko/configuration.html)
- [repo add-on](docs/site/en/addon-repo.html) · [rbt add-on](docs/site/en/addon-rbt.html)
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
