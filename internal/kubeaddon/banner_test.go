package kubeaddon

import (
	"strings"
	"testing"
)

// bannerLines is the banner without its leading newline, split into lines.
func bannerLines(t *testing.T, b string) []string {
	t.Helper()
	rest, ok := strings.CutPrefix(b, "\n")
	if !ok {
		t.Fatalf("the banner does not start on a fresh line: %q", b)
	}
	return strings.Split(rest, "\n")
}

func wantBannerLines(t *testing.T, b string, want ...string) {
	t.Helper()
	got := bannerLines(t, b)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("banner lines:\n%q\nwant:\n%q", got, want)
	}
}

// TestConfirmBanner (D-13, D-22, D-26, Pitfall 9, T-05-55): one builder for
// every confirm: the wording, display-only quoting of the arguments, terminal
// controls cleaned from every shown word, no URL credentials, red only when
// color is on.
func TestConfirmBanner(t *testing.T) {
	const server = "https://api.prod-eu.example.test"
	args := []string{"delete", "deployment", "web", "-n", "shop"}

	t.Run("production", func(t *testing.T) {
		wantBannerLines(t, confirmBanner(bannerProduction, "prod-eu", server, args, false),
			"  PRODUCTION  prod-eu  (https://api.prod-eu.example.test)",
			"  kubectl delete deployment web -n shop",
			"",
			"  Type the cluster name to run it, or press Enter to cancel:",
			"  > ")
	})

	t.Run("no server", func(t *testing.T) {
		got := bannerLines(t, confirmBanner(bannerProduction, "prod-eu", "", args, false))
		if got[0] != "  PRODUCTION  prod-eu" {
			t.Errorf("head = %q, want no server part", got[0])
		}
	})

	t.Run("argument with a space is quoted", func(t *testing.T) {
		b := confirmBanner(bannerProduction, "prod-eu", server, []string{"delete", "pod", "my pod", "-l", "app=web;x"}, false)
		if !strings.Contains(b, "  kubectl delete pod 'my pod' -l 'app=web;x'\n") {
			t.Errorf("the command line is not quoted for display:\n%s", b)
		}
	})

	t.Run("url credentials are never shown", func(t *testing.T) {
		b := confirmBanner(bannerProduction, "prod-eu", "https://user:pass@h.example.test:6443/k", args, false)
		for _, secret := range []string{"user", "pass", "@"} {
			if strings.Contains(b, secret) {
				t.Errorf("the banner shows %q:\n%s", secret, b)
			}
		}
		if !strings.Contains(b, "(https://h.example.test:6443/k)") {
			t.Errorf("the banner lacks the server without credentials:\n%s", b)
		}
		b = confirmBanner(bannerUnknown, "ctx", "https://user:pass@h.example.test", args, false)
		if strings.Contains(b, "user") || strings.Contains(b, "pass") {
			t.Errorf("the unknown banner shows credentials:\n%s", b)
		}
	})

	t.Run("control characters are replaced", func(t *testing.T) {
		for _, b := range []string{
			confirmBanner(bannerProduction, "prod\x1b[2J-eu", server+"/\x1b]0;x\a", []string{"delete", "pod", "x\x1b[1A\x1b[2K"}, false),
			confirmBanner(bannerUnknown, "ctx\x1b[31m", server, []string{"delete", "pod\r", "x"}, false, "why\x1b[2J"),
		} {
			for _, c := range []string{"\x1b", "\a", "\r"} {
				if strings.Contains(b, c) {
					t.Errorf("the banner keeps %q:\n%q", c, b)
				}
			}
		}
		b := confirmBanner(bannerProduction, "prod-eu", server, []string{"delete", "pod", "x\x1b[2K"}, false)
		if !strings.Contains(b, "kubectl delete pod <name with unprintable characters>") {
			t.Errorf("an argument that cannot be shown is not marked as such:\n%q", b)
		}
	})

	t.Run("color", func(t *testing.T) {
		on := confirmBanner(bannerProduction, "prod-eu", server, args, true)
		if !strings.Contains(on, "  \x1b[1;31mPRODUCTION\x1b[0m  prod-eu") {
			t.Errorf("color on: PRODUCTION is not red:\n%q", on)
		}
		if strings.Count(on, "\x1b") != 2 {
			t.Errorf("color on: more than the one red span:\n%q", on)
		}
		off := confirmBanner(bannerProduction, "prod-eu", server, args, false)
		if strings.Contains(off, "\x1b") {
			t.Errorf("NO_COLOR: the banner has an ESC byte:\n%q", off)
		}
		unk := confirmBanner(bannerUnknown, "ctx", server, args, true)
		if !strings.Contains(unk, "\x1b[1;31mUNKNOWN TARGET (treated as production)\x1b[0m") {
			t.Errorf("color on: the unknown head is not red:\n%q", unk)
		}
	})

	t.Run("unknown", func(t *testing.T) {
		wantBannerLines(t, confirmBanner(bannerUnknown, "kind-local", server, args, false,
			"the cluster is not in the kube registry"),
			"  UNKNOWN TARGET (treated as production)",
			"  the cluster is not in the kube registry",
			"  context kind-local",
			"  server  https://api.prod-eu.example.test",
			"  kubectl delete deployment web -n shop",
			"",
			"  Type the context name to run it, or press Enter to cancel:",
			"  > ")
		got := bannerLines(t, confirmBanner(bannerUnknown, "kind-local", "", args, false))
		for _, l := range got {
			if strings.HasPrefix(l, "  server") {
				t.Errorf("an unknown banner without a server shows %q", l)
			}
		}
	})

	t.Run("any other kind is unknown", func(t *testing.T) {
		if b := confirmBanner("", "x", "", args, false); !strings.Contains(b, "UNKNOWN TARGET") {
			t.Errorf("an empty kind did not get the unknown banner:\n%s", b)
		}
	})

	t.Run("global switch", func(t *testing.T) {
		wantBannerLines(t, confirmBanner(bannerProduction, "prod-eu", server, nil, false,
			"every terminal will use it (~/.kube/config)"),
			"  PRODUCTION  prod-eu  (https://api.prod-eu.example.test)",
			"  every terminal will use it (~/.kube/config)",
			"",
			"  Type the cluster name to run it, or press Enter to cancel:",
			"  > ")
	})
}

