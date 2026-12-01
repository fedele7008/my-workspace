package kubeaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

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
	var head, clusters, tail checkList
	a.coverageChecks(&head)
	a.wrapModeChecks(&head)
	a.registryChecks(&head, &clusters)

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
	l.add("ok", "not guarded: helm, k9s, kubectx, stern and other tools read kubeconfigs directly", "")
	l.add("ok", "not guarded: kuberc defaults and aliases (kubectl 1.34+), bar the retarget check", "")
	l.add("ok", "a pinned context is applied only through the wrapper; helm, k9s and", "")
	l.add("ok", "  scripts see a kubeconfig's own current-context", "")
}

// wrapModeChecks warns when the guarded command is not called kubectl (side by
// side, or renamed): plain kubectl then runs unguarded.
func (a *App) wrapModeChecks(l *checkList) {
	name := a.name("kubectl")
	if name == "kubectl" {
		return
	}
	l.add("warn", fmt.Sprintf("plain kubectl is not guarded; only %s is", name),
		fmt.Sprintf("type %s for cluster work, or guard kubectl itself: set addons.kube.wraps.kubectl.mode: override (my-workspace config edit)", name))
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
	shown := a.shownPath(c.Kubeconfig, 60)
	qname, qpath := shellarg.Quote(c.Name), shellarg.Quote(c.Kubeconfig)
	readd := fmt.Sprintf("%s add %s <new-path>", kube, qname)
	if !c.IsProduction() {
		readd += " (re-adding makes it production again)"
	}
	data, err := readKubeconfig(c.Kubeconfig)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		l.add("error", fmt.Sprintf("cluster %s: its kubeconfig %s is missing", name, shown), readd)
		return
	case err != nil:
		l.add("error", fmt.Sprintf("cluster %s: its kubeconfig %s cannot be read (%s)", name, shown, pathReason(err)),
			"make the file readable, or re-add it: "+readd)
		return
	}
	k, err := ParseKubeconfig(data)
	if err != nil {
		l.add("error", fmt.Sprintf("cluster %s: its kubeconfig %s does not parse", name, shown),
			"repair the file, or re-add it: "+readd)
		return
	}
	server, ok := k.ServerOf(c.Context)
	if !ok {
		l.add("error", fmt.Sprintf("cluster %s: context %s is not in %s; every call counts as unknown (production)", name, clip(c.Context, 40), shown),
			fmt.Sprintf("re-add it with a context the file has: %s add %s %s --context CTX", kube, qname, qpath))
		return
	}
	if c.Server != "" && server != c.Server {
		l.add("warn", fmt.Sprintf("cluster %s: context %s now reaches %s, not %s as when added", name, clip(c.Context, 40), clip(server, 60), clip(c.Server, 60)),
			fmt.Sprintf("check it is still the cluster you meant, then re-add it: %s add %s %s --context %s", kube, qname, qpath, shellarg.Quote(c.Context)))
	}
	if k.CurrentContext == c.Context {
		return
	}
	cur := k.CurrentContext
	if cur == "" {
		cur = "(none)"
	}
	if c.Pinned {
		l.add("ok", fmt.Sprintf("cluster %s is pinned to context %s; its file's own current-context is %s, which helm, k9s and scripts use", name, clip(c.Context, 40), clip(cur, 40)), "")
		return
	}
	l.add("warn", fmt.Sprintf("cluster %s: its kubeconfig now selects context %s, not %s; the guard treats it as an unknown target (production) until it is re-added", name, clip(cur, 40), clip(c.Context, 40)),
		fmt.Sprintf("re-add it: %s add %s %s (or pin the old context with --context %s)", kube, qname, qpath, shellarg.Quote(c.Context)))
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
