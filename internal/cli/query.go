package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

// newQueryCmd is the hidden capability broker (ADDON-05): an add-on asks the
// core, never another add-on, and the core relays the question to the provider.
//
//	my-workspace query <provider>.<capability>   (JSON request on stdin)
//
// The provider is the part before the first dot: it must be enabled in
// config.yaml and list the capability in its manifest's provides. The call runs
// under the hardened runner (timeout, process-group kill, 64 KiB answer cap)
// with MW_QUERY_DEPTH=1, and a query issued while MW_QUERY_DEPTH is set is
// refused. Exit codes: 0, 2 usage, 69 provider failure, 78 config, 127 provider
// unavailable.
func newQueryCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "query <provider>.<capability>",
		Short:  "Ask an enabled add-on a capability question (called by add-ons)",
		Hidden: true,
		Args:   exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			code := runQuery(cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0])
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
}

func runQuery(stdin io.Reader, stdout, stderr io.Writer, capability string) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, "my-workspace: "+format+"\n", a...)
		return code
	}
	if os.Getenv(protocol.EnvQueryDepth) != "" {
		return fail(protocol.QueryExitUsage, "nested capability queries are not allowed")
	}
	if !addon.ValidCapability(capability) {
		return fail(protocol.QueryExitUsage, "malformed capability %q: use <add-on>.<capability>", capability)
	}
	provider, _, _ := strings.Cut(capability, ".")

	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		return fail(protocol.QueryExitConfig, "%v", err)
	}
	cfg, err := runConfig(stderr, dirs)
	if err != nil {
		return fail(protocol.QueryExitConfig, "%v", err)
	}
	if !cfg.Addons[provider].Enabled {
		return fail(protocol.QueryExitUnavailable, "add-on %s is not enabled in config.yaml", provider)
	}
	exe, err := addon.Resolve(provider, dirs, os.Getenv("PATH"))
	if err != nil {
		return fail(protocol.QueryExitUnavailable, "add-on %s: %v", provider, err)
	}

	req, err := io.ReadAll(io.LimitReader(stdin, protocol.QueryLimit+1))
	if err != nil {
		return fail(protocol.QueryExitUsage, "read request: %v", err)
	}
	if len(req) > protocol.QueryLimit {
		return fail(protocol.QueryExitUsage, "request larger than 64 KiB")
	}
	if !json.Valid(req) {
		return fail(protocol.QueryExitUsage, "request is not JSON")
	}

	core, err := os.Executable()
	if err != nil {
		return fail(1, "locate core binary: %v", err)
	}
	opts := initgen.Options{
		Shell:       dialect.Shell(os.Getenv(protocol.EnvShell)),
		CorePath:    core,
		CoreVersion: Version,
		Getenv:      os.Getenv,
	}
	env := append(initgen.HandshakeEnv(provider, dirs, opts, cfg.Addons[provider].Settings), protocol.EnvQueryDepth+"=1")

	m, err := addon.LoadManifest(provider, exe, dirs, env, cfg.Core.Timeout())
	if err != nil {
		return fail(protocol.QueryExitFailed, "add-on %s: %v", provider, err)
	}
	if !providesCapability(m, capability) {
		return fail(protocol.QueryExitUnavailable, "add-on %s does not provide %s", provider, capability)
	}
	out, err := addon.RunQuery(exe, env, capability, req, cfg.Core.Timeout())
	if err != nil {
		return fail(protocol.QueryExitFailed, "add-on %s failed to answer %s: %v", provider, capability, err)
	}
	if _, err := fmt.Fprintf(stdout, "%s\n", out); err != nil {
		return fail(1, "write answer: %v", err)
	}
	return 0
}

func providesCapability(m protocol.Manifest, capability string) bool {
	for _, c := range m.Provides {
		if c == capability {
			return true
		}
	}
	return false
}
