# Add-on protocol and SDK

> 한국어: [addon-protocol.md](ko/addon-protocol.md)

Read this page before you change how the [core](../site/en/glossary.html#core) talks to [add-ons](../site/en/glossary.html#add-on), or the Go SDK that add-ons are built with. It shows where each part of that conversation lives in the code and which rules keep old add-ons working. If you only want to write an add-on, [Add-on authoring](../site/en/authoring.html) is the page for you; this one does not repeat it.

## Where the protocol lives

The core is the `my-workspace` binary, and an add-on is a separate executable that plugs into it. The [protocol](../site/en/glossary.html#protocol) is the set of rules the two follow when they talk. Use this table to find the package you need to change.

| Concern | Package |
| --- | --- |
| The contract: version, verbs, ops, variable names, types, exit codes, limits | `pkg/protocol` |
| The add-on side: environment, directives, verb dispatch, `Pick`, `Query`, `DecodeSettings` | `pkg/addonsdk` |
| Finding add-ons, asking for their manifest, validating and caching it | `internal/addon` |
| Parsing and validating directives, and the safe write to the shell's file | `internal/directive` |
| Init generation and function naming | `internal/initgen` |
| Shell rendering and quoting | `internal/dialect` |
| `run`, `query` and `pick` commands | `internal/cli` |

## The core side

The core does the same few jobs for every add-on, in this order. It finds the executable, asks it what it offers, checks every change it asks for, and turns those changes into shell code. This section covers the first two jobs; the next sections cover the rest.

### Discovery and enabling

`internal/addon` searches the add-on directory first, then each absolute, non-empty `PATH` entry. It looks for a regular file named `my-workspace-NAME` with an execute bit. Relative and empty `PATH` entries are skipped on purpose, so a "current directory on `PATH`" setup can never plant an add-on. `Resolve` and `Discover` only read directory entries and file modes; they never execute anything.

Finding an add-on does not enable it; the config does. `internal/initgen` loads only add-ons whose entry has `enabled: true`, and `run` and `query` check it again. So a disabled or unlisted add-on is never executed, not even to read its manifest.

### Manifest handshake and cache

The [manifest](../site/en/glossary.html#manifest) is the JSON an add-on prints to describe itself: its name, protocol version and commands. The manifest handshake is the first call the core makes: it runs the add-on with `__manifest` and reads that JSON back.

`__manifest`, `__init` and `__query` all go through one runner, `runHardenedIn`. It gives the add-on its own process group, which gets SIGKILL when the deadline (`core.addon_timeout`) passes. The add-on also gets a closed stdin or the request, a discarded stderr, and a stdout writer that cancels the call at the size cap. Do not add a second way to start an add-on for protocol calls.

`ParseManifest` is strict where a mistake would be dangerous and lenient elsewhere:

- The protocol must be a supported integer, and the name must equal the config key.
- Commands must be non-empty, with valid, unique ids and default names.
- Each `provides` entry must start with the add-on's own name.
- Unknown fields are ignored.

Failures that will repeat for the same executable are cached: invalid, oversize, misnamed or incompatible manifests. Timeouts and exec failures never are. The cache key is the path, size, modification time, inode and protocol version. A cache hit is parsed again under the running core's rules.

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

## Compatibility policy

Add-ons are built separately from the core, so a change here can break add-ons that are already installed. The protocol version is `protocol.Version` (1), and `protocol.Supported` lists the versions the core accepts. Within protocol 1:

- **Compatible, no version change:** new optional manifest fields, which older cores ignore, and new capabilities. Also new optional fields in the pick request, and answer types that gain fields (consumers ignore unknown ones).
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
- A new protocol variable also goes into the environment table of the authoring page and into `addon.ContractEnv`, the single list of the variables every call carries.
