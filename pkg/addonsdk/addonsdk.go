// Package addonsdk is the add-on side of protocol 1: it reads the protocol
// environment, appends directives as JSON lines for the core to validate and
// render, and dispatches the __manifest and run verbs. Add-ons never write
// shell code.
package addonsdk

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"my-workspace/pkg/protocol"
)

// Context is what the core tells the add-on through the environment.
type Context struct {
	Addon, CommandID, Shell, ConfigDir, StateDir, CacheDir, AddonConfig, Directives, Core string
	Protocol                                                                              int
	// Settings is the add-on's addons.<name>.settings as a JSON object, from
	// MW_ADDON_SETTINGS; "{}" when unset or empty. Decode it with DecodeSettings.
	Settings json.RawMessage
	// DoctorOnline is true when `my-workspace doctor --online` made the call
	// (MW_DOCTOR_ONLINE=1): a __doctor handler may then use the network for its
	// checks. It is false in every other call and for an older core.
	DoctorOnline bool

	// names is MW_COMMAND_NAMES: command id to the function name the user's init
	// defines. defaults is the manifest's own id to default name, filled by the
	// dispatcher before a handler runs. ui is MW_UI. All three are read through
	// CommandName and Symbols.
	names, defaults map[string]string
	ui              protocol.UI
	uiOK            bool
}

// DefaultSymbols is the unicode set a message uses when the core did not hand
// over its own (an older core, a hand-started add-on, or an invalid MW_UI).
var DefaultSymbols = protocol.Symbols{Arrow: "→", OK: "✓", Warn: "!", Error: "✗"}

// CommandName returns the name of the shell function the user types for the
// command id: the name the user's init defines (MW_COMMAND_NAMES), else the
// manifest's default name, else the id itself. The fallback order keeps an
// add-on run by an older core, or by hand, printing sensible text. Messages that
// tell the user what to type must use it, never a literal default.
func (c Context) CommandName(id string) string {
	if n := c.names[id]; n != "" {
		return n
	}
	if n := c.defaults[id]; n != "" {
		return n
	}
	return id
}

// Symbols returns the message symbols the user chose (MW_UI). Absent or invalid
// MW_UI gives DefaultSymbols, and a field the core left empty keeps its unicode
// default.
func (c Context) Symbols() protocol.Symbols {
	out := DefaultSymbols
	if !c.uiOK {
		return out
	}
	if v := c.ui.Symbols.Arrow; v != "" {
		out.Arrow = v
	}
	if v := c.ui.Symbols.OK; v != "" {
		out.OK = v
	}
	if v := c.ui.Symbols.Warn; v != "" {
		out.Warn = v
	}
	if v := c.ui.Symbols.Error; v != "" {
		out.Error = v
	}
	return out
}

// withManifest returns c with the manifest's default command names filled in.
func (c Context) withManifest(m protocol.Manifest) Context {
	c.defaults = make(map[string]string, len(m.Commands))
	for _, cmd := range m.Commands {
		c.defaults[cmd.ID] = cmd.DefaultName
	}
	return c
}

// parseNames decodes MW_COMMAND_NAMES. Invalid JSON, or an object with a value
// that is not a string, is ignored as a whole.
func parseNames(raw string) map[string]string {
	if raw == "" {
		return nil
	}
	var names map[string]string
	if json.Unmarshal([]byte(raw), &names) != nil {
		return nil
	}
	return names
}

// parseUI decodes MW_UI; ok is false for an absent or invalid value.
func parseUI(raw string) (ui protocol.UI, ok bool) {
	if raw == "" || json.Unmarshal([]byte(raw), &ui) != nil {
		return protocol.UI{}, false
	}
	return ui, true
}