// TestGlobalBannerRedacted (T-05-55): the kc --global confirm goes through the
// same builder, so a server with credentials is shown without them.
func TestGlobalBannerRedacted(t *testing.T) {
	a := &App{Getenv: func(string) string { return "" }}
	b := a.globalBanner(Cluster{Name: "prod-eu", Server: "https://u:fake-pass@api.example.test"})
	if strings.Contains(b, "fake-pass") || strings.Contains(b, "u:") {
		t.Errorf("the global banner shows credentials:\n%s", b)
	}
	if !strings.Contains(b, "every terminal will use it") || !strings.Contains(b, "\x1b[1;31mPRODUCTION\x1b[0m") {
		t.Errorf("the global banner lost its wording or color:\n%q", b)
	}
}

// TestBannerRedactsCredentialFlags (A-IN-02): the command line on the
// terminal (scrollback, a shared screen) never shows the value of --token,
// --password, --username or --client-key, in either form; the argv kubectl
// runs with is not touched.
func TestBannerRedactsCredentialFlags(t *testing.T) {
	args := []string{"--token=fake-token-for-tests", "delete", "pod", "x", "--password", "fake-pass-for-tests",
		"--username=fake-user", "--client_key", "/k/fake.key", "-n", "shop", "--token="}
	keep := append([]string(nil), args...)
	b := confirmBanner(bannerProduction, "prod-eu", "", args, false)
	for _, secret := range []string{"fake-token-for-tests", "fake-pass-for-tests", "fake-user", "/k/fake.key"} {
		if strings.Contains(b, secret) {
			t.Errorf("the banner shows %q:\n%s", secret, b)
		}
	}
	want := "  kubectl '--token=<redacted>' delete pod x --password '<redacted>' '--username=<redacted>' --client_key '<redacted>' -n shop '--token='\n"
	if !strings.Contains(b, want) {
		t.Errorf("the command line is not %q:\n%s", want, b)
	}
	if strings.Join(args, "\x00") != strings.Join(keep, "\x00") {
		t.Errorf("the argv changed: %q", args)
	}
}
