package kubeaddon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/shellarg"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is `my-workspace doctor` for the kube add-on (KUBE-10, D-06, D-21,
// D-23, D-29): it says plainly what the guard cannot see, then every registry,
// file, link and kuberc problem that would make the guard or the prompt
// wrong. It only looks: nothing it finds is changed.

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Lifecycle = append(m.Lifecycle, protocol.LifecycleDoctor)
		h.Doctor = Doctor
	})
}

// doctorAnswerBudget is the JSON size the checks may take, under
// protocol.DoctorAnswerLimit with room for the envelope.
const doctorAnswerBudget = protocol.DoctorAnswerLimit - 4<<10

// Doctor is the add-on's `__doctor` handler (see App.doctor).
func Doctor(ctx addonsdk.Context) ([]protocol.DoctorCheck, error) {
	a, err := newApp(ctx, io.Discard, io.Discard)
	if err != nil {
		return nil, err
	}
	return a.doctor(), nil
}

// Doctor prints a check as "  M MESSAGE" and its fix as "    fix: FIX". Each
// line must fit 80 columns, so the texts are short and the names and paths in
// them are cut: a path in a message to doctorPathW runes (from the left), a
// context or server to doctorNameW. Fixes give paths as ~/... (shellarg.Quote
// keeps the ~ outside the quotes, so the command still pastes).
const (
	doctorPathW = 32
	doctorNameW = 24
)

// checkList collects doctor checks with every value cleaned of terminal
// controls.
type checkList []protocol.DoctorCheck

func (l *checkList) add(status, msg, fix string) {
	*l = append(*l, protocol.DoctorCheck{Status: status, Message: matcher.Sanitize(msg), Fix: matcher.Sanitize(fix)})
}

// doctor is every kube check, in order: what the guard does not cover, the
// wrap mode, kube.yaml and each registered cluster's file and context. The
// per-cluster part is cut so the whole answer stays within
// protocol.DoctorMaxChecks and the answer limit, ending with an
// `... and N more` check that carries the worst status it hides.
func (a *App) doctor() []protocol.DoctorCheck {
	// The one program doctor starts runs while the files are read.
	type probe struct {
		version string
		err     error
	}
	probed := make(chan probe, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), kubectlProbeTimeout)
		defer cancel()
		v, err := kubectlVersion(ctx)
		probed <- probe{v, err}
	}()

	var head, clusters, tail checkList
	a.coverageChecks(&head)
	a.wrapModeChecks(&head)
	reg, regOK := a.registryChecks(&head, &clusters)
	st, stErr := LoadState(a.StateDir)
	a.globalChecks(&tail, reg, st, stErr)
	a.kubercChecks(&tail)
	a.promptIndexChecks(&tail, reg, regOK, st)
	p := <-probed
	a.versionCheck(&tail, p.version, p.err)

	out := append([]protocol.DoctorCheck(nil), head...)
	room := protocol.DoctorMaxChecks - len(head) - len(tail) - 1
	size := checksSize(head) + checksSize(tail)
	for i, c := range clusters {
		cs := checksSize([]protocol.DoctorCheck{c})
		if i >= room || size+cs > doctorAnswerBudget {
			out = append(out, moreCheck(clusters[i:]))
			break
		}
		size += cs
		out = append(out, c)
	}
	return append(out, tail...)
}

// checksSize is the JSON size of cs.
func checksSize(cs []protocol.DoctorCheck) int {
	data, err := json.Marshal(cs)
	if err != nil {
		return doctorAnswerBudget
	}
	return len(data)
}

// moreCheck stands for the checks rest that did not fit: their count and the
// worst of their statuses, so doctor's exit status still tells the truth.
func moreCheck(rest []protocol.DoctorCheck) protocol.DoctorCheck {
	worst := "ok"
	for _, c := range rest {
		switch {
		case c.Status == "error":
			worst = "error"
		case c.Status == "warn" && worst == "ok":
			worst = "warn"
		}
	}
	c := protocol.DoctorCheck{Status: worst, Message: fmt.Sprintf("... and %d more cluster checks not shown", len(rest))}
	if worst != "ok" {
		c.Fix = "fix the ones shown, then run my-workspace doctor again"
	}
	return c
}

