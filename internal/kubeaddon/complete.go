package kubeaddon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is Tab for the kube add-on (KUBE-02, KUBE-08): cluster names for
// the switch command and the kube verbs that take one, the kube verbs and their
// flags, on|off, the colors, file and folder paths for add and import, and,
// for the guarded kubectl, kubectl's own completion relayed from the real
// kubectl's hidden __complete command. Whatever is printed here lands in the
// user's prompt, so any problem reads as no candidates, never a message.

func init() {
	registerHook(func(_ *protocol.Manifest, h *addonsdk.Handlers) { h.Complete = Complete })
}

const (
	// relayBudget is how long the real kubectl may take to answer a Tab. It
	// stays inside the core's 500 ms completion deadline (addon.CompleteTimeout)
	// so a slow kubectl costs the user an empty Tab, not a stuck prompt
	// (T-05-49).
	relayBudget = 350 * time.Millisecond
	// relayMaxCandidates caps the candidates taken from kubectl's answer.
	relayMaxCandidates = 500
	// relayMaxOutput caps the bytes read from kubectl's answer.
	relayMaxOutput = 256 << 10
	// fileMaxEntries caps the candidates of one folder listing.
	fileMaxEntries = 200
)

// relayComplete asks the real kubectl for the candidates of words (the words
// after kubectl, the last being the word under the cursor). A test replaces
// it; the real one is kubectlRelay.
var relayComplete = kubectlRelay

// Complete answers the core's `__complete <cmd-id> -- words...` for the ids
// kube, switch and kubectl. Candidates are sanitised, sorted by value and
// de-duplicated, kubectl's relayed ones too (tidy); a failure, even a panic,
// is an empty answer and never an error.
func Complete(ctx addonsdk.Context, cmdID string, words []string) (ans protocol.CompleteAnswer, err error) {
	ans = protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if len(words) == 0 {
		return ans, nil
	}
	defer func() {
		if recover() != nil {
			ans, err = protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}, nil
		}
	}()
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		home = ""
	}
	switch cmdID {
	case "kubectl":
		return completeKubectl(relayWords(ctx, words, home)), nil
	case "switch":
		return tidy(completeSwitch(ctx, words)), nil
	case "kube":
		return tidy(completeKube(ctx, home, words)), nil
	}
	return ans, nil
}

// relayWords is words with --context=<ctx> in front when the active cluster
// is pinned to ctx (B-WR-06, D-23), the rule the wrapper follows, so Tab asks
// the cluster the command will run on rather than the file's current-context.
// Nothing is added when the user typed a target flag (--context,
// --kubeconfig, --server/--cluster, or one the scan cannot read for sure), for
// a verb that never talks to a cluster, or when no known verb is typed yet (a
// plugin, or the verb itself being completed). An unusable kube.yaml adds
// nothing, as in the wrapper. KUBECONFIG and MW_KUBE_CLUSTER come from the
// terminal through the core (completeExtraEnv).
func relayWords(ctx addonsdk.Context, words []string, home string) []string {
	reg, err := LoadRegistry(ctx.AddonConfig)
	if err != nil || !slices.ContainsFunc(reg.Clusters, func(c Cluster) bool { return c.Pinned }) {
		return words
	}
	s := Scan(words)
	switch {
	case s.Context != "", s.Kubeconfig != "", s.Retarget, s.Ambiguous:
		return words
	case s.Verb == nil, localOnlyVerbs[s.Verb[0]]:
		return words
	}
	st, err := LoadState(ctx.StateDir)
	if err != nil {
		st = emptyState()
	}
	pinned, ok := activePinned(reg, os.Getenv, home, st)
	if !ok {
		return words
	}
	return injectContext(words, pinned)
}

// completeKubectl relays words to the real kubectl within relayBudget. It never
// goes through the guard: kubectl's __complete is read-only, and the relay
// never reads stdin or asks anything (T-05-50).
func completeKubectl(words []string) protocol.CompleteAnswer {
	ctx, cancel := context.WithTimeout(context.Background(), relayBudget)
	defer cancel()
	ans, err := relayComplete(ctx, words)
	if err != nil {
		return protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	}
	return tidy(ans)
}

