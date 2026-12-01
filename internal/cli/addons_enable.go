package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/backup"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/formrun"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/namecheck"
	"my-workspace/internal/paths"
	"my-workspace/internal/picker"
	"my-workspace/internal/ttyio"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// confirmEnable asks the y/N question of `addons enable` on the terminal. Tests
// replace it.
var confirmEnable = ttyio.Confirm

// confirmShadow asks the y/N question for a name that would hide a PATH command,
// an alias or a fish function (D-12 refined, D-13): yes accepts the shadow on
// purpose. Tests replace it. haveTTY false means there is nobody to ask.
var confirmShadow = ttyio.Confirm

// openEnableTTY opens the terminal the enable form is drawn on; a terminal exists
// exactly when it succeeds. Tests replace it so a host `go test` never grabs a
// developer's terminal.
var openEnableTTY = func() (*os.File, error) { return openTTY() }

// chooseAddon asks which add-on with the core's picker on tty and returns the
// picked item's ID. It returns addonsdk.ErrCancelled for Esc or Ctrl-C and any
// other picker error unchanged. req is already Sanitized. Tests replace it.
var chooseAddon = func(tty *os.File, req protocol.PickRequest) (string, error) {
	return picker.RunWith(req, tty, os.Environ(), pickerOptions(loadPickUI(), os.Getenv))
}

// runEnableForm is enableForm behind a seam: tests replace it with scripted names.
var runEnableForm = enableForm

// maxFormRounds bounds how often the enable form reopens after a refused name.
const maxFormRounds = 5

// patchTamper, when set, rewrites the bytes patchConfig is about to verify. It
// exists for tests that prove the verify step refuses a patch which changed more
// than intended.
var patchTamper func([]byte) []byte

// functionName is the init charset of a user-chosen function name. initgen checks
// the same pattern when it builds the shell code; this is the early, readable
// refusal at the command line (T-03.2-04).
var functionName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

// configEdit is one scalar to set in config.yaml: a key path, the plain value and
// its YAML tag (!!bool or !!str). An ensure edit instead adds the key when it is
// absent and never changes one that is there: value is then one of the literals
// yamlio.EnsureKey allows ("" as two double quotes, false, [] or {}), and comment,
// when not empty, is written on the added key's own line (`key: "" # comment`,
// D-30). A present key keeps its line and gets no comment.
type configEdit struct {
	path       []string
	value, tag string
	ensure     bool
	comment    string
}

// knownKeyEdits are the ensure edits that add every fillable key of config.yaml
// (config.KnownKeys with Fill set) that is missing, blank and with its one-line
// comment (D-30, D-32). A fillable key's blank loads exactly like an absent one,
// so these edits never change what the file means; schema and core.addon_timeout
// are not fillable and never written. Every core write (addonSession.write) and
// `config edit` of config.yaml apply them.
func knownKeyEdits() []configEdit {
	var out []configEdit
	for _, k := range config.KnownKeys {
		if !k.Fill {
			continue
		}
		out = append(out, configEdit{path: slices.Clone(k.Path), value: k.Literal, ensure: true, comment: k.Comment})
	}
	return out
}

func enabledEdit(name string, on bool) configEdit {
	v := "false"
	if on {
		v = "true"
	}
	return configEdit{path: []string{"addons", name, "enabled"}, value: v, tag: "!!bool"}
}

func commandEdit(name, id, fn string) configEdit {
	return configEdit{path: []string{"addons", name, "commands", id}, value: fn, tag: "!!str"}
}

// fillEdits are the ensure edits that complete an add-on's entry whenever the tool
// writes it: `commands: {}` and every key of the add-on's settings declaration as
// an empty value of its type ("" for a string, false for a bool, [] for a list).
// With no manifest, or one that declares no settings, `settings: {}` stands in.
// Nothing here changes a value that is already in the file; the `wraps` block of an
// add-on that wraps a command is written by wrapEdits. The keys come from a
// validated manifest (addon.ParseManifest) and are checked again by yamlio.EnsureKey.
// A setting's summary, when the manifest declares one (already cleaned by
// ParseManifest), becomes the comment of the line written for it (D-30).
func fillEdits(name string, m *protocol.Manifest) []configEdit {
	base := []string{"addons", name}
	edits := []configEdit{{path: append(base[:2:2], "commands"), value: "{}", ensure: true}}
	if m == nil || len(m.Settings) == 0 {
		return append(edits, configEdit{path: append(base[:2:2], "settings"), value: "{}", ensure: true})
	}
	for _, st := range m.Settings {
		lit := `""`
		switch st.Type {
		case protocol.SettingBool:
			lit = "false"
		case protocol.SettingList:
			lit = "[]"
		}
		edits = append(edits, configEdit{path: append(base[:2:2], "settings", st.Key), value: lit, ensure: true, comment: st.Summary})
	}
	return edits
}

// atMostOneArg is cobra.MaximumNArgs(1) with the failure classified as a usage
// error, worded like exactArgs.
func atMostOneArg(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return usageErrorf("%s: accepts at most 1 arg(s), received %d", cmd.CommandPath(), len(args))
	}
	return nil
}

// addonChoice is one add-on the enable/disable picker offers: its name and the
// executable discovery found ("" when none was).
type addonChoice struct{ Name, Path string }

// addonPickRequest is the picker request over choices, in their order: the name
// and the path (in ~ form, "not installed" when there is none) as cells, the name
// as the search text and the ID.
func addonPickRequest(title string, choices []addonChoice) protocol.PickRequest {
	home, _ := os.UserHomeDir()
	req := protocol.PickRequest{Title: title, Header: []string{"add-on", "path"}}
	for _, c := range choices {
		where := "not installed"
		if c.Path != "" {
			where = tildePath(c.Path, home)
		}
		req.Items = append(req.Items, protocol.PickItem{
			ID:     c.Name,
			Cells:  []string{c.Name, where},
			Search: []string{c.Name},
		})
	}
	return req
}

