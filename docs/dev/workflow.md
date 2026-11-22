# Workflow

> 한국어: [workflow.md](ko/workflow.md)

How work gets done in this repository: planned in small units, verified before each commit, and documented after every phase.

## How work is planned

The project is built in six vertical phases listed in the roadmap, each leaving the user with something usable. Work follows the GSD workflow:

- A **phase** is broken into numbered **plans**. Each plan is executed task by task, and every task ends in its own atomic commit.
- A plan finishes with a summary of what changed and which deviations were needed. Small fixes and ad-hoc changes run as **quick tasks** with the same commit discipline.
- A phase ends with a verification pass against its success criteria and a human acceptance walk-through.
- The planning files live in `.planning/` and stay local. They are not committed, so the code and the documentation must stand on their own.

## Before you commit

1. `go vet ./...` and `make test` pass on the host.
2. Run the Docker lanes that cover what you touched: `make test-docker LANES=latest SHELLTEST_RUN=TestName` while iterating, then the full `make test-docker` for anything that affects shells, `init` or the protocol. See the testing guide.
3. For documentation changes, `sh docs/check-docs.sh` prints `docs check: OK`.
4. Stage the files for this task by name, check `git diff --cached --name-only`, and commit with a `type(scope): summary` message.

## Refreshing the docs after each phase

The user guide describes only what is shipped, and it describes it from the code, not from plans. Every docs change lands in English and in Korean, in the same commit. After each phase, in this order:

1. **Read the code at HEAD** for everything the phase added, and run the new commands in a throwaway environment: temporary `HOME`, temporary `MW_CONFIG_DIR`, `MW_STATE_DIR`, `MW_CACHE_DIR` and `MW_ADDON_DIR`, never your real rc file, kubeconfig or repositories. Copy command lines, flags, key names, environment variables, exit codes and message text from the code or the real output.
2. **Update the status page** (`docs/site/en/status.html`): the base commit and date, the phase's row, and move the phase out of "planned".
3. **Add one page per new add-on**: `docs/site/en/addon-NAME.html`, modelled on the repo add-on page, with one new entry in the menu of every page and one row on the status page.
4. **Update the shared pages** for every new key, message or protocol change: configuration, troubleshooting, authoring, and the overview's "what ships today" list.
5. **Update the developer guide** when architecture, packages, the protocol, the tests or the conventions changed. Edit the Markdown first (`CONTRIBUTING.md` and `docs/dev/*.md`), then mirror it into the site page with identical `h1` to `h3` headings in the same order.
6. **Write the Korean twin** of every English change: the same ids, identical code blocks and code spans, and Korean terms taken from `docs/site/ko/glossary.html`. The Korean contributor files are `CONTRIBUTING.ko.md` and `docs/dev/ko/`, and their pages are in `docs/site/ko/`.
7. **Run `sh docs/check-docs.sh`** and fix whatever it reports.
8. **Look at every changed page in a browser**, in both languages, opened straight from disk, at a desktop width (about 1440 px) and a narrow one (about 390 px), in light and dark mode.

### Page conventions

- Plain HTML and one stylesheet, `docs/site/assets/style.css`. No JavaScript, no web fonts, nothing loaded from the network, and only relative links. The check fails otherwise.
- Each language has its own folder, `docs/site/en/` and `docs/site/ko/`, with the same page names in both. `docs/site/index.html` is the language chooser.
- Every language page has a language switch, an `a.lang-switch` link right after the brand link. It opens the same page in the other language.
- The menu is the `<nav class="site-nav">` block. In each language it must be identical on every page except which link has `aria-current="page"`. Adding a page means adding its link to that block on every page of both languages.
- Every `h2` and `h3` has an `id`, and each heading element sits on one line so the mirror check can read it.
- In HTML pages, name source files as code text rather than linking them. In the Markdown, relative links to files must exist.
- Examples use generic values only: `~/work` paths, `example.com` hosts, and no real names, tokens or machine paths. Credentials appear only in their redacted `***@` form.
- Describe a later phase's feature only as a one-line "planned" row on the status page, never as available.

### Checking in a browser

For each changed page, in both languages: it opens from `file://` with no console errors; there is no horizontal scroll at 390 px (long code lines scroll inside their block); the menu button opens and lists every page; links resolve; tables stay readable. The check script covers links, the menu, mirror parity and the network rule, and the browser pass covers what only eyes can judge.
