package kubeaddon

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	"my-workspace/internal/matcher"
	"my-workspace/internal/ttyio"
	"my-workspace/pkg/protocol"
)

// The seams the tests replace so they never touch the developer's PATH, never
// replace the test process with a real exec and never open the real terminal.
var (
	// lookKubectl finds real kubectl. exec.LookPath sees PATH files only, so it
	// can never find the shell wrapper function, and it refuses a relative PATH
	// entry (exec.ErrDot).
	lookKubectl = func() (string, error) { return exec.LookPath("kubectl") }
	// execKubectl replaces the process with real kubectl; it returns only on
	// failure.
	execKubectl = syscall.Exec
	// typedName asks for the cluster name on the terminal (D-13, D-26).
	typedName = ttyio.TypedName
)

// guardFault is a test-only hook: when set, guard calls it with "start" before
// it scans the arguments, "resolved" once the target is known, "confirmed"
// after a typed-name confirm and "before" right before the exec, so a test can
// inject a fault at each point. Nil in production.
var guardFault func(phase string)

func fault(phase string) {
	if guardFault != nil {
		guardFault(phase)
	}
}

// guard is the kubectl wrapper (KUBE-05, KUBE-06, KUBE-07). It decides from the
// arguments, the environment and the files at call time, never from what the
// registry or an env var says is active (those only pick the context added for
// a pinned cluster; the decision is taken on the argv with it), and it fails
// closed: a panic, an
// unreadable registry or an unresolvable target on a confirm verb ends in a
// refusal, never in running kubectl. It never reads stdin (kubectl apply -f -
// needs it) and has no nested-call bypass. In order:
//
//  1. the arguments are scanned and classified (Scan, Classify); help, Tab
//     completion and --dry-run=client|server run kubectl at once, before any
//     other file is read (a dry run of delete, create or replace first checks
//     the kuberc for a raw or edit default, A-CR-01);
//  2. when the terminal's cluster is pinned to a context and the user gave no
//     target flag, --context=<ctx> is added in front (contextToInject,
//     injectContext, D-23) and the new argv is scanned and classified again;
//     every later step, the banner and the exec use that argv;
//  3. a read-only call runs kubectl unless kube.yaml names its verb path in a
//     policy map (the user tightened it; readOnlyTightened);
//  4. the target is resolved; a registered non-production target runs kubectl;
//  5. on a production or unknown target the verb's action (effectiveAction:
//     the cluster's policy, kube.yaml's global policy, the built-in table)
//     decides: allow runs,
//     warn warns and runs, block refuses, confirm asks for the typed cluster name
//     on /dev/tty; on an unknown target it asks for the context name kubectl
//     would use, and blocks when no such name can be read (D-22); after the
//     confirm the target is resolved again and a changed one is blocked.
func (a *App) guard(args []string) (code int) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if a.launched {
			fmt.Fprintf(a.Stderr, "%s: internal error after kubectl started\n", a.name("kubectl"))
		} else {
			fmt.Fprintf(a.Stderr, "%s: internal error; refusing to run kubectl\n", a.name("kubectl"))
		}
		code = 1
	}()
	fault("start")
	s := a.scan(args)
	path, class := Classify(s)
	if alwaysReadOnly(s) {
		return a.runKubectl(args)
	}
	if ctx, ok := a.pinnedContext(s, class); ok {
		// D-23: the terminal's pinned cluster picks the context. Everything
		// below decides on the argv that will run, rescanned, never on the
		// env var or state that chose the context.
		args = injectContext(args, ctx)
		s = a.scan(args)
		path, class = Classify(s)
	}
	if class == ReadOnly && !a.readOnlyTightened(path) {
		return a.runKubectl(args)
	}
	verb := shownVerb(strings.Join(path, " "))
	t := a.resolveTarget(s)
	fault("resolved")
	if t.cluster != nil && !t.cluster.IsProduction() {
		return a.runKubectl(args)
	}
	switch effectiveAction(Registry{Policy: t.global}, t.cluster, path, class, s) {
	case Allow:
		return a.runKubectl(args)
	case Warn:
		first := "warning: " + verb + " (policy warn)"
		where := t.label()
		if t.cluster != nil {
			first = "warning: " + verb + " on production (policy warn)"
			where = "production " + where
		}
		a.policyLine("warning: "+verb+" on "+where+" (policy warn)", first, "on "+t.label())
		return a.runKubectl(args)
	case Block:
		a.policyLine("blocked: "+verb+" is blocked on "+t.label()+" by policy",
			"blocked: "+verb+" is blocked by policy", "on "+t.label())
		return 1
	}
	want, why := "", t.why
	switch {
	case t.cluster != nil:
		want = t.cluster.Name
	case t.blockOnly:
	case t.context != "" && !typableContext.MatchString(t.context):
		// A name with a space, a control character or a letter that is hard
		// to type cannot be confirmed reliably (D-22, Pitfall 9).
		why = "the context name cannot be typed safely"
	default:
		want = t.context
	}
	if want == "" {
		// Three lines, so each stays within 80 columns whatever the reason.
		fmt.Fprintf(a.Stderr, "%s: blocked: the target cannot be identified\n", a.name("kubectl"))
		fmt.Fprintf(a.Stderr, "%s: %s\n", a.name("kubectl"), why)
		fmt.Fprintf(a.Stderr, "%s: an unknown target counts as production\n", a.name("kubectl"))
		return 1
	}
	ok, haveTTY := typedName(a.banner(t, args), want)
	fault("confirmed")
	switch {
	case !haveTTY:
		fmt.Fprintf(a.Stderr, "%s: blocked: no terminal to confirm on\n", a.name("kubectl"))
		return 1
	case !ok:
		fmt.Fprintf(a.Stderr, "%s: cancelled\n", a.name("kubectl"))
		return 1
	}
	// A-WR-01: the prompt may have stayed open for minutes, and kubectl
	// resolves its target again when it starts. Resolve it again now: a
	// target that changed meanwhile is not the one the user confirmed.
	if !sameTarget(t, a.resolveTarget(s)) {
		fmt.Fprintf(a.Stderr, "%s: blocked: the target changed while confirming\n", a.name("kubectl"))
		return 1
	}
	return a.runKubectl(args)
}

