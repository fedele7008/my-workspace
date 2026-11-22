package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// payloadSchema is the version of the repo payload (the files Export sends and
// Import will read back).
const payloadSchema = 1

// Export is the add-on's `__export` handler: it hands the core repo.yaml for a
// migration bundle. The file travels byte for byte; the profiles it holds are
// decoded from those same bytes, so the summary, the view and the secret
// references describe exactly what was sent. A missing repo.yaml is no files and
// `0 profiles`; a repo.yaml that cannot be read or does not parse fails the call,
// because a bundle without the user's profiles would look complete and not be.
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
	refs, err := payloadSecretRefs(data)
	if err != nil {
		return protocol.ExportResult{}, err
	}
	res.Warnings = append(res.Warnings, loadWarns...)
	res.Files = append(res.Files, protocol.PayloadFile{Path: "repo.yaml", Mode: 0o600, Data: data})
	res.Secrets = refs
	res.Summary = fmt.Sprintf("%d profiles", len(profiles))

	view := &protocol.View{Header: append(slices.Clone(Header), "remote")}
	for _, p := range profiles {
		view.Rows = append(view.Rows, append(Cells(p, home), p.Remote))
	}
	res.View = view
	return res, nil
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