// coverageChecks names, one check each, every way kubectl runs without the
// guard (KUBE-10, D-21, D-23, D-29). They are facts, not faults, so each is
// ok: a healthy setup must not fail doctor for them.
func (a *App) coverageChecks(l *checkList) {
	l.add("ok", `not guarded: \kubectl and command kubectl skip the wrapper function`, "")
	l.add("ok", "not guarded: an absolute path such as /usr/bin/kubectl skips the wrapper", "")
	if orig := a.Ctx.OriginalName("kubectl"); orig != "command kubectl" {
		l.add("ok", fmt.Sprintf("not guarded: %s (the escape hatch) runs the real kubectl", orig), "")
	}
	l.add("ok", "not guarded: scripts and non-interactive shells (no wrapper function there)", "")
	l.add("ok", "to guard a script, call: my-workspace run kube kubectl -- ARGS", "")
	l.add("ok", "not guarded: helm, k9s, kubectx, stern and other tools reading a kubeconfig", "")
	l.add("ok", "not guarded: kuberc aliases and defaults (kubectl 1.34+), bar retargets", "")
	l.add("ok", "a pinned context is applied only through the wrapper, never in helm or k9s", "")
	l.add("ok", "tools that write ~/.kube/config write into the global cluster's file", "")
	l.add("ok", "such tools: kubectl config, kind, minikube, aws/gcloud/az get-credentials", "")
}

// The doctor's own view of the files it checks, past the coverage list.

// globalChecks reports what ~/.kube/config is (D-05, D-15): the link to a
// registered cluster, a dangling link, a link to an unregistered file or a
// real file that is not managed (both treated as production), or none.
func (a *App) globalChecks(l *checkList, reg Registry, st State, stErr error) {
	kc := a.name("switch")
	switchFix := fmt.Sprintf("point it at a registered cluster: %s NAME --global", kc)
	if stErr != nil {
		l.add("warn", stateProblem(stErr)+"; the global cluster is unclear",
			fmt.Sprintf("switch again to write it anew: %s NAME --global", kc))
	}
	cfg := globalConfig(a.Home)
	target, isLink, err := globalFile(a.Home)
	switch {
	case err != nil:
		msg := err.Error() + "; treated as production"
		var pe *fs.PathError
		if errors.As(err, &pe) {
			msg = fmt.Sprintf("~/.kube/config cannot be used (%s); treated as production", pe.Err)
		}
		l.add("error", msg, "move it aside, then: "+fmt.Sprintf("%s NAME --global", kc))
		return
	case target == "":
		l.add("ok", "~/.kube/config: none; tools outside a switched terminal have no cluster", "")
		return
	}
	if cs := entriesFor(reg, cfg); len(cs) > 0 {
		cs = pickEntries(cs, st.Global, cfg)
		if isLink {
			a.globalLinkCheck(l, cs, cfg)
		} else {
			l.add("ok", "~/.kube/config is the kubeconfig of cluster "+clusterLabels(cs), "")
		}
		return
	}
	if !isLink {
		l.add("warn", "~/.kube/config is a real file that is not managed (treated as production)",
			fmt.Sprintf("%s add NAME ~/.kube/config --copy, or %s NAME --global (backs it up)", a.name("kube"), kc))
		return
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(cfg), target)
	}
	shown := a.shownPath(target, doctorPathW)
	if _, err := os.Stat(cfg); err != nil {
		l.add("error", fmt.Sprintf("~/.kube/config points at a missing file %s; tools fail", shown), switchFix)
		return
	}
	l.add("warn", fmt.Sprintf("~/.kube/config points at %s (not registered: production)", shown),
		fmt.Sprintf("register it: %s add NAME %s, or %s NAME --global", a.name("kube"), a.pasteable(target), kc))
}

// globalLinkCheck reports ~/.kube/config as the link to the file of the
// entries cs (B-WR-04). Tools that merge into ~/.kube/config (kubectl config,
// kind, minikube, the cloud get-credentials commands) write through the link
// into that file. The link is made fresh by every global switch, so a file
// changed after the link was made is a warning: such a tool may have added
// contexts and credentials to it, or moved its current-context.
func (a *App) globalLinkCheck(l *checkList, cs []Cluster, cfg string) {
	label := clusterLabels(cs)
	li, lerr := os.Lstat(cfg)
	fi, ferr := os.Stat(cfg)
	if lerr != nil || ferr != nil || !fi.ModTime().After(li.ModTime()) {
		l.add("ok", "~/.kube/config points at cluster "+label+"; writes go to its file", "")
		return
	}
	name := shellarg.Quote(cs[0].Name)
	l.add("warn", fmt.Sprintf("~/.kube/config: file of cluster %s changed after the switch", label),
		fmt.Sprintf("check %s; re-add it if needed: %s add %s FILE", a.shownPath(cs[0].Kubeconfig, doctorPathW), a.name("kube"), name))
}

