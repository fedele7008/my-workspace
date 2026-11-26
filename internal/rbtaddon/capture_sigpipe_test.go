package rbtaddon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// WR-04: when the add-on's own stdout is a pipe nobody reads (`rbt post | head -0`), the
// copy loop's write to fd 1 must fail with EPIPE and the reads go on. Go kills a process
// with SIGPIPE for a failed write on fd 1 or 2 unless the program has asked for SIGPIPE,
// so this needs a real process whose fd 1 is the broken pipe: the test binary runs itself
// as the helper below. The helper reports rbt's status in a file because its stdout is
// the broken pipe.

const sigpipeHelperEnv = "MW_TEST_SIGPIPE_HELPER"

func TestRunChildBrokenStdoutPipe(t *testing.T) {
	result := filepath.Join(t.TempDir(), "code")
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	pr.Close() // nobody reads the helper's stdout
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunChildBrokenStdoutHelper$")
	cmd.Env = append(os.Environ(), sigpipeHelperEnv+"="+result)
	cmd.Stdout = pw
	runErr := cmd.Run()
	pw.Close()
	if runErr != nil {
		t.Fatalf("the add-on did not survive a broken stdout pipe (SIGPIPE?): %v", runErr)
	}
	got, err := os.ReadFile(result)
	if err != nil {
		t.Fatalf("the helper never reached the end of runChild: %v", err)
	}
	if strings.TrimSpace(string(got)) != "7" {
		t.Errorf("runChild returned %q, want rbt's status 7", got)
	}
}

// TestRunChildBrokenStdoutHelper is the helper process of the test above; on its own it does nothing.
func TestRunChildBrokenStdoutHelper(t *testing.T) {
	result := os.Getenv(sigpipeHelperEnv)
	if result == "" {
		t.Skip("helper of TestRunChildBrokenStdoutPipe")
	}
	rbt := script(t, `awk 'BEGIN { for (i = 0; i < 25600; i++) printf "line%06d\n", i }'; exit 7`)
	code, _, err := runChild(rbt, []string{"rbt", "post"}, os.Environ(), true)
	if err != nil {
		os.Exit(3)
	}
	if werr := os.WriteFile(result, []byte(strconv.Itoa(code)), 0o600); werr != nil {
		os.Exit(4)
	}
	os.Exit(0) // no test framework output: stdout is the broken pipe
}
