package kubeaddon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
//  1. a read-only verb runs kubectl at once, before any file is read;
//  2. the target is resolved; a registered non-production target runs kubectl;
//  3. on a production or unknown target the verb's action decides: allow runs,
//     warn warns and runs, block refuses, confirm asks for the typed cluster name
//     on /dev/tty (an unknown target on a confirm verb is blocked in the tracer;
//     a later plan adds the typed-context confirm of D-22).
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
	verb, readOnly := scanVerb(args)
	if readOnly {
		return a.runKubectl(args)
	}
	t := a.resolveTarget(args)
	fault("resolved")
	action := lookupAction(verb, nil, nil)
	if t.cluster != nil {
		if !t.cluster.IsProduction() {
			return a.runKubectl(args)
		}
		action = lookupAction(verb, t.global, t.cluster.Policy)
	}
	switch action {
	case Allow:
		return a.runKubectl(args)
	case Warn:
		fmt.Fprintf(a.Stderr, "%s: warning: %s on production %s\n", a.name("kubectl"), shownVerb(verb), t.label())
		return a.runKubectl(args)
	case Block:
		fmt.Fprintf(a.Stderr, "%s: blocked: %s is not allowed on production %s\n", a.name("kubectl"), shownVerb(verb), t.label())
		return 1
	}
	if t.cluster == nil {
		// Three lines, so each stays within 80 columns whatever the reason.
		fmt.Fprintf(a.Stderr, "%s: blocked: the target cluster is unknown\n", a.name("kubectl"))
		fmt.Fprintf(a.Stderr, "%s: %s\n", a.name("kubectl"), t.why)
		fmt.Fprintf(a.Stderr, "%s: an unknown target counts as production\n", a.name("kubectl"))
		return 1
	}
	ok, haveTTY := typedName(a.banner(t, args), t.cluster.Name)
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

// scanVerb is the tracer's scan of kubectl's arguments. No arguments is
// read-only (kubectl prints its help), and so is -h or --help as the first
// word. Any other first word that starts with a dash leaves the verb unknown
// (""), the conservative reading of KUBE-05 until Plan 06 skips known global
// flags. Otherwise the verb path is the first word, plus the next one for a
// group word when that one is not a flag.
func scanVerb(args []string) (verb string, readOnly bool) {
	if len(args) == 0 {
		return "", true
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return "", true
	}
	if strings.HasPrefix(first, "-") {
		return "", false
	}
	verb = first
	if groupWords[first] && len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		verb = first + " " + args[1]
	}
	return verb, readOnlyVerbs[verb]
}

// shownVerb is the verb for a message; an unknown one reads "this command".
func shownVerb(verb string) string {
	if verb == "" {
		return "this command"
	}
	return verb
}

// target is the guard's view of what kubectl would talk to: the registered
// cluster whose kubeconfig file (by os.SameFile) and context match the resolved
// pair, or nil with the reason it is unknown.
type target struct {
	cluster *Cluster
	global  map[string]string
	context string
	server  string
	why     string
}

// label is the target for a message: the cluster name, or "an unknown target".
func (t target) label() string {
	if t.cluster == nil {
		return "(unknown target)"
	}
	return matcher.Sanitize(t.cluster.Name)
}

// targetFlags are the flags that change what kubectl talks to. The registry
// cannot vouch for a target they pick, so the tracer counts any of them as an
// unknown target (Plan 09 resolves --kubeconfig and --context).
var targetFlags = []string{"--kubeconfig", "--context", "--cluster", "--server"}

// resolveTarget resolves the target from the arguments, $KUBECONFIG, the
// kubeconfig file and the registry. Anything it cannot pin to exactly one
// registered (file, context) pair is unknown. A registry that cannot be read or
// does not validate is never trusted, not even for its non-production entries:
// it gets a warning line and every target is unknown (fail safe).
func (a *App) resolveTarget(args []string) target {
	unknown := func(why string) target { return target{why: why} }
	reg, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: warning: kube.yaml cannot be read or is invalid (see: %s ls)\n", a.name("kubectl"), a.name("kube"))
		return unknown("kube.yaml is unusable, so no cluster is known")
	}
	for _, w := range args {
		if w == "--" {
			break
		}
		for _, f := range targetFlags {
			if w == f || strings.HasPrefix(w, f+"=") {
				return unknown(f + " is given")
			}
		}
		if strings.HasPrefix(w, "-s") {
			return unknown("-s is given")
		}
	}
	file := ""
	var files []string
	for _, p := range filepath.SplitList(a.Getenv("KUBECONFIG")) {
		if p != "" {
			files = append(files, p)
		}
	}
	switch len(files) {
	case 0:
		file = filepath.Join(a.Home, ".kube", "config")
	case 1:
		file = files[0]
	default:
		return unknown("KUBECONFIG lists several files")
	}
	data, err := readKubeconfig(file)
	if err != nil {
		return unknown("the kubeconfig cannot be read")
	}
	kc, err := ParseKubeconfig(data)
	if err != nil {
		return unknown("the kubeconfig does not parse")
	}
	if kc.CurrentContext == "" {
		return unknown("the kubeconfig has no current context")
	}
	fi, err := os.Stat(file)
	if err != nil {
		return unknown("the kubeconfig cannot be read")
	}
	for i := range reg.Clusters {
		c := &reg.Clusters[i]
		if c.Context != kc.CurrentContext {
			continue
		}
		st, err := os.Stat(c.Kubeconfig)
		if err != nil || !os.SameFile(fi, st) {
			continue
		}
		server := kc.Server(kc.CurrentContext)
		if server == "" {
			server = c.Server
		}
		return target{cluster: c, global: reg.Policy, context: kc.CurrentContext, server: server}
	}
	return unknown("the cluster is not in the kube registry")
}

// banner is the confirm text written to the terminal (D-13, D-26): PRODUCTION
// (red unless NO_COLOR is set), the cluster name and server, the kubectl command
// exactly as it will run, and the question. Every shown word is cleaned of
// terminal controls, since names and servers come from files (T-05-04).
func (a *App) banner(t target, args []string) string {
	prod := "PRODUCTION"
	if a.Getenv("NO_COLOR") == "" {
		prod = "\x1b[1;31mPRODUCTION\x1b[0m"
	}
	head := "  " + prod + "  " + matcher.Sanitize(t.cluster.Name)
	if t.server != "" {
		head += "  (" + matcher.Sanitize(t.server) + ")"
	}
	words := []string{"kubectl"}
	for _, w := range args {
		words = append(words, shellarg.Quote(matcher.Sanitize(w)))
	}
	return "\n" + head + "\n  " + strings.Join(words, " ") +
		"\n\n  Type the cluster name to run it, or press Enter to cancel:\n  > "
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