// kubectlRelay runs `kubectl __complete <words...>` with the kubectl found on
// PATH (lookKubectl: files only, never the shell function that guards it),
// KUBECTL_ACTIVE_HELP=0, stdin from /dev/null and no stderr, and reads its
// answer with parseKubectlComplete. ctx bounds the call; once it ends
// kubectl's whole process group is killed (ownGroup) and its pipes are closed
// shortly after, so a credential plugin kubectl started can neither hold the
// Tab open nor outlive it.
func kubectlRelay(ctx context.Context, words []string) (protocol.CompleteAnswer, error) {
	path, err := lookKubectl()
	if err != nil {
		return protocol.CompleteAnswer{}, err
	}
	cmd := exec.CommandContext(ctx, path, append([]string{"__complete"}, words...)...)
	cmd.Env = relayEnv(os.Environ())
	ownGroup(cmd)
	cmd.WaitDelay = 50 * time.Millisecond
	out := &capped{max: relayMaxOutput}
	cmd.Stdout = out
	err = cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) || ctx.Err() != nil {
		killGroup(cmd)
	}
	if err != nil {
		return protocol.CompleteAnswer{}, err
	}
	if ctx.Err() != nil {
		return protocol.CompleteAnswer{}, ctx.Err()
	}
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		home = ""
	}
	return parseKubectlComplete(out.Bytes(), words[len(words)-1], home), nil
}

// relayEnv is the environment for the relayed kubectl: the add-on's own
// minus the protocol variables (MW_*), with active help turned off so no hint
// line is mixed into the candidates.
func relayEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "MW_") || strings.HasPrefix(kv, "KUBECTL_ACTIVE_HELP=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "KUBECTL_ACTIVE_HELP=0")
}

// capped is a writer that keeps the first max bytes and drops the rest.
type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// The bits of cobra's completion directive, the number on kubectl's last
// `:<n>` line.
const (
	directiveError         = 1
	directiveNoSpace       = 2
	directiveNoFileComp    = 4
	directiveFilterFileExt = 8
	directiveFilterDirs    = 16
)

// parseKubectlComplete reads kubectl's __complete answer (RESEARCH Pitfall
// 1): one `value<TAB>description` line per candidate, then a `:<directive>`
// line (cobra prints a human note on stderr after it). An answer without a
// directive line (cut short) or with the error bit is no candidates. Active
// help lines are dropped. The directive's other bits are followed the way
// kubectl's own shell scripts follow them: no space, the lines as file
// extensions to filter on, folders only, and, when nothing is offered and
// file completion is not turned off, the files and folders of cur.
func parseKubectlComplete(out []byte, cur, home string) protocol.CompleteAnswer {
	ans := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	lines := strings.Split(string(out), "\n")
	directive, end := -1, 0
	for i, l := range lines {
		if rest, ok := strings.CutPrefix(l, ":"); ok {
			if n, err := strconv.Atoi(rest); err == nil && n >= 0 {
				directive, end = n, i
			}
		}
	}
	if directive < 0 || directive&directiveError != 0 {
		return ans
	}
	var lineVals []string
	for _, l := range lines[:end] {
		if l == "" || strings.HasPrefix(l, "_activeHelp_") {
			continue
		}
		lineVals = append(lineVals, l)
	}
	switch {
	case directive&directiveFilterFileExt != 0:
		ans.Candidates = pathValues(home, cur, pathFiles, lineVals)
	case directive&directiveFilterDirs != 0:
		ans.Candidates = pathValues(home, cur, pathFolders, nil)
	case len(lineVals) == 0 && directive&directiveNoFileComp == 0:
		ans.Candidates = pathValues(home, cur, pathFiles, nil)
	default:
		for _, l := range lineVals {
			if len(ans.Candidates) == relayMaxCandidates {
				break
			}
			value, desc, _ := strings.Cut(l, "\t")
			ans.Candidates = append(ans.Candidates, protocol.CompleteCandidate{Value: value, Description: desc})
		}
		ans.NoSpace = directive&directiveNoSpace != 0
		return ans
	}
	ans.NoSpace = allFolders(ans.Candidates)
	return ans
}

// allFolders reports whether cs is not empty and every value ends in "/".
func allFolders(cs []protocol.CompleteCandidate) bool {
	if len(cs) == 0 {
		return false
	}
	for _, c := range cs {
		if !strings.HasSuffix(c.Value, "/") {
			return false
		}
	}
	return true
}

// completeSwitch completes the switch command: its flags, and one cluster name.
func completeSwitch(ctx addonsdk.Context, words []string) protocol.CompleteAnswer {
	var unset, global bool
	return addonsdk.CompleteArgs(addonsdk.ArgSpec{
		Spec: switchSpec(ctx.CommandName("switch"), &unset, &global),
		Positional: func(index int, prefix string) []protocol.CompleteCandidate {
			if index == 0 {
				return clusterCandidates(ctx, prefix)
			}
			return nil
		},
	}, words)
}

