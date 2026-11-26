package rb

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// WR-03: seed-rr.sh (which seeds) and verify-seed.py (which checks) recognise a seeded review
// request by the same stable marker, extra_data.mw_seed, set on the request after it is published, so
// an edited summary or a request posted by hand changes neither the skip rule nor the check.
// A failed lookup stops the seeding instead of creating duplicates. The Review Board API is a
// small fake; SEED_API and SEED_REPOS point the scripts at it.

type fakeRR struct {
	ID        int               `json:"id"`
	Summary   string            `json:"summary"`
	Public    bool              `json:"public"`
	ExtraData map[string]string `json:"extra_data"`
}

type fakeRB struct {
	mu      sync.Mutex
	rrs     map[string][]*fakeRR // by owner
	next    int
	posts   []string // owners that created a review request
	garbage bool     // the listing answers 200 with a body that is not JSON
	byID    map[int]*fakeRR
}

func newFakeRB() *fakeRB {
	return &fakeRB{rrs: map[string][]*fakeRR{}, next: 100, byID: map[int]*fakeRR{}}
}

func (f *fakeRB) add(owner string, rr fakeRR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	rr.ID = f.next
	f.rrs[owner] = append(f.rrs[owner], &rr)
	f.byID[rr.ID] = &rr
}

func (f *fakeRB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, _, _ := r.BasicAuth()
	p := strings.TrimPrefix(r.URL.Path, "/api")
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && p == "/review-requests/":
		if f.garbage {
			fmt.Fprint(w, "<html>not json</html>")
			return
		}
		list := append([]*fakeRR{}, f.rrs[r.URL.Query().Get("from-user")]...) // [] not null when empty
		_ = json.NewEncoder(w).Encode(map[string]any{"review_requests": list, "total_results": len(list)})
	case r.Method == http.MethodPost && p == "/review-requests/":
		f.next++
		rr := &fakeRR{ID: f.next, ExtraData: map[string]string{}}
		f.rrs[user] = append(f.rrs[user], rr)
		f.byID[rr.ID] = rr
		f.posts = append(f.posts, user)
		_ = json.NewEncoder(w).Encode(map[string]any{"review_request": map[string]int{"id": rr.ID}})
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/diffs/"):
		fmt.Fprint(w, "{}")
	case r.Method == http.MethodPut && strings.HasSuffix(p, "/draft/"):
		id, _ := strconv.Atoi(strings.Split(strings.Trim(p, "/"), "/")[1])
		rr := f.byID[id]
		_ = r.ParseForm()
		rr.Summary = r.Form.Get("summary")
		rr.Public = r.Form.Get("public") == "1"
		// Like the real server, a draft's extra_data.* is not copied to the request on publish.
		fmt.Fprint(w, "{}")
	case r.Method == http.MethodPut && strings.Count(strings.Trim(p, "/"), "/") == 1 && strings.HasPrefix(p, "/review-requests/"):
		id, _ := strconv.Atoi(strings.Split(strings.Trim(p, "/"), "/")[1])
		_ = r.ParseForm()
		if v := r.Form.Get("extra_data.mw_seed"); v != "" {
			f.byID[id].ExtraData["mw_seed"] = v
		}
		fmt.Fprint(w, "{}")
	case r.Method == http.MethodGet && (strings.HasPrefix(p, "/users/") || p == "/groups/core/"):
		fmt.Fprint(w, "{}")
	case r.Method == http.MethodGet && p == "/groups/core/users/":
		fmt.Fprint(w, `{"users":[{"username":"dev"},{"username":"alice"}]}`)
	case r.Method == http.MethodGet && p == "/repositories/":
		fmt.Fprint(w, `{"repositories":[{"name":"demo-core"},{"name":"demo-tools"}]}`)
	default:
		http.NotFound(w, r)
	}
}

func seedEnv(t *testing.T, repos string, srv *httptest.Server) []string {
	return append(os.Environ(), "SEED_API="+srv.URL+"/api", "SEED_REPOS="+repos, "SEED_HOME="+t.TempDir())
}

func runSeedRR(t *testing.T, env []string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", "test/rb/seed-rr.sh")
	cmd.Dir = "../.."
	cmd.Env = env
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func runVerify(t *testing.T, env []string) (string, error) {
	t.Helper()
	cmd := exec.Command("python3", "-I", "test/rb/verify-seed.py")
	cmd.Dir = "../.."
	cmd.Env = env
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func seedFixture(t *testing.T) (*fakeRB, *httptest.Server, []string) {
	t.Helper()
	for _, tool := range []string{"git", "curl", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	repos := t.TempDir()
	seedGit(t, repos)
	f := newFakeRB()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv, seedEnv(t, repos, srv)
}

func TestSeedRRSeedsOnceAndSurvivesEdits(t *testing.T) {
	f, _, env := seedFixture(t)
	if out, err := runSeedRR(t, env); err != nil {
		t.Fatalf("first run: %v\n%s", err, out)
	}
	if got := strings.Join(f.posts, ","); got != "dev,alice" {
		t.Fatalf("first run created requests for %q, want dev,alice", got)
	}
	if out, err := runVerify(t, env); err != nil || !strings.Contains(out, "seed ok: dev=") {
		t.Fatalf("verify after the first run: %v\n%s", err, out)
	}

	// A manual-practice step edits both summaries; a rerun must neither duplicate nor fail.
	for _, owner := range []string{"dev", "alice"} {
		f.rrs[owner][0].Summary = "edited by rbt post --update"
	}
	if out, err := runSeedRR(t, env); err != nil {
		t.Fatalf("rerun after an edit: %v\n%s", err, out)
	}
	if len(f.posts) != 2 {
		t.Errorf("rerun after an edit created more requests: %v", f.posts)
	}
	if out, err := runVerify(t, env); err != nil || !strings.Contains(out, "seed ok: dev=") {
		t.Errorf("verify after an edit: %v\n%s", err, out)
	}
}

func TestSeedRRIgnoresRequestsPostedByHand(t *testing.T) {
	f, _, env := seedFixture(t)
	f.add("dev", fakeRR{Summary: "my own draft", Public: true})
	if out, err := runSeedRR(t, env); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if got := strings.Join(f.posts, ","); got != "dev,alice" {
		t.Errorf("created requests for %q, want dev,alice (a hand-posted request is not a seeded one)", got)
	}
	// An unfinished request (created, never published) does not satisfy the check either.
	f2, _, env2 := seedFixture(t)
	f2.add("dev", fakeRR{Summary: "", Public: false})
	f2.add("alice", fakeRR{Summary: "", Public: false})
	if out, err := runVerify(t, env2); err == nil {
		t.Errorf("verify passed with no seeded request:\n%s", out)
	}
}

func TestSeedRRFailedLookupIsFatal(t *testing.T) {
	f, _, env := seedFixture(t)
	f.garbage = true
	out, err := runSeedRR(t, env)
	if err == nil {
		t.Fatalf("seed-rr.sh succeeded although the lookup answered garbage:\n%s", out)
	}
	if len(f.posts) != 0 {
		t.Errorf("requests were created after a failed lookup: %v", f.posts)
	}
}