// FromEnv reads the protocol environment.
func FromEnv() Context {
	p, _ := strconv.Atoi(os.Getenv(protocol.EnvProtocol))
	settings := json.RawMessage(os.Getenv(protocol.EnvAddonSettings))
	if len(settings) == 0 {
		settings = json.RawMessage("{}")
	}
	ui, uiOK := parseUI(os.Getenv(protocol.EnvUI))
	return Context{
		names:       parseNames(os.Getenv(protocol.EnvCommandNames)),
		ui:          ui,
		uiOK:        uiOK,
		Settings:    settings,
		Addon:       os.Getenv(protocol.EnvAddon),
		CommandID:   os.Getenv(protocol.EnvCommandID),
		Shell:       os.Getenv(protocol.EnvShell),
		ConfigDir:   os.Getenv(protocol.EnvConfigDir),
		StateDir:    os.Getenv(protocol.EnvStateDir),
		CacheDir:    os.Getenv(protocol.EnvCacheDir),
		AddonConfig: os.Getenv(protocol.EnvAddonConfig),
		Directives:  os.Getenv(protocol.EnvDirectives),
		Core:        os.Getenv(protocol.EnvCore),
		Protocol:    p,

		DoctorOnline: os.Getenv(protocol.EnvDoctorOnline) == "1",
	}
}

