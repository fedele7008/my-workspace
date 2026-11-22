package repoaddon

import (
	"errors"
	"path/filepath"
	"strings"

	"my-workspace/internal/matcher"
)

// Kind is the outcome class of Resolve.
type Kind int

const (
	// KindNone: nothing matched.
	KindNone Kind = iota
	// KindOne: exactly one profile matched; jump to it.
	KindOne
	// KindMany: the first tier with hits had several; the caller disambiguates.
	KindMany
	// KindAll: no target was given; every profile is a candidate.
	KindAll
)

// Resolution is what a jump target resolved to.
type Resolution struct {
	Kind Kind
	// Profile is the match of KindOne.
	Profile Profile
	// Candidates are the hits of KindMany (best fuzzy rank first) or every
	// profile for KindAll.
	Candidates []Profile
	// Tier is the D-07 tier (1 to 5) that decided; 0 for KindAll and KindNone.
	Tier int
	// Fuzzy is set when tier 5 alone decided, so a jump announces where it went.
	Fuzzy bool
	// Query is the text a picker pre-fills: the target without its subpath, or
	// both arguments joined by a space.
	Query string
	// Subpath is the directory inside the repository after "/" in a one-token
	// target (D-10), already filepath.Clean-ed; "" for the repository root.
	// Resolve does not check it: the jump verifies containment.
	Subpath string
}

// errUsage is the usage error text of Resolve.
var errUsage = errors.New("usage: rj [<alias|dir|project-version>[/subpath] | <project> <version>]")

// Resolve maps jump arguments to profiles by the D-07 tiers. The first tier with
// at least one hit decides: exactly one hit is KindOne, several are KindMany. A
// tier with no hit falls through to the next.
//
//  1. exact alias
//  2. exact directory name
//  3. project and version: two arguments, or one token project-version,
//     project_version or projectversion (case-insensitive)
//  4. project alone, only when it has exactly one distinct version
//  5. fuzzy over the haystack alias, project, version and directory name
//
// Project and version come only from the profile; a directory name is never
// parsed into them (D-05). No arguments (or one blank one) is KindAll. More than
// two arguments, or an argument starting with "-", is a usage error.
func Resolve(profiles []Profile, args []string) (Resolution, error) {
	if len(args) > 2 {
		return Resolution{}, errUsage
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return Resolution{}, errUsage
		}
	}
	if len(args) == 0 || (len(args) == 1 && strings.TrimSpace(args[0]) == "") {
		return Resolution{Kind: KindAll, Candidates: profiles}, nil
	}

	if len(args) == 2 {
		query := args[0] + " " + args[1]
		hits := filterProfiles(profiles, func(p Profile) bool {
			return p.Project != "" && strings.EqualFold(p.Project, args[0]) && strings.EqualFold(p.Version, args[1])
		})
		if res, ok := decide(hits, 3, query); ok {
			return res, nil
		}
		return fuzzy(profiles, query, ""), nil
	}

	token := args[0]
	head, sub, hasSub := strings.Cut(token, "/")
	subpath := ""
	if hasSub && sub != "" {
		subpath = filepath.Clean(sub)
	}
	if head == "" {
		return Resolution{Kind: KindNone, Query: token}, nil
	}

	tiers := []func(Profile) bool{
		func(p Profile) bool { return p.Alias != "" && p.Alias == head },
		func(p Profile) bool { return p.Dir == head },
		func(p Profile) bool {
			if p.Project == "" || p.Version == "" {
				return false
			}
			for _, sep := range []string{"-", "_", ""} {
				if strings.EqualFold(head, p.Project+sep+p.Version) {
					return true
				}
			}
			return false
		},
	}
	for i, match := range tiers {
		if res, ok := decide(filterProfiles(profiles, match), i+1, head); ok {
			res.Subpath = subpath
			if res.Tier == 3 && res.Kind == KindMany {
				// The typed token carries a separator (or none) that the
				// space-joined haystack never has, so pre-fill the picker with
				// the project and version it can match instead (CR-01).
				res.Query = res.Candidates[0].Project + " " + res.Candidates[0].Version
			}
			return res, nil
		}
	}

	// Tier 4: a project counts only when all its profiles carry one version.
	byProject := filterProfiles(profiles, func(p Profile) bool {
		return p.Project != "" && strings.EqualFold(p.Project, head)
	})
	if oneVersion(byProject) {
		if res, ok := decide(byProject, 4, head); ok {
			res.Subpath = subpath
			return res, nil
		}
	}

	return fuzzy(profiles, head, subpath), nil
}

func filterProfiles(ps []Profile, keep func(Profile) bool) []Profile {
	var out []Profile
	for _, p := range ps {
		if keep(p) {
			out = append(out, p)
		}
	}
	return out
}

// decide turns the hits of one tier into a resolution; ok is false when the tier
// had none, so resolution falls through.
func decide(hits []Profile, tier int, query string) (Resolution, bool) {
	switch len(hits) {
	case 0:
		return Resolution{}, false
	case 1:
		return Resolution{Kind: KindOne, Profile: hits[0], Candidates: hits, Tier: tier, Query: query}, true
	}
	return Resolution{Kind: KindMany, Candidates: hits, Tier: tier, Query: query}, true
}

// oneVersion reports whether ps is non-empty and all its versions are equal
// ignoring case (an empty version is one value).
func oneVersion(ps []Profile) bool {
	if len(ps) == 0 {
		return false
	}
	for _, p := range ps[1:] {
		if !strings.EqualFold(p.Version, ps[0].Version) {
			return false
		}
	}
	return true
}

// fuzzy is tier 5: query against the joined haystack of every profile.
func fuzzy(profiles []Profile, query, subpath string) Resolution {
	hays := make([]string, len(profiles))
	for i, p := range profiles {
		hays[i] = matcher.Join(Haystack(p))
	}
	found := matcher.Find(query, hays)
	res := Resolution{Tier: 5, Query: query, Subpath: subpath}
	switch len(found) {
	case 0:
		res.Kind, res.Tier = KindNone, 0
	case 1:
		res.Kind, res.Fuzzy = KindOne, true
		res.Profile = profiles[found[0].Index]
		res.Candidates = []Profile{res.Profile}
	default:
		res.Kind, res.Fuzzy = KindMany, true
		for _, m := range found {
			res.Candidates = append(res.Candidates, profiles[m.Index])
		}
	}
	return res
}
