package rbtaddon

import "my-workspace/pkg/protocol"

// Kinds of names (stub).
const (
	kindAlias = "alias"
	kindBug   = "bug"
)

func parseKindPrefix(s string) (rest, kind string) { return s, "" }

func (a *App) nameArg(verb, arg string, accept ...string) (name, kind string, err error) {
	return arg, "", nil
}

type candidate struct {
	ID, Key, Kind string
	Row           protocol.PickItem
}

type pickSpec struct {
	Verb, Title, Noun string
	Header            []string
	Sections          []protocol.PickSection
	Cands             []candidate
	Empty             string
}

func (a *App) resolveName(sp pickSpec, typed string, exact func(string) (candidate, bool)) (c candidate, picked bool, code int, ok bool) {
	return candidate{}, false, 1, false
}

func (a *App) confirmRemove(prompt string, picked bool) (proceed bool, code int) { return false, 0 }
