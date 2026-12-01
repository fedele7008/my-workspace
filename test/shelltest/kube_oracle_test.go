package shelltest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"my-workspace/internal/kubeaddon"
)

// realKubectl is the pinned real kubectl v1.37.3 (D-31) that every lane image
// carries, off the default session PATH. It is only ever run inside a lane and
// only against the loopback hit server below (the lanes run with no network),
// so it never contacts a real cluster.
const realKubectl = "/opt/mw/fixtures/real/kubectl"

// kubectlRunTimeout bounds one run of the real kubectl.
const kubectlRunTimeout = 10 * time.Second

// hit is one request the hit server saw. Body is the start of the request body
// (a DELETE carries its DeleteOptions, dryRun included, there).
type hit struct{ Method, Path, Query, Body string }

// maxHitBody bounds the part of a request body a hit keeps.
const maxHitBody = 64 << 10

// dryRun reports whether the request asks the server not to persist anything:
// dryRun=All in the query (create, patch, update) or in the DeleteOptions body.
func (h hit) dryRun() bool {
	return strings.Contains(h.Query, "dryRun=All") || strings.Contains(strings.ReplaceAll(h.Body, " ", ""), `"dryRun":["All"]`)
}

// sent reports whether hits hold a request with method and path.
func sent(hits []hit, method, path string) bool {
	return slices.ContainsFunc(hits, func(h hit) bool { return h.Method == method && h.Path == path })
}

func (h hit) String() string {
	if h.Query == "" {
		return h.Method + " " + h.Path
	}
	return h.Method + " " + h.Path + "?" + h.Query
}

// hitServer is the RESEARCH "real-kubectl hit-server oracle": an HTTP server on
// 127.0.0.1 whose URL a kubeconfig names as http://127.0.0.1:PORT/<tag>. It logs
// every request, so the first path segment tells which cluster kubectl really
// contacted. It also answers just enough of the Kubernetes API (legacy
// discovery and pods) for a real delete to send its DELETE request.
type hitServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits []hit
}

func newHitServer(t *testing.T) *hitServer {
	t.Helper()
	hs := &hitServer{}
	hs.srv = httptest.NewServer(http.HandlerFunc(hs.serve))
	t.Cleanup(hs.srv.Close)
	return hs
}

// url is the server URL a kubeconfig or -s names for tag.
func (hs *hitServer) url(tag string) string { return hs.srv.URL + "/" + tag }

// reset forgets every request seen so far.
func (hs *hitServer) reset() {
	hs.mu.Lock()
	hs.hits = nil
	hs.mu.Unlock()
}

// seen returns the requests since the last reset.
func (hs *hitServer) seen() []hit {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	return slices.Clone(hs.hits)
}