// emit appends one directive as a JSON line to the core-owned directive file.
// Without one (the add-on was started by hand, not through the core) it prints
// a human hint to stderr instead of failing.
func (c Context) emit(d protocol.Directive) error {
	if c.Directives == "" {
		fmt.Fprintf(os.Stderr, "%s: no directive channel (%s is unset); run it through my-workspace to change the shell\n",
			c.addonLabel(), protocol.EnvDirectives)
		return nil
	}
	line, err := json.Marshal(d)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(c.Directives, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open directive channel: %w", err)
	}
	_, werr := f.Write(append(line, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

func (c Context) addonLabel() string {
	if c.Addon != "" {
		return c.Addon
	}
	return "add-on"
}

// Cd asks the core to change the live shell's directory to path (absolute).
func (c Context) Cd(path string) error {
	return c.emit(protocol.Directive{Op: protocol.OpCd, Path: path})
}

// Export asks the core to export name=value in the live shell.
func (c Context) Export(name, value string) error {
	return c.emit(protocol.Directive{Op: protocol.OpExport, Name: name, Value: &value})
}

// Unset asks the core to remove name from the live shell's environment.
func (c Context) Unset(name string) error {
	return c.emit(protocol.Directive{Op: protocol.OpUnset, Name: name})
}

// PathPrepend asks the core to make the absolute directory path present on the
// live shell's PATH. An entry that is already present is not duplicated.
func (c Context) PathPrepend(path string) error {
	return c.emit(protocol.Directive{Op: protocol.OpPathPrepend, Path: path})
}

// PathRemove asks the core to take every occurrence of the absolute directory
// path off the live shell's PATH. An absent entry is a no-op.
func (c Context) PathRemove(path string) error {
	return c.emit(protocol.Directive{Op: protocol.OpPathRemove, Path: path})
}

// AppendRaw appends line verbatim to the directive channel, without building or
// checking a directive. It exists for conformance tests that must push
// malformed or hostile batches through the real channel; add-ons use the typed
// methods above.
func (c Context) AppendRaw(line string) error {
	if c.Directives == "" {
		fmt.Fprintf(os.Stderr, "%s: no directive channel (%s is unset); run it through my-workspace to change the shell\n",
			c.addonLabel(), protocol.EnvDirectives)
		return nil
	}
	f, err := os.OpenFile(c.Directives, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open directive channel: %w", err)
	}
	_, werr := f.WriteString(line + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// Handlers are the verbs an add-on answers beyond __manifest. Run is required.
// Init serves `__init --shell <sh>` and Query serves `__query <capability>`;
// each verb is refused (exit 2) when its handler is nil.
type Handlers struct {
	Run func(ctx Context, cmdID string, args []string) int
	// Init returns the directives for the shell start (D-21); see MainWithInit.
	Init func(ctx Context, shell string) ([]protocol.Directive, error)
	// Query answers one capability the manifest lists in Provides: req is the
	// JSON request exactly as the consumer sent it, and the returned value is
	// marshalled as the JSON answer.
	Query func(ctx Context, capability string, req json.RawMessage) (any, error)
	// Export serves `__export`: it returns the add-on's state for a migration
	// bundle (see protocol.ExportResult). The manifest should list "export" in
	// Lifecycle, or the core never calls it.
	Export func(ctx Context, req protocol.ExportRequest) (protocol.ExportResult, error)
	// Import serves `__import`: it applies a bundle's files on this machine. The
	// request arrives on the descriptor MW_REQUEST_FD names and the result goes
	// out on MW_RESULT_FD; the user's terminal is on stdin, stdout and stderr.
	// The manifest should list "import" in Lifecycle.
	Import func(ctx Context, req protocol.ImportRequest) (protocol.ImportResult, error)
	// Doctor serves `__doctor`: it returns the add-on's own health checks. The
	// manifest should list "doctor" in Lifecycle.
	Doctor func(ctx Context) ([]protocol.DoctorCheck, error)
	// Complete serves `__complete <cmd-id> -- <words...>`: words are the
	// arguments after the function name up to and including the word under the
	// cursor (already dequoted by the core). It answers data only (candidates and
	// no_space); the core caps, cleans and renders them. Setting it makes the
	// printed manifest list the "complete" feature.
	Complete func(ctx Context, cmdID string, words []string) (protocol.CompleteAnswer, error)
	// Validate serves `__validate`: the core sends the id of one of the files the
	// manifest declares and the absolute path it resolved for it, and the handler
	// checks that file and answers its problems (line and message). Setting it
	// makes the printed manifest list the "validate" feature.
	Validate func(ctx Context, req protocol.ValidateRequest) (protocol.ValidateAnswer, error)
	// Fill serves `__fill` (D-32): before `config edit` opens one of the files
	// the manifest declares, the core sends its id and the absolute path it
	// resolved for it. The handler adds every key of that file it knows that is
	// missing, blank and with a one-line comment, under the add-on's own file
	// lock, keeping the user's values, comments and key order, and answers
	// whether it changed the file. It must never change a value, and leaves a
	// file it cannot parse alone (a problem in the answer says so). Setting it
	// makes the printed manifest list the "fill" feature.
	Fill func(ctx Context, req protocol.FillRequest) (protocol.FillAnswer, error)
	// Event serves `__event <event>` for each event the manifest lists in Events:
	// data is the sender's JSON object as the core passed it on. The warnings it
	// returns are shown to the user on stderr; an error is answered as ok:false
	// with its text as the message. Events are hints delivered at most once, so a
	// handler must leave its add-on's stored state correct whether or not one
	// arrives, and must not run long: the core stops it at core.addon_timeout.
	Event func(ctx Context, event string, data json.RawMessage) (warnings []string, err error)
}

// Main dispatches the verbs an add-on must answer and returns the process exit
// code: __manifest prints m as JSON, and `run <cmd-id> [--] args...` calls run.
// An unknown verb, including __init, exits 2: an add-on that contributes init
// directives dynamically uses MainWithInit.
func Main(m protocol.Manifest, run func(ctx Context, cmdID string, args []string) int) int {
	return MainFull(m, Handlers{Run: run})
}

// MainWithInit is Main plus the `__init --shell <sh>` verb (D-21): initFn is
// called with the protocol context and the shell name, and the directives it
// returns are printed as {"directives":[...]} on stdout. The core validates them
// for the init context, so cd and path_remove are refused there. An error from
// initFn goes to stderr and exits 1, which the core reports as a skipped
// __init without breaking the shell. The manifest should set init.emit: true,
// or the core never calls the verb.
func MainWithInit(m protocol.Manifest, run func(ctx Context, cmdID string, args []string) int, initFn func(ctx Context, shell string) ([]protocol.Directive, error)) int {
	return MainFull(m, Handlers{Run: run, Init: initFn})
}

// MainFull dispatches __manifest, __init (when h.Init is set), run,
// `__query <capability>` (when h.Query is set and the manifest lists the
// capability in Provides) and the lifecycle verbs __export, __import and
// __doctor (each when its handler is set), and returns the process exit code.
func MainFull(m protocol.Manifest, h Handlers) int {
	return mainArgs(os.Args[1:], m, h, os.Stdin)
}

func mainArgs(args []string, m protocol.Manifest, h Handlers, stdin io.Reader) int {
	if len(args) == 0 {
		fmt.Fprintf(os.Stderr, "usage: %s (__manifest | run <cmd-id> -- args...)\n", m.Name)
		return 2
	}
	switch args[0] {
	case protocol.VerbManifest:
		for _, f := range []struct {
			set     bool
			feature string
		}{{h.Complete != nil, protocol.FeatureComplete}, {h.Validate != nil, protocol.FeatureValidate}, {h.Fill != nil, protocol.FeatureFill}} {
			if f.set && !slices.Contains(m.Features, f.feature) {
				m.Features = append(slices.Clone(m.Features), f.feature)
			}
		}
		out, err := json.Marshal(m)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", m.Name, err)
			return 1
		}
		fmt.Fprintf(os.Stdout, "%s\n", out)
		return 0
	case protocol.VerbInit:
		if h.Init == nil {
			break
		}
		return runInit(args[1:], m, h.Init)
	case protocol.VerbQuery:
		return runQuery(args[1:], m, h.Query, stdin)
	case protocol.VerbExport:
		if h.Export == nil {
			return notSupported(m, protocol.VerbExport)
		}
		return runExport(m, h.Export, stdin)
	case protocol.VerbImport:
		if h.Import == nil {
			return notSupported(m, protocol.VerbImport)
		}
		return runImport(m, h.Import)
	case protocol.VerbEvent:
		if h.Event == nil {
			return notSupported(m, protocol.VerbEvent)
		}
		return runEvent(args[1:], m, h.Event, stdin)
	case protocol.VerbDoctor:
		if h.Doctor == nil {
			return notSupported(m, protocol.VerbDoctor)
		}
		return runDoctor(m, h.Doctor)
	case protocol.VerbComplete:
		if h.Complete == nil {
			return notSupported(m, protocol.VerbComplete)
		}
		return runComplete(args[1:], m, h.Complete)
	case protocol.VerbValidate:
		if h.Validate == nil {
			return notSupported(m, protocol.VerbValidate)
		}
		return runValidate(m, h.Validate, stdin)
	case protocol.VerbFill:
		if h.Fill == nil {
			return notSupported(m, protocol.VerbFill)
		}
		return runFill(m, h.Fill, stdin)
	case protocol.VerbRun:
		if len(args) < 2 {
			fmt.Fprintf(os.Stderr, "%s: run needs a command id\n", m.Name)
			return 2
		}
		rest := args[2:]
		if len(rest) > 0 && rest[0] == "--" {
			rest = rest[1:]
		}
		if h.Run == nil {
			fmt.Fprintf(os.Stderr, "%s: this add-on has no run handler\n", m.Name)
			return 2
		}
		return h.Run(FromEnv().withManifest(m), args[1], rest)
	}
	fmt.Fprintf(os.Stderr, "%s: unknown verb %q\n", m.Name, args[0])
	return 2
}

// runComplete serves `__complete <cmd-id> -- <words...>`: the handler's answer is
// printed as one JSON line, a nil candidate list as []. A handler error exits 1.
func runComplete(args []string, m protocol.Manifest, complete func(ctx Context, cmdID string, words []string) (protocol.CompleteAnswer, error)) int {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "%s: __complete needs a command id\n", m.Name)
		return 2
	}
	words := args[1:]
	if len(words) > 0 && words[0] == "--" {
		words = words[1:]
	}
	ans, err := complete(FromEnv().withManifest(m), args[0], words)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __complete: %v\n", m.Name, err)
		return 1
	}
	if ans.Candidates == nil {
		ans.Candidates = []protocol.CompleteCandidate{}
	}
	out, err := json.Marshal(ans)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __complete: %v\n", m.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}

// runValidate serves `__validate`: one ValidateRequest as JSON on stdin, at most
// protocol.ValidateRequestLimit bytes (a larger or invalid request exits 2), and
// the handler's answer printed as one JSON line. A handler error exits 1.
func runValidate(m protocol.Manifest, validate func(ctx Context, req protocol.ValidateRequest) (protocol.ValidateAnswer, error), stdin io.Reader) int {
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, protocol.ValidateRequestLimit+1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __validate: read request: %v\n", m.Name, err)
		return 1
	}
	if len(raw) > protocol.ValidateRequestLimit {
		fmt.Fprintf(os.Stderr, "%s: __validate: request larger than 4 KiB\n", m.Name)
		return 2
	}
	var req protocol.ValidateRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fmt.Fprintf(os.Stderr, "%s: __validate: request is not JSON of the expected shape\n", m.Name)
		return 2
	}
	ans, err := validate(FromEnv().withManifest(m), req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __validate: %v\n", m.Name, err)
		return 1
	}
	out, err := json.Marshal(ans)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __validate: %v\n", m.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}

// runFill serves `__fill`: one FillRequest as JSON on stdin, at most
// protocol.FillRequestLimit bytes (a larger or invalid request exits 2), and the
// handler's answer printed as one JSON line. A handler error exits 1.
func runFill(m protocol.Manifest, fill func(ctx Context, req protocol.FillRequest) (protocol.FillAnswer, error), stdin io.Reader) int {
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, protocol.FillRequestLimit+1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __fill: read request: %v\n", m.Name, err)
		return 1
	}
	if len(raw) > protocol.FillRequestLimit {
		fmt.Fprintf(os.Stderr, "%s: __fill: request larger than 4 KiB\n", m.Name)
		return 2
	}
	var req protocol.FillRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fmt.Fprintf(os.Stderr, "%s: __fill: request is not JSON of the expected shape\n", m.Name)
		return 2
	}
	ans, err := fill(FromEnv().withManifest(m), req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __fill: %v\n", m.Name, err)
		return 1
	}
	out, err := json.Marshal(ans)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __fill: %v\n", m.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}

