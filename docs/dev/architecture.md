# Architecture

> 한국어: [architecture.md](ko/architecture.md)

A program cannot change the shell that started it. It runs as a child process, and its directory and variables vanish when it exits. That is why my-workspace has three parts: a small [core](../site/en/glossary.html#core) binary, separate [add-on](../site/en/glossary.html#add-on) executables, and [shell functions](../site/en/glossary.html#shell-function) that the core defines in the user's shell.

When the user types one of those functions, the function calls the core and the core runs the add-on. The add-on answers with [directives](../site/en/glossary.html#directive), typed requests such as "change to this directory". The core checks them and turns them into shell code, and the function runs that code in the live shell. This page follows that path through the code that ships today, naming source paths so you can read along.

## Components

Each part has one job, and most safety rules live at the borders between them.

### The core binary

`my-workspace` (entry point `cmd/my-workspace`, command tree in `internal/cli`) is a static Go binary. Its public commands are `init`, `config init`, `addons`, `export`, `import`, `inspect`, `hook`, `doctor`, `version` and cobra's `completion`. Three hidden commands, `run`, `query` and `pick`, are called by generated functions and add-ons and are never typed by hand.

The core loads the configuration, finds add-ons, reads each one's [manifest](../site/en/glossary.html#manifest) and generates the init script. It also validates directives, passes [capability queries](../site/en/glossary.html#capability-query) between add-ons and draws the [picker](../site/en/glossary.html#picker). It never changes shell state itself.

The core also owns the workspace bundle and the `doctor` report. It also owns the shell hook in the user's [rc files](../site/en/glossary.html#rc-file). [Exporting a workspace](#exporting-a-workspace), [Importing a workspace](#importing-a-workspace) and [Checking the setup](#checking-the-setup) follow those paths.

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

Typing filters. Up, Ctrl-P and Ctrl-K move up, Down, Ctrl-N and Ctrl-J move down, Enter selects, and Esc and Ctrl-C cancel. Ctrl-J and Ctrl-K are plain cursor keys like the others, so the user's hands can stay on the home row.

An Enter typed ahead must still select, though. The user may type the name and press Enter before the picker is up. While the terminal is still cooked, that Enter is queued as CR, or as LF when ICRNL has already translated it. zsh keeps ICRNL on at the prompt, so LF is the usual case there. Once the terminal is raw, an LF is a real Ctrl-J. The two cannot be told apart by their byte, only by when they arrived.

So `picker.Run` switches the tty to raw mode itself before Bubble Tea starts (`rawPending`). In the same step it reads the number of bytes already queued with the `TIOCINQ` ioctl. In non-canonical mode that count includes bytes received while the terminal was still canonical. The tty is then wrapped in `pendingReader`, which turns LF into CR only within that many bytes, so a typed-ahead Enter reaches the model as Enter. Every later byte passes through unchanged: an LF typed after the picker appeared is a real Ctrl-J and moves the cursor down.

Because our raw switch runs first, Bubble Tea saves our raw state and restores to it, and our deferred restore runs last and puts the original mode back. The Linux-only code is in `typeahead_linux.go`. Elsewhere `typeahead.go` holds a portable default that counts 0 bytes, so every LF is Ctrl-J. The same fallback applies when the ioctl fails: the picker still works, and a typed-ahead Enter then acts as Ctrl-J.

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

The profile forms (add, edit, the clone questions and the second-copy alias prompt) add the keys the user asked for with `profileFormFilter` in the same file. It runs on the event loop before huh's text input sees a key. Up, Ctrl-K and Ctrl-P go to the previous field and Down, Ctrl-J and Ctrl-N to the next one, the same moves as shift+tab and tab. The filter makes the move itself and drops the key, so Ctrl-K never kills the rest of a prefilled value. Leaving a field downward is checked like huh's own Tab: an invalid field keeps the focus and shows its error. Enter submits from any field, but only after every field has passed its rule. Otherwise focus goes to the first invalid field, and nothing is submitted. This key filter is separate from the multi-selects of scan and import, which keep `formFilter` and huh's own keys, because they have no text input to protect.

## Signals and the bounded wait

Core `run` must not return before its add-on. The shell takes the terminal back as soon as core ends, and the add-on may still be restoring it. So core keeps waiting for the add-on when a signal arrives, within a bound.

Ctrl-C and the quit key reach the whole foreground process group, so the add-on already has them and core does not pass its own copy on. A SIGTERM or SIGHUP may have been sent to core alone, so core passes it on to the add-on, as `repo clone` does for git. The add-on can then restore the terminal before the shell takes it back (`internal/cli/run.go`).

The wait has a bound. The first SIGTERM, SIGHUP, SIGINT or SIGQUIT that core receives starts it. After at most 10 seconds (`addonKillGrace`), core sends SIGKILL to an add-on that is still running and returns 128 plus that first signal's number. An add-on that ignores the request, Ctrl-C included, therefore cannot hold the shell.

A SIGINT or SIGQUIT sent to core alone, for example with `kill -INT`, looks the same as the terminal's copy, because core and the add-on share a process group. Core does not pass it on, so it ends the add-on only through the kill at the bound.

A SIGKILL cannot be caught, so the add-on cannot restore the terminal after it. Core therefore snapshots the settings of its controlling terminal (`/dev/tty`, `internal/cli/tty_linux.go`) before it starts the add-on. It puts them back when the add-on ended by a signal, core's own SIGKILL included.

A normal exit is left alone. With no controlling terminal, or when core is not in the terminal's foreground process group, nothing is touched. Only when core itself is killed outright does the terminal stay as it was. Then `stty susp ^Z` puts Ctrl-Z back, as the [troubleshooting page](../site/en/troubleshooting.html) explains.

## Exporting a workspace

A user can carry the whole workspace to a new machine with one export and one import. The work is split the same way as everywhere else. The core owns the [bundle](../site/en/glossary.html#bundle) file, the password and the rc files, and each add-on owns its own data. The flows live in `internal/portable`, and the [package map](packages.md#moving-and-checking-a-workspace) lists the parts they use. The user's side is in [Move to a new machine](../site/en/install.html#move-to-a-new-machine).

`my-workspace export` (`internal/cli/export.go`, then `portable.Export`) turns a home into one encrypted file. It works in seven steps:

1. It gets the bundle password. `MW_BUNDLE_PASSWORD` is read once and removed from the process environment, so nothing started later can inherit it. Without it, the core asks twice on `/dev/tty` through `internal/ttyio`. A password needs at least 12 characters, and with no variable and no terminal the command exits 75.
2. It reads `config.yaml`. A missing file is exit 1 and a broken one is exit 78. In the copy that goes into the bundle, a `work_root` setting under the home is written as `~/...`. The user's own file is never changed.
3. It refuses to replace an existing output file unless `--force` is given. This check comes before any add-on call, so a refusal costs nothing.
4. For each enabled add-on, in name order, it loads the manifest. If the manifest lists `export` among its [lifecycle verbs](../site/en/glossary.html#lifecycle-verbs), the core runs `__export` with the request on stdin (`RunExport` in `internal/addon/lifecycle.go`). The call gets its own process group, an answer cap of 32 MiB and a fixed 30-second deadline that ignores `core.addon_timeout`.
5. One failing add-on fails the whole export, because a bundle that silently lacks an add-on's state is worse than none. An add-on with no export hook, or one that is installed but disabled, is only named on stderr and never run.
6. It scans every bundled file with its own scanner, `internal/secrets`. The scanner finds passwords in URLs, keys named like secrets and PEM private keys. The core merges its findings with the secret references the add-ons declared and prints the kind and the place of each, never the value.
7. It writes the bundle with `internal/bundle`: an age passphrase envelope around a gzip-compressed tar whose first entry is `manifest.json`. The file is first written as a 0600 temporary file next to the target. Then it is linked into place, or renamed over the target with `--force`, so the target never holds a partial or unencrypted file.

With `--with-binaries`, the running core and the programs of the exported add-ons go into the bundle too, for this machine's operating system and CPU.

Add-ons never see the password. The environment of every lifecycle call comes from an allow-list (`addon.LifecycleEnv`) and is not copied from the user's shell.

## Importing a workspace

`my-workspace import FILE` (`internal/cli/import.go`, then `portable.Import`) is the longest flow, because it changes the user's files. Everything that can fail cheaply is checked before the first write. It works in these steps:

1. It gets the password, asking once on the terminal, and opens the bundle. A wrong password, a damaged, newer or oversize file, and any file that does not match its checksums end the import with exit 1. Nothing has been written at that point.
2. It merges `config.yaml`. When this machine has none, the bundle's copy is written as it is. Otherwise `MergeConfig` adds only the keys that are missing and keeps the user's value for every other key, which the report names. The result must pass the normal config loader before it is written, so an import cannot leave a config that breaks shell start.
3. It installs the programs the bundle carries, if any. A program for another operating system or CPU is refused. Each file's size and checksum are checked right before it is written. An installed program is never replaced, and no bundled program is ever run.
4. For each add-on in the bundle, in name order, it asks whether the add-on can take its data now. It must be enabled, installed, loadable and have an `import` hook. If not, the data is set aside as [pending add-on data](../site/en/glossary.html#pending-add-on-data) and the report says what to do. This check is `addonStep` in `internal/portable/step.go`, shared with `import --resume`.
5. Every other add-on gets `__import`, run as a pass-through: the user's terminal is handed over and there is no deadline. The request travels on descriptor 3 and the result comes back on descriptor 4, so the add-on can use the terminal to talk to the user. The call also carries the flags (`--dry-run`, `--yes`, `--no-clone`) and a backup folder to copy every changed file into. The details are in [The import call](addon-protocol.md#the-import-call).
6. It puts the shell hook back for the shells the bundle recorded, or the ones named with `--shell`, that exist on this machine. The core plans each change and shows the exact preview first. It applies a change only after `--yes` or a `y` on the terminal. [The shell hook in rc files](#the-shell-hook-in-rc-files) describes how.
7. It reports what happened, one line per add-on and per change. Without a terminal and without `--yes`, it does only the safe part and says in one line what it skipped. An import that changes nothing prints `import: nothing to change`.

Step 5 is the one place where the core gives the terminal away. `runPassthrough` in `internal/cli/run.go` starts the add-on in a process group of its own. On a terminal, that group becomes the foreground group. The suspend key is switched off for the call, so Ctrl-Z cannot stop the add-on. Signals sent to the core are passed on to the whole group.

When the add-on ends, for any reason, the core sends SIGKILL to what is left of its group, so a `git clone` that it started cannot outlive the call. Then the core takes the terminal back and puts the settings it saved before the call. If it cannot take the terminal back, it prints `import: could not take the terminal back`. The `run` command keeps the shared group described in [Signals and the bounded wait](#signals-and-the-bounded-wait).

The repo add-on does the real work for step 5 (`internal/repoaddon/import.go`). It merges the bundle's profiles with `Store.Merge`, backs up `repo.yaml` once before the first change, and clones the repositories that are missing. The clone code is the same `cloneInto` that `repo clone` uses, with `GIT_ALLOW_PROTOCOL` limited to `file:git:http:https:ssh`. A directory that already exists is never written into, and a repository that is still missing is offered again by the next import.

An import ends with one of these exit codes:

| Exit code | Meaning |
| --- | --- |
| `0` | Everything done, or skipped for lack of a terminal. |
| `1` | A wrong password, a bad bundle, or at least one add-on, clone or hook step failed. |
| `2` | A usage problem, such as `import` with no `FILE` and no `--resume`. |
| `75` | A password is needed and there is no terminal and no `MW_BUNDLE_PASSWORD`. |
| `78` | The bundle's or this machine's `config.yaml` cannot be used. |
| `128` plus a signal | The user or a signal ended the import. Earlier steps stay done and are reported. |

## The shell hook in rc files

`internal/rchook` is the only code that edits a user's rc file, and the core owns every byte it writes there. Add-ons never touch rc files. The hook is one block between two marker lines, `# >>> my-workspace >>>` and `# <<< my-workspace <<<`. The block holds the documented init line. `hook install`, `hook remove`, `import` and `doctor --fix` all go through it. A change takes three steps:

1. `PlanInstall` reads the file (at most 1 MiB) and computes the new text with the pure function `Compute`, which copies every byte outside the block unchanged. It reports a hand-written init line, or a marker without its partner, instead of guessing.
2. `Preview` prints the exact change. The user decides with `--yes` or with `y` on `/dev/tty` through `ttyio.Confirm`. Anything but `y` or `yes` counts as no, and no terminal without `--yes` is exit 75.
3. `Apply` copies the old file into the [backup folder](../site/en/glossary.html#backup-folder) and replaces the rc file atomically at its resolved path. A symlinked dotfile therefore stays a link, and no lock or temporary file is left beside it.

The block calls the bare `my-workspace` only when the first `my-workspace` on an absolute `PATH` entry is the running core. Otherwise it calls the core by its absolute path, quoted by `dialect.Shell.Quote`, so quoting stays in one place like everywhere else.

## Checking the setup

`my-workspace doctor` answers "is my setup healthy?" (`internal/cli/doctor.go`, with the checks in `internal/doctor`). The user's side is in [Check your setup](../site/en/troubleshooting.html#check-your-setup). It only reads, unless the user adds `--fix`. A run works in five steps:

1. `doctor.Run` resolves the directories, loads `config.yaml` and finds the installed shells once. The shells are found by scanning `PATH`, with one goroutine per directory and one shared deadline, so a dead network mount cannot hang it. Every section then shares that result.
2. The core sections run in a fixed order: Shell hook, Config, Add-ons and Names. Each one is a function added with `Register`. They get the init result from `initgen.Check`, which builds the script the way `Generate` does but writes nothing: no snapshot, no manifest cache and no output.
3. The add-ons' own checks come next. Each enabled, loaded add-on that lists `doctor` gets a `__doctor` call. The calls run in parallel, each under `core.addon_timeout`, so one hanging add-on costs about one timeout in all. An answer must be one JSON value of at most 64 KiB with at most 200 checks, and each text is cut at 500 characters. It is shown under the add-on's name, in name order.
4. Every string is cleaned of control characters. A problem without a fix text gets a fallback fix, so no problem line ends without a next step.
5. The report prints as text, or as a JSON array with `--json`. The exit code is 3 when any check is an error, 1 when any is a warning and 0 otherwise. Exit 2 is reserved for usage errors.

An add-on's answer never makes the core change anything. The repo add-on's `__doctor` (`internal/repoaddon/doctor.go`) only reads.

The repo add-on's `__doctor` also compares each checkout with its profile. This is the drift check (`internal/repoaddon/drift.go`). For every profile whose folder holds a `.git`, it runs three read-only plumbing calls: `config --get-regexp` for the remotes, `symbolic-ref -q HEAD` for the branch and `for-each-ref` for the wanted refs. None of them reads the index or the working tree, so a hook or filter set by the checkout cannot start. The decision itself is a pure function, `driftChecks`, over the facts those calls returned, so every case is table-tested without running git. It says when the remote URL changed, when the checkout has no remote but the profile has one (or the other way round), and when the profile's branch or tag is gone or is now the other kind. A local work branch is never drift. Drift is always a warning, never an error, so by itself it exits 1.

Eight workers (`doctorWorkers`) look at the checkouts at the same time. Each git call gets 1 second, and the whole gather has a deadline of 1.5 seconds, inside the default 2-second add-on timeout of the core. One stuck checkout therefore cannot make the add-on lose its whole answer: late results are dropped, and one warning names the profiles that did not finish.

`doctor --online` asks one more question per profile: what does the remote say about the profile's ref? The core sets `MW_DOCTOR_ONLINE=1` on the `__doctor` call (see [Variables and the coreNames rule](addon-protocol.md#variables-and-the-corenames-rule)) and gives the call at least 60 seconds. The add-on then runs `git ls-remote` for each profile that has a remote and a branch or tag ref. It runs it from a neutral directory, the temp dir and never the checkout, so the checkout's own config cannot apply, and in a new session with no controlling terminal, so nothing can prompt. One remote gets 10 seconds (`onlineGitTimeout`) and all of them together 50 seconds (`onlineDeadline`). The remote's answer replaces the local ref lines, because a local remote-tracking ref may be stale. Profiles with no remote and commit profiles are never asked.

`doctor --fix` (`runDoctorFix` in `internal/cli/doctor.go`) repairs the core setup and nothing else. `PlanFixes` in `internal/doctor/fix.go` looks only at the Config and Shell hook checks. It plans three kinds of fix, in this order: the starter `config.yaml`, the hook of each shell, and a fresh init snapshot for each hooked shell.

The command prints the plan and every preview, then asks for `--yes` or a `y`. It applies the fixes, prints how many it applied and the backup folder, and runs the checks again.

A `--fix` without a terminal and without `--yes` is exit 75, and an `n` is exit 1 with `nothing was changed`. `--yes` without `--fix` is a usage error. Add-on checks never produce a fix, so an add-on's data is never touched.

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
| `backups/<timestamp>/` | state | Old copies of every file that an import or `doctor --fix` changed: `core/`, one folder per add-on and `rc/<shell>/`. It is created by the first copy and never deleted by the tool. |
| `pending/` | state | Data of add-ons that could not take it at import time. It holds one encrypted copy of each bundle, `<hash>.mwbundle`, and an index, `pending.json`, with no values in it. `import --resume` applies it. |

Only regenerable data lives in the cache directory. Backups and pending data are the user's safety net, so they live in the state directory and nothing deletes them automatically.

## Safety principles

These principles hold everywhere in the code. A change that bends one needs extra care in review.

- Shell code is generated in one place (`internal/dialect`). Names and values reach a shell only through its quoting functions, and a user-chosen function name is checked again right before it is spliced into code.
- Add-ons are opt-in and are never executed unless enabled. Discovery only reads directory entries and file modes.
- The shell never breaks: configuration problems become warnings, a last good replay or the entry function alone.
- stdout is the data channel and stderr is for people. Init prints only the script on stdout, and add-on progress goes to stderr.
- Everything printed from files the user might have pasted from elsewhere is stripped of control characters, and credentials in remote URLs are shown redacted.
- Protocol calls are bounded in time, size and input. The interactive `run` is the one deliberate exception, bounded by its directive file caps instead.
- User files are read through guards: regular file, owned by the user, size capped. Writes are atomic or locked.
- Import and `doctor --fix` never overwrite what the user already has. Each file is copied into a backup folder before it changes, existing values win a merge, and a second run changes nothing.
- No secret value is printed. Reports name the kind and the place of a secret, and the bundle password comes only from `MW_BUNDLE_PASSWORD` or the terminal, never from an argument.

## Related pages

For package-by-package detail see the [package map](packages.md). The add-on contract is in [Add-on protocol and SDK](addon-protocol.md) and, from the author's side, in [Add-on authoring](../site/en/authoring.html). How all of this is tested is in [Testing](testing.md). The rules for new code are in [Conventions](conventions.md) and [Workflow](workflow.md), and the [glossary](../site/en/glossary.html) explains every project term in plain words.
