package kubeaddon

import (
	"reflect"
	"strings"
	"testing"
)

// found is a ScanResult that found the verb path words (the first word is also
// the typed verb word).
func found(words ...string) ScanResult {
	return ScanResult{Verb: words, Word: words[0]}
}

// with returns s after f changed it, so a row reads as "verb delete, plus ...".
func with(s ScanResult, f func(*ScanResult)) ScanResult {
	f(&s)
	return s
}

// TestScan (KUBE-05, D-11, D-30, T-05-17, T-05-18): each row is an argv and the
// scan kubectl v1.37.3 would agree with (RESEARCH Pattern 1).
func TestScan(t *testing.T) {
	for _, c := range []struct {
		args []string
		want ScanResult
	}{
		// Global flags before the verb, in every form kubectl accepts.
		{[]string{"-n", "x", "delete", "pod", "y"}, found("delete")},
		{[]string{"--namespace=x", "delete"}, found("delete")},
		{[]string{"--namespace", "x", "delete"}, found("delete")},
		{[]string{"-nx", "delete"}, found("delete")},
		{[]string{"-n=x", "delete"}, found("delete")},
		{[]string{"-v", "0", "get", "pods"}, found("get")},
		{[]string{"-v=0", "get"}, found("get")},
		{[]string{"--v=0", "get"}, found("get")},
		{[]string{"--as", "someone", "--as-group", "g", "delete"}, found("delete")},
		// -v needs a value: "get" is it and no verb is left.
		{[]string{"-v", "get"}, ScanResult{}},
		{[]string{"--namespace"}, ScanResult{}},
		// Booleans never take the next token.
		{[]string{"--insecure-skip-tls-verify", "get"}, found("get")},
		{[]string{"--insecure-skip-tls-verify=false", "get"}, found("get")},
		{[]string{"--insecure-skip-tls-verify=true", "get"}, found("get")},
		{[]string{"--insecure-skip-tls-verify", "false", "get"}, ScanResult{Word: "false"}},
		{[]string{"--insecure-skip-tls-verify=yes", "get"}, ScanResult{UnknownPre: true}},
		// No abbreviations; an unknown flag before the verb ends verb detection.
		{[]string{"--kubeconf=a", "get"}, ScanResult{UnknownPre: true}},
		{[]string{"--dry-run=server", "delete", "pod", "x"}, ScanResult{UnknownPre: true}},
		{[]string{"-x", "delete"}, ScanResult{UnknownPre: true}},
		{[]string{"--help=false", "delete"}, ScanResult{UnknownPre: true}},
		// A lone dash is a word, not a flag.
		{[]string{"-", "get"}, ScanResult{Word: "-"}},
		// Group verbs: the sub-verb follows the group word behind global flags only.
		{[]string{"rollout", "--namespace", "x", "restart", "deploy/y"}, found("rollout", "restart")},
		{[]string{"rollout", "-n", "x", "status"}, found("rollout", "status")},
		// A-WR-04: past a flag the sub-verb is still found the way cobra's
		// stripFlags finds it: --x=v and -abc stand alone, --x and -x take
		// the next word (a flag the group itself does not know), the global
		// booleans take none, and an empty word is skipped.
		{[]string{"rollout", "--timeout", "5s", "restart"}, found("rollout", "restart")},
		{[]string{"rollout", "--to-revision=2", "undo", "deploy/x"}, found("rollout", "undo")},
		{[]string{"rollout", "--to-revision", "2", "undo", "deploy/x"}, found("rollout", "undo")},
		{[]string{"rollout", "-Rq", "undo"}, found("rollout", "undo")},
		{[]string{"rollout", "--insecure-skip-tls-verify", "undo"}, found("rollout", "undo")},
		{[]string{"rollout", "--watch", "undo", "deploy/x"}, found("rollout")},
		{[]string{"rollout", "-q", "undo"}, found("rollout")},
		{[]string{"rollout", "", "undo"}, found("rollout", "undo")},
		{[]string{"", "delete", "pod", "x"}, found("delete")},
		// cobra's aliases of a sub-verb name the sub-verb.
		{[]string{"create", "deploy", "web", "--image=x"}, found("create", "deployment")},
		{[]string{"top", "po"}, found("top", "pod")},
		{[]string{"set", "sa", "deploy/x", "default"}, found("set", "serviceaccount")},
		{[]string{"config", "use", "prod"}, found("config", "use-context")},
		// apply and create have flags of their own the scan does not know: one
		// may be a boolean, so a sub-verb word after it is unsure.
		{[]string{"apply", "--server-side", "edit-last-applied", "deploy/x"}, with(found("apply"), func(s *ScanResult) { s.SubUnsure = true })},
		{[]string{"create", "--save-config", "deploy", "web"}, with(found("create"), func(s *ScanResult) { s.SubUnsure = true })},
		{[]string{"apply", "--server-side", "-f", "x.yaml"}, found("apply")},
		{[]string{"apply", "-f", "x.yaml", "view-last-applied"}, found("apply", "view-last-applied")},
		{[]string{"apply", "-R", "set-last-applied", "-f", "x"}, found("apply", "set-last-applied")},
		// A -- that may be a value hides where the sub-verb search goes on.
		{[]string{"rollout", "--foo", "--", "undo"}, with(found("rollout"), func(s *ScanResult) { s.SubUnsure = true })},
		{[]string{"rollout", "frobnicate"}, found("rollout")},
		{[]string{"apply", "set-last-applied", "-f", "x"}, found("apply", "set-last-applied")},
		{[]string{"apply", "-f", "x"}, found("apply")},
		{[]string{"certificate", "deny", "csr1"}, found("certificate", "deny")},
		{[]string{"config", "frobnicate"}, found("config")},
		{[]string{"config", "use-context", "b"}, found("config", "use-context")},
		{[]string{"create", "deployment", "web"}, found("create", "deployment")},
		{[]string{"top", "pod"}, found("top", "pod")},
		{[]string{"completion", "bash"}, found("completion", "bash")},
		// Target flags over the whole argv up to --, last one wins, empty ignored.
		{[]string{"get", "--kubeconfig", "/b.yaml", "--raw", "/healthz"}, with(found("get"), func(s *ScanResult) { s.Kubeconfig, s.DryRunBypass = "/b.yaml", true })},
		{[]string{"--kubeconfig=a", "--kubeconfig=b", "get"}, with(found("get"), func(s *ScanResult) { s.Kubeconfig = "b" })},
		{[]string{"--context=a", "--context", "b", "get"}, with(found("get"), func(s *ScanResult) { s.Context = "b" })},
		{[]string{"--kubeconfig=", "get"}, found("get")},
		{[]string{"--context=", "get"}, found("get")},
		// pflag keeps the last value, so an empty one after a set one is the
		// default again; the scan cannot vouch for either reading (fail safe).
		{[]string{"--context=a", "--context=", "get"}, with(found("get"), func(s *ScanResult) { s.Ambiguous = true })},
		{[]string{"--kubeconfig=a", "--kubeconfig=", "get"}, with(found("get"), func(s *ScanResult) { s.Ambiguous = true })},
		{[]string{"--kuberc", "/k", "get"}, with(found("get"), func(s *ScanResult) { s.Kuberc = "/k" })},
		// A-WR-05: the kuberc path is read the way kubectl reads it (before
		// any flag parsing): the first --kuberc word takes the next word, or
		// the first word holding --kuberc= gives the text between its first
		// and second =, all before the first --.
		{[]string{"--kuberc=/a", "get", "--kuberc=/b"}, with(found("get"), func(s *ScanResult) { s.Kuberc = "/a" })},
		{[]string{"--kuberc=/cfg/a=b.yaml", "get"}, with(found("get"), func(s *ScanResult) { s.Kuberc = "/cfg/a" })},
		{[]string{"--kuberc=/a", "--kuberc=", "get"}, with(found("get"), func(s *ScanResult) { s.Kuberc = "/a" })},
		{[]string{"get", "-l", "--kuberc=/x", "pods"}, with(found("get"), func(s *ScanResult) { s.Kuberc = "/x" })},
		{[]string{"get", "--namespace", "--kuberc", "/x"}, with(found("get"), func(s *ScanResult) { s.Kuberc = "/x" })},
		{[]string{"-n", "--", "--kuberc=/x", "delete"}, found("delete")},
		{[]string{"--kuberc"}, ScanResult{}},
		{[]string{"-s", "https://x", "get"}, with(found("get"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"-shttps://x", "get"}, with(found("get"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"-s=https://x", "get"}, with(found("get"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"--server=https://x", "get"}, with(found("get"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"--cluster", "c", "get"}, with(found("get"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"delete", "pod", "x", "--cluster=c"}, with(found("delete"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"--server=", "get"}, found("get")},
		{[]string{"--user", "u", "--token", "fake-token-for-tests", "get"}, found("get")},
		// A value-taking global swallows the next token, whatever it looks like.
		{[]string{"--namespace", "--context=x", "delete"}, found("delete")},
		{[]string{"-n", "--", "delete", "pod", "x"}, found("delete")},
		{[]string{"--namespace", "-h", "delete", "pod", "x"}, found("delete")},
		{[]string{"delete", "pod", "x", "-n", "--dry-run=server"}, found("delete")},
		// Stop at the first --.
		{[]string{"exec", "pod", "--", "kubectl", "--context=evil", "get"}, found("exec")},
		{[]string{"exec", "pod", "--", "sh", "-h"}, found("exec")},
		{[]string{"-n", "x", "--", "get"}, ScanResult{NoVerb: true}},
		{[]string{"--", "delete"}, ScanResult{NoVerb: true}},
		// A target flag right after an unknown flag may be that flag's value.
		{[]string{"get", "-l", "--context=x", "pods"}, with(found("get"), func(s *ScanResult) { s.Context, s.Ambiguous = "x", true })},
		{[]string{"get", "-l=app", "--context=x", "pods"}, with(found("get"), func(s *ScanResult) { s.Context = "x" })},
		{[]string{"delete", "--selector", "-sx"}, with(found("delete"), func(s *ScanResult) { s.Retarget, s.Ambiguous = true, true })},
		// A -- right after an unknown flag may be its value: target flags after
		// it are then ambiguous, anything else after it is ignored.
		{[]string{"exec", "pod", "-it", "--", "kubectl", "--context=evil"}, with(found("exec"), func(s *ScanResult) { s.Ambiguous = true })},
		{[]string{"exec", "pod", "-it", "--", "bash", "-h"}, found("exec")},
		// A-CR-02: pflag reads a single-dash group letter by letter; booleans
		// go on, a value letter takes the rest (or the next word), and -s is
		// the --server shorthand wherever the group reaches it.
		{[]string{"exec", "-its", "https://prod.example", "web-0", "--", "sh"}, with(found("exec"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"exec", "-is=https://prod.example", "web-0"}, with(found("exec"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"exec", "-ishttps://prod.example", "web-0"}, with(found("exec"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"delete", "-As", "https://prod.example", "pods", "--all"}, with(found("delete"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"logs", "-fs", "https://prod.example", "web"}, with(found("logs"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"get", "-hs", "https://prod.example"}, with(found("get"), func(s *ScanResult) { s.Retarget = true })},
		{[]string{"-is", "https://prod.example", "delete", "pod", "x"}, ScanResult{UnknownPre: true, Retarget: true}},
		{[]string{"get", "-l", "-is", "https://prod.example"}, with(found("get"), func(s *ScanResult) { s.Retarget, s.Ambiguous = true, true })},
		// A value letter takes the rest of the group: no -s in it.
		{[]string{"get", "pods", "-ojsonpath={.items[*].status}"}, found("get")},
		{[]string{"apply", "-fservices.yaml"}, found("apply")},
		{[]string{"delete", "-Als", "pods"}, found("delete")},
		{[]string{"proxy", "-ws", "-p", "8001"}, found("proxy")},
		// A letter the scan cannot vouch for: an s after it may be -s.
		{[]string{"exec", "-iXs", "https://prod.example", "web-0"}, with(found("exec"), func(s *ScanResult) { s.Ambiguous = true })},
		{[]string{"myplugin", "-fs", "https://prod.example"}, ScanResult{Word: "myplugin", Ambiguous: true}},
		// Plugins and kuberc aliases are not in the verb tree.
		{[]string{"myplugin", "arg"}, ScanResult{Word: "myplugin"}},
		{[]string{"-n", "x", "myplugin"}, ScanResult{Word: "myplugin"}},
		// Tab completion.
		{[]string{"__complete", "get", "po"}, ScanResult{Word: "__complete", Complete: true}},
		{[]string{"__completeNoDesc", ""}, ScanResult{Word: "__completeNoDesc", Complete: true}},
		// Help: bare kubectl prints it too.
		{nil, ScanResult{Help: true}},
		{[]string{"delete", "pod", "x", "-h"}, with(found("delete"), func(s *ScanResult) { s.Help = true })},
		{[]string{"--help"}, ScanResult{Help: true}},
		{[]string{"-h", "delete"}, with(found("delete"), func(s *ScanResult) { s.Help = true })},
		{[]string{"delete", "pod", "-l", "-h"}, found("delete")},
		{[]string{"delete", "pod", "--help=true"}, found("delete")},
		// --dry-run: per verb, value only with =, the last one decides.
		{[]string{"delete", "pod", "x", "--dry-run=server", "--dry-run"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "bare" })},
		{[]string{"delete", "pod", "x", "--dry-run=client"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "client" })},
		{[]string{"delete", "pod", "x", "--dry-run", "--dry-run=server"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "server" })},
		{[]string{"delete", "--dry-run", "client", "pod", "x"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "bare" })},
		{[]string{"delete", "pod", "x", "--dry-run=none"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "none" })},
		{[]string{"apply", "-f", "x", "--field-manager", "--dry-run=server"}, with(found("apply"), func(s *ScanResult) { s.DryRun = "ambiguous" })},
		{[]string{"apply", "--field-manager", "--dry-run=client", "--dry-run=server"}, with(found("apply"), func(s *ScanResult) { s.DryRun = "server" })},
		// A-CR-01: --raw and --edit make kubectl ignore --dry-run; any form of
		// either, wherever it stands before the first --, is recorded.
		{[]string{"delete", "--raw", "/api/v1/namespaces/prod", "--dry-run=server"}, with(found("delete"), func(s *ScanResult) { s.DryRun, s.DryRunBypass = "server", true })},
		{[]string{"replace", "--raw=/api/v1/x", "-f", "p.json", "--dry-run=server"}, with(found("replace"), func(s *ScanResult) { s.DryRun, s.DryRunBypass = "server", true })},
		{[]string{"create", "--edit", "-f", "x.yaml", "--dry-run=client"}, with(found("create"), func(s *ScanResult) { s.DryRun, s.DryRunBypass = "client", true })},
		{[]string{"create", "-f", "x.yaml", "--edit=true", "--dry-run=client"}, with(found("create"), func(s *ScanResult) { s.DryRun, s.DryRunBypass = "client", true })},
		{[]string{"create", "-f", "x.yaml", "--edit=false", "--dry-run=client"}, with(found("create"), func(s *ScanResult) { s.DryRun = "client" })},
		{[]string{"delete", "pod", "x", "-l", "--raw", "--dry-run=server"}, with(found("delete"), func(s *ScanResult) { s.DryRun, s.DryRunBypass = "ambiguous", true })},
		// kubectl reads an underscore in a flag name as a dash.
		{[]string{"delete", "pod", "x", "--dry_run=server"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "server" })},
		{[]string{"delete", "pod", "x", "--dry-run=server", "--dry_run=none"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "none" })},
		{[]string{"--as_group", "g", "delete", "pod", "x"}, found("delete")},
		// After a -- that may be a value, a --dry-run, --raw or --edit may be real.
		{[]string{"delete", "--dry-run=server", "pod", "-l", "--", "--dry-run=none"}, with(found("delete"), func(s *ScanResult) { s.DryRun = "ambiguous" })},
		{[]string{"delete", "--dry-run=server", "pod", "-l", "--", "--raw", "/x"}, with(found("delete"), func(s *ScanResult) { s.DryRun, s.DryRunBypass = "server", true })},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			if got := Scan(c.args); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Scan(%q)\n got %+v\nwant %+v", c.args, got, c.want)
			}
		})
	}
}

// TestScanEveryGlobalFlag: every generated global flag is skipped before the
// verb in each form it accepts, so the verb is still found behind it.
func TestScanEveryGlobalFlag(t *testing.T) {
	for _, f := range kubectlGlobalFlags {
		forms := [][]string{{f.Long + "=false"}, {f.Long}}
		if f.TakesValue {
			forms = [][]string{{f.Long + "=v"}, {f.Long, "v"}}
			if f.Short != "" {
				forms = append(forms, []string{f.Short + "v"}, []string{f.Short + "=v"}, []string{f.Short, "v"})
			}
		}
		for _, form := range forms {
			args := append(append([]string{}, form...), "delete", "pod", "x")
			if got := Scan(args); len(got.Verb) != 1 || got.Verb[0] != "delete" || got.UnknownPre {
				t.Errorf("Scan(%q) = %+v, want verb delete", args, got)
			}
		}
	}
}

// TestShortKindGlobals (A-CR-02): every global shorthand takes a value, for
// every verb, so a group that reaches -n, -s or -v ends there.
func TestShortKindGlobals(t *testing.T) {
	for _, f := range kubectlGlobalFlags {
		if f.Short == "" {
			continue
		}
		for _, verb := range append([]string{""}, kubectlVerbs...) {
			if got := shortKind(verb, f.Short[1]); got != shortValue || !f.TakesValue {
				t.Errorf("shortKind(%q, %q) = %d (flag takes a value: %v), want a value letter", verb, f.Short, got, f.TakesValue)
			}
		}
	}
}