// kubercChecks reports the kuberc kubectl would read (D-29) with the guard's
// own kuberc reading (readKuberc): a default that may change the target, or a
// file that cannot be read, makes every guarded call an unknown target with
// no context to confirm (blocked, A-WR-07); an alias that may change it does
// so for every call whose verb is not built in.
// No kuberc (absent, or KUBERC=off) adds nothing.
func (a *App) kubercChecks(l *checkList) {
	path := kubercPath(ScanResult{}, a.Getenv, a.Home)
	if path == "" {
		return
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return
	}
	shown := a.shownPath(path, doctorPathW)
	f, problem := readKuberc(path)
	switch {
	case problem != "":
		l.add("warn", problem+"; the guard blocks every call it would confirm",
			fmt.Sprintf("edit %s, or turn it off for kubectl with KUBERC=off", shown))
	case f.defaults:
		l.add("warn", fmt.Sprintf("the kuberc %s sets a default context or other target", shown),
			"remove that default; until then the guard blocks what it would confirm")
	case f.aliases:
		l.add("warn", fmt.Sprintf("the kuberc %s has an alias that sets a context or target", shown),
			"remove that flag; alias and plugin calls it would confirm are blocked")
	default:
		l.add("ok", fmt.Sprintf("kuberc %s is in play; no default changes the target", shown), "")
	}
}

// promptIndexChecks compares <state>/kube/prompt.tsv with the picture of
// kube.yaml, state.json and ~/.kube/config it should be (D-27): a hand edit
// of kube.yaml leaves it stale until `kube status` rewrites it. doctor only
// looks, so it says so and never rewrites it.
func (a *App) promptIndexChecks(l *checkList, reg Registry, regOK bool, st State) {
	if a.StateDir == "" {
		return
	}
	if !regOK {
		reg = Registry{}
	}
	want := promptIndexBytes(reg, st, a.Home)
	fix := fmt.Sprintf("run: %s status", a.name("kube"))
	got, err := fsutil.ReadResolved(promptIndexPath(a.StateDir), RegistryMax)
	switch {
	case errors.Is(err, fs.ErrNotExist) && len(want) == 0:
	case errors.Is(err, fs.ErrNotExist):
		l.add("warn", "the prompt index is missing; the prompt shows [k8s:?] for every cluster", fix)
	case err != nil:
		l.add("warn", fmt.Sprintf("the prompt index cannot be read (%s); the prompt shows [k8s:?]", pathReason(err)), fix)
	case !bytes.Equal(got, want):
		l.add("warn", "the prompt index is out of date (kube.yaml or ~/.kube/config hand-edited?)", fix)
	case len(want) > 0:
		l.add("ok", "the prompt index is up to date", "")
	}
}

// kubectlProbeTimeout bounds the version probe. It stays under the core's
// default add-on timeout (2 s), so a hanging kubectl costs one warning, not
// the whole kube section.
var kubectlProbeTimeout = 1500 * time.Millisecond

// kubectlProbeMax caps what is read from the probe's output.
const kubectlProbeMax = 64 << 10

// kubectlVersion runs `kubectl version --client -o json` for the kubectl on
// PATH (exec.LookPath through lookKubectl, never a shell function) under ctx
// and returns its gitVersion. Apart from the completion relay of __complete
// it is the only place the add-on runs kubectl for itself. Nothing kubectl
// printed is ever part of the error. A variable so tests replace it.
var kubectlVersion = func(ctx context.Context) (string, error) {
	path, err := lookKubectl()
	if err != nil {
		return "", errors.New("not on PATH")
	}
	cmd := exec.CommandContext(ctx, path, "version", "--client", "-o", "json")
	out := &capBuf{max: kubectlProbeMax}
	cmd.Stdout = out
	ownGroup(cmd)
	cmd.WaitDelay = 300 * time.Millisecond
	err = cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) || ctx.Err() != nil {
		// Nothing kubectl started (a credential plugin) outlives the probe.
		killGroup(cmd)
	}
	if err != nil {
		var ee *exec.ExitError
		switch {
		case ctx.Err() != nil:
			return "", fmt.Errorf("timed out after %s", kubectlProbeTimeout)
		case errors.As(err, &ee) && ee.ExitCode() >= 0:
			return "", fmt.Errorf("exit status %d", ee.ExitCode())
		case errors.As(err, &ee):
			return "", errors.New("ended by a signal")
		}
		return "", errors.New("cannot be started")
	}
	return parseClientVersion(out.b)
}

