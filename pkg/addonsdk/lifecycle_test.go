package addonsdk

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"my-workspace/pkg/protocol"
)

// TestLifecycleNilHandlers: each lifecycle verb without a handler is refused with
// exit 2 and a message naming the verb, and prints nothing on stdout.
func TestLifecycleNilHandlers(t *testing.T) {
	for _, verb := range []string{protocol.VerbExport, protocol.VerbImport, protocol.VerbDoctor} {
		rc, out, errOut := capture(t, func() int {
			return mainArgs([]string{verb}, testManifest, Handlers{Run: noRun}, strings.NewReader(`{}`))
		})
		if rc != 2 || out != "" || !strings.Contains(errOut, "t: "+verb+": not supported") {
			t.Errorf("%s: rc %d out %q err %q, want exit 2 and `t: %s: not supported`", verb, rc, out, errOut, verb)
		}
	}
}

func TestMainExport(t *testing.T) {
	var got protocol.ExportRequest
	h := Handlers{Run: noRun, Export: func(_ Context, req protocol.ExportRequest) (protocol.ExportResult, error) {
		got = req
		return protocol.ExportResult{Summary: "two", Files: []protocol.PayloadFile{{Path: "a", Data: []byte("x")}}}, nil
	}}
	rc, out, errOut := capture(t, func() int {
		return mainArgs([]string{"__export"}, testManifest, h, strings.NewReader(`{"schema":1,"home":"/h"}`))
	})
	if rc != 0 || errOut != "" || !reflect.DeepEqual(got, protocol.ExportRequest{Schema: 1, Home: "/h"}) {
		t.Fatalf("rc %d err %q request %+v", rc, errOut, got)
	}
	want := `{"schema":1,"payload_schema":0,"summary":"two","files":[{"path":"a","data":"eA=="}]}` + "\n"
	if out != want {
		t.Errorf("out %q, want %q", out, want)
	}

	// The extras the user asked for reach the handler (D-31).
	got = protocol.ExportRequest{}
	rc, _, errOut = capture(t, func() int {
		return mainArgs([]string{"__export"}, testManifest, h, strings.NewReader(`{"schema":1,"home":"/h","extras":["rbt-cookies","later"]}`))
	})
	if wantReq := (protocol.ExportRequest{Schema: 1, Home: "/h", Extras: []string{"rbt-cookies", "later"}}); rc != 0 || !reflect.DeepEqual(got, wantReq) {
		t.Errorf("rc %d err %q request %+v, want %+v", rc, errOut, got, wantReq)
	}

	// A handler that returns no files still answers "files":[], never null.
	empty := Handlers{Run: noRun, Export: func(Context, protocol.ExportRequest) (protocol.ExportResult, error) {
		return protocol.ExportResult{}, nil
	}}
	_, out, _ = capture(t, func() int { return mainArgs([]string{"__export"}, testManifest, empty, strings.NewReader(`{}`)) })
	if !strings.Contains(out, `"files":[]`) {
		t.Errorf("out %q, want an empty files array", out)
	}

	big := `{"home":"` + strings.Repeat("a", 64<<10) + `"}`
	got = protocol.ExportRequest{}
	rc, out, _ = capture(t, func() int { return mainArgs([]string{"__export"}, testManifest, h, strings.NewReader(big)) })
	if rc != 2 || out != "" || !reflect.DeepEqual(got, protocol.ExportRequest{}) {
		t.Errorf("64 KiB+1 request: rc %d out %q handler saw %+v, want exit 2, no output, no handler call", rc, out, got)
	}

	rc, out, _ = capture(t, func() int { return mainArgs([]string{"__export"}, testManifest, h, strings.NewReader(`not json`)) })
	if rc != 2 || out != "" {
		t.Errorf("garbage request: rc %d out %q, want exit 2", rc, out)
	}

	failing := Handlers{Run: noRun, Export: func(Context, protocol.ExportRequest) (protocol.ExportResult, error) {
		return protocol.ExportResult{}, errors.New("boom")
	}}
	rc, out, errOut = capture(t, func() int { return mainArgs([]string{"__export"}, testManifest, failing, strings.NewReader(`{}`)) })
	if rc != 1 || out != "" || !strings.Contains(errOut, "boom") {
		t.Errorf("handler error: rc %d out %q err %q", rc, out, errOut)
	}
}