// addonChoices are the add-ons a bare enable (installed, not enabled) or disable
// (enabled in config.yaml) can act on, sorted by name. Discovery only reads
// directory entries: no add-on runs while the list is built (T-04.4-12).
func (s *addonSession) addonChoices(enable bool) []addonChoice {
	found := map[string]string{}
	for _, f := range addon.Discover(s.dirs, os.Getenv("PATH")) {
		found[f.Name] = f.Path
	}
	var out []addonChoice
	if enable {
		for n, p := range found {
			if !s.cfg.Addons[n].Enabled {
				out = append(out, addonChoice{n, p})
			}
		}
	} else {
		for n, a := range s.cfg.Addons {
			if a.Enabled && config.ValidAddonName(n) {
				out = append(out, addonChoice{n, found[n]})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// pickAddon is the name a bare `addons enable` / `addons disable` acts on (D-11):
// the add-on picked on the terminal from the ones that verb can change. With
// nothing to choose from it fails with 1; without a terminal it lists the choices
// on stderr in the picker's plain format and fails with 75; Esc or Ctrl-C is 130.
// Nothing is written on any of these paths.
func pickAddon(cmd *cobra.Command, enable bool) (string, error) {
	s, err := openAddonSession(cmd)
	if err != nil {
		return "", err
	}
	verb := "disable"
	if enable {
		verb = "enable"
	}
	choices := s.addonChoices(enable)
	if len(choices) == 0 {
		switch {
		case !enable:
			return "", s.fail(1, "no add-on is enabled")
		case len(addon.Discover(s.dirs, os.Getenv("PATH"))) == 0:
			return "", s.fail(1, "no add-on is installed (looked in %s and PATH)", s.dirs.Addon)
		default:
			return "", s.fail(1, "every installed add-on is already enabled")
		}
	}
	req := picker.Sanitized(addonPickRequest("which add-on to "+verb+"?", choices))
	tty, err := openEnableTTY()
	if err != nil || tty == nil {
		picker.WritePlainWith(cmd.ErrOrStderr(), req, pickerOptions(loadPickUI(), os.Getenv))
		return "", s.fail(exitNoTerminal, "no terminal to pick on; name the add-on: addons %s <name>", verb)
	}
	id, err := chooseAddon(tty, req)
	tty.Close()
	if errors.Is(err, addonsdk.ErrCancelled) {
		return "", s.fail(exitInterrupted, "no add-on chosen; nothing changed")
	}
	if err != nil {
		return "", s.fail(1, "%v", err)
	}
	for _, c := range choices {
		if c.Name == id {
			return c.Name, nil
		}
	}
	return "", s.fail(1, "picker answered %q, which is not one of the add-ons", id)
}

// newAddonsEnableCmd is `addons enable [<name>]`: show what the add-on adds, ask,
// then set addons.<name>.enabled to true without disturbing the rest of
// config.yaml (D-11, D-14). With no name the add-on is picked first.
func newAddonsEnableCmd() *cobra.Command {
	var yes bool
	var renames, shadows []string
	cmd := &cobra.Command{
		Use:   "enable [<name>] [--yes] [--name <id>=<new>]... [--allow-shadow <id>]...",
		Short: "Enable an add-on with its default function names",
		Long: "Enable an add-on found by `addons`: show the shell functions it adds with their\n" +
			"default names, ask for a y/N on the terminal (or take --yes), then set\n" +
			"addons.<name>.enabled: true in config.yaml. Comments, key order and blank lines\n" +
			"of config.yaml are kept. --name <id>=<new> picks another function name for one\n" +
			"command and may be repeated. Only the add-on's manifest is read to show what\n" +
			"it adds; nothing else of it runs until it is enabled.\n\n" +
			"A name that bash, zsh or fish owns (a builtin or keyword), the entry function\n" +
			"name or another add-on's function is always refused. A name that is already a\n" +
			"command on PATH or an alias in your rc files is refused too, unless you pass\n" +
			"--allow-shadow <command id> to hide it on purpose.\n\n" +
			"With no name, a picker on the terminal lists the installed add-ons that are\n" +
			"not enabled; the pick then goes through the same steps. Without a terminal\n" +
			"they are listed on stderr and the command exits 75.",
		Args: atMostOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			} else {
				picked, err := pickAddon(cmd, true)
				if err != nil {
					return err
				}
				name = picked
			}
			return runAddonsEnable(cmd, name, yes, renames, shadows)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "enable without asking (needed when there is no terminal)")
	cmd.Flags().StringArrayVar(&renames, "name", nil, "function name for one command, <id>=<new> (repeatable)")
	cmd.Flags().StringArrayVar(&shadows, "allow-shadow", nil, "command id whose name may hide a PATH command or alias (repeatable)")
	return cmd
}

// newAddonsDisableCmd is `addons disable [<name>]`: set enabled to false and keep
// everything else the user wrote, so a later enable restores the add-on as it was.
// With no name the add-on is picked from the enabled ones first.
func newAddonsDisableCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "disable [<name>]",
		Short: "Disable an add-on, keeping its settings and command names",
		Long: "Set addons.<name>.enabled: false in config.yaml. The add-on's commands and\n" +
			"settings stay in the file, so enabling it again restores them.\n\n" +
			"With no name, a picker on the terminal lists the enabled add-ons. Without a\n" +
			"terminal they are listed on stderr and the command exits 75.",
		Args: atMostOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				return runAddonsDisable(cmd, args[0])
			}
			name, err := pickAddon(cmd, false)
			if err != nil {
				return err
			}
			return runAddonsDisable(cmd, name)
		},
	}
}

// newAddonsRenameCmd is `addons rename <name> <id>=<new>`: change one function
// name of an add-on.
func newAddonsRenameCmd() *cobra.Command {
	var shadows []string
	cmd := &cobra.Command{
		Use:   "rename <name> <id>=<new> [--allow-shadow <id>]",
		Short: "Change the shell function name of one add-on command",
		Long: "Set addons.<name>.commands.<id> to <new> in config.yaml. <id> is a command id\n" +
			"from the add-on's manifest (see `addons enable <name>` for the list). The new\n" +
			"name is checked like the names of `addons enable`: --allow-shadow <id> accepts\n" +
			"a name that hides a PATH command or an alias, nothing accepts a shell builtin.",
		Args: exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAddonsRename(cmd, args[0], args[1], shadows)
		},
	}
	cmd.Flags().StringArrayVar(&shadows, "allow-shadow", nil, "command id whose name may hide a PATH command or alias")
	return cmd
}

// addonSession is what the three commands share: the directories, the config as
// it loads, and the way to fail with a message.
type addonSession struct {
	cmd    *cobra.Command
	dirs   paths.Dirs
	cfg    config.Config
	cfgDir string
}

func (s *addonSession) fail(code int, format string, a ...any) error {
	msg := fmt.Sprintf(format, a...)
	fmt.Fprintf(s.cmd.ErrOrStderr(), "my-workspace: %s\n", matcher.Sanitize(msg))
	return &exitError{code: code, msg: msg}
}

func (s *addonSession) cfgPath() string { return filepath.Join(s.dirs.Config, config.FileName) }

// openSession resolves the directories and loads config.yaml for a write. A
// broken file is never replaced by the last-good snapshot here: the user is
// about to edit the real file, so it has to be fixed first.
func openAddonSession(cmd *cobra.Command) (*addonSession, error) {
	s := &addonSession{cmd: cmd}
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return nil, s.fail(1, "%v", err)
	}
	s.dirs = dirs
	cfg, _, err := config.Load(dirs.Config)
	if err != nil {
		var broken *config.BrokenError
		if errors.As(err, &broken) {
			return nil, s.fail(exitBadConfig, "%v; fix config.yaml first", err)
		}
		return nil, s.fail(1, "%v", err)
	}
	s.cfg = cfg
	return s, nil
}

// manifestOf finds the add-on among the discovered executables and reads its
// manifest. The user named this add-on explicitly, which is the only reason a
// not-yet-enabled add-on is executed, and only for `__manifest` under the
// hardened runner (T-03.2-05).
func (s *addonSession) manifestOf(name string) (protocol.Manifest, string, error) {
	m, exe, err := s.loadManifest(name)
	if err != nil {
		return protocol.Manifest{}, "", s.fail(1, "%v", err)
	}
	return m, exe, nil
}

