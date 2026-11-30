# Workflow

> 한국어: [workflow.md](ko/workflow.md)

This page shows how work gets done in this repository: planned in small steps, checked before each commit, and documented after every phase. Read it before your first commit. The docs steps matter whenever you change something a user can see.

## How work is planned

The project ships in six phases, listed in the roadmap. Each phase is a vertical slice that leaves the user with something usable. Work follows the GSD workflow, a plan, execute and verify routine:

- A **phase** is broken into numbered **plans**. Each plan runs task by task, and every task ends in its own atomic commit.
- A plan finishes with a summary of what changed and where the work had to depart from the plan. Small fixes and ad-hoc changes run as **quick tasks** with the same commit discipline.
- A phase ends with a check against its success criteria and a walk-through by a person who accepts it.
- The planning notes stay on the maintainer's machine and are never committed. The code and the documentation must stand on their own.

## Before you commit

These four checks catch most problems before a reviewer does. The shell tests run in Docker lanes: Docker images with pinned versions of bash, zsh and fish.

1. `go vet ./...` and `make test` pass on the host.
2. Run the Docker lanes that cover what you touched: `make test-docker LANES=latest SHELLTEST_RUN=TestName` while iterating, then the full `make test-docker` for anything that affects shells, `init` or the protocol. See the [testing guide](testing.md).
3. For documentation changes, `sh docs/check-docs.sh` prints `docs check: OK`.
4. Stage the files for this task by name, check `git diff --cached --name-only`, and commit with a `type(scope): summary` message.

## Refreshing the docs after each phase

The user guide describes only what has shipped, and it describes it from the code, not from plans. Every docs change lands in English and Korean in the same commit. After each phase, work through these steps in order.

### Gather the facts from the code

