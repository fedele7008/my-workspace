# Architecture

> 한국어: [architecture.md](ko/architecture.md)

A program cannot change the shell that started it. It runs as a child process, and its directory and variables vanish when it exits. That is why my-workspace has three parts: a small [core](../site/en/glossary.html#core) binary, separate [add-on](../site/en/glossary.html#add-on) executables, and [shell functions](../site/en/glossary.html#shell-function) that the core defines in the user's shell.

When the user types one of those functions, the function calls the core and the core runs the add-on. The add-on answers with [directives](../site/en/glossary.html#directive), typed requests such as "change to this directory". The core checks them and turns them into shell code, and the function runs that code in the live shell. This page follows that path through the code that ships today, naming source paths so you can read along.

## Components

Each part has one job, and most safety rules live at the borders between them.

### The core binary

`my-workspace` (entry point `cmd/my-workspace`, command tree in `internal/cli`) is a static Go binary. Its public commands are `init`, `config init`, `addons`, `version` and cobra's `completion`. Three hidden commands, `run`, `query` and `pick`, are called by generated functions and add-ons and are never typed by hand.

The core loads the configuration, finds add-ons, reads each one's [manifest](../site/en/glossary.html#manifest) and generates the init script. It also validates directives, passes [capability queries](../site/en/glossary.html#capability-query) between add-ons and draws the [picker](../site/en/glossary.html#picker). It never changes shell state itself.

### Add-on executables

An add-on is any executable named `my-workspace-NAME` that speaks [protocol](../site/en/glossary.html#protocol) 1, the contract between the core and its add-ons. The core looks in the add-on directory first and then on `PATH`, and runs an add-on only when `config.yaml` enables it.

Two add-ons ship in this repository. `my-workspace-repo` manages repository [profiles](../site/en/glossary.html#profile). `my-workspace-example` is a small bookmark jumper, and the protocol conformance tests also run against it.

Add-ons never write shell code. They append typed JSON directives (`cd`, `export`, `unset`, `path_prepend`, `path_remove`), and the core renders them. Shell quoting therefore lives in one audited place, and add-on authors never need to know which shell the user runs.

### The generated shell functions

`eval "$(my-workspace init bash)"` defines the functions in bash, and the same line with `zsh` works in zsh; fish uses `my-workspace init fish | source`. The script defines one [entry function](../site/en/glossary.html#entry-function), named by `core.entry_name` (default `mw`), and one function per add-on command under the name the user chose.

The entry function only forwards to the core, so `mw addons` and `mw version` work. The add-on functions come from the per-shell templates in `internal/dialect/templates` and carry the absolute path of the core binary.

## Shell start

`my-workspace init <shell>` runs every time a new shell starts, so it must be fast and must never break the shell. It works in seven steps:

1. It resolves the config, state, cache and add-on directories (`internal/paths`). `MW_CONFIG_DIR`, `MW_STATE_DIR`, `MW_CACHE_DIR` and `MW_ADDON_DIR` override the XDG defaults, and an empty value counts as unset.
2. It reads `config.yaml` through a guard that follows symlinks but requires a regular file owned by the current user and at most 1 MiB. A missing, empty or comment-only file means the built-in defaults.
3. Some files cannot be used: they do not parse, or they have a duplicate key, a wrong type, a bad duration or a newer schema. Then init replays the [last good init](../site/en/glossary.html#last-good-init) script saved in the cache, or registers the entry function alone when there is none.
4. For each enabled add-on, in name order, it finds the executable and reads the manifest from a cache keyed by path, size, modification time, inode and protocol. On a cache miss it runs the add-on's `__manifest` verb in its own process group. That call has the `core.addon_timeout` deadline (default 2 seconds). stdin is closed, stderr is discarded and stdout is capped at 64 KiB. If the manifest asks for it (`init.emit`), init also calls `__init --shell <shell>` under the same limits.
5. It decides the function names. It collects every claim: the entry name and each add-on command. A name claimed twice is dropped for every claimant. Each remaining name must pass the charset rule. It also must not be a reserved internal name, a builtin or reserved word of the shell, or a word the generated code itself uses.
6. It renders the entry function, one function per add-on command and any init directives. Init directives are validated in the init context, which rejects `cd` and `path_remove`.
7. When `config.yaml` parsed and every enabled add-on loaded, it saves the script as the last good snapshot for that shell.

Every problem becomes one warning line on [stderr](../site/en/glossary.html#stdout-and-stderr), with control characters removed, and stdout carries only the script. `MW_DISABLE` set to anything other than empty or `0` makes init print nothing at all. A panic while generating is recovered: init then prints the entry function alone, plus one line naming the internal error.

## Running a command

This is the path every add-on command takes, for example each time the user types `rj`. The generated function does this:

1. It creates a temporary file with `mktemp` in `$XDG_RUNTIME_DIR`, `$TMPDIR` or `/tmp` (the first writable one) and gives up with a message when that fails.
2. It runs `my-workspace run <addon> <command-id> -- args` with `MW_DIRECTIVE_FILE` pointing at that file and `MW_SHELL` naming the shell.
3. `run` loads the config, falling back to the last good config when the file is broken. It checks that the add-on is enabled, finds the executable, and creates a private directive file for the add-on in the same directory.
4. It starts the add-on with the user's terminal attached, the whole environment minus `MW_DIRECTIVE_FILE`, and the `MW_*` protocol variables. There is deliberately no timeout, because the user is present and Ctrl-C must reach the add-on. How `run` handles signals is described in [Signals and the bounded wait](#signals-and-the-bounded-wait).
5. The add-on appends one JSON directive per line to the file named by `MW_DIRECTIVES`.
6. After the add-on exits, `run` parses that file: at most 1 MiB and 1000 lines, with unknown fields rejected. It validates the whole batch, renders it for the shell and writes the text into the function's temporary file. That file must be a regular file owned by the caller and still empty, and it is opened without following symlinks.
7. The function sources that file if it is not empty, removes it, and returns the status.

Validation is all or nothing: one bad directive rejects the batch, and nothing is applied. The add-on's own non-zero [exit code](../site/en/glossary.html#exit-code) always wins. Otherwise `run` exits with one of these codes:

| Exit code | Meaning |
| --- | --- |
| the add-on's own | Always wins when non-zero. |
| `65` | The add-on exited 0 but its directives were rejected. |
| `70` | The directive channel or the shell's file could not be written. |
| `78` | `config.yaml` is unusable and no last good config exists. |
| `127` | The add-on is not enabled or its executable was not found. |

## Capability queries

Sometimes one add-on needs an answer that only another add-on has. An add-on never reads or runs another add-on, so it asks the core instead.

It runs `my-workspace query <provider>.<capability>` with a JSON request on stdin. The core checks that the provider is enabled and lists the capability in its manifest `provides`. It then calls `__query <capability>` with the same limits as other protocol calls, an answer capped at 64 KiB, and `MW_QUERY_DEPTH=1`. A query made while that variable is set is refused, so queries cannot chain.

Exit codes are 2 for a usage problem, 69 when the provider failed, 78 for an unusable config and 127 when the provider is unavailable. The one capability today is `repo.resolve`, which maps an absolute path to the registered repo profile that contains it.

## The picker

The picker is the list the user sees when a name matches several profiles. The core draws it, so every add-on gets the same picker and the same keys. Repo add-on forms share its Ctrl-Z rule, covered here too.

### Drawing and keys

`my-workspace pick` reads a JSON request on stdin: at most 4 MiB, 10000 items and 8 columns. It draws a [fuzzy-matching](../site/en/glossary.html#fuzzy-match) list on `/dev/tty`, never on stdout, because a shell function may be capturing stdout. It renders inline without the alternate screen and erases itself when it ends.

The chosen item comes back as `{"id": "..."}` on stdout. Esc and Ctrl-C exit 130. With no controlling terminal, the candidates that match the query are listed as plain columns on stderr, and the exit code is 75. Every drawn string has its control characters stripped first.

Typing filters, Up/Ctrl-P and Down/Ctrl-N move, Enter and Ctrl-J select, Esc and Ctrl-C cancel, and Ctrl-K is unbound. Ctrl-J selects because an Enter typed while the terminal is still cooked with ICRNL arrives as LF. In zsh the line editor keeps ICRNL on at the prompt, and a type-ahead Enter must jump instead of moving the cursor.

### Forms and Ctrl-Z

Ctrl-Z would break a jump, so the picker and every repo add-on form ignore it. In raw mode the picker receives Ctrl-Z as a key, and `key()` in `internal/picker` makes it an explicit no-op. Returning `tea.Suspend` would stop core `run`, the add-on and the picker together, because they share one process group: the shell's job.

The generated function could then not apply the jump. Both bash and fish continue the function when its command stops and remove the directive file, and zsh runs the rest in a subshell.

Repo add-on forms ignore Ctrl-Z in both of huh's modes. A full-screen form (raw mode) drops the key with a Bubble Tea message filter, `formFilter` in `internal/repoaddon/form.go`. A line-mode form (`TERM=dumb`) runs on a cooked terminal with ISIG on, where Ctrl-Z is the kernel's suspend signal for the whole job.

So while a line-mode form is open, the add-on switches the terminal's suspend character (`VSUSP`) off and drops the 0x1a byte from the lines it reads. On every way out it puts the saved character back first:

- submit, an error or the end of input;
- Ctrl-C, which cancels with exit 130;
- a panic in the form, recovered on the form's goroutine and raised again in `runForm` after the restore;
- the quit key (`Ctrl-\`, SIGQUIT), SIGTERM or SIGHUP, which restore and then exit 128 plus the signal number.

The code is in `internal/repoaddon/suspend_linux.go` and `runForm` in `form.go`. The add-on starts catching those signals before it switches the character off, so no signal can find it off with nothing to put it back.

## Signals and the bounded wait

Core `run` must not return before its add-on. The shell takes the terminal back as soon as core ends, and the add-on may still be restoring it. So core keeps waiting for the add-on when a signal arrives, within a bound.

Ctrl-C and the quit key reach the whole foreground process group, so the add-on already has them and core does not pass its own copy on. A SIGTERM or SIGHUP may have been sent to core alone, so core passes it on to the add-on, as `repo clone` does for git. The add-on can then restore the terminal before the shell takes it back (`internal/cli/run.go`).

The wait has a bound. The first SIGTERM, SIGHUP, SIGINT or SIGQUIT that core receives starts it. After at most 10 seconds (`addonKillGrace`), core sends SIGKILL to an add-on that is still running and returns 128 plus that first signal's number. An add-on that ignores the request, Ctrl-C included, therefore cannot hold the shell.

A SIGINT or SIGQUIT sent to core alone, for example with `kill -INT`, looks the same as the terminal's copy, because core and the add-on share a process group. Core does not pass it on, so it ends the add-on only through the kill at the bound.

A SIGKILL cannot be caught, so the add-on cannot restore the terminal after it. Core therefore snapshots the settings of its controlling terminal (`/dev/tty`, `internal/cli/tty_linux.go`) before it starts the add-on. It puts them back when the add-on ended by a signal, core's own SIGKILL included.

A normal exit is left alone. With no controlling terminal, or when core is not in the terminal's foreground process group, nothing is touched. Only when core itself is killed outright does the terminal stay as it was. Then `stty susp ^Z` puts Ctrl-Z back, as the [troubleshooting page](../site/en/troubleshooting.html) explains.

## State and cache files

When you debug a report or write a test, this table tells you which file holds what.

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

These principles hold everywhere in the code. A change that bends one needs extra care in review.

- Shell code is generated in one place (`internal/dialect`). Names and values reach a shell only through its quoting functions, and a user-chosen function name is checked again right before it is spliced into code.
- Add-ons are opt-in and are never executed unless enabled. Discovery only reads directory entries and file modes.
- The shell never breaks: configuration problems become warnings, a last good replay or the entry function alone.
- stdout is the data channel and stderr is for people. Init prints only the script on stdout, and add-on progress goes to stderr.
- Everything printed from files the user might have pasted from elsewhere is stripped of control characters, and credentials in remote URLs are shown redacted.
- Protocol calls are bounded in time, size and input. The interactive `run` is the one deliberate exception, bounded by its directive file caps instead.
- User files are read through guards: regular file, owned by the user, size capped. Writes are atomic or locked.

## Related pages

For package-by-package detail see the [package map](packages.md). The add-on contract is in [Add-on protocol and SDK](addon-protocol.md) and, from the author's side, in [Add-on authoring](../site/en/authoring.html). How all of this is tested is in [Testing](testing.md). The rules for new code are in [Conventions](conventions.md) and [Workflow](workflow.md), and the [glossary](../site/en/glossary.html) explains every project term in plain words.