// loadManifest is manifestOf without the message: the error says what went wrong
// and nothing is printed, for the caller that can do without the manifest.
func (s *addonSession) loadManifest(name string) (protocol.Manifest, string, error) {
	exe := ""
	for _, f := range addon.Discover(s.dirs, os.Getenv("PATH")) {
		if f.Name == name {
			exe = f.Path
			break
		}
	}
	if exe == "" {
		return protocol.Manifest{}, "", fmt.Errorf("add-on %s not found (looked in %s and PATH)", name, s.dirs.Addon)
	}
	core, _ := os.Executable()
	sh, _ := dialect.Parse(os.Getenv(protocol.EnvShell))
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}
	env := initgen.HandshakeEnv(name, s.dirs, opts, s.cfg.Addons[name].Settings)
	m, err := addon.LoadManifest(name, exe, s.dirs, env, s.cfg.Core.Timeout())
	if err != nil {
		return protocol.Manifest{}, "", fmt.Errorf("add-on %s: %v", name, err)
	}
	return m, exe, nil
}

// idValue is one parsed <id>=<new>.
type idValue struct{ id, value string }

// parseRenames reads <id>=<new> pairs against a manifest: the id must be one of
// its commands and the value must fit the function-name charset. flag names the
// option in the message.
func parseRenames(flag string, raw []string, m protocol.Manifest, name string) ([]idValue, error) {
	ids := make([]string, 0, len(m.Commands))
	known := map[string]bool{}
	for _, c := range m.Commands {
		ids = append(ids, c.ID)
		known[c.ID] = true
	}
	var out []idValue
	for _, r := range raw {
		id, val, ok := strings.Cut(r, "=")
		if !ok || id == "" || val == "" {
			return nil, usageErrorf("%s %q: expected <id>=<new>", flag, matcher.Sanitize(r))
		}
		if !known[id] {
			return nil, usageErrorf("%s: %q is not a command of add-on %s (commands: %s)",
				flag, matcher.Sanitize(id), name, matcher.Sanitize(strings.Join(ids, ", ")))
		}
		if !functionName.MatchString(val) || strings.EqualFold(val, "null") {
			return nil, usageErrorf("%s: %q is not a valid function name (letters, digits, - and _, a letter first, at most 32)",
				flag, matcher.Sanitize(val))
		}
		out = append(out, idValue{id, val})
	}
	return out, nil
}

// wrapDefaults is the name a wrapper command gets when config.yaml names nothing
// for it, command id to name: the wrapped command's own name in override mode,
// <command>-enhanced in side-by-side mode (the mode config.yaml has, override when
// it has none). A command that wraps nothing is not in the map.
func wrapDefaults(cfg config.Config, name string, m protocol.Manifest) map[string]string {
	bare := cfg
	bare.Addons = make(map[string]config.Addon, len(cfg.Addons)+1)
	for k, v := range cfg.Addons {
		bare.Addons[k] = v
	}
	a := bare.Addons[name]
	a.Commands = nil
	bare.Addons[name] = a
	out := map[string]string{}
	for _, w := range initgen.WrapNames(bare, name, m) {
		out[w.Command] = w.Wrapper
	}
	return out
}

// defaultName is the name command c has when nothing overrides it.
func defaultName(c protocol.Command, wrapDefs map[string]string) string {
	if d, ok := wrapDefs[c.ID]; ok {
		return d
	}
	return c.DefaultName
}

// namesToUse is the function name each command will have: the new value, else the
// name already in config.yaml, else the default (the manifest's, or for a wrapper
// the one its wrap mode gives).
func namesToUse(cfg config.Config, name string, m protocol.Manifest, picked []idValue) []string {
	defs := wrapDefaults(cfg, name, m)
	override := map[string]string{}
	for id, v := range cfg.Addons[name].Commands {
		override[id] = v
	}
	for _, p := range picked {
		override[p.id] = p.value
	}
	out := make([]string, 0, len(m.Commands))
	for _, c := range m.Commands {
		n := defaultName(c, defs)
		if v := override[c.ID]; v != "" {
			n = v
		}
		out = append(out, n)
	}
	return out
}

