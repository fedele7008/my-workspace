# Architecture

> 한국어: [architecture.md](ko/architecture.md)

my-workspace is one small core binary plus separate add-on executables. A child process cannot change its parent shell, so the shell functions the core generates apply the result themselves, in the live shell.

The round trip is: a generated function calls the core, the core calls an add-on, the add-on answers with typed directives, and the core validates and renders them for the user's shell.

This page describes the design as it is shipped through Phase 2: the core and the repo add-on. Source paths are named so you can read the code next to the text. For package-by-package detail see the [package map](packages.md), for the protocol contract see [Add-on protocol and SDK](addon-protocol.md) and [Add-on authoring](../site/en/authoring.html), and for how all of this is tested see [Testing](testing.md). Conventions and the contribution workflow are in [Conventions](conventions.md) and [Workflow](workflow.md). New to a term? The [glossary](../site/en/glossary.html) defines it in plain words.

## Components

### The core binary

`my-workspace` (entry point `cmd/my-workspace`, command tree in `internal/cli`) is a static Go binary. Its public commands are `init`, `config init`, `addons`, `version` and cobra's `completion`. Three hidden commands are called by generated functions and add-ons, never typed by hand: `run`, `query` and `pick`.

The core loads configuration, finds and handshakes add-ons, generates the init script, validates directives, brokers capability queries between add-ons and draws the picker. It does not change shell state itself.

### Add-on executables

An add-on is any executable named `my-workspace-NAME` that speaks protocol 1. It is found in the add-on directory first and then on `PATH`, and it runs only when `config.yaml` enables it. Two ship in this repository: `my-workspace-repo` (the repo profiles add-on) and `my-workspace-example` (a bookmark jumper that doubles as the protocol conformance fixture).

Add-ons never write shell code. They append typed JSON directives (`cd`, `export`, `unset`, `path_prepend`, `path_remove`) and the core renders them. That keeps shell quoting in one audited place and keeps add-on authors shell-agnostic.

### The generated shell functions

`eval "$(my-workspace init bash)"` (or `zsh`, or `my-workspace init fish | source` for fish) defines one entry function named by `core.entry_name` (default `mw`) and one function per add-on command, each under the name the user chose. The entry function only forwards to the core, so `mw addons` and `mw version` work. The add-on functions are rendered from the per-shell templates in `internal/dialect/templates` and carry the absolute path of the core binary.

## Shell start

`my-workspace init <shell>` runs on every new shell. It is built to never break the shell:

1. It resolves the config, state, cache and add-on directories (`internal/paths`). `MW_CONFIG_DIR`, `MW_STATE_DIR`, `MW_CACHE_DIR` and `MW_ADDON_DIR` override the XDG defaults, and an empty value counts as unset.
2. It reads `config.yaml` through a guard that follows symlinks but requires a regular file owned by the current user and at most 1 MiB. A missing, empty or comment-only file means the built-in defaults.
3. If the file does not parse, has a duplicate key, a wrong type, a bad duration or a newer schema, init replays the last good init script saved in the cache, or registers the entry function alone when there is none.
4. For each enabled add-on, in name order, it finds the executable and reads the manifest. The manifest comes from a cache keyed by path, size, modification time, inode and protocol, or from a `__manifest` handshake that runs in its own process group under the `core.addon_timeout` deadline (default 2 seconds) with stdin closed, stderr discarded and stdout capped at 64 KiB. If the manifest asks for it (`init.emit`), init also calls `__init --shell <shell>` under the same limits.
5. It decides the function names. Every claim (the entry name and each add-on command) is collected, a name claimed twice is dropped for every claimant, and each remaining name must pass the charset rule, the reserved internal names, the shell's builtins and reserved words, and the words the generated code itself uses.
6. It renders the entry function, one function per add-on command and any init directives. Init directives are validated in the init context, which rejects `cd` and `path_remove`.
7. When `config.yaml` parsed and every enabled add-on loaded, it saves the script as the last good snapshot for that shell.

Every problem becomes one warning line on stderr, with control characters removed, and stdout carries only the script. `MW_DISABLE` set to anything other than empty or `0` makes init print nothing at all. A panic while generating is recovered into the entry function alone plus one line naming the internal error.

## Running a command

When the user types an add-on command, the generated function does this:

