package kubeaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
)

// KubercMax caps the bytes read from a kuberc file.
const KubercMax = 1 << 20

// kubercTargetOptions are the kuberc option names that can send kubectl to
// another cluster than the one the guard resolved (RESEARCH Pitfall 2,
// reproduced on v1.37.3 for context).
var kubercTargetOptions = map[string]bool{
	"context": true, "cluster": true, "user": true, "server": true, "s": true, "kubeconfig": true,
}

// kubercOption is one option default of a kuberc entry; only its name is read,
// never its value.
type kubercOption struct {
	Name string `yaml:"name"`
}

// kubercEntry is one defaults entry (v1beta1: options) or overrides entry
// (v1alpha1: flags) of a kuberc.
type kubercEntry struct {
	Options []kubercOption `yaml:"options"`
	Flags   []kubercOption `yaml:"flags"`
}

// kubercAlias is one aliases entry: kubectl runs Command for the word Name with
// the option defaults set and prependArgs/appendArgs spliced into argv.
type kubercAlias struct {
	Command     string         `yaml:"command"`
	Options     []kubercOption `yaml:"options"`
	Flags       []kubercOption `yaml:"flags"`
	PrependArgs []string       `yaml:"prependArgs"`
	AppendArgs  []string       `yaml:"appendArgs"`
}

// rawKuberc is the part of one kuberc document (kubectl preferences) the guard
// reads, in both schemas kubectl v1.37.3 decodes: v1beta1 (defaults/options)
// and v1alpha1 (overrides/flags), with the aliases of either.
type rawKuberc struct {
	Defaults  []kubercEntry `yaml:"defaults"`
	Overrides []kubercEntry `yaml:"overrides"`
	Aliases   []kubercAlias `yaml:"aliases"`
}

// kubercFacts is what the guard learns from a kuberc file.
type kubercFacts struct {
	// defaults: a defaults or overrides entry sets a target option; kubectl
	// applies it to the command it names, a built-in verb.
	defaults bool
	// aliases: an alias sets a target option or carries a target flag in its
	// command or args; kubectl applies it only to a word that is not a
	// built-in verb.
	aliases bool
	// dryRun: a defaults or overrides entry sets raw or edit, which make
	// kubectl ignore --dry-run (A-CR-01).
	dryRun bool
}

// dryRunOptions are the option names a kuberc default may set that make
// kubectl ignore --dry-run (see dryRunBypass).
var dryRunOptions = map[string]bool{"raw": true, "edit": true}

// kubercOptionName is an option name as kubectl looks it up: without leading
// dashes, an underscore read as a dash (kubectl's flag name normalization).
func kubercOptionName(name string) string {
	return strings.ReplaceAll(strings.TrimLeft(name, "-"), "_", "-")
}

// targetOptions reports whether any option names a target option.
func targetOptions(opts ...[]kubercOption) bool {
	for _, list := range opts {
		for _, o := range list {
			if kubercTargetOptions[kubercOptionName(o.Name)] {
				return true
			}
		}
	}
	return false
}

// argRetargets reports whether one word of an alias's command or args may be
// a target flag: --context, --kubeconfig, --cluster, --server, --user or
// --kuberc in either form, and any single-dash word holding an s (-s, or a
// group of shorthands that may end in it, such as -As).
func argRetargets(w string) bool {
	if !isFlag(w) {
		return false
	}
	if strings.HasPrefix(w, "--") {
		name, _, _ := strings.Cut(w[2:], "=")
		name = kubercOptionName(name)
		return kubercTargetOptions[name] || name == "kuberc"
	}
	return strings.ContainsRune(w[1:], 's')
}

// facts reads one decoded document.
func (k rawKuberc) facts() kubercFacts {
	var f kubercFacts
	for _, e := range append(k.Defaults, k.Overrides...) {
		f.defaults = f.defaults || targetOptions(e.Options, e.Flags)
		for _, o := range append(e.Options, e.Flags...) {
			f.dryRun = f.dryRun || dryRunOptions[kubercOptionName(o.Name)]
		}
	}
	for _, al := range k.Aliases {
		words := append(strings.Fields(al.Command), al.PrependArgs...)
		words = append(words, al.AppendArgs...)
		moves := targetOptions(al.Options, al.Flags)
		for _, w := range words {
			moves = moves || argRetargets(w)
		}
		f.aliases = f.aliases || moves
	}
	return f
}