func runAddonsEnable(cmd *cobra.Command, name string, yes bool, rawRenames, rawShadows []string) error {
	if !config.ValidAddonName(name) {
		return usageErrorf("%q is not a valid add-on name (lower-case letters, digits and -, a letter first)", matcher.Sanitize(name))
	}
	s, err := openAddonSession(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	enabled := s.cfg.Addons[name].Enabled
	if enabled && len(rawRenames) == 0 {
		fmt.Fprintf(out, "add-on %s is already enabled\n", name)
		return s.markFailClosed(out, name)
	}
	m, exe, err := s.manifestOf(name)
	if err != nil {
		return err
	}
	// D-30: an add-on that wraps a command has nothing to wrap without it. This is
	// the first thing a fresh enable checks, before any question.
	wrapped, err := s.wrappedOnPath(name, m, !enabled)
	if err != nil {
		return err
	}
	picked, err := parseRenames("--name", rawRenames, m, name)
	if err != nil {
		return err
	}
	allowed, err := parseShadows(rawShadows, m, name)
	if err != nil {
		return err
	}
	names := namesToUse(s.cfg, name, m, picked)

	fmt.Fprintf(out, "my-workspace-%s %s (%s) adds:\n", name, matcher.Sanitize(m.Version), matcher.Sanitize(exe))
	for i, c := range m.Commands {
		fmt.Fprintf(out, "  %s  %s  (command %s)\n", matcher.Sanitize(names[i]), matcher.Sanitize(c.Summary), matcher.Sanitize(c.ID))
	}
	s.listWraps(out, name, m, names, wrapped)

	// On a terminal, without --yes, a fresh enable is guided (D-11): y/N, then a
	// form with the names prefilled. The names are checked after the form, where a
	// refused name reopens it; nothing is written before that.
	if !enabled && !yes {
		if tty, terr := openEnableTTY(); terr == nil && tty != nil {
			defer tty.Close()
			ok, haveTTY := confirmEnable(fmt.Sprintf("enable add-on %s? [y/N] ", name))
			if !haveTTY {
				return s.fail(1, "run again with --yes to enable without a terminal")
			}
			if !ok {
				return s.fail(1, "not enabled; nothing changed")
			}
			final, err := s.guidedNames(tty, name, m, names, allowed)
			if err != nil {
				return err
			}
			return s.finishEnable(out, name, m, final)
		}
	}

	// A fresh enable checks every name it will define; on an enabled add-on only
	// the renamed ones are new. Nothing is asked or written while a clash stands.
	toCheck := map[string]string{}
	for i, c := range m.Commands {
		if !enabled {
			toCheck[c.ID] = names[i]
		}
	}
	for _, p := range picked {
		toCheck[p.id] = p.value
	}
	if err := s.refuseClashes(name, m, names, toCheck, allowed, "--name", !yes); err != nil {
		return err
	}

	if !enabled {
		if !yes {
			ok, haveTTY := confirmEnable(fmt.Sprintf("enable add-on %s? [y/N] ", name))
			if !haveTTY {
				return s.fail(1, "run again with --yes to enable without a terminal")
			}
			if !ok {
				return s.fail(1, "not enabled; nothing changed")
			}
		}
	}

	edits := make([]configEdit, 0, 1+len(picked))
	if !enabled {
		edits = append(edits, enabledEdit(name, true))
	}
	for _, p := range picked {
		edits = append(edits, commandEdit(name, p.id, p.value))
	}
	if !enabled {
		edits = append(edits, wrapEdits(s.cfg, name, m)...)
	}
	edits = append(edits, failClosedEdits(s.cfg, name, m)...)
	edits = append(edits, fillEdits(name, &m)...)
	if err := s.write(edits); err != nil {
		return err
	}
	s.recordFailClosed(name, &m)
	fmt.Fprintf(out, "open a new shell or run 'exec $SHELL' to get: %s\n", matcher.Sanitize(strings.Join(names, ", ")))
	return nil
}

// guidedNames runs the enable form until every name works: a hard clash is
// printed and reopens the form with what was typed; a soft clash is put to the
// user as a y/N, and a no reopens the form. After maxFormRounds refusals it gives
// up with nothing written. Esc leaves with nothing changed.
func (s *addonSession) guidedNames(tty *os.File, addon string, m protocol.Manifest, start []string, allowed map[string]bool) ([]string, error) {
	names := map[string]string{}
	for i, c := range m.Commands {
		names[c.ID] = start[i]
	}
	errw := s.cmd.ErrOrStderr()
	for round := 0; round < maxFormRounds; round++ {
		typed, err := runEnableForm(tty, m.Commands, names)
		if errors.Is(err, formrun.ErrFormCancelled) {
			return nil, s.fail(1, "not enabled; nothing changed")
		}
		if err != nil {
			return nil, s.fail(1, "enable form: %v", err)
		}
		names = typed
		full := make([]string, len(m.Commands))
		for i, c := range m.Commands {
			full[i] = names[c.ID]
		}
		hard, soft := s.findClashes(addon, m, full, names, allowed)
		for _, c := range hard {
			fmt.Fprintf(errw, "my-workspace: %s: %s\n", clashLabel(c.ID), matcher.Sanitize(c.Msg))
		}
		if len(hard) > 0 {
			continue
		}
		declined := false
		for _, c := range soft {
			ok, haveTTY := confirmShadow(c.question())
			if !haveTTY {
				return nil, s.fail(1, "%s; no terminal to ask on; nothing was written", c.Msg)
			}
			if !ok {
				declined = true
				break
			}
		}
		if !declined {
			return full, nil
		}
	}
	return nil, s.fail(1, "no usable names after %d tries; nothing was written", maxFormRounds)
}

// finishEnable writes the enable of a guided run: the flag, plus an override for
// every name that differs from what config.yaml already resolves to. A name equal
// to the manifest default is written only when it replaces another override.
func (s *addonSession) finishEnable(out io.Writer, name string, m protocol.Manifest, final []string) error {
	edits := []configEdit{enabledEdit(name, true)}
	have := s.cfg.Addons[name].Commands
	defs := wrapDefaults(s.cfg, name, m)
	for i, c := range m.Commands {
		cur, has := have[c.ID]
		if final[i] == defaultName(c, defs) {
			if has && cur != final[i] {
				edits = append(edits, commandEdit(name, c.ID, final[i]))
			}
			continue
		}
		if !has || cur != final[i] {
			edits = append(edits, commandEdit(name, c.ID, final[i]))
		}
	}
	edits = append(edits, wrapEdits(s.cfg, name, m)...)
	edits = append(edits, failClosedEdits(s.cfg, name, m)...)
	edits = append(edits, fillEdits(name, &m)...)
	if err := s.write(edits); err != nil {
		return err
	}
	s.recordFailClosed(name, &m)
	fmt.Fprintf(out, "open a new shell or run 'exec $SHELL' to get: %s\n", matcher.Sanitize(strings.Join(final, ", ")))
	return nil
}

// enableForm asks for the function name of every command of an add-on on tty:
// one input per command titled "<summary> (command <id>)", prefilled with the name
// it would get, so Enter keeps it. Each answer must fit the init charset (T-03.2-34;
// the clash check follows in the caller). It returns id to name, and
// formrun.ErrFormCancelled when the user pressed Esc.
func enableForm(tty *os.File, cmds []protocol.Command, names map[string]string) (map[string]string, error) {
	accessible := formrun.IsAccessible()
	vals := make([]string, len(cmds))
	var inputs []huh.Field
	for i, c := range cmds {
		vals[i] = names[c.ID]
		cur := &vals[i]
		in := huh.NewInput().
			Title(fmt.Sprintf("%s (command %s)", matcher.Sanitize(c.Summary), matcher.Sanitize(c.ID))).
			Value(cur).
			Validate(func(v string) error {
				v = strings.TrimSpace(v)
				// Line mode judges the raw line before an empty one becomes the default.
				if v == "" && accessible {
					v = *cur
				}
				if !functionName.MatchString(v) || strings.EqualFold(v, "null") {
					return errors.New("letters, digits, - and _, a letter first, at most 32")
				}
				return nil
			})
		inputs = append(inputs, in)
	}
	title := "Function names (Enter keeps a name, Esc cancels)"
	if accessible {
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(inputs...).Title(title))
	if err := formrun.RunFormWith(tty, form, formrun.FormFilter(nil)); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(cmds))
	for i, c := range cmds {
		out[c.ID] = strings.TrimSpace(vals[i])
	}
	return out, nil
}

func runAddonsDisable(cmd *cobra.Command, name string) error {
	if !config.ValidAddonName(name) {
		return usageErrorf("%q is not a valid add-on name (lower-case letters, digits and -, a letter first)", matcher.Sanitize(name))
	}
	s, err := openAddonSession(cmd)
	if err != nil {
		return err
	}
	a, known := s.cfg.Addons[name]
	if !known {
		return s.fail(1, "add-on %s is not in config.yaml; nothing to disable", name)
	}
	out := cmd.OutOrStdout()
	if !a.Enabled {
		fmt.Fprintf(out, "add-on %s is already disabled\n", name)
		return nil
	}
	// The manifest only tells which settings keys to complete; if it cannot be read
	// the add-on is disabled all the same, with `commands` and `settings` empty.
	var declared *protocol.Manifest
	if m, _, merr := s.loadManifest(name); merr == nil {
		declared = &m
	}
	if err := s.write(append([]configEdit{enabledEdit(name, false)}, fillEdits(name, declared)...)); err != nil {
		return err
	}
	s.recordFailClosed(name, nil)
	fmt.Fprintf(out, "add-on %s disabled; its commands and settings are kept in config.yaml\n", name)
	fmt.Fprintln(out, "functions stay defined in open shells until you open a new one")
	return nil
}

