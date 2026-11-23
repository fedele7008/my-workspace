package repoaddon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// payloadSchema is the version of the repo payload (the files Export sends and
// Import will read back).
const payloadSchema = 1

// Export is the add-on's `__export` handler: it hands the core repo.yaml and the
// recent-jump history for a migration bundle, with every path in portable form
// (D-11, D-03): a profile parent under the work root travels as `{work_root}/...`,
// one under HOME as `~/...`, and one outside both stays absolute and is warned
// about. Only the payload is rewritten; the user's own repo.yaml and recent.json
// are never written. A repo.yaml with nothing to rewrite travels byte for byte.
// The summary and the view describe the profiles as the user has them, and the
// secret references are computed from the bytes that are actually sent, so the
// core finds each credential once, where the bundle holds it. A missing repo.yaml
// is no files and `0 profiles`; a repo.yaml that cannot be read or does not parse
// fails the call, because a bundle without the user's profiles would look
// complete and not be.
func Export(ctx addonsdk.Context, req protocol.ExportRequest) (protocol.ExportResult, error) {
	home := req.Home
	if home == "" || !filepath.IsAbs(home) {
		return protocol.ExportResult{}, errors.New("export request carries no absolute home directory")
	}
	if ctx.AddonConfig == "" {
		return protocol.ExportResult{}, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	res := protocol.ExportResult{Schema: 1, PayloadSchema: payloadSchema, Files: []protocol.PayloadFile{}}

	settings, warns := LoadSettings(ctx, home)
	res.WorkRoot = CollapseHome(settings.WorkRoot, home)
	res.Warnings = warns

	pp := addonsdk.PortablePaths{Home: home, WorkRoot: settings.WorkRoot}
	res.Files = append(res.Files, recentPayload(ctx, pp, &res)...)

	store := &Store{Path: ctx.AddonConfig, Home: home}
	data, err := fsutil.ReadResolved(store.Path, StoreMax)
	if errors.Is(err, os.ErrNotExist) {
		res.Summary = "0 profiles"
		return res, nil
	}
	if err != nil {
		return protocol.ExportResult{}, fmt.Errorf("read repo.yaml: %w", err)
	}
	profiles, loadWarns, err := store.decode(data)
	if err != nil {
		return protocol.ExportResult{}, err
	}
	payload, portWarns, err := portableRepoYAML(data, pp)
	if err != nil {
		return protocol.ExportResult{}, err
	}
	refs, err := payloadSecretRefs(payload)
	if err != nil {
		return protocol.ExportResult{}, err
	}
	res.Warnings = append(res.Warnings, loadWarns...)
	res.Warnings = append(res.Warnings, portWarns...)
	res.Files = append([]protocol.PayloadFile{{Path: "repo.yaml", Mode: 0o600, Data: payload}}, res.Files...)
	res.Secrets = refs
	res.Summary = fmt.Sprintf("%d profiles", len(profiles))

	if req.Trees {
		res.Trees = treeDecls(profiles, home, pp)
	}

	view := &protocol.View{Header: append(slices.Clone(Header), "remote")}
	for _, p := range profiles {
		view.Rows = append(view.Rows, append(Cells(p, home), p.Remote))
	}
	res.View = view
	return res, nil
}

// treeDecls offers every profile whose folder exists as a working tree: the core
// packs it when the user asked for it (`export --with-trees`). The add-on only
// declares id, label, folder and portable path; no tree bytes pass through here.
func treeDecls(profiles []Profile, home string, pp addonsdk.PortablePaths) []protocol.TreeDecl {
	var decls []protocol.TreeDecl
	for _, p := range profiles {
		path := p.Path(home)
		if fi, err := os.Lstat(path); err != nil || !fi.IsDir() {
			continue
		}
		enc, _ := pp.Encode(path)
		note := ""
		if p.Remote == "" {
			note = "no remote"
		}
		decls = append(decls, protocol.TreeDecl{
			ID:       p.Name(),
			Label:    strings.TrimSpace(p.Project + " " + p.Version),
			Path:     path,
			Portable: enc,
			Note:     note,
		})
	}
	return decls
}

// portableRepoYAML is the repo.yaml bytes to bundle: every profile's parent
// rewritten through pp.Encode (the work root token, `~`, or left absolute), done
// on the parsed node tree so comments and the spelling of every other scalar stay.
// A parent that stays absolute adds the warning `profile <name>: <path> is outside
// HOME and the work root; it stays absolute`. When no parent changes the input
// bytes are returned as they are. The encoder drops blank lines, so a rewritten
// payload is not line-for-line the user's file: the secret references must be
// computed from what this returns.
func portableRepoYAML(data []byte, pp addonsdk.PortablePaths) ([]byte, []string, error) {
	st, err := parse(data)
	if err != nil {
		return nil, nil, err
	}
	if st.seq == nil {
		return data, nil, nil
	}
	var warns []string
	changed := false
	for i, item := range st.seq.Content {
		if item.Kind != yamlio.MappingNode {
			continue
		}
		_, v, idx := yamlio.MapLookup(item, "parent")
		if idx < 0 {
			continue
		}
		parent, ok := scalarOf(v)
		if !ok || parent == "" {
			continue
		}
		abs := ExpandHome(parent, pp.Home)
		if !filepath.IsAbs(abs) {
			continue // not a usable parent; the entry is left as the user wrote it
		}
		enc, outside := pp.Encode(parent)
		if outside {
			warns = append(warns, fmt.Sprintf("profile %s: %s is outside HOME and the work root; it stays absolute",
				profileSubject(item, i), filepath.Join(abs, profileDir(item))))
			continue
		}
		if enc != parent {
			changed = yamlio.MapSetScalar(item, "parent", enc) || changed
		}
	}
	if !changed {
		return data, warns, nil
	}
	out, err := yamlio.Encode(st.doc)
	if err != nil {
		return nil, nil, fmt.Errorf("repo.yaml: %w", err)
	}
	return out, warns, nil
}

// profileDir is the dir value of a profile entry, "" when it has none.
func profileDir(item *yamlio.Node) string {
	if _, v, at := yamlio.MapLookup(item, "dir"); at >= 0 {
		if s, ok := scalarOf(v); ok {
			return s
		}
	}
	return ""
}

// profileSubject names a profile entry for a message: its alias, else its dir,
// else its position.
func profileSubject(item *yamlio.Node, i int) string {
	for _, key := range []string{"alias", "dir"} {
		if _, v, at := yamlio.MapLookup(item, key); at >= 0 {
			if s, ok := scalarOf(v); ok && s != "" {
				return s
			}
		}
	}
	return fmt.Sprintf("profiles[%d]", i)
}

// recentPayload is the history as a second payload file: recent.json with every
// key (an absolute checkout path) in portable form, so the picker keeps its
// recent-first order on the other machine (D-03). It is empty when there is no
// history, and a history that cannot be read is a warning, never a failure: it
// is a convenience.
func recentPayload(ctx addonsdk.Context, pp addonsdk.PortablePaths, res *protocol.ExportResult) []protocol.PayloadFile {
	r, err := LoadRecent(ctx.StateDir)
	if err != nil {
		res.Warnings = append(res.Warnings, "the recent-jump history was not exported: "+err.Error())
		return nil
	}
	if len(r.LastUsed) == 0 {
		return nil
	}
	out := Recent{Version: recentVersion, LastUsed: make(map[string]time.Time, len(r.LastUsed))}
	for path, at := range r.LastUsed {
		enc, _ := pp.Encode(path)
		if prev, dup := out.LastUsed[enc]; !dup || at.After(prev) {
			out.LastUsed[enc] = at
		}
	}
	body, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		res.Warnings = append(res.Warnings, "the recent-jump history was not exported: "+err.Error())
		return nil
	}
	return []protocol.PayloadFile{{Path: "recent.json", Mode: 0o600, Data: append(body, '\n')}}
}

