package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"my-workspace/internal/addon"
	"my-workspace/internal/dialect"
	"my-workspace/internal/initgen"
	"my-workspace/internal/paths"
	"my-workspace/pkg/protocol"
)

func init() { addCommand(newNotifyCmd) }

// newNotifyCmd is the hidden event fan-out (D-17): an add-on tells the core
// something happened, and the core tells every other enabled add-on that asked
// to hear about it, never one add-on telling another directly.
//
//	my-workspace notify <sender>.<event>   (the event's data, one JSON object, on stdin)
//
// Events are hints, delivered at most once. Every listener runs under the
// hardened runner (core.addon_timeout, process-group kill, 64 KiB answer cap)
// with MW_EVENT_DEPTH=1, and a notify issued while MW_EVENT_DEPTH is set is
// refused. A listener that fails, hangs or answers badly costs one stderr line
// and never changes the exit status: it is 0 except for a refused call (2).
func newNotifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "notify <event>",
		Short:  "Tell the add-ons that listen for an event (called by add-ons)",
		Hidden: true,
		Args:   exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			code := runNotify(cmd.InOrStdin(), cmd.ErrOrStderr(), args[0])
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
}

func runNotify(stdin io.Reader, stderr io.Writer, event string) int {
	if os.Getenv(protocol.EnvEventDepth) != "" {
		fmt.Fprintf(stderr, "my-workspace: nested event notifications are not allowed\n")
		return 2
	}
	if !addon.ValidCapability(event) {
		fmt.Fprintf(stderr, "my-workspace: malformed event %q: use <add-on>.<event>\n", event)
		return 2
	}
	sender, _, _ := strings.Cut(event, ".")
	raw, err := io.ReadAll(io.LimitReader(stdin, protocol.EventRequestLimit+1))
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: read event data: %v\n", err)
		return 2
	}
	if len(raw) > protocol.EventRequestLimit {
		fmt.Fprintf(stderr, "my-workspace: event data larger than %d KiB\n", protocol.EventRequestLimit>>10)
		return 2
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		fmt.Fprintf(stderr, "my-workspace: event data is not one JSON object\n")
		return 2
	}
	req := protocol.EventRequest{Schema: 1, Event: event, Data: json.RawMessage(raw)}

	// From here on nothing is a failure of notify: the event is a hint.
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: %s: nobody was told: %v\n", event, err)
		return 0
	}
	cfg, err := runConfig(stderr, dirs)
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: %s: nobody was told: %v\n", event, err)
		return 0
	}
	core, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "my-workspace: %s: nobody was told: locate core binary: %v\n", event, err)
		return 0
	}
	sh, perr := dialect.Parse(os.Getenv(protocol.EnvShell))
	if perr != nil {
		sh = dialect.Bash
	}
	opts := initgen.Options{Shell: sh, CorePath: core, CoreVersion: Version, Getenv: os.Getenv}

	names := make([]string, 0, len(cfg.Addons))
	for name, a := range cfg.Addons {
		if a.Enabled && name != sender {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		exe, err := addon.Resolve(name, dirs, os.Getenv("PATH"))
		if err != nil {
			continue // not installed: `doctor` reports it, an event is not the place
		}
		m, err := addon.LoadManifest(name, exe, dirs, initgen.HandshakeEnv(name, dirs, opts, cfg.Addons[name].Settings), cfg.Core.Timeout())
		if err != nil || !slices.Contains(m.Events, event) {
			continue
		}
		env := addon.LifecycleEnv(name, dirs, core, Version, cfg.Addons[name].Settings, os.Getenv)
		env = append(env,
			protocol.EnvEventDepth+"=1",
			protocol.EnvCommandNames+"="+addon.NamesEnv(initgen.ResolvedNames(cfg, name, m, sh)))
		ans, err := addon.RunEvent(exe, env, req, cfg.Core.Timeout())
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "my-workspace: %s: %s handler failed: %v\n", name, event, err)
		case !ans.OK:
			reason := ans.Message
			if reason == "" {
				reason = "it reported a failure"
			}
			fmt.Fprintf(stderr, "my-workspace: %s: %s handler failed: %s\n", name, event, reason)
		}
		for _, w := range ans.Warnings {
			fmt.Fprintf(stderr, "my-workspace: %s: %s: %s\n", name, event, w)
		}
	}
	return 0
}
