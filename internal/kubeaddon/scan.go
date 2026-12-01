package kubeaddon

import (
	"slices"
	"strconv"
	"strings"
)

// ScanResult is what the guard reads from kubectl's arguments before it opens
// any file (KUBE-05, D-30). Every field reads argv the way kubectl v1.37.3's
// flag parser does (RESEARCH Pattern 1); where the scan cannot know (a word that
// may be the value of a flag it does not know) it says so, and the guard treats
// that as risky.
type ScanResult struct {
	// Verb is the verb path kubectl will run: a verb from the generated verb
	// tree, plus its sub-verb for a group verb when the sub-verb directly
	// follows (behind global flags only). Nil when the verb is unknown: an
	// unknown flag before it, a word not in the tree (a plugin or kuberc alias),
	// a -- before it, or no verb at all.
	Verb []string
	// Word is the first word in the verb position as typed ("" when there is
	// none), also when it is not in the verb tree.
	Word string
	// Kubeconfig, Context and Kuberc are the last non-empty --kubeconfig,
	// --context and --kuberc values before the first -- ("" when not given or
	// when the last one is empty, which kubectl reads as not given).
	Kubeconfig, Context, Kuberc string
	// Retarget is set when --server/-s or --cluster has a non-empty value: the
	// registry cannot vouch for a target picked that way.
	Retarget bool
	// Ambiguous is set when a target flag may have been read wrongly: it comes
	// right after a flag the scan does not know (it may be that flag's value),
	// after a -- that may be such a value, or a set value was emptied again.
	Ambiguous bool
	// UnknownPre is set when a flag that is not a known global flag comes before
	// the verb; verb detection stops there.
	UnknownPre bool
	// NoVerb is set when a -- comes before any verb.
	NoVerb bool
	// Help is set when -h or --help (not the value of another flag) comes
	// before the first --, and for bare kubectl, which prints help as well.
	Help bool
	// Complete is set for kubectl's own Tab completion (__complete and
	// __completeNoDesc in the verb position).
	Complete bool
	// DryRun is the last --dry-run before the first --: "" when none, "bare"
	// for the plain flag, "ambiguous" when it may be the value of a flag the
	// scan does not know (or stands after a -- that may be such a value), else
	// the value after the =.
	DryRun string
	// DryRunBypass is set when a flag that makes kubectl ignore --dry-run is
	// given (dryRunBypass: --raw, --edit), or, set by the guard, when a kuberc
	// default may set one (A-CR-01): then no --dry-run makes the call
	// read-only.
	DryRunBypass bool
}

// normFlag is tok as kubectl's flag parser reads it: in a --name or
// --name=value token an underscore in the name is a dash (kubectl's
// WordSepNormalizeFunc), so --dry_run is --dry-run. Anything else is returned
// as it is.
func normFlag(tok string) string {
	if !strings.HasPrefix(tok, "--") || !strings.Contains(tok, "_") {
		return tok
	}
	name, val, has := strings.Cut(tok[2:], "=")
	name = strings.ReplaceAll(name, "_", "-")
	if has {
		return "--" + name + "=" + val
	}
	return "--" + name
}

// isDryRun reports whether tok is a --dry-run flag, in either form.
func isDryRun(tok string) bool { return tok == "--dry-run" || strings.HasPrefix(tok, "--dry-run=") }

// dryRunBypass reports whether tok is a flag that makes kubectl v1.37.3
// ignore --dry-run (A-CR-01): --raw in any form (delete, create and replace
// then send the raw request as it is) and --edit unless its value reads as
// false (create --edit creates for real after the editor). It is matched on
// every verb: a verb without the flag refuses it, so nothing runs there.
func dryRunBypass(tok string) bool {
	switch {
	case tok == "--raw", strings.HasPrefix(tok, "--raw="), tok == "--edit":
		return true
	case strings.HasPrefix(tok, "--edit="):
		on, err := strconv.ParseBool(strings.TrimPrefix(tok, "--edit="))
		return err != nil || on
	}
	return false
}

// longFlags and shortFlags index the generated global flags by spelling
// ("--namespace", "-n"). Lookups are exact: kubectl takes no abbreviations.
var longFlags, shortFlags = func() (map[string]flagSpec, map[string]flagSpec) {
	long, short := map[string]flagSpec{}, map[string]flagSpec{}
	for _, f := range kubectlGlobalFlags {
		long[f.Long] = f
		if f.Short != "" {
			short[f.Short] = f
		}
	}
	return long, short
}()

