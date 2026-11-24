package doctor

import (
	"fmt"

	"my-workspace/internal/portable"
)

func init() {
	// Order 31 puts these lines right under the Add-ons section (30), under the
	// same heading.
	Register(Section{Name: "Add-ons", Order: 31, Run: pendingSection})
}

// pendingSection lists the add-on data that an import kept aside and that no
// `import --resume` has applied yet (D-17). It only reads the index; nothing is
// shown when nothing is pending.
func pendingSection(env Env, st *State) []Check {
	if st.DirsErr != nil {
		return nil
	}
	entries, err := portable.ListPending(st.Dirs.State)
	if err != nil {
		file := tilde(portable.PendingIndexPath(st.Dirs.State), env.Getenv("HOME"))
		return []Check{{
			ID: "pending.read", Status: Warn,
			Message: fmt.Sprintf("cannot read the pending add-on data in %s: %v", file, err),
			Fix:     fmt.Sprintf("check that %s is a readable file you own (ls -l %s)", file, file),
		}}
	}
	out := make([]Check, 0, len(entries))
	for _, e := range entries {
		fix := fmt.Sprintf("install and enable my-workspace-%s, then run: my-workspace import --resume", e.Addon)
		if e.Reason == portable.ReasonNotConfirmed {
			fix = fmt.Sprintf("run my-workspace import --resume and answer y (or add --yes) to install and run my-workspace-%s from the kept bundle", e.Addon)
		}
		out = append(out, Check{
			ID:     "pending." + e.Addon + "." + e.Bundle[:8],
			Status: Warn,
			Message: fmt.Sprintf("pending data for add-on %s from the import on %s (%s)",
				e.Addon, e.Created.UTC().Format("2006-01-02"), e.Reason),
			Fix: fix,
		})
	}
	return out
}