// completeKube completes the kube command: the verb first (or -h/--help), then
// the verb's own flags and arguments from its registered spec.
func completeKube(ctx addonsdk.Context, home string, words []string) protocol.CompleteAnswer {
	none := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if len(words) == 1 {
		cur := words[0]
		if strings.HasPrefix(cur, "-") {
			for _, f := range []string{"-h", "--help"} {
				if strings.HasPrefix(f, cur) {
					none.Candidates = append(none.Candidates, protocol.CompleteCandidate{Value: f, Description: "show the verbs"})
				}
			}
			return none
		}
		for _, v := range verbs {
			if strings.HasPrefix(v.name, cur) {
				none.Candidates = append(none.Candidates, protocol.CompleteCandidate{Value: v.name, Description: v.spec().Summary})
			}
		}
		return none
	}
	v, ok := findVerb(words[0])
	if !ok {
		return none
	}
	args := words[1:]
	spec := v.spec()
	return addonsdk.CompleteArgs(addonsdk.ArgSpec{
		Spec:       spec,
		FlagValues: map[string]addonsdk.ValueFunc{"context": func(prefix string) []protocol.CompleteCandidate { return addContexts(home, spec, args, prefix) }},
		Positional: func(index int, prefix string) []protocol.CompleteCandidate {
			return kubePositional(ctx, home, v.name, index, prefix)
		},
	}, args)
}

// kubePositional completes positional argument index of the kube verb: rm
// and color take a cluster name first, prod on|off and then a name, color a
// color last, add a name (a registered one is the fix-it re-add) and then a
// file, import a folder.
func kubePositional(ctx addonsdk.Context, home, verb string, index int, prefix string) []protocol.CompleteCandidate {
	switch {
	case index == 0 && (verb == "rm" || verb == "color" || verb == "add"):
		return clusterCandidates(ctx, prefix)
	case index == 0 && verb == "prod":
		return fixedCandidates(prefix, []string{"on", "off"}, map[string]string{
			"on": "turn the production guard on", "off": "turn the production guard off",
		})
	case index == 1 && verb == "prod":
		return clusterCandidates(ctx, prefix)
	case index == 1 && verb == "color":
		return fixedCandidates(prefix, append(slices.Clone(clusterColors), colorNone), map[string]string{
			colorNone: "no color (production stays red)",
		})
	case index == 1 && verb == "add":
		return pathValues(home, prefix, pathFiles, nil)
	case index == 0 && verb == "import":
		return pathValues(home, prefix, pathFolders, nil)
	}
	return nil
}

// fixedCandidates lists the words starting with prefix, each with its
// description from descs.
func fixedCandidates(prefix string, words []string, descs map[string]string) []protocol.CompleteCandidate {
	var out []protocol.CompleteCandidate
	for _, w := range words {
		if strings.HasPrefix(w, prefix) {
			out = append(out, protocol.CompleteCandidate{Value: w, Description: descs[w]})
		}
	}
	return out
}

// addContexts lists the contexts of the file typed as add's second argument,
// for --context: the file is read only when it was typed (words before the
// word under the cursor), never guessed.
func addContexts(home string, spec addonsdk.CommandSpec, words []string, prefix string) []protocol.CompleteCandidate {
	var pos []string
	skip := false
	for _, w := range words[:len(words)-1] {
		switch {
		case skip:
			skip = false
		case w == "--context":
			skip = true
		case strings.HasPrefix(w, "-"):
		default:
			pos = append(pos, w)
		}
	}
	if len(pos) < 2 {
		return nil
	}
	file := expandTilde(pos[1], home)
	if file == "" {
		return nil
	}
	data, err := readKubeconfig(file)
	if err != nil {
		return nil
	}
	k, err := ParseKubeconfig(data)
	if err != nil {
		return nil
	}
	var out []protocol.CompleteCandidate
	for name := range k.Contexts {
		if strings.HasPrefix(name, prefix) {
			desc := ""
			if name == k.CurrentContext {
				desc = "current context"
			}
			out = append(out, protocol.CompleteCandidate{Value: name, Description: desc})
		}
	}
	return out
}