1. It creates a temporary file with `mktemp` in `$XDG_RUNTIME_DIR`, `$TMPDIR` or `/tmp` (the first writable one) and gives up with a message when that fails.
2. It runs `my-workspace run <addon> <command-id> -- args` with `MW_DIRECTIVE_FILE` pointing at that file and `MW_SHELL` naming the shell.
3. `run` loads the config (falling back to the last good config when the file is broken), checks that the add-on is enabled, finds the executable, and creates its own private directive file for the add-on in the same directory.
4. It starts the add-on with the user's terminal attached, the whole environment minus `MW_DIRECTIVE_FILE`, and the `MW_*` protocol variables. There is deliberately no timeout, because the user is present and Ctrl-C must reach the add-on.
5. The add-on appends one JSON directive per line to the file named by `MW_DIRECTIVES`.
6. After the add-on exits, `run` parses that file (at most 1 MiB and 1000 lines, unknown fields rejected), validates the whole batch, renders it for the shell and writes the text into the function's temporary file. The shell file must be a regular file owned by the caller and still empty, and it is opened without following symlinks.
7. The function sources that file if it is not empty, removes it, and returns the status.

Validation is all or nothing: one bad directive rejects the batch and nothing is applied. The add-on's own non-zero exit code always wins. Otherwise `run` exits 65 when directives were rejected, 70 when the directive file could not be written, 78 when the config is unusable and 127 when the add-on is not enabled or not found.

| Exit code | Meaning |
| --- | --- |
| the add-on's own | Always wins when non-zero. |
| `65` | The add-on exited 0 but its directives were rejected. |
| `70` | The directive channel or the shell's file could not be written. |
| `78` | `config.yaml` is unusable and no last good config exists. |
| `127` | The add-on is not enabled or its executable was not found. |

## Capability queries

An add-on never reads or runs another add-on. It asks the core with `my-workspace query <provider>.<capability>` and a JSON request on stdin. The core checks that the provider is enabled and lists the capability in its manifest `provides`, then calls `__query <capability>` with the same limits as other protocol calls (the answer is capped at 64 KiB) and `MW_QUERY_DEPTH=1`. A query made while that variable is set is refused, so queries cannot chain. Exit codes are 2 for a usage problem, 69 when the provider failed, 78 for an unusable config and 127 when the provider is unavailable. The one capability today is `repo.resolve`, which maps an absolute path to the registered repo profile that contains it.

## The picker

`my-workspace pick` reads a JSON request on stdin (at most 4 MiB, 10000 items, 8 columns) and draws a fuzzy picker on `/dev/tty`, never on stdout, because a shell function may be capturing stdout. The picker renders inline without the alternate screen and erases itself when it ends. The chosen item comes back as `{"id": "..."}` on stdout. Esc and Ctrl-C exit 130. When there is no controlling terminal the candidates that match the query are listed as plain columns on stderr and the exit code is 75. Every drawn string has control characters stripped first.

## State and cache files

| File | Directory | Purpose |
| --- | --- | --- |
| `config.yaml` | config | The core's configuration. `config init` creates a starter file and never overwrites an existing one. |
| `<addon>.yaml` | config | An add-on's own data; its path is `MW_ADDON_CONFIG`. The repo add-on keeps `repo.yaml` here. |
| `.repo.yaml.lock` | config | Lock file taken around every write of `repo.yaml`. |
| `repo/recent.json` | state | When each repo profile was last used, for ordering (with its own `.recent.json.lock`). |
| `init-last-good-<shell>.json` | cache | The last good init script and effective config for one shell. |
| `manifests/<name>.json` | cache | The cached manifest or deterministic failure of one add-on executable. |

Only regenerable data lives in the cache directory.

## Safety principles

- Shell code is generated in one place (`internal/dialect`). Names and values reach a shell only through its quoting functions, and a user-chosen function name is checked again right before it is spliced into code.
- Add-ons are opt-in and are never executed unless enabled. Discovery only reads directory entries and file modes.
- The shell never breaks: configuration problems degrade to warnings, a last good replay or the entry function alone.
- stdout is the data channel and stderr is for humans. Init prints only the script on stdout, and add-on progress goes to stderr.
- Everything printed from files the user might have pasted from elsewhere is stripped of control characters, and credentials in remote URLs are shown redacted.
- Protocol calls are bounded in time, size and input. The interactive `run` is the one deliberate exception, bounded by its directive file caps instead.
- User files are read through guards: regular file, owned by the user, size capped. Writes are atomic or locked.