// parseGlobal parses tok as a known global flag in the forms kubectl accepts:
// --name, --name=value, -x, -xVALUE and -x=VALUE. hasValue says whether the value
// is attached. A boolean takes no separate value and only a value
// strconv.ParseBool accepts after its =; anything else is not a known flag.
func parseGlobal(tok string) (spec flagSpec, value string, hasValue, ok bool) {
	if strings.HasPrefix(tok, "--") {
		name, val, has := strings.Cut(tok, "=")
		spec, ok = longFlags[name]
		if !ok {
			return flagSpec{}, "", false, false
		}
		if !spec.TakesValue && has {
			if _, err := strconv.ParseBool(val); err != nil {
				return flagSpec{}, "", false, false
			}
		}
		return spec, val, has, true
	}
	if len(tok) < 2 {
		return flagSpec{}, "", false, false
	}
	spec, ok = shortFlags[tok[:2]]
	if !ok || !spec.TakesValue {
		// Every short global flag takes a value; -h is handled by the caller.
		return flagSpec{}, "", false, false
	}
	rest := tok[2:]
	switch {
	case strings.HasPrefix(rest, "="):
		return spec, rest[1:], true, true
	case rest != "":
		return spec, rest, true, true
	}
	return spec, "", false, true
}

// The kinds of a per-verb shorthand letter (shortKind).
const (
	shortUnsure = iota // not known for this verb: the scan cannot vouch for it
	shortBool          // a boolean: the group goes on after it
	shortValue         // takes a value: the rest of the group, or the next word
)

// shortBoolLetters and shortValueLetters classify kubectl v1.37.3's shorthand
// letters over every verb and sub-verb that defines them (A-CR-02): -A
// all-namespaces, -R recursive, -i stdin or interactive, -q quiet, -t tty, -w
// watch, -h help are booleans; -c container(s), -e env, -f filename, -k
// kustomize, -l selector or labels, -L label-columns, -o output, -p patch or
// port, -P www-prefix, -r replicas, -u unix-socket and the global -n, -s, -v
// take a value. The exceptions are logs (-f follow and -p previous are
// booleans) and proxy (-w www takes a value). TestKubeShorthandOracle checks
// the classes against `kubectl <verb> --help` of the pinned kubectl; a letter
// a verb does not define makes kubectl refuse the command, so its class there
// does not matter.
const (
	shortBoolLetters  = "ARhiqtw"
	shortValueLetters = "cefklLnoprPsuv"
)

// shortKind is the kind of shorthand letter c for verb (the first word of the
// verb path, "" when the verb is unknown: then a letter whose kind depends on
// the verb is unsure).
func shortKind(verb string, c byte) int {
	switch {
	case verb == "logs" && (c == 'f' || c == 'p'):
		return shortBool
	case verb == "proxy" && c == 'w':
		return shortValue
	case verb == "" && strings.IndexByte("fpw", c) >= 0:
		return shortUnsure
	case strings.IndexByte(shortBoolLetters, c) >= 0:
		return shortBool
	case strings.IndexByte(shortValueLetters, c) >= 0:
		return shortValue
	}
	return shortUnsure
}

// shortGroup reads a single-dash token of several letters that is not a known
// global flag the way pflag does (A-CR-02): a boolean letter goes on to the
// next one (unless an = follows it, which gives it the rest as its value), a
// value letter takes the rest of the token (or, at its end, the next word)
// and ends the group, and s is the --server shorthand: a non-empty rest, or
// the next word, is its value. A letter the scan cannot vouch for ends the
// group, and an s in the rest may then be -s, which is ambiguous. It reports
// whether it took next as the value of -s.
func (s *ScanResult) shortGroup(tok, next string, hasNext, maybeValue bool, seen map[string]bool) (tookNext bool) {
	verb := ""
	if len(s.Verb) > 0 {
		verb = s.Verb[0]
	}
	for j := 1; j < len(tok); j++ {
		c, rest := tok[j], tok[j+1:]
		if c == 's' {
			switch {
			case rest != "":
				s.setTarget("--server", rest, maybeValue, seen)
			case hasNext:
				s.setTarget("--server", next, maybeValue, seen)
				return true
			}
			return false
		}
		switch shortKind(verb, c) {
		case shortBool:
			if strings.HasPrefix(rest, "=") {
				return false
			}
		case shortValue:
			return false
		default:
			if strings.IndexByte(rest, 's') >= 0 {
				s.Ambiguous = true
			}
			return false
		}
	}
	return false
}

// isFlag reports whether tok is a flag token; a lone "-" is a word.
func isFlag(tok string) bool { return len(tok) > 1 && tok[0] == '-' }

// knownVerb reports whether w is a top-level verb of the generated tree.
func knownVerb(w string) bool {
	_, ok := slices.BinarySearch(kubectlVerbs, w)
	return ok
}

// targetFlag reports whether spec is one of the flags that pick the target.
func targetFlag(spec flagSpec) bool {
	switch spec.Long {
	case "--kubeconfig", "--context", "--kuberc", "--cluster", "--server":
		return true
	}
	return false
}

// The scan's position relative to the verb.
const (
	scanPre  = iota // looking for the verb
	scanSub         // after a group word, looking for its sub-verb
	scanPost        // verb detection is over
)