// payloadSecretRefs says where the credentials sit in the repo.yaml bytes data:
// one reference per profile whose remote carries a password or token, naming the
// line of the `remote` value (the line that holds the credential, not the line
// where the profile starts) so the core, which scans the bytes it bundles, finds
// the same place and counts the credential once. It is computed from the bytes
// that are sent, never from the add-on's own file, so a payload that is rewritten
// before sending (Plan 03-08) gets references that match it. Entries Load would
// skip are covered too: a credential in a skipped entry is still in the file.
// The references never hold the credential.
func payloadSecretRefs(data []byte) ([]protocol.SecretRef, error) {
	st, err := parse(data)
	if err != nil {
		return nil, err
	}
	if st.seq == nil {
		return nil, nil
	}
	var refs []protocol.SecretRef
	for i, item := range st.seq.Content {
		if item.Kind != yamlio.MappingNode {
			continue
		}
		_, remote, idx := yamlio.MapLookup(item, "remote")
		if idx < 0 {
			continue
		}
		// An alias (`remote: *shared`) is a reference to a value written elsewhere:
		// the credential sits where the anchor is.
		if remote.Kind == yamlio.AliasNode && remote.Alias != nil {
			remote = remote.Alias
		}
		text, ok := scalarOf(remote)
		if !ok || !HasPassword(text) {
			continue
		}
		subject := ""
		for _, key := range []string{"alias", "dir"} {
			if _, v, at := yamlio.MapLookup(item, key); at >= 0 {
				if s, ok := scalarOf(v); ok && s != "" {
					subject = s
					break
				}
			}
		}
		if subject == "" {
			subject = fmt.Sprintf("profiles[%d]", i)
		}
		refs = append(refs, protocol.SecretRef{
			File:    "repo.yaml",
			Where:   fmt.Sprintf("line %d", remote.Line),
			Kind:    "url-credential",
			Subject: subject,
		})
	}
	return refs, nil
}
