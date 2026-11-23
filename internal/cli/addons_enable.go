package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/backup"
	"my-workspace/internal/config"
	"my-workspace/internal/dialect"
	"my-workspace/internal/fsutil"
	"my-workspace/internal/initgen"
	"my-workspace/internal/matcher"
	"my-workspace/internal/paths"
	"my-workspace/internal/ttyio"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/protocol"
)

// confirmEnable asks the y/N question of `addons enable` on the terminal. Tests
// replace it.
var confirmEnable = ttyio.Confirm

// patchTamper, when set, rewrites the bytes patchConfig is about to verify. It
// exists for tests that prove the verify step refuses a patch which changed more
// than intended.
var patchTamper func([]byte) []byte

// functionName is the init charset of a user-chosen function name. initgen checks
// the same pattern when it builds the shell code; this is the early, readable
// refusal at the command line (T-03.2-04).
var functionName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

// configEdit is one scalar to set in config.yaml: a key path, the plain value and
// its YAML tag (!!bool or !!str).
type configEdit struct {
	path       []string
	value, tag string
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

// newAddonsEnableCmd is `addons enable <name>`: show what the add-on adds, ask,
// then set addons.<name>.enabled to true without disturbing the rest of
// config.yaml (D-11, D-14).
func newAddonsEnableCmd() *cobra.Command {
	var yes bool
	var renames []string
	cmd := &cobra.Command{
		Use:   "enable <name> [--yes] [--name <id>=<new>]...",
		Short: "Enable an add-on with its default function names",
		Long: "Enable an add-on found by `addons`: show the shell functions it adds with their\n" +
			"default names, ask for a y/N on the terminal (or take --yes), then set\n" +
			"addons.<name>.enabled: true in config.yaml. Comments, key order and blank lines\n" +
			"of config.yaml are kept. --name <id>=<new> picks another function name for one\n" +
			"command and may be repeated. Only the add-on's manifest is read to show what\n" +
			"it adds; nothing else of it runs until it is enabled.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAddonsEnable(cmd, args[0], yes, renames)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "enable without asking (needed when there is no terminal)")
	cmd.Flags().StringArrayVar(&renames, "name", nil, "function name for one command, <id>=<new> (repeatable)")
	return cmd
}

// newAddonsDisableCmd is `addons disable <name>`: set enabled to false and keep
// everything else the user wrote, so a later enable restores the add-on as it was.
func newAddonsDisableCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "disable <name>",
		Short: "Disable an add-on, keeping its settings and command names",
		Long: "Set addons.<name>.enabled: false in config.yaml. The add-on's commands and\n" +
			"settings stay in the file, so enabling it again restores them.",
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAddonsDisable(cmd, args[0])
		},
	}
}