func TestMainDoctor(t *testing.T) {
	h := Handlers{Run: noRun, Doctor: func(Context) ([]protocol.DoctorCheck, error) {
		return []protocol.DoctorCheck{{Status: "ok", Message: "fine"}}, nil
	}}
	rc, out, _ := capture(t, func() int { return mainArgs([]string{"__doctor"}, testManifest, h, nil) })
	if rc != 0 || out != `{"checks":[{"status":"ok","message":"fine"}]}`+"\n" {
		t.Errorf("rc %d out %q", rc, out)
	}
	none := Handlers{Run: noRun, Doctor: func(Context) ([]protocol.DoctorCheck, error) { return nil, nil }}
	_, out, _ = capture(t, func() int { return mainArgs([]string{"__doctor"}, testManifest, none, nil) })
	if out != `{"checks":[]}`+"\n" {
		t.Errorf("no checks: out %q, want an empty array", out)
	}
	failing := Handlers{Run: noRun, Doctor: func(Context) ([]protocol.DoctorCheck, error) { return nil, errors.New("boom") }}
	rc, out, errOut := capture(t, func() int { return mainArgs([]string{"__doctor"}, testManifest, failing, nil) })
	if rc != 1 || out != "" || !strings.Contains(errOut, "boom") {
		t.Errorf("handler error: rc %d out %q err %q", rc, out, errOut)
	}
}

func TestMainImportWithoutDescriptors(t *testing.T) {
	ran := false
	h := Handlers{Run: noRun, Import: func(Context, protocol.ImportRequest) (protocol.ImportResult, error) {
		ran = true
		return protocol.ImportResult{}, nil
	}}
	for _, env := range []struct{ req, res string }{{"", ""}, {"3", ""}, {"", "4"}, {"x", "4"}, {"3", "3"}, {"1", "2"}} {
		t.Setenv(protocol.EnvRequestFD, env.req)
		t.Setenv(protocol.EnvResultFD, env.res)
		rc, out, errOut := capture(t, func() int { return mainArgs([]string{"__import"}, testManifest, h, nil) })
		if rc != 2 || out != "" || !strings.Contains(errOut, "__import must be started by my-workspace import") {
			t.Errorf("fds %q/%q: rc %d out %q err %q, want exit 2 and the start-it-through-the-core message", env.req, env.res, rc, out, errOut)
		}
	}
	if ran {
		t.Error("the handler ran without descriptors")
	}
}

func fdFlags(t *testing.T, fd uintptr, cmd uintptr, arg uintptr) uintptr {
	t.Helper()
	r, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, cmd, arg)
	if errno != 0 {
		t.Fatalf("fcntl(%d, %d): %v", fd, cmd, errno)
	}
	return r
}

