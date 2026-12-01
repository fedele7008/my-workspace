# Add-on protocol and SDK

> 한국어: [addon-protocol.md](ko/addon-protocol.md)

Read this page before you change how the [core](../site/en/glossary.html#core) talks to [add-ons](../site/en/glossary.html#add-on), or the Go SDK that add-ons are built with. It shows where each part of that conversation lives in the code and which rules keep old add-ons working. If you only want to write an add-on, [Add-on authoring](../site/en/authoring.html) is the page for you; this one does not repeat it.

## Where the protocol lives

The core is the `my-workspace` binary, and an add-on is a separate executable that plugs into it. The [protocol](../site/en/glossary.html#protocol) is the set of rules the two follow when they talk. Use this table to find the package you need to change.

| Concern | Package |
| --- | --- |
| The contract: version, verbs, ops, variable names, types, exit codes, limits | `pkg/protocol` |
| The add-on side: environment, directives, verb dispatch, `Pick`, `Query`, `DecodeSettings` | `pkg/addonsdk` |
| Finding add-ons, asking for their manifest, validating and caching it, and the lifecycle calls | `internal/addon` |
| Parsing and validating directives, and the safe write to the shell's file | `internal/directive` |
| Init generation and function naming | `internal/initgen` |
| Shell rendering and quoting | `internal/dialect` |
| `run`, `query`, `pick` and `notify` commands | `internal/cli` |
| The `export`, `import` and `inspect` commands | `internal/portable` |
| The bundle file: format, encryption and its limits | `internal/bundle` |
| The `doctor` command | `internal/doctor` |

## The core side

The core does the same few jobs for every add-on, in this order. It finds the executable, asks it what it offers, checks every change it asks for, and turns those changes into shell code. This section covers the first two jobs; the next sections cover the rest.

### Discovery and enabling

`internal/addon` searches the add-on directory first, then each absolute, non-empty `PATH` entry. It looks for a regular file named `my-workspace-NAME` with an execute bit. Relative and empty `PATH` entries are skipped on purpose, so a "current directory on `PATH`" setup can never plant an add-on. `Resolve` and `Discover` only read directory entries and file modes; they never execute anything.

Finding an add-on does not enable it; the config does. `internal/initgen` loads only add-ons whose entry has `enabled: true`, and `run` and `query` check it again. So a disabled or unlisted add-on is never executed, not even to read its manifest.

### Manifest handshake and cache

The [manifest](../site/en/glossary.html#manifest) is the JSON an add-on prints to describe itself: its name, protocol version and commands. The manifest handshake is the first call the core makes: it runs the add-on with `__manifest` and reads that JSON back.

`__manifest`, `__init`, `__query`, `__export` and `__doctor` all go through one runner, `runHardenedIn`. It gives the add-on its own process group, which gets SIGKILL when the deadline (`core.addon_timeout`) passes. The add-on also gets a closed stdin or the request, a discarded stderr, and a stdout writer that cancels the call at the size cap. Do not add a second way to start an add-on for protocol calls.

`ParseManifest` is strict where a mistake would be dangerous and lenient elsewhere:

- The protocol must be a supported integer, and the name must equal the config key.
- Commands must be non-empty, with valid, unique ids and default names.
- Each `provides` entry must start with the add-on's own name.
- Each `files` entry needs a valid, unique id and a safe path, with at most 16 entries (see [Editable files and validation](#editable-files-and-validation)). `features` is kept as given.
- Each `settings` entry is a hint, not a rule: one without a valid, unique `key`, with an unknown `type`, or past the 64th (`usableSettings`, `protocol.MaxSettings`) is dropped and the manifest stays valid, so an add-on that declares something newer keeps working. This differs from `files`, where a broken rule rejects the whole manifest. The strict check that protects `config.yaml` is where the keys are written.
- Each `wraps` entry needs a `command` that matches `^[A-Za-z0-9._-]{1,64}$`, and no command may be listed twice (see [Wrapped commands](#wrapped-commands)).
- A `wraps` entry may also set `fail_closed` to `true`, which makes its wrapper refuse instead of falling back (see [Failing closed](#failing-closed)).
- The optional `prompt` must have the kind `kubeconfig` and an `index` path under the add-on's own state directory (see [Prompt segments](#prompt-segments)). Anything else rejects the whole manifest, because the path is spliced, quoted, into a shell function.
- Each `events` entry must be spelled like a capability, `<sender>.<word>`, and no event may be listed twice (see [Events](#events)).
- Unknown fields are ignored.

The optional `lifecycle` field lists the [lifecycle verbs](../site/en/glossary.html#lifecycle-verbs) the add-on answers: `export`, `import` and `doctor`. `HasLifecycle` is the one place that reads it. An absent list, or a value the core does not know, never matches, so the core never sends that verb.

The optional `settings` field lists the keys of the add-on's own settings, each as `{"key": "work_root", "type": "string"}`. The type is `string`, `bool` or `list`, and a key matches `^[a-z][a-z0-9_]{0,63}$`. The core uses the list for one thing: when it writes `addons.<name>` in `config.yaml` (`addons enable`, `addons rename` and `addons disable`), it also writes every declared key under `settings` with an empty value, `""` for `string`, `false` for `bool` and `[]` for `list`. It never changes a value that is already there, never checks settings against the list and never reads a value through it. A core that does not know the field ignores it. The repo add-on builds the list from the struct it parses its settings into, `repoaddon.SettingKeys`, so a new setting cannot be forgotten.

A setting may also carry an optional `summary`, one line that says what the key does: `{"key": "work_root", "type": "string", "summary": "folder that holds your clones"}`. The core writes it as the comment of the line it adds, `work_root: "" # folder that holds your clones`. A key that is already there keeps its line and gets no comment. `usableSummary` in `internal/addon/manifest.go` trims the text and drops a summary that is longer than 80 characters (`protocol.SettingSummaryMax`), is not valid UTF-8 or holds anything `matcher.Sanitize` would remove. Like the rest of `settings` it is a hint: a bad summary is dropped and the setting stays. `config edit` uses the same list too. Before it opens `config.yaml`, it adds the missing settings keys of every enabled add-on whose manifest is in the cache (`fillConfigYAML`), and it never runs an add-on for that. The repo add-on declares one for each of its settings (`settingSummaries` in `internal/repoaddon/settings.go`, checked by `TestSettingSummaries`), so its keys are written with a comment. The rbt add-on declares no settings.

The optional `features` field lists what the add-on implements: `help`, `complete`, `validate` and `fill` (see [Completion and help](#completion-and-help) and [Filling editable files](#filling-editable-files)). The core ignores values it does not know, so `features` is kept as given and read where it is needed, for example by `doctor` and by the completion path.

Failures that will repeat for the same executable are cached: invalid, oversize, misnamed or incompatible manifests. Timeouts and exec failures never are. The cache key is the path, size, modification time, inode, protocol version and `cache`. A cache hit is parsed again under the running core's rules.

The `cache` number counts the shapes the manifest has had. A core that adds a manifest field raises it. An entry written before the field existed then misses, and the add-on is asked again, so it can declare the new field. The number is `manifestCacheGen` in `internal/addon/manifest.go` and is 7 now: 1 was the shape without `lifecycle`, 2 added it, 3 added `features` and `files`, 4 added `settings`, 5 added `events`, 6 added the settings' `summary` and 7 added `prompt` (and covers the wraps' `fail_closed`). A manifest cached before a field existed misses once, and an add-on that now declares it is read again, so a new summary reaches `config.yaml` without the user doing anything.

### Completion and help

Help and Tab completion are part of the contract. The user types a name of their own choosing and expects `-h` and Tab to work after it. [Add-on authoring](../site/en/authoring.html) is the author's side of this section.

Every function gets a small completer stub. `internal/dialect` renders it from the shell's own template (`RenderComplete` for an add-on function, `RenderEntryComplete` for the entry function), and `initgen` writes it after the function. A stub only hands the line to the shared `__mw_complete` function with a hidden command:

- An add-on function calls `__complete-fn <addon> <cmd-id> -- words...`. The add-on name and command id are baked into the stub, and the core resolves everything again on every Tab, so a disabled add-on stops completing even in a shell that is already open.
- The entry function calls cobra's own hidden `__complete`, which completes the core's sub-commands, flags and local values. `registerCompletions` in `internal/cli` attaches the value completers, and cobra's own `completion` command is turned off. Only this stub falls back to the shell's file completion, and only where cobra allows files.

`__complete-fn` (`internal/cli/complete.go`) never fails and never writes to stderr. It prints one line per candidate, `value` or `value<TAB>description`, and a last line `:N` that carries cobra's directive bits (1 error, 2 no space, 4 no file completion). On any failure it prints only `:1`, and the shell offers nothing. It works in this order:

1. It parses the words the shell typed without evaluating anything. `dequote` follows each shell's quoting rules and never expands a variable, a command substitution, a glob or a tilde.
2. It loads `config.yaml` silently, and falls back to the shell's last good snapshot when the file does not parse. The add-on must be enabled and found.
3. It reads the manifest through the cache and requires the `complete` feature.
4. It sets `MW_COMMAND_ID` and `MW_COMMAND_NAMES` on top of the handshake environment, and calls the add-on.
5. It keeps only the candidates that start with the word under the cursor. The add-on may send more, but the core filters again.

The call itself is `<exe> __complete <cmd-id> -- words...`. The words are the arguments after the function name, up to and including the word under the cursor (an empty string for a new word), already dequoted. Stdin is `/dev/null`. The add-on answers one JSON value, `{"candidates":[{"value":"..","description":".."}],"no_space":false}`, where `no_space` asks the shell not to add a space after a sole match, as for a folder that continues. `addon.RunComplete` runs it under the hardened runner with the smaller of 500 ms (`addon.CompleteTimeout`) and `core.addon_timeout`, so a Tab comes back with candidates or with nothing.

A completion call also gets the terminal's `KUBECONFIG`, `KUBERC` and `MW_KUBE_CLUSTER` when they are set, on top of the handshake environment (`completeExtraEnv` in `internal/cli/complete.go`). The kube add-on relays Tab to kubectl's own completion, and that must ask the cluster this terminal uses, not the one `~/.kube/config` points at. `MW_KUBE_CLUSTER` names the terminal's cluster, so the relay can add the context that cluster is pinned to, as the guard does. The `__manifest` handshake never gets them, because the manifest cache is keyed by the executable and not by a terminal. Add a name to that list only when a completion really depends on it: every name on it reaches every add-on that answers `__complete`.

An answer is data, never shell text, and it ends up in the user's command line, so the core cleans it before it relays anything. It keeps at most 1000 candidates. It drops a candidate whose value is empty, longer than 200 characters, changed by `matcher.Sanitize` (a control character, an escape, invalid UTF-8) or holding a tab or a newline. A description has its tabs and line breaks turned into spaces, is sanitized and is cut at 200 characters. The shell stub then inserts each value as one literal word, never as code. A failure has the usual shape (`timed out after`, `exit status N`, `answer larger than 256 KiB`, `answer is not JSON`) and never repeats text the add-on printed.

Two manifest features say what an add-on implements. `help` means every command answers `-h`, `--help` and `help` as the only argument with its usage on stdout and exit 0, and answers a usage mistake with three lines on stderr and exit 2. `complete` means the add-on answers `__complete`. The SDK adds `complete` to the printed manifest by itself when `Handlers.Complete` is set, and an add-on declares `help` itself.

Two checks keep the contract honest. `internal/doctor` shows one warning, `addons.features`, for an enabled add-on whose manifest does not declare `help`, `complete` or both. A warning makes doctor exit 1 and never stops the add-on: its functions are defined as for any other. The conformance suite `TestAddonConformanceHelp` in `test/shelltest` runs every add-on that ships in this repository (the `confAddons` table) through `-h`, `--help`, `help`, a bad flag and `__complete`, with the user's own names in the environment. A new in-repo add-on adds a row to that table.

### Wrapped commands

A wrapped command is one the user already types, such as `rbt`, that an add-on takes over. The add-on does its own work first, and then the real command runs. The rbt add-on wraps `rbt` this way. This section is the contract. [Add-on authoring](../site/en/authoring.html#wrapping-a-command) is the author's side, and [Wrapped commands in the architecture page](architecture.md#wrapped-commands) follows one call from the keyboard to the real program.

An add-on declares what it wraps in the manifest:

```json
{"wraps": [{"command": "rbt", "summary": "applies rbt profiles"}]}
```

`command` is the name of the real program. It must match `^[A-Za-z0-9._-]{1,64}$` and may be listed once, and `summary` is optional. A bad `wraps` entry rejects the whole manifest, as a bad `provides` entry does.

The wrapper is found by a naming convention, not by another field. The manifest command whose `id` equals the wrapped command is its wrapper: the rbt add-on lists a command with the id `rbt` next to its `wraps` entry for `rbt`. `wrapOf` in `internal/initgen/names.go` makes the match. A wrap with no command of that id defines no function. Because a command id may use only lower-case letters, digits, `_` and `-`, a wrapped command with an upper-case letter or a dot in its name cannot have a wrapper yet.

The user decides how the wrapper is installed, in `config.yaml` and never in the manifest. Two keys live under `addons.<name>.wraps.<command>`:

| Key | Meaning |
| --- | --- |
| `mode` | `override` (the default) or `side-by-side`. Any other value skips the whole wrap, and `config.yaml` loading warns about it. |
| `original` | The name of the escape-hatch function in override mode. The default is the wrapped command plus `-ordinary`, for example `rbt-ordinary`. |

In override mode, the wrapper takes the wrapped command's own name, and a second function, the escape hatch, keeps the real command reachable. In side-by-side mode the real command stays untouched and the wrapper is named `<command>-enhanced`, such as `rbt-enhanced`. No escape hatch is defined then, because the real command is still just `rbt`. In both modes `addons.<name>.commands.<id>` renames the wrapper like any command, and the name passes the same checks as every function name.

Init generates two kinds of function for a wrap, in `internal/dialect` for all three shells:

- The wrapper (`RenderWrap`) does what a plain add-on function does, and adds two fallbacks that need nothing from the core. When the core binary is not executable, or no temporary directive file can be made, it prints one line on stderr and runs the real command with the arguments unchanged. Otherwise it calls `my-workspace run --wrap <command> <addon> <command-id> -- args`.
- The escape hatch (`RenderWrapOriginal`) only runs the real command, looked up when it is called, and never involves the core. It still works when the core binary is broken.

`run --wrap` is the core half of the wrapper, and it is what keeps a broken add-on from costing the user their command. `--wrap` is a hidden flag, an interface between the generated function and the core. It is not meant to be typed, and its value must match the same charset as a wrapped command (a usage error, exit 2, otherwise). Without it, `run` fails with its own exit codes. With it, every failure before the add-on starts ends in the real command instead:

- the directories or `config.yaml` cannot be used,
- the add-on is not enabled or cannot be found,
- the core cannot find its own binary,
- the directive channel cannot be created,
- the add-on process cannot be started.

The fallback (`wrapFallback` in `internal/cli/run.go`) prints one line, `my-workspace: <command>: <reason>; running the original <command>`. It then replaces the core process with the real command through `syscall.Exec`, with the original arguments and the environment minus the directive file. It finds the command with `exec.LookPath`, so only a file on `PATH` counts: never a shell function, which would be the wrapper itself, and never a relative `PATH` entry. When the real command cannot be run either, `run` exits 127 (not on `PATH`) or 126 (the exec failed).

The rule has one edge. Once the add-on has started, its own exit status is the answer, and it is never a reason to fall back, because the real command may have run already and running it twice is worse than a failure. A wrapping add-on must therefore own its panics, and do its risky work before it starts the real command.

The escape-hatch name reaches the add-on through `MW_COMMAND_NAMES`. In override mode, when init really defines the hatch, the compact JSON carries one more key next to the command ids: `"<wrapped command>.original"`, for example `{"rbt":"rbt","review":"review","rbt.original":"rbt-ordinary"}`. A command id cannot contain a dot, so the key never clashes with one. `ResolvedNames` leaves it out in side-by-side mode, and when the hatch name is dropped because another claim of the same add-on or the entry function holds it or it fails the checks of the user's shell. An older core never sends it. So an absent key means "no hatch function".

In the SDK, `Context.OriginalName(cmd)` returns the hatch name, or `command <cmd>` when the key is absent. That string reaches the real command from every shell. An add-on builds every message that tells the user how to skip the wrapper from `OriginalName`, never from a literal such as `rbt-ordinary`.

One more rule protects a user who moves to another machine. An import must not switch on a wrapper for a command the new machine does not have, because the wrapper would fall back on every call. `wrapGuard` in `internal/portable/step.go` runs after each add-on's own import step. It applies when the import itself wrote the add-on's `enabled` key into `config.yaml`; a value the target already had wins and is never touched. It reads `wraps` from the add-on's manifest, so it works for any add-on, and looks up each wrapped command on the target's `PATH` (`namecheck.PathCommand`, at most 500 ms per command). When one is missing, it sets `addons.<name>.enabled` to `false` through the import's backup session, keeps the file's comments, and prints one line that names the command. The add-on's data is imported as usual. When the file cannot be patched, the import says so, with the edit to make by hand, and counts a failure. A dry run writes nothing and says what would happen. See [The import call](#the-import-call) for the call itself.

### Failing closed

Everything above describes a wrap that falls back: when the core or the add-on cannot run, the real command runs anyway. That is right for `rbt`, where the add-on only adds convenience. It is wrong for a wrap that guards something: the kube add-on's `kubectl` guard must never let a production write through because the guard itself could not start. A wrap that sets `fail_closed` refuses instead:

```json
{"wraps": [{"command": "kubectl", "summary": "guards production clusters", "fail_closed": true}]}
```

The field is `Wrap.FailClosed` in `pkg/protocol/protocol.go`. It changes nothing while everything works: the wrapper still calls `run --wrap`, and the add-on still decides. It changes what a failure does, at three layers, and each layer refuses on its own:

1. **The generated function.** For a fail-closed wrap `internal/dialect` renders the `wrap-failclosed` template of the user's shell instead of `wrap`. When the core binary is not executable, it prints a refusal and returns 127. When no directive file can be made, it prints a refusal and returns 1. It never runs the real command itself. Otherwise it calls `run --wrap <command> --fail-closed <addon> <command-id> -- args`. When the user has an escape hatch, the refusal names it on a second line.
2. **The core's `run`.** The hidden `--fail-closed` flag is valid only together with `--wrap` (a usage error, exit 2, otherwise). It turns every fallback before the add-on starts into a refusal (`wrapRefuse` in `internal/cli/run.go`), with the failure's own exit code: 78 when the directories or `config.yaml` cannot be used, 127 when the add-on is not enabled or not found, 70 when the directive channel cannot be created, and 1 when the core cannot find its own binary or cannot start the add-on.
3. **The add-on.** Once it has started, the add-on is the guard, and it must block on every internal failure: a panic, a file it cannot read, a target it cannot resolve. The kube add-on turns a panic into `internal error; refusing to run kubectl` and exit 1, blocks when `kube.yaml` is broken, and treats a target it cannot identify as production. The core cannot check this duty, so a fail-closed add-on must test it.

The refusal from `run` is two lines on stderr: `my-workspace: <command>: <reason>; refusing to run <command>` and `my-workspace: <command> fails closed; see: my-workspace doctor`. The first line is split in two when it would pass 80 columns. The real command never starts, and no directive file is left behind.

One more case comes before any of these layers exists. When the add-on does not load at shell start, init has no manifest, so it would define no wrapper at all, and the real `kubectl` would run unguarded. To prevent that, init keeps a record, `<state>/failclosed-wraps.json` (`internal/initgen/failclosed.go`):

```json
{"schema":1,"addons":{"kube":{"commands":[{"id":"kubectl","default_name":"kubectl","summary":"kubectl with the production guard"}],"wraps":[{"command":"kubectl","summary":"guards production clusters","fail_closed":true}],"prompt":{"kind":"kubeconfig","index":"kube/prompt.tsv"}}}}
```

Each add-on that loads updates its own entry: its fail-closed wraps, the commands that are their wrappers and its `prompt`. An add-on without a fail-closed wrap has its entry deleted, and so has an add-on that `config.yaml` does not enable, so the record names only add-ons that are on. The entries of enabled add-ons that did not load are kept, which is the point of the record. `addons enable` writes the entry as well (`initgen.SaveFailClosedEntry`), so the record names an add-on before its first shell start, and `addons disable` drops it. The file is written atomically with mode 0600, only when its bytes change, and never created to hold nothing.

Shells often start together (a tmux or terminal session restore). A shell start that would change the record reads it again under `<state>/failclosed-wraps.lock` and writes the update of what it read there, so no start loses another's entry. It waits at most 300 ms for the lock (`fsutil.WithLockWait`) and otherwise skips the update until the next start; a start that changes nothing takes no lock.

The record lives in the state dir and does not travel. What travels is a mark in `config.yaml`: `addons enable` writes `fail_closed: true` into `addons.<name>.wraps.<cmd>` for each manifest wrap that fails closed, also into an existing wraps block and for an add-on that is already enabled. Init treats a marked wrap as failing closed (`config.Config.MarkedFailClosed`, `initgen.WrapFailsClosed`), so a migrated machine or a wiped state dir still gets the stub. The mark can only add fail closed: `false` or no value leaves it to the manifest. Doctor warns `kubectl is not marked fail_closed in config.yaml` (`addons.failclosed-mark`) for a loaded add-on whose fail-closed wrap lacks it.

When an enabled add-on fails to load and has an entry or a marked wrap, init defines a refusing stub for each of its fail-closed wraps (`dialect.KindRefuse`, the `wrap-refuse` template). The stub needs neither the core nor the add-on. It says that the add-on did not load and that the command is refused, names the escape hatch when there is one, and returns 1. Init also prints two lines per stub, `<name> refuses until it loads (fails closed)` and `see: my-workspace doctor`, each within 80 columns, and `doctor` reports an `addons.stub` warning with the fix. A declared prompt gets a stub too, which prints a red `[k8s:?]`, so a prompt that calls it keeps working (see [Prompt segments](#prompt-segments)).

Init also covers a shell start where `config.yaml` says nothing usable, because an unknown config must mean guarded. A file that cannot be read, or one that does not parse with no last-good snapshot, gives the entry function plus the stubs of every add-on in the record, under default names. A replayed snapshot gets the stubs of every recorded add-on that its config does not enable or whose `--fail-closed` wrapper its script lacks. The panic path appends the record's stubs too. None of these starts updates the record.

Name resolution never drops a fail-closed wrapper over a config mistake. For a wrap that fails closed, an unknown `mode` reads as `override` (`wrapMode`). In a collision the fail-closed wrapper or its stub keeps the name and every other claimant is dropped with `"<name>" stays with add-on <addon> (it fails closed)` (`failClosedKeeper`); of two fail-closed claims the first by config path keeps it.

A record that cannot be used (not a regular file the user owns, larger than 64 KiB, bad JSON or another schema) counts as empty, and init warns `cannot be used (...); stubs only from config.yaml` when a stub was needed. Such a record is rebuilt only by a shell start in which every enabled add-on loaded, so the rebuild misses no entry, and a record of a newer schema is never rewritten. The record holds nothing secret, so export and migration do not carry it; the `config.yaml` mark is what travels. The way out of a refusing stub is to fix the add-on, to use the escape hatch, or to disable the add-on (`my-workspace addons disable kube`): a disabled add-on gets no stub.

The rbt add-on does not set `fail_closed` and keeps its fallback. Set it only on a wrap whose whole job is to stop something, and weigh the cost: while the add-on is broken, the user's own command refuses until they use the escape hatch.

## Directive validation and rendering

You change this code when you add a directive op or a rule about environment names. A [directive](../site/en/glossary.html#directive) is one change an add-on asks the shell to make, such as `cd` or setting a variable. Validation is all or nothing: if one directive is invalid, none is applied. It also depends on context. At init, `cd` and `path_remove` are rejected, because init text may be replayed later from the last good snapshot.

Environment names are checked against three lists in order: shell-control names, the core's own `MW_` names, then the `MW_<ADDON>_` namespace. Core names come before the namespace, so an add-on named `state` cannot touch `MW_STATE_DIR`. When you add a protocol variable, add it to `coreNames` in `internal/directive`.

Rendering goes through `internal/dialect`, the only place that quotes values. POSIX quoting (`QuotePOSIX`, for bash and zsh) and fish quoting (`QuoteFish`) are separate, because fish's single quotes follow different escape rules. In a run, `PATH` operations fold into one assignment built from the inherited `PATH`. At init, each `path_prepend` renders as a shell-side form that is safe to run twice.

`Finalize` writes the result to the shell's temporary file. It refuses a file that is not a regular, caller-owned, empty file, opens it without following symlinks and never truncates it.

## Init generation

Every new shell runs the init script, so a mistake here shows up in every terminal the user opens.

`initgen.Generate` is the only producer of the init script. It must stay a function of three inputs: the configuration, the add-ons' manifests and their `__init` answers. It must never write to the config directory, and it puts diagnostics on stderr only, as one-line warnings. After a panic it must recover and define only the [entry function](../site/en/glossary.html#entry-function), the function that hands everything to the core.

`resolveNames` decides the function names in fixed steps. It collects every claim, and drops a name claimed twice for all claimants. Each remaining name then passes a fixed list of checks: allowed characters, the core's internal names, the shell's builtins and reserved words, and words the generated code calls bare. The first check a name fails skips that one function with a warning. The order never depends on map or add-on order.

### Prompt segments

A prompt segment is a shell function the user calls from their own prompt to show add-on state, such as the active cluster. An add-on cannot supply shell text, because the core renders every function. So the add-on declares the segment and the core renders it from a template of its own:

```json
{"prompt": {"kind": "kubeconfig", "index": "kube/prompt.tsv"}}
```

The field is `Manifest.Prompt`, a `PromptSpec` in `pkg/protocol/protocol.go`, and `checkPrompt` in `internal/addon/manifest.go` validates it. `kind` must be `kubeconfig` (`protocol.PromptKubeconfig`), the one kind the core has a template for. `index` is a path relative to `MW_STATE_DIR`: clean, under `<add-on name>/`, matching `^[a-z0-9][a-z0-9._/-]{0,63}$` and without a `..` element.

Init defines the function under a fixed name, `mw_<add-on name>_prompt` with each `-` turned into `_` (`mw_kube_prompt`), from the `prompt-kubeconfig` template of the user's shell. The user puts it into `PS1`, `PROMPT` or `fish_prompt` themselves; init never does. A name the entry function or another generated function already holds stays theirs, and init prints one warning, `<name> not defined: the name is taken`.

The add-on keeps the index current. The kubeconfig index has one line per registered cluster, with five fields separated by a tab and the path last:

```
name<TAB>prod (0|1)<TAB>color|-<TAB>global (0|1)<TAB>absolute kubeconfig path
```

A `-` stands for an empty field, because the `read` of bash and zsh collapses empty fields between tabs. `global` is `1` on the cluster `~/.kube/config` points at. The kube add-on writes `<state>/kube/prompt.tsv` atomically with mode 0600, under its own lock, after every change to `kube.yaml`, `state.json` or `~/.kube/config`. It writes the path exactly as `kc` exports `KUBECONFIG`, so the function can compare strings.

The function decides on every call, from the terminal's own state:

- With `KUBECONFIG` set, it looks for the line whose path equals it as a string. A list (a value with `:`) is unknown.
- Without it, it matches `~/.kube/config` against each path by inode and adds `*` after the name, because the terminal follows the global cluster. A line whose `global` is `1` wins a tie.
- When several lines share the path, the name in `MW_KUBE_CLUSTER` wins. Two matches and no winner, no match, or a missing or unreadable index all show a red `[k8s:?]`: an unknown cluster, treated as production.
- A production line shows `[k8s:PROD name]` in red, and another line uses its colour. `NO_COLOR` turns colour off, and `--ps1` wraps the colour codes so the line editor of bash or zsh counts the width right.

The function must never start a program, because it runs at every prompt. It uses shell builtins only and reads the index on every call, so it never shows a production flag that has since been switched on as off. There is one exception: fish before 3.5 has no `path resolve`, so the fish function runs `readlink` to follow the `~/.kube/config` link. Keep this rule when you change a template. Also keep the cluster name rule `^[a-z0-9][a-z0-9._-]{0,63}$`: it is what makes a name safe inside a zsh prompt with `PROMPT_SUBST`.

When the add-on fails to load, the record of [Failing closed](#failing-closed) still holds its `prompt`. Init then defines a stub from the `prompt-refuse` template, which reads nothing and prints a red `[k8s:?]` whenever there is a `KUBECONFIG` or a `~/.kube/config`. A new prompt kind needs a template in each of the three shells and a new constant: it is a core change, never something an add-on can bring.

## run, query and pick

These are the hidden commands that generated functions and add-ons call.

- `run` is the one interactive pass-through. It is a deliberate exception to the limits on protocol calls, and relies on the caps on the directive file instead. With the hidden `--wrap <command>` flag it is also the entry of a [wrapped command](#wrapped-commands).
- `query` passes a capability question from one add-on to the add-on that answers it. It routes by the part before the first dot, and the provider must be enabled and list the capability. It sets `MW_QUERY_DEPTH=1` on the provider call, so queries cannot chain.
- `pick` draws the [picker](../site/en/glossary.html#picker), the interactive list for choosing one candidate, on `/dev/tty` only. It sanitizes every string it draws. A request can split its rows into sections (see [Picker sections](#picker-sections)).
- `notify` is the event fan-out. An add-on tells the core that something happened, and the core tells the add-ons that listen for it. [Events](#events) has the rules.

### Picker sections

A pick request can group its rows under titles, each group with columns of its own. The rbt add-on uses this when a name could be a review request alias or a bug: aliases and bugs then appear as two blocks, and the user sees which is which. [Picker sections in Add-on authoring](../site/en/authoring.html#picker-sections) shows the request from the author's side. This section is about the code behind it.

The field is `PickRequest.Sections`, a list of `PickSection` values in `pkg/protocol/pick.go`. Each has a `title`, a `header` and `items`, and each item keeps the fields of a flat request:

```json
{"title": "review update: which review request or bug?",
 "sections": [
   {"title": "review requests", "header": ["alias", "id", "server", "bugs"],
    "items": [{"id": "r:login", "cells": ["login", "#4521", "rb.example.com", "JIRA-1240"], "search": ["login"]}]},
   {"title": "bugs", "header": ["bug", "requests", "title"],
    "items": [{"id": "b:JIRA-1240", "cells": ["JIRA-1240", "2", "second login bug"], "search": ["JIRA-1240"]}]}
 ]}
```

`internal/cli/pick.go` reads the request, and `internal/picker` does the rest in four steps:

1. `picker.Validate` checks it. With `Sections` set, the top-level `header` and `items` are ignored. Each section needs a header of 1 to 8 columns (`PickMaxColumns`), each item one cell per column of its own section, IDs must be unique across all sections, and `PickMaxItems` (10000) counts the items of every section. An error names the section, as in `pick request section 1 item 0 repeats an id`, and `pick` exits 1 before it draws anything. A flat request is checked, and its errors are worded, exactly as before sections existed.
2. `picker.Sanitized` copies the request field by field through `matcher.Sanitize`, section titles, headers and cells included. IDs stay verbatim, because they are returned and never drawn. A field added to `PickRequest` or `PickSection` must be copied there too, and `TestSanitizedKeepsEveryField` fails until it is.
3. `picker.Normalize` turns a flat request into one section without a title, so the model and the listing have a single code path. `picker.Count` counts over every section, and an empty request still fails with `nothing to pick`.
4. Without a terminal, `picker.WritePlain` prints the listing on stderr and `pick` exits 75 (`PickExitNoTTY`). Each section with a matching row gets a line `── title ──`, its own header and its rows, with column widths of its own. A section the query leaves empty is left out, title and header included. When the query matches nothing at all, every row is listed, as for an empty query, because an add-on pre-fills the query with the name the user typed wrong, and without a terminal the listing is the only way to see what they could have meant.

In the picker itself (`internal/picker/model.go`) the filter runs over one flat list of every section's items, and `sectionOf` maps each hit back to its section. Hits keep their rank inside a section and sections keep the request order, and a section without a hit is not drawn. Tab and Right jump to the first row of the next visible section, Shift-Tab and Left to the previous one, both wrapping around (`jumpSection`). Left and Right never moved inside the query line, so they were free for this. The counter at the bottom adds `tab/←→ section` only while two or more sections are visible. With one, the keys do nothing.

A core that predates `Sections` does not know the field. It reads such a request as one without a header and exits 1 with its header error. No fallback is built for that case, because the core and the add-ons in this repository ship in one release. An add-on that must also run under an older core sends a flat request.

### Picker tones

A pick item may carry a `tone`. It is `""`, drawn as before, or `danger` (`protocol.ToneDanger`), which draws the row in red unless it is the cursor row, which keeps the selected look. `kc` marks production clusters this way:

```json
{"id": "prod-eu", "cells": ["prod-eu", "PROD", "api.prod-eu.example.test"], "search": ["prod-eu"], "tone": "danger"}
```

The field is `PickItem.Tone` in `pkg/protocol/pick.go`. `picker.Validate` refuses any other value (`item N has an unknown tone`), so a later tone can never be read as an old one. `cleanItems` copies the tone unchanged, because it is never drawn as text.

Colour is only a hint. `NO_COLOR` and the listing without a terminal draw text, so put the meaning in a cell too, as `kc` does with its `PROD` column. A core that predates `tone` ignores the field and draws the row plainly, so the request still works there.

### The repo.list capability

`repo.list` is the repo add-on's second capability, next to `repo.resolve`. It lets another add-on ask which repos are registered, for example to check that a name it stored still exists. It is asked like any capability, through `my-workspace query repo.list`, and shares the 64 KiB `QueryLimit`.

The request is always `{}` (`RepoListRequest`; `null` is accepted too, and anything else is an error). The answer is a `RepoListResponse`: the registered repos in `repo.yaml` file order.

```json
{"profiles": [{"alias": "p72", "dir": "prod-7.2", "project": "prod", "version": "7.2", "path": "/home/you/work/prod-7.2"}],
 "truncated": false}
```

- `path` is absolute. A repo's effective name is its `alias`, else its `dir`. That is the name other add-ons keep, and the name the `repo.renamed` event carries.
- There is no remote. `repo.resolve` returns the remote with any password replaced by `***`, but `repo.list` has no remote field at all. A remote URL can carry a credential, and a list answer goes to other add-ons.
- The answer never passes `QueryLimit`. The repo add-on keeps 256 bytes in reserve, and when the list would not fit it stops at the last whole entry and sets `truncated` to `true`. A consumer is therefore never handed a cut entry or a silently short list. When `truncated` is `true`, a consumer must not conclude that a repo is missing from the list. The rbt add-on skips its dangling-link check then.

## Events

An event is how one add-on tells the others that something happened, without knowing who listens. The sender never calls another add-on. It tells the core, and the core calls every enabled add-on that asked to hear about it. One event exists today, `repo.renamed`, sent by the repo add-on and heard by the rbt add-on.

### The design rule

This rule shapes everything else on this page, so read it first.

- **Delivery is at most once.** The core calls each listener one time and never retries. An event sent while a listener is disabled, not installed, broken or slow is lost for that listener.
- **Events are hints, and stored state is the truth.** A sender stores its own change before it sends anything. A listener keeps its own state in its own files. Nothing may depend on an event arriving.
- **Every listener must be able to reconcile from stored state.** If a listener can be wrong after it missed an event, it needs a way to notice and fix that from what is stored. The rbt add-on does it through `my-workspace doctor`. A link in `rbt.yaml` names a repo, so after a missed `repo.renamed` the link names a repo that `repo.list` no longer has. Doctor reports the link as dangling and prints the commands that fix it.
- **A failed or slow handler never blocks the sender.** The core waits for each listener at most `core.addon_timeout`, kills its process group after that, prints one line on stderr and goes on. `notify` exits 0 whatever the listeners did.

Before you add an event, write down what a listener reconciles from when it misses that event. If there is nothing, the event is carrying state, and it should not be an event.

### Declaring, sending and routing

A listener declares the events it wants in the optional manifest field `events`. Each one is spelled like a capability, `<sender>.<word>`, with the sending add-on's name first, as in `"events": ["repo.renamed"]`. An entry that does not match `^[a-z][a-z0-9-]*\.[a-z][a-z0-9._-]*$`, or that is listed twice, rejects the manifest. An older core ignores the field, which is why the manifest cache generation went to 5. Unlike `complete` and `validate`, the SDK does not add `events` for you: list them in the manifest and set `Handlers.Event`.

A sender calls `Context.Notify(event, data)`. It runs `my-workspace notify <event>` with `data` encoded as one JSON object on stdin, using the core binary named by `MW_CORE`. `notify` is a hidden command in `internal/cli/notify.go`, and it works in this order:

1. It refuses with exit 2 when `MW_EVENT_DEPTH` is set, when the event name is malformed, when the data is over 4 KiB (`EventRequestLimit`) or when it is not one JSON object. These are the only failures it has.
2. From here on nothing is a failure. When the paths or `config.yaml` cannot be used, it prints one line saying nobody was told, and exits 0.
3. It takes the enabled add-ons other than the sender, in name order. The sender is the part of the event name before the first dot, and it is never called back for its own event. An add-on that is not installed, or whose manifest does not load, is skipped without a word, because `doctor` and the shell start already report a broken add-on.
4. For each add-on whose manifest lists the event, it makes one `__event` call.
5. It exits 0.

The sender never hears from a listener. It only learns whether the core accepted the notify.

### Calling a listener

The core runs `<exe> __event <event>` under the hardened runner: its own process group, killed at `core.addon_timeout`, stderr discarded and stdout capped at 64 KiB (`EventAnswerLimit`). The environment is the explicit lifecycle list plus `MW_COMMAND_NAMES` and `MW_EVENT_DEPTH=1`. The request arrives on stdin. The core builds it and does not copy the sender's bytes, and `data` is the sender's object, passed on untouched.

```json
{"schema":1,"event":"repo.renamed","data":{"old":"p72","new":"p72b"}}
```

The listener answers with one JSON value:

```json
{"ok":true,"warnings":["moved the link of p72 to p72b"]}
```

`ok` set to `false`, with an optional `message`, says the handler could not do its part. The core prints one stderr line per result and nothing more. A failure is `my-workspace: <add-on>: <event> handler failed: <reason>`, and it covers a timeout, a non-zero exit, an answer that is not one JSON value and `ok: false`. Each warning is `my-workspace: <add-on>: <event>: <warning>`. The core removes control characters from the message and from each warning, cuts each at 500 characters and keeps at most 20 warnings (`EventMaxWarnings`). It never repeats text the add-on printed on a failed call, and an answer that is not one JSON value is reported as `answer is not JSON` whatever it said.

The SDK side is `runEvent`. It reads the request, at most 4 KiB (a larger one, or one that is not JSON of that shape, exits 2), calls `Handlers.Event(ctx, event, data)` and prints the answer. A handler that returns an error is answered as `ok: false` with the error text as the message. Both outcomes exit 0, because the handler ran. Write a handler so that a second delivery changes nothing. The rbt add-on says nothing and writes nothing when the rename was already applied.

### The loop guard

The core sets `MW_EVENT_DEPTH=1` on every listener call, and `notify` refuses while it is set. A handler therefore cannot send an event, so events cannot chain or loop, and `Context.Notify` returns an error inside a handler. When a handler needs another add-on to react, it must change stored state instead. The name is in `coreNames`, so no directive can export or unset it. The guard covers `notify` only: a handler may still ask a capability query, which has its own guard, `MW_QUERY_DEPTH`.

Only the core is meant to set the variable. `run` passes the user's environment on, so one exported by hand in a terminal reaches every add-on and makes its `notify` calls fail with exit 2.

### Sending and listening with the SDK

The repo add-on is the only sender today. It stores its change first, and then, when `repo edit` or `repo mv` changed a repo's effective name, it calls `Notify(protocol.EventRepoRenamed, protocol.RepoRenamed{Old: ..., New: ...})`. Both values are effective names, the alias else the directory name, and nothing is sent when they are equal. A failed notify is one warning line and never changes an exit status (`notifyRenamed` in `internal/repoaddon/mv.go`). `repo mv` notifies only after the folder is renamed and the profile is saved, so a rollback never sends an event for a move that did not stick.

The rbt add-on is the only listener today. It lists `repo.renamed` in its manifest and sets `Handlers.Event`. The handler rewrites the exact links of the old name and answers with one line saying so. [Add-on authoring](../site/en/authoring.html#listening-for-an-event) shows both sides in code.

## Lifecycle verbs

Three more verbs let an add-on move with the workspace and report its health. [Add-on authoring](../site/en/authoring.html#moving-and-checking-your-add-ons-state) explains them for the people who write add-ons. This section is for you when you change the core side. The verbs are optional: an add-on opts in through the `lifecycle` manifest field.

### Who runs what

Each verb has one caller and one runner. Use this table to find the code. The limits are in [Limits that compose](#limits-that-compose).

| Verb | Called by | Runner | Request and answer | Timeout |
| --- | --- | --- | --- | --- |
| `__export` | `export`, for each enabled add-on that lists `export` | `runHardenedIn` | `ExportRequest` JSON on stdin, one `ExportResult` JSON value on stdout, stderr discarded | 30 seconds (`addon.ExportTimeout`), whatever `core.addon_timeout` says |
| `__import` | `import` and `import --resume` | `runPassthrough` in `internal/cli`, with its own process group | `ImportRequest` JSON on descriptor 3, `ImportResult` JSON on descriptor 4, the user's terminal on 0, 1 and 2 | none |
| `__doctor` | `doctor`, for each enabled add-on that lists `doctor` | `runHardenedIn` | no request on stdin, `MW_DOCTOR_ONLINE=1` in the environment under `doctor --online`, one `DoctorResult` JSON value on stdout, stderr discarded | `core.addon_timeout`, or the larger of it and 60 seconds under `--online` |

`__export` has its own constant because it reads a whole add-on's state, which is a different job from a handshake that runs at every shell start. An add-on that does not list a verb is skipped for it. Export says so on stderr, doctor shows a line saying the add-on has no checks, and import keeps that add-on's data for later.

A failing `__export` fails the whole export, because a bundle with a hole in it would look complete. The core checks every answer and names the rule that failed. It never repeats text the add-on sent.

### Export extras

Some things belong in a bundle only when the user asks for them. The core sends such a request in `ExportRequest.Extras`, a list of names that is left out when it is empty. Today there are two names: `rbt-cookies` (`protocol.ExportExtraRbtCookies`), which `my-workspace export --with-rbt-cookies` sets, and `rbt-tokens` (`protocol.ExportExtraRbtTokens`), which `my-workspace export --with-rbt-tokens` sets (`internal/cli/export.go`). The core sends the same list to every add-on that lists `export`. An add-on acts on the extras it knows and ignores the rest, so a newer core can ask for an extra that an older add-on has never heard of. Without the flag the list is empty and nothing extra travels.

Only the rbt add-on knows `rbt-cookies`. When the extra is present, it reads rbt's login cookie file, `~/.rbtools-cookies` (at most 1 MiB), and answers it as the bundle file `cookies/rbtools-cookies` with mode 0600. It also declares the file in `ExportResult.Secrets` as a secret of the kind `cookie`, so the core's report and `inspect` name it without printing it. The bundle is encrypted, so the cookie travels inside the encryption. A missing cookie file is a warning, and nothing is packed. An unreadable one fails the export, because the user asked for it and leaving it out silently would be worse.

On import, the rbt add-on accepts that one path for a cookie. Any other bundle file whose path contains `cookie` is refused as an error and nothing is written, and other unknown paths are skipped with a warning. The cookie is written to `~/.rbtools-cookies` only when the new machine has none, so an existing login is never replaced.

Only the rbt add-on knows `rbt-tokens` too. It decides what happens to the `api_token` of each profile in `rbt.yaml` (`Export` in `internal/rbtaddon/export.go`):

- Without the extra, every token that is not blank travels as `""` (`redactTokens`), and the answer carries one warning per profile, `api_token of rbt profile NAME left out; export --with-rbt-tokens to include it`. Every `api_token` key in the file counts, at any depth and under a duplicate `profiles` key too, and a token reached through an alias is blanked where its anchor holds it. The rewritten bytes are scanned for every token text; one still there (a copy in a comment or in another value) fails the export instead of sending it. A file of more than one YAML document fails it too (`errManyDocuments`), whatever the later documents hold: `parseDoc` reads only the first, so they would be sent unread. `yamlio.CountDocuments` counts them. The rewritten bytes are parsed again, so every other secret reference still names a line of what is sent. A file without a token travels byte for byte.
- With the extra, `rbt.yaml` travels as stored, and each token is declared in `ExportResult.Secrets` as a secret of the kind `token` at its line (`tokenSecretRefs`), so the core's report and `inspect` name it and `inspect` masks it. The bundle is encrypted, so the token travels inside the encryption. A file of more than one YAML document fails the export here too, with the same `errManyDocuments`: a token in a later document would otherwise travel without being declared.
- The view never carries a token. A profile that has one shows only `api token` or `api token left out`.

On import, a blank `api_token` in the bundle means "not sent" and is never counted as a difference from the profile the new machine already has (`profileDiff` in `internal/rbtaddon/import.go`). As everywhere in an import, the profile that is already there wins.

### The import call

`__import` is the second pass-through call after `run`, because the add-on talks to the user: it asks about repos to clone and prints a report. So it has no timeout. `addon.PrepareImport` builds the command, and `runPassthrough` runs it with `ownGroup` set.

- The request and the result travel on two extra descriptors, 3 and 4, named by `MW_REQUEST_FD` and `MW_RESULT_FD`. Stdin, stdout and stderr stay the user's terminal.
- The add-on leads a process group of its own. On a terminal, that group becomes the foreground group, and the suspend key is switched off for the call, so Ctrl-Z cannot stop it.
- Signals sent to the core are passed on to that group. After the add-on returns, for any reason, the core sends SIGKILL to the whole group, so nothing it started, such as git, outlives the call. Then the core takes the terminal back and restores its settings.
- After the add-on returns, the core waits at most 200 ms for descriptor 4 to end. A background process that still holds it cannot keep the import open.
- An empty result, an oversize one, or one that is not a single JSON value is an error. The core keeps reading past the cap and throws the excess away, so an add-on blocked on a full pipe cannot hang the terminal.
- The SDK marks both descriptors close-on-exec, so git or an editor that the add-on starts never inherits them.

A handler can return `addonsdk.ExitCode` as its error. The SDK then writes the result first and exits with that code, for example 130 after a cancel.

### Editable files and validation

An add-on can declare the configuration files it owns. The user then opens them with `my-workspace config edit <add-on>`, and the add-on checks the result.

The manifest field `files` is a list of entries with an `id`, a `path` and an optional `summary`. `ParseManifest` (`checkFiles`) rejects the whole manifest when a rule breaks, and the core checks again that the resolved path stays inside the config directory before it opens anything:

- `id` matches `^[a-z][a-z0-9_-]{0,31}$` and is unique in the manifest. The id `settings` is reserved for the add-on's settings block in `config.yaml`; a file that uses it is left out with a warning.
- `path` is relative to `MW_CONFIG_DIR`. It is clean (no `./`, `//` or trailing `/`), has no `..` and no control character, and is not `config.yaml`, the core's own file.
- At most 16 entries (`protocol.MaxConfigFiles`).

`config edit <add-on> [--file id]` (`internal/cli/config_edit.go`) offers the settings block first (`--file settings`, opened at its line in `config.yaml`), then each declared file, else `<name>.yaml` when it exists. With several targets it opens the core's picker (`picker.RunWith`, the call `pick` makes) titled `which file of add-on <name>?`, with the settings row first and under the cursor, unless `--file` names one. Esc or Ctrl-C exits 1 without an editor, and without a terminal the choices are listed on stderr and the command exits 1. The loop is the same for every target: back the file up into a session folder, run the editor, check the result, and for a broken file offer to edit again, restore the backup or keep it.

The check of an add-on's file is the `__validate` verb. The core sends one request as JSON on stdin, `{"schema":1,"file":"<id>","path":"<absolute path>"}`, and the add-on answers one value, `{"ok":false,"problems":[{"line":3,"message":".."}]}`, where `line` is 1-based and 0 means no line. `addon.RunValidate` runs it under the hardened runner with `core.addon_timeout`. The request is at most 4 KiB and the answer at most 64 KiB. The core keeps 50 problems, sanitizes each message and cuts it at 500 characters, and never repeats other text from the add-on.

An answer with `ok` false marks a broken file and starts the recovery loop. An answer with `ok` true and some problems shows them as warnings. A call that fails, or an add-on without the `validate` feature, only prints a notice that the file was not validated and never blocks the user. The SDK adds `validate` to the printed manifest when `Handlers.Validate` is set, and exits 2 for a request over 4 KiB or one that is not JSON of the expected shape.

### Filling editable files

`__fill` lets an add-on show the user every key of its own file, each with a short comment, before the file opens in the editor. [Filling your files in Add-on authoring](../site/en/authoring.html#filling-your-files) gives the author's rules. This section is the core side. The shapes are in `pkg/protocol/complete.go`.

The core sends `__fill` from one place: `editAddonFile` in `internal/cli/config_edit.go`, right before `config edit <add-on>` opens one of the files the add-on declares, and only when the manifest lists the feature `fill` (`protocol.FeatureFill`). An add-on without it is never asked. The settings block in `config.yaml` is not part of this: the core fills it itself, from the manifest's `settings` (see [Manifest handshake and cache](#manifest-handshake-and-cache)).

The request is a `FillRequest`, shaped like the request of `__validate`, and the answer is a `FillAnswer`, here once for a file that got new keys and once for an id the add-on does not know:

```json
{"schema":1,"file":"profiles","path":"/home/you/.config/my-workspace/rbt.yaml"}
```

```json
{"changed":true}
{"changed":false,"problems":["unknown file nope"]}
```

`file` is the id from the manifest's `files`, and `path` is the absolute path the core resolved for it. The file may not exist yet. `addon.RunFill` (`internal/addon/fill.go`) runs the call under the hardened runner with `core.addon_timeout`, with `MW_COMMAND_NAMES` in the environment. The request is at most 4 KiB (`FillRequestLimit`) and the answer at most 64 KiB (`FillAnswerLimit`), the same as for `__validate`. The core keeps at most 50 problems, sanitizes each one, cuts it at 500 characters and drops an empty one.

What the user sees comes only from the core:

- `changed` true prints `filled missing keys in <file>`.
- Each problem prints `my-workspace: warning: <file>: <problem>`.
- A failed call (`timed out after`, `exit status N`, `answer larger than 64 KiB`, `answer is not JSON`) prints one warning, `missing keys not filled: add-on <name> __fill: <reason>`. It never repeats text the add-on printed.

In every case the editor opens next. A fill is a convenience and never stands between the user and their file.

The add-on owns the write, because only it knows the file's format. The core never reads or changes the file during a fill. That puts four obligations on the add-on:

- Add every known key that is missing, with a blank value and a one-line comment, and read a blank value as unset, so the file means exactly what it meant before.
- Never change a value that is there, and keep the user's comments, key order and unknown keys. A complete file is answered `"changed": false` and left byte for byte, and a missing file is not created.
- Hold the add-on's own file lock and write atomically, as for every other write, because another terminal may be writing the same file.
- Never write on a read. A listing, a jump or a check leaves the file alone. Only a save of an entry and `__fill` add keys.

Both add-ons in this repository answer `__fill`. The repo add-on fills `repo.yaml` (`internal/repoaddon/fill.go`). The rbt add-on fills `rbt.yaml` and answers its reviews file unchanged, because that file is data the add-on records and not configuration (`internal/rbtaddon/fill.go`). In the SDK, setting `Handlers.Fill` adds `fill` to the printed manifest. `runFill` exits 2 for a request over 4 KiB or one that is not JSON of the expected shape, and 1 when the handler returns an error, which the core reports as `exit status 1`. A handler should therefore answer a file it cannot use with a problem and `changed` false, not with an error.

### Working trees

A working tree is a whole folder, `.git` and ignored files included, that the user chooses to carry in the bundle with `export --with-trees[=id,...]`, for example a repo that exists nowhere else. The add-on only declares it. The core packs and restores the bytes itself, so tree data never travels in a JSON answer. Only the repo add-on declares trees today.

On export, the core sets `ExportRequest.Trees` only under `--with-trees`, and an add-on declares none otherwise. The add-on answers with `ExportResult.Trees`, a list of `TreeDecl` entries (`id`, `label`, `path`, `portable` and `note`). `validateDecls` in `internal/portable/trees.go` keeps a declaration only when all of this holds:

- `id` matches `[A-Za-z0-9][A-Za-z0-9._+-]{0,63}`, and no earlier declaration of any add-on has it.
- `path` is absolute and is a real folder, not a symlink.
- The folder lies below the user's home or the add-on's `work_root`, compared by real location, so a symlinked parent cannot lead outside. An add-on cannot make the core read `/etc` or someone else's folder.

Every other declaration is skipped with a warning line. `selectTrees` picks the ones the user asked for, and an id nobody declared is a usage error (exit 2) that lists the known ids and writes nothing. `packTree` writes each folder as an uncompressed PAX tar into a spool file (mode 0600) while it hashes it. Symlinks stay symlinks, hard links become separate files, sockets, pipes and devices are skipped with a note, and modes and times are kept. The bundle manifest lists the size and sha256 of every tree before the first tree byte, so all chosen trees are spooled first. A spool is deleted as soon as its entry is written, and on any error or Ctrl-C.

A bundle with trees is format 2 (`bundle.FormatTrees`) with `min_reader` 2. `WriteStream` writes each tree as an entry `trees/NNNN.tar` after all other entries, streaming it and checking it against the size and sha256 its manifest entry declares. A bundle without trees stays format 1. A reader that predates trees reports a format 2 bundle as created by a newer version instead of misreading it. One bundle holds at most 200 trees (`bundle.MaxTrees`). Trees are outside the entry count and the 512 MiB total of the other entries: `ReadStream` raises its stream limit by exactly the declared sizes.

On import, `ImportRequest.Trees` lists the ids of the add-on's trees that the core restores from the bundle. The add-on must not clone those. It answers `ImportResult.Trees` with a target (`id` and `path`) for each one: the folder the tree lives in after the merge. The core keeps only targets whose id was asked and whose path is absolute and clean.

The core restores the trees after every add-on has run (`importTrees`), in two passes over the bundle. The first read, in `Import`, verifies every checksum and drops the tree bytes. `restoreTrees` reads the bundle again and extracts each tree through `os.Root` into a hidden folder (`.mw-tree-*`) next to its target. Only when that second read has verified too does the core rename the folders into place, so a bundle that changed between the reads, or any stream failure, restores nothing.

Extraction accepts only clean relative names, folders, regular files and symlinks. Modes are masked to 0777, no later entry is written through a symlink, and a sparse file is refused, because a few bytes of archive could otherwise fill the disk. A folder that already exists is never overwritten silently. With `--yes`, with `--dry-run` or without a terminal, the tree is skipped and reported. On a terminal the user is asked per tree: skip, restore next to it as `<dir>.imported`, or overwrite after the old folder moves into the backup. When an add-on cannot take its data now, `import --resume` keeps a copy of the bundle without the trees.

### Variables and the coreNames rule

Four variables belong to the lifecycle contract. All four are in `coreNames` in `internal/directive`, so no directive can set or unset them.

| Variable | Meaning |
| --- | --- |
| `MW_REQUEST_FD` | The descriptor number of the import request. The core always sets it to 3, on `__import` only. |
| `MW_RESULT_FD` | The descriptor number of the import result. The core always sets it to 4, on `__import` only. |
| `MW_BUNDLE_PASSWORD` | A bundle password the user may pass to the core. The core reads it once and removes it from its environment. It is never passed to an add-on or to git. |
| `MW_DOCTOR_ONLINE` | Set to `1` by `my-workspace doctor --online`, on `__doctor` only, and absent in every other call. It tells the add-on that it may use the network for its checks. |

A lifecycle call does not get the user's whole environment. `addon.LifecycleEnv` builds an explicit list: the contract variables, the names in `addon.PassthroughEnv`, a few terminal and ssh names, and `GIT_ALLOW_PROTOCOL`. So no other secret in the user's shell reaches an add-on.

`KUBERC` is on that list too, so the kube add-on's `__doctor` checks the kuberc kubectl reads. `KUBECONFIG` is not: a lifecycle call is about the configuration, not about one terminal's cluster. Completion is the opposite case and gets both (see [Completion and help](#completion-and-help)).

The two descriptor variables are not in `addon.ContractEnv`, because only the import call carries them. `PrepareImport` adds them.

`MW_DOCTOR_ONLINE` is not in `addon.ContractEnv` either. `internal/doctor` appends it to the call's environment only when the `--online` flag is set, after `LifecycleEnv` has built the explicit list. The value is never read from the user's shell: a `MW_DOCTOR_ONLINE` exported in the terminal is not on the allow-list, so it never reaches an add-on, and because the name is in `coreNames` no add-on can export it for another call. Under `--online` the call also gets the larger of `core.addon_timeout` and 60 seconds (`onlineTimeout` in `internal/doctor/addons.go`), because a network check needs more time than a disk check. In the Go SDK the variable is `Context.DoctorOnline`.

Two more variables carry the user's own choices to an add-on. Both are in `coreNames` too, so an add-on named `command` or `ui`, whose namespace is a prefix of one of them, still cannot export or unset them.

| Variable | Meaning |
| --- | --- |
| `MW_COMMAND_NAMES` | The names of the add-on's own commands as the user's init defines them: compact JSON, command id to function name, such as `{"jump":"go2","repo":"rp"}`. `addon.NamesEnv` renders it from `initgen.ResolvedNames`. The core sets it on `run`, `__doctor`, `__complete`, `__validate`, `__fill` and `__event`, and never on the `__manifest` handshake, because the manifest cache is keyed by the executable and the names depend on the user's config. Absent, empty or unparsable means the manifest's default names. |
| `MW_UI` | The message symbols the user chose: compact JSON such as `{"symbols":{"arrow":"→","ok":"✓","warn":"!","error":"✗"}}`, resolved by the core from `ui.symbols` in `config.yaml` and the locale (`config.ResolveSymbols`, `addon.UIEnv`). The core sets it on `run` only. Absent or invalid means the unicode set. |

Only the core sets them. `childEnv` in `internal/cli/run.go` drops a value from the user's own environment, and the explicit environments of the other calls have no entry for them, so a value exported in the terminal never reaches an add-on as if the core had resolved it. Neither is in `addon.ContractEnv`, because not every call carries them.

The names exist because the user may rename any function. An add-on builds every message that tells the user what to type from `MW_COMMAND_NAMES`, never from a literal default. In the SDK, `Context.CommandName(id)` falls back to the manifest's default name and then to the id itself, and `Context.Symbols()` falls back to the unicode set, so an add-on run by an older core or by hand still prints sensible text. `PickRequest.Title` follows the same rule for picker titles.

A wrapped command adds one more key to `MW_COMMAND_NAMES`, `"<command>.original"`, which carries the name of its escape hatch. The rules for it are in [Wrapped commands](#wrapped-commands).

One more variable belongs to events: `MW_EVENT_DEPTH`. The core sets it to `1` on every `__event` call, and `notify` refuses while it is set, which is the whole loop guard (see [The loop guard](#the-loop-guard)). It is in `coreNames`, like the others, and it is not in `addon.ContractEnv`, because only an event call carries it.

### Limits that compose

Every value below is a constant in `pkg/protocol` (`lifecycle.go`, `complete.go`, `event.go`, `pick.go` and `protocol.go`), `internal/addon` or `internal/bundle`. Read the constants, not this table, when you need to be sure.

| Call | What is capped | Limit |
| --- | --- | --- |
| `__export` | the answer on stdout | 32 MiB |
| `__export` | files in one answer | 64 |
| `__export` | one file | 8 MiB |
| `__export` | all file data in one answer | 16 MiB |
| `__export` | the view | 10000 rows and 16 columns |
| `__import` | the request | 40 MiB |
| `__import` | the result | 1 MiB |
| `__doctor` | the answer on stdout | 64 KiB |
| `__doctor` | checks in one answer | 200 |
| `__doctor` | one message or fix | 500 characters |
| `__complete` | the answer on stdout | 256 KiB |
| `__complete` | candidates in one answer | 1000 |
| `__complete` | one value or description | 200 characters |
| `__complete` | time allowed | 500 ms, or `core.addon_timeout` when that is smaller |
| `__validate` | the request | 4 KiB |
| `__validate` | the answer on stdout | 64 KiB |
| `__validate` | problems in one answer | 50 |
| `__validate` | one message | 500 characters |
| `__fill` | the request | 4 KiB |
| `__fill` | the answer on stdout | 64 KiB |
| `__fill` | problems kept from one answer | 50 |
| `__fill` | one problem | 500 characters |
| `__fill` | time allowed | `core.addon_timeout` |
| `__event` | the request, which is also the data of `notify` | 4 KiB |
| `__event` | the answer on stdout | 64 KiB |
| `__event` | warnings kept from one answer | 20 |
| `__event` | one message or warning | 500 characters |
| `__event` | time allowed | `core.addon_timeout` |
| manifest | `files` entries | 16 |
| manifest | `settings` entries | 64 |
| manifest | one setting's `summary` | 80 characters |
| `pick` | the request | 4 MiB |
| `pick` | items, over every section | 10000 |
| `pick` | columns of one header | 8 |
| bundle | entries | 256 |
| bundle | one data file | 8 MiB |
| bundle | one program | 128 MiB |
| bundle | everything together | 512 MiB |
| bundle | working trees | 200 |

The caps are meant to fit together, and `TestLimitsCompose` pins that. File data travels as base64, so 16 MiB of it takes a little over 21 MiB. Add 1 MiB for everything else and the answer still fits the 32 MiB answer cap and the 40 MiB import request cap. So the files of any `__export` answer the core accepts can be handed to `__import` unchanged.

The bundle follows the same rule. Its data-file cap is `protocol.ExportMaxFileBytes` itself, and `Write` and `Read` share every constant. So export never writes a bundle that `inspect` or `import` would refuse. When you change one limit, check the ones around it.

Working trees are the exception to this composition. They are streamed, never pass through an answer or a request, and are bounded by the sizes their manifest entries declare.

## Compatibility policy

Add-ons are built separately from the core, so a change here can break add-ons that are already installed. The protocol version is `protocol.Version` (1), and `protocol.Supported` lists the versions the core accepts. Within protocol 1:

- **Compatible, no version change:** new optional manifest fields, which older cores ignore, and new capabilities. Also new optional fields in the pick request, and answer types that gain fields (consumers ignore unknown ones).
- **Lifecycle verbs** came in without a version change. An older core ignores the `lifecycle` field and never sends the verbs. An add-on without the field is skipped for them. The `cache` number in the manifest cache key makes a newer core ask such an add-on again.
- **`MW_DOCTOR_ONLINE`** also came in without a version change. It is an environment variable and not a request field or a new argument for three reasons. `__doctor` has no request, so a field would change the shape of the call for every add-on. The handler signature stays the same, because the SDK reads the variable into `Context.DoctorOnline`. And an older add-on, or one that does not use the SDK, simply ignores a variable it does not know, whereas a new argument could make a third-party add-on exit with a usage error. An add-on that ignores it keeps doing its offline checks, and an older core never sets it.
- **Completion, validation, files, names and symbols** came in without a version change either. `__complete` and `__validate` are verbs that an older core never sends. `features` and `files` are optional manifest fields it ignores. `MW_COMMAND_NAMES` and `MW_UI` are variables an older add-on ignores, and `PickRequest.Title` is an optional field. Working trees need no new version either: `ExportRequest.Trees` is left out unless asked, and a bundle with trees is format 2 with `min_reader` 2, which an older reader refuses cleanly, while a bundle without trees stays format 1. `settings` is one more optional manifest field that an older core ignores, so a manifest that declares it still loads there.
- **Events, wraps, `repo.list`, export extras and escape-hatch names** came in without a version change too. The `events` and `wraps` manifest fields are optional and an older core ignores them, and `__event` is a verb that an older core never sends. `repo.list` is one more capability, and `ExportRequest.Extras` is left out unless the user asks. The `<command>.original` key of `MW_COMMAND_NAMES` and `MW_EVENT_DEPTH` are an environment key and variable that an older add-on ignores. Each side ignores what it does not know, so an older add-on keeps working under a newer core and the other way around. The manifest cache generation 5 makes a newer core ask an add-on again for `events`.
- **Picker sections, `__fill`, setting summaries and `rbt-tokens`** came in without a version change. `__fill` is a verb an older core never sends, and only to an add-on that lists `fill`. `summary` is one more optional field of a setting, which an older core ignores, and the manifest cache generation 6 makes a newer core ask again. `rbt-tokens` is one more export extra, which an add-on that does not know it ignores. `PickRequest.Sections` is the one exception to "new optional fields in the pick request": it changes what is drawn, so an older core refuses it (it sees a request without a header) instead of dropping it silently. That is acceptable only because the core and the add-ons in this repository ship together. An add-on that must also run under an older core keeps to flat requests.
- **Failing closed, prompt segments and pick tones** came in without a version change. `fail_closed`, `prompt` and `tone` are optional fields that an older core ignores, and the manifest cache generation 7 makes a newer core ask again. An older core that ignores `fail_closed` renders an ordinary wrapper, which falls back, so an add-on that relies on failing closed must also block on its own failures. An older core defines no prompt function and draws a `danger` row plainly. `run --fail-closed` is a hidden flag between the generated function and the core of the same release, and `failclosed-wraps.json` is core state that no add-on reads. The `fail_closed` field, the index line of the `kubeconfig` prompt and the tone `danger` are frozen within protocol 1. A new prompt kind or tone is a core change: today's core rejects a manifest with an unknown kind and a pick request with an unknown tone, so an add-on may use one only under a core that knows it.
- **These shapes are frozen within protocol 1.** The `events` field, the `__event` request and answer, `MW_EVENT_DEPTH`, the `repo.list` request and answer, `ExportRequest.Extras` with `rbt-cookies` and `rbt-tokens`, `PickRequest.Sections`, the `__fill` request and answer, the `<command>.original` key, the `wraps` field and the way `run --wrap` falls back never change within protocol 1. Changing one needs a new protocol version, like any other shape in the contract. New events and new extras may still be added, because a consumer ignores one it does not know.
- **Help and completion are mandatory since this release.** An add-on that ships in this repository must declare `help` and answer `__complete`, and the conformance suite enforces it. Every other add-on is expected to do the same. An older add-on keeps working: it is never sent `__complete`, its functions are defined as before, and `doctor` shows a warning (exit 1) that it does not declare `help` or `complete`. The SDK makes both cheap with `CommandSpec` and `CompleteArgs`. An add-on run by an older core gets neither `MW_COMMAND_NAMES` nor `MW_UI`, so the SDK falls back to the manifest's default names and the unicode symbols.
- **Needs a new version:** removing or renaming a verb, an environment variable, a directive op or a manifest field. Also changing what an existing field means, making a manifest that used to load invalid, or changing the shape of an answer a consumer already parses.
- **Reserved fields** (`init.inputs`) are decoded and validated now, so acting on them later needs no new version. A malformed value is rejected today, so a later release is never surprised by old manifests. `wraps` was reserved this way until the rbt add-on shipped. It is acted on now, with the shape it always had.
- A new version changes `protocol.Version` and `Supported`. The manifest cache key includes the protocol, so cached manifests are never trusted across versions.

### Changing an exit code or a limit

Exit codes and size limits are part of the contract with add-ons, so changing one needs the same care as renaming a verb. Record the change in four places:

1. The doc comment next to the constant in `pkg/protocol`.
2. A test that pins the value; `pkg/protocol/pick_test.go` pins the pick exit codes.
3. The user-facing documentation.
4. The commit message.

For example, the exit code for "no terminal" in `pick` used to be 2. That clashed with usage errors and a Go panic, which also exit 2. It moved to `PickExitNoTTY` (75), the constant's comment explains why, and `pick_test.go` fails if the value changes again.

## SDK maintenance

The SDK in `pkg/addonsdk` is what add-on authors import, so keep it small and stable.

- `pkg/protocol` and `pkg/addonsdk` import only the standard library and each other. Never import `internal/` from `pkg/`.
- The SDK must stay thin. The core is the authority and validates every directive, so the SDK builds typed directives and appends them without second-guessing them.
- To add a verb, add the constant to `pkg/protocol` and dispatch it in `addonsdk.mainArgs`, which exits 2 when there is no handler. Then add the core call site with the runner's limits and exercise it in `cmd/my-workspace-example`.
- With a new verb, also add conformance tests in `test/shelltest`, and update the authoring page and this page.
- Keep the example add-on honest. A test in `cmd/my-workspace-example` pins its imports to the public packages (plus `internal/yamlio`), so a protocol gap cannot hide behind a private helper.
- A new protocol variable also goes into the environment table of the authoring page and into `addon.ContractEnv`, the single list of the variables every call carries. The two descriptor variables of the import call, `MW_DOCTOR_ONLINE`, `MW_COMMAND_NAMES`, `MW_UI` and `MW_EVENT_DEPTH` are the exceptions, because not every call carries them.
- A new lifecycle limit goes into the limits table above and into `TestLimitsCompose`.
- A new event gets a constant in `pkg/protocol/event.go`, with a typed data struct next to it. Write down what a listener reconciles from when it misses the event (see [The design rule](#the-design-rule)), and cover the event in `internal/cli/notify_test.go`.
- A new field in `PickRequest`, `PickSection` or `PickItem` must also be copied in `picker.Sanitized` (an item field in `cleanItems`), or `TestSanitizedKeepsEveryField` fails. A field that changes what is drawn is refused by an older core, as `Sections` is, so say so in the field's doc comment.
- A new wrapped command needs no protocol change: list it under `wraps`, add a command with the same id, and build every message that points to the original from `Context.OriginalName`.
- A wrap that guards something sets `fail_closed`. Its add-on must then block on every internal failure, and it needs fail-closed tests like `TestKubeFailClosed` and `TestKubeInitStub` in `test/shelltest`.
