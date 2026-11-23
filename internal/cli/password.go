package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"my-workspace/internal/ttyio"
	"my-workspace/pkg/protocol"
)

// exitNoPassword is the exit code (EX_TEMPFAIL) when a bundle password is needed
// and there is no way to get one: the user can retry once they supply it.
const exitNoPassword = 75

// MinPasswordRunes is the shortest password an export accepts, counted in runes
// (A5). Import and inspect accept whatever was used when the bundle was made.
const MinPasswordRunes = 12

// passwordAttempts is how many times a prompt is repeated before the command
// gives up.
const passwordAttempts = 3

// readTerminalPassword asks on the controlling terminal; tests replace it so a
// unit test never prompts on a developer's real terminal.
var readTerminalPassword = ttyio.ReadPassword

// bundlePassword returns the bundle password. When MW_BUNDLE_PASSWORD is set and
// not empty it takes the value and removes the variable from the process
// environment at once, so nothing started later can inherit it; an empty value is
// never a password. Otherwise the user is asked on the terminal, and where there
// is none the command ends with exit 75 (D-06, D-10).
//
// stderr and confirm are the prompt's: stderr is where its messages go (the
// prompts themselves are drawn on the terminal) and confirm says whether to ask
// twice with the minimum length (export) or once (import, inspect). The minimum
// applies to MW_BUNDLE_PASSWORD on export too. No command takes the password as
// an argument, since arguments show up in process listings and shell history, and
// no message here ever contains the password.
func bundlePassword(stderr io.Writer, confirm bool) (string, error) {
	pw := os.Getenv(protocol.EnvBundlePassword)
	_ = os.Unsetenv(protocol.EnvBundlePassword) // consumed once, empty or not
	if pw != "" {
		if confirm && utf8.RuneCountInString(pw) < MinPasswordRunes {
			return "", &exitError{code: 1, msg: fmt.Sprintf("%s is shorter than %d characters", protocol.EnvBundlePassword, MinPasswordRunes)}
		}
		return pw, nil
	}
	if confirm {
		return askNewPassword(stderr)
	}
	return askPassword(stderr)
}

// askNewPassword asks for a new password twice, for export: it must be long
// enough and the two entries equal. A mistake costs one attempt of
// passwordAttempts.
func askNewPassword(stderr io.Writer) (string, error) {
	for range passwordAttempts {
		pw, err := readTerminalPassword("Bundle password: ")
		if err != nil {
			return "", passwordError(err)
		}
		if utf8.RuneCountInString(pw) < MinPasswordRunes {
			fmt.Fprintf(stderr, "password too short (at least %d characters); try again\n", MinPasswordRunes)
			continue
		}
		again, err := readTerminalPassword("Repeat password: ")
		if err != nil {
			return "", passwordError(err)
		}
		if again != pw {
			fmt.Fprintln(stderr, "passwords differ; try again")
			continue
		}
		return pw, nil
	}
	return "", &exitError{code: 1, msg: "no password confirmed; nothing was written"}
}

// askPassword asks once for the password of an existing bundle (import,
// inspect); only an empty entry is asked again.
func askPassword(stderr io.Writer) (string, error) {
	for range passwordAttempts {
		pw, err := readTerminalPassword("Bundle password: ")
		if err != nil {
			return "", passwordError(err)
		}
		if pw == "" {
			fmt.Fprintln(stderr, "empty password; try again")
			continue
		}
		return pw, nil
	}
	return "", &exitError{code: 1, msg: "no password entered"}
}

// passwordError maps a failed prompt: no terminal is the exit-75 refusal (the
// user can set MW_BUNDLE_PASSWORD and run again), anything else is exit 1.
func passwordError(err error) error {
	if errors.Is(err, ttyio.ErrNoTTY) {
		return &exitError{code: exitNoPassword, msg: "no bundle password: set " + protocol.EnvBundlePassword + ", or run on a terminal"}
	}
	return &exitError{code: 1, msg: err.Error()}
}