// TestMainImportPipes: __import reads its request from the request descriptor,
// writes its result to the result descriptor and closes it, and has marked both
// descriptors close-on-exec by the time the handler runs.
func TestMainImportPipes(t *testing.T) {
	reqR, reqW, _ := os.Pipe()
	resR, resW, _ := os.Pipe()
	defer reqR.Close()
	defer resR.Close()
	// os.Pipe descriptors are close-on-exec already; clear the flag so the test
	// proves the SDK sets it, as it must for a descriptor inherited from the core.
	for _, f := range []*os.File{reqR, resW} {
		fdFlags(t, f.Fd(), syscall.F_SETFD, 0)
	}
	old := openFD
	openFD = func(fd int, name string) *os.File {
		switch fd {
		case 3:
			return reqR
		case 4:
			return resW
		}
		return nil
	}
	defer func() { openFD = old }()
	t.Setenv(protocol.EnvRequestFD, "3")
	t.Setenv(protocol.EnvResultFD, "4")

	want := protocol.ImportRequest{
		Schema: 1, BackupDir: "/bk", Yes: true,
		Files: []protocol.PayloadFile{{Path: "big", Data: []byte(strings.Repeat("z", 300<<10))}}, // larger than a pipe buffer
	}
	body, _ := json.Marshal(want)
	go func() { _, _ = reqW.Write(body); _ = reqW.Close() }()

	var got protocol.ImportRequest
	var reqFlag, resFlag uintptr
	h := Handlers{Run: noRun, Import: func(_ Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
		got = req
		reqFlag = fdFlags(t, reqR.Fd(), syscall.F_GETFD, 0) & syscall.FD_CLOEXEC
		resFlag = fdFlags(t, resW.Fd(), syscall.F_GETFD, 0) & syscall.FD_CLOEXEC
		return protocol.ImportResult{Changes: []protocol.Change{{Action: "add", Kind: "k", Subject: "s"}}, BackedUp: []string{"f"}}, nil
	}}
	rc, out, errOut := capture(t, func() int { return mainArgs([]string{"__import"}, testManifest, h, nil) })
	if rc != 0 || out != "" || errOut != "" {
		t.Fatalf("rc %d out %q err %q", rc, out, errOut)
	}
	if got.Schema != 1 || got.BackupDir != "/bk" || !got.Yes || len(got.Files) != 1 || len(got.Files[0].Data) != 300<<10 {
		t.Errorf("handler saw %d files, schema %d, backup %q", len(got.Files), got.Schema, got.BackupDir)
	}
	if reqFlag == 0 || resFlag == 0 {
		t.Errorf("close-on-exec on the request/result descriptors = %d/%d, want both set", reqFlag, resFlag)
	}
	// The result descriptor was closed by the add-on: reading it ends.
	res, err := io.ReadAll(resR)
	if err != nil {
		t.Fatal(err)
	}
	if string(res) != `{"schema":1,"changes":[{"action":"add","kind":"k","subject":"s"}],"backed_up":["f"]}`+"\n" {
		t.Errorf("result on the descriptor = %q", res)
	}
}

func TestMainImportErrors(t *testing.T) {
	old := openFD
	defer func() { openFD = old }()
	t.Setenv(protocol.EnvRequestFD, "3")
	t.Setenv(protocol.EnvResultFD, "4")
	run := func(body string, h func(Context, protocol.ImportRequest) (protocol.ImportResult, error)) (int, string) {
		reqR, reqW, _ := os.Pipe()
		resR, resW, _ := os.Pipe()
		defer reqR.Close()
		defer resR.Close()
		openFD = func(fd int, _ string) *os.File {
			if fd == 3 {
				return reqR
			}
			return resW
		}
		go func() { _, _ = reqW.WriteString(body); _ = reqW.Close() }()
		rc, _, errOut := capture(t, func() int {
			return mainArgs([]string{"__import"}, testManifest, Handlers{Run: noRun, Import: h}, nil)
		})
		res, _ := io.ReadAll(resR)
		if rc != 0 && len(res) != 0 {
			t.Errorf("rc %d but %q was written on the result descriptor", rc, res)
		}
		return rc, errOut
	}
	never := func(Context, protocol.ImportRequest) (protocol.ImportResult, error) {
		t.Error("the handler ran")
		return protocol.ImportResult{}, nil
	}
	if rc, _ := run("not json", never); rc != 2 {
		t.Errorf("garbage request: rc %d, want 2", rc)
	}
	big := `{"backup_dir":"` + strings.Repeat("a", protocol.ImportRequestLimit) + `"}`
	if rc, _ := run(big, never); rc != 2 {
		t.Errorf("oversize request: rc %d, want 2", rc)
	}
	failing := func(Context, protocol.ImportRequest) (protocol.ImportResult, error) {
		return protocol.ImportResult{}, errors.New("boom")
	}
	if rc, errOut := run(`{}`, failing); rc != 1 || !strings.Contains(errOut, "boom") {
		t.Errorf("handler error: rc %d err %q, want 1 and the message", rc, errOut)
	}
}

