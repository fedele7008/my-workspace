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

The core sets its version in `main`, which you can override with `-ldflags -X main.version=`. The repo add-on declares its [manifest](../site/en/glossary.html#manifest), the self-description the core reads: commands `repo` and `jump` and the capability `repo.resolve`. The example add-on imports only the public packages plus `internal/yamlio`, and `boundary_test.go` pins that limit.

## Core packages

These packages make up the core: commands, config, init and the calls to add-ons.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/cli` | The core's commands, built with cobra. | `NewRoot`, `Run`, `Main` |
| `internal/config` | Loads and checks `config.yaml`. | `Load`, `Default`, `StarterYAML`, `ValidAddonName`, `BrokenError` |
| `internal/paths` | Works out where the config, state, cache and add-on directories are. | `Resolve`, `Dirs` |
| `internal/initgen` | Generates the init script that defines the [shell functions](../site/en/glossary.html#shell-function). | `Generate`, `Check`, `ReadLastGood`, `HandshakeEnv` |
| `internal/addon` | Finds add-ons and runs the calls the core makes to them. | `Resolve`, `Discover`, `LoadManifest`, `Handshake`, `InitDirectives`, `RunQuery`, `ParseManifest`, `ContractEnv`, `RunExport`, `PrepareImport`, `RunDoctor` |
| `internal/directive` | Checks the changes add-ons ask for and turns them into shell code. | `Parse`, `Validate`, `RenderAllFor`, `Finalize` |
| `internal/dialect` | Writes code for each shell, including all quoting. | `Parse`, `Shell` and its `Render*` methods, `QuotePOSIX`, `QuoteFish`, `ReservedOrBuiltin`, `TemplateWords` |
| `internal/dialect/templates` | The bash, zsh and fish templates for the generated functions. | `bash.tmpl`, `zsh.tmpl`, `fish.tmpl` |
| `internal/dialect/shellnames` | Each shell's builtins and reserved words, generated from the real shells. | `README.md` |
| `internal/diag` | Prints one-line warnings to stderr. | `Warning`, `Write` |
| `internal/fsutil` | Safe file helpers. | `WriteFileAtomic`, `ReadOwnedRegular`, `ReadResolved`, `UpdateFile`, `GCStaleMatching` |
| `internal/yamlio` | The one wrapper around the YAML library. | `Unmarshal`, `UnmarshalNode`, `Marshal`, `Encode`, `MapSetScalar`, `SeqAppend` |
| `internal/matcher` | Fuzzy matching and cleaning text for display. | `Find`, `Join`, `Sanitize` |
| `internal/picker` | The interactive list for choosing one item. | `Run`, `New`, `Validate`, `Sanitized`, `WritePlain` |

Notes:

- **`internal/cli`** has the public `init`, `config init`, `addons`, `export`, `import`, `inspect`, `hook`, `doctor` and `version`, and the hidden `run`, `query` and `pick` that generated code calls. Failures map to exit codes 2 (usage), 65, 70, 78, and 127 for `run`. The new commands also use 75 when they need a password or an answer and there is no terminal.
- **`internal/config`** covers declared and unknown keys, duplicate keys, add-on settings and the starter file text.
- **`internal/paths`** reads the environment through an injected lookup and never uses `os/user` or `os.UserConfigDir`.
- **`internal/initgen`** decides function names, renders the script and replays the last good snapshot when needed. `Check` does the same work as `Generate` but writes nothing, so `doctor` can look at a setup without changing it.
- **`internal/addon`** runs every call with a process group, a size cap and a timeout. It caches manifests by the executable's file details. `lifecycle.go` holds the export and import calls and the environment they get, and `doctor.go` holds the `__doctor` call.
- **`internal/directive`** handles [directives](../site/en/glossary.html#directive), the changes an add-on asks the shell to make. Validation is all or nothing, and it owns the denied names and the safe write into the shell's temporary file.
- **`internal/dialect`** is the only place that quotes values or splices a function name into code.
- **`internal/dialect/shellnames`** holds 18 lists named `<lane>-<shell>-builtins` or `-reserved`. Regenerate them with `make gen-shell-names`, never by hand.
- **`internal/fsutil`** offers atomic writes, reads that trust only your own regular files, and the locked read-modify-write `UpdateFile`.
- **`internal/yamlio`** is the only non-test package that imports the YAML library, and it can edit YAML without losing comments.
- **`internal/matcher`** holds the [fuzzy matching](../site/en/glossary.html#fuzzy-match) shared by the repo add-on's jump and the picker. `Sanitize` strips control and bidirectional characters.
- **`internal/picker`** is the core's [picker](../site/en/glossary.html#picker), built with Bubble Tea, plus its plain-text fallback. Only the core draws it, on `/dev/tty`. Three small files handle an Enter typed before the picker appeared. `typeahead.go` holds `pendingReader`, which turns that queued Enter into a selection on every system. `typeahead_linux.go` switches the terminal to raw mode itself and counts the bytes already queued with `TIOCINQ`. `typeahead_other.go` is the stub for other systems, which counts none.

## Moving and checking a workspace

These packages carry a workspace to another machine and check that the setup is healthy. [Architecture](architecture.md#exporting-a-workspace) follows the flows step by step. This table tells you where each part lives.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/portable` | The export, import and inspect flows, and the config merge between them. | `Export`, `Import`, `Resume`, `Inspect`, `MergeConfig` |
| `internal/bundle` | The bundle file: its format, password envelope and size limits. | `Write`, `Read`, `Manifest`, `Contents` |
| `internal/backup` | The timestamped folder that holds the old copy of every file an import changes. | `New`, `Session.Save` |
| `internal/secrets` | Finds secrets in text and masks them. | `Scan`, `Mask` |
| `internal/rchook` | The only code that edits a user's [rc file](../site/en/glossary.html#rc-file). | `PlanInstall`, `PlanRemove`, `Compute`, `Preview`, `Apply`, `Detect` |
| `internal/ttyio` | Questions and password prompts on `/dev/tty`. | `Confirm`, `ReadPassword` |
| `internal/doctor` | The checks of `doctor` and the repairs of `doctor --fix`. | `Run`, `Register`, `PlanFixes`, `ExitCode` |

Notes:

- **`internal/portable`** speaks to add-ons only through the lifecycle calls in `internal/addon`. The bundle is reached only through `internal/bundle`. The files `export.go`, `import.go` and `inspect.go` are the three commands. The config is handled in `merge.go` and `configpaths.go`, the programs inside a bundle in `binaries.go`, and the data that waits for `import --resume` in `pending.go` and `step.go`.
- **`internal/bundle`** reads and writes with the same limits, so a bundle that `Write` makes is always one `Read` accepts. `Read` refuses a wrong password and a damaged or newer file, and it stops a decompression bomb at the size cap. It lists files whose checksum does not match instead of failing.
- **`internal/backup`** creates nothing until the first copy, never deletes anything, and keeps the first copy of a file when the same import saves it twice.
- **`internal/secrets`** is the core's own scanner. It finds passwords in URLs, keys named like secrets and PEM private keys. A clean scan means nothing it knows, not nothing secret.
- **`internal/rchook`** owns every byte the core writes into an rc file. `Compute` and `ComputeRemove` are pure functions on the file's text, and `Apply` writes the result atomically after saving the old file.
- **`internal/ttyio`** never touches stdin or stdout, because a shell function may be capturing stdout and a pipeline may feed stdin. `ReadPassword` restores the terminal on Ctrl-C and ignores Ctrl-Z.
- **`internal/doctor`** has one section per area, each added with `Register`. The core's checks are in `core.go`, `names.go`, `pathscan.go` and `pending.go`. `addons.go` runs the add-ons' own checks in parallel, and `fix.go` plans the repairs. `render.go` prints the text and JSON reports.

## The repo add-on

The repo add-on keeps your repository list and moves your shell to a checkout.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `internal/repoaddon` | Saves repository [profiles](../site/en/glossary.html#profile) in `repo.yaml` and jumps to them. | `Run`, `Query`, `Store`, `Resolve`, `ResolvePath`, `LoadSettings`, `Order` |

A profile is one saved entry for a repository checkout. The package has one file per subcommand: `add.go`, `clone.go`, `scan.go`, `ls.go`, `edit.go` and `rm.go`. Then:

- `resolve.go` holds the matching rules a jump tries in order.
- `jump.go` holds the jump and the picker flow, and `resolvepath.go` the `repo.resolve` answer. A sub-folder that does not exist no longer fails the jump: it stops at the deepest folder that does exist and warns. A jump also prints one `→ alias (folder)` line unless `quiet_jump` is set.
- `clone.go` also covers the optional ref (`chooseRef` opens the core's picker over the remote's branches and tags), the fallback folder when the usual one is taken (`cloneTargets`) and the alias it asks for when a remote and ref are cloned a second time (`duplicateAlias`).
- `store.go` holds the locked, comment-preserving store, `settings.go` the settings (including `single_branch` and `quiet_jump`) and `recent.go` the recent-use state.
- `infer.go` guesses project and version and hides secrets in URLs, and `gitx.go` makes the git calls.
- `export.go`, `import.go` and `doctor.go` answer the three lifecycle verbs. Export writes `repo.yaml` and the recent history with portable paths and lists the secrets in it. Import merges profiles with `Store.Merge`, asks which missing repositories to clone again and clones them with the code of `repo clone`. Doctor only reads and reports missing checkouts.
- `drift.go` is doctor's check for git drift. Three read-only git calls gather the facts of a checkout (`gatherFacts`), and `driftChecks` decides from them without running git. With `doctor --online` it also asks the remote with `git ls-remote`.
- `form.go` and `formflush_linux.go` hold the profile form's keys and the flush of an Enter typed before the form appeared.

## Public surface for add-on authors

The public surface is the set of packages that add-on authors may import. Treat every exported name here as a promise to existing add-ons.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `pkg/protocol` | The shared rules between the core and add-ons. | `Version`, `Manifest`, `Directive`, `PickRequest`, `RepoResolveRequest` |
| `pkg/addonsdk` | The Go SDK that add-ons are built with. | `Main`, `MainWithInit`, `MainFull`, `FromEnv`, `Context`, `DecodeSettings`, `PortablePaths`, `BackupFile`, `ExitCode` |

`pkg/protocol` holds the version, verbs, directive ops, environment variable names and manifest types. It also has the query and pick request and answer types, exit codes and limits. `lifecycle.go` has the export, import and doctor types and the limits that fit together. Changes follow the compatibility policy in [Add-on protocol and SDK](addon-protocol.md#compatibility-policy).

`pkg/addonsdk` reads the environment, including `Context.DoctorOnline`, which is true when `doctor --online` made the call (the core sets `protocol.EnvDoctorOnline` for it). It appends directives and dispatches `__manifest`, `__init`, `run`, `__query`, `__export`, `__import` and `__doctor`. It also offers `Pick`, `Query` and `DecodeSettings`. `PortablePaths` and `BackupFile` in `lifecycle.go` help an add-on move its paths and back up its files.

## Tests and tools

These directories hold the tests that need a real shell, the Docker images they run in, and a developer tool.

| Directory | What it is for | Start with |
| --- | --- | --- |
| `test/shelltest` | Tests that drive real bash, zsh and fish through a terminal. | `harness.go`, `script_test.go`, `function_test.go` |
| `test/shelltest/testdata` | Saved init output and command scripts for those tests. | `golden/bash.golden`, `script/` |
| `test/docker` | The Dockerfile for the test images. | `Dockerfile` |
| `test/sandbox` | A container for trying my-workspace by hand. | `README.md`, `Dockerfile` |
| `test/fixtures` | Small stand-in programs for tests. | `bin/mw-fake-argv` |
| `tools/shellnames-gen` | Turns shell test output into the committed name lists. | `main.go` |

More about each:

- `test/shelltest` holds the pty-driven shell in each Docker image and every test that needs one. That covers conformance, startup faults, the picker, forms, the txtar scripts, golden init output and the shell-name drift check. It also covers the password prompts, the hook, import with a terminal and moving a workspace between two homes.
- `test/shelltest/testdata` has `golden/` (rendered init text per shell) and `script/` (txtar CLI scripts).
- `test/shelltest/gitfixture.go` builds the git remotes the tests clone from. `buildRemote` makes the shared one, and `buildVersionRemote` makes a second one with the branches `main`, `1.0.0` and `1.0.0-temp`. The testscript command `mkremote2` calls it. [Testing](testing.md#the-testscript-layer) explains why it is separate.
- `test/docker` builds the binaries in one stage and the `latest`, `min` and `fish31` lane images. A lane is a Docker image with pinned shell versions.
- `test/sandbox` builds the `latest` and `min` sandbox images (source only, no `.git`), and its README walks you through them. See [Testing](testing.md#trying-my-workspace-by-hand-in-a-sandbox).
- `bin/mw-fake-argv` stands in for external commands and records the arguments it was called with.
- `tools/shellnames-gen` runs on the host through `make gen-shell-names`. It is written in Go, so nothing depends on the host's `sed` or `awk`.
