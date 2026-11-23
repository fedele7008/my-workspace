package repoaddon

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Complete answers the core's `__complete <cmd-id> -- words...` (FB-03, D-05).
// For the jump and repo commands, when the word under the cursor has no "/" yet,
// it offers one candidate per profile: the alias, else the directory name when
// there is no alias, described by project, version and the collapsed path. It
// only reads repo.yaml: any problem reads as no candidates, never a message,
// because whatever is printed here lands in the user's prompt. The core filters by
// prefix too, so the answer may be a superset.
func Complete(ctx addonsdk.Context, cmdID string, words []string) (protocol.CompleteAnswer, error) {
	none := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if cmdID != "jump" && cmdID != "repo" {
		return none, nil
	}
	cur := ""
	if len(words) > 0 {
		cur = words[len(words)-1]
	}
	if strings.Contains(cur, "/") || ctx.AddonConfig == "" {
		return none, nil
	}
	home := os.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return none, nil
	}
	profiles, _, err := (&Store{Path: ctx.AddonConfig, Home: home}).Load()
	if err != nil {
		return none, nil
	}
	out := none
	for _, p := range profiles {
		name := p.Name()
		if name == "" || !strings.HasPrefix(name, cur) {
			continue
		}
		var parts []string
		for _, s := range []string{p.Project, p.Version, CollapseHome(p.Path(home), home)} {
			if s != "" {
				parts = append(parts, s)
			}
		}
		out.Candidates = append(out.Candidates, protocol.CompleteCandidate{
			Value:       name,
			Description: strings.Join(parts, "  "),
		})
	}
	sort.SliceStable(out.Candidates, func(i, j int) bool { return out.Candidates[i].Value < out.Candidates[j].Value })
	return out, nil
}