// TestMainImportExitCode: a handler that returns a result together with an
// ExitCode ends the add-on with that code after the result is written; any other
// error still writes no result.
func TestMainImportExitCode(t *testing.T) {
	old := openFD
	defer func() { openFD = old }()
	t.Setenv(protocol.EnvRequestFD, "3")
	t.Setenv(protocol.EnvResultFD, "4")
	reqR, reqW, _ := os.Pipe()
	resR, resW, _ := os.Pipe()
	defer reqR.Close()
	defer resR.Close()
	openFD = func(fd int, _ string) *os.File {
		if fd == 3 {
			return reqR
		}
		return resW
	}
	go func() { _, _ = reqW.WriteString(`{}`); _ = reqW.Close() }()
	h := Handlers{Run: noRun, Import: func(Context, protocol.ImportRequest) (protocol.ImportResult, error) {
		return protocol.ImportResult{Changes: []protocol.Change{{Action: "skip", Kind: "repo", Subject: "p"}}}, ExitCode(130)
	}}
	rc, _, errOut := capture(t, func() int { return mainArgs([]string{"__import"}, testManifest, h, nil) })
	if rc != 130 || errOut != "" {
		t.Fatalf("rc %d err %q, want 130 and no message", rc, errOut)
	}
	res, _ := io.ReadAll(resR)
	if string(res) != `{"schema":1,"changes":[{"action":"skip","kind":"repo","subject":"p"}]}`+"\n" {
		t.Errorf("result on the descriptor = %q", res)
	}
	if got := ExitCode(130).Error(); got != "exit 130" {
		t.Errorf("Error() = %q", got)
	}
}

