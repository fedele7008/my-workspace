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
