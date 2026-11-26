package rb

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests drive test/rb/stack.sh with a stub in place of docker (RB_DOCKER), so no
// Docker daemon is involved and nothing real can be removed. The stub appends every
// argument list to a log file and answers `ps -aq` from the environment.

const stubDocker = `#!/bin/sh
echo "docker $*" >> "$STUB_LOG"
case "$1" in
  compose)
    echo "env RB_PUB_NET=${RB_PUB_NET:-} RB_NET=${RB_NET:-}" >> "$STUB_LOG"
    case " $* " in
      *" up "*) [ -z "${STUB_UP_FAIL:-}" ] || exit 1 ;;
    esac
    exit 0
    ;;
  ps)
    [ -z "${STUB_PS_FAIL:-}" ] || exit 1
    case "$*" in
      *-aq*)
        case "$*" in
          *label=dev.my-workspace.project=my-workspace*) printf '%b' "${STUB_PS_OURS:-}" ;;
          *) printf '%b' "${STUB_PS_ALL:-}" ;;
        esac
        ;;
    esac
    exit 0
    ;;
  image)
    case "$2" in
      inspect) [ "${STUB_IMAGES:-}" = present ]; exit $? ;;
      *) exit 0 ;;
    esac
    ;;
  network)
    case "$2" in
      inspect)
        case "$*" in
          *.Internal*) echo true ;;
          *"index .Labels"*) echo my-workspace ;;
        esac
        ;;
    esac
    exit 0
    ;;
esac
exit 0
`

// runStack runs `sh test/rb/stack.sh VERB` with the stub and the given extra environment.
// It returns the combined output, the stub's log and the exit error.
func runStack(t *testing.T, verb string, extra ...string) (out, log string, err error) {
	t.Helper()
	dir := t.TempDir()
	stub := filepath.Join(dir, "stubdocker")
	if werr := os.WriteFile(stub, []byte(stubDocker), 0o755); werr != nil {
		t.Fatal(werr)
	}
	logPath := filepath.Join(dir, "log")
	cmd := exec.Command("sh", "test/rb/stack.sh", verb)
	cmd.Dir = "../.."
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"RB_DOCKER=" + stub,
		"RB_LABEL=dev.my-workspace.project=my-workspace",
		"STUB_LOG=" + logPath,
	}, extra...)
	b, err := cmd.CombinedOutput()
	l, _ := os.ReadFile(logPath)
	return string(b), string(l), err
}

// CR-01: the compose project and the public network name never come from the caller's
// environment, so an inherited RB_PROJECT cannot steer `down -v --remove-orphans`.
func TestStackIgnoresInheritedProjectNames(t *testing.T) {
	out, log, err := runStack(t, "clean", "RB_PROJECT=zzproj", "RB_PUB_NET=zzpub")
	if err != nil {
		t.Fatalf("clean failed: %v\n%s", err, out)
	}
	if !strings.Contains(log, "docker compose -p mw-rb -f") {
		t.Errorf("compose did not run with -p mw-rb:\n%s", log)
	}
	for _, bad := range []string{"zzproj", "zzpub"} {
		if strings.Contains(log, bad) {
			t.Errorf("the inherited value %q reached docker:\n%s", bad, log)
		}
	}
	if !strings.Contains(log, "RB_PUB_NET=mw-rb-pub") {
		t.Errorf("compose did not get RB_PUB_NET=mw-rb-pub:\n%s", log)
	}
}

const projectFilter = "label=com.docker.compose.project=mw-rb"