Read the code at HEAD for everything the phase added. Then run the new commands in a throwaway environment: a temporary `HOME`, and temporary `MW_CONFIG_DIR`, `MW_STATE_DIR`, `MW_CACHE_DIR` and `MW_ADDON_DIR`. Never use your real [rc file](../site/en/glossary.html#rc-file), kubeconfig or repositories.

Copy command lines, flags, key names, environment variables, exit codes and message text from the code or from real output. Never write them from memory or from a plan.

### Update the English pages

1. **Status page** (`docs/site/en/status.html`): update the base commit and date and the phase's row, and move the phase out of "planned".
2. **A page per new [add-on](../site/en/glossary.html#add-on)**: `docs/site/en/addon-NAME.html`, modeled on the repo add-on page. Add one entry to the menu of every page and one row to the status page.
3. **Shared pages** for every new key, message or protocol change: configuration, troubleshooting, authoring, and the overview's "what ships today" list.
4. **Developer guide** when the architecture, packages, protocol, tests or conventions changed. Edit the Markdown first (`CONTRIBUTING.md` and `docs/dev/*.md`). Then mirror it into the site page with identical `h1` to `h3` headings in the same order.

### Write the Korean twin

Every English change gets a Korean twin with the same ids and identical code blocks and code spans. Take the Korean terms from `docs/site/ko/glossary.html`. The Korean contributor files are `CONTRIBUTING.ko.md` and `docs/dev/ko/`, and their pages are in `docs/site/ko/`.

Write the Korean from the meaning, not sentence by sentence, in the polite informal register (해요체). Sentences end in `-요`, never in `-니다`. Headings, table cells and link labels stay short noun phrases.

### Write for a newcomer

Write every page for a developer who has never seen this project. Say what a page is for, and why it matters, before how. Introduce each project term once in plain words, and link it to the glossary on its first use on that page.

Keep sentences short, about 15 to 20 words and never over 30, and keep paragraphs under 80 words. Leave out internal IDs such as plan, decision and review numbers. Put edge cases and internals in a clearly marked section at the end of the page. Before you commit, run the style audit on the pages you changed.

### Check and look

Run `sh docs/check-docs.sh` and fix whatever it reports. Then open every changed page in a browser, in both languages, straight from disk. Look at a desktop width (about 1280 px) and a narrow one (about 390 px), in light and dark mode. [Checking in a browser](#checking-in-a-browser) lists what to look for.

## Releasing

A release is the set of files that users install from: the core for each CPU, the add-ons, and three small files that let the installer check them. This section is for the maintainer who builds and publishes one. Everything before [Publishing checklist](#publishing-checklist) runs on your machine and sends nothing anywhere.

### What a release contains

One release is one folder of nine files. The folder looks the same on GitHub, on an internal mirror and in a local snapshot.

| File | What it is |
| --- | --- |
| `my-workspace_linux_amd64`, `my-workspace_linux_arm64` | The core for each CPU. Each one carries the add-ons of its own CPU inside it, so a first install needs no network. |
| `my-workspace-repo_<version>_linux_<arch>`, `my-workspace-rbt_<version>_linux_<arch>` | The standalone add-ons, one file per add-on and CPU. `addons install name@version` downloads these. |
| `checksums.txt` | The sha256 of every core and add-on file. |
| `manifest.json` | The release version and protocol, the name, sha256 and size of every file, and for each add-on its version, protocol and oldest supported core (`min_core`). |
| `install.sh` | The POSIX sh script behind the one-command install. It checks the core's sha256 before it runs it. |

The example add-on is never part of a release. [Installing](architecture.md#installing) in the architecture guide describes how these files are built and how the installer reads them.

### Build a release locally

`make release-snapshot` builds a complete release in Docker and checks it:

```
make release-snapshot MW_VERSION=0.1.0
```

The build is hermetic. Only `go.mod`, `go.sum`, the `cmd`, `pkg`, `internal` and `tools` folders, `.goreleaser.yaml` and `.gitignore` are copied into the image. They go into a throwaway git repository with fixed dates. GoReleaser runs in snapshot mode only, because a real run needs a git remote. The GoReleaser image comes from `test/release/images.env`, pinned by digest.

After GoReleaser, `tools/release` places the two cores (`flatten`), writes `manifest.json` and `install.sh`, and copies exactly the nine files (`collect`). Then `test/release/check-dist.sh` checks the folder: the file set, every checksum, the ELF header and CPU of every binary (an arm64 build cannot pass as amd64), `sh -n` on `install.sh` and the top-level version in `manifest.json`. CI adds `--require-stamped`, which also fails when `install.sh` has an empty built-in address. A good release prints `check-dist: OK`.

The files land in `dist`. `RELEASE_DIST` picks another folder, which is deleted before each run, so it must be a relative path inside the checkout that is missing, empty or ignored by git. `make release-dist-check` refuses anything else, such as a folder with tracked files. A snapshot has no built-in download address. To stamp one, as CI does, pass `MW_DEFAULT_SOURCE` and `MW_LATEST_SOURCE`.

The same commit with the same `MW_VERSION` gives the same bytes. To prove it, build twice into two folders, the second time without the build cache, and compare. A second run from the cache would prove nothing.

```
make release-snapshot MW_VERSION=0.1.0 RELEASE_DIST=build/dist-a
make release-snapshot MW_VERSION=0.1.0 RELEASE_DIST=build/dist-b RELEASE_NO_CACHE=1
cmp build/dist-a/checksums.txt build/dist-b/checksums.txt
```

For a quick core on the host, `make build-embedded` needs neither Docker nor GoReleaser. It stages the add-ons for one CPU and builds `build/my-workspace_linux_<arch>` with them inside. `EMBED_ARCH` is `amd64` (the default) or `arm64`:

```
make build-embedded EMBED_ARCH=arm64 MW_VERSION=0.1.0
```

Copy that file into the sandbox or a lane and run its `install`. A plain `go build` core carries no add-ons, and its `install` refuses to place any. `make release-clean` removes `dist`, `build` and the staged files in `internal/embedded/assets`.

### Versions and tags

Every release has one version, written without a `v`, such as `0.1.0`. The core, each add-on and `manifest.json` all carry it.

- Releases stay at `0.x.y` until every phase of the roadmap has shipped. The release after that is `1.0.0`. Example versions in code, tests and docs use `0.x.y` too. Test-only versions such as `9.9.9-test` are fine.
- `MW_VERSION` sets the version of a local build. The default is `0.0.0-SNAPSHOT`, and the value may hold letters, digits, `.`, `+` and `-`.
- A git tag `vX.Y.Z`, such as `v0.1.0`, starts CI. The release version is the tag without its `v`, in GoReleaser and in the workflow alike. Tag `v0.1.0` therefore builds files such as `my-workspace-repo_0.1.0_linux_amd64`.
- Add-ons get their version at build time through `-X main.version`. `tools/release stage` refuses an add-on whose `__manifest` reports a different version.
- The installer compares versions with semantic-versioning rules (`install.Compare`). A string such as `dev` is unknown: never older and never newer.

### Bumping pinned tools

Every tool a release uses is pinned, so a release cannot change because someone published a new image or action. Bump a pin on purpose, in its own commit. Resolve the new value from the registry or the repository yourself, never from a web page or a chat.

**The GoReleaser image.** Its digest lives only in `test/release/images.env`. Resolve the digest of a tag and copy the top-level `Digest:` value:

```
docker buildx imagetools inspect goreleaser/goreleaser:v2.20.3
```

A new GoReleaser version changes three places together: the tag and digest in `images.env`, the `version:` of the goreleaser-action step in `.github/workflows/release.yml`, and the expected version in `tools/release/pins_test.go`. `TestImagesPinned` and `TestReleaseWorkflow` then prove the format, so `go test ./tools/release` fails on a tag without a digest. Read the GoReleaser release notes, then run `make release-snapshot` again.

**The action SHAs.** Each `uses:` line in `release.yml` names a 40-hex commit SHA, with the tag in a comment such as `# v7.0.1`. To bump one, ask the action's repository which commit the new tag points to:

```
git ls-remote --tags https://github.com/actions/checkout 'refs/tags/v7.0.1*'
```

When two lines come back, take the one that ends in `^{}`: an annotated tag points to a tag object, and that line is its commit. Put the SHA in `uses:` and the tag in the comment. `TestReleaseWorkflow` fails on anything but a 40-hex SHA. It also checks the trigger, the permissions, `--skip=publish` and `--draft`.

### What CI does

`.github/workflows/release.yml` runs only when a tag that starts with `v` is pushed. It never runs for a branch push or a pull request. It needs the GitHub repository and a pushed tag, and only the publishing checklist creates those. The job works in five steps:

1. It checks out the tagged commit without saving credentials, and sets up Go from `go.mod`.
2. It runs `go test ./...`.
3. It builds the cores with the same `.goreleaser.yaml` as the local build, with `release --clean --skip=publish`, so GoReleaser publishes nothing.
4. It runs `flatten`, `manifest`, `installsh` and `collect`, then `check-dist.sh --require-stamped`. The built-in addresses it stamps point at the repository's own releases: `releases/download/v{version}` and `releases/latest/download`.
5. It uploads the nine files to a draft release with `gh release create --draft --verify-tag`.

The workflow has no permissions by default, and the job gets only `contents: write`. A draft is visible only to people who can write to the repository. Nobody can install from it until a maintainer publishes it by hand.

### Publishing checklist

Publishing is outward-facing: it creates things that other people can see, and some of them cannot be taken back. **Every step marked "outward" needs the maintainer's explicit go-ahead at the moment you are about to do it.** A go-ahead for an earlier step, or for the whole list, does not cover the next one. Nothing in the Makefile or in the tools does these steps for you. The examples use version `0.1.0`, and `OWNER` stands for the GitHub account.

1. **Check the commit (local).** On the commit you want to release, `git status` is clean. `go vet ./...`, `make test`, the full `make test-docker` and `sh docs/check-docs.sh` pass, and `make release-snapshot MW_VERSION=0.1.0` prints `check-dist: OK`.
2. **Scan the whole history for secrets (local, before any push).** A push publishes every commit, not only the last one. Scan all of history with gitleaks, in a throwaway container that has no network and sees the checkout read-only. Pin the image by digest, as with GoReleaser, and remove it afterwards:

```
docker run --rm --network none -v "$PWD:/repo:ro" ghcr.io/gitleaks/gitleaks:<tag>@sha256:<digest> git --redact --verbose /repo
```

A clean history ends with `no leaks found` and exit 0. Look at every finding it reports. As a second net, search the history yourself, then check that the private planning folders never entered it. The last command must print nothing:

```
git log -p --all | grep -n -i -E 'passw(or)?d|secret|token|api[_-]?key|BEGIN [A-Z ]*PRIVATE KEY'
git log --all --name-only --format= | grep -E '^\.(planning|claude)/'
```

Code that handles tokens gives many hits, so read each one. A hit is fine only when it is code or an obviously fake test value, such as `fake-token-for-tests`. If you find a real secret, stop: push nothing, revoke the secret, and let the maintainer decide how to rewrite the history.

3. **Create the GitHub repository (outward, needs the maintainer's go-ahead).** The maintainer chooses the visibility at this moment, public or private. A private repository breaks the one-command install for everyone, as [Private repositories](#private-repositories) explains. Create it empty, with no README, licence or `.gitignore`. Leave out `--source` and `--push`, which would add the remote and push in the same step. For a public repository, write `--public` instead:

```
gh repo create OWNER/my-workspace --private
```

4. **Add the remote (needs the maintainer's go-ahead).** It points this checkout at the new repository:

```
git remote add origin git@github.com:OWNER/my-workspace.git
```

5. **Push the default branch (outward, needs the maintainer's go-ahead).** Only after step 2. This publishes every commit on it:

```
git push -u origin main
```

6. **Create and push the tag (outward, needs the maintainer's go-ahead).** Tag the commit you checked in step 1 and push only that tag, never `--tags`. The push starts the workflow:

```
git tag -a v0.1.0 -m "my-workspace 0.1.0"
git push origin v0.1.0
```

7. **Wait for the workflow.** Watch it with `gh run watch`. If it fails, nothing was released. Fix the problem in a new commit and release the next version, such as `v0.1.1`. Never move a tag that was pushed, because someone may already have fetched it.
8. **Review the draft (reads only).** Download the draft's files and check them as you checked the snapshot. Then install from that folder in the sandbox with `--from`, never on your own account, and read the draft's title and notes:

```
gh release download v0.1.0 --repo OWNER/my-workspace --dir ~/mw-review-0.1.0
sh test/release/check-dist.sh ~/mw-review-0.1.0 0.1.0
```

9. **Publish (outward, needs the maintainer's go-ahead).** From this moment, `releases/latest/download` serves this release to everyone who can see the repository:

```
gh release edit v0.1.0 --draft=false
```

10. **Replace the `OWNER` placeholder (outward when pushed, needs the maintainer's go-ahead).** The user guide writes `OWNER` where the GitHub account goes: on the install, getting-started and landing pages, in both languages. `grep -rl OWNER docs/site` lists them. Replace it with the real account, run `sh docs/check-docs.sh`, commit, and push only after a go-ahead.

### Setting up an internal mirror

Machines that reach only a company network install from an internal mirror. There is no mirror tool: a mirror is a copy of one release folder, with the same file names, on any https web server or shared folder those machines reach (plain http is refused, except for localhost). The user's side is in [Set up an internal mirror](../site/en/install.html#set-up-an-internal-mirror). These steps are the maintainer's side:

1. Download every file of the published release into a folder named after its version, and check it:

```
gh release download v0.1.0 --repo OWNER/my-workspace --dir ~/mirror/0.1.0
sh test/release/check-dist.sh ~/mirror/0.1.0 0.1.0
```

2. Copy the whole folder, unchanged, to the mirror, for example as `https://mirror.example.com/my-workspace/0.1.0/`. Never edit, rename or re-hash a file, and never mix the files of two releases in one folder.
3. Point the machines at it with `MW_INSTALL_SOURCE`, `core.install_source` or `--from`. A mirror that keeps several versions uses `{version}` in the address: `https://mirror.example.com/my-workspace/{version}`.
4. The `install.sh` on the mirror still has the public address built in. A one-command install from the mirror therefore always sets `MW_INSTALL_SOURCE`.

A folder can also travel as one file, for a machine with no shared folder at all. `--from` takes the archive directly:

```
tar -czf my-workspace-0.1.0.tar.gz -C ~/mirror/0.1.0 .
```

### Private repositories

In a private repository, every release file needs a GitHub login to download, the core and `install.sh` included. The installer never sends a login: it drops a name and password written in an address and has no token setting. So `curl ... | sh` and `addons install name@version` from GitHub do not work there.

Users of a private repository download the release with `gh release download` and install with `--from` and the folder, as [Private repositories](../site/en/install.html#private-repositories) in the install guide shows. An internal mirror without a login works as usual. Keep this in mind when the maintainer chooses the visibility in step 3 of the checklist.

## What the docs check enforces

`sh docs/check-docs.sh` prints one line per problem and exits 1, or prints `docs check: OK`. It keeps the two languages in sync, and it also checks the site on its own.

The sync checks:

- **Same pages.** `docs/site/en/` and `docs/site/ko/` both exist and hold the same page names.
- **Same structure.** For each page pair, the headings and ids are the same, with the same levels, in the same order.
- **Same code.** Every `<pre>` block is byte-identical in both languages, and so is the set of inline `<code>` spans.
- **Language switch.** Every language page has exactly one `a.lang-switch` link to the same page in the other language, and its `<html lang>` matches its folder.
- **Brand link.** The brand link of every language page goes to the landing in its own language: `../index.html` for English, `../index.ko.html` for Korean.
- **Same menu.** The menu links the same pages in the same order in both languages.
- **Real Korean.** Every paragraph on a Korean page contains Korean text, so an untranslated English paragraph does not slip through.
- **Markdown twins.** Every English Markdown file has a Korean twin and the reverse. Each pair has identical fenced blocks, the same `h1` to `h3` levels and the same backtick spans, and each file links its twin.

The landing checks cover the two project landing pages, `docs/site/index.html` (English) and `docs/site/index.ko.html` (Korean):

- **Both exist.** The pair is complete, with `<html lang="en">` and `<html lang="ko">`.
- **Switch.** Each has exactly one `a.lang-switch` link to the other, with the matching `hreflang`.
- **Own language only.** Each links its language's `index.html`, `getting-started.html` and `contributing.html`, and no page in the other language's folder.
- **Twins.** Both have the same section ids, identical `<pre>` blocks and the same inline code, and every Korean paragraph contains Korean text.

The other checks: links and `#fragments` resolve, and the Markdown mirror pages have the same `h1` to `h3` headings as their Markdown. Nothing is loaded from the network: no script, no web font. Only the two landings sit at the site root, every `MW_` name exists in the code, and there is no Go file under `docs/`.

## Page conventions

These rules keep every page readable offline and let the check script parse it.

- Plain HTML and one stylesheet, `docs/site/assets/style.css`. No JavaScript, no web fonts, nothing loaded from the network, and only relative links. The check fails otherwise.
- Each language has its own folder, `docs/site/en/` and `docs/site/ko/`, with the same page names in both. `docs/site/index.html` and `docs/site/index.ko.html` are the project landing pages, one per language.
- Every language page has a brand link to the landing in its language, followed by a language switch: an `a.lang-switch` link that opens the same page in the other language.
- The menu is the `<nav class="site-nav">` block. In each language it must be identical on every page, except for which link has `aria-current="page"`. Adding a page means adding its link to that block on every page of both languages.
- Every `h2` and `h3` has an `id`, and each heading element sits on one line so the mirror check can read it.
- In HTML pages, name source files as code text rather than linking them. In the Markdown, relative links to files must exist.
- Examples use generic values only: `~/work` paths, `example.com` hosts, and no real names, tokens or machine paths. Credentials appear only in their redacted `***@` form.
- Describe a later phase's feature only as a one-line "planned" row on the status page, never as available.

## Checking in a browser

The check script covers links, the menu, mirror parity and the network rule. A browser pass covers what only eyes can judge. For each changed page, in both languages, check that:

- it opens from `file://` with no console errors;
- there is no horizontal scroll at 390 px (long code lines scroll inside their block);
- the menu button opens and lists every page;
- links resolve and tables stay readable.