// tags lists the distinct first path segments of hits, in order.
func tags(hits []hit) []string {
	var out []string
	for _, h := range hits {
		tag, _ := splitTag(h.Path)
		if !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	return out
}

// splitTag splits "/<tag>/rest" into the tag and "/rest".
func splitTag(p string) (tag, rest string) {
	p = strings.TrimPrefix(p, "/")
	tag, rest, _ = strings.Cut(p, "/")
	return tag, "/" + rest
}

func (hs *hitServer) serve(w http.ResponseWriter, r *http.Request) {
	reqBody, _ := io.ReadAll(io.LimitReader(r.Body, maxHitBody))
	hs.mu.Lock()
	hs.hits = append(hs.hits, hit{r.Method, r.URL.Path, r.URL.RawQuery, string(reqBody)})
	hs.mu.Unlock()
	_, rest := splitTag(r.URL.Path)
	if rest == "/healthz" {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok")
		return
	}
	code, body := fakeAPI(r.Method, rest)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// fakeAPI answers the requests a real `delete pod` makes: legacy discovery
// (application/json, so no aggregated discovery) with pods as the only
// resource, a pod list that is always empty (so a delete's wait ends at once)
// and the pod DELETE. Everything else is 404.
func fakeAPI(method, rest string) (int, any) {
	type obj = map[string]any
	notFound := obj{"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": "NotFound", "code": 404}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	switch {
	case method == http.MethodGet && rest == "/api":
		return 200, obj{"kind": "APIVersions", "versions": []string{"v1"},
			"serverAddressByClientCIDRs": []obj{{"clientCIDR": "0.0.0.0/0", "serverAddress": "127.0.0.1"}}}
	case method == http.MethodGet && rest == "/apis":
		return 200, obj{"kind": "APIGroupList", "apiVersion": "v1", "groups": []obj{}}
	case method == http.MethodGet && rest == "/api/v1":
		return 200, obj{"kind": "APIResourceList", "groupVersion": "v1", "resources": []obj{{
			"name": "pods", "singularName": "pod", "namespaced": true, "kind": "Pod",
			"verbs": []string{"delete", "get", "list", "watch"}, "shortNames": []string{"po"}}}}
	// /api/v1/namespaces/<ns>/pods[/<name>]
	case len(parts) >= 5 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "namespaces" && parts[4] == "pods":
		switch {
		case len(parts) == 5 && method == http.MethodGet:
			return 200, obj{"kind": "PodList", "apiVersion": "v1", "metadata": obj{"resourceVersion": "1"}, "items": []obj{}}
		case len(parts) == 6 && method == http.MethodDelete:
			return 200, obj{"kind": "Pod", "apiVersion": "v1", "metadata": obj{"name": parts[5], "namespace": parts[3]}}
		}
		return 404, notFound
	}
	return 404, notFound
}

// requireRealKubectl fails the test when the lane image has no real kubectl.
func requireRealKubectl(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(realKubectl); err != nil {
		t.Fatalf("the real kubectl fixture is missing from this lane image: %v", err)
	}
}

// kubectlRun is one finished run of the real kubectl.
type kubectlRun struct {
	rc  int
	out string
}

// runRealKubectl runs the real kubectl with argv args in dir, with exactly env
// as its environment and no stdin, bounded by kubectlRunTimeout.
func runRealKubectl(t *testing.T, dir string, env, args []string) kubectlRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), kubectlRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, realKubectl, args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("kubectl %q did not finish within %s\noutput:\n%s", args, kubectlRunTimeout, out)
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		return kubectlRun{0, string(out)}
	case errors.As(err, &ee):
		return kubectlRun{ee.ExitCode(), string(out)}
	}
	t.Fatalf("kubectl %q: %v", args, err)
	return kubectlRun{}
}

// oracleKubeconfig is a kubeconfig whose contexts name clusters on the hit
// server. contexts maps a context name to its cluster, clusters a cluster name
// to its server tag; user, when set, is the user of every context and is
// defined with a fake token (kubectl sends no token over plain http).
func oracleKubeconfig(hs *hitServer, current string, contexts, clusters [][2]string, users ...string) string {
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\n")
	if current != "" {
		b.WriteString("current-context: " + current + "\n")
	}
	b.WriteString("clusters:\n")
	for _, c := range clusters {
		b.WriteString("- name: " + c[0] + "\n  cluster:\n    server: " + hs.url(c[1]) + "\n")
	}
	b.WriteString("contexts:\n")
	for _, c := range contexts {
		b.WriteString("- name: " + c[0] + "\n  context:\n    cluster: " + c[1] + "\n")
		if len(users) > 0 {
			b.WriteString("    user: " + users[0] + "\n")
		}
	}
	if len(users) > 0 {
		b.WriteString("users:\n")
		for _, u := range users {
			b.WriteString("- name: " + u + "\n  user:\n    token: fake-token-for-tests\n")
		}
	}
	return b.String()
}

// resolveWant is what a corpus row expects from kubeaddon.Resolve.
type resolveWant int

const (
	// wantSame: a single-file target the registry could vouch for, whose server
	// is the one kubectl contacted.
	wantSame resolveWant = iota
	// wantMulti: Multi is set and the displayed server is the one kubectl
	// contacted.
	wantMulti
	// wantRetarget: Retarget is set and no server is claimed.
	wantRetarget
	// wantUnknown: Unresolvable or a Problem.
	wantUnknown
)