// CR-01 defence in depth: the removal runs only when every container of the project carries
// this project's label, and fails safe when that cannot be determined.
func TestStackCleanRefusesForeignContainers(t *testing.T) {
	tests := []struct {
		name     string
		env      []string
		wantDown bool
	}{
		{"all containers are ours", []string{"STUB_PS_ALL=c1\\nc2\\n", "STUB_PS_OURS=c1\\nc2\\n"}, true},
		{"no containers at all", nil, true},
		{"one container is not ours", []string{"STUB_PS_ALL=c1\\nc2\\n", "STUB_PS_OURS=c1\\n"}, false},
		{"none is ours", []string{"STUB_PS_ALL=c1\\n"}, false},
		{"ps cannot be asked", []string{"STUB_PS_FAIL=1"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, log, err := runStack(t, "clean", tc.env...)
			down := strings.Contains(log, " down -v --remove-orphans")
			if down != tc.wantDown {
				t.Errorf("down -v --remove-orphans ran = %v, want %v\n%s\n%s", down, tc.wantDown, out, log)
			}
			if !strings.Contains(log, projectFilter) {
				t.Errorf("the project containers were never listed (%s):\n%s", projectFilter, log)
			}
			if !tc.wantDown {
				if err == nil {
					t.Errorf("clean succeeded although it refused the removal\n%s", out)
				}
				if !strings.Contains(out, "rb-clean: refusing") {
					t.Errorf("no 'rb-clean: refusing' message:\n%s", out)
				}
			}
		})
	}
}

// WR-01: images that are all present locally are not pulled again, so rb-up restarts
// offline; a missing image triggers the pull.
func TestStackPullsOnlyMissingImages(t *testing.T) {
	_, log, _ := runStack(t, "up", "STUB_IMAGES=present", "STUB_UP_FAIL=1")
	if strings.Contains(log, " pull") {
		t.Errorf("compose pull ran although every image is present:\n%s", log)
	}
	if !strings.Contains(log, " up -d") {
		t.Errorf("compose up did not run:\n%s", log)
	}
	_, log, _ = runStack(t, "up", "STUB_UP_FAIL=1")
	if !strings.Contains(log, " pull --quiet") {
		t.Errorf("compose pull did not run although the images are missing:\n%s", log)
	}
}

// nonCommentLines returns the trimmed, non-empty lines of a file under test/rb that do not
// start with #.
func nonCommentLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		lines = append(lines, l)
	}
	return lines
}

// Django's CSRF Origin check compares the browser's Origin (http://127.0.0.1:18088) with the
// request host. nginx's $host drops the port, so every browser login failed with 403. The
// template must forward the Host header as host:port ($http_host).
func TestNginxForwardsHostWithPort(t *testing.T) {
	const path = "nginx_templates/default.conf.template"
	var hostLines, portLines int
	for _, l := range nonCommentLines(t, path) {
		f := strings.Fields(l)
		if len(f) == 3 && f[0] == "proxy_set_header" && f[1] == "Host" {
			if f[2] != "$http_host;" {
				t.Errorf("%s: the Host header is forwarded as %q; Django's CSRF Origin check needs host:port, so it must be $http_host;", path, f[2])
			}
			hostLines++
		}
		if strings.Join(f, " ") == "proxy_set_header X-Forwarded-Port $server_port;" {
			portLines++
		}
	}
	if hostLines != 1 {
		t.Errorf("%s: want exactly one `proxy_set_header Host $http_host;` line (Django's CSRF Origin check needs host:port), found %d Host directives", path, hostLines)
	}
	if portLines != 1 {
		t.Errorf("%s: the `proxy_set_header X-Forwarded-Port $server_port;` line must stay, found %d", path, portLines)
	}
}

// check-stack.sh must run the browser-style login after its restart step, and that login
// check must keep sending what a browser sends, so it cannot quietly pass again while
// browser logins fail.
func TestCheckStackRunsBrowserLogin(t *testing.T) {
	contains := func(lines []string, sub string) bool {
		for _, l := range lines {
			if strings.Contains(l, sub) {
				return true
			}
		}
		return false
	}
	if !contains(nonCommentLines(t, "check-stack.sh"), "sh test/rb/check-login.sh") {
		t.Error("check-stack.sh no longer runs `sh test/rb/check-login.sh` (a browser login after the restart)")
	}
	login := nonCommentLines(t, "check-login.sh")
	for _, want := range []string{"Origin: ", "csrfmiddlewaretoken", "/dashboard/"} {
		if !contains(login, want) {
			t.Errorf("check-login.sh no longer contains %q in a non-comment line", want)
		}
	}
}