// runQuery serves `__query <capability>`: the capability must be listed in the
// manifest and a Query handler set, the request is read from stdin capped at
// protocol.QueryLimit, and the handler's answer is printed as one JSON value.
func runQuery(args []string, m protocol.Manifest, query func(ctx Context, capability string, req json.RawMessage) (any, error), stdin io.Reader) int {
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, "%s: __query needs one capability\n", m.Name)
		return 2
	}
	capability := args[0]
	if query == nil || !slices.Contains(m.Provides, capability) {
		fmt.Fprintf(os.Stderr, "%s: __query: no such capability %q\n", m.Name, capability)
		return 2
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, protocol.QueryLimit+1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __query %s: read request: %v\n", m.Name, capability, err)
		return 1
	}
	if len(raw) > protocol.QueryLimit {
		fmt.Fprintf(os.Stderr, "%s: __query %s: request larger than 64 KiB\n", m.Name, capability)
		return 2
	}
	answer, err := query(FromEnv().withManifest(m), capability, json.RawMessage(raw))
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __query %s: %v\n", m.Name, capability, err)
		return 1
	}
	out, err := json.Marshal(answer)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __query %s: %v\n", m.Name, capability, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}

// runInit parses `--shell <sh>` and prints initFn's directives as the __init
// answer. A missing --shell falls back to MW_SHELL.
func runInit(args []string, m protocol.Manifest, initFn func(ctx Context, shell string) ([]protocol.Directive, error)) int {
	ctx := FromEnv().withManifest(m)
	shell := ctx.Shell
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--shell":
			if i+1 >= len(args) {
				fmt.Fprintf(os.Stderr, "%s: __init: --shell needs a value\n", m.Name)
				return 2
			}
			shell = args[i+1]
			i++
		default:
			fmt.Fprintf(os.Stderr, "%s: __init: unexpected argument %q\n", m.Name, args[i])
			return 2
		}
	}
	ds, err := initFn(ctx, shell)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __init: %v\n", m.Name, err)
		return 1
	}
	if ds == nil {
		ds = []protocol.Directive{}
	}
	out, err := json.Marshal(protocol.InitResponse{Directives: ds})
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: __init: %v\n", m.Name, err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "%s\n", out)
	return 0
}
