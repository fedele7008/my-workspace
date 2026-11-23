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
| `run`, `query` and `pick` commands | `internal/cli` |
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
- Unknown fields are ignored.

The optional `lifecycle` field lists the [lifecycle verbs](../site/en/glossary.html#lifecycle-verbs) the add-on answers: `export`, `import` and `doctor`. `HasLifecycle` is the one place that reads it. An absent list, or a value the core does not know, never matches, so the core never sends that verb.

Failures that will repeat for the same executable are cached: invalid, oversize, misnamed or incompatible manifests. Timeouts and exec failures never are. The cache key is the path, size, modification time, inode, protocol version and `cache`. A cache hit is parsed again under the running core's rules.

The `cache` number counts the shapes the manifest has had. A core that adds a manifest field raises it. An entry written before the field existed then misses, and the add-on is asked again, so it can declare the new field.

## Directive validation and rendering

You change this code when you add a directive op or a rule about environment names. A [directive](../site/en/glossary.html#directive) is one change an add-on asks the shell to make, such as `cd` or setting a variable. Validation is all or nothing: if one directive is invalid, none is applied. It also depends on context. At init, `cd` and `path_remove` are rejected, because init text may be replayed later from the last good snapshot.

Environment names are checked against three lists in order: shell-control names, the core's own `MW_` names, then the `MW_<ADDON>_` namespace. Core names come before the namespace, so an add-on named `state` cannot touch `MW_STATE_DIR`. When you add a protocol variable, add it to `coreNames` in `internal/directive`.

Rendering goes through `internal/dialect`, the only place that quotes values. POSIX quoting (`QuotePOSIX`, for bash and zsh) and fish quoting (`QuoteFish`) are separate, because fish's single quotes follow different escape rules. In a run, `PATH` operations fold into one assignment built from the inherited `PATH`. At init, each `path_prepend` renders as a shell-side form that is safe to run twice.

`Finalize` writes the result to the shell's temporary file. It refuses a file that is not a regular, caller-owned, empty file, opens it without following symlinks and never truncates it.

## Init generation

Every new shell runs the init script, so a mistake here shows up in every terminal the user opens.

`initgen.Generate` is the only producer of the init script. It must stay a function of three inputs: the configuration, the add-ons' manifests and their `__init` answers. It must never write to the config directory, and it puts diagnostics on stderr only, as one-line warnings. After a panic it must recover and define only the [entry function](../site/en/glossary.html#entry-function), the function that hands everything to the core.

`resolveNames` decides the function names in fixed steps. It collects every claim, and drops a name claimed twice for all claimants. Each remaining name then passes a fixed list of checks: allowed characters, the core's internal names, the shell's builtins and reserved words, and words the generated code calls bare. The first check a name fails skips that one function with a warning. The order never depends on map or add-on order.

## run, query and pick

These are the hidden commands that generated functions and add-ons call.

- `run` is the one interactive pass-through. It is a deliberate exception to the limits on protocol calls, and relies on the caps on the directive file instead.
- `query` passes a capability question from one add-on to the add-on that answers it. It routes by the part before the first dot, and the provider must be enabled and list the capability. It sets `MW_QUERY_DEPTH=1` on the provider call, so queries cannot chain.
- `pick` draws the [picker](../site/en/glossary.html#picker), the interactive list for choosing one candidate, on `/dev/tty` only. It sanitizes every string it draws.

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

### The import call

`__import` is the second pass-through call after `run`, because the add-on talks to the user: it asks about repos to clone and prints a report. So it has no timeout. `addon.PrepareImport` builds the command, and `runPassthrough` runs it with `ownGroup` set.

- The request and the result travel on two extra descriptors, 3 and 4, named by `MW_REQUEST_FD` and `MW_RESULT_FD`. Stdin, stdout and stderr stay the user's terminal.
- The add-on leads a process group of its own. On a terminal, that group becomes the foreground group, and the suspend key is switched off for the call, so Ctrl-Z cannot stop it.
- Signals sent to the core are passed on to that group. After the add-on returns, for any reason, the core sends SIGKILL to the whole group, so nothing it started, such as git, outlives the call. Then the core takes the terminal back and restores its settings.
- After the add-on returns, the core waits at most 200 ms for descriptor 4 to end. A background process that still holds it cannot keep the import open.
- An empty result, an oversize one, or one that is not a single JSON value is an error. The core keeps reading past the cap and throws the excess away, so an add-on blocked on a full pipe cannot hang the terminal.
- The SDK marks both descriptors close-on-exec, so git or an editor that the add-on starts never inherits them.

A handler can return `addonsdk.ExitCode` as its error. The SDK then writes the result first and exits with that code, for example 130 after a cancel.

### Variables and the coreNames rule

Four variables belong to the lifecycle contract. All four are in `coreNames` in `internal/directive`, so no directive can set or unset them.

| Variable | Meaning |
| --- | --- |
| `MW_REQUEST_FD` | The descriptor number of the import request. The core always sets it to 3, on `__import` only. |
| `MW_RESULT_FD` | The descriptor number of the import result. The core always sets it to 4, on `__import` only. |
| `MW_BUNDLE_PASSWORD` | A bundle password the user may pass to the core. The core reads it once and removes it from its environment. It is never passed to an add-on or to git. |
| `MW_DOCTOR_ONLINE` | Set to `1` by `my-workspace doctor --online`, on `__doctor` only, and absent in every other call. It tells the add-on that it may use the network for its checks. |

A lifecycle call does not get the user's whole environment. `addon.LifecycleEnv` builds an explicit list: the contract variables, the names in `addon.PassthroughEnv`, a few terminal and ssh names, and `GIT_ALLOW_PROTOCOL`. So no other secret in the user's shell reaches an add-on.

The two descriptor variables are not in `addon.ContractEnv`, because only the import call carries them. `PrepareImport` adds them.

`MW_DOCTOR_ONLINE` is not in `addon.ContractEnv` either. `internal/doctor` appends it to the call's environment only when the `--online` flag is set, after `LifecycleEnv` has built the explicit list. The value is never read from the user's shell: a `MW_DOCTOR_ONLINE` exported in the terminal is not on the allow-list, so it never reaches an add-on, and because the name is in `coreNames` no add-on can export it for another call. Under `--online` the call also gets the larger of `core.addon_timeout` and 60 seconds (`onlineTimeout` in `internal/doctor/addons.go`), because a network check needs more time than a disk check. In the Go SDK the variable is `Context.DoctorOnline`.

### Limits that compose

Every value below is a constant in `pkg/protocol/lifecycle.go` or `internal/bundle/bundle.go`. Read the constants, not this table, when you need to be sure.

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
| bundle | entries | 256 |
| bundle | one data file | 8 MiB |
| bundle | one program | 128 MiB |
| bundle | everything together | 512 MiB |

The caps are meant to fit together, and `TestLimitsCompose` pins that. File data travels as base64, so 16 MiB of it takes a little over 21 MiB. Add 1 MiB for everything else and the answer still fits the 32 MiB answer cap and the 40 MiB import request cap. So the files of any `__export` answer the core accepts can be handed to `__import` unchanged.

The bundle follows the same rule. Its data-file cap is `protocol.ExportMaxFileBytes` itself, and `Write` and `Read` share every constant. So export never writes a bundle that `inspect` or `import` would refuse. When you change one limit, check the ones around it.

## Compatibility policy

Add-ons are built separately from the core, so a change here can break add-ons that are already installed. The protocol version is `protocol.Version` (1), and `protocol.Supported` lists the versions the core accepts. Within protocol 1:

- **Compatible, no version change:** new optional manifest fields, which older cores ignore, and new capabilities. Also new optional fields in the pick request, and answer types that gain fields (consumers ignore unknown ones).
- **Lifecycle verbs** came in without a version change. An older core ignores the `lifecycle` field and never sends the verbs. An add-on without the field is skipped for them. The `cache` number in the manifest cache key makes a newer core ask such an add-on again.
- **`MW_DOCTOR_ONLINE`** also came in without a version change. It is an environment variable and not a request field or a new argument for three reasons. `__doctor` has no request, so a field would change the shape of the call for every add-on. The handler signature stays the same, because the SDK reads the variable into `Context.DoctorOnline`. And an older add-on, or one that does not use the SDK, simply ignores a variable it does not know, whereas a new argument could make a third-party add-on exit with a usage error. An add-on that ignores it keeps doing its offline checks, and an older core never sets it.
- **Needs a new version:** removing or renaming a verb, an environment variable, a directive op or a manifest field. Also changing what an existing field means, making a manifest that used to load invalid, or changing the shape of an answer a consumer already parses.
- **Reserved fields** (`wraps`, `init.inputs`) are decoded and validated now, so acting on them later needs no new version. A malformed value is rejected today, so a later release is never surprised by old manifests.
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
- A new protocol variable also goes into the environment table of the authoring page and into `addon.ContractEnv`, the single list of the variables every call carries. The two descriptor variables of the import call and `MW_DOCTOR_ONLINE` are the exceptions, because only one call carries each of them.
- A new lifecycle limit goes into the limits table above and into `TestLimitsCompose`.
