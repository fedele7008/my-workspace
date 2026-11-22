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

Typing filters, Up/Ctrl-P and Down/Ctrl-N move, Enter and Ctrl-J select, Esc and Ctrl-C cancel, and Ctrl-K is unbound. Ctrl-J selects because an Enter typed while the terminal is still cooked with ICRNL arrives as LF (zsh's line editor keeps ICRNL on at the prompt), and a type-ahead Enter must jump instead of moving the cursor.

Ctrl-Z is an explicit no-op in `internal/picker` `key()`: raw mode delivers it as a key, returning `tea.Suspend` would stop core `run`, the add-on and the picker together (one process group, the shell's job), and the generated shell function cannot apply the jump afterwards (bash and fish continue the function when its command stops and remove the directive file, zsh runs the remainder in a subshell).

Every repo add-on form ignores Ctrl-Z for the same reason, in both of huh's modes. A full-screen form (raw mode) drops the key with a Bubble Tea message filter (`formFilter` in `internal/repoaddon/form.go`). A line-mode form (`TERM=dumb`) runs on a cooked terminal with ISIG on, where Ctrl-Z would be the kernel's suspend signal for the whole job, so while it is open the add-on switches the terminal's suspend character (`VSUSP`) off, drops the 0x1a byte from the lines it reads, and puts the saved character back first on every way out: submit, an error, end of input, Ctrl-C (cancel, exit 130), a panic in the form (recovered on the form's goroutine and raised again in `runForm` after the restore), and the quit key (`Ctrl-\`, SIGQUIT), SIGTERM or SIGHUP (restore, then exit 128 plus the signal number) (`internal/repoaddon/suspend_linux.go` and `runForm` in `form.go`). The add-on starts catching those signals before it switches the character off, so no signal can find it off with nothing to put it back.

Core `run` keeps waiting for the add-on on all of them. Ctrl-C and the quit key reach the whole foreground process group, so core does not pass its own copy on, and core passes a SIGTERM or SIGHUP on to the add-on (as `repo clone` does for git), so the add-on restores the terminal before the shell takes it back (`internal/cli/run.go`). The first SIGTERM, SIGHUP, SIGINT or SIGQUIT core receives starts a bound: after at most 10 seconds (`addonKillGrace`) core sends SIGKILL to an add-on that is still running and returns 128 plus that first signal's number, so an add-on that ignores the request, Ctrl-C included, cannot hold the shell. A SIGINT or SIGQUIT sent to core alone (for example `kill -INT`) cannot be told apart from the terminal's copy, because core and the add-on share a process group, so it is not passed on and ends the add-on only through that kill at the bound. A SIGKILL cannot be caught, so the add-on cannot restore the terminal after it. Core therefore snapshots the settings of its controlling terminal (`/dev/tty`, `internal/cli/tty_linux.go`) before it starts the add-on and puts them back when the add-on ended by a signal, core's own SIGKILL included; a normal exit is left alone, and with no controlling terminal, or when core is not in the terminal's foreground process group, nothing is touched. Only when core itself is killed outright does the terminal stay as it was; `stty susp ^Z` puts Ctrl-Z back (see the troubleshooting page).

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