// kubercPath is the kuberc kubectl would read: a non-empty --kuberc, else a
// non-empty $KUBERC unless it is "off", else $HOME/.kube/kuberc. "" means none
// (KUBERC=off, or no HOME to look in).
func kubercPath(s ScanResult, getenv func(string) string, home string) string {
	if s.Kuberc != "" {
		return s.Kuberc
	}
	switch env := getenv("KUBERC"); {
	case env == "off":
		return ""
	case env != "":
		return env
	case home == "":
		return ""
	}
	return filepath.Join(home, ".kube", "kuberc")
}

// readKuberc reads the kuberc at path. Every YAML document is checked, not
// only the Preference kubectl would pick (kubectl uses the first document that
// decodes as one), and in both schemas, so no document can hide a default. A
// missing file (or no path) is no kuberc. A file that cannot be read (not a
// regular file of the user's, too large) or a document that does not parse or
// has the wrong shape may hide such a default: problem then says why.
func readKuberc(path string) (f kubercFacts, problem string) {
	if path == "" {
		return f, ""
	}
	data, err := fsutil.ReadResolved(path, KubercMax)
	if errors.Is(err, os.ErrNotExist) {
		return f, ""
	}
	if err != nil {
		return f, "the kuberc cannot be read"
	}
	docs, err := yamlio.Documents(data)
	if err != nil {
		return f, "the kuberc does not parse"
	}
	for _, d := range docs {
		var k rawKuberc
		if err := d.Decode(&k); err != nil {
			return kubercFacts{}, "the kuberc does not parse"
		}
		df := k.facts()
		f.defaults = f.defaults || df.defaults
		f.aliases = f.aliases || df.aliases
		f.dryRun = f.dryRun || df.dryRun
	}
	return f, ""
}

// kubercTarget is why the kuberc in play may change the target kubectl uses
// for the call s (D-29, T-05-27, A-CR-03, A-CR-04): a defaults or overrides
// entry with a target option, or, when the scan knows no verb (so the word
// may be a kuberc alias, which kubectl only applies to a word that is not a
// built-in verb), an alias that sets a target option or carries a target flag.
// why is "" when nothing moves the target; problem is set when the kuberc
// cannot be read or parsed, which may hide such a default. It only reads: the
// guard never sets or changes KUBERC for the kubectl it runs (non-invasive),
// so the user's own preferences keep applying.
func kubercTarget(s ScanResult, getenv func(string) string, home string) (why, problem string) {
	f, problem := readKuberc(kubercPath(s, getenv, home))
	switch {
	case problem != "":
		return "", problem
	case f.defaults:
		return "a kuberc default may change the target", ""
	case f.aliases && s.Verb == nil:
		return "a kuberc alias may change the target", ""
	}
	return "", ""
}

// kubercRetargets reports whether the kuberc in play may change the target of
// the call s (kubercTarget); a kuberc that cannot be read or parsed retargets
// too, with problem saying why. A missing file is no kuberc.
func kubercRetargets(s ScanResult, getenv func(string) string, home string) (retarget bool, problem string) {
	why, problem := kubercTarget(s, getenv, home)
	return why != "" || problem != "", problem
}

// dryRunVerbs are the verbs with a flag a kuberc default can set to make
// kubectl ignore --dry-run (--raw on all three, --edit on create).
var dryRunVerbs = setOf("delete", "create", "replace")

// kubercDefeatsDryRun reports whether the kuberc in play may make kubectl
// ignore the --dry-run=client|server of the call s (A-CR-01): only for a verb
// that has such a flag (dryRunVerbs), when a defaults or overrides entry sets
// raw or edit, or when the kuberc cannot be read or parsed (it may hide one).
// No other call reads the kuberc here, so help, Tab completion and every
// other dry run stay free of file reads.
func kubercDefeatsDryRun(s ScanResult, getenv func(string) string, home string) bool {
	if s.DryRunBypass || len(s.Verb) == 0 || !dryRunVerbs[s.Verb[0]] || (s.DryRun != "client" && s.DryRun != "server") {
		return false
	}
	f, problem := readKuberc(kubercPath(s, getenv, home))
	return problem != "" || f.dryRun
}