// newAddonsRenameCmd is `addons rename <name> <id>=<new>`: change one function
// name of an add-on.
func newAddonsRenameCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rename <name> <id>=<new>",
		Short: "Change the shell function name of one add-on command",
		Long: "Set addons.<name>.commands.<id> to <new> in config.yaml. <id> is a command id\n" +
			"from the add-on's manifest (see `addons enable <name>` for the list).",
		Args: exactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAddonsRename(cmd, args[0], args[1])
		},
	}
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
	exe := ""
	for _, f := range addon.Discover(s.dirs, os.Getenv("PATH")) {
		if f.Name == name {
			exe = f.Path
			break
		}
	}
	if exe == "" {
		return protocol.Manifest{}, "", s.fail(1, "add-on %s not found (looked in %s and PATH)", name, s.dirs.Addon)
	}
	core, _ := os.Executable()
	sh, _ := dialect.Parse(os.Getenv(protocol.EnvShell))
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}
	env := initgen.HandshakeEnv(name, s.dirs, opts, s.cfg.Addons[name].Settings)
	m, err := addon.LoadManifest(name, exe, s.dirs, env, s.cfg.Core.Timeout())
	if err != nil {
		return protocol.Manifest{}, "", s.fail(1, "add-on %s: %v", name, err)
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

// namesToUse is the function name each command will have: the new value, else the
// name already in config.yaml, else the manifest default.
func namesToUse(cfg config.Config, name string, m protocol.Manifest, picked []idValue) []string {
	override := map[string]string{}
	for id, v := range cfg.Addons[name].Commands {
		override[id] = v
	}
	for _, p := range picked {
		override[p.id] = p.value
	}
	out := make([]string, 0, len(m.Commands))
	for _, c := range m.Commands {
		n := c.DefaultName
		if v := override[c.ID]; v != "" {
			n = v
		}
		out = append(out, n)
	}
	return out
}

func runAddonsEnable(cmd *cobra.Command, name string, yes bool, rawRenames []string) error {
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
		return nil
	}
	m, exe, err := s.manifestOf(name)
	if err != nil {
		return err
	}
	picked, err := parseRenames("--name", rawRenames, m, name)
	if err != nil {
		return err
	}
	names := namesToUse(s.cfg, name, m, picked)

	fmt.Fprintf(out, "my-workspace-%s %s (%s) adds:\n", name, matcher.Sanitize(m.Version), matcher.Sanitize(exe))
	for i, c := range m.Commands {
		fmt.Fprintf(out, "  %s  %s  (command %s)\n", matcher.Sanitize(names[i]), matcher.Sanitize(c.Summary), matcher.Sanitize(c.ID))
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
	if err := s.write(edits); err != nil {
		return err
	}
	fmt.Fprintf(out, "open a new shell or run 'exec $SHELL' to get: %s\n", matcher.Sanitize(strings.Join(names, ", ")))
	return nil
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
	if err := s.write([]configEdit{enabledEdit(name, false)}); err != nil {
		return err
	}
	fmt.Fprintf(out, "add-on %s disabled; its commands and settings are kept in config.yaml\n", name)
	fmt.Fprintln(out, "functions stay defined in open shells until you open a new one")
	return nil
}

func runAddonsRename(cmd *cobra.Command, name, pair string) error {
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
	if err := s.write([]configEdit{commandEdit(name, picked[0].id, picked[0].value)}); err != nil {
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
func (s *addonSession) write(edits []configEdit) error {
	path := s.cfgPath()
	if _, err := config.WriteStarter(s.dirs.Config); err != nil && !errors.Is(err, os.ErrExist) {
		return s.fail(1, "%v", err)
	}
	fellBack, bak, err := patchConfig(path, edits, verifyEdits(edits))
	if err != nil {
		return s.fail(1, "config.yaml not changed: %v", err)
	}
	if fellBack {
		fmt.Fprintf(s.cmd.ErrOrStderr(), "my-workspace: comments and key order kept; blank lines normalised (backup: %s)\n", matcher.Sanitize(bak))
	}
	return nil
}

// applyEdits is the Config that results from old plus the edits, and nothing else.
func applyEdits(old config.Config, edits []configEdit) config.Config {
	cfg := old
	cfg.Addons = make(map[string]config.Addon, len(old.Addons)+1)
	for k, v := range old.Addons {
		cfg.Addons[k] = v
	}
	for _, e := range edits {
		name := e.path[1]
		a := cfg.Addons[name]
		switch e.path[2] {
		case "enabled":
			a.Enabled = e.value == "true"
		case "commands":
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

// verifyEdits fails unless the new config equals the old one with exactly the
// intended edits applied (T-03.2-04).
func verifyEdits(edits []configEdit) func(old, new config.Config) error {
	return func(old, new config.Config) error {
		if want := applyEdits(old, edits); !reflect.DeepEqual(want, new) {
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
// lines normalised) after saving the old file into a backup. Either way the old
// and the new bytes are loaded with config.Load and verify must accept the pair;
// if it does not, nothing is written.
func patchConfig(cfgPath string, edits []configEdit, verify func(old, new config.Config) error) (fellBack bool, backupPath string, err error) {
	err = fsutil.UpdateFile(cfgPath, 0o600, config.MaxFileBytes, func(old []byte) ([]byte, error) {
		next, perr := patchBytes(old, edits)
		if errors.Is(perr, yamlio.ErrUnsupportedLayout) {
			fellBack = true
			next, perr = patchViaTree(old, edits)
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
		if verr := verify(oldCfg, newCfg); verr != nil {
			return nil, verr
		}
		if fellBack && !bytes.Equal(old, next) {
			dirs, _, rerr := paths.Resolve(os.Getenv)
			if rerr != nil {
				return nil, rerr
			}
			sess := backup.New(dirs.State, time.Now())
			if _, berr := sess.Save(cfgPath, config.FileName); berr != nil {
				return nil, berr
			}
			backupPath = filepath.Join(sess.Dir(), config.FileName)
		}
		return next, nil
	})
	return fellBack, backupPath, err
}

// patchBytes applies every edit with the positional patch.
func patchBytes(src []byte, edits []configEdit) ([]byte, error) {
	cur := src
	for _, e := range edits {
		next, err := yamlio.SetScalar(cur, e.path, e.value)
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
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
		if root, err = yamlio.SetPathTagged(root, e.path, e.value, e.tag); err != nil {
			return nil, err
		}
	}
	return yamlio.Encode(root)
}