func runAddonsRename(cmd *cobra.Command, name, pair string, rawShadows []string) error {
	if !config.ValidAddonName(name) {
		return usageErrorf("%q is not a valid add-on name (lower-case letters, digits and -, a letter first)", matcher.Sanitize(name))
	}
	s, err := openAddonSession(cmd)
	if err != nil {
		return err
	}
	m, _, err := s.manifestOf(name)
	if err != nil {
		return err
	}
	picked, err := parseRenames("rename", []string{pair}, m, name)
	if err != nil {
		return err
	}
	allowed, err := parseShadows(rawShadows, m, name)
	if err != nil {
		return err
	}
	toCheck := map[string]string{picked[0].id: picked[0].value}
	if err := s.refuseClashes(name, m, namesToUse(s.cfg, name, m, picked), toCheck, allowed, "rename", true); err != nil {
		return err
	}
	if err := s.write(append([]configEdit{commandEdit(name, picked[0].id, picked[0].value)}, fillEdits(name, &m)...)); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if s.cfg.Addons[name].Enabled {
		fmt.Fprintf(out, "open a new shell or run 'exec $SHELL' to get: %s\n", matcher.Sanitize(strings.Join(namesToUse(s.cfg, name, m, picked), ", ")))
	} else {
		fmt.Fprintf(out, "add-on %s is not enabled; the name applies once you run `my-workspace addons enable %s`\n", name, name)
	}
	return nil
}

// write applies edits to config.yaml: the starter first when the file is absent,
// then patchConfig, with the fallback notice when the node tree had to be used.
// Every write also adds the missing known keys (knownKeyEdits, D-32): the next
// save by the tool shows the user every key, blank and with its comment.
func (s *addonSession) write(edits []configEdit) error {
	path := s.cfgPath()
	if _, err := config.WriteStarter(s.dirs.Config); err != nil && !errors.Is(err, os.ErrExist) {
		return s.fail(1, "%v", err)
	}
	res, err := patchConfig(path, append(slices.Clone(edits), knownKeyEdits()...), verifyEdits)
	if err != nil {
		return s.fail(1, "config.yaml not changed: %v", err)
	}
	if res.fellBack {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "my-workspace: comments and key order kept; blank lines normalised (backup: %s)\n", matcher.Sanitize(res.backup))
	}
	return nil
}

// applyEdits is the Config that results from old plus the edits, and nothing else.
// An ensure edit adds a key only when it is absent: `commands` and `settings` as
// the empty maps config.Load decodes `{}` to, a settings key as the value Load
// decodes its literal to ("" a string, false a bool, [] an empty list). An ensure
// edit outside addons is a known key (knownKeyEdits) whose blank loads like an
// absent key, so it changes nothing here: verify then demands that the file still
// means the same.
func applyEdits(old config.Config, edits []configEdit) config.Config {
	cfg := old
	cfg.Addons = make(map[string]config.Addon, len(old.Addons)+1)
	for k, v := range old.Addons {
		cfg.Addons[k] = v
	}
	for _, e := range edits {
		if len(e.path) < 3 || e.path[0] != "addons" {
			continue
		}
		name := e.path[1]
		a := cfg.Addons[name]
		switch {
		case e.ensure && e.path[2] == "settings" && len(e.path) == 4:
			if _, has := a.Settings[e.path[3]]; !has {
				sm := make(map[string]any, len(a.Settings)+1)
				for k, v := range a.Settings {
					sm[k] = v
				}
				switch e.value {
				case "false":
					sm[e.path[3]] = false
				case "[]":
					sm[e.path[3]] = []any{}
				default:
					sm[e.path[3]] = ""
				}
				a.Settings = sm
			}
		case e.ensure:
			// commands {} and settings {} add an empty mapping, which loads like
			// none: emptyMapsAsNil makes the two compare equal.
		case len(e.path) == 5 && e.path[2] == "wraps":
			wm := make(map[string]config.Wrap, len(a.Wraps)+1)
			for k, v := range a.Wraps {
				wm[k] = v
			}
			w, v := wm[e.path[3]], e.value
			switch e.path[4] {
			case "mode":
				w.Mode = &v
			case "original":
				w.Original = &v
			case "fail_closed":
				b := v == "true"
				w.FailClosed = &b
			}
			wm[e.path[3]] = w
			a.Wraps = wm
		case e.path[2] == "enabled":
			a.Enabled = e.value == "true"
		case e.path[2] == "commands":
			cm := make(map[string]string, len(a.Commands)+1)
			for k, v := range a.Commands {
				cm[k] = v
			}
			cm[e.path[3]] = e.value
			a.Commands = cm
		}
		cfg.Addons[name] = a
	}
	return cfg
}

// emptyMapsAsNil returns cfg with every add-on's empty commands and settings maps
// replaced by nil, so `commands: {}` and an absent `commands` compare equal. That
// is the only slack verifyEdits allows; everything else must match exactly.
func emptyMapsAsNil(cfg config.Config) config.Config {
	out := cfg
	out.Addons = make(map[string]config.Addon, len(cfg.Addons))
	for k, a := range cfg.Addons {
		if len(a.Commands) == 0 {
			a.Commands = nil
		}
		if len(a.Settings) == 0 {
			a.Settings = nil
		}
		if len(a.Wraps) == 0 {
			a.Wraps = nil
		}
		out.Addons[k] = a
	}
	return out
}

// verifyEdits fails unless the new config equals the old one with exactly the
// intended edits applied (T-03.2-04).
func verifyEdits(edits []configEdit) func(old, new config.Config) error {
	return func(old, new config.Config) error {
		want := emptyMapsAsNil(applyEdits(old, edits))
		if !reflect.DeepEqual(want, emptyMapsAsNil(new)) {
			return errors.New("the edit would change more of config.yaml than intended")
		}
		return nil
	}
}

// loadConfigBytes loads config.yaml content through config.Load in a temporary
// folder, so its guards and rules apply and nothing of the user's is touched.
func loadConfigBytes(data []byte) (config.Config, error) {
	dir, err := os.MkdirTemp("", "mw-config-check-")
	if err != nil {
		return config.Config{}, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, config.FileName), data, 0o600); err != nil {
		return config.Config{}, err
	}
	cfg, _, err := config.Load(dir)
	return cfg, err
}

