# Conventions

> 한국어: [conventions.md](ko/conventions.md)

These are the rules the code already follows, so that new code looks like the old. Where a test enforces a rule, the test is named.

## Language and dependencies

Go, with a floor of Go 1.26 (`go 1.26.0` in `go.mod`). Linux is the only target platform, and the binaries are static (`CGO_ENABLED=0`).

| Dependency | Used for |
| --- | --- |
| `github.com/spf13/cobra` and `pflag` | The core's command tree, and flag parsing in the repo add-on. |
| `go.yaml.in/yaml/v3` | YAML for all user files, only through `internal/yamlio`. |
| `charm.land/bubbletea/v2`, `bubbles/v2`, `lipgloss/v2`, `huh/v2` | The picker (Bubble Tea) and the repo add-on's forms (huh). Use the v2 import paths only. |
| `github.com/sahilm/fuzzy` | Fuzzy matching, only through `internal/matcher`. |
| `github.com/gofrs/flock` | The advisory lock behind `fsutil.UpdateFile`. |
| `github.com/charmbracelet/colorprofile`, `x/ansi` | Colour profile detection and width-aware truncation for the picker. |
| `github.com/creack/pty`, `github.com/rogpeppe/go-internal` | The pty harness and `testscript`, tests only. |

## What not to use

| Avoid | Use instead |
| --- | --- |
| `gopkg.in/yaml.v3`, `yaml.v2` or another YAML library | `internal/yamlio`. `cmd/my-workspace-example/boundary_test.go` fails if anything else imports a YAML module. |
| `os/user`, `os.UserConfigDir` | `internal/paths` and `$HOME`. The first misses LDAP users in a static build, the second differs on macOS. |
| `spf13/viper` | The loader in `internal/config`, which keeps strict keys and exact line numbers. |
| `go-git` | `os/exec` with the user's real `git` (argv only, never a shell, `--` before a URL). |
| A plugin RPC framework | Plain executables with JSON and typed directives. |
| POSIX-only shell-escape helpers for fish output | `dialect.QuoteFish`. Fish single quotes follow different rules. |
| Add-ons that print shell code | Typed directives rendered by the core. |
| `huh` `Select` as the fuzzy picker | The core's picker. `huh` filtering is substring only; use it for forms. |
| Unmaintained prompt libraries | `huh` v2 or the standard library. |

## Output

- stdout is for data a caller captures: the init script, JSON answers, listings meant to be piped. Everything else goes to stderr, including warnings, progress and the picker's plain listing.
- Warnings are one line, `my-workspace: SOURCE[ line N]: PATH: MESSAGE`, built with `internal/diag`. They name a key path and a line number and never echo a configuration value.
- Any text that comes from a file, a remote or an add-on and is printed to a terminal passes through `matcher.Sanitize` first. In the repo add-on use `App.errf`, which sanitises every string and error argument, instead of `fmt.Fprintf` for messages that interpolate anything not fixed in the source.
- Credentials in remote URLs are redacted with `RedactURL` wherever a remote is shown or sent to another add-on.
- Exit codes mean something. 0 success, 1 failure, 2 usage, 75 no terminal, 130 cancelled, and the core's `run` codes 65, 70, 78 and 127. Do not reuse 2 for a new meaning.

## Files and paths

- Directories come only from `internal/paths`, resolved from an injected environment lookup. Tests pass their own lookup instead of touching the process environment.
- A file you write is written atomically with `fsutil.WriteFileAtomic`, or modified in place under a lock with `fsutil.UpdateFile`, which follows symlinks so a file kept in a dotfiles checkout is written where it lives. Edit YAML through its node tree (`internal/yamlio`) so comments and the spelling of values survive.
- A file you read from the user's directories goes through a guard: `fsutil.ReadResolved` or `ReadOwnedRegular` (a regular file, owned by the user, size capped) so a FIFO or a huge file cannot hang a shell start.
- Cache files are regenerable and live in the cache directory. Anything the user would lose on a move belongs in the config directory.

## Shell code

- Shell text is produced only in `internal/dialect` and `internal/directive`. Names and values reach a shell only through the dialect's quoting, and a function name is validated again right before it is spliced into code.
- Anything that runs at shell start must be a fast pure function of configuration and cached manifests, and must degrade to a warning rather than break the shell.
- Bash and zsh code in templates uses `\builtin` and `\command` so an alias cannot hijack it. The words the generated code calls bare are listed in `dialect.templateWords`, and a test asserts the list cannot drift from the templates.

## Platform and build

- Guard platform-specific code with build tags (the add-on runner is `//go:build unix`).
- Makefile recipes are POSIX `sh` and use only portable tool flags. The usual development host is macOS, whose `sed` and `awk` differ from GNU. Text processing that matters happens in Go.
- Run `go vet ./...` and the tests before committing.

## Commit messages

Messages follow `type(scope): summary`, in the imperative, with a body of short bullets when the change needs one.

| Type | For |
| --- | --- |
| `feat` | A new feature, command or add-on behaviour. |
| `fix` | A bug fix or a review finding. |
| `test` | Tests only. |
| `docs` | Documentation only. |
| `refactor`, `perf`, `style`, `chore` | As their names say. |

The scope names the planned unit of work: a phase and plan such as `02-05`, a bare phase such as `02` for review follow-ups, or a quick-task id. Examples from the history: `fix(02): IN-07 read config.yaml through the ownership and size guard, never block on a FIFO` and `test(02-debug): clone counts a git killed by SIGINT/SIGTERM as interrupted`. Stage files by name rather than with `git add -A`, and commit each task separately.
