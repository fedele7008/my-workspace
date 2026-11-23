package portable

import (
	"fmt"
	"path/filepath"
	"strings"

	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
)

// ConfigPathNote says that RerootConfigPaths did something with, or noticed, a
// path in config.yaml. Key is the dot-joined key path (`[i]` for a list item);
// the value is never part of a note, because a setting may hold anything and the
// notes are printed (T-03-27). Kind is "moved" (an absolute path of the old home
// was re-rooted under the new one) or "outside" (a work_root that is an absolute
// path outside the new home).
type ConfigPathNote struct{ Key, Kind string }

// Kinds of ConfigPathNote.
const (
	notedMoved   = "moved"
	notedOutside = "outside"
)

// EncodeConfigPaths is the export side of path portability for config.yaml
// (D-11, W-3): every `addons.<name>.settings.work_root` that is a path equal to
// or below home is written as `~` or `~/rel`, so a bundle never carries the
// source user's absolute home. Everything else is left as it is: a value that
// already starts with `~`, a path outside home, and every other key (a
// dir_template, an API token). The file is edited through its node tree, so
// comments and the spelling of untouched scalars survive; the input bytes are
// returned unchanged when no value changes. The caller's own config.yaml is
// never written by this: it works on the bytes export reads.
func EncodeConfigPaths(data []byte, home string) ([]byte, error) {
	if home == "" || !filepath.IsAbs(home) {
		return data, nil
	}
	doc, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return nil, fmt.Errorf("config.yaml: %s", firstLine(err.Error()))
	}
	root := topOf(doc)
	if root == nil {
		return data, nil
	}
	pp := addonsdk.PortablePaths{Home: home}
	changed := false
	eachWorkRoot(root, func(_ string, wr *yamlio.Node, settings *yamlio.Node) {
		if wr.Kind != yamlio.ScalarNode || wr.Tag != "!!str" || strings.HasPrefix(wr.Value, "~") {
			return
		}
		if enc, outside := pp.Encode(wr.Value); !outside && enc != wr.Value {
			changed = yamlio.MapSetScalar(settings, "work_root", enc) || changed
		}
	})
	if !changed {
		return data, nil
	}
	out, err := yamlio.Encode(doc)
	if err != nil {
		return nil, fmt.Errorf("config.yaml: %v", err)
	}
	return out, nil
}

// RerootConfigPaths is the import side (D-11, W-3): in the incoming config.yaml
// every string value that is an absolute path equal to or below sourceHome (the
// home the bundle was made in), at a path-component boundary, becomes the same
// relative path under targetHome, so no path of the old home reaches this
// machine's config. The result stays an absolute path, which keeps an add-on
// setting that does not expand `~` working. Each such value adds a "moved" note.
// Afterwards every `addons.<name>.settings.work_root` that is an absolute path
// not equal to or below targetHome adds an "outside" note: the folder may not
// exist here. Nothing else is touched (a `~/...` value, `/home/alicex/...`, keys),
// and the input bytes are returned unchanged when no value moves. When sourceHome
// is not an absolute path, or equals targetHome, nothing moves.
func RerootConfigPaths(data []byte, sourceHome, targetHome string) ([]byte, []ConfigPathNote, error) {
	doc, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return nil, nil, fmt.Errorf("bundle config.yaml: %s", firstLine(err.Error()))
	}
	root := topOf(doc)
	if root == nil {
		return data, nil, nil
	}
	var notes []ConfigPathNote
	changed := false
	if filepath.IsAbs(sourceHome) && filepath.IsAbs(targetHome) && filepath.Clean(sourceHome) != filepath.Clean(targetHome) {
		walkStrings(root, "", func(key string, n *yamlio.Node) {
			if !filepath.IsAbs(n.Value) {
				return
			}
			rel, ok := relBelow(filepath.Clean(n.Value), filepath.Clean(sourceHome))
			if !ok {
				return
			}
			n.Value = filepath.Join(targetHome, rel)
			changed = true
			notes = append(notes, ConfigPathNote{Key: key, Kind: notedMoved})
		})
	}
	if filepath.IsAbs(targetHome) {
		eachWorkRoot(root, func(key string, wr *yamlio.Node, _ *yamlio.Node) {
			if wr.Kind != yamlio.ScalarNode || !filepath.IsAbs(wr.Value) {
				return
			}
			if _, ok := relBelow(filepath.Clean(wr.Value), filepath.Clean(targetHome)); !ok {
				notes = append(notes, ConfigPathNote{Key: key, Kind: notedOutside})
			}
		})
	}
	if !changed {
		return data, notes, nil
	}
	out, err := yamlio.Encode(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("bundle config.yaml: %v", err)
	}
	return out, notes, nil
}

// relBelow returns the slash-free path of abs relative to root, and whether abs is
// root or lies below it at a path-component boundary. Both are clean and absolute.
func relBelow(abs, root string) (string, bool) {
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// topOf is the top-level mapping of a parsed document, nil when there is none.
func topOf(doc *yamlio.Node) *yamlio.Node {
	if doc.Kind != yamlio.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yamlio.MappingNode {
		return nil
	}
	return doc.Content[0]
}

// eachWorkRoot calls fn for every `addons.<name>.settings.work_root` of the
// top-level mapping, in file order, with the key path, the value node and the
// settings mapping that holds it.
func eachWorkRoot(root *yamlio.Node, fn func(key string, wr, settings *yamlio.Node)) {
	_, addons, idx := yamlio.MapLookup(root, "addons")
	if idx < 0 || addons.Kind != yamlio.MappingNode {
		return
	}
	for i := 0; i+1 < len(addons.Content); i += 2 {
		name, a := addons.Content[i], addons.Content[i+1]
		_, settings, at := yamlio.MapLookup(a, "settings")
		if at < 0 || settings.Kind != yamlio.MappingNode {
			continue
		}
		if _, wr, at := yamlio.MapLookup(settings, "work_root"); at >= 0 {
			fn("addons."+name.Value+".settings.work_root", wr, settings)
		}
	}
}

// walkStrings calls fn for every plain string scalar below n: mapping values
// (never keys) and list items, depth first, with the dot-joined key path.
func walkStrings(n *yamlio.Node, path string, fn func(key string, n *yamlio.Node)) {
	switch n.Kind {
	case yamlio.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i].Value
			if path != "" {
				key = path + "." + key
			}
			walkStrings(n.Content[i+1], key, fn)
		}
	case yamlio.SequenceNode:
		for i, item := range n.Content {
			walkStrings(item, fmt.Sprintf("%s[%d]", path, i), fn)
		}
	case yamlio.ScalarNode:
		if n.Tag == "!!str" {
			fn(path, n)
		}
	}
}
