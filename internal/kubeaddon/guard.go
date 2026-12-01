package kubeaddon

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	"my-workspace/internal/matcher"
	"my-workspace/internal/shellarg"
	"my-workspace/internal/ttyio"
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
// registry or an env var says is active, and it fails closed: a panic, an
// unreadable registry or an unresolvable target on a confirm verb ends in a
// refusal, never in running kubectl. It never reads stdin (kubectl apply -f -
// needs it) and has no nested-call bypass. In order:
//
//  1. the arguments are scanned and classified (Scan, Classify); help, Tab
//     completion and --dry-run=client|server run kubectl at once, before any
//     file is read; another read-only call does too unless kube.yaml names its
//     verb path in a policy map (the user tightened it; readOnlyTightened);
//  2. the target is resolved; a registered non-production target runs kubectl;
//  3. on a production or unknown target the verb's action (effectiveAction:
//     the cluster's policy, kube.yaml's global policy, the built-in table)
//     decides: allow runs,
//     warn warns and runs, block refuses, confirm asks for the typed cluster name
//     on /dev/tty; on an unknown target it asks for the context name kubectl
//     would use, and blocks when no such name can be read (D-22).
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
	s := Scan(args)
	path, class := Classify(s)
	if class == ReadOnly && (alwaysReadOnly(s) || !a.readOnlyTightened(path)) {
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
	return a.runKubectl(args)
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
// pair, or nil with the reason it is unknown. For an unknown target, context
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
		fmt.Fprintf(a.Stderr, "%s: warning: kube.yaml cannot be read or is invalid (see: %s ls)\n", a.name("kubectl"), a.name("kube"))
		return target{why: "kube.yaml is unusable, so no cluster is known", blockOnly: true}
	}
	rt := Resolve(s, a.Getenv, a.Home)
	if c, ok := reg.Match(rt); ok {
		server := rt.Server
		if server == "" {
			server = c.Server
		}
		return target{cluster: &c, global: reg.Policy, context: rt.Context, server: server}
	}
	why := rt.Why()
	if why == "" {
		why = "the cluster is not in the kube registry"
	}
	return target{global: reg.Policy, context: rt.Context, server: rt.Server, why: why}
}

// readOnlyTightened reports whether kube.yaml names the read-only verb path in
// its global policy or in a cluster's policy, so the call must be guarded like
// a write. No kube.yaml, one that cannot be read or does not validate, and one
// that does not name the path keep the fast path: a read-only call never fails
// because of the registry, and the environment is not read.
func (a *App) readOnlyTightened(path []string) bool {
	reg, err := LoadRegistry(a.Ctx.AddonConfig)
	return err == nil && reg.tightens(path)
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

// banner is the confirm text written to the terminal (D-13, D-22, D-26). For a
// registered cluster: PRODUCTION (red unless NO_COLOR is set), the cluster name
// and server, and the question for the cluster name. For an unknown target:
// UNKNOWN TARGET (treated as production), why it is unknown, the context and
// server when known, and the question for the context name. Then the kubectl
// command exactly as it will run. Every shown word is cleaned of terminal
// controls, since names and servers come from files (T-05-04, T-05-28).
func (a *App) banner(t target, args []string) string {
	red := func(s string) string {
		if a.Getenv("NO_COLOR") == "" {
			return "\x1b[1;31m" + s + "\x1b[0m"
		}
		return s
	}
	var head, ask string
	if t.cluster != nil {
		head = "  " + red("PRODUCTION") + "  " + matcher.Sanitize(t.cluster.Name)
		if t.server != "" {
			head += "  (" + shownServer(t.server) + ")"
		}
		ask = "Type the cluster name to run it, or press Enter to cancel:"
	} else {
		head = "  " + red("UNKNOWN TARGET (treated as production)") + "\n  " + matcher.Sanitize(t.why) +
			"\n  context " + matcher.Sanitize(t.context)
		if t.server != "" {
			head += "\n  server  " + shownServer(t.server)
		}
		ask = "Type the context name to run it, or press Enter to cancel:"
	}
	words := []string{"kubectl"}
	for _, w := range args {
		words = append(words, shellarg.Quote(matcher.Sanitize(w)))
	}
	return "\n" + head + "\n  " + strings.Join(words, " ") +
		"\n\n  " + ask + "\n  > "
}

// shownServer is a server URL for the banner: cleaned of terminal controls and
// without the user:password@ part, which a kubeconfig may carry (T-05-28).
func shownServer(server string) string {
	s := matcher.Sanitize(server)
	prefix, rest := "", s
	if scheme, r, ok := strings.Cut(s, "://"); ok {
		prefix, rest = scheme+"://", r
	}
	host, path, hasPath := strings.Cut(rest, "/")
	i := strings.LastIndex(host, "@")
	if i < 0 {
		return s
	}
	s = prefix + host[i+1:]
	if hasPath {
		s += "/" + path
	}
	return s
}

// runKubectl replaces the process with real kubectl, the arguments unchanged
// and the environment as it is, so kubectl owns the terminal, the process group,
// stdin and the exit status. When kubectl is not on PATH it says so and returns
// 127; when the exec fails it returns 126.
func (a *App) runKubectl(args []string) int {
	path, err := lookKubectl()
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: kubectl not found on PATH\n", a.name("kubectl"))
		return 127
	}
	fault("before")
	a.launched = true
	if err := execKubectl(path, append([]string{"kubectl"}, args...), os.Environ()); err != nil {
		fmt.Fprintf(a.Stderr, "%s: cannot run kubectl: %v\n", a.name("kubectl"), err)
		return 126
	}
	return 0
}
