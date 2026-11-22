package cli

import (
	"io"
	"os"

	"my-workspace/pkg/protocol"
)

// exitNoPassword is the exit code (EX_TEMPFAIL) when a bundle password is needed
// and there is no way to get one: the user can retry once they supply it.
const exitNoPassword = 75

// bundlePassword returns the bundle password. When MW_BUNDLE_PASSWORD is set and
// not empty it takes the value and removes the variable from the process
// environment at once, so nothing started later can inherit it; an empty value is
// never a password. Otherwise there is no password: a terminal prompt is the
// other source, and where there is none the command ends with exit 75 (D-06, D-10).
//
// stderr and confirm are the prompt's: stderr is where it is drawn and confirm
// says whether to ask twice (export) or once (import). No command takes the
// password as an argument, since arguments show up in process listings and shell
// history.
func bundlePassword(stderr io.Writer, confirm bool) (string, error) {
	if pw := os.Getenv(protocol.EnvBundlePassword); pw != "" {
		_ = os.Unsetenv(protocol.EnvBundlePassword)
		return pw, nil
	}
	_ = os.Unsetenv(protocol.EnvBundlePassword) // set but empty: drop it too
	return "", &exitError{code: exitNoPassword, msg: "no bundle password: set " + protocol.EnvBundlePassword + ", or run on a terminal"}
}
