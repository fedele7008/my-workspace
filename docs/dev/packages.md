# Package map

> 한국어: [packages.md](ko/packages.md)

Use this page to find where a piece of behavior lives before you open the code. Each table lists one area of the repository: what each directory is for and the file or function to start reading. Notes after each table hold the details that do not fit in one sentence.

Two kinds of packages matter here. [Add-ons](../site/en/glossary.html#add-on) are separate programs that plug into my-workspace, and `pkg/` holds the public packages their authors import. Changes there must stay compatible, while everything under `internal/` can change freely.

## Commands

Each binary has a small `main` package under `cmd/`. The [core](../site/en/glossary.html#core) is the `my-workspace` binary, and each add-on is a separate `my-workspace-NAME` binary.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `cmd/my-workspace` | Starts the core binary. | `main.go` |
| `cmd/my-workspace-repo` | Starts the repo add-on, which registers repositories and jumps to them. | `main.go` |
| `cmd/my-workspace-example` | A small bookmark add-on that shows and tests how to write an add-on. | `main.go`, `boundary_test.go` |
| `cmd/my-workspace-rbt` | Starts the rbt add-on, which wraps `rbt` and adds the `review` command. | `main.go`, `boundary_test.go` |
| `cmd/my-workspace-kube` | Starts the kube add-on, which guards `kubectl` and switches clusters. | `main.go`, `boundary_test.go` |

The core sets its version in `main`, which you can override with `-ldflags -X main.version=`. The repo add-on declares its [manifest](../site/en/glossary.html#manifest), the self-description the core reads: commands `repo` and `jump` and the capability `repo.resolve`. The example add-on imports only the public packages plus `internal/yamlio`, and `boundary_test.go` pins that limit. The rbt add-on declares the commands `rbt` and `review` and a wrap of `rbt`. It reaches the repo add-on only through the core's `repo.resolve` and `repo.list` queries, and `boundary_test.go` pins that it never imports `internal/repoaddon`.

The kube add-on declares the commands `kubectl`, `kube` and `switch` (default name `kc`), a wrap of `kubectl` with `fail_closed` set and a `prompt`. Its `boundary_test.go` pins its in-module imports to `pkg/protocol`, `pkg/addonsdk`, `internal/yamlio`, `internal/fsutil`, `internal/formrun`, `internal/matcher`, `internal/shellarg`, `internal/table`, `internal/ttyio` and `internal/kubeaddon`. Add a package to that list only on purpose, in the same commit as the import.

## Core packages

These packages make up the core: commands, config, init and the calls to add-ons.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/cli` | The core's commands, built with cobra. | `NewRoot`, `Run`, `Main` |
| `internal/config` | Loads and checks `config.yaml`, including the `ui:` display section. | `Load`, `Default`, `StarterYAML`, `KnownKeys`, `ValidAddonName`, `BrokenError`, `LoadUI`, `ResolveSymbols` |
| `internal/paths` | Works out where the config, state, cache and add-on directories are. | `Resolve`, `Dirs` |
| `internal/initgen` | Generates the init script that defines the [shell functions](../site/en/glossary.html#shell-function) and their completer stubs. | `Generate`, `Check`, `ReadLastGood`, `HandshakeEnv`, `ResolvedNames`, `CheckName` |
| `internal/addon` | Finds add-ons and runs the calls the core makes to them. | `Resolve`, `Discover`, `LoadManifest`, `Handshake`, `InitDirectives`, `RunQuery`, `ParseManifest`, `ContractEnv`, `RunExport`, `PrepareImport`, `RunDoctor`, `RunComplete`, `RunValidate`, `RunFill`, `NamesEnv`, `UIEnv` |
| `internal/directive` | Checks the changes add-ons ask for and turns them into shell code. | `Parse`, `Validate`, `RenderAllFor`, `Finalize` |
| `internal/dialect` | Writes code for each shell, including all quoting and the completer stubs. | `Parse`, `Shell` and its `Render*` methods, `HasCompletion`, `QuotePOSIX`, `QuoteFish`, `ReservedOrBuiltin`, `TemplateWords` |
| `internal/dialect/templates` | The bash, zsh and fish templates for the generated functions and their completers. | `bash.tmpl`, `zsh.tmpl`, `fish.tmpl` |
| `internal/dialect/shellnames` | Each shell's builtins and reserved words, generated from the real shells. | `README.md` |
| `internal/diag` | Prints one-line warnings to stderr. | `Warning`, `Write` |
| `internal/fsutil` | Safe file helpers. | `WriteFileAtomic`, `ReadOwnedRegular`, `ReadResolved`, `UpdateFile`, `GCStaleMatching`, `InstallFile`, `WithLock` |
| `internal/yamlio` | The one wrapper around the YAML library. | `Unmarshal`, `UnmarshalNode`, `Marshal`, `Encode`, `MapSetScalar`, `SeqAppend`, `SetScalar`, `EnsureKey` |
| `internal/matcher` | Fuzzy matching and cleaning text for display. | `Find`, `Join`, `Sanitize` |
| `internal/table` | Prints a listing as plain aligned columns under a header line. Both in-repo add-ons use it. | `Write`, `WriteBare` |
| `internal/picker` | The interactive list for choosing one item. | `Run`, `RunWith`, `New`, `NewWith`, `Options`, `DefaultOptions`, `Validate`, `Sanitized`, `WritePlain`, `Normalize`, `Count` |
| `internal/formrun` | The editor launcher, the form runner and the form fields that the core and the add-ons share: Ctrl-Z is ignored and typed-ahead input is discarded. | `RunForm`, `RunFormWith`, `RunEditor`, `ChooseEditor`, `NewHintedList`, `NewChecklist` |
| `internal/namecheck` | The scans for what a function name would hide: a command on `PATH`, an rc alias, a fish function file. `doctor` and `addons enable` share them. | `PathCommand`, `RCAliasFiles`, `FindAlias`, `FishFunctionFile` |
| `internal/shellarg` | Quotes one word of a command that `doctor` or an add-on tells the user to paste, so it reads the same in bash, zsh and fish. | `Quote` |
| `internal/rbtaddon` | The rbt add-on: the `rbt` wrapper and the `review` command. | `Manifest`, `Handlers`, `Run`, `Complete`, `Validate`, `Export`, `Import` |

Notes:

- **`internal/cli`** has the public `init`, `config init`, `config edit`, `addons` (with `enable`, `disable`, `rename`, `list`, `install` and `uninstall`), `install`, `uninstall`, `export`, `import`, `inspect`, `hook`, `doctor`, `help` and `version`, and the hidden `run`, `query`, `pick` and `__complete-fn` that generated code calls. Failures map to exit codes 2 (usage), 65, 70, 78, and 127 for `run`. The new commands also use 75 when they need a password or an answer and there is no terminal. Cobra's own `completion` command is off. `help.go` builds `mw help` and the entry name, `complete.go` is `__complete-fn`, and `complete_entry.go` attaches the value completers of cobra's `__complete` for the entry function. `addons_enable.go` holds enable, disable, rename, the clash check and the config patch, and `config_edit.go` holds `config edit` with its recovery loop. `askTree` in `import.go` asks the per-folder question for working trees. `run.go` also takes the hidden flag `--wrap COMMAND` that the generated wrapper functions pass. With it set, a failure before the add-on starts runs the real command with the arguments unchanged (`execWrapped`). `notify.go` is the hidden `notify` command that tells every other add-on that listed an event. `addons_enable.go` also guides the first enable of a wrapping add-on: it says what the override does and asks about the shadow once, or takes `--allow-shadow`. `export.go` has `--with-rbt-cookies` and `--with-rbt-tokens`. A bare `addons enable` or `addons disable` opens the picker over the add-ons that verb can change (`pickAddon`). Without a terminal it lists them and exits 75. Before the editor opens, `config edit` adds the missing keys: `fillConfigYAML` for `config.yaml`, and `editAddonFile` asks the add-on through the `__fill` call. The installer commands have their own files. `install.go` is `install` (the add-on choice, the version gate, the hook and the PATH advice), `install_common.go` holds what the installer commands share (`openInstallEnv`, `exitNeedsYes`), and `install_form.go` holds the checklist of a first install. `uninstall.go` is `uninstall` with its purge guard (`purgeGuard`), and `addons_list.go`, `addons_install.go` and `addons_uninstall.go` are the three `addons` subcommands.
- **`internal/config`** covers declared and unknown keys, duplicate keys, add-on settings and the starter file text. `ui.go` holds the `ui:` section (`UI`, `DefaultUI`, `WithDefaults`, `LoadUI`, `ResolveSymbols`). It is parsed key by key, so a bad display value only warns and never breaks the file. `wraps` under an add-on holds the `mode` of each wrapped command (`override` or `side-by-side`) and the `original` name of its escape hatch. A bad command name is dropped, and an unknown mode skips that wrap with a warning. `knownkeys.go` holds `KnownKeys`, the one table of every `config.yaml` key with its blank value and its one-line comment. `StarterYAML` and the key filling both read it. A key is filled only when its blank value loads exactly like a missing key, so filling never changes what the file means.
- **`internal/paths`** reads the environment through an injected lookup and never uses `os/user` or `os.UserConfigDir`.
- **`internal/initgen`** decides function names, renders the script and replays the last good snapshot when needed. `Check` does the same work as `Generate` but writes nothing, so `doctor` can look at a setup without changing it. `names.go` holds `ResolvedNames`, the names an add-on is told, and `CheckName`, the refusal text for one name in one shell. `generate.go` also writes the completer prelude once and a stub after each function. `names.go` also names a wrap: the wrapper takes the wrapped command's name in override mode and `COMMAND-enhanced` in side-by-side mode, and the escape hatch `COMMAND-ordinary` exists only in override mode (`wrapMode`, `commandClaimant`, `originalClaimant`). `generate.go` renders the two kinds (`KindWrap`, `KindOriginal`) and looks at no `PATH` while it does.
- **`internal/initgen/failclosed.go`** keeps `<state>/failclosed-wraps.json` up to date with the add-ons that loaded (`updateFailClosed`) and builds a stub add-on for each enabled one that did not (`failClosedStubs`). Its wrappers render as refusing functions and its prompt as the `[k8s:?]` stub. `generate.go` also renders the prompt functions (`writePrompts`).
- **`internal/addon`** runs every call with a process group, a size cap and a timeout. It caches manifests by the executable's file details. `lifecycle.go` holds the export and import calls and the environment they get, and `doctor.go` holds the `__doctor` call. `names.go` renders `MW_COMMAND_NAMES`, `complete.go` is the `__complete` call (`RunComplete`, bounded by `CompleteTimeout`), `validate.go` is the `__validate` call and `uienv.go` renders `MW_UI`. `event.go` is the `__event` call (`RunEvent`): one JSON answer, a size cap and cleaned text, delivered at most once. `fill.go` is the `__fill` call (`RunFill`), made only to an add-on that lists the `fill` feature.
- **`internal/directive`** handles [directives](../site/en/glossary.html#directive), the changes an add-on asks the shell to make. Validation is all or nothing, and it owns the denied names and the safe write into the shell's temporary file.
- **`internal/dialect`** is the only place that quotes values or splices a function name into code. It also renders the completer stubs (`RenderCompletePrelude`, `RenderComplete`, `RenderEntryComplete`), and `HasCompletion` says which shells have them. `RenderWrap` renders a wrapper function that falls back to the real command, and `RenderWrapOriginal` renders the escape hatch that never involves the core. All three templates hold both.
- **`internal/dialect/templates`** has, next to `wrap` and `wrap-original`, the `wrap-failclosed` template of a fail-closed wrapper, `wrap-refuse` for its refusing stub, `prompt-kubeconfig` for a prompt function and `prompt-refuse` for its stub, in each of the three shells. `RenderWrap`, `RenderWrapRefuse`, `RenderPrompt` and `RenderPromptRefuse` render them, and `dialect.KindRefuse` marks a stub in a `FunctionSpec`.
- **`internal/dialect/shellnames`** holds 18 lists named `<lane>-<shell>-builtins` or `-reserved`. Regenerate them with `make gen-shell-names`, never by hand.
- **`internal/fsutil`** offers atomic writes, reads that trust only your own regular files, and the locked read-modify-write `UpdateFile`. `InstallFile` writes a file next to its target and renames it into place, so a symlink there is replaced, never followed. `WithLock` runs a function while it holds a lock file, and the installer takes its whole-operation lock with it.
- **`internal/yamlio`** is the only non-test package that imports the YAML library, and it can edit YAML without losing comments. `patch.go` changes one scalar in the original bytes and leaves everything else as it was (`SetScalar`, which refuses with `ErrUnsupportedLayout` rather than guess), with a node-tree fallback that tags values correctly (`SetPathTagged`, `MapSetTagged`). `EnsureKey` and `EnsureKeyComment` add a missing key with a blank value, and optionally its comment on the same line. A key that is already there is left byte for byte, whatever its value. `EnsurePath` is the node-tree form of the same thing.
- **`internal/matcher`** holds the [fuzzy matching](../site/en/glossary.html#fuzzy-match) shared by the repo add-on's jump and the picker. `Sanitize` strips control and bidirectional characters.
- **`internal/picker`** is the core's [picker](../site/en/glossary.html#picker), built with Bubble Tea, plus its plain-text fallback. Only the core draws it, on `/dev/tty`. Three small files handle an Enter typed before the picker appeared. `typeahead.go` holds `pendingReader`, which turns that queued Enter into a selection on every system. `typeahead_linux.go` switches the terminal to raw mode itself and counts the bytes already queued with `TIOCINQ`. `typeahead_other.go` is the stub for other systems, which counts none. `Options` and `DefaultOptions` hold the display settings (rows, layout, prompt, cursor, marker, colours) that `RunWith` and `NewWith` take, and a request `Title` is drawn as the first line and printed first by `WritePlain`. A request can also carry `Sections`, groups of items with their own title and header. `Normalize` turns any request into its list of sections and `Count` counts the items in them. In the picker, Tab and Shift-Tab jump between sections (`jumpSection`), and the plain listing prints a `── title ──` line before each non-empty section.
- **`internal/formrun`** is what the core and the repo add-on both use to open an editor or a form. `editor.go` runs `$VISUAL` or `$EDITOR` by argument list, never through a shell. `form.go` runs huh forms with the Ctrl-Z rules, `suspend_linux.go` holds the terminal's suspend character off and `flush_linux.go` discards typed-ahead input. It prints nothing and never exits: a line-mode form that was interrupted returns `InterruptedError` to its caller. `cmd/my-workspace-repo/boundary_test.go` lists it among the packages the repo add-on may import. `fields.go` has the pieces of the multi-field forms of the rbt add-on: the key lists (`PrevKeys`, `NextKeys`, `SubmitKeys`, `CancelKeys`), the hint line `FieldKeys`, `HintedInput` and `FieldsFilter`. `lists.go` has the list fields. `NewHintedList` wraps a multi-select inside a form with several fields, and `NewChecklist` wraps a checklist that is alone in its form (`repo scan`, the export working trees, the detected bug IDs of a new post). Both switch huh's hidden `/` filter off and show a hint line built from the keys that really act (`ListKeys`, `ShortListKeys` for a narrow terminal, `ChecklistKeys`). Ctrl-J and Ctrl-K leave a list for the next or previous field (`ListNextKeys`, `ListPrevKeys`).
- **`internal/table`** has two functions. `Write` prints a header and rows as columns separated by two spaces, behind a one-character mark column (the repo add-on marks a missing folder with `✗`), and `WriteBare` does the same without the mark column. Every cell goes through `matcher.Sanitize`, and widths are display widths, so wide characters line up. There is no colour. The repo add-on's `repo ls` and the rbt add-on's request, bug, profile and link listings all print through it.
- **`internal/namecheck`** is text scans and stats only: nothing is sourced, started or executed. `PathCommand` looks for a command on `PATH` with a timeout, `RCAliasFiles` and `FindAlias` look for an alias in each shell's rc files, and `FishFunctionFile` for a fish function file. `doctor` (`names.go`) and `addons enable` and `addons rename` share it, so they agree on what a clash is.
- **`internal/shellarg`** has one function. `Quote` leaves a word of plain characters as it is, keeps a leading `~` open so the shell still expands it, and puts anything else in single quotes written the same way in bash, zsh and fish. A word with control characters is shown as a placeholder instead, because it could not be pasted as shown. The repo add-on and the rbt add-on both use it for the lines they tell the user to paste.
- **`internal/rbtaddon`** is the whole rbt add-on, and `cmd/my-workspace-rbt` only calls it. By file group: dispatch is `app.go` (the `App` and the `review` verbs, each registered from `init()`), `handlers.go` (the manifest and the handlers) and `repoctx.go` (the current repo, asked of the core through `repo.resolve`). The wrap and the plan are `wrap.go` (the wrapper's own flags are split from rbt's, then the options to add are planned) and `realrbt.go` (finds the real rbt and hands the terminal over, with the nested-call guard `MW_RBT_WRAP_ACTIVE`). The option table is `optable_gen.go` (generated, never edited by hand) and `optmatch.go` (does the user's word list already hold an option, in any spelling that Python 2.7's argparse accepts). The bug IDs are `bugs.go` (split as rbt splits them, read back from the argv that was sent, merged into one `--bugs-closed` token) and `bugprofile.go` (the per-profile bug pattern and link template: their checks, the branch match, the link expansion, and the link resolver that `bug show`, `bug ls` and search use). The profile fields `bug_from_branch`, `bug_url`, `bug_detect` and `bug_patterns` are wrapper-only and never injected, and `api_token` is injected only when the installed rbt accepts it. Profiles, links, records and state are `profile.go` and `profile_cmd.go` (`rbt.yaml`), `links.go` and `link_cmd.go`, `records.go`, `alias_cmd.go` and `bug_cmd.go` (`rbt.reviews.yaml`), `resolve.go` (which profile a call gets) and `state.go` (`state.json`, the link offers the user said no to). Capture and offers are `capture.go` (runs `rbt post` as a waited child and reads the new review request number), `offer.go` (offers to save it under a suggested alias), `linkoffer.go` (asks once to link an unlinked repo) and `update.go` (`review update`, which finds its request by alias or by bug). `search.go` opens the core's picker over the saved review requests and bugs (and opens a bug's link), `form.go` holds the profile form, `help.go` and `complete.go` answer help and Tab, and `doctor.go`, `validate.go` and `event.go` (the `repo.renamed` event) answer the other verbs. `export.go` and `import.go` carry the add-on's files to another home, and the login cookie and the API tokens only when asked. Six files hold the newer flows:

| File | What it does |
| --- | --- |
| `names.go` | Resolves a name that a command takes: an exact name runs at once, otherwise the core's picker opens with the typed text filled in (`resolveName`). It also strips an `alias:` or `bug:` prefix (`parseKindPrefix`) and asks y/N before a removal (`confirmRemove`). |
| `detect.go` | Finds bug IDs for a new post in the branch name and the branch's commit messages, through local git calls only (`scanGitForBugs`, `detectBugs`). It compiles the profile's `bug_patterns` and holds the built-in default with its ignore list. |
| `detectform.go` | The checklist a new post shows before rbt runs, for the detected IDs that are not sent automatically (`detectPrompt`). Enter sends the ticked ones and Esc posts without them. |
| `caps.go` | Asks the installed rbt whether it accepts `--api-token` for the verb being run (`rbt <verb> --help`) and fails closed. The answer is cached per verb in `rbt-caps.json` for a day, keyed by the `rbt --version` line too (`probeRbtCaps`, `rbtVersionLine`, `cachedRbtCaps`). |
| `bugform.go` | The form of `bug add` without an ID: ID, title and note, then the saved review requests to file the bug under, the only list where you tick several. |
| `fill.go` | The `__fill` handler. Before `config edit rbt` opens `rbt.yaml`, it adds every missing key with its comment and never changes a value (`Fill`, through `ProfileStore.Fill`). |

## Moving and checking a workspace

These packages carry a workspace to another machine and check that the setup is healthy. [Architecture](architecture.md#exporting-a-workspace) follows the flows step by step. This table tells you where each part lives.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/portable` | The export, import and inspect flows, and the config merge between them. | `Export`, `Import`, `Resume`, `Inspect`, `MergeConfig` |
| `internal/bundle` | The bundle file: its format, password envelope and size limits. | `Write`, `Read`, `WriteStream`, `ReadStream`, `Manifest`, `Contents` |
| `internal/backup` | The timestamped folder that holds the old copy of every file an import changes. | `New`, `Session.Save`, `Session.MoveIn` |
| `internal/secrets` | Finds secrets in text and masks them. | `Scan`, `Mask`, `ScanTreeFile` |
| `internal/rchook` | The only code that edits a user's [rc file](../site/en/glossary.html#rc-file). | `PlanInstall`, `PlanRemove`, `Compute`, `Preview`, `Apply`, `Detect` |
| `internal/ttyio` | Questions and password prompts on `/dev/tty`. | `Confirm`, `ReadPassword`, `TypedName` |
| `internal/doctor` | The checks of `doctor` and the repairs of `doctor --fix`. | `Run`, `Register`, `PlanFixes`, `ExitCode` |

Notes:

- **`internal/portable`** speaks to add-ons only through the lifecycle calls in `internal/addon`. The bundle is reached only through `internal/bundle`. The files `export.go`, `import.go` and `inspect.go` are the three commands. The config is handled in `merge.go` and `configpaths.go`, the programs inside a bundle in `binaries.go`, and the data that waits for `import --resume` in `pending.go` and `step.go`. Working trees have their own files: `trees.go` declares, selects, measures and packs them (with the export checklist and the progress line), `restore.go` unpacks them through `os.Root` and places them, and `space_linux.go` answers the free-space question, where `space_other.go` says it cannot tell. `step.go` leaves an imported add-on disabled when a command it wraps is missing on this machine (`wrapGuard`), and `export.go` passes `--with-rbt-cookies` on to the add-on.
- **`internal/bundle`** reads and writes with the same limits, so a bundle that `Write` makes is always one `Read` accepts. `Read` refuses a wrong password and a damaged or newer file, and it stops a decompression bomb at the size cap. It lists files whose checksum does not match instead of failing. `stream.go` is format 2: `WriteStream` and `ReadStream` carry working trees as streamed `trees/NNNN.tar` entries after the in-memory ones, and a bundle without trees stays format 1.
- **`internal/backup`** creates nothing until the first copy, never deletes anything, and keeps the first copy of a file when the same import saves it twice. `MoveIn` moves a whole folder into the session instead of copying it, for a working tree that an import overwrites, and refuses to cross devices (`ErrCrossDevice`).
- **`internal/secrets`** is the core's own scanner. It finds passwords in URLs, keys named like secrets and PEM private keys. A clean scan means nothing it knows, not nothing secret. `files.go` (`ScanTreeFile`) judges one file of a working tree by its name and content.
- **`internal/rchook`** owns every byte the core writes into an rc file. `Compute` and `ComputeRemove` are pure functions on the file's text, and `Apply` writes the result atomically after saving the old file.
- **`internal/ttyio`** never touches stdin or stdout, because a shell function may be capturing stdout and a pipeline may feed stdin. `ReadPassword` restores the terminal on Ctrl-C and ignores Ctrl-Z.
- **`internal/ttyio/typedname.go`** is the typed confirm of the kube guard. `TypedName` writes a banner on `/dev/tty` and is true only when the line typed is exactly the wanted name. It reports no terminal when the process is not in the terminal's foreground process group (`typedname_linux.go`; on other systems it always reports none, so the guard blocks). Ctrl-C cancels the read without ending the process.
- **`internal/doctor`** has one section per area, each added with `Register`. The core's checks are in `core.go`, `names.go`, `pathscan.go` and `pending.go`. `addons.go` runs the add-ons' own checks in parallel, and `fix.go` plans the repairs. `render.go` prints the text and JSON reports. `core.go` also warns when an enabled add-on declares neither `help` nor `complete`. `names.go` accepts the shadow that an rbt wrapper puts over the real `rbt` on purpose, and the rbt add-on's own checks come through the same `__doctor` call as every other add-on's. `install.go` is the Install section. It reads `installed.yaml` and reports whether the recorded files are still there with the recorded sha256, whether the running core is the recorded version and whether the core's folder is on `PATH`. It never runs anything.

## Installing

These packages put the core and its add-ons on disk, keep the install record and carry the add-ons inside a release core. [Architecture](architecture.md#installing) follows the install, add-on and uninstall flows step by step. This table tells you where each part lives.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/install` | Places the core and its add-ons, reads the release files and the install sources, and keeps `installed.yaml`. | `ResolveLayout`, `InstallCore`, `PlaceAddon`, `Obtain`, `ResolveSource`, `FetchVerified`, `UpdateRecord`, `Compare` |
| `internal/embedded` | The add-ons a release core carries inside itself. They are built in only with the build tag `embedaddons`. | `Index`, `Open`, `ErrNotEmbedded` |

Notes:

- **`internal/install`** has one file per building block. `layout.go` works out where the core and the add-ons go (`DefaultLayout`, `ResolveLayout`) and writes the PATH line for each shell (`OnPath`, `PathLine`). `version.go` compares versions by semver 2.0 (`Compare`) and treats `dev` as unknown. `release.go` names the release assets and reads `checksums.txt` and `manifest.json` strictly (`ParseChecksums`, `ParseManifest`, `MarshalManifest`). `record.go` reads and writes `installed.yaml` under a lock with mode 0600 (`LoadRecord`, `UpdateRecord`) and strips passwords from source URLs (`CleanSource`). `source.go` picks the source from `--from`, `MW_INSTALL_SOURCE` and `core.install_source` (`ResolveSource`), and reads a URL, a folder or a `.tar.gz` through one `Source` interface (`ParseSource`). `fetch.go` downloads with size and time caps and checks each file against both release files (`FetchVerified`). `tarsrc.go` unpacks a release tarball and refuses the whole archive when an entry is not a plain file or folder, has a `..` part or breaks a size cap. `selfinstall.go` copies the running core into place (`InstallCore`) and asks an existing core for its version (`ExistingCoreVersion`). `addonplace.go` stages, checks and renames one add-on (`PlaceAddon`), and removes add-ons only from the managed folders (`ManagedDirs`, `Inventory`, `RemoveAddon`). `obtain.go` chooses between the embedded copy and a verified download (`Obtain`), and `install.go` places an embedded add-on (`PlaceEmbeddedChecked`).
- **`internal/embedded`** is empty in a normal build. `embed_off.go` (tag `!embedaddons`) makes `Index` report nothing and `Open` return `ErrNotEmbedded`, so a clean checkout builds, vets and tests with no staged files. With `-tags embedaddons`, `embed_amd64.go` or `embed_arm64.go` embeds `assets/linux_<arch>/`: one `my-workspace-<name>.gz` per add-on and an `index.json`. `tools/release stage` writes that folder, and git ignores it (`/internal/embedded/assets/` in `.gitignore`). `embedded.go` checks the index and caps each add-on's size while it decompresses it. `internal/install` checks the sha256 as it writes the file. `embedded_on_test.go` runs only with the tag, in the Docker build stage.

## The repo add-on

The repo add-on keeps your repository list and moves your shell to a checkout.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/repoaddon` | Saves repository [profiles](../site/en/glossary.html#profile) in `repo.yaml` and jumps to them. | `Run`, `Query`, `Store`, `Resolve`, `ResolvePath`, `LoadSettings`, `Order` |

A profile is one saved entry for a repository checkout. The package has one file per subcommand: `add.go`, `clone.go`, `scan.go`, `ls.go`, `edit.go`, `mv.go`, `relocate.go` and `rm.go`. Then:

- `resolve.go` holds the matching rules a jump tries in order.
- `jump.go` holds the jump and the picker flow, and `resolvepath.go` the `repo.resolve` answer. A sub-folder that does not exist no longer fails the jump: it stops at the deepest folder that does exist and warns. A jump also prints one `→ alias (folder)` line unless `quiet_jump` is set.
- `clone.go` also covers the optional ref (`chooseRef` opens the core's picker over the remote's branches and tags), the fallback folder when the usual one is taken (`cloneTargets`) and the alias it asks for when a remote and ref are cloned a second time (`duplicateAlias`).
- `store.go` holds the locked, comment-preserving store (`Store.UpdateEach` changes many profiles in one locked write), `settings.go` the settings (including `single_branch` and `quiet_jump`) and `recent.go` the recent-use state.
- `infer.go` guesses project and version and hides secrets in URLs, and `gitx.go` makes the git calls.
- `export.go`, `import.go` and `doctor.go` answer the three lifecycle verbs. Export writes `repo.yaml` and the recent history with portable paths and lists the secrets in it. Import merges profiles with `Store.Merge`, asks which missing repositories to clone again and clones them with the code of `repo clone`. Doctor only reads and reports missing checkouts.
- `drift.go` is doctor's check for git drift. Three read-only git calls gather the facts of a checkout (`gatherFacts`), and `driftChecks` decides from them without running git. With `doctor --online` it also asks the remote with `git ls-remote`.
- `complete.go` answers `__complete` for the repo add-on (sub-commands, flags, profile targets and folders, built on `CompleteArgs`), and `validate.go` answers `__validate` for `repo.yaml` with the store's own decoder.
- `rows.go` holds the columns of the picker and `repo ls` (`ParseColumns`, `CellsFor`) and the marks that follow the user's symbol setting. `repo ls` and the `repo scan` summary print through `internal/table` (`WriteTable`).
- `edit.go` also holds `resolveOne`, which `repo edit`, `repo mv` and `repo rm` use to find the one profile they change: a missing name, no match or several matches open the picker instead of failing. `rm.go` asks y/N on the terminal before it removes a profile, and always for a picked one.
- `fill.go` is the `__fill` handler. Before `config edit repo` opens `repo.yaml`, it adds every missing profile key with its comment (`Store.Fill`) and never changes a value. A missing file is not created.
- `form.go` holds the profile form's keys. The form runner, the editor launcher and the typed-ahead flush live in `internal/formrun`, and `editor.go` and the `runForm` wrappers only keep this add-on's old names for them.

## The kube add-on

The kube add-on guards `kubectl`, keeps the cluster registry in `kube.yaml` and switches clusters. [The kube guard](architecture.md#the-kube-guard) explains the design.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/kubeaddon` | The whole kube add-on; `cmd/my-workspace-kube` only calls it. | `Manifest`, `Handlers`, `Run`, `Scan`, `Classify`, `Resolve`, `LoadRegistry`, `LoadState`, `ParseKubeconfig` |

Each feature file registers its own `kube` verbs (`registerVerb`) and manifest parts (`registerHook`) from `init()`, so a new verb never edits the dispatch.

| File | What it does |
| --- | --- |
| `handlers.go`, `app.go` | The manifest and the dispatch of the three commands. |
| `guard.go` | The guard: the decision order, the confirm and the exec of the real kubectl (`execKubectl`, a seam the tests replace). |
| `scan.go`, `policy.go`, `optable_gen.go` | Reading argv the way kubectl does (`Scan`), the verb classes and the built-in policy table (`Classify`, `effectiveAction`), and the tables generated from the real kubectl. Never edit `optable_gen.go` by hand. |
| `inject.go` | Adding `--context` for a pinned cluster, and the verbs it is never added to. |
| `resolve.go`, `kubeconfig.go`, `kuberc.go` | The target kubectl would use (`Resolve`, `Target`), the minimal kubeconfig parser and the kuberc settings that change the target. |
| `registry.go`, `validate.go` | `kube.yaml`: loading, the checks (`checkRegistry`, also the `__validate` answer) and every write through `App.editRegistry`. |
| `manage.go`, `importcmd.go`, `rm.go`, `color.go`, `status.go` | The `kube` verbs: `add`, `ls` and `prod`, then `import`, `rm`, `color` and `status`. |
| `copy.go` | The copies under `<config>/kube/` that `kube add --copy` makes. |
| `switch.go`, `symlink.go`, `state.go` | `kc`: the exports of one terminal, the global link swap with its backup and lock, and `state.json`. |
| `prompt.go`, `promptindex.go` | The prompt declaration and the writer of the index. |
| `banner.go` | The confirm banner on `/dev/tty`, with credentials stripped and control characters replaced. |
| `complete.go` | Tab: cluster names, verbs, flags, and kubectl's own completion relayed from the real kubectl within 350 ms. |
| `doctor.go`, `export.go`, `import.go` | The three lifecycle verbs. Doctor only looks, export sends `kube.yaml` with portable paths and the copies, and import merges without overwriting. |

## Public surface for add-on authors

The public surface is the set of packages that add-on authors may import. Treat every exported name here as a promise to existing add-ons.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `pkg/protocol` | The shared rules between the core and add-ons. | `Version`, `Manifest`, `Directive`, `PickRequest`, `PickSection`, `RepoResolveRequest`, `CompleteAnswer`, `ValidateRequest`, `FillRequest`, `Symbols`, `TreeDecl` |
| `pkg/addonsdk` | The Go SDK that add-ons are built with. | `Main`, `MainWithInit`, `MainFull`, `FromEnv`, `Context`, `Handlers`, `CommandSpec`, `CompleteArgs`, `DecodeSettings`, `PortablePaths`, `BackupFile`, `ExitCode` |

`pkg/protocol` holds the version, verbs, directive ops, environment variable names and manifest types. It also has the query and pick request and answer types, exit codes and limits. `lifecycle.go` has the export, import and doctor types (the working-tree declarations among them) and the limits that fit together. `complete.go` has the `__complete` and `__validate` verbs, the `help`, `complete` and `validate` features, the declared files, the answer types and their limits, and the `Symbols` that `MW_UI` carries. It also has the `__fill` verb with `FillRequest` and `FillAnswer` and the `fill` feature. `pick.go` has `PickSection`, and a `Setting` may carry a one-line `Summary` that the core writes as the comment of a key it adds. Changes follow the compatibility policy in [Add-on protocol and SDK](addon-protocol.md#compatibility-policy).

`pkg/addonsdk` reads the environment, including `Context.DoctorOnline`, which is true when `doctor --online` made the call (the core sets `protocol.EnvDoctorOnline` for it). It appends directives and dispatches `__manifest`, `__init`, `run`, `__query`, `__export`, `__import`, `__doctor`, `__complete` and `__validate`. It also offers `Pick`, `Query` and `DecodeSettings`. `Context.CommandName` and `Context.Symbols` give an add-on the user's command names and message marks. `Handlers.Complete`, `Handlers.Validate` and `Handlers.Fill` serve the newer verbs, and the SDK adds the matching feature to the manifest it prints. `help.go` holds `CommandSpec`, one definition of a command's flags that yields help, usage errors and flag candidates, and `completeargs.go` holds `CompleteArgs`, which completes flags, flag values and positionals from it. `PortablePaths` and `BackupFile` in `lifecycle.go` help an add-on move its paths and back up its files.

## Tests and tools

These directories hold the tests that need a real shell, the Docker images they run in, and a developer tool.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `test/shelltest` | Tests that drive real bash, zsh and fish through a terminal. | `harness.go`, `script_test.go`, `function_test.go` |
| `test/shelltest/testdata` | Saved init output and command scripts for those tests. | `golden/bash.golden`, `script/` |
| `test/docker` | The Dockerfile for the test images. | `Dockerfile` |
| `test/release` | The Docker build of a release with GoReleaser, and the check of its output. | `Dockerfile.release`, `images.env`, `check-dist.sh` |
| `test/sandbox` | A container for trying my-workspace by hand. | `README.md`, `Dockerfile` |
| `test/fixtures` | Small stand-in programs for tests, and output captured from real programs. | `bin/mw-fake-argv`, `rbt06-real/` |
| `tools/shellnames-gen` | Turns shell test output into the committed name lists. | `main.go` |
| `tools/rbt-oracle` | Turns the real RBTools 0.6 releases into the rbt add-on's committed oracle files. | `main.go`, `introspect.py` |
| `tools/kube-oracle` | Turns the real kubectl v1.37.3 into the kube add-on's generated tables and oracle file. | `main.go`, `introspect.sh`, `pins_test.go` |
| `tools/release` | The local release tool: it stages the add-ons to embed, then builds and checks the release files. | `main.go`, `stage.go`, `install.sh` |

More about each:

- `test/shelltest` holds the pty-driven shell in each Docker image and every test that needs one. That covers conformance, startup faults, the picker, forms, the txtar scripts, golden init output and the shell-name drift check. It also covers the password prompts, the hook, import with a terminal and moving a workspace between two homes.
- `test/shelltest/testdata` has `golden/` (rendered init text per shell) and `script/` (txtar CLI scripts). The `wrap-bash.golden`, `wrap-zsh.golden` and `wrap-fish.golden` files there pin the rendered wrapper functions.
- `test/shelltest/gitfixture.go` builds the git remotes the tests clone from. `buildRemote` makes the shared one, and `buildVersionRemote` makes a second one with the branches `main`, `1.0.0` and `1.0.0-temp`. The testscript command `mkremote2` calls it. [Testing](testing.md#the-testscript-layer) explains why it is separate.
- `test/docker` builds the binaries in one stage and the `latest`, `min` and `fish31` lane images. A lane is a Docker image with pinned shell versions. Its build stage also makes the release fixtures that the installer tests use, and a `busybox` stage builds the image for `make test-install-oneshots`.
- `test/release` holds `Dockerfile.release`, the Docker build that `make release-snapshot` runs, `images.env`, which pins the GoReleaser image by digest, and `check-dist.sh`, which checks a release folder: exactly the nine files, every checksum, the ELF headers and CPU of each binary, `install.sh` and the manifest's version. [Workflow](workflow.md#releasing) explains how to run them.
- `test/sandbox` builds the `latest` and `min` sandbox images (source only, no `.git`), and its README walks you through them. See [Testing](testing.md#trying-my-workspace-by-hand-in-a-sandbox).
- `bin/mw-fake-argv` stands in for external commands and records the arguments it was called with. Called as `rbt`, it also answers the way RBTools 0.6.3 does ([the fake rbt](testing.md#the-fake-rbt-and-the-rbtools-oracle)).
- `test/fixtures/rbt06-real` holds what the real RBTools 0.6 and 0.6.3 printed, captured once, so tests can compare the fake and the add-on's parsers with the real text ([real-output fixtures](testing.md#the-fake-rbt-and-the-rbtools-oracle)).
- `tools/shellnames-gen` runs on the host through `make gen-shell-names`. It is written in Go, so nothing depends on the host's `sed` or `awk`.
- `tools/rbt-oracle` runs on the host through `make gen-rbt-oracle`. It fetches the RBTools tarballs, checks their sha256 and writes the add-on's option table and test data, and the fake rbt's help text, from what a Python 2.7 container read out of the real releases. Nothing from it ships.
- `tools/kube-oracle` runs on the host through `make gen-kube-oracle`. It downloads kubectl for linux/amd64 and linux/arm64, refuses unless both match the sha256 pinned in its `pins`, runs the binary only inside a locked-down `alpine:3` container and writes `internal/kubeaddon/optable_gen.go` and `internal/kubeaddon/testdata/oracle/kubectl-v1.37.3.json`, or nothing. `TestKubectlPins` keeps the pins of `test/docker/Dockerfile` in step with it ([Testing](testing.md#the-kube-guard)). Nothing from it ships.
- `tools/release` has one file per subcommand, each registered from `init()`. `stage.go` builds the add-ons and writes the gzip payload and `index.json` for `internal/embedded`. `flatten.go` copies GoReleaser's output to flat asset names. `manifest.go` writes `manifest.json` after re-hashing every asset against `checksums.txt`. `installsh.go` stamps `install.sh`, the POSIX sh bootstrap that users pipe into `sh`. `collect.go` copies only the release files into the output folder and re-hashes each one. `assemble.go` builds the test release folders of the Docker build stage. You run it as `go run ./tools/release <subcommand>`, but `make release-snapshot` and `make build-embedded` call it for you.