// patchConfig sets the edits in the file at cfgPath under the file lock
// (fsutil.UpdateFile): the positional patch on the original bytes first, and for
// a layout it does not handle the node tree (comments and key order kept, blank
// lines normalised) after saving the old file into a backup. Only an edit that
// sets a value forces that fallback: an ensure edit only completes the entry with
// empty keys, so one the positional patch cannot place is left out (WR-05) rather
// than costing the file its layout. Either way the old and the new bytes are
// loaded with config.Load and verify, built from the edits that were applied, must
// accept the pair; if it does not, nothing is written. The result also counts the
// ensure edits that added a key which was not there before; an unchanged file is
// never rewritten (fsutil.UpdateFile), so its mtime stays.
func patchConfig(cfgPath string, edits []configEdit, verify func(applied []configEdit) func(old, new config.Config) error) (res patchResult, err error) {
	err = fsutil.UpdateFile(cfgPath, 0o600, config.MaxFileBytes, func(old []byte) ([]byte, error) {
		res = patchResult{}
		next, applied, perr := patchBytes(old, edits)
		if errors.Is(perr, yamlio.ErrUnsupportedLayout) {
			res.fellBack = true
			next, perr = patchViaTree(old, edits)
			applied = edits
		}
		if perr != nil {
			return nil, perr
		}
		if patchTamper != nil {
			next = patchTamper(next)
		}
		oldCfg, lerr := loadConfigBytes(old)
		if lerr != nil {
			return nil, fmt.Errorf("current config.yaml: %w", lerr)
		}
		newCfg, lerr := loadConfigBytes(next)
		if lerr != nil {
			return nil, fmt.Errorf("the edited config.yaml would not load: %w", lerr)
		}
		if verr := verify(applied)(oldCfg, newCfg); verr != nil {
			return nil, verr
		}
		res.added = countAdded(old, next, applied)
		if res.fellBack && !bytes.Equal(old, next) {
			dirs, _, rerr := paths.Resolve(os.Getenv)
			if rerr != nil {
				return nil, rerr
			}
			sess := backup.New(dirs.State, time.Now())
			if _, berr := sess.Save(cfgPath, config.FileName); berr != nil {
				return nil, berr
			}
			res.backup = filepath.Join(sess.Dir(), config.FileName)
		}
		return next, nil
	})
	if err != nil {
		return patchResult{}, err
	}
	return res, nil
}

// patchResult is what patchConfig did: fellBack when the node tree had to be
// used (backup is then the saved old file, when it changed), and added, the
// number of keys the ensure edits added.
type patchResult struct {
	fellBack bool
	backup   string
	added    int
}

// countAdded counts the ensure edits whose key is absent in old and present in
// next. Both were loaded by config.Load already, so a parse failure here only
// makes the count 0.
func countAdded(old, next []byte, applied []configEdit) int {
	oldDoc, err1 := yamlio.UnmarshalNode(old)
	newDoc, err2 := yamlio.UnmarshalNode(next)
	if err2 != nil {
		return 0
	}
	n := 0
	for _, e := range applied {
		if e.ensure && (err1 != nil || !hasPath(oldDoc, e.path)) && hasPath(newDoc, e.path) {
			n++
		}
	}
	return n
}

// hasPath reports whether the mapping path exists under the document node doc.
func hasPath(doc *yamlio.Node, path []string) bool {
	if doc == nil || len(doc.Content) == 0 {
		return false
	}
	cur := doc.Content[0]
	for _, k := range path {
		_, v, idx := yamlio.MapLookup(cur, k)
		if idx < 0 {
			return false
		}
		cur = v
	}
	return true
}

// patchBytes applies every edit with the positional patch and returns the edits it
// applied. An ensure edit the patch cannot place (ErrUnsupportedLayout, for
// example a key under a non-empty flow mapping) is skipped and left out of the
// result; any other failure, and a failing set edit, is returned as the error.
func patchBytes(src []byte, edits []configEdit) (out []byte, applied []configEdit, err error) {
	cur := src
	for _, e := range edits {
		var next []byte
		var err error
		if e.ensure {
			next, err = yamlio.EnsureKeyComment(cur, e.path, e.value, e.comment)
			if errors.Is(err, yamlio.ErrUnsupportedLayout) {
				continue
			}
		} else {
			next, err = yamlio.SetScalar(cur, e.path, e.value)
		}
		if err != nil {
			return nil, nil, err
		}
		cur = next
		applied = append(applied, e)
	}
	return cur, applied, nil
}

// patchViaTree applies every edit to the node tree and encodes it.
func patchViaTree(src []byte, edits []configEdit) ([]byte, error) {
	var root *yamlio.Node
	if len(src) > 0 {
		n, err := yamlio.UnmarshalNode(src)
		if err != nil {
			return nil, err
		}
		root = n
	}
	for _, e := range edits {
		var err error
		if e.ensure {
			root, err = yamlio.EnsurePathComment(root, e.path, e.value, e.comment)
		} else {
			root, err = yamlio.SetPathTagged(root, e.path, e.value, e.tag)
		}
		if err != nil {
			return nil, err
		}
	}
	return yamlio.Encode(root)
}

// originalSuffix ends the shadow id of an escape hatch: "<wrapped command>.original"
// is the id --allow-shadow takes for the name of that wrap's escape hatch. A command
// id never holds a dot, so it cannot be taken for one.
const originalSuffix = ".original"

// parseShadows reads the --allow-shadow values: each must be a command id of the
// add-on, or <wrapped command>.original for a wrap the add-on declares.
func parseShadows(raw []string, m protocol.Manifest, name string) (map[string]bool, error) {
	ids := make([]string, 0, len(m.Commands)+len(m.Wraps))
	known := map[string]bool{}
	for _, c := range m.Commands {
		ids = append(ids, c.ID)
		known[c.ID] = true
	}
	for _, w := range m.Wraps {
		ids = append(ids, w.Command+originalSuffix)
		known[w.Command+originalSuffix] = true
	}
	out := map[string]bool{}
	for _, id := range raw {
		if !known[id] {
			return nil, usageErrorf("--allow-shadow: %q is not a command of add-on %s (commands: %s)",
				matcher.Sanitize(id), name, matcher.Sanitize(strings.Join(ids, ", ")))
		}
		out[id] = true
	}
	return out, nil
}

// clash is one reason a proposed function name does not work or would hide
// something. A soft clash (a PATH command, an alias) can be accepted on purpose; a
// hard one (a shell's builtin or keyword, the entry name, another add-on's
// function) never can.
type clash struct {
	ID, Name, Msg string
	// What is what a soft clash would hide, phrased for "shadows <what>".
	What string
	// Ask, when set, is the whole y/N question of a soft clash that is not a plain
	// shadow (the intended shadow of a wrapper); the default question is built from
	// Name and What.
	Ask  string
	Soft bool
}

// question is the y/N put to the user for a soft clash.
func (c clash) question() string {
	if c.Ask != "" {
		return c.Ask
	}
	return fmt.Sprintf("%q shadows %s; use it anyway? [y/N] ", c.Name, c.What)
}

// clashLabel says what a clash is about in the one line printed for it: the
// command, or for an id ending in .original the escape hatch of a wrapped command.
func clashLabel(id string) string {
	if w, ok := strings.CutSuffix(id, originalSuffix); ok {
		return "escape hatch of " + matcher.Sanitize(w)
	}
	return "command " + matcher.Sanitize(id)
}

// clashShells are the shells every name is checked for: config.yaml is shared, so
// a name has to work in all three.
var clashShells = []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish}

