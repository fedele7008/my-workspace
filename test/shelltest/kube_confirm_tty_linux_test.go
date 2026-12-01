//go:build linux

package shelltest

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestKubeConfirmTTY (KUBE-07, D-13, D-26, T-05-52..54): the typed-name
// confirm can only be answered by the person at the terminal. In every shell
// the exact cluster name runs kubectl, a trailing space cancels, and Ctrl-C at
// the question cancels with status 1 (not 130), never calls kubectl and leaves
// the terminal usable for the next command. In bash, the cases that need no
// line editor of their own: a pipe on stdin cannot answer; 2>/dev/null cannot
// hide the banner; kubectl apply -f - still gets its stdin byte for byte after
// a confirm; a guard in a background job is blocked at once (no SIGTTIN hang);
// and a guard in a new session with no controlling terminal is blocked.
//
// Keys typed ahead of the banner never answer it (A-WR-03): in bash they sit
// in the terminal's queue while the command starts, exactly where a pasted
// block or a fast typist would put them, and the guard flushes that queue
// before it draws the banner. (zsh's line editor keeps keys typed ahead in
// its own buffer, so they never reach /dev/tty at all.) Every answer is sent
// with RunKeys once the question is on the terminal.
func TestKubeConfirmTTY(t *testing.T) {
	RequireContainer(t)
	const ask = "press Enter to cancel"
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h, kc := kubeHome(t, true)
			logPath := h.Path("fake.log")
			s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath, "KUBECONFIG=" + kc}})
			if got := s.TypeOf("kubectl"); got != "function" {
				t.Fatalf("type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
			}

			// The exact name runs kubectl with the arguments unchanged.
			mark := len(s.Transcript())
			if r := s.RunKeys("kubectl delete pod x", Key{WaitFor: ask, Send: "prod-eu\n"}); r.RC != 0 {
				t.Fatalf("confirmed delete rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if got, want := fakeLog(t, logPath), "kubectl\x00delete\x00pod\x00x\x00\n"; got != want {
				t.Errorf("the confirmed delete reached the fake as %q, want %q", got, want)
			}
			_ = os.Remove(logPath)

			// A trailing space is not the name.
			mark = len(s.Transcript())
			if r := s.RunKeys("kubectl delete pod x", Key{WaitFor: ask, Send: "prod-eu \n"}); r.RC != 1 {
				t.Errorf("delete answered %q: rc = %d, want 1\ntranscript:\n%s", "prod-eu ", r.RC, s.Transcript()[mark:])
			}
			wantNotCalled(t, logPath, "delete answered with a trailing space", s.Transcript()[mark:])

			// Ctrl-C at the question is a cancel: status 1, kubectl not called.
			mark = len(s.Transcript())
			if r := s.RunKeys("kubectl delete pod x", Key{WaitFor: ask, Send: "\x03"}); r.RC != 1 {
				t.Errorf("Ctrl-C at the confirm: rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if !strings.Contains(s.Transcript()[mark:], "cancelled") {
				t.Errorf("Ctrl-C at the confirm did not say cancelled\ntranscript:\n%s", s.Transcript()[mark:])
			}
			wantNotCalled(t, logPath, "Ctrl-C at the confirm", s.Transcript()[mark:])
			// ... and the terminal is still usable.
			mark = len(s.Transcript())
			if r := s.Run("kubectl get pods"); r.RC != 0 {
				t.Fatalf("kubectl get pods after Ctrl-C rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if got, want := fakeLog(t, logPath), "kubectl\x00get\x00pods\x00\n"; got != want {
				t.Errorf("kubectl get pods after Ctrl-C reached the fake as %q, want %q", got, want)
			}
			_ = os.Remove(logPath)

			if sh != Bash {
				return
			}

			// Keys typed ahead in the same burst as the command line are
			// flushed: the name typed ahead does not confirm, the Enter typed
			// at the question cancels.
			mark = len(s.Transcript())
			if r := s.RunTypeAheadKeys("kubectl delete pod x", "prod-eu\n", Key{WaitFor: ask, Send: "\n"}); r.RC != 1 {
				t.Errorf("a name typed ahead answered the confirm: rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			wantNotCalled(t, logPath, "kubectl delete pod x with the name typed ahead", s.Transcript()[mark:])

			// A pipe on stdin cannot answer: the name piped in is ignored and
			// the Enter typed at the terminal cancels.
			mark = len(s.Transcript())
			if r := s.RunKeys("echo prod-eu | kubectl delete pod x", Key{WaitFor: confirmAsk, Send: "\n"}); r.RC != 1 {
				t.Errorf("echo prod-eu | kubectl delete pod x: rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			wantNotCalled(t, logPath, "echo prod-eu | kubectl delete pod x", s.Transcript()[mark:])

			// 2>/dev/null cannot hide the banner: it is on the terminal.
			mark = len(s.Transcript())
			if r := s.RunKeys("kubectl delete pod x 2>/dev/null", Key{WaitFor: confirmAsk, Send: "prod-eu\n"}); r.RC != 0 {
				t.Errorf("kubectl delete pod x 2>/dev/null: rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			for _, want := range []string{"PRODUCTION", "Type the cluster name"} {
				if !strings.Contains(s.Transcript()[mark:], want) {
					t.Errorf("with 2>/dev/null the banner lacks %q\ntranscript:\n%s", want, s.Transcript()[mark:])
				}
			}
			if got, want := fakeLog(t, logPath), "kubectl\x00delete\x00pod\x00x\x00\n"; got != want {
				t.Errorf("the delete with 2>/dev/null reached the fake as %q, want %q", got, want)
			}
			_ = os.Remove(logPath)

			// kubectl apply -f - gets its stdin unchanged after a confirm.
			stdinLog := h.Path("stdin.log")
			mark = len(s.Transcript())
			if r := s.RunKeys("printf 'kind: X\\n' | MW_FAKE_STDIN_LOG='"+stdinLog+"' kubectl apply -f -", Key{WaitFor: confirmAsk, Send: "prod-eu\n"}); r.RC != 0 {
				t.Errorf("printf | kubectl apply -f -: rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if got, err := os.ReadFile(stdinLog); err != nil || string(got) != "kind: X\n" {
				t.Errorf("kubectl apply -f - read %q (%v) on stdin, want %q\ntranscript:\n%s", got, err, "kind: X\n", s.Transcript()[mark:])
			}
			if got, want := fakeLog(t, logPath), "kubectl\x00apply\x00-f\x00-\x00\n"; got != want {
				t.Errorf("the apply reached the fake as %q, want %q", got, want)
			}
			_ = os.Remove(logPath)

			// A guard in a background job is not in the terminal's foreground
			// process group: blocked at once, never stopped by SIGTTIN.
			mark = len(s.Transcript())
			start := time.Now()
			r := s.Run("kubectl delete pod x & wait $!")
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("the background delete took %v, want under 5s", took)
			}
			if r.RC != 1 {
				t.Errorf("kubectl delete pod x & wait $!: rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if !strings.Contains(s.Transcript()[mark:], "blocked") {
				t.Errorf("the background delete did not say blocked\ntranscript:\n%s", s.Transcript()[mark:])
			}
			if strings.Contains(s.Transcript()[mark:], "PRODUCTION") {
				t.Errorf("the background delete drew the banner\ntranscript:\n%s", s.Transcript()[mark:])
			}
			wantNotCalled(t, logPath, "background delete", s.Transcript()[mark:])

			// A new session has no controlling terminal: blocked.
			mark = len(s.Transcript())
			if r := s.Run("setsid -w /opt/mw/bin/my-workspace run kube kubectl -- delete pod x </dev/null"); r.RC != 1 {
				t.Errorf("setsid -w ... delete pod x: rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if !strings.Contains(s.Transcript()[mark:], "blocked") {
				t.Errorf("the delete without a terminal did not say blocked\ntranscript:\n%s", s.Transcript()[mark:])
			}
			wantNotCalled(t, logPath, "setsid delete", s.Transcript()[mark:])
		})
	}
}
