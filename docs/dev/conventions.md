# Conventions

> 한국어: [conventions.md](ko/conventions.md)

These are the rules the code already follows, so that new code looks like the old. They assume you know Go and cover only what is specific to this project.

Where a test enforces a rule, this page names the test, so you can see exactly what will fail.

If you read only two sections, read Output and Shell code. They protect the user's terminal and shell.

## Language and dependencies

Go, with a floor of Go 1.26 (`go 1.26.0` in `go.mod`). Linux is the only target platform, and the binaries are static (`CGO_ENABLED=0`). Each dependency has one job:

| Dependency | Used for |
| --- | --- |
| `github.com/spf13/cobra` and `pflag` | The command tree of the [core](../site/en/glossary.html#core), and flag parsing in the repo [add-on](../site/en/glossary.html#add-on). |
| `go.yaml.in/yaml/v3` | YAML for all user files, only through `internal/yamlio`. |
| `charm.land/bubbletea/v2`, `bubbles/v2`, `lipgloss/v2`, `huh/v2` | The [picker](../site/en/glossary.html#picker) (Bubble Tea) and the repo add-on's forms (huh). Use the v2 import paths only. |
| `github.com/sahilm/fuzzy` | [Fuzzy matching](../site/en/glossary.html#fuzzy-match), only through `internal/matcher`. |
| `github.com/gofrs/flock` | The advisory lock behind `fsutil.UpdateFile`. |
| `github.com/charmbracelet/colorprofile`, `x/ansi` | Detecting how many colors the terminal supports, and width-aware truncation for the picker. |
| `github.com/creack/pty`, `github.com/rogpeppe/go-internal` | A pseudo-terminal for the interactive tests, and `testscript`. Tests only, except that `creack/pty` is also used in `internal/rbtaddon` to open the pseudo-terminal rbt writes to on Linux. |

## What not to use

Each of these was considered and turned down. The right column says what to use instead and why.

| Avoid | Use instead |
| --- | --- |
| `gopkg.in/yaml.v3`, `yaml.v2` or another YAML library | `internal/yamlio`. `cmd/my-workspace-example/boundary_test.go` fails if anything else imports a YAML module. |
| `os/user`, `os.UserConfigDir` | `internal/paths` and `$HOME`. The first misses LDAP users in a static build, the second differs on macOS. |
| `spf13/viper` | The loader in `internal/config`, which keeps strict keys and exact line numbers. |
| `go-git` | `os/exec` with the user's real `git` (argv only, never a shell, `--` before a URL). |
| A plugin RPC framework | Plain executables with JSON and typed [directives](../site/en/glossary.html#directive). |
| POSIX-only shell-escape helpers for fish output | `dialect.QuoteFish`. Fish single quotes follow different rules. |
| Add-ons that print shell code | Typed directives rendered by the core. |
| `huh` `Select` as the fuzzy picker | The core's picker. `huh` filtering is substring only; use it for forms. |
| Unmaintained prompt libraries | `huh` v2 or the standard library. |

## Output

A [shell function](../site/en/glossary.html#shell-function) often captures stdout, so one stray line there can break the user's shell. These rules keep data and messages apart.

- stdout is for data a caller captures: the init script, JSON answers, listings meant to be piped. Everything else goes to stderr, including warnings, progress and the picker's plain listing.
- Warnings are one line, `my-workspace: SOURCE[ line N]: PATH: MESSAGE`, built with `internal/diag`. They name a key path and a line number and never echo a configuration value.
- Any text from a file, a remote or an add-on passes through `matcher.Sanitize` before it reaches a terminal. In the repo add-on, use `App.errf` instead of `fmt.Fprintf` for messages that interpolate anything not fixed in the source. It sanitizes every string and error argument.
- Credentials in remote URLs are redacted with `RedactURL` wherever a remote is shown or sent to another add-on.
- Exit codes mean something. 0 success, 1 failure, 2 usage, 75 no terminal, 130 cancelled, and the core's `run` codes 65, 70, 78 and 127. Do not reuse 2 for a new meaning.

## Files and paths

User files may sit in a dotfiles checkout or be written from two terminals at once. Every read and write therefore goes through a guard.

- Directories come only from `internal/paths`, resolved from an injected environment lookup. Tests pass their own lookup instead of touching the process environment.
- Write a file atomically with `fsutil.WriteFileAtomic`, or change it in place under a lock with `fsutil.UpdateFile`. `UpdateFile` follows symlinks, so a file kept in a dotfiles checkout is written where it lives.
- Edit YAML through its node tree (`internal/yamlio`), so comments and the spelling of values survive.
- Read a file from the user's directories through `fsutil.ReadResolved` or `ReadOwnedRegular`. They accept only a regular file, owned by the user and under a size cap, so a FIFO or a huge file cannot hang a shell start.
- Cache files are regenerable and live in the cache directory. Anything the user would lose on a move belongs in the config directory.

## Shell code

Generated shell code runs inside the user's interactive shell, so a quoting bug there is a security bug.

- Shell text is produced only in `internal/dialect` and `internal/directive`. Names and values reach a shell only through the dialect's quoting, and a function name is validated again right before it is spliced into code.
- Anything that runs at shell start must be a fast, pure function of configuration and cached [manifests](../site/en/glossary.html#manifest). It must degrade to a warning rather than break the shell.
- Bash and zsh code in templates uses `\builtin` and `\command`, so an `alias` cannot hijack it. The words the generated code calls bare are listed in `dialect.templateWords`, and a test asserts the list cannot drift from the templates.

## Platform and build

The binaries target Linux only, but the usual development host is macOS. These rules keep both working.

- Guard platform-specific code with build tags (the add-on runner is `//go:build unix`).
- Makefile recipes are POSIX `sh` and use only portable tool flags, because macOS `sed` and `awk` differ from GNU. Text processing that matters happens in Go.
- Run `go vet ./...` and the tests before committing.

## Commit messages

The history is where a later reader finds out why something changed, so each commit does one thing and says what. Messages follow `type(scope): summary`, in the imperative, with a body of short bullets when the change needs one.

| Type | For |
| --- | --- |
| `feat` | A new feature, command or add-on behavior. |
| `fix` | A bug fix or a review finding. |
| `test` | Tests only. |
| `docs` | Documentation only. |
| `refactor`, `perf`, `style`, `chore` | As their names say. |

The project ships in phases, and each phase is split into numbered plans (see [Workflow](workflow.md)). The scope names that unit of work: a phase and plan such as `02-05`, a bare phase such as `02` for follow-ups, or a quick-task id such as `261122-2pi`.

Examples from the history: `docs(02-14): picker keymap and the Ctrl-Z rule, English and Korean` and `test(02-debug): clone counts a git killed by SIGINT/SIGTERM as interrupted`. Stage files by name rather than with `git add -A`, and commit each task separately.