// sameTarget reports whether two resolutions of one call name the same
// target: the same registered cluster, or both unknown, with the same context
// and server and the same usable registry.
func sameTarget(x, y target) bool {
	if (x.cluster == nil) != (y.cluster == nil) || x.blockOnly != y.blockOnly {
		return false
	}
	if x.cluster != nil && x.cluster.Name != y.cluster.Name {
		return false
	}
	return x.context == y.context && x.server == y.server
}

// scan is Scan with the one file the guard reads before deciding on a dry
// run: a --dry-run=client|server of delete, create or replace is no dry run
// when the kuberc may set raw or edit for it (kubercDefeatsDryRun, A-CR-01).
func (a *App) scan(args []string) ScanResult {
	s := Scan(args)
	if kubercDefeatsDryRun(s, a.Getenv, a.Home) {
		s.DryRunBypass = true
	}
	return s
}

// shownVerb is the verb for a message; an unknown one reads "this command".
func shownVerb(verb string) string {
	if verb == "" {
		return "this command"
	}
	return verb
}

// typableContext is the charset of a context name the user can be asked to
// type for an unknown target (D-22): printable ASCII that survives a terminal
// line read, which covers the usual names, including EKS ARNs and GKE names.
// Anything else blocks.
var typableContext = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@:/-]{0,252}$`)

// target is the guard's view of what kubectl would talk to: the registered
// cluster whose kubeconfig file (by os.SameFile) and context match the resolved
// pair (Registry.MatchReason), or nil with the reason it is unknown. For an unknown target, context
// and server are what Resolve could read, for the banner; context is "" when
// no name can be vouched for (then the command is blocked, D-22). global is
// kube.yaml's global policy, for a registered and an unknown target alike
// (D-12). blockOnly is
// set when the registry itself is unusable: no policy can be read, so an
// unknown confirm verb is blocked rather than confirmed.
type target struct {
	cluster   *Cluster
	global    map[string]string
	context   string
	server    string
	why       string
	blockOnly bool
	// note is a line for the PRODUCTION banner ("" for none): the context of
	// a production entry now reaches another server than kube add recorded.
	note string
}

// label is the target for a message: the cluster name, or "an unknown target".
func (t target) label() string {
	if t.cluster == nil {
		return "an unknown target"
	}
	return matcher.Sanitize(t.cluster.Name)
}

// resolveTarget resolves the target from the scan, the environment, the
// kubeconfig files and the registry (Resolve, then Registry.Match). The
// registry is loaded first: one that cannot be read or does not validate is
// never trusted, not even for its non-production entries: it gets a warning
// line and the target is unknown with nothing to confirm (fail safe).
func (a *App) resolveTarget(s ScanResult) target {
	reg, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		a.registryWarning()
		return target{why: "kube.yaml is unusable, so no cluster is known", blockOnly: true}
	}
	rt := Resolve(s, a.Getenv, a.Home)
	c, ok, matchWhy := reg.MatchReason(rt)
	if ok {
		server, note := rt.Server, ""
		switch {
		case server == "":
			server = c.Server
		case c.Server != "" && server != c.Server:
			note = "note: the server is not the one kube add recorded"
		}
		return target{cluster: &c, global: reg.Policy, context: rt.Context, server: server, note: note}
	}
	why := rt.Why()
	if why == "" {
		why = matchWhy
	}
	if why == "" {
		why = "the cluster is not in the kube registry"
	}
	return target{global: reg.Policy, context: rt.Context, server: rt.Server, why: why}
}

// pinnedContext is contextToInject on the registry and state.json as they are
// now. An unusable kube.yaml or state.json, or a registry with no pinned
// cluster, adds nothing; the environment is only read when some cluster is
// pinned.
func (a *App) pinnedContext(s ScanResult, class Class) (string, bool) {
	reg, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		return "", false
	}
	pinned := false
	for _, c := range reg.Clusters {
		pinned = pinned || c.Pinned
	}
	if !pinned {
		return "", false
	}
	st, err := LoadState(a.StateDir)
	if err != nil {
		st = emptyState()
	}
	return contextToInject(reg, s, class, a.Getenv, a.Home, st)
}

// readOnlyTightened reports whether kube.yaml names the read-only verb path in
// its global policy or in a cluster's policy, so the call must be guarded like
// a write. No kube.yaml, one that cannot be read or does not validate, and one
// that does not name the path keep the fast path: a read-only call never fails
// because of the registry, and the environment is not read. A kube.yaml that
// cannot be used costs the same warning line a guarded call prints (A-IN-05),
// so the user knows a tightened read (get: confirm) is not enforced.
func (a *App) readOnlyTightened(path []string) bool {
	reg, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		a.registryWarning()
		return false
	}
	return reg.tightens(path)
}

// registryWarning is the one line for a kube.yaml that cannot be read or does
// not validate.
func (a *App) registryWarning() {
	fmt.Fprintf(a.Stderr, "%s: warning: kube.yaml cannot be read or is invalid (see: %s ls)\n", a.name("kubectl"), a.name("kube"))
}

// policyLine writes one policy message line on stderr, or, when it would pass
// 80 columns (a long cluster name), the two shorter lines instead.
func (a *App) policyLine(line, first, second string) {
	k := a.name("kubectl")
	if len([]rune(k+": "+line)) <= 80 {
		fmt.Fprintf(a.Stderr, "%s: %s\n", k, line)
		return
	}
	fmt.Fprintf(a.Stderr, "%s: %s\n%s: %s\n", k, first, k, second)
}

// banner is the confirm text for t (D-13, D-22, D-26), built by
// confirmBanner: for a registered cluster the PRODUCTION banner with its name
// and server; for an unknown target the UNKNOWN TARGET banner with why it is
// unknown, the context to type and the server when known. Then the kubectl
// command exactly as it will run. Red unless NO_COLOR is set.
func (a *App) banner(t target, args []string) string {
	color := a.Getenv("NO_COLOR") == ""
	if t.cluster != nil {
		if t.note != "" {
			return confirmBanner(bannerProduction, t.cluster.Name, t.server, args, color, t.note)
		}
		return confirmBanner(bannerProduction, t.cluster.Name, t.server, args, color)
	}
	return confirmBanner(bannerUnknown, t.context, t.server, args, color, t.why)
}

// runContract are the variables core sets for one add-on call (the run
// contract, pkg/protocol) and nothing else needs: kubectl hands its
// environment to exec-credential plugins, $KUBE_EDITOR and kubectl plugins,
// and with MW_DIRECTIVES any of them could append directives core applies to
// the user's shell after kubectl returns (A-WR-06).
var runContract = setOf(
	protocol.EnvProtocol, protocol.EnvCore, protocol.EnvCoreVersion, protocol.EnvAddon,
	protocol.EnvCommandID, protocol.EnvAddonConfig, protocol.EnvDirectives,
	protocol.EnvDirectiveFile, protocol.EnvAddonSettings, protocol.EnvCommandNames,
	protocol.EnvUI, protocol.EnvRequestFD, protocol.EnvResultFD, protocol.EnvBundlePassword,
	protocol.EnvDoctorOnline,
)

// kubectlEnv is env without the run contract, so kubectl gets the user's
// environment as the shell has it: the user's own variables, MW_KUBE_CLUSTER
// and MW_KUBE_PROD (the switch exports them for prompts), and the directory
// overrides (MW_CONFIG_DIR and the like, which a nested my-workspace reads)
// stay; so do the loop guards MW_QUERY_DEPTH and MW_EVENT_DEPTH.
func kubectlEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !runContract[name] {
			out = append(out, kv)
		}
	}
	return out
}

// runKubectl replaces the process with real kubectl, the arguments unchanged
// and the environment as the user has it (kubectlEnv), so kubectl owns the
// terminal, the process group, stdin and the exit status. When kubectl is not on PATH it says so and returns
// 127; when the exec fails it returns 126.
func (a *App) runKubectl(args []string) int {
	path, err := lookKubectl()
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: kubectl not found on PATH\n", a.name("kubectl"))
		return 127
	}
	fault("before")
	a.launched = true
	if err := execKubectl(path, append([]string{"kubectl"}, args...), kubectlEnv(os.Environ())); err != nil {
		fmt.Fprintf(a.Stderr, "%s: cannot run kubectl: %v\n", a.name("kubectl"), err)
		return 126
	}
	return 0
}