func TestPortablePaths(t *testing.T) {
	p := PortablePaths{Home: "/home/alice", WorkRoot: "/home/alice/work"}
	encode := []struct {
		name        string
		pp          PortablePaths
		in, want    string
		wantOutside bool
	}{
		{"the work root itself", p, "/home/alice/work", "{work_root}", false},
		{"below the work root", p, "/home/alice/work/prod", "{work_root}/prod", false},
		{"deeper below the work root", p, "/home/alice/work/prod/7.10/x", "{work_root}/prod/7.10/x", false},
		{"home itself", p, "/home/alice", "~", false},
		{"below home", p, "/home/alice/notes", "~/notes", false},
		{"a sibling that only shares the prefix", p, "/home/alicex/x", "/home/alicex/x", true},
		{"a work sibling that only shares the prefix", p, "/home/alice/workshop/x", "~/workshop/x", false},
		{"outside both", p, "/etc/hosts", "/etc/hosts", true},
		{"unclean input", p, "/home/alice/work/../notes/./a", "~/notes/a", false},
		{"a work root outside home", PortablePaths{Home: "/home/alice", WorkRoot: "/srv/work"}, "/srv/work/p", "{work_root}/p", false},
		{"~ input", p, "~", "~", false},
		{"~/x input", p, "~/x", "~/x", false},
		{"~/work/x input: the work root wins", p, "~/work/x", "{work_root}/x", false},
		{"a relative path is outside", p, "relative/x", "relative/x", true},
		{"home-only: an empty work root never matches", PortablePaths{Home: "/home/alice"}, "/home/alice/src", "~/src", false},
		{"home-only: no token even for work-looking paths", PortablePaths{Home: "/home/alice"}, "/home/alice/work", "~/work", false},
		{"no roots at all", PortablePaths{}, "/home/alice/src", "/home/alice/src", true},
	}
	for _, tc := range encode {
		got, outside := tc.pp.Encode(tc.in)
		if got != tc.want || outside != tc.wantOutside {
			t.Errorf("%s: Encode(%q) = %q, outside %v; want %q, %v", tc.name, tc.in, got, outside, tc.want, tc.wantOutside)
		}
	}

	decode := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{"work root token", "{work_root}", "/home/bob/work", true},
		{"below the token", "{work_root}/prod/7.10", "/home/bob/work/prod/7.10", true},
		{"home", "~", "/home/bob", true},
		{"below home", "~/notes", "/home/bob/notes", true},
		{"an absolute path as is", "/etc/hosts", "/etc/hosts", true},
		{"a relative path", "relative/x", "", false},
		{"an unknown token", "{other}/x", "", false},
		{"the token must end at a boundary", "{work_root}x", "", false},
		{"the token cannot climb out", "{work_root}/../x", "", false},
		{"home cannot be climbed out of", "~/../x", "", false},
		{"empty", "", "", false},
	}
	q := PortablePaths{Home: "/home/bob", WorkRoot: "/home/bob/work"}
	for _, tc := range decode {
		got, ok := q.Decode(tc.in)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("%s: Decode(%q) = %q, %v; want %q, %v", tc.name, tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
	if got, ok := (PortablePaths{Home: "/home/bob"}).Decode("{work_root}/x"); ok || got != "" {
		t.Errorf("Decode of a token with no work root = %q, %v, want not ok", got, ok)
	}
}

// TestPortablePathsSymlinks: a home or work root that is reached through a
// symbolic link still matches (RESEARCH Pitfall 15), whichever spelling the path
// and the roots use.
func TestPortablePathsSymlinks(t *testing.T) {
	tmp := t.TempDir()
	real := filepath.Join(tmp, "real")
	if err := os.MkdirAll(filepath.Join(real, "alice", "work", "prod"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	p := PortablePaths{Home: filepath.Join(link, "alice"), WorkRoot: filepath.Join(link, "alice", "work")}
	for in, want := range map[string]string{
		filepath.Join(real, "alice", "work", "prod"): "{work_root}/prod",
		filepath.Join(real, "alice", "notes"):        "~/notes", // does not exist yet
		filepath.Join(link, "alice", "work", "prod"): "{work_root}/prod",
		filepath.Join(real, "alice"):                 "~",
		filepath.Join(real, "alicex", "x"):           "",
	} {
		got, outside := p.Encode(in)
		if want == "" {
			if !outside || got != in {
				t.Errorf("Encode(%q) = %q, outside %v, want it left alone", in, got, outside)
			}
			continue
		}
		if outside || got != want {
			t.Errorf("Encode(%q) = %q, outside %v, want %q", in, got, outside, want)
		}
	}

	// The roots spelled by their real location, the path through the link.
	r := PortablePaths{Home: filepath.Join(real, "alice")}
	if got, outside := r.Encode(filepath.Join(link, "alice", "work")); outside || got != "~/work" {
		t.Errorf("Encode through the link = %q, outside %v, want ~/work", got, outside)
	}
}

func TestBackupFile(t *testing.T) {
	t.Run("an empty backup folder is refused", func(t *testing.T) {
		src := filepath.Join(t.TempDir(), "f")
		_ = os.WriteFile(src, []byte("x"), 0o600)
		copied, err := BackupFile("", src, "f")
		if copied || err == nil || !strings.Contains(err.Error(), "no backup folder; refusing to change files") {
			t.Fatalf("= %v, %v, want the refusal", copied, err)
		}
	})

	t.Run("a missing source needs no backup and creates nothing", func(t *testing.T) {
		bk := filepath.Join(t.TempDir(), "backup")
		copied, err := BackupFile(bk, filepath.Join(t.TempDir(), "missing"), "a/b/missing")
		if copied || err != nil {
			t.Fatalf("= %v, %v, want false, nil", copied, err)
		}
		if _, err := os.Stat(bk); !os.IsNotExist(err) {
			t.Errorf("the backup folder was created for a missing source: %v", err)
		}
	})

	t.Run("the first copy wins, byte for byte, 0600 in 0700 directories", func(t *testing.T) {
		src := filepath.Join(t.TempDir(), "f")
		data := []byte("line one\nsecret=\x00\xff\n")
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		bk := filepath.Join(t.TempDir(), "backup")
		copied, err := BackupFile(bk, src, "repo/deep/f.yaml")
		if !copied || err != nil {
			t.Fatalf("first = %v, %v", copied, err)
		}
		dst := filepath.Join(bk, "repo", "deep", "f.yaml")
		if b, err := os.ReadFile(dst); err != nil || string(b) != string(data) {
			t.Fatalf("copy = %q, %v", b, err)
		}
		if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o600 {
			t.Errorf("copy mode = %o, want 600", fi.Mode().Perm())
		}
		for _, d := range []string{filepath.Join(bk, "repo"), filepath.Join(bk, "repo", "deep")} {
			if fi, _ := os.Stat(d); fi.Mode().Perm() != 0o700 {
				t.Errorf("%s mode = %o, want 700", d, fi.Mode().Perm())
			}
		}

		// The source changes; a second call keeps the first copy.
		if err := os.WriteFile(src, []byte("changed"), 0o644); err != nil {
			t.Fatal(err)
		}
		copied, err = BackupFile(bk, src, "repo/deep/f.yaml")
		if copied || err != nil {
			t.Fatalf("second = %v, %v, want false, nil", copied, err)
		}
		if b, _ := os.ReadFile(dst); string(b) != string(data) {
			t.Errorf("the second call overwrote the first copy: %q", b)
		}
	})

	t.Run("a relative path that leaves the folder is refused", func(t *testing.T) {
		src := filepath.Join(t.TempDir(), "f")
		_ = os.WriteFile(src, []byte("x"), 0o600)
		bk := t.TempDir()
		for _, rel := range []string{"", "../x", "a/../../x", "/abs", "a/./b"} {
			if copied, err := BackupFile(bk, src, rel); copied || err == nil {
				t.Errorf("rel %q: = %v, %v, want an error", rel, copied, err)
			}
		}
	})

	t.Run("a directory is not a file", func(t *testing.T) {
		if copied, err := BackupFile(t.TempDir(), t.TempDir(), "d"); copied || err == nil {
			t.Errorf("= %v, %v, want an error", copied, err)
		}
	})
}

// TestLifecycleCommandNames (D-04): the Context a lifecycle handler gets answers
// CommandName like a run handler's does: the core's MW_COMMAND_NAMES first, the
// manifest default otherwise.
func TestLifecycleCommandNames(t *testing.T) {
	var seen []string
	h := Handlers{Run: noRun, Doctor: func(c Context) ([]protocol.DoctorCheck, error) {
		seen = append(seen, c.CommandName("c"))
		return nil, nil
	}, Export: func(c Context, _ protocol.ExportRequest) (protocol.ExportResult, error) {
		seen = append(seen, c.CommandName("c"))
		return protocol.ExportResult{}, nil
	}}
	for _, names := range []string{"", `{"c":"mine"}`} {
		t.Setenv(protocol.EnvCommandNames, names)
		capture(t, func() int { return mainArgs([]string{"__doctor"}, testManifest, h, nil) })
		capture(t, func() int { return mainArgs([]string{"__export"}, testManifest, h, strings.NewReader(`{}`)) })
	}
	if got, want := strings.Join(seen, ","), "tc,tc,mine,mine"; got != want {
		t.Errorf("CommandName in lifecycle handlers = %s, want %s", got, want)
	}
}
