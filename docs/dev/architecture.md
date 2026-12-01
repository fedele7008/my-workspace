# Architecture

> 한국어: [architecture.md](ko/architecture.md)

A program cannot change the shell that started it. It runs as a child process, and its directory and variables vanish when it exits. That is why my-workspace has three parts: a small [core](../site/en/glossary.html#core) binary, separate [add-on](../site/en/glossary.html#add-on) executables, and [shell functions](../site/en/glossary.html#shell-function) that the core defines in the user's shell.

When the user types one of those functions, the function calls the core and the core runs the add-on. The add-on answers with [directives](../site/en/glossary.html#directive), typed requests such as "change to this directory". The core checks them and turns them into shell code, and the function runs that code in the live shell. This page follows that path through the code that ships today, naming source paths so you can read along.

## Components

Each part has one job, and most safety rules live at the borders between them.

### The core binary

`my-workspace` (entry point `cmd/my-workspace`, command tree in `internal/cli`) is a static Go binary. Its public commands are `init`, `config init`, `config edit`, `addons` (with `enable`, `disable`, `rename`, `list`, `install` and `uninstall`), `install`, `uninstall`, `export`, `import`, `inspect`, `hook`, `doctor`, `help` and `version`. The hidden commands `run`, `query`, `notify`, `pick` and `__complete-fn` are called by generated functions and add-ons and are never typed by hand. Cobra's own `__complete` is hidden too, and the entry function's completer calls it.

The core loads the configuration, finds add-ons, reads each one's [manifest](../site/en/glossary.html#manifest) and generates the init script. It also validates directives, passes [capability queries](../site/en/glossary.html#capability-query) between add-ons and draws the [picker](../site/en/glossary.html#picker). It answers Tab completion, edits `config.yaml` for the user and never changes shell state itself.

The core also owns the workspace bundle and the `doctor` report. It also owns the shell hook in the user's [rc files](../site/en/glossary.html#rc-file). [Exporting a workspace](#exporting-a-workspace), [Importing a workspace](#importing-a-workspace) and [Checking the setup](#checking-the-setup) follow those paths.

### Add-on executables

An add-on is any executable named `my-workspace-NAME` that speaks [protocol](../site/en/glossary.html#protocol) 1, the contract between the core and its add-ons. The core looks in the add-on directory first and then on `PATH`, and runs an add-on only when `config.yaml` enables it.

Four add-ons ship in this repository. `my-workspace-repo` manages repository [profiles](../site/en/glossary.html#profile). `my-workspace-rbt` wraps `rbt` and keeps review profiles and aliases (see [Wrapped commands](#wrapped-commands)). `my-workspace-kube` guards `kubectl`, keeps a cluster registry and switches clusters per terminal or for every terminal (see [The kube guard](#the-kube-guard)). `my-workspace-example` is a small bookmark jumper, and the protocol conformance tests also run against it.

Add-ons never write shell code. They append typed JSON directives (`cd`, `export`, `unset`, `path_prepend`, `path_remove`), and the core renders them. Shell quoting therefore lives in one audited place, and add-on authors never need to know which shell the user runs.

### The generated shell functions

`eval "$(my-workspace init bash)"` defines the functions in bash, and the same line with `zsh` works in zsh; fish uses `my-workspace init fish | source`. The script defines one [entry function](../site/en/glossary.html#entry-function), named by `core.entry_name` (default `mw`), and one function per add-on command under the name the user chose.

The entry function only forwards to the core, so `mw addons` and `mw version` work. The add-on functions come from the per-shell templates in `internal/dialect/templates` and carry the absolute path of the core binary. Each function is followed by a small completer stub, described in [Tab completion](#tab-completion).

## Shell start

`my-workspace init <shell>` runs every time a new shell starts, so it must be fast and must never break the shell. It works in seven steps:

1. It resolves the config, state, cache and add-on directories (`internal/paths`). `MW_CONFIG_DIR`, `MW_STATE_DIR`, `MW_CACHE_DIR` and `MW_ADDON_DIR` override the XDG defaults, and an empty value counts as unset.
2. It reads `config.yaml` through a guard that follows symlinks but requires a regular file owned by the current user and at most 1 MiB. A missing, empty or comment-only file means the built-in defaults. A file it cannot read also gives the defaults, plus the refusing stubs of every add-on in the fail-closed record (see [Failing closed](addon-protocol.md#failing-closed)).
3. Some files cannot be used: they do not parse, or they have a duplicate key, a wrong type, a bad duration or a newer schema. Then init replays the [last good init](../site/en/glossary.html#last-good-init) script saved in the cache, with the refusing stubs of any recorded fail-closed add-on it does not guard. When there is none, it registers the entry function and the stubs of every recorded add-on.
4. For each enabled add-on, in name order, it finds the executable and reads the manifest from a cache keyed by path, size, modification time, inode and protocol. On a cache miss it runs the add-on's `__manifest` verb in its own process group. That call has the `core.addon_timeout` deadline (default 2 seconds). stdin is closed, stderr is discarded and stdout is capped at 64 KiB. If the manifest asks for it (`init.emit`), init also calls `__init --shell <shell>` under the same limits.
5. It decides the function names. It collects every claim: the entry name and each add-on command. A name claimed twice is dropped for every claimant, unless one claimant is a fail-closed wrapper: that one keeps the name. Each remaining name must pass the charset rule. It also must not be a reserved internal name, a builtin or reserved word of the shell, or a word the generated code itself uses.
6. It renders the entry function, the shared completer, one function per add-on command, each followed by its completer stub, and any init directives. Init directives are validated in the init context, which rejects `cd` and `path_remove`.
7. When `config.yaml` parsed and every enabled add-on loaded, it saves the script as the last good snapshot for that shell.

Every problem becomes one warning line on [stderr](../site/en/glossary.html#stdout-and-stderr), with control characters removed, and stdout carries only the script. `MW_DISABLE` set to anything other than empty or `0` makes init print nothing at all. A panic while generating is recovered: init then prints the entry function and the fail-closed record's refusing stubs, plus one line naming the internal error.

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

## Wrapped commands

A wrapped command is one the user already types, such as `rbt`, that an add-on takes over. It follows the path in [Running a command](#running-a-command), with a fallback at every step. The user typed `rbt` and expects rbt to run, whatever state my-workspace is in. This section follows one call from the keyboard to the real program: the shell wrapper calls `run --wrap` in the core, the core runs the add-on, and the add-on runs the real command. [Add-on protocol and SDK](addon-protocol.md#wrapped-commands) is the contract, and the [rbt add-on guide](../site/en/addon-rbt.html#how-the-wrapper-works) is the user's side.

### The wrapper and the escape hatch

In the default override mode, init defines a function named `rbt` in the user's shell. The templates for bash, zsh and fish are in `internal/dialect/templates`. Typing `rbt post` does this:

1. The function checks that the core binary is executable. If not, it prints one line on stderr and runs the real command with the same arguments.
2. It makes the temporary directive file. If that fails, the answer is the same: one line, then the real command.
3. It runs `my-workspace run --wrap rbt rbt rbt -- post`: the wrapped command, the add-on and the command id.
4. `run` starts the add-on as in [Running a command](#running-a-command). If anything fails before the add-on starts, `run` prints one line and replaces itself with the real command, found on `PATH` as a file, with the same arguments.
5. The add-on has its own guard. A panic before it launched rbt becomes one line and a plain run of rbt with the original arguments. A call made while `MW_RBT_WRAP_ACTIVE` is set is nested, for example a script that rbt runs and that calls `rbt` again, and it goes straight to the real rbt with no profile and no wrapper verbs.
6. The add-on hands the terminal to real rbt. For most calls it replaces itself with rbt, so rbt has the user's terminal and process group, and the status the shell sees is rbt's own. Ctrl-C reaches rbt directly. The core and the add-on catch their own copies and wait, as in [Signals and the bounded wait](#signals-and-the-bounded-wait).
7. When rbt is done, the function sources the directive file if it holds anything. That is how `review profile use` sets a variable in the live shell.

Each layer has its own failure and its own answer:

| Layer | What fails | What the user gets |
| --- | --- | --- |
| Shell function | The core binary is not executable, or no temporary file can be made | One line on stderr, then the real command with the same arguments |
| `run --wrap` | The directories or `config.yaml` are unusable, the add-on is not enabled, not found or cannot start, the core cannot find itself, or the directive channel cannot be made | One line on stderr, then the real command takes the core's place |
| Add-on | A panic before rbt was launched | One line, then rbt with the same arguments |
| Add-on | `MW_RBT_WRAP_ACTIVE` is already set | rbt with the same arguments, nothing added |
| Nothing | The real command is not on `PATH` | `rbt not found on PATH`, exit status 127 |

One rule holds at every layer. After the add-on has started, nobody falls back, because the real command may have run already. A panic after the launch prints `internal error after rbt started` and never starts rbt a second time.

The escape hatch is the second generated function. In override mode it is `rbt-ordinary` by default, and its whole body runs the real command (`command rbt` in every shell) with the arguments it got, so it never involves the core and works when the core is broken. In side-by-side mode there is no hatch. The real command stays `rbt`, and the wrapper is `rbt-enhanced`. `my-workspace doctor` reports a wrapper with its hatch as being there on purpose, and warns, with the config key to set, when the hatch name was dropped.

### Profiles and injected options

For an rbt verb that has options a profile can set, the add-on chooses a profile and builds one argument list for the real rbt.

- **The wrapper's own flags** are `--dry-run`, `--no-profile` and `--profile NAME` (`-P NAME`). They are removed before rbt sees the line. They are looked for before the verb and in the option region of an rbt verb, up to the first free argument. After that, the words belong to rbt. A wrapper verb such as `review`, or a word rbt does not know, keeps everything after it. `post` and `review update` also take `--bug ID` and `--no-bugs` ([Bug IDs](#bug-ids)).
- **The profile** is chosen by precedence, highest first: `--no-profile` (none), the one-call override (`--profile`, else `MW_RBT_PROFILE`), the terminal's switch (`MW_RBT_PROFILE_TERMINAL`, exported by `review profile use`), the link of the repo the call is made in, the default profile, none. A profile named at the override or terminal level that does not exist is an error and never falls back to the default, because the call could reach another server than the one the user asked for.
- **The repo of the call** comes from the core. The add-on asks `repo.resolve` for the working directory. Links in `rbt.yaml` name a repo by its effective name, the alias else the directory name. An exact link beats a single pattern link, and two matching patterns are ambiguous and refused.
- **The option table** is generated from the real RBTools 0.6 releases by `make gen-rbt-oracle` (`tools/rbt-oracle`) into `internal/rbtaddon/optable_gen.go`. For each verb it lists every option, whether it takes a value, and the first 0.6.x release that has it.
- **Injection** adds a profile's option only when rbt 0.6 accepts it for that verb and the user has not passed it in any spelling. Each one is added as a single `--option=value` token right after the verb, never at the end, because after the first free argument rbt reads options as free arguments. The user's own words keep their order and content. Extra options stored in the profile follow, for every verb whose table lists them. The argument list is a `[]string` from start to end, so a stored value can never become a second word.
- **`--dry-run`** shows the call and does not run it. It prints the profile line, then the exact command on stdout as one line that pastes into bash, zsh and fish, then one `injected:` line on stderr per added token. It never looks for rbt, and it exits 0.

One stderr line says which profile applies and why, or that none does. Verbs that no profile option applies to print nothing.

### Capturing a new review request

`rbt post` is the one verb whose output the add-on reads, because it needs the number of the review request that was created. Every other verb is handed over to rbt with `exec`.

For `post`, real rbt runs as a waited child, and how its output is read depends on where the add-on's own output goes.

- On a terminal, rbt's stdout is a pseudo-terminal that the add-on opens in `capture_pty_linux.go`. The add-on reads it, copies every byte to the terminal as it arrives and keeps the last 64 KiB. rbt's stderr joins the same pseudo-terminal only when it is the very same terminal as stdout, and stays where the user sent it otherwise, so `2>file` still reaches the file. The reason is order: RBTools prints its login message on stdout and its `Username:` prompt on stderr, and with two separate channels the prompt can overtake the message. One channel keeps rbt's own order, and every byte still reaches the terminal it would have reached without the add-on. Lines through a pseudo-terminal end in CR LF, which the parser accepts. The pseudo-terminal takes the size of the user's window and follows a resize through `SIGWINCH`.
- rbt is still an ordinary child. It stays in the shell job's session and keeps the user's terminal as its stdin and controlling terminal, so Ctrl-C and the password prompt reach rbt directly, nothing the user types passes through the add-on, and the terminal's settings are never changed.
- When stdout is not a terminal (a pipe or a file), or no pseudo-terminal can be opened, rbt's stdout is a pipe: every byte is copied as it arrives, and the last 64 KiB are kept.

In both cases rbt's stdin stays the terminal, so its prompts work. RBTools is a Python program, and with stdout not a terminal it would buffer its output and pick the locale's encoding, which can fail on a title. The add-on therefore sets `PYTHONUNBUFFERED=1`, so prompts and lines appear when rbt prints them, and `PYTHONIOENCODING=utf-8` unless the user set one.

When rbt exits 0, the add-on reads the kept output for the line rbt 0.6 prints, `Review request #N posted.`, and for the review's URL on a line of its own. When either is missing, nothing is offered. The status the wrapper returns is rbt's in every case.

Two things run after a successful call, both as run hooks (`registerRunHook` in `internal/rbtaddon/capture.go`). A hook that wants to run after a call turns that call into a waited child too, and hooks run only when rbt exited 0.

- The save offer follows `post`. When a terminal can be opened, one small form offers to save the new request under bugs and an alias in `rbt.reviews.yaml`. The post's bug IDs that have no record, sent or detected, are its first field, a `detected bugs` list with each ID's origin (`postBugs` in `offer.go`). Only IDs sent with the post start ticked, in that list and in the existing-bugs list, so a recorded ID that was only detected starts unticked. The new-bug field starts empty, and Enter saves the ticked detected IDs, the typed ones and the ticked existing bugs, in that order. Without a terminal, a post that carries bug IDs is saved by itself under the alias the form would have suggested, and one line on stderr says so. A post with no IDs only prints a hint. A request that is already saved (`post -r`, or `review update`) asks nothing unless the post lists a bug its record lacks. Then a terminal gets Append, Replace or Skip, and without one the new IDs are appended quietly. Replace changes the local record only, because rbt can add bugs but never remove them. Nothing else ever shortens a bug list.
- The link offer follows a call in a repo that has no link, made with a profile the user chose by hand. It asks once whether to link the repo to that profile. A yes writes the link, and anything else is remembered in `state.json` so the repo is not asked again. Anything the user typed while rbt ran is thrown away first, so a stray key can never answer a question they have not seen.

Neither offer changes rbt's output or its exit status.

### Bug IDs

Bug IDs are optional. With no bug source the add-on hands rbt the line it would have got anyway, and `TestPostInertWithoutBugs` pins that byte for byte for the common `post` lines. A new post can find a source by itself ([Finding bug IDs on a new post](#finding-bug-ids-on-a-new-post)), but only a lone ID, found by the profile's own patterns in the branch name, is sent without asking.

- **Two wrapper flags.** `--bug ID` (repeatable, and a comma or space list is split) and `--no-bugs` are taken only in the option region after the verb `post`, and by `review update`. The reason is that `--bug` is a prefix of rbt 0.6's `--bugs-closed`, so argparse would read it as an abbreviation. Only the wrapper can claim it, and only where it rewrites the line (`takeBug` in `wrap.go`). On every other verb `--bug` stays rbt's own. `TestBugFlagPrefix` pins the prefix facts over the generated option table. `TestOwnFlagsFree` allows exactly one overlap, `--bugs-closed` of `post` against `--bug`, so a second clash fails the test.
- **One token.** IDs can come from five places: the user's own `--bugs-closed`, `--bug`, the record of the request on update, the automatic branch hit and the detected IDs the user ticked. rbt keeps only the last `--bugs-closed`, so a second copy would silently replace the first. `planBugs` in `bugs.go` therefore removes the user's own bug tokens and merges every ID into one `--bugs-closed=ID,ID` token after the profile's tokens. The order is the record's IDs, the user's, `--bug`, the branch's, then the ticked ones. The `=` form means an ID that starts with `-` can never be read as an option. Two or more of the user's own `--bugs-closed` count as a source too, so no typed ID is lost to rbt's last-wins rule. With no wrapper source and at most one user `--bugs-closed`, the line comes back untouched.
- **What `--no-bugs` skips.** Only the IDs the add-on would add by itself, the record's and every detected one. Detection does not even start, so git is not asked. An ID the user typed is never skipped. A `--bugs-closed` stored as a profile extra is only a default: any typed `--bug` or `--bugs-closed` replaces it.
- **Patterns.** A profile's `bug_patterns` decide what counts as a bug ID. Each entry is a `BugPattern`: `match`, an RE2 expression, and an optional `id` template in which `{0}` is the whole match and `{1}`, `{2}` are its groups. Without a template the first group, else the whole match, is the ID. `compileBugPatterns` in `detect.go` refuses more than 16 entries, an empty match, one longer than 256 bytes, one that does not compile and a template that names a missing group. The older single `bug_from_branch` is read as one plain pattern only while `bug_patterns` is empty (`effectivePatterns` in `profile.go`), and with neither the built-in default applies. `branchBug` in `bugprofile.go` is left for its tests only.
- **Reading back.** After rbt exits 0, the add-on reads the IDs from the argv it sent (`listedBugs`, built on `splitBugIDs`), and from nowhere else, so there is one source of truth. The reading follows rbt 0.6: split on comma and space only, the last `--bugs-closed` wins, and nothing after the first free argument counts. An ID that `newBugID` refuses is reported as `not recording bug ID`, is never recorded and never changes what rbt was sent. `newBugID` is `validBugID` (the rule loading uses) plus one more: no new ID may start with `-`, because it could never be passed back on a command line. The save form, `--bug`, `alias add`/`alias edit`, `bug add`, the branch rule and a new profile `--bugs-closed=` extra refuse such an ID too, while a record that already holds one still loads, is still sent by `review update`, and can be edited or dropped.
- **Wrapper-only profile fields.** `bug_from_branch`, `bug_detect` and `bug_url` (a link template holding `{id}`) are `own` fields of the profile in `profile.go`, and `bug_patterns` is kept apart from the option fields too. They are never injected and never looked up in the option table, and `buildPlanWith` skips them explicitly. They are checked when saved by flag or form and again by `doctor` (`checkBugFromBranch`, `checkBugURL`), but a bad hand-edited value never makes the profile unreadable.
- **After the post.** `afterPost` in `offer.go` files what was read back, as described under the save offer above. Bugs a post creates remember the rbt profile that was active, in an optional `profile` key of the bug entry. `rbt.reviews.yaml` stays at schema 1, because an older reader keeps an unknown key and only warns.
- **Update.** `review update` resolves its first word before it plans anything (`resolveUpdateTarget` in `update.go`). An exact alias or an exact bug that names one request is the answer. Several requests, or none, open the core's picker, which exits 75 without a terminal, so nothing runs unasked. `updateRecord` then applies the server rule to whichever request was chosen and sends the record's bugs as the record source, skipping an ID that rbt would split at a space or comma. `wrap.go` never sees a record, so a plain `rbt post -r` never gets one. The `update` action of `review search` calls `updateRecord` directly, so the request it holds is not resolved twice.
- **Links.** `bugLinker` in `bugprofile.go` expands a bug's `bug_url` for `bug show`, `bug ls` and `review search`. It returns nothing when no profile has a template, so a user without one pays for one file read. The only link scheme is http or https, and the ID is URL-escaped. `openURL` in `search.go` is the seam that opens a link with `xdg-open`, with no shell and only when a display exists. Otherwise the link is printed, and tests install a fake that fails if it is called.
- **Search output.** `review search` writes a labelled block when its own stdout is a terminal (`stdoutIsTerminal` in `search.go`) and the tab-separated line otherwise, so `$(review search)`, a pipe and a file still get the line that `update` reads. This works because core `run` passes the add-on the user's stdout unchanged and the shell functions never capture it, so no protocol flag is involved. The check runs through the file's `RawConn`, and any error means the line.

### Finding bug IDs on a new post

A new post can find its bug IDs by itself, in the branch name and in the commits of the branch. The code is `detect.go` and `detectForPost` in `wrap.go`, and the user's side is [Finding bug IDs in the rbt add-on guide](../site/en/addon-rbt.html#finding-bug-ids).

- **When it runs.** Only for `post`, only when an rbt profile is selected and its `bug_detect` is not `off`, and only when the user gave no bug ID of any kind: no `--bug`, no `--no-bugs`, and none of `--bugs-closed`, `-r` or `-u` after the verb in any spelling (`passed`). A help call is skipped too, and `review update` builds its own plan and never detects. In every skipped case git is not even started.
- **Sources.** `scanGitForBugs` reads the branch name and the commits from the merge-base with the first base that resolves up to `HEAD`, newest first, at most 50. The base candidates, in order, are the profile's `tracking_branch` (never passed to git when it starts with `-`), the branch's upstream, `origin/HEAD`, `origin/main`, `origin/master`, `main` and `master`. An upstream that leaves no commit to read is usually the branch's own remote copy after `git push -u`, so it is not taken: the scan reads from the merge-base with `origin/HEAD` instead, and without that the last 50 commits of `HEAD`. When none resolves, only the branch name is read. A post line that chooses its own diff, with a revision (any free argument) or `--tracking-branch`, `--parent` or `--revision-range` in any spelling (`typedRange` in `wrap.go`), has only its branch name read (`scanGitBranch`): the scan's range could hold commits that are not in the posted diff, and ticking one of their IDs would close an unrelated bug. Only local, read-only git commands run, with no prompt, no stdin and no optional locks. Each call is bounded at 2 seconds and 1 MiB of output, and each commit message is cut at 4 KiB, so a huge history costs a few bounded calls and never reaches the network.
- **Matching.** The profile's patterns are used when it has any, else the built-in default, a JIRA-style key `[A-Z][A-Z0-9]+-[0-9]+` that stands alone: the characters on either side of it must not be ASCII letters or digits, so `JIRA-123_fix` and `john_JIRA-123` match (RE2's `\b` would not, as `_` is a word character to it). The default matches the branch name in any case and commit messages in upper case only, and skips keys that name an encoding, a hash or a standard (`builtinBugIgnore`: `UTF`, `SHA`, `ISO` and more), so prose such as `utf-8` stays quiet. The same list holds branch words (`RELEASE`, `FIX`, `HOTFIX`, `BUGFIX`, `FEATURE`, `FEAT`, `CHORE`, `WIP`), and a version-like key (`V` or `PY` and digits, as in `v2-3` or `py3-8`) is skipped too (`ignoredBuiltinKey`), because the case-insensitive branch match would otherwise pre-tick `release-2026`. Patterns are Go regular expressions (RE2), so matching time is linear and a hostile branch name or commit message cannot make it run away. IDs are de-duplicated in order of first appearance. An ID rbt could not take whole (`usableBugID`: a leading `-`, a kind prefix, more than 64 characters, a control character, a comma or a space) is dropped. A profile pattern that does not compile, as after a hand edit, is skipped with one line and the post goes on, and the built-in default is never used in its place.
- **Automatic or asked.** A hit of the profile's own patterns in the branch name is sent without asking, because the user wrote that pattern for their branches, but only when it is the one ID found in total (`splitDetected`). A second ID, from the commits or from the branch name itself, puts every ID on the checklist with the branch ones ticked, so no second match is ever sent unseen. Every other hit, the built-in default's and every commit hit, is only offered. On a terminal the checklist `Detected bug IDs — add to --bugs-closed?` (`detectform.go`) opens before rbt runs, with branch hits ticked and commit hits not, each labelled with where it was found (`branch <name>` or `commit <short>: <subject>`, sanitized). Enter sends the ticked IDs, and Esc posts without them. Ctrl-C aborts the post with status 130 before rbt runs, so no request is created: the runner returns `formrun.ErrFormAborted` for Ctrl-C (SIGINT in line mode), a kind of `ErrFormCancelled` that only this checklist tells apart from Esc. A signal while it is open ends the wrapper with 128 plus the signal, before rbt has run. Without a terminal nothing is asked and only the automatic IDs are sent. Every sent ID goes into the post's one `--bugs-closed` token through `planBugs`.
- **Dry run.** `--dry-run` never opens the checklist. It prints one `detected: ID (source)` line per ID, then `would ask:` with the IDs a terminal would offer (a branch hit marked `(ticked)`), and a note when only the branch name could be read.
- **After the post.** The save form lists every detected ID that has no record in its `detected bugs` list, ticked only when it was sent, and a recorded one in the existing-bugs list, again ticked only when it was sent. The new-bug field starts empty. Without a terminal, only the IDs that were sent are recorded.

### The API token

A profile may hold an `api_token`. RBTools added `--api-token` in 0.7, and 0.6, the release this add-on targets, refuses the option with exit 2. So the token is a gated field. It never goes through the option-table loop, and `addToken` in `wrap.go` adds it only when all of this holds:

- the profile has a token, and the user did not type `--api-token` in any spelling down to `--ap` (`userPassedAPIToken`), because the user's own token wins;
- the verb takes `--server` in rbt 0.6;
- the wrapper itself injected the profile's own `--server`, so the profile has a server and the user typed no `--server` in any spelling;
- the installed rbt says it accepts the option.

Then it goes in as one `--api-token=TOKEN` token right after the `--server` token. The token is bound to the profile's server: without the profile's `--server` on the line, rbt would talk to the server the user typed or the one a repository's `.reviewboardrc` names, and the token would reach that host. In that case rbt is not even asked, and one line says why: `api_token of rbt profile NAME not sent: --server was typed`, or `...: the profile has no server`. When rbt does not accept it, nothing is sent, and one line says so: `api_token of rbt profile NAME not sent: this rbt does not accept --api-token`.

The capability probe (`caps.go`) never trusts a version number. It runs `rbt <verb> --help` for the verb being run on the real rbt (doctor asks for `post`), with the wrapper marker set, the null device as stdin and a 5-second bound, and looks for the word `--api-token` on its own (`--api-token-file` does not count). Every failure, a non-zero exit included, means no. The check fails closed, so any doubt keeps the token at home. `installedRbtAcceptsAPIToken` still returns the failure as an error, so doctor can say the check failed instead of claiming that rbt has no `--api-token`. The answer is cached in `rbt-caps.json` in the core's cache directory (`MW_CACHE_DIR`), written atomically with mode 0600, for 24 hours. The key is the program's resolved path, size and modification time, the verb, and the first line `rbt --version` prints (or its absence), so an upgrade in place is noticed even when a pip upgrade of rbtools leaves the entry script alone. `rbt --version` is asked on every call that would send a token, and up to 32 answers (program and verb) are remembered. Only a verb whose own help lists the option gets the token: a wrong yes would make argparse refuse the option and print it, token included. A failed probe is not cached. A user without a token never makes rbt be asked, and `doctor` asks the same cached question only when a profile has a token.

The token is never printed. `maskToken` in `profile.go` turns any token into `****` and is the one helper every output site uses: the token column of `profile ls`, `--api-token=****` in `--dry-run` on both streams (a token the user typed, in any spelling down to `--ap`, included), and `Plan.mask`, which every line printed from a plan goes through, a failed exec message included. A new output site must go through one of them. The token's only other place is rbt's argv, and that has a limit the add-on cannot remove: while rbt runs, its command line, token included, is visible to other processes on the same machine, for example in `ps`. The same holds for a token typed as `--api-token=` on the profile commands, which say so once. The rbt guide therefore recommends the form's hidden field. An export leaves every token out unless the user asks with `--with-rbt-tokens` ([Export extras](addon-protocol.md#export-extras)).

## The kube guard

The kube add-on (`my-workspace-kube`, logic in `internal/kubeaddon`) wraps `kubectl` the way the rbt add-on wraps `rbt`, with the opposite failure rule. The rbt wrapper falls back to the real command, because a missing profile only costs convenience. The kubectl guard fails closed, because kubectl run without the guard can delete something on a production cluster. The [kube add-on guide](../site/en/addon-kube.html) is the user's side, and [Failing closed](addon-protocol.md#failing-closed) is the contract.

### Three fail-closed layers

A guarded call takes the path of [The wrapper and the escape hatch](#the-wrapper-and-the-escape-hatch). The difference is what each layer does when it fails: it refuses instead of running the real command.

| Layer | What fails | What the user gets |
| --- | --- | --- |
| Shell function (`wrap-failclosed`) | The core binary is not executable, or no temporary file can be made | A refusal that names the escape hatch, exit status 127 or 1 |
| `run --wrap kubectl --fail-closed` | The directories or `config.yaml` are unusable, the add-on is not enabled, not found or cannot start, the core cannot find itself, or the directive channel cannot be made | `refusing to run kubectl` and `kubectl fails closed; see: my-workspace doctor`, with the failure's own exit status (78, 127, 70 or 1) |
| Add-on | A panic, a broken `kube.yaml` or a target it cannot identify | `internal error; refusing to run kubectl` for a panic, a blocked message otherwise, exit status 1 |
| Shell start | The add-on did not load, `config.yaml` cannot be used, or a config mistake would drop the wrapper | A refusing stub built from `failclosed-wraps.json` and the `fail_closed` marks in `config.yaml`, or the wrapper kept under its name; two lines at shell start and an `addons.stub` warning in `doctor` |

The escape hatch, `kubectl-ordinary` by default, still runs the real kubectl in every case, and `my-workspace addons disable kube` removes the guard and its stub. Unlike rbt, the guard has no bypass for nested calls. It covers what the user types in a shell where init ran: scripts, `helm`, `k9s` and every other program that runs the kubectl binary itself are not guarded, and both `doctor` and the user guide say so.

### The guard's decision order

`(*App).guard` in `internal/kubeaddon/guard.go` decides from the arguments, the environment and the files at call time. It never trusts what the registry or an exported variable says is active: those only choose the context added for a pinned cluster, and the decision is then taken on the new arguments. It never reads stdin, because `kubectl apply -f -` needs it. In order:

1. **Scan.** `Scan` reads argv the way the flag parser of kubectl v1.37.3 does, from the tables in `optable_gen.go`: global flags with their arity, verbs and group sub-verbs. Flags match exactly, never by prefix. Where the scan cannot know, for example a word that may be the value of a flag it does not know, it says so, and the guard treats the call as ambiguous. Joined short flags are walked the way pflag walks them (`shortGroup`), so an `-s` hidden in `-As` still retargets. For a group verb, `subStep` finds the sub-verb the way cobra v1.10.2 does (its `stripFlags` and `findNext`): a flag's value is skipped and a cobra alias names its sub-verb (`kubectlSubAliases`, for example `create deploy`). When a flag of `apply` or `create` the scan does not know may be a boolean before a sub-verb word, or a `--` may be a flag's value, it sets `SubUnsure`.
2. **Classify.** `Classify` turns the scan into a verb path and a class: read-only, write, local edit or unknown. Help, Tab completion and `--dry-run` run kubectl at once (`alwaysReadOnly`), before any file is read.
3. **Inject.** When the terminal's cluster is pinned to a context and the user gave no target flag, `--context=<ctx>` goes in front of the arguments (`injectContext`), and the new argv is scanned and classified again. Every later step, the banner and the exec use that argv. Local edits, help, Tab, dry runs, `config`, `kuberc`, `plugin`, `completion`, `options` and `kustomize` never get it. Which pinned cluster is active is `activePinned`, the rule the Tab relay shares (see [What the core does on a Tab](#what-the-core-does-on-a-tab)).
4. **Read-only calls.** A read-only call runs, unless `kube.yaml` names its verb path in a policy map.
5. **Resolve.** `Resolve` in `resolve.go` works out the file, context and server kubectl would use, from the flags, `KUBECONFIG`, `KUBERC` and the kubeconfig files, without running kubectl. `Registry.MatchReason` (with `Match` as its wrapper) finds the registered cluster. Every entry for the same file and context counts, and a production one wins. A non-production entry vouches only while the server recorded by `kube add` equals the context's current server; otherwise the target is unknown, and the reason says so. A registered cluster that is not production runs. A target the guard cannot identify is unknown and counts as production.
6. **Policy.** On a production or unknown target, `effectiveAction` looks the verb path up layer by layer: the cluster's policy map, the global map of `kube.yaml`, then the built-in table. The answer is allow, warn, block or confirm. With `SubUnsure` no layer decides alone: the strictest action that any layer or the built-in table gives the group or one of its sub-verbs applies.
7. **Confirm.** A confirm draws a banner on `/dev/tty` and asks for the cluster name, typed exactly (`ttyio.TypedName`), or for the context name on an unknown target. The answer is read from `/dev/tty` only and only in the terminal's foreground process group, so a pipe or a background job can never answer. Ctrl-C cancels with `kubectl: cancelled` and exit status 1. Before the banner `TypedName` flushes the terminal's input queue (TCIFLUSH), so a name typed ahead never answers. After a yes the guard resolves the target again and blocks with `kubectl: blocked: the target changed while confirming` when it moved (`sameTarget`).
8. **Exec.** The add-on replaces itself with the real kubectl through `syscall.Exec`, so kubectl gets the user's terminal and process group, and the shell sees kubectl's own status. The run contract is removed from kubectl's environment first (`kubectlEnv`: `MW_DIRECTIVES` and the other run-scoped `MW_*` variables), while the user-facing `MW_KUBE_CLUSTER` and `MW_KUBE_PROD` and the directory overrides stay.

Two facts keep this order safe. The decision depends only on what kubectl will see, so a stale `MW_KUBE_PROD` or a hand-edited registry cannot turn a production call into an unguarded one. And each step that runs kubectl early does so only for calls that cannot change a cluster, while anything the guard cannot read ends in a confirm or a block.

### Switching clusters

`kc NAME` switches one terminal. The add-on cannot change the shell, so it returns directives that export `KUBECONFIG` (the registered file), `MW_KUBE_CLUSTER` and `MW_KUBE_PROD`, and the core renders them as for any add-on. `kc --unset` removes all three together.

`kc --global NAME` switches every terminal without a `KUBECONFIG` by pointing `~/.kube/config` at the cluster's file (`switchGlobal` in `symlink.go`). The swap is a temporary symlink renamed over the path, so a reader sees the old file or the new link, never nothing. A real file found there is first kept as `~/.kube/config.mw-backup-<UTC stamp>`, a name that is never overwritten. The whole switch runs under `<state>/kube/global.lock` and records the cluster's name in `<state>/kube/state.json`, which tells apart clusters that share one file.

Locks are always taken in one order: `global.lock`, then `prompt.lock`, then the lock of `kube.yaml`, then the lock of `state.json`. A callback of `editRegistry` never takes `global.lock` or `prompt.lock`. Keep that order in new code, or two terminals can deadlock.

### The prompt

The prompt shows the active cluster at every prompt, so it must cost almost nothing and must never show a production cluster as safe. The work is split. The add-on writes an index, `<state>/kube/prompt.tsv`, whenever something the prompt depends on changes. The core renders `mw_kube_prompt`, which reads that index with shell builtins only. No program starts at a prompt, except `readlink` in fish before 3.5, and no cluster is ever contacted.

The index is a picture of `kube.yaml`, `state.json` and `~/.kube/config`. `App.editRegistry` rewrites it under `prompt.lock` after every registry change, and the global switch rewrites it inside its locked function after the swap. An index that cannot be written is dropped, so the prompt shows an unknown cluster, the safe direction. A hand edit of `kube.yaml` does not rewrite it, so the user guide says to run `kube status` afterwards. Anything the function cannot match shows a red `[k8s:?]`, an unknown cluster treated as production. The line format and the matching rules are in [Prompt segments](addon-protocol.md#prompt-segments).

## Capability queries

Sometimes one add-on needs an answer that only another add-on has. An add-on never reads or runs another add-on, so it asks the core instead.

It runs `my-workspace query <provider>.<capability>` with a JSON request on stdin. The core checks that the provider is enabled and lists the capability in its manifest `provides`. It then calls `__query <capability>` with the same limits as other protocol calls, an answer capped at 64 KiB, and `MW_QUERY_DEPTH=1`. A query made while that variable is set is refused, so queries cannot chain.

Exit codes are 2 for a usage problem, 69 when the provider failed, 78 for an unusable config and 127 when the provider is unavailable. Two capabilities exist today, and the repo add-on answers both. `repo.resolve` maps an absolute path to the registered repo profile that contains it, and `repo.list` lists every registered repo, without its remote.

## Events

An event is how one add-on tells others that something happened. [Events in the protocol page](addon-protocol.md#events) has the contract. This section follows the one event that exists, `repo.renamed`, from the repo add-on to the rbt add-on.

A link in `rbt.yaml` names a repo by its effective name, the alias else the directory name. When `repo edit` or `repo mv` changes that name, the link would go stale. This is what happens:

1. The repo add-on stores the change first. Then it calls `Notify`, which runs `my-workspace notify repo.renamed` with `{"old":"p72","new":"p72b"}` on stdin.
2. The core refuses the call when `MW_EVENT_DEPTH` is set. Otherwise it loads the config and takes every enabled add-on except the sender whose manifest lists `repo.renamed` in `events`.
3. For each one it makes a bounded `__event` call, with `MW_EVENT_DEPTH=1` in the environment so the handler cannot send another event. The core prints a failing handler's one line on stderr and goes on. `notify` exits 0.
4. The rbt handler rewrites the exact links of the old name, and says so in one line. A pattern link is never rewritten. When the rename changes which profile a repo gets through a pattern, the line says that instead. It also forgets the declined link offers for both names in `state.json`. A delivery whose rename is already done says nothing and writes nothing, and a link-less `rbt.yaml` is never created or touched by an event.

The event is a hint, delivered at most once. `rbt.yaml` and the repo list are the truth. When the event is missed, the link names a repo that is not registered. `my-workspace doctor` asks `repo.list` and lists that link as dangling, together with the commands that fix it: link the new name and unlink the old one, or just unlink. So nothing about the links depends on the event arriving.

## The picker

The picker is the list the user sees when a name is missing, unknown or matches several things. The core draws it, so every add-on gets the same picker and the same keys. Repo add-on forms share its Ctrl-Z rule, covered here too.

### Drawing and keys

`my-workspace pick` reads a JSON request on stdin: at most 4 MiB, 10000 items and 8 columns. It draws a [fuzzy-matching](../site/en/glossary.html#fuzzy-match) list on `/dev/tty`, never on stdout, because a shell function may be capturing stdout. It renders inline without the alternate screen and erases itself when it ends.

The chosen item comes back as `{"id": "..."}` on stdout. Esc and Ctrl-C exit 130. With no controlling terminal, the candidates that match the query are listed as plain columns on stderr, and the exit code is 75. When the query matches nothing, every candidate is listed, because the query is often a name the user typed wrong. Every drawn string has its control characters stripped first.

Typing filters. Up, Ctrl-P and Ctrl-K move up, Down, Ctrl-N and Ctrl-J move down, Enter selects, and Esc and Ctrl-C cancel. Ctrl-J and Ctrl-K are plain cursor keys like the others, so the user's hands can stay on the home row. In a request with sections, Tab and Right jump to the next section and Shift-Tab and Left to the previous one (see [Sections](#sections)).

An Enter typed ahead must still select, though. The user may type the name and press Enter before the picker is up. While the terminal is still cooked, that Enter is queued as CR, or as LF when ICRNL has already translated it. zsh keeps ICRNL on at the prompt, so LF is the usual case there. Once the terminal is raw, an LF is a real Ctrl-J. The two cannot be told apart by their byte, only by when they arrived.

So `picker.Run` switches the tty to raw mode itself before Bubble Tea starts (`rawPending`). In the same step it reads the number of bytes already queued with the `TIOCINQ` ioctl. In non-canonical mode that count includes bytes received while the terminal was still canonical. The tty is then wrapped in `pendingReader`, which turns LF into CR only within that many bytes, so a typed-ahead Enter reaches the model as Enter. Every later byte passes through unchanged: an LF typed after the picker appeared is a real Ctrl-J and moves the cursor down.

Because our raw switch runs first, Bubble Tea saves our raw state and restores to it, and our deferred restore runs last and puts the original mode back. The Linux-only code is in `typeahead_linux.go`. Elsewhere `typeahead.go` holds a portable default that counts 0 bytes, so every LF is Ctrl-J. The same fallback applies when the ioctl fails: the picker still works, and a typed-ahead Enter then acts as Ctrl-J.

A terminal that hangs up while the picker is open reads as zero bytes. Bubble Tea's input loop takes that as the end of input and would leave the picker waiting for ever, so `pendingReader` turns it into an error. The picker ends with `picker: terminal hung up`, `pick` exits 1, and a hang-up is never taken as a choice or a cancel.

### Sections

A request can split its rows into titled sections, each with its own header (`PickRequest.Sections`, with the contract in [Picker sections](addon-protocol.md#picker-sections)). The rbt add-on uses them today: when a name could be a review request alias or a bug, `review update` and `review search` show the two kinds as two blocks, `── review requests ──` and `── bugs ──`, so the user can tell them apart.

The model in `internal/picker/model.go` keeps one flat haystack over every section's items, so one fuzzy pass ranks everything, and `sectionOf` maps a hit back to its section. The hits are then grouped by section, with the rank order kept inside a section and the sections in request order, and a section without a hit is not drawn. Each drawn section is a title line, its own header and its rows, and those lines scroll with the rows. When the cursor is on the first row of a section, the window starts no lower than that section's title line, so its title and header stay in view. Once the window starts inside a section, that section's title and header are pinned at its top (`pinned`), so the kind and the columns of every drawn row stay named however far the user scrolls. The pinned lines take lines of the window, and on a terminal too short for them the cursor row wins, the title being kept before the header.

Tab and Right jump to the first row of the next visible section, and Shift-Tab and Left to the previous one, wrapping around (`jumpSection`). Left and Right never moved inside the query line, so nothing was taken away from typing. While two or more sections are visible, the counter at the bottom adds `tab/←→ section`. With one, the hint is gone and the keys do nothing. Without a terminal, `picker.WritePlain` prints the same blocks, a `── title ──` line, the section's header and its rows, and leaves out a section the query empties. With the ASCII symbol set (`ui.symbols`, D-24) `picker.Options.ASCII` is set, and the title line is `-- title --` and the hint `tab/<- -> section`, in the picker and in the listing (`WritePlainWith`).

### Resolve or pick

Every command that takes the name of something that already exists follows one rule: an exact name runs at once, and anything else lets the user pick instead of failing. Each owner of names has its own resolver, and all three follow the same steps: `resolveOne` in `internal/repoaddon/edit.go` (`repo edit`, `repo rm` and `repo mv`), `resolveName` in `internal/rbtaddon/names.go` (rbt profiles, links, aliases and bugs, and `review update` through `resolveUpdateTarget`), and `pickAddon` in `internal/cli/addons_enable.go` (`addons enable` and `addons disable` without a name).

1. An exact name is the answer, and nothing is drawn. The repo add-on never acts on a fuzzy-only hit: it opens the picker over that one hit, because these commands change what is registered.
2. No name opens the picker over every candidate. A name that matches nothing prints one line that says so, then opens the picker over every candidate with an empty filter. Until the user types, the picker names the typed text on a faint line above the prompt, `no match for "..."`, at most 80 columns wide. Several matches open it over those, with the typed text as the filter.
3. With nothing to pick from, the command fails with exit 1 and draws nothing.
4. The picker answers with an ID, and the command looks it up among the candidates it offered. Any other answer is refused, so a confused picker can never make a command act on a name it did not offer. Esc or Ctrl-C exits 130 and changes nothing.
5. Without a terminal the picker cannot open. The core lists the candidates on stderr in the plain format, every candidate when the typed text matches none, and the command exits 75 (`PickExitNoTTY`) without changing anything. A script gets the choices and an exit code of its own, never a guess.

Removing asks first. On a terminal, `repo rm` and the rbt add-on's removals ask `[y/N]` (`confirmRemove` in `names.go` for rbt), and only `y` or `yes` goes on. Anything else removes nothing and says `nothing removed`. Without a terminal, an exact typed name is removed without asking, as before, so scripts keep working. A name that would have to be picked never is: the command exits 75.

### Forms and Ctrl-Z

Ctrl-Z would break a jump, so the picker and every form ignore it, the repo add-on's forms, the names form of `addons enable` and the `export --with-trees` checklist alike. The shared runner is `internal/formrun`. In raw mode the picker receives Ctrl-Z as a key, and `key()` in `internal/picker` makes it an explicit no-op. Returning `tea.Suspend` would stop core `run`, the add-on and the picker together, because they share one process group: the shell's job.

The generated function could then not apply the jump. Both bash and fish continue the function when its command stops and remove the directive file, and zsh runs the rest in a subshell.

Forms ignore Ctrl-Z in both of huh's modes. A full-screen form (raw mode) drops the key with a Bubble Tea message filter, `FormFilter` in `internal/formrun/form.go`. A line-mode form (`TERM=dumb`) runs on a cooked terminal with ISIG on, where Ctrl-Z is the kernel's suspend signal for the whole job.

So while a line-mode form is open, the runner switches the terminal's suspend character (`VSUSP`) off and drops the 0x1a byte from the lines it reads. On every way out it puts the saved character back first:

- submit, an error or the end of input;
- Ctrl-C, which cancels with exit 130;
- a panic in the form, recovered on the form's goroutine and raised again in `RunForm` after the restore;
- the quit key (`Ctrl-\`, SIGQUIT), SIGTERM or SIGHUP, which restore first. The runner then returns `InterruptedError` and the caller ends the process with 128 plus the signal number. The repo add-on words that line with the name the user typed.

The code is in `internal/formrun/suspend_linux.go` and `RunForm` in `form.go`. The runner starts catching those signals before it switches the character off, so no signal can find it off with nothing to put it back. `RunFormWith` also discards input typed ahead before the form appears (`flush_linux.go`) and refuses to open the form when it cannot, so a quick Enter never submits a form the user has not seen.

The profile forms (add, edit, the clone questions and the second-copy alias prompt) add the keys the user asked for with `profileFormFilter` in `internal/repoaddon/form.go`. It runs on the event loop before huh's text input sees a key. Up, Ctrl-K and Ctrl-P go to the previous field and Down, Ctrl-J and Ctrl-N to the next one, the same moves as shift+tab and tab. The filter makes the move itself and drops the key, so Ctrl-K never kills the rest of a prefilled value. Leaving a field downward is checked like huh's own Tab: an invalid field keeps the focus and shows its error. Enter submits from any field, but only after every field has passed its rule. Otherwise focus goes to the first invalid field, and nothing is submitted. The hint line of these forms comes from the same key lists: a small wrapper around `huh.Input` (`hintedInput`) overrides `KeyBinds`, because huh shows keys by field position and never shows the quit key, so its own footer would name keys that do not work. This key filter is separate from the multi-selects of scan and import, which keep `FormFilter` and huh's own keys, because they have no text input to protect.

## Signals and the bounded wait

Core `run` must not return before its add-on. The shell takes the terminal back as soon as core ends, and the add-on may still be restoring it. So core keeps waiting for the add-on when a signal arrives, within a bound.

Ctrl-C and the quit key reach the whole foreground process group, so the add-on already has them and core does not pass its own copy on. A SIGTERM or SIGHUP may have been sent to core alone, so core passes it on to the add-on, as `repo clone` does for git. The add-on can then restore the terminal before the shell takes it back (`internal/cli/run.go`).

The wait has a bound. The first SIGTERM, SIGHUP, SIGINT or SIGQUIT that core receives starts it. After at most 10 seconds (`addonKillGrace`), core sends SIGKILL to an add-on that is still running and returns 128 plus that first signal's number. An add-on that ignores the request, Ctrl-C included, therefore cannot hold the shell.

A SIGINT or SIGQUIT sent to core alone, for example with `kill -INT`, looks the same as the terminal's copy, because core and the add-on share a process group. Core does not pass it on, so it ends the add-on only through the kill at the bound.

A SIGKILL cannot be caught, so the add-on cannot restore the terminal after it. Core therefore snapshots the settings of its controlling terminal (`/dev/tty`, `internal/cli/tty_linux.go`) before it starts the add-on. It puts them back when the add-on ended by a signal, core's own SIGKILL included.

A normal exit is left alone. With no controlling terminal, or when core is not in the terminal's foreground process group, nothing is touched. Only when core itself is killed outright does the terminal stay as it was. Then `stty susp ^Z` puts Ctrl-Z back, as the [troubleshooting page](../site/en/troubleshooting.html) explains.

An add-on that ends by a signal cannot stop what it started either: the picker (`my-workspace pick`), a `git clone` or an editor. Those processes stay in the job's process group, but once core returns, the shell takes the terminal back and forgets the job, so no terminal signal reaches them any more. Left alone, an orphaned picker used to wake at the user's next keystroke, erase the prompt line and print an error, or wait for ever after the terminal was closed (UAT G-02-6).

For the length of the call, core makes itself a child subreaper (`PR_SET_CHILD_SUBREAPER`, `internal/cli/reap_linux.go`), so the add-on's orphans are re-parented to core instead of init. When the add-on ended by a signal, core first sends what is left SIGTERM, so the picker can switch off the keyboard modes and the hidden cursor it turned on, and an editor or git can clean up. What still runs after `leftoverGrace` (1 second) gets SIGKILL, and core reaps everything within `leftoverKillTimeout` (1 second more). Only then does it restore the terminal and return, so nothing the add-on started can draw over the shell's prompt. This also stops a background process that the add-on, or a tool it ran, started on purpose, such as an ssh ControlPersist master kept for later connections. A normal exit leaves the add-on's processes alone. Outside Linux there is no subreaper (`reap_other.go`), so nothing is stopped there. And when core itself is killed outright, nothing is left to stop them: an open picker then ends at the next keystroke in that terminal, erasing the prompt line and printing an error, or when the terminal is closed.

## Tab completion

Typing a function name and pressing Tab works in bash, zsh and fish. The shell holds only a small stub, and the core answers on every Tab, so nothing is cached in the shell. The add-on's side of the contract is in [Completion and help](addon-protocol.md#completion-and-help). This section follows the path through the core.

### The stubs

`initgen.Generate` writes the shared completer once, right after the entry function, and then one stub after each function. The shell's own template renders them (`RenderCompletePrelude`, `RenderComplete` and `RenderEntryComplete` in `internal/dialect`, the `complete-prelude`, `complete` and `complete-entry` templates in `internal/dialect/templates`). The shared part is `__mw_complete`, the only function that talks to the core. A stub is two lines: a function that calls it with the right hidden command, and the registration with the shell.

- The stub of an add-on function has the add-on name and the command id baked in and calls `__complete-fn <addon> <cmd-id> -- words...`. The shell looks nothing up.
- The stub of the entry function calls cobra's own hidden `__complete`, which completes the core's sub-commands, flags and local values. `registerCompletions` in `internal/cli/complete_entry.go` attaches the value completers: add-on names for `addons enable`, command ids for `addons rename`, shells for `init` and `hook`, and file ids for `config edit --file`. Cobra's default `completion` command is turned off, because init registers the completers itself.

Each shell registers its stubs its own way. bash uses `complete -F`, and fish uses `complete -c NAME -f -a` with a command that prints the candidates. zsh needs `compdef`, which exists only after the user's `compinit`, and the init line may come first. So `__mw_register` calls `compdef` when it exists. Otherwise it queues the name and installs one `precmd` hook, `__mw_complete_late`, which registers the queue at the first prompt and removes itself. Init never calls `compinit` itself.

### What the core does on a Tab

`__complete-fn` (`internal/cli/complete.go`) never fails and never writes to stderr. It parses the words the shell typed without evaluating anything (`dequote` follows each shell's quoting rules), loads `config.yaml` silently with the last good snapshot as fallback, and requires the add-on to be enabled, found and to declare the `complete` feature. It then runs the add-on's `__complete` verb through the hardened runner (`addon.RunComplete`) with the smaller of 500 ms and `core.addon_timeout`, keeps the candidates that start with the word under the cursor and prints them. The exact output format, the directive bits and the cleaning rules are in the [protocol page](addon-protocol.md#completion-and-help). Beyond the handshake set the call gets `KUBECONFIG`, `KUBERC` and `MW_KUBE_CLUSTER` from the terminal (`completeExtraEnv`). The kube add-on relays kubectl's own completion with that environment and puts `--context=<ctx>` of the active pinned cluster in front of the words (`relayWords`, by the wrapper's `activePinned` rule), unless the user typed a target flag, the verb is local-only or not known yet, or `kube.yaml` is unusable.

The entry function's completer never runs an add-on that is not enabled. When it needs an add-on's command ids or file ids it reads config and the manifest of an enabled add-on only (`loadedManifest`, through the manifest cache, so a hit runs nothing and a miss makes the bounded manifest call). An add-on that is off is never run, and it gets only what `config.yaml` already holds.

A candidate is data, never shell text, and every shell inserts it as one literal word:

- bash puts each candidate through `printf %q` into `COMPREPLY`, and reads the answer with `mapfile`, so a candidate holding `*` is never expanded as a glob.
- zsh adds them with `compadd --`, which quotes what it adds.
- fish prints one candidate per line to its own completion machinery.

A leading `~/` of a folder candidate stays unquoted, so the shell still expands it. Only the entry stub falls back to the shell's file completion, and only where cobra says files are expected.

### Live answers and new functions

The answer is live: the core reads config and the add-on's data again on every Tab. A profile added a second ago completes at once, and an add-on that was disabled stops completing even in a shell that is already open. A first Tab with a cold manifest cache is bounded by the same limit as the call itself, so it can come back empty but never hangs.

Which names have a stub is decided when init runs. After `addons enable` or `addons rename`, a new function name has neither its function nor its completer until a new shell starts, and the command ends with the same `exec $SHELL` hint for both. `TestCompleteLatency` in `test/shelltest` logs the median and the slowest of 15 answers on 200 profiles for each lane.

## Help and the user's names

The user chooses the function names, so every message an add-on prints must use them: `rp add` must never tell the user to run `repo add`. Usage text, errors, fix hints and picker titles are all built from the names in force, and the names flow one way, from the core to the add-on.

- **The core resolves them.** `initgen.ResolvedNames` returns, for one add-on, the command id to the name of the function that init defines for the shell. That is the user's override under `addons.<name>.commands.<id>`, else the manifest default. A name init would refuse for that shell is left out, so the add-on falls back to its own default text rather than naming a function that does not exist. It is a pure function of config and manifest.
- **The core hands them over.** `addon.NamesEnv` renders the map as the core-owned variable `MW_COMMAND_NAMES`. `run` sets it on every call. The core also sets it on `__doctor`, `__complete`, `__validate`, `__fill` and `__event`, and never on the handshake, `__init`, `__query`, `__export` or `__import`. An add-on cannot export it or `MW_UI` through a directive, and a value in the user's own environment is replaced.
- **The SDK reads them.** `Context.CommandName` returns the override, else the manifest default, else the id. An add-on never prints a literal default.

The same definition drives help and completion. `CommandSpec` in `pkg/addonsdk/help.go` describes one command's flags once. `Parse` answers `-h`, `--help` and a lone `help` with the usage on stdout and exit 0, `UsageError` prints three lines on stderr and exits 2, and `FlagCandidates` and `CompleteArgs` (`pkg/addonsdk/completeargs.go`) complete flags, flag values and positionals from the same spec. The usage text is always cleaned of control characters, because an error echoes what the user typed. Since help and Tab read one definition, they cannot drift apart.

The core's own help follows the same rule. `mw help` (`rootHelp` in `internal/cli/help.go`) prints cobra's list of core commands, then an `Add-on functions:` section built from the manifest of every enabled add-on under the names the user configured, with one problem line per add-on that cannot be loaded. The root command is called by the entry name, which is checked with `initgen.CheckName`, and falls back to `my-workspace` for a name that init would refuse. The `addons` listing has a FUNCTIONS column built the same way.

A picker request can carry a `Title`, and the core draws it as the first line. The repo add-on titles its pickers with the name the user typed, for example `go2: choose a repo`. `doctor` also warns, with exit 1 and never 3, about an enabled add-on that declares neither `help` nor `complete` (the `addons.features` check in `internal/doctor/core.go`), and `TestAddonConformanceHelp` proves every add-on of this repository with renamed commands.

## Enabling add-ons

`my-workspace addons enable NAME` (`internal/cli/addons_enable.go`) turns an add-on on by editing `config.yaml` for the user. Without a `NAME` it first asks which add-on, as in [Resolve or pick](#resolve-or-pick). It works in these steps:

1. It checks the name against the add-on charset (a usage error is exit 2) and loads `config.yaml` with `config.Load`. A broken file is exit 78 and "fix config.yaml first": a command that writes must not guess from the last good copy.
2. It finds the executable in the add-on directory and on `PATH` (`addon.Resolve`) and reads the manifest of the named add-on only, through the hardened `addon.LoadManifest` and its cache. Other add-ons are not run: their names come from their cached manifests (`loadOthers`). It then lists what the add-on adds, under the names it would get.
3. It checks every name it would define. `initgen.CheckName` runs for bash, zsh and fish whatever shell the user is in, because `config.yaml` is shared. It refuses a bad charset, an internal name, a builtin or reserved word, a word the generated code uses, the entry name, a name another add-on holds and a duplicate within the add-on. `internal/namecheck` adds the soft clashes that `doctor` also reports: a command on `PATH` (`PathCommand`, bounded), an alias in an rc file (`RCAliasFiles`, `FindAlias`) and a fish function file (`FishFunctionFile`). Hard clashes always refuse. A soft clash refuses unless the user passes `--allow-shadow` for that command id or answers `y` on a terminal, and with nobody to ask it stays refused. Nothing is asked or written while a clash stands.
4. On a terminal, without `--yes`, it asks y/N and then opens a form for the names with the defaults filled in, run by `internal/formrun`. A refused name reopens the form with what was typed, at most five times, and Esc leaves with nothing written. Without a terminal and without `--yes` it exits 1 and names `--yes`.
5. It writes through `patchConfig` under the file lock of `fsutil.UpdateFile`. The first try is a positional patch, `yamlio.SetScalar`, on the original bytes: it replaces or inserts the one scalar and leaves every comment, blank line and key order as it was, and writes `enabled: true` as a real boolean. It only accepts plain, safe scalars, so a value cannot inject YAML. It refuses a layout it cannot patch safely (a flow mapping with content, anchors, aliases or merge keys on the path, a multi-line scalar at the target, several documents, CRLF, tabs or a byte order mark) with `ErrUnsupportedLayout`, and it re-parses its own output and compares it with the original tree plus the intended change.
6. Both the old and the new bytes then go through `config.Load`, and the whole `Config` must equal the old one plus exactly the intended edits. If it does not, nothing is written. When the positional patch gave up, the fallback edits the node tree (`yamlio.SetPathTagged` and `MapSetTagged`, which tag booleans and strings correctly) after saving the old file into a backup folder. It keeps comments and key order but normalises blank lines, and the command says so and names the backup.
7. It ends with `open a new shell or run 'exec $SHELL'`, because functions are defined when init runs.

For a wrap that fails closed, enable also writes `fail_closed: true` into its wraps block (`failClosedEdits`, also for an add-on that is already enabled) and records the add-on in `failclosed-wraps.json` (`initgen.SaveFailClosedEntry`). `addons disable NAME` flips `enabled` the same way, keeps the add-on's commands and settings, and drops that record entry. `addons rename NAME id=new` writes one command name through the same path, with the same clash check, against the ids of the manifest.

## Editing config files

`my-workspace config edit [ADD-ON] [--file ID]` (`internal/cli/config_edit.go`) opens one of the user's files in their editor and checks what came back. The user's side is on the [configuration page](../site/en/configuration.html).

1. It picks the target. With no add-on it is `config.yaml`. With an add-on, the targets are its settings block in `config.yaml`, opened at the line of `addons.<name>.settings`, then the files its manifest declares, else `<name>.yaml` when that exists. The settings block comes first. With several targets it opens the core's picker (`picker.RunWith`, the call `pick` makes) titled `which file of add-on <name>?`, unless `--file` names one. Esc or Ctrl-C exits 1, and without a terminal the choices are listed on stderr and the command exits 1, so no editor starts without an answer. A declared path is resolved and must stay inside the config directory.
2. It copies the file into a backup session in the state directory. If nothing changed, that folder is removed again.
3. It starts the editor with `formrun.RunEditor`: `$VISUAL`, else `$EDITOR`, else `vi`, split into an argument list and run directly, never through a shell. SIGINT and SIGTERM are caught while it runs, so the core outlives the editor and can still check the file.
4. It checks the result. `config.yaml` goes through `config.Load`. An add-on's file goes through the add-on's `__validate` verb (`addon.RunValidate`), described on the [protocol page](addon-protocol.md#editable-files-and-validation). A `__validate` call that itself fails only reports that the file was not validated, so a hung validator cannot trap the user.
5. A broken file prints the line and asks `[e]dit again, [r]estore the backup, [k]eep it`. Restore writes the backup bytes back through `fsutil.UpdateFile`, or removes a file that did not exist before. Keep exits 1. An answer it does not know is asked again up to three times and then means keep, and an editor that was interrupted is checked and reported without a question (exit 130).

Everything goes to stderr and stdout stays empty. Without a terminal the command exits 1, names the file and writes nothing.

Before the editor opens, the file is completed, so the user sees every key with a short comment, even the ones they never set:

- For `config.yaml`, `fillConfigYAML` adds every missing fillable core key and the missing settings keys of each enabled add-on whose manifest is in the cache. No add-on is run for that. A core key is fillable (`Fill` in `config.KnownKeys`) only when its blank loads exactly like an absent key, so `schema` and `core.addon_timeout` are never filled. A setting's comment is its `summary` from the manifest. The edits go through the same verified `patchConfig` as `addons enable`. A broken file is opened as it is, a complete one stays byte for byte, and a failed fill is one warning.
- For an add-on's file, the core sends `__fill` when the add-on lists the `fill` feature, and the add-on writes the keys under its own lock ([Filling editable files](addon-protocol.md#filling-editable-files)). The core only reports the answer, and the editor opens whatever happened.

Filling happens only on a write. Every core write to `config.yaml` (`addonSession.write`, behind `addons enable`, `addons disable` and `addons rename`) adds the missing fillable keys too, and the add-ons fill the keys of an entry they write anyway (`fillEntry` in the rbt add-on, `fillProfileKeys` in the repo add-on). A read never writes. Loading, listing, jumping, completion and `doctor` leave every file as it is, so a command that only looks never changes a file behind the user's back.

## Display options

The `ui:` section of `config.yaml` sets the theme, colours, symbols and the picker's rows, layout, prompt, cursor and marker. A display preference must never stop a shell from starting, so the section is read with more tolerance than the rest of the file.

- `internal/config/ui.go` parses `ui` from the YAML node tree one key at a time. The field is tagged `yaml:"-"`, so the typed decode never sees it. An invalid value gives one warning that names the key path and the line, never the value, and only that option keeps its default. A section of the wrong type warns once and keeps every default. A duplicate key still breaks the file, as everywhere else.
- `Config.UI` travels in the last good snapshot. An older snapshot decodes to an empty UI, and `WithDefaults` restores the defaults.
- `pick` reads the section with `config.LoadUI` (`loadPickUI` in `internal/cli/pick.go`), prints no warnings and falls back to the defaults on any problem. `pickerOptions` turns it into `picker.Options`, and `picker.NewWith` and `RunWith` draw with them. The old constants are now the values of `DefaultOptions`. The cursor must be one grapheme of width 1 or 2, checked in both `config` and `picker`, so a cursor cannot misalign the rows or carry an escape. `NO_COLOR` still wins, because the colour profile strips whatever a theme draws.
- Symbols come from `config.ResolveSymbols`: the `ui.symbols` setting, else the locale (the first non-empty of `LC_ALL`, `LC_CTYPE` and `LANG`, with unset meaning POSIX). Unicode gives `→ ✓ ! ✗` and ASCII gives `-> ok ! x`. The doctor report uses the same marks (`doctor.Marks`), and the core hands the resolved set to every add-on in the core-owned variable `MW_UI` (`addon.UIEnv`, set by `run`). The SDK exposes it as `Context.Symbols` and falls back to the unicode set when an older core sets nothing.
- An add-on's own display options are that add-on's settings, not `ui`. The repo add-on's `columns` setting is parsed by `repoaddon.ParseColumns`, which falls back to the default set with one warning for an unknown name.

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

With `--with-binaries`, the running core and the programs of the exported add-ons go into the bundle too, for this machine's operating system and CPU. With `--with-trees`, the working folders the user picks go in as well, byte for byte, and the bundle is written as a stream. That path has its own section, [Working trees in a bundle](#working-trees-in-a-bundle).

Add-ons never see the password. The environment of every lifecycle call comes from an allow-list (`addon.LifecycleEnv`) and is not copied from the user's shell.

## Importing a workspace

`my-workspace import FILE` (`internal/cli/import.go`, then `portable.Import`) is the longest flow, because it changes the user's files. Everything that can fail cheaply is checked before the first write. It works in these steps:

1. It gets the password, asking once on the terminal, and opens the bundle. A wrong password, a damaged, newer or oversize file, and any file that does not match its checksums end the import with exit 1. Nothing has been written at that point.
2. It merges `config.yaml`. When this machine has none, the bundle's copy is written as it is. Otherwise `MergeConfig` adds only the keys that are missing and keeps the user's value for every other key, which the report names. The result must pass the normal config loader before it is written, so an import cannot leave a config that breaks shell start.
3. It installs the programs the bundle carries, if any, through the consent gate `installPrograms` in `internal/portable/consent.go`. A program for another operating system or CPU is refused. The gate plans which add-on programs this machine lacks and asks once, naming them, through `ImportOptions.Confirm` on `/dev/tty`, or it takes `--yes`. It writes the programs only after a yes. Without one it writes none of them (the action is `hold`), so neither this import nor a later shell start can run them. A dry run (`--dry-run`) asks nothing. The program of an add-on that is disabled in the resulting `config.yaml` is never written, so the question names only programs that will run, and `import --resume` asks about it once the add-on is enabled. Each file's size and checksum are checked right before it is written. An installed program is never replaced. The core is copied when it is missing and is never run.
4. For each add-on in the bundle, in name order, it asks whether the add-on can take its data now. It must be enabled, installed, loadable and have an `import` hook. If not, the data is set aside as [pending add-on data](../site/en/glossary.html#pending-add-on-data) and the report says what to do. An add-on whose program was held is kept this way with the reason `its program from the bundle was not confirmed`. This check is `addonStep` in `internal/portable/step.go`, shared with `import --resume`. That command (`Resume` in `internal/portable/pending.go`) runs the same consent gate, limited to the programs of enabled pending add-ons that are not installed, and it never installs the core.
5. Every other add-on gets `__import`, run as a pass-through: the user's terminal is handed over and there is no deadline. The request travels on descriptor 3 and the result comes back on descriptor 4, so the add-on can use the terminal to talk to the user. The call also carries the flags (`--dry-run`, `--yes`, `--no-clone`) and a backup folder to copy every changed file into. The details are in [The import call](addon-protocol.md#the-import-call).
6. It puts the shell hook back for the shells the bundle recorded, or the ones named with `--shell`, that exist on this machine. The core plans each change and shows the exact preview first. It applies a change only after `--yes` or a `y` on the terminal. [The shell hook in rc files](#the-shell-hook-in-rc-files) describes how.
7. It reports what happened, one line per add-on and per change. Without a terminal and without `--yes`, it does only the safe part and says in one line what it skipped. An import that changes nothing prints `import: nothing to change`.

Step 5 is the one place where the core gives the terminal away. `runPassthrough` in `internal/cli/run.go` starts the add-on in a process group of its own. On a terminal, that group becomes the foreground group. The suspend key is switched off for the call, so Ctrl-Z cannot stop the add-on. Signals sent to the core are passed on to the whole group.

When the add-on ends, for any reason, the core sends SIGKILL to what is left of its group, so a `git clone` that it started cannot outlive the call. Then the core takes the terminal back and puts the settings it saved before the call. If it cannot take the terminal back, it prints `import: could not take the terminal back`. The `run` command keeps the shared group described in [Signals and the bounded wait](#signals-and-the-bounded-wait).

The repo add-on does the real work for step 5 (`internal/repoaddon/import.go`). It merges the bundle's profiles with `Store.Merge`, backs up `repo.yaml` once before the first change, and clones the repositories that are missing. The clone code is the same `cloneInto` that `repo clone` uses, with `GIT_ALLOW_PROTOCOL` limited to `file:git:http:https:ssh`. A clone never writes into a directory that already exists, and a repository that is still missing is offered again by the next import. A repository whose working tree travels in the bundle is not cloned at all: [Working trees in a bundle](#working-trees-in-a-bundle) describes how the core restores it.

An import ends with one of these exit codes:

| Exit code | Meaning |
| --- | --- |
| `0` | Everything done, or skipped for lack of a terminal. |
| `1` | A wrong password, a bad bundle, or at least one add-on, clone or hook step failed. |
| `2` | A usage problem, such as `import` with no `FILE` and no `--resume`. |
| `75` | A password is needed and there is no terminal and no `MW_BUNDLE_PASSWORD`. |
| `78` | The bundle's or this machine's `config.yaml` cannot be used. |
| `128` plus a signal | The user or a signal ended the import. Earlier steps stay done and are reported. |

## Working trees in a bundle

A working tree is a whole folder, `.git` and ignored files included, that the user chooses to carry in the bundle with `export --with-trees[=id,...]`, for example a repository that exists nowhere else. The add-on only declares the folder. The core packs and restores the bytes itself, so tree data never travels in a JSON answer. The rules an add-on follows are on the [protocol page](addon-protocol.md#working-trees). This section follows the core's side.

### Export

1. The core sets `ExportRequest.Trees` only under `--with-trees`. The add-on answers with declarations, and `validateDecls` in `internal/portable/trees.go` keeps one only when its id is unique, its path is absolute and a real folder, and the folder lies below the home or the add-on's work root, compared by real location. The rest are skipped with a warning.
2. `selectTrees` picks the declarations the user asked for. On a terminal, a bare `--with-trees` opens a checklist (`chooseTrees`, run by `formrun.RunForm`) with the size of each folder, a live total and the tick drawn with `ui.picker.marker`.
3. `checkSpace` compares the sum of the chosen trees with the free space where the bundle is written (`space_linux.go`, one `statfs` call). It refuses when less than the sum plus a 64 MiB margin is free. It warns when less than the sum plus the largest tree plus the margin is free, because the last tree's spool and its bundle bytes exist side by side for a moment. The other platform file, `space_other.go`, reports that it cannot tell, and then there is no check.
4. `packTree` writes each folder as an uncompressed PAX tar into a spool file with mode 0600 and hashes it while writing. Symlinks stay symlinks, hard links become separate files, and sockets, pipes and devices are skipped with a note. An unreadable file stops the whole tree, so a tree in a bundle is never silently incomplete. One progress line per repository shows the work, and Ctrl-C stops with exit 130 and removes the spools.
5. `secrets.ScanTreeFile` (`internal/secrets/files.go`) looks at the files of every tree for secret-looking names and content. `export` and `inspect` list the kind and the place of each, never a value, and the files are neither changed nor left out.
6. The manifest has to list the size and sha256 of every tree before the first tree byte, which is why every tree is spooled first. `bundle.WriteStream` writes the other entries, then `trees/NNNN.tar` for each tree, checking each against its declared size and hash. A bundle with trees is format 2 with `min_reader` 2, and one without stays format 1. A reader that predates trees reports a newer-format error instead of misreading it.

### Import

1. The first pass is the usual one, with `bundle.ReadStream`. It verifies every checksum and drops the tree bytes, so nothing is written before the whole bundle is known to be intact.
2. Each add-on gets `ImportRequest.Trees`, the ids the core will restore, and must not clone those. It answers `ImportResult.Trees` with the folder each tree belongs in. The core keeps only targets whose id it asked for and whose path is absolute and clean (`addonStep` in `internal/portable/step.go`).
3. `restoreTrees` (`internal/portable/restore.go`) reads the bundle a second time. It extracts each tree through `os.Root` into a hidden folder named `.mw-tree-*` next to its target (`extractToTemp`). Extraction accepts only clean relative names, folders, regular files and symlinks, masks modes to 0777, never writes through a symlink and refuses sparse files. Only when that second read has verified too does `placeTree` rename the folders into place. A checksum mismatch, a stream error or Ctrl-C removes every hidden folder.
4. A folder that already exists is never overwritten silently. With `--yes`, with `--dry-run` or without a terminal, the tree is skipped and reported. On a terminal, `askTree` in `internal/cli/import.go` asks per tree to skip, to restore beside it as `<dir>.imported` (then `.imported.2` up to `.imported.9`) or to overwrite. Only an explicit `o` or `overwrite` overwrites. Enter, the end of input and three unknown answers all mean skip.
5. An overwrite moves the old folder into the import's backup session with `backup.Session.MoveIn`, and only after the new tree has been unpacked and the second read verified. A failed placement moves it back, and a move across devices is refused (`backup.ErrCrossDevice`).
6. When an add-on cannot take its data now, `import --resume` keeps a copy of the bundle without the trees (`slimBundle`).

## Installing

The installer is the core itself. `my-workspace install` copies the running binary into place, places the chosen add-ons, writes an [install record](../site/en/glossary.html#install-record) and offers the shell hook. Later, `addons install`, `addons uninstall` and `uninstall` change what is there. The user's side is in [Install and shell setup](../site/en/install.html), and how a release is built and published is in [Releasing](workflow.md#releasing).

The code has three homes. `internal/install` holds the pieces with no command line: layout, versions, sources, downloads, placement and the record. `internal/embedded` gives access to the [embedded add-ons](../site/en/glossary.html#embedded-add-on) a release core carries. The commands live in `internal/cli` (`install.go`, `addons_install.go`, `addons_uninstall.go`, `addons_list.go` and `uninstall.go`), with their shared glue in `install_common.go`.

### The release side

`tools/release` is a small Go program with one subcommand per step. A release build runs them in this order:

1. `stage` builds each add-on for the host and reads its `__manifest`, and refuses a name, version or protocol that does not match. `example` is never staged. Then, for each CPU, it builds the add-on as `build/addons/my-workspace-<name>_<version>_linux_<arch>` and writes the embed payload: `internal/embedded/assets/linux_<arch>/my-workspace-<name>.gz` and an `index.json` with the sha256 and size of the uncompressed bytes.
2. GoReleaser (`.goreleaser.yaml`) builds the core for both CPUs with the build tag `embedaddons`, `CGO_ENABLED=0`, `-trimpath` and `-X main.version`.
3. `flatten` copies each core from GoReleaser's build folder to its release name, after checking it against `checksums.txt`.
4. `manifest` hashes every core and add-on again, checks each against `checksums.txt` and writes `manifest.json`. Its `released` time comes from `SOURCE_DATE_EPOCH`, so the bytes repeat.
5. `installsh` stamps the two built-in addresses into `install.sh`. Each must be empty or an https address (http only for `localhost`) with no credentials and no shell-special characters.
6. `collect` copies exactly the release files into the output folder, hashing each one again.

With the `embedaddons` tag, `internal/embedded` embeds only its own CPU's payload (`embed_amd64.go`, `embed_arm64.go`). Without the tag (`embed_off.go`) a dev build embeds nothing: `Index` reports no payload and `Open` returns `ErrNotEmbedded`. A clean checkout therefore builds and tests with no staged files. `assemble` runs the steps for one CPU and builds the release fixtures of the Docker test image, and `make build-embedded` runs `stage` and one `go build`.

`install.sh` is the bootstrap of the one-command install. It is POSIX sh and checks the system is Linux on amd64 or arm64. It takes `MW_INSTALL_SOURCE`, else the versioned built-in address when `MW_VERSION` is set, else the latest one. It refuses a plain http source unless the host is `localhost`, `127.x.y.z` or `::1`. It downloads the core and `checksums.txt` with curl or wget and checks the sha256. For an https source curl follows redirects to https only and needs TLS 1.2, and GNU wget gets `--https-only`; busybox wget has no such option, so it cannot be pinned. The download is kept in a folder under `$TMPDIR` (default `/tmp`). When the core cannot be started (exit 126 or 127) it says so and suggests another `TMPDIR`, because hardened machines often mount `/tmp` noexec. Only then does it run `my-workspace install`, passing the user's flags, with stdin from `/dev/null`, `MW_INSTALL_SOURCE` set, and the core's exit status as its own.

### Installing the core

`runInstall` in `internal/cli/install.go` decides everything before it writes anything:

1. `openInstallEnv` resolves the layout with `install.ResolveLayout`. The core goes to `<prefix>/bin/my-workspace`, with `~/.local` as the default prefix. Add-ons go to `<prefix>/lib/my-workspace/addons`, the folder an installed core also searches (`paths.CoreAddonDir`), unless `MW_ADDON_DIR` is set. A `--prefix` must be absolute and must not be `/`.
2. It loads the record and picks the add-ons (`addonSet`). `--addons a,b|all|none` is taken as given. Without the flag, a re-install keeps the recorded set, a first install on a terminal shows a checklist of the embedded add-ons, and a first install without a terminal installs the core only.
3. It works out each change. A core already at the target is adopted: its version comes from the record when the record describes that path, else from `<core> version`. That call has a 2-second limit and its own process group (`install.ExistingCoreVersion`).
4. `install.Compare` names each step: new, repair, upgrade, downgrade, or replace when a version is unknown. A downgrade asks y/N, and without a terminal it needs `--yes`, else exit 2.
5. Under the whole-operation lock, `.install.lock` in the state directory, it copies the core with `install.InstallCore`, places each add-on and writes the record once. The core goes to a temporary file in the target folder and is renamed into place. A symlink at the target is replaced, not written through, and nothing is copied when the target already is the running file.
6. It enables each add-on through the code of `addons enable` and offers the hook. When `<prefix>/bin` is not on `PATH`, it prints the line to add (`install.PathLine`). It ends with `open a new terminal (or run exec $SHELL) to get the new functions`.

The hook is planned for the installed core's path, not for the file that ran `install`, which is often a download. It goes through the same `planHooks` and `applyHooks` as `hook install`, for `$SHELL` and every shell that has an rc file, or for the `--shell` list.

Under root (effective user id 0) the installer writes only under the prefix, which is meant for shared folders such as `/usr/local`. The record is neither read nor written, and the lock lives in the add-on directory. No add-on is enabled, no hook is offered and nothing in root's home changes, because those belong to each user.

### Installing and removing add-ons

`install`, `addons install` and a re-install all place an add-on in the same three steps:

1. **Obtain** (`install.Obtain`). The embedded copy wins when it is the wanted version: the version after `@`, else the core's own. The source is not touched then, so this works offline. Otherwise the core opens the [install source](../site/en/glossary.html#install-source) once and reads its `manifest.json`. It refuses an add-on the source lacks, another version, a protocol this core does not support (`protocol.Supported`) or a `min_core` newer than this core. Then `FetchVerified` downloads the file and checks it against both `checksums.txt` and the manifest.
2. **Place** (`install.PlaceAddon`). The bytes stream into a private staging folder, `.mw-stage-*` inside the add-on directory with mode 0700, and are hashed as they are written. A wrong sha256 is refused before anything runs. Only then is the file made executable and run once with `__manifest`, which must report the same name, a supported protocol and the wanted version. Then it is renamed over the target, and the staging folder is removed on every path.
3. **Record and enable.** The record entry is written under the lock. Enabling goes through `runAddonsEnable`, the code of `addons enable`, and each `--allow-shadow` id goes to the add-on that has it. A refused enable is only a note: the add-on stays installed and the command exits 1.

`addons uninstall` checks everything first. Each name must be managed: a record entry, or a file in a managed folder. `ManagedDirs` are the add-on directory, the core-relative folder and the folder of every recorded add-on (one installed with `--prefix` is recorded with its real path), and `RemoveAddon` removes files only from them, checking each entry with `Lstat`. An add-on found only on `PATH` is refused and never removed. Under the lock it then disables the add-on through `addons disable`, removes the file, deletes data for `--purge` and drops the record entry. If only some copies can be removed, it says which ones stay, exits 1 and keeps the record entry.

`--purge` deletes only the files the add-on declares in its manifest that resolve inside the config directory and are regular files. Each one is checked again right before it is deleted, and only after a y/N or `--yes`. `addons list` reads the record, the managed folders, `PATH`, `config.yaml` and the embedded index. It never runs a disabled add-on and never uses the network.

### Where downloads come from

A download happens only when the wanted version is not embedded. `install.ResolveSource` takes the first non-blank of `--from`, `MW_INSTALL_SOURCE`, `core.install_source` and the built-in `install.DefaultSource`, which is set at release time and empty in a dev build. With none, the command stops with `no install source; use --from, MW_INSTALL_SOURCE or core.install_source`. The source is opened lazily, so a command that needs no download never reads it.

`install.ParseSource` first replaces `{version}`, then turns the value into one of three kinds behind one `Source` interface:

| Kind | Value | How it is read |
| --- | --- | --- |
| URL | an `https://` address (`http://` only for a loopback host) with a host, and no query or fragment | `GET` of the base address plus a release file name. A name or password in the address is dropped. |
| DIR | an absolute folder | Through `os.OpenRoot`. Only regular files are opened, never a symlink or a FIFO. |
| FILE | a `.tar.gz` or `.tgz` of a release folder | Extracted once into a private temporary folder (`mw-source-*`), then read like a DIR. |

Downloads are capped and timed. A binary may be at most 128 MiB (`MaxBinaryBytes`), `checksums.txt` and `manifest.json` at most 1 MiB (`MaxMetaBytes`), and one download gets 10 minutes. An archive is refused for a link, a device, an absolute or `..` name, more than 256 entries or more than 1 GiB in all.

The HTTP client is a clone of Go's default transport, so the usual proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY`) apply and loopback is never proxied. It needs TLS 1.2 or newer, never skips certificate checks, follows at most 10 redirects and refuses a step from https back to http. A plain http source is refused unless its host is loopback (`localhost`, `127.0.0.0/8`, `::1`, decided by `config.LoopbackHost`), and so is a redirect to one, because one origin serves the checksums, the manifest and the binary and the add-on is run once it is checked. Messages show an address only cleaned of credentials, query and fragment (`install.CleanSource`), and never a redirect target.

### Uninstalling

`my-workspace uninstall` (`internal/cli/uninstall.go`) first plans and prints everything it would remove, then asks y/N. Without a terminal it needs `--yes`, else it exits 2 and changes nothing. Under the lock it removes, in this order:

1. the hook block in the rc files of bash, zsh and fish, through `planHooks` and `applyHooks`, with a backup of each file. A failed rc write stops the uninstall before anything else goes, and a hand-written init line is reported and left alone;
2. every installed add-on, from the record and the managed folders;
3. the cache entries it knows, `manifests/` and `init-last-good-*.json`, then the cache folder if it is empty;
4. the install record;
5. with `--purge`, the config folder and the state folder, except `<state>/backups`;
6. the core, last.

`--purge` has its own y/N and needs `--yes` without a terminal. Before anything starts, `purgeGuard` checks each folder, also after following symlinks. It refuses `/`, the home folder and any folder above it, the shared folders in the home such as `.config` and `.local`, and an `XDG_*` base folder itself. The rc backups always stay, because they are the user's way back.

A shell that is still open keeps its old functions until it is restarted. Its wrappers fall through once the core is gone: `rbt` prints `core binary not found; running the original rbt` and runs the real one, so the original commands stay reachable.

### The install record and the release manifest

The install record is `installed.yaml` in the state directory. Only the installer commands write it, always under a lock, atomically and with mode 0600. Every component has the same fields. `source` is `self`, `embedded`, a cleaned address, `dir:<path>` or `file:<path>`. An abbreviated example:

```yaml
# Written by my-workspace install; do not edit.
schema: 1
core:
  version: 0.1.0
  path: /home/user/.local/bin/my-workspace
  sha256: <64 hex digits>
  source: self
  installed_at: 2026-01-01T00:00:00Z
  protocol: 1
  os: linux
  arch: amd64
addons:
  repo:
    version: 0.1.0
    path: /home/user/.local/lib/my-workspace/addons/my-workspace-repo
    sha256: <64 hex digits>
    source: embedded
    installed_at: 2026-01-01T00:00:00Z
    protocol: 1
    os: linux
    arch: amd64
```

`install.LoadRecord` reads a missing file as an empty record with `schema: 1`. A broken file, a missing `schema` or a newer one is an error that names the file, and `UpdateRecord` refuses such a file before it changes anything. `addons list` and the Install section of `doctor` (`internal/doctor/install.go`) read the record. `doctor` hashes the recorded files and never runs them.

The [release manifest](../site/en/glossary.html#release-manifest) is `manifest.json`, published with every release. `install.MarshalManifest` writes it with sorted keys and two-space indent. Here only the linux/amd64 entries are shown:

```json
{
  "addons": {
    "repo": {
      "files": {
        "linux/amd64": {
          "name": "my-workspace-repo_0.1.0_linux_amd64",
          "sha256": "<64 hex digits>",
          "size": 4194304
        }
      },
      "min_core": "0.1.0",
      "protocol": 1,
      "version": "0.1.0"
    }
  },
  "core": {
    "files": {
      "linux/amd64": {
        "name": "my-workspace_linux_amd64",
        "sha256": "<64 hex digits>",
        "size": 8388608
      }
    }
  },
  "protocol": 1,
  "released": "2026-01-01T00:00:00Z",
  "schema": 1,
  "version": "0.1.0"
}
```

`install.ParseManifest` reads `schema` first: a missing one is refused, and a newer one gives `newer than this my-workspace understands`. It accepts only the platforms `linux/amd64` and `linux/arm64`, and every file name must be the release name for its platform. Unknown fields are ignored, so a later release can add some.

The two files are designed to meet. A later update check, which does not exist yet, needs no change to either: it compares the manifest's `version` and each add-on's `version`, `protocol` and `min_core` with the record's entries, and verifies a download with the manifest's sha256.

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
| `rbt.yaml` | config | The rbt add-on's profiles, default profile and repo links. It is the add-on's own file (`MW_ADDON_CONFIG`). |
| `rbt.reviews.yaml` | config | The rbt add-on's bugs and review request aliases, next to `rbt.yaml` in the config directory. |
| `rbt/state.json` | state | The repos where the user declined the rbt link offer. It is a convenience, so a missing or bad file is only a warning. |
| `rbt-caps.json` | cache | Whether each rbt program accepts `--api-token` for each verb, keyed by its path, size, modification time, verb and `rbt --version` line, trusted for 24 hours. Only a profile with an `api_token` makes it written. |
| `kube.yaml` | config | The kube add-on's cluster registry and policies (`MW_ADDON_CONFIG`). Every write goes through `App.editRegistry`: locked, checked before and after, mode 0600, comments kept. |
| `kube/<name>.yaml` | config | The kubeconfig copies the kube add-on owns (`kube add --copy`), mode 0600. An export carries them encrypted. |
| `kube/state.json` | state | The cluster that `kc --global` last pointed `~/.kube/config` at, with `kube/global.lock` taken around the switch. |
| `kube/prompt.tsv` | state | The prompt index that `mw_kube_prompt` reads at every prompt, rewritten under `kube/prompt.lock`. |
| `failclosed-wraps.json` | state | The fail-closed wraps, their commands and the prompt of each add-on, as it last loaded, so a shell start where it cannot load still defines refusing stubs. The next good start rebuilds it, so export does not carry it. |
| `init-last-good-<shell>.json` | cache | The last good init script and effective config for one shell. |
| `manifests/<name>.json` | cache | The cached manifest or deterministic failure of one add-on executable. The entry carries a generation number (`manifestCacheGen`, 7 now), so a manifest cached before a field existed is read again. |
| `backups/<timestamp>/` | state | Old copies of every file that an import, `doctor --fix`, `config edit` or an `addons enable` fallback changed, and any working tree folder an import overwrote: `core/`, one folder per add-on and `rc/<shell>/`. It is created by the first copy and never deleted by the tool. |
| `pending/` | state | Data of add-ons that could not take it at import time. It holds one encrypted copy of each bundle, `<hash>.mwbundle`, and an index, `pending.json`, with no values in it. `import --resume` applies it. |
| `installed.yaml` | state | The install record: the version, path, sha256, source and protocol of every file the installer placed, described in [The install record and the release manifest](#the-install-record-and-the-release-manifest). Only the installer commands write it, and they take the whole-operation lock `.install.lock` in the same folder. `uninstall` removes the record. |

Only regenerable data lives in the cache directory. Backups and pending data are the user's safety net, so they live in the state directory and nothing deletes them automatically.

## Safety principles

These principles hold everywhere in the code. A change that bends one needs extra care in review.

- Shell code is generated in one place (`internal/dialect`). Names and values reach a shell only through its quoting functions, and a user-chosen function name is checked again right before it is spliced into code.
- Add-ons are opt-in and are never executed unless enabled. Discovery only reads directory entries and file modes.
- A program from a bundle is installed and run only after the user's yes (`--yes`, or `y` on the terminal). Without one it is not written at all, so nothing can run it later, and `import --resume` asks the same question.
- The shell never breaks: configuration problems become warnings, a last good replay or the entry function alone.
- The real command is always reachable. A wrapper falls back to the original command at every step before the add-on starts, passes nested calls straight through and never starts the original twice. In override mode an escape-hatch function that never involves the core keeps the original one word away, and side-by-side mode leaves the original untouched. A wrap that fails closed refuses instead of falling back, and its escape hatch is then the way to the original.
- The production guard fails safe. Whatever the guard cannot read or identify (a broken `kube.yaml`, an ambiguous argument, an unknown target, no terminal to confirm on) counts as production and ends in a typed confirm or a block, never in an unguarded kubectl. The confirm reads only from `/dev/tty` in the foreground, so no pipe can answer it.
- stdout is the data channel and stderr is for people. Init prints only the script on stdout, and add-on progress goes to stderr.
- Everything printed from files the user might have pasted from elsewhere is stripped of control characters, and credentials in remote URLs are shown redacted.
- Protocol calls are bounded in time, size and input, and they all go through the one hardened runner in `internal/addon`: its own process group, a size cap and a deadline. Completion and validation use it too. The interactive `run` is the one deliberate exception, bounded by its directive file caps instead.
- Completion is data, not code. The core cleans every candidate, and the shell inserts each one as a single literal word through its own quoting, so a hostile name cannot run or expand.
- User files are read through guards: regular file, owned by the user, size capped. Writes are atomic or locked.
- Import and `doctor --fix` never overwrite what the user already has without asking. Each file is copied into a backup folder before it changes, existing values win a merge, and a second run changes nothing.
- Working trees never overwrite silently. An existing folder is skipped unless the user types `o` for that one folder on a terminal, and then the old folder is moved into the backup only after the new tree has been unpacked and verified. Extraction goes through `os.Root` into a hidden folder and never writes through a symlink.
- Config writes are verified. `addons enable` and its siblings patch the user's file in place, load the old and the new bytes with the normal loader and write only if the result is the old config plus exactly the intended edit. `config edit` backs the file up first and offers to restore it. The entries the tool writes are full: `Store.Add`, `Store.Merge`, `Store.Update` and `Store.UpdateEach` write all eight keys in `profileKeys`, and `addons enable` and its siblings write `enabled`, `commands` and every key the manifest declares in `settings`. These edits only insert, so a value already in the file never changes, and an empty value loads like an absent key.
- No secret value is printed. Reports name the kind and the place of a secret, and the bundle password comes only from `MW_BUNDLE_PASSWORD` or the terminal, never from an argument. An rbt `api_token` is shown as `****` through the one helper `maskToken`, reaches rbt only when the probe says rbt accepts it, and leaves the machine in an export only with `--with-rbt-tokens`. Every write of `rbt.yaml` goes through `fsutil.UpdatePrivateFile`, so the file is mode 0600 from its first byte, whatever mode a hand-made file had, and doctor warns about a token in a file others can read.
- Filling a file never changes a value. Missing keys are added blank with a comment only when the tool writes anyway or right before `config edit` opens the file, and a read never writes.
- A command never guesses a name it is about to act on. An exact name runs, anything else goes through the picker, and without a terminal the command lists the choices and exits 75.
- Nothing from a release runs before its sha256 is checked. `install.sh` checks the core before it starts it, and every add-on is checked while it streams into a private staging folder, before its `__manifest` runs. The installer removes files only from its managed folders, and under root it writes nothing outside the prefix.

## Related pages

For package-by-package detail see the [package map](packages.md). The add-on contract is in [Add-on protocol and SDK](addon-protocol.md) and, from the author's side, in [Add-on authoring](../site/en/authoring.html). How all of this is tested is in [Testing](testing.md). The rules for new code are in [Conventions](conventions.md) and [Workflow](workflow.md), and the [glossary](../site/en/glossary.html) explains every project term in plain words.