// clusterCandidates lists the registered clusters whose name starts with
// prefix, each described by PROD (for a production cluster) and its context.
// An unreadable registry lists nothing.
func clusterCandidates(ctx addonsdk.Context, prefix string) []protocol.CompleteCandidate {
	if ctx.AddonConfig == "" {
		return nil
	}
	r, err := LoadRegistry(ctx.AddonConfig)
	if err != nil {
		return nil
	}
	var out []protocol.CompleteCandidate
	for _, c := range r.Clusters {
		if !strings.HasPrefix(c.Name, prefix) {
			continue
		}
		desc := "context " + c.Context
		if c.IsProduction() {
			desc = "PROD, " + desc
		}
		out = append(out, protocol.CompleteCandidate{Value: c.Name, Description: desc})
	}
	return out
}

// pathKind is what pathValues lists.
type pathKind int

const (
	pathFiles   pathKind = iota // files and folders
	pathFolders                 // folders only
)

// expandTilde turns a leading "~" or "~/" into home; "~user" forms, and any
// "~" with no home, give "". Other paths are returned as they are.
func expandTilde(p, home string) string {
	switch {
	case p == "~" || strings.HasPrefix(p, "~/"):
		if home == "" {
			return ""
		}
		return home + p[1:]
	case strings.HasPrefix(p, "~"):
		return ""
	}
	return p
}

// pathValues completes a path one folder level at a time, like the shell's
// own file completion: the entries inside the part of typed before its last
// "/" (the working folder when there is none) whose name starts with the rest,
// with typed's folder part kept as the prefix, folders with a trailing "/".
// A "~" stays "~" (it is expanded only to read the folder); "~user" completes
// nothing. Hidden names need a partial name that starts with ".", names with
// a control character are skipped, and at most fileMaxEntries are listed,
// sorted. With exts (file extensions without the dot) only files with one of
// them, and folders, are listed. The user may point at any file they can
// read, so there is no containment.
func pathValues(home, typed string, kind pathKind, exts []string) []protocol.CompleteCandidate {
	if typed == "~" {
		if home == "" {
			return nil
		}
		return []protocol.CompleteCandidate{{Value: "~/"}}
	}
	dirPrefix, partial := "", typed
	if i := strings.LastIndex(typed, "/"); i >= 0 {
		dirPrefix, partial = typed[:i+1], typed[i+1:]
	}
	dir := "."
	if dirPrefix != "" {
		dir = expandTilde(dirPrefix, home)
	} else if strings.HasPrefix(typed, "~") {
		return nil
	}
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []protocol.CompleteCandidate
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, partial) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(partial, ".")) {
			continue
		}
		if hasControl(name) || strings.ContainsAny(name, "\t\n\r") {
			continue
		}
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.IsDir() {
				isDir = true
			}
		}
		switch {
		case isDir:
			out = append(out, protocol.CompleteCandidate{Value: dirPrefix + name + "/"})
		case kind == pathFolders:
		case len(exts) > 0 && !slices.Contains(exts, strings.TrimPrefix(filepath.Ext(name), ".")):
		default:
			out = append(out, protocol.CompleteCandidate{Value: dirPrefix + name})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	if len(out) > fileMaxEntries {
		out = out[:fileMaxEntries]
	}
	return out
}

// tidy keeps the candidates the core would accept: a value that is not empty,
// has no control character and fits the field limit; descriptions are
// sanitised and cut (T-05-51). The answer is sorted by value without repeats
// and cut at the core's limit.
func tidy(ans protocol.CompleteAnswer) protocol.CompleteAnswer {
	out := protocol.CompleteAnswer{NoSpace: ans.NoSpace, Candidates: []protocol.CompleteCandidate{}}
	seen := map[string]bool{}
	for _, c := range ans.Candidates {
		if c.Value == "" || seen[c.Value] || hasControl(c.Value) || strings.ContainsAny(c.Value, "\t\n\r") ||
			utf8.RuneCountInString(c.Value) > protocol.CompleteMaxField {
			continue
		}
		seen[c.Value] = true
		c.Description = matcher.Sanitize(strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(c.Description))
		if utf8.RuneCountInString(c.Description) > protocol.CompleteMaxField {
			c.Description = string([]rune(c.Description)[:protocol.CompleteMaxField])
		}
		out.Candidates = append(out.Candidates, c)
	}
	sort.SliceStable(out.Candidates, func(i, j int) bool { return out.Candidates[i].Value < out.Candidates[j].Value })
	if len(out.Candidates) > protocol.CompleteMaxCandidates {
		out.Candidates = out.Candidates[:protocol.CompleteMaxCandidates]
	}
	if len(out.Candidates) == 0 {
		out.NoSpace = false
	}
	return out
}