// clashes checks the proposed function names, id to name, of add-on addon. cfg
// carries the names of the add-on's other commands too (so two of its commands
// cannot share one name). The enabled add-ons other than addon are loaded through
// the manifest cache; one that cannot be loaded is skipped.
func clashes(cfg config.Config, others []initgen.LoadedAddon, addon string, names map[string]string, getenv func(string) string) []clash {
	ids := make([]string, 0, len(names))
	for id := range names {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []clash
	for _, id := range ids {
		name := names[id]
		// Group the shells that give the same message.
		var order []string
		shellsOf := map[string][]string{}
		for _, sh := range clashShells {
			msg := initgen.CheckName(cfg, others, addon, id, name, sh)
			if msg == "" {
				continue
			}
			if _, seen := shellsOf[msg]; !seen {
				order = append(order, msg)
			}
			shellsOf[msg] = append(shellsOf[msg], string(sh))
		}
		for _, msg := range order {
			if shells := shellsOf[msg]; len(shells) > 1 {
				msg += " (" + strings.Join(shells, ", ") + ")"
			}
			out = append(out, clash{ID: id, Name: name, Msg: msg})
		}
		if len(order) > 0 {
			continue // a name that cannot work needs no second reason
		}
		if p, ok := namecheck.PathCommand(getenv("PATH"), name, 500*time.Millisecond); ok {
			out = append(out, clash{ID: id, Name: name, Soft: true, What: "the PATH command " + p,
				Msg: fmt.Sprintf("%q is already a PATH command %s", name, p)})
		}
		out = append(out, aliasClashes(id, name, getenv)...)
	}
	return out
}

// aliasClashes are the soft clashes of name with an alias in the rc files of all
// three shells (config.yaml is shared, whichever shells are hooked) and with a
// fish function file. The files are read as text and never sourced.
func aliasClashes(id, name string, getenv func(string) string) []clash {
	var out []clash
	home := getenv("HOME")
	seen := map[string]bool{}
	for _, f := range namecheck.RCAliasFiles(getenv, clashShells) {
		if seen[f.Path] {
			continue
		}
		seen[f.Path] = true
		if line, ok := namecheck.FindAlias(f, name, namecheck.MaxRCRead); ok {
			out = append(out, clash{ID: id, Name: name, Soft: true,
				What: fmt.Sprintf("the alias in %s line %d", tildePath(f.Path, home), line),
				Msg:  fmt.Sprintf("%q is an alias in %s line %d", name, tildePath(f.Path, home), line)})
		}
	}
	if p, ok := namecheck.FishFunctionFile(getenv, name); ok {
		out = append(out, clash{ID: id, Name: name, Soft: true,
			What: "the fish function file " + tildePath(p, home),
			Msg:  fmt.Sprintf("%q is a fish function file %s", name, tildePath(p, home))})
	}
	return out
}

// tildePath shows a path under home as ~/....
func tildePath(path, home string) string {
	if home != "" && strings.HasPrefix(path, home+"/") {
		return "~/" + strings.TrimPrefix(path, home+"/")
	}
	return path
}

// loadOthers loads the manifests of the enabled add-ons other than skip through
// the manifest cache, the way init does. An add-on that cannot be loaded is
// skipped silently: it defines no functions until it loads.
func (s *addonSession) loadOthers(skip string) []initgen.LoadedAddon {
	var out []initgen.LoadedAddon
	names := make([]string, 0, len(s.cfg.Addons))
	for n, a := range s.cfg.Addons {
		if a.Enabled && n != skip {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	core, _ := os.Executable()
	sh, _ := dialect.Parse(os.Getenv(protocol.EnvShell))
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}
	for _, n := range names {
		exe, err := addon.Resolve(n, s.dirs, os.Getenv("PATH"))
		if err != nil || exe == "" {
			continue
		}
		env := initgen.HandshakeEnv(n, s.dirs, opts, s.cfg.Addons[n].Settings)
		m, err := addon.LoadManifest(n, exe, s.dirs, env, s.cfg.Core.Timeout())
		if err != nil {
			continue
		}
		out = append(out, initgen.LoadedAddon{Name: n, Exe: exe, Manifest: m})
	}
	return out
}

// findClashes runs clashes for the ids in toCheck (full is every command's name
// after the change) and returns the hard clashes and the soft ones not accepted
// with --allow-shadow (allowed are the ids that were).
func (s *addonSession) findClashes(addon string, m protocol.Manifest, full []string, toCheck map[string]string, allowed map[string]bool) (hard, soft []clash) {
	cfg := cfgWithNames(s.cfg, addon, m, full)

	// The escape hatch of an override wrap is checked like a command name, under
	// the id <wrapped command>.original, whenever its wrapper is checked (D-28).
	wraps := map[string]initgen.WrapName{}
	check := make(map[string]string, len(toCheck)+1)
	for id, n := range toCheck {
		check[id] = n
	}
	for _, w := range initgen.WrapNames(cfg, addon, m) {
		wraps[w.Command] = w
		if _, asked := toCheck[w.Command]; asked && w.Mode == config.WrapOverride {
			check[w.Command+originalSuffix] = w.Original
		}
	}

	for _, c := range clashes(cfg, s.loadOthers(addon), addon, check, os.Getenv) {
		// A wrapper that takes its wrapped command's own name shadows it on purpose:
		// say so, rather than reporting an accident.
		if w, ok := wraps[c.ID]; ok && c.Soft && w.Mode == config.WrapOverride && c.Name == w.Command &&
			strings.HasPrefix(c.What, "the PATH command ") {
			path := strings.TrimPrefix(c.What, "the PATH command ")
			c.Msg = fmt.Sprintf("%q wraps the PATH command %s on purpose (override mode); the original stays reachable as %s",
				c.Name, path, w.Original)
			c.Ask = fmt.Sprintf("%q wraps the PATH command %s on purpose; the original stays reachable as %s; enable it? [y/N] ",
				c.Name, path, w.Original)
		}
		switch {
		case !c.Soft:
			hard = append(hard, c)
		case !allowed[c.ID]:
			soft = append(soft, c)
		}
	}
	return hard, soft
}

// refuseClashes checks the names in toCheck and, if any clash stands, prints one
// line each and fails with the way out; nothing is written then. A soft clash is
// put to the user as a y/N first when ask is true and a terminal is there (D-12
// refined, D-13): yes accepts it on purpose, no or no terminal leaves it standing,
// so a script still needs --allow-shadow. via is "--name" for enable and "rename"
// for the rename command: it decides how the hint names the fix.
func (s *addonSession) refuseClashes(addon string, m protocol.Manifest, full []string, toCheck map[string]string, allowed map[string]bool, via string, ask bool) error {
	hard, soft := s.findClashes(addon, m, full, toCheck, allowed)
	if len(hard) == 0 && len(soft) > 0 && ask {
		var standing []clash
		for _, c := range soft {
			ok, haveTTY := confirmShadow(c.question())
			if !haveTTY || !ok {
				standing = append(standing, c)
			}
		}
		soft = standing
	}
	if len(hard) == 0 && len(soft) == 0 {
		return nil
	}
	errw := s.cmd.ErrOrStderr()
	for _, c := range append(hard, soft...) {
		fmt.Fprintf(errw, "my-workspace: %s: %s\n", clashLabel(c.ID), matcher.Sanitize(c.Msg))
	}
	// choose is how to pick another name: --name or rename for a command, the
	// config.yaml key for an escape hatch (its name is not a command id).
	choose := func(id string) string {
		if w, ok := strings.CutSuffix(id, originalSuffix); ok {
			return fmt.Sprintf("set another name at addons.%s.wraps.%s.original in config.yaml", addon, w)
		}
		if via == "rename" {
			return fmt.Sprintf("choose another name with my-workspace addons rename %s %s=<new>", addon, id)
		}
		return fmt.Sprintf("choose another name with --name %s=<new>", id)
	}
	switch {
	case len(hard) > 0:
		return s.fail(1, "%s; nothing was written", choose(hard[0].ID))
	default:
		return s.fail(1, "pass --allow-shadow %s to shadow it on purpose, or %s; nothing was written",
			soft[0].ID, choose(soft[0].ID))
	}
}

// cfgWithNames is base with the names full (one per manifest command, in order)
// set as the add-on's command names, the way they would stand after the change.
func cfgWithNames(base config.Config, addon string, m protocol.Manifest, full []string) config.Config {
	cfg := base
	cfg.Addons = make(map[string]config.Addon, len(base.Addons)+1)
	for k, v := range base.Addons {
		cfg.Addons[k] = v
	}
	a := cfg.Addons[addon]
	cm := map[string]string{}
	for i, c := range m.Commands {
		cm[c.ID] = full[i]
	}
	a.Commands = cm
	cfg.Addons[addon] = a
	return cfg
}

// wrappedOnPath finds, for every command the add-on wraps, the file it names on
// PATH, command to path. With require set a command that is not there refuses the
// enable (D-30): there is nothing to wrap, and nothing is written.
func (s *addonSession) wrappedOnPath(name string, m protocol.Manifest, require bool) (map[string]string, error) {
	found := map[string]string{}
	for _, w := range m.Wraps {
		p, ok := namecheck.PathCommand(os.Getenv("PATH"), w.Command, 500*time.Millisecond)
		if ok {
			found[w.Command] = p
			continue
		}
		if require {
			return nil, s.fail(1, "cannot enable %s: it wraps %s, which is not on PATH; install %s first; nothing was written",
				name, w.Command, w.Command)
		}
	}
	return found, nil
}

// listWraps says what each wrap of the add-on does, below the list of its
// commands: in override mode the wrapper takes the name of the PATH command it
// wraps and the escape hatch keeps the original reachable; in side-by-side mode
// the wrapped command is left alone (D-28). A wrap that fails closed adds one
// line saying the wrapper refuses rather than runs the command unguarded when
// the add-on cannot run (WRAP-04, KUBE-08). names are the function names the
// commands will have; wrapped is wrappedOnPath's answer.
func (s *addonSession) listWraps(out io.Writer, name string, m protocol.Manifest, names []string, wrapped map[string]string) {
	for _, w := range initgen.WrapNames(cfgWithNames(s.cfg, name, m, names), name, m) {
		wrapper, cmd := matcher.Sanitize(w.Wrapper), matcher.Sanitize(w.Command)
		if w.Mode != config.WrapOverride {
			fmt.Fprintf(out, "  %s  wraps %s; %s itself is untouched\n", wrapper, cmd, cmd)
			listFailClosed(out, m, w.Command, wrapper, cmd)
			continue
		}
		orig := matcher.Sanitize(w.Original)
		if p := wrapped[w.Command]; p != "" {
			fmt.Fprintf(out, "  %s  wraps the PATH command %s; the original stays reachable as %s\n", wrapper, matcher.Sanitize(p), orig)
		} else {
			fmt.Fprintf(out, "  %s  wraps %s; the original stays reachable as %s\n", wrapper, cmd, orig)
		}
		listFailClosed(out, m, w.Command, wrapper, cmd)
		fmt.Fprintf(out, "  %s  runs the original %s (escape hatch)\n", orig, cmd)
	}
}

// listFailClosed prints the fails-closed line of listWraps when the manifest's
// wrap of command declares fail_closed; wrapper and cmd are already sanitized.
func listFailClosed(out io.Writer, m protocol.Manifest, command, wrapper, cmd string) {
	for _, w := range m.Wraps {
		if w.Command == command && w.FailClosed {
			fmt.Fprintf(out, "  %s  refuses to run %s when the add-on cannot (fails closed)\n", wrapper, cmd)
			return
		}
	}
}

// wrapEdits writes the wraps block of a wrap that config.yaml has none for, so the
// user sees where side-by-side is chosen: mode override and the escape-hatch name
// (D-28). A wrap that already has a block is never touched (T-04-20).
func wrapEdits(cfg config.Config, name string, m protocol.Manifest) []configEdit {
	var out []configEdit
	for _, w := range initgen.WrapNames(cfg, name, m) {
		if _, has := cfg.Addons[name].Wraps[w.Command]; has {
			continue
		}
		base := []string{"addons", name, "wraps", w.Command}
		out = append(out,
			configEdit{path: append(base[:4:4], "mode"), value: config.WrapOverride, tag: "!!str"},
			configEdit{path: append(base[:4:4], "original"), value: w.Original, tag: "!!str"})
	}
	return out
}

// failClosedEdits mark fail_closed: true on every wrap whose manifest declares
// fail_closed and that config.yaml does not mark yet (C-CR-03), whether or not
// its wraps block exists; nothing else in the block is touched. The mark lets
// init refuse the wrapped command at a shell start where the add-on has never
// loaded, and it travels with config.yaml to a new machine.
func failClosedEdits(cfg config.Config, name string, m protocol.Manifest) []configEdit {
	var out []configEdit
	for _, w := range m.Wraps {
		if !w.FailClosed || cfg.MarkedFailClosed(name, w.Command) || !hasManifestCommand(m, w.Command) {
			continue
		}
		out = append(out, configEdit{path: []string{"addons", name, "wraps", w.Command, "fail_closed"}, value: "true", tag: "!!bool"})
	}
	return out
}

func hasManifestCommand(m protocol.Manifest, id string) bool {
	for _, c := range m.Commands {
		if c.ID == id {
			return true
		}
	}
	return false
}

// markFailClosed adds the missing fail_closed marks of an add-on that is
// already enabled, one line per mark, and records its fail-closed wraps; an
// enable from before the mark existed is completed this way. An add-on whose
// manifest cannot be read is left as it is.
func (s *addonSession) markFailClosed(out io.Writer, name string) error {
	m, _, err := s.loadManifest(name)
	if err != nil {
		return nil
	}
	edits := failClosedEdits(s.cfg, name, m)
	if len(edits) > 0 {
		if err := s.write(edits); err != nil {
			return err
		}
		for _, e := range edits {
			fmt.Fprintf(out, "%s marked fail_closed in config.yaml\n", matcher.Sanitize(e.path[3]))
		}
	}
	s.recordFailClosed(name, &m)
	return nil
}

// recordFailClosed brings the add-on's entry in the fail-closed record up to
// date with m (nil drops it), so a config.yaml that breaks before the next
// shell start still has its wrapped commands refused (C-CR-02). A failure only
// costs a warning: the fail_closed marks in config.yaml already cover a
// config that loads.
func (s *addonSession) recordFailClosed(name string, m *protocol.Manifest) {
	if err := initgen.SaveFailClosedEntry(s.dirs.State, name, m); err != nil {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "my-workspace: warning: fail-closed record not updated: %s\n", matcher.Sanitize(err.Error()))
	}
}