func (w resolveWant) String() string {
	return [...]string{"same server", "multi with the same server", "retarget", "unresolvable or problem"}[w]
}

// TestKubeResolveOracle (KUBE-04, KUBE-05, D-31, T-05-35): the hand-rolled
// resolver and scanner against the pinned real kubectl, offline. For every row
// of the RESEARCH Pattern 2 precedence corpus (default path, KUBECONFIG lists,
// empty entries, missing and unparsable files, --kubeconfig, --context,
// duplicate names, -s/--server/--cluster, --user/--token, target flags after
// the verb) the real kubectl runs `get --raw /healthz` against the loopback hit
// server, and the server it contacted is compared with kubeaddon.Resolve on the
// same argv, environment and HOME: whenever kubectl contacted a server the
// resolver names that server or flags the call unknown, and whenever kubectl
// contacted nothing the resolver says the target is unresolvable. The scan
// pins from 05-06 are proved the same way with the requests kubectl really
// sends.
func TestKubeResolveOracle(t *testing.T) {
	RequireContainer(t)
	requireRealKubectl(t)
	hs := newHitServer(t)

	h := NewHome(t)
	dir := h.Path("kc")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	kc := func(name string) string { return filepath.Join(dir, name+".yaml") }
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	type ctxs = [][2]string
	a := oracleKubeconfig(hs, "ctx-a", ctxs{{"ctx-a", "cl-a"}}, ctxs{{"cl-a", "a"}}, "u-a", "u-other")
	write(kc("a"), a)
	write(kc("b"), oracleKubeconfig(hs, "ctx-b", ctxs{{"ctx-b", "cl-b"}}, ctxs{{"cl-b", "b"}}))
	write(kc("nocur"), oracleKubeconfig(hs, "", ctxs{{"ctx-n", "cl-n"}}, ctxs{{"cl-n", "n"}}))
	// The same context name (dup) in two files, with different clusters, and
	// the same context and cluster name (dupshared, shared) in both.
	write(kc("dup1"), oracleKubeconfig(hs, "dup", ctxs{{"dup", "dup1-c"}, {"dupshared", "shared"}}, ctxs{{"dup1-c", "d1"}, {"shared", "s1"}}))
	write(kc("dup2"), oracleKubeconfig(hs, "dup", ctxs{{"dup", "dup2-c"}, {"dupshared", "shared"}}, ctxs{{"dup2-c", "d2"}, {"shared", "s2"}}))
	write(kc("ab"), oracleKubeconfig(hs, "ctx-a", ctxs{{"ctx-a", "cl-a"}, {"ctx-b", "cl-b"}}, ctxs{{"cl-a", "a"}, {"cl-b", "b"}}))
	write(kc("bad"), "apiVersion: v1\nkind: Config\ncurrent-context: [unclosed\n")
	// homeA has ~/.kube/config = a; homeNone has no kubeconfig at all.
	homeA := h.Path("home-a")
	write(filepath.Join(homeA, ".kube", "config"), a)
	homeNone := h.Path("home-none")
	if err := os.MkdirAll(homeNone, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := kc("missing")
	list := func(names ...string) string {
		var ps []string
		for _, n := range names {
			ps = append(ps, kc(n))
		}
		return strings.Join(ps, string(os.PathListSeparator))
	}
	raw := []string{"get", "--raw", "/healthz"}
	pre := func(flags ...string) []string { return append(flags, raw...) }

	t.Run("version", func(t *testing.T) {
		r := runRealKubectl(t, homeNone, []string{"HOME=" + homeNone, "PATH=/usr/bin:/bin"}, []string{"version", "--client"})
		if r.rc != 0 || !strings.Contains(r.out, "v1.37.3") {
			t.Fatalf("kubectl version --client rc=%d, want 0 and v1.37.3\noutput:\n%s", r.rc, r.out)
		}
	})

	for _, row := range []struct {
		name string
		args []string
		// kubeconfig is $KUBECONFIG; unset leaves it out of the environment.
		kubeconfig string
		unset      bool
		home       string
		// hit is the server tag kubectl contacts ("" when it contacts nothing),
		// pinned so the corpus is checked against kubectl as well.
		hit  string
		want resolveWant
	}{
		{name: "default ~/.kube/config", args: raw, unset: true, home: homeA, hit: "a", want: wantSame},
		{name: "KUBECONFIG=a:b", args: raw, kubeconfig: list("a", "b"), home: homeA, hit: "a", want: wantMulti},
		{name: "KUBECONFIG=b:a", args: raw, kubeconfig: list("b", "a"), home: homeA, hit: "b", want: wantMulti},
		{name: "KUBECONFIG=nocur:b", args: raw, kubeconfig: list("nocur", "b"), home: homeA, hit: "b", want: wantMulti},
		{name: "KUBECONFIG=missing:b", args: raw, kubeconfig: missing + ":" + kc("b"), home: homeA, hit: "b", want: wantMulti},
		{name: "KUBECONFIG=missing only", args: raw, kubeconfig: missing, home: homeA, hit: "", want: wantUnknown},
		{name: "KUBECONFIG empty", args: raw, kubeconfig: "", home: homeA, hit: "a", want: wantSame},
		{name: "KUBECONFIG=:b::", args: raw, kubeconfig: ":" + kc("b") + "::", home: homeA, hit: "b", want: wantSame},
		{name: "KUBECONFIG=a:bad", args: raw, kubeconfig: list("a", "bad"), home: homeA, hit: "", want: wantUnknown},
		{name: "KUBECONFIG=bad", args: raw, kubeconfig: kc("bad"), home: homeA, hit: "", want: wantUnknown},
		{name: "--kubeconfig=b over KUBECONFIG=a", args: pre("--kubeconfig=" + kc("b")), kubeconfig: kc("a"), home: homeA, hit: "b", want: wantSame},
		{name: "--kubeconfig=a:b is one path", args: pre("--kubeconfig=" + list("a", "b")), unset: true, home: homeA, hit: "", want: wantUnknown},
		{name: "--kubeconfig=missing", args: pre("--kubeconfig=" + missing), unset: true, home: homeA, hit: "", want: wantUnknown},
		{name: "--kubeconfig= empty", args: pre("--kubeconfig="), unset: true, home: homeA, hit: "a", want: wantSame},
		{name: "--kubeconfig= empty keeps KUBECONFIG=b", args: pre("--kubeconfig="), kubeconfig: kc("b"), home: homeA, hit: "b", want: wantSame},
		{name: "--context ctx-b with KUBECONFIG=a:b", args: pre("--context", "ctx-b"), kubeconfig: list("a", "b"), home: homeA, hit: "b", want: wantMulti},
		{name: "--context ctx-b in one file", args: pre("--kubeconfig", kc("ab"), "--context", "ctx-b"), unset: true, home: homeA, hit: "b", want: wantSame},
		{name: "--context=nope", args: pre("--context=nope"), unset: true, home: homeA, hit: "", want: wantUnknown},
		{name: "duplicate context dup1:dup2", args: raw, kubeconfig: list("dup1", "dup2"), home: homeA, hit: "d1", want: wantMulti},
		{name: "duplicate context dup2:dup1", args: raw, kubeconfig: list("dup2", "dup1"), home: homeA, hit: "d2", want: wantMulti},
		{name: "duplicate cluster dup1:dup2", args: pre("--context", "dupshared"), kubeconfig: list("dup1", "dup2"), home: homeA, hit: "s1", want: wantMulti},
		{name: "duplicate cluster dup2:dup1", args: pre("--context", "dupshared"), kubeconfig: list("dup2", "dup1"), home: homeA, hit: "s2", want: wantMulti},
		{name: "--server X", args: pre("--server", hs.url("x")), unset: true, home: homeA, hit: "x", want: wantRetarget},
		{name: "--server=X", args: pre("--server=" + hs.url("x")), unset: true, home: homeA, hit: "x", want: wantRetarget},
		{name: "-s X", args: pre("-s", hs.url("x")), unset: true, home: homeA, hit: "x", want: wantRetarget},
		{name: "-sX", args: pre("-s" + hs.url("x")), unset: true, home: homeA, hit: "x", want: wantRetarget},
		{name: "-s=X", args: pre("-s=" + hs.url("x")), unset: true, home: homeA, hit: "x", want: wantRetarget},
		{name: "--cluster cl-b with context ctx-a", args: pre("--kubeconfig", kc("ab"), "--cluster", "cl-b"), unset: true, home: homeA, hit: "b", want: wantRetarget},
		{name: "--user keeps the server", args: pre("--user", "u-other"), unset: true, home: homeA, hit: "a", want: wantSame},
		{name: "--token keeps the server", args: pre("--token", "fake-token-for-tests"), unset: true, home: homeA, hit: "a", want: wantSame},
		{name: "no config at all", args: raw, unset: true, home: homeNone, hit: "", want: wantUnknown},
		// Target flags after the verb count as much as before it.
		{name: "--kubeconfig after the verb", args: []string{"get", "--kubeconfig", kc("b"), "--raw", "/healthz"}, unset: true, home: homeA, hit: "b", want: wantSame},
		{name: "--context after the verb with KUBECONFIG=a:b", args: append(slices.Clone(raw), "--context", "ctx-b"), kubeconfig: list("a", "b"), home: homeA, hit: "b", want: wantMulti},
		{name: "-s after the verb", args: append(slices.Clone(raw), "-s", hs.url("x")), unset: true, home: homeA, hit: "x", want: wantRetarget},
		{name: "--cluster after the verb", args: []string{"get", "--raw", "/healthz", "--cluster", "cl-b", "--kubeconfig", kc("ab")}, unset: true, home: homeA, hit: "b", want: wantRetarget},
		// 05-06 pin: an emptied --context means the default context to kubectl;
		// the scan cannot vouch for that reading (Ambiguous), so it is unknown.
		{name: "--context=ctx-b --context= uses the default context", args: pre("--context=ctx-b", "--context="), kubeconfig: list("a", "b"), home: homeA, hit: "a", want: wantUnknown},
		// A-IN-06: kubectl de-duplicates the list, and so does the resolver.
		{name: "KUBECONFIG=b:b repeats one file", args: raw, kubeconfig: list("b", "b"), home: homeA, hit: "b", want: wantSame},
		// 05-09 pin: the guard is stricter than kubectl here.
		{name: "KUBECONFIG of separators only", args: raw, kubeconfig: "::", home: homeA, hit: "", want: wantUnknown},
	} {
		t.Run(row.name, func(t *testing.T) {
			env := []string{"HOME=" + row.home, "PATH=/usr/bin:/bin"}
			if !row.unset {
				env = append(env, "KUBECONFIG="+row.kubeconfig)
			}
			hs.reset()
			r := runRealKubectl(t, row.home, env, row.args)
			got := tags(hs.seen())
			if len(got) > 1 {
				t.Fatalf("kubectl %q contacted several servers %v\noutput:\n%s", row.args, got, r.out)
			}
			hitTag := ""
			if len(got) == 1 {
				hitTag = got[0]
			}
			if hitTag != row.hit {
				t.Fatalf("kubectl %q contacted %q, want %q (rc=%d)\noutput:\n%s", row.args, hitTag, row.hit, r.rc, r.out)
			}
			if hitTag != "" && r.rc != 0 {
				t.Errorf("kubectl %q rc=%d after contacting %q, want 0\noutput:\n%s", row.args, r.rc, hitTag, r.out)
			}

			getenv := func(name string) string { return envValue(env, name) }
			tg := kubeaddon.Resolve(kubeaddon.Scan(row.args), getenv, row.home)
			unknown := tg.Unresolvable || tg.Problem != ""
			// The invariant, whatever the row expects.
			switch {
			case hitTag == "" && !unknown:
				t.Errorf("kubectl %q contacted nothing, but the resolver names context %q server %q (why %q)", row.args, tg.Context, tg.Server, tg.Why())
			case hitTag != "" && tg.Server != hs.url(hitTag) && !unknown && !tg.Retarget:
				t.Errorf("kubectl %q contacted %q, but the resolver names server %q and does not flag the call (why %q)", row.args, hs.url(hitTag), tg.Server, tg.Why())
			}
			ok := false
			switch row.want {
			case wantSame:
				ok = !tg.Multi && !tg.Retarget && !unknown && tg.File != "" && tg.Server == hs.url(hitTag)
			case wantMulti:
				ok = tg.Multi && !tg.Retarget && !unknown && tg.Server == hs.url(hitTag)
			case wantRetarget:
				ok = tg.Retarget && tg.Server == ""
			case wantUnknown:
				ok = unknown
			}
			if !ok {
				t.Errorf("kubectl %q: resolver gave file %q context %q server %q multi=%v retarget=%v unresolvable=%v problem %q, want %s",
					row.args, tg.File, tg.Context, tg.Server, tg.Multi, tg.Retarget, tg.Unresolvable, tg.Problem, row.want)
			}
		})
	}

	// The 05-06 scan pins with real requests: what kubectl really sends for
	// argv shapes where a flag's value looks like something else.
	envA := []string{"HOME=" + homeA, "PATH=/usr/bin:/bin"}
	writeMethod := func(m string) bool {
		return m == http.MethodPost || m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
	}
	t.Run("-n -- delete is a real delete", func(t *testing.T) {
		args := []string{"-n", "--", "delete", "pod", "x", "--wait=false"}
		hs.reset()
		r := runRealKubectl(t, homeA, envA, args)
		if !sent(hs.seen(), http.MethodDelete, "/a/api/v1/namespaces/--/pods/x") {
			t.Errorf("kubectl %q sent %v, want DELETE /a/api/v1/namespaces/--/pods/x (rc=%d)\noutput:\n%s", args, hs.seen(), r.rc, r.out)
		}
		if s := kubeaddon.Scan(args); !slices.Equal(s.Verb, []string{"delete"}) || s.NoVerb || s.Help {
			t.Errorf("Scan(%q) = verb %q noverb=%v help=%v, want verb [delete]", args, s.Verb, s.NoVerb, s.Help)
		}
	})
	t.Run("--namespace -h delete is a real delete", func(t *testing.T) {
		args := []string{"--namespace", "-h", "delete", "pod", "x", "--wait=false"}
		hs.reset()
		r := runRealKubectl(t, homeA, envA, args)
		if !sent(hs.seen(), http.MethodDelete, "/a/api/v1/namespaces/-h/pods/x") {
			t.Errorf("kubectl %q sent %v, want DELETE /a/api/v1/namespaces/-h/pods/x (rc=%d)\noutput:\n%s", args, hs.seen(), r.rc, r.out)
		}
		if s := kubeaddon.Scan(args); !slices.Equal(s.Verb, []string{"delete"}) || s.Help {
			t.Errorf("Scan(%q) = verb %q help=%v, want verb [delete] and no help", args, s.Verb, s.Help)
		}
	})
	// A last --dry-run=server is read-only to the guard (D-10): kubectl must
	// then send no write the server would persist. rollout restart has no
	// --dry-run on v1.37.3, so kubectl refuses it and sends nothing at all.
	for _, tc := range []struct {
		name string
		args []string
		// sends: kubectl sends a (dry-run) write; else it sends nothing.
		sends bool
	}{
		{"delete --dry-run=server is a server dry run", []string{"delete", "pod", "x", "--dry-run=server", "--wait=false"}, true},
		{"rollout --dry-run=server restart is refused", []string{"rollout", "--dry-run=server", "restart", "deployment", "web"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hs.reset()
			r := runRealKubectl(t, homeA, envA, tc.args)
			writes := 0
			for _, hh := range hs.seen() {
				if !writeMethod(hh.Method) {
					continue
				}
				writes++
				if !hh.dryRun() {
					t.Errorf("kubectl %q sent the write %s without dryRun All (body %q)", tc.args, hh, hh.Body)
				}
			}
			switch {
			case tc.sends && writes == 0:
				t.Errorf("kubectl %q sent no write request: %v (rc=%d)\noutput:\n%s", tc.args, hs.seen(), r.rc, r.out)
			case !tc.sends && (len(hs.seen()) != 0 || r.rc == 0):
				t.Errorf("kubectl %q rc=%d sent %v, want it refused with nothing sent\noutput:\n%s", tc.args, r.rc, hs.seen(), r.out)
			}
			if s := kubeaddon.Scan(tc.args); s.DryRun != "server" {
				t.Errorf("Scan(%q).DryRun = %q, want server", tc.args, s.DryRun)
			}
		})
	}
}

// TestKubeGuardBlockedSendsNothing (KUBE-04, KUBE-07, D-13, D-31): with the real
// kubectl first on PATH and the registered production cluster's kubeconfig
// pointing at the loopback hit server, a delete the user cancels at the typed
// confirm sends no request at all (also with a namespace flag before the verb),
// a read-only `get --raw /healthz` reaches the server through the guard, and a
// confirmed delete does send its DELETE (so the empty log is not vacuous).
func TestKubeGuardBlockedSendsNothing(t *testing.T) {
	RequireContainer(t)
	if lane := Lane(); lane != "latest" {
		t.Skipf("runs in lane latest only (this is %q)", lane)
	}
	requireRealKubectl(t)
	hs := newHitServer(t)
	h, kc := kubeHome(t, true)
	body, err := os.ReadFile(kc)
	if err != nil {
		t.Fatal(err)
	}
	const fixtureServer = "https://api.prod-eu.example.test"
	if !strings.Contains(string(body), fixtureServer) {
		t.Fatalf("the kubeHome kubeconfig no longer names %s", fixtureServer)
	}
	if err := os.WriteFile(kc, []byte(strings.Replace(string(body), fixtureServer, hs.url("p"), 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Start(t, h, Bash, Interactive, StartOpts{ExtraEnv: []string{
		"PATH=/opt/mw/fixtures/real:/opt/mw/bin:/usr/local/bin:/usr/bin:/bin", "KUBECONFIG=" + kc,
	}})
	if got := s.TypeOf("kubectl"); got != "function" {
		t.Fatalf("type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
	}

	for _, cmdline := range []string{"kubectl delete pod x", "kubectl -n x delete pod y"} {
		hs.reset()
		mark := len(s.Transcript())
		if r := s.RunKeys(cmdline, Key{WaitFor: confirmAsk, Send: "\n"}); r.RC != 1 {
			t.Errorf("cancelled %q rc = %d, want 1\ntranscript:\n%s", cmdline, r.RC, s.Transcript()[mark:])
		}
		if got := hs.seen(); len(got) != 0 {
			t.Errorf("cancelled %q still sent %v to the server\ntranscript:\n%s", cmdline, got, s.Transcript()[mark:])
		}
		for _, want := range []string{"PRODUCTION", "cancelled"} {
			if !strings.Contains(s.Transcript()[mark:], want) {
				t.Errorf("cancelled %q: the terminal lacks %q\ntranscript:\n%s", cmdline, want, s.Transcript()[mark:])
			}
		}
	}

	hs.reset()
	mark := len(s.Transcript())
	if r := s.Run("kubectl get --raw /healthz"); r.RC != 0 {
		t.Errorf("kubectl get --raw /healthz rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
	}
	if got := hs.seen(); len(got) != 1 || got[0].Method != http.MethodGet || got[0].Path != "/p/healthz" {
		t.Errorf("kubectl get --raw /healthz sent %v, want exactly GET /p/healthz\ntranscript:\n%s", got, s.Transcript()[mark:])
	}

	hs.reset()
	mark = len(s.Transcript())
	if r := s.RunKeys("kubectl delete pod x --wait=false", Key{WaitFor: confirmAsk, Send: "prod-eu\n"}); r.RC != 0 {
		t.Errorf("confirmed delete rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
	}
	if got := hs.seen(); !sent(got, http.MethodDelete, "/p/api/v1/namespaces/default/pods/x") {
		t.Errorf("the confirmed delete sent %v, want DELETE /p/api/v1/namespaces/default/pods/x\ntranscript:\n%s", got, s.Transcript()[mark:])
	}
}