// capBuf keeps the first max bytes written to it and drops the rest, without
// ever blocking the writer.
type capBuf struct {
	b   []byte
	max int
}

func (c *capBuf) Write(p []byte) (int, error) {
	if room := c.max - len(c.b); room > 0 {
		c.b = append(c.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// gitVersionPattern is the only shape of version the report repeats.
var gitVersionPattern = regexp.MustCompile(`^v[0-9]{1,3}\.[0-9]{1,4}\.[0-9]{1,4}[0-9A-Za-z.+-]{0,40}$`)

// parseClientVersion is clientVersion.gitVersion of `kubectl version
// --client -o json`, when it has the shape of a version.
func parseClientVersion(data []byte) (string, error) {
	var v struct {
		ClientVersion struct {
			GitVersion string `json:"gitVersion"`
		} `json:"clientVersion"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return "", errors.New("its answer is not JSON")
	}
	if !gitVersionPattern.MatchString(v.ClientVersion.GitVersion) {
		return "", errors.New("its answer has no version")
	}
	return v.ClientVersion.GitVersion, nil
}

// versionCheck reports the kubectl on PATH and its version beside the one the
// guard's verb and flag tables come from (kubectl v1.37.3, kubectlOracleVersion),
// a D-31 UAT input; a probe that fails is a warning.
func (a *App) versionCheck(l *checkList, version string, err error) {
	if err != nil {
		l.add("warn", fmt.Sprintf("kubectl not found or not answering (%s)", err),
			fmt.Sprintf("install kubectl, or check it runs: %s version --client", a.Ctx.OriginalName("kubectl")))
		return
	}
	path, perr := lookKubectl()
	if perr != nil {
		path = "PATH"
	}
	l.add("ok", fmt.Sprintf("kubectl %s at %s; guard tables from %s", version, a.shownPath(path, 28), kubectlOracleVersion), "")
}

// wrapModeChecks warns when the guarded command is not called kubectl (side by
// side, or renamed): plain kubectl then runs unguarded.
func (a *App) wrapModeChecks(l *checkList) {
	name := a.name("kubectl")
	if name == "kubectl" {
		return
	}
	l.add("warn", fmt.Sprintf("plain kubectl is not guarded; only %s is", name),
		"set addons.kube.wraps.kubectl.mode: override (my-workspace config edit)")
}

// maxRegistryProblems caps the kube.yaml problems listed one by one.
const maxRegistryProblems = 20

// registryChecks reports kube.yaml (into head) and each registered cluster
// (into clusters). A kube.yaml that breaks a rule lists its problems with
// their lines; then no cluster is checked, since the guard knows none.
func (a *App) registryChecks(head, clusters *checkList) (Registry, bool) {
	editFix := "my-workspace config edit kube"
	data, err := fsutil.ReadResolved(a.Ctx.AddonConfig, RegistryMax)
	if errors.Is(err, fs.ErrNotExist) {
		head.add("ok", fmt.Sprintf("kube.yaml: no clusters yet (add one: %s add NAME FILE)", a.name("kube")), "")
		return Registry{Schema: registrySchema}, true
	}
	if err != nil {
		head.add("error", fmt.Sprintf("kube.yaml cannot be read (%s); every target counts as production", pathReason(err)), editFix)
		return Registry{}, false
	}
	reg, problems := decodeRegistry(data)
	if len(problems) > 0 {
		for i, p := range problems {
			if i == maxRegistryProblems {
				head.add("error", fmt.Sprintf("... and %d more kube.yaml problems", len(problems)-i), editFix)
				break
			}
			head.add("error", registryError(p).Error(), editFix)
		}
		head.add("warn", "until kube.yaml is fixed every target counts as production", editFix)
		return Registry{}, false
	}
	prod := 0
	for _, c := range reg.Clusters {
		if c.IsProduction() {
			prod++
		}
	}
	head.add("ok", fmt.Sprintf("kube.yaml: %s (%d production)", plural(len(reg.Clusters), "cluster", "clusters"), prod), "")
	for _, c := range reg.Clusters {
		a.clusterChecks(clusters, c)
	}
	return reg, true
}

// clusterChecks reports what is wrong with one registered cluster's file and
// context; a healthy cluster adds nothing.
func (a *App) clusterChecks(l *checkList, c Cluster) {
	kube := a.name("kube")
	name := clip(c.Name, 40)
	shown := a.shownPath(c.Kubeconfig, doctorPathW)
	qname, qpath := shellarg.Quote(c.Name), a.pasteable(c.Kubeconfig)
	ctx := clip(c.Context, doctorNameW)
	readd := fmt.Sprintf("%s add %s <new-path>", kube, qname)
	if !c.IsProduction() {
		readd += " (then production again)"
	}
	if !c.Copied && leadsTo(c.Kubeconfig, globalConfig(a.Home)) {
		// kube add refuses this now (B-CR-01); an older entry names whatever
		// file kc --global links there next.
		fix := fmt.Sprintf("re-add it as a copy: %s add %s ~/.kube/config --copy", kube, qname)
		if _, isLink, _ := globalFile(a.Home); isLink {
			fix = fmt.Sprintf("%s add %s FILE --copy; FILE may be ~/.kube/%s<time>", kube, qname, backupPrefix)
		}
		l.add("warn", fmt.Sprintf("cluster %s uses ~/.kube/config itself, which %s --global replaces", name, a.name("switch")), fix)
	}
	data, err := readKubeconfig(c.Kubeconfig)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		l.add("error", fmt.Sprintf("cluster %s: its kubeconfig %s is missing", name, shown), readd)
		return
	case err != nil:
		l.add("error", fmt.Sprintf("cluster %s: cannot read %s (%s)", name, shown, shortReason(err, c.Kubeconfig)),
			"make it readable, or "+readd)
		return
	}
	k, err := ParseKubeconfig(data)
	if err != nil {
		l.add("error", fmt.Sprintf("cluster %s: its kubeconfig %s does not parse", name, shown),
			"repair it, or "+readd)
		return
	}
	server, ok := k.ServerOf(c.Context)
	if !ok {
		l.add("error", fmt.Sprintf("cluster %s: its file has no context %s; calls count as production", name, ctx),
			fmt.Sprintf("pick a context it has: %s add %s %s --context CTX", kube, qname, qpath))
		return
	}
	if c.Server != "" && server != c.Server {
		l.add("warn", fmt.Sprintf("cluster %s: context %s now reaches %s (changed)", name, ctx, clip(server, 30)),
			fmt.Sprintf("if still right, re-add: %s add %s %s --context %s", kube, qname, qpath, shellarg.Quote(c.Context)))
	}
	if k.CurrentContext == c.Context {
		return
	}
	cur := k.CurrentContext
	if cur == "" {
		cur = "(none)"
	}
	if c.Pinned {
		l.add("ok", fmt.Sprintf("cluster %s is pinned to context %s; helm, k9s, scripts use %s", name, clip(c.Context, 16), clip(cur, 16)), "")
		return
	}
	l.add("warn", fmt.Sprintf("cluster %s: file selects context %s, not %s; treated as production", name, clip(cur, 16), clip(c.Context, 16)),
		fmt.Sprintf("re-add: %s add %s %s (--context %s pins it)", kube, qname, qpath, shellarg.Quote(c.Context)))
}

// pasteable is p as one word to paste into a command: under HOME as ~/...,
// which is shorter and still expands (shellarg.Quote leaves the ~ bare).
func (a *App) pasteable(p string) string {
	return shellarg.Quote(collapseHome(p, a.Home))
}

// stateProblem says shortly why state.json could not be used.
func stateProblem(err error) string {
	var pe *fs.PathError
	switch {
	case errors.As(err, &pe):
		return fmt.Sprintf("state.json cannot be read (%s)", pe.Err)
	case errors.Is(err, errStateNewer):
		return "state.json is from a newer my-workspace"
	}
	return "state.json does not parse"
}

// shortReason is why reading path failed, cut to fit a doctor line: the
// error without the path, which the message already shows.
func shortReason(err error, path string) string {
	s := strings.TrimPrefix(pathReason(err), path+" ")
	return clip(strings.TrimPrefix(s, "is "), 24)
}

// pathReason is why a file operation failed, without the path the caller
// already shows.
func pathReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// plural is "1 cluster" or "3 clusters".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