// Scan reads kubectl's arguments in one pass, without reading any file
// (KUBE-05, D-30, T-05-17). Before the verb only known global flags are
// skipped, each with its arity from the generated table; a known value-taking
// flag swallows the next token whatever it looks like, as kubectl's does. The
// target flags, -h/--help, --dry-run and the flags that defeat it are read
// over the whole argv up to the first --; a long flag's name is read with an
// underscore as a dash, as kubectl reads it. A token right after a flag the scan does not know (with no value
// attached) may be that flag's value, so a target flag, -h, --dry-run or -- in
// that place is read the cautious way.
func Scan(args []string) ScanResult {
	var s ScanResult
	if len(args) == 0 {
		s.Help = true
		return s
	}
	state := scanPre
	seen := map[string]bool{}
	loose := false     // the previous token may take this one as its value
	afterDash := false // a -- that may have been a value: watch target flags only
	for i := 0; i < len(args); i++ {
		tok := normFlag(args[i])
		maybeValue := loose
		loose = false
		if afterDash {
			if spec, _, _, ok := parseGlobal(tok); ok && targetFlag(spec) {
				s.Ambiguous = true
			}
			// The -- may have been a value, so these may be real flags.
			if dryRunBypass(tok) {
				s.DryRunBypass = true
			}
			if isDryRun(tok) {
				s.DryRun = "ambiguous"
			}
			continue
		}
		if tok == "--" {
			if maybeValue {
				afterDash = true
				continue
			}
			if state == scanPre {
				s.NoVerb = true
			}
			break
		}
		if !isFlag(tok) {
			switch state {
			case scanPre:
				s.Word = tok
				if tok == "__complete" || tok == "__completeNoDesc" {
					s.Complete = true
					return s
				}
				state = scanPost
				if knownVerb(tok) {
					s.Verb = []string{tok}
					if _, ok := kubectlGroups[tok]; ok {
						state = scanSub
					}
				}
			case scanSub:
				if _, ok := slices.BinarySearch(kubectlGroups[s.Verb[0]], tok); ok {
					s.Verb = append(s.Verb, tok)
				}
				state = scanPost
			}
			continue
		}
		if tok == "-h" || tok == "--help" {
			if !maybeValue {
				s.Help = true
			}
			continue
		}
		if spec, val, has, ok := parseGlobal(tok); ok {
			if spec.TakesValue && !has {
				if maybeValue {
					// Either this flag was the unknown flag's value, or it
					// takes the next token: the next token is a maybe-value too.
					if targetFlag(spec) {
						s.Ambiguous = true
						s.Retarget = s.Retarget || spec.Long == "--cluster" || spec.Long == "--server"
					}
					loose = true
					continue
				}
				if i+1 >= len(args) {
					// kubectl refuses a flag without its value; the verb, when
					// still missing, stays unknown.
					break
				}
				i++
				val = args[i]
			}
			if targetFlag(spec) {
				s.setTarget(spec.Long, val, maybeValue, seen)
			}
			continue
		}
		// A flag the scan does not know: a per-verb flag, or a mistake.
		if dryRunBypass(tok) {
			s.DryRunBypass = true
		}
		if isDryRun(tok) {
			if state != scanPre {
				switch {
				case maybeValue:
					s.DryRun = "ambiguous"
				case tok == "--dry-run":
					s.DryRun = "bare"
				default:
					s.DryRun = strings.TrimPrefix(tok, "--dry-run=")
				}
				// The plain form never takes the next token (kubectl reads
				// `--dry-run client` as a positional "client").
				if state == scanSub {
					state = scanPost
				}
				continue
			}
		}
		if state == scanPre {
			s.UnknownPre = true
		}
		state = scanPost
		if len(tok) > 2 && tok[1] != '-' {
			next, hasNext := "", i+1 < len(args)
			if hasNext {
				next = args[i+1]
			}
			if s.shortGroup(tok, next, hasNext, maybeValue, seen) {
				i++
				continue
			}
		}
		loose = !strings.Contains(tok, "=")
	}
	return s
}

// setTarget records one target flag value: last one wins, an empty value
// means "not given", and an empty value after a set one is ambiguous (the
// scan reads it as kubectl does, but cannot vouch for that).
func (s *ScanResult) setTarget(long, val string, maybeValue bool, seen map[string]bool) {
	if maybeValue {
		s.Ambiguous = true
	}
	var field *string
	switch long {
	case "--kubeconfig":
		field = &s.Kubeconfig
	case "--context":
		field = &s.Context
	case "--kuberc":
		field = &s.Kuberc
	default: // --cluster, --server
		if val != "" {
			s.Retarget = true
		}
		return
	}
	if val == "" && seen[long] {
		s.Ambiguous = true
	}
	if val != "" {
		seen[long] = true
	}
	*field = val
}
