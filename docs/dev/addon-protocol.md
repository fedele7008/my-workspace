# Add-on protocol and SDK

> 한국어: [addon-protocol.md](ko/addon-protocol.md)

This page is for people changing the core side of the protocol or the SDK. The protocol is the set of rules that the core and an add-on follow when they talk. The contract for add-on authors (verbs, manifest, environment, directives, queries, pickers and the Go SDK) is in [Add-on authoring](../site/en/authoring.html), and this page does not repeat it.

## Where the protocol lives

| Concern | Package |
| --- | --- |
| The contract: version, verbs, ops, variable names, types, exit codes, limits | `pkg/protocol` |
| The add-on side: environment, directives, verb dispatch, `Pick`, `Query`, `DecodeSettings` | `pkg/addonsdk` |
| Discovery, handshake, manifest validation and cache | `internal/addon` |
| Directive parsing, validation and the safe write to the shell's file | `internal/directive` |
| Init generation and function naming | `internal/initgen` |
| Shell rendering and quoting | `internal/dialect` |
| `run`, `query` and `pick` commands | `internal/cli` |

## The core side

### Discovery and enabling

`internal/addon` searches the add-on directory first and then each absolute, non-empty `PATH` entry for a regular file named `my-workspace-NAME` with an execute bit. Relative and empty `PATH` entries are skipped by construction, which removes the "current directory on `PATH`" hazard. `Resolve` and `Discover` only read directory entries and file modes and never execute anything.

Enabling is decided by config, not discovery. `internal/initgen` loads only add-ons whose entry has `enabled: true`, and `run` and `query` re-check it, so a disabled or unlisted add-on is never executed, even to read its manifest.

### Manifest handshake and cache

`__manifest`, `__init` and `__query` all go through one runner (`runHardenedIn`): the add-on gets its own process group, which is killed with SIGKILL when the deadline passes (`core.addon_timeout`), a closed stdin or the request, discarded stderr, and a stdout writer that cancels the call at the cap. Do not add a second way to spawn an add-on for protocol calls.

`ParseManifest` is strict where a mistake would be dangerous and lenient elsewhere: the protocol must be a supported integer, the name must equal the config key, commands must be non-empty with valid unique ids and default names, `provides` entries must carry the add-on's own name as prefix, and unknown fields are ignored. Failures that will repeat for the same executable (invalid, oversize, misnamed, incompatible) are cached; timeouts and exec failures never are. The cache entry is keyed by path, size, modification time, inode and protocol version, and a hit is parsed again under the running core's rules.

### Directive validation and rendering

Validation is all or nothing and context dependent: init rejects `cd` and `path_remove`, because init text may be replayed from the last good snapshot. The environment-name policy has three layers (shell-control names, the core's own `MW_` names, and the `MW_<ADDON>_` namespace) and the core names are checked before the namespace so an add-on named `state` cannot touch `MW_STATE_DIR`. When you add a protocol variable, add it to `coreNames` in `internal/directive`.

Rendering goes through `internal/dialect`, the only place that quotes. POSIX quoting (`QuotePOSIX`, bash and zsh) and fish quoting (`QuoteFish`) are separate because fish's single quotes follow different escape rules. In a run, `PATH` operations fold into one assignment from the inherited `PATH`; at init each `path_prepend` renders as the shell-side idempotent form. `Finalize` refuses a shell file that is not a regular, caller-owned, empty file, opens it without following symlinks and never truncates it.

### Init generation

`initgen.Generate` is the only producer of the init script. It must stay a function of the configuration, the add-ons' manifests and their `__init` answers, must never write to the config directory, must put diagnostics only on stderr as one-line warnings, and must recover from a panic into the entry function alone. Function names are decided in `resolveNames`: collect every claim, drop duplicates for all claimants, then apply the tiers in a fixed order so the result never depends on map or add-on order.

### run, query and pick

`run` is the one interactive pass-through, a deliberate exception to the protocol-call limits, and relies on the directive file caps instead. `query` is the capability broker: it routes by the part before the first dot, requires the provider to be enabled and to list the capability, and sets `MW_QUERY_DEPTH=1` on the provider call so queries cannot chain. `pick` draws on `/dev/tty` only, and sanitises every string it draws.

## Compatibility policy

The protocol version is `protocol.Version` (1), and `protocol.Supported` lists what the core accepts. Within protocol 1:

- **Compatible, no bump:** new optional manifest fields (older cores ignore unknown fields), new capabilities, new optional fields in the pick request, answer types that gain fields (consumers ignore unknown ones).
- **Needs a version bump:** removing or renaming a verb, an environment variable, a directive op or a manifest field; changing what an existing field means; making a manifest that used to load invalid; changing the shape of an answer a consumer already parses.
- **Reserved fields** (`wraps`, `init.inputs`) are decoded and validated now so that acting on them later needs no bump. A malformed value is rejected today so a later release is never surprised by old manifests.
- A bump changes `protocol.Version` and `Supported`, and the manifest cache key includes the protocol, so cached manifests are never trusted across it.

Exit codes and limits are part of the surface. When a protocol-surface behaviour changes, record it in four places: the doc comment next to the constant in `pkg/protocol`, a test that pins the value (`pkg/protocol/pick_test.go` pins the pick codes), the user-facing documentation, and the commit message. The review fix WR-06 is the model: the exit code for "no terminal" moved from 2 to `PickExitNoTTY` (75), because 2 is what usage errors and a Go panic use, and the constant's comment says why.

## SDK maintenance

- `pkg/protocol` and `pkg/addonsdk` import only the standard library and each other. Never import `internal/` from `pkg/`.
- The SDK must stay thin. The core is the authority: it validates every directive, so the SDK builds typed directives and appends them without second-guessing them.
- When you add a verb: add the constant to `pkg/protocol`, dispatch it in `addonsdk.mainArgs` (refusing it with exit 2 when there is no handler), add the core call site with the runner's limits, exercise it in `cmd/my-workspace-example`, add conformance coverage in `test/shelltest`, and update the authoring page and this page.
- Keep the example add-on honest. A test in `cmd/my-workspace-example` pins its imports to the public surface (plus `internal/yamlio`), so a protocol gap cannot hide behind a private helper.
- A new protocol variable also goes into the environment table of the authoring page and into `addon.ContractEnv`, the single source of the variables every call carries.
