package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// payloadSchema is the version of the rbt payload (the files Export sends and
// Import reads back).
const payloadSchema = 1

// cookiePayloadPath is where the rbt login cookie travels in a bundle, and the only
// path Import accepts for it.
const cookiePayloadPath = "cookies/rbtools-cookies"

// cookieFile is rbt's own login cookie file, relative to the home directory.
const cookieFile = ".rbtools-cookies"

// cookieMax caps the cookie file read for a bundle; a session jar is a few lines.
const cookieMax = 1 << 20

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Lifecycle = append(m.Lifecycle, protocol.LifecycleExport)
		h.Export = Export
	})
}

// Export is the add-on's `__export` handler (D-32): it hands the core everything
// the add-on knows, as the user has it: rbt.yaml (profiles, the default, links),
// rbt.reviews.yaml (bugs and review request aliases) and state.json (the repos
// where the link offer was declined). Each file travels byte for byte; a missing
// file is simply not sent, and a file that is there but does not parse fails the
// call, because a bundle without the user's profiles would look complete and not
// be. state.json is the exception: it is a convenience, so a bad one is a warning.
//
// A profile's api_token travels only when the user asked for it (D-28): with the
// protocol.ExportExtraRbtTokens extra, rbt.yaml is sent as stored and each token
// is declared as a secret at its line of the bytes sent, so the core's report and
// `inspect` name it and `inspect` masks it; the bundle is encrypted. Without the
// extra every non-blank api_token is sent as "" (redactTokens) with one warning
// per profile; a file without a token is still sent byte for byte.
//
// rbt's login cookie travels only when the user asked for it (D-31): with the
// protocol.ExportExtraRbtCookies extra, ~/.rbtools-cookies is packed as
// cookies/rbtools-cookies, mode 0600, and declared as a secret so the core's report
// and `inspect` name it. Without the extra the cookie file is never opened. Extras
// the add-on does not know are ignored.
//
// Extra options that look like secrets (--password, --token ...) are declared as
// secrets of rbt.yaml at their line of the payload. The secret references, the
// summary and the view never carry a value: the view lists profiles, links and
// requests without their extra options or tokens.
func Export(ctx addonsdk.Context, req protocol.ExportRequest) (protocol.ExportResult, error) {
	home := req.Home
	if home == "" || !filepath.IsAbs(home) {
		return protocol.ExportResult{}, errors.New("export request carries no absolute home directory")
	}
	if ctx.AddonConfig == "" {
		return protocol.ExportResult{}, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	res := protocol.ExportResult{Schema: 1, PayloadSchema: payloadSchema, Files: []protocol.PayloadFile{}}
	cfgDir := ctx.ConfigDir
	if cfgDir == "" {
		cfgDir = filepath.Dir(ctx.AddonConfig)
	}

	var file File
	var recs Records

	data, found, err := readPayload(ctx.AddonConfig, "rbt.yaml")
	if err != nil {
		return protocol.ExportResult{}, err
	}
	if found {
		doc, _, err := parseDoc(data)
		if err != nil {
			return protocol.ExportResult{}, err
		}
		if doc != nil {
			m, err := buildModel(doc.Content[0])
			if err != nil {
				return protocol.ExportResult{}, err
			}
			file = m.file
			res.Warnings = append(res.Warnings, m.warns...)
			if slices.Contains(req.Extras, protocol.ExportExtraRbtTokens) {
				res.Secrets = append(res.Secrets, tokenSecretRefs(data)...)
			} else {
				var names []string
				if data, names, err = redactTokens(data); err != nil {
					return protocol.ExportResult{}, err
				}
				for _, name := range names {
					res.Warnings = append(res.Warnings, "api_token of rbt profile "+name+" left out; export --with-rbt-tokens to include it")
				}
				if len(names) > 0 {
					// The redacted bytes were re-encoded: lines can move (a blank
					// line is not kept), and a reference must name a line of
					// what is sent.
					if m, err = modelOf(data); err != nil {
						return protocol.ExportResult{}, err
					}
				}
			}
			res.Secrets = append(res.Secrets, extraSecretRefs(m)...)
		}
		res.Files = append(res.Files, protocol.PayloadFile{Path: "rbt.yaml", Mode: 0o600, Data: data})
	}

	data, found, err = readPayload(filepath.Join(cfgDir, recordsFile), recordsFile)
	if err != nil {
		return protocol.ExportResult{}, err
	}
	if found {
		doc, _, err := parseDocFor(recordsFile, data)
		if err != nil {
			return protocol.ExportResult{}, err
		}
		if doc != nil {
			m, err := buildRecModel(doc.Content[0])
			if err != nil {
				return protocol.ExportResult{}, err
			}
			recs = m.records()
			res.Warnings = append(res.Warnings, m.warns...)
		}
		res.Files = append(res.Files, protocol.PayloadFile{Path: recordsFile, Mode: 0o600, Data: data})
	}

	if ctx.StateDir != "" {
		data, found, err = readPayload(statePath(ctx.StateDir), "state.json")
		if err == nil && found {
			_, err = parseState(data) // a file this add-on could not read back is not worth sending
		}
		switch {
		case err != nil:
			res.Warnings = append(res.Warnings, "the link-offer memory was not exported: "+err.Error())
		case found:
			res.Files = append(res.Files, protocol.PayloadFile{Path: "state.json", Mode: 0o600, Data: data})
		}
	}

	res.Summary = fmt.Sprintf("%d profiles, %d links, %d review requests, %d bugs",
		len(file.Profiles), len(file.Links), len(recs.Requests), len(recs.Bugs))

	if slices.Contains(req.Extras, protocol.ExportExtraRbtCookies) {
		jar, err := fsutil.ReadResolved(filepath.Join(home, cookieFile), cookieMax)
		switch {
		case errors.Is(err, os.ErrNotExist):
			res.Warnings = append(res.Warnings, "no rbt cookie file at ~/"+cookieFile+"; nothing packed")
		case err != nil:
			// The user asked for the cookie: not packing it silently would be worse
			// than stopping.
			return protocol.ExportResult{}, fmt.Errorf("read ~/%s: %w", cookieFile, err)
		default:
			res.Files = append(res.Files, protocol.PayloadFile{Path: cookiePayloadPath, Mode: 0o600, Data: jar})
			res.Secrets = append(res.Secrets, protocol.SecretRef{File: cookiePayloadPath, Where: "file", Kind: "cookie", Subject: "rbt cookies"})
			res.Summary += ", rbt cookies"
		}
	}

	res.View = exportView(file, recs, slices.Contains(req.Extras, protocol.ExportExtraRbtTokens), &res)
	return res, nil
}

// readPayload reads one of the add-on's files for a bundle: symlinks resolved, at
// most ExportMaxFileBytes. A missing file is found=false.
func readPayload(path, label string) (data []byte, found bool, err error) {
	data, err = fsutil.ReadResolved(path, protocol.ExportMaxFileBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", label, err)
	}
	return data, true, nil
}

// extraSecretRefs declares each extra option of a profile whose name suggests a
// secret (secretLooking) as a secret of rbt.yaml, at the line of that list item in
// the bytes that are sent. Entries Load would skip are covered too: a secret in an
// ignored entry is still in the file. A reference never holds the value.
func extraSecretRefs(m *model) []protocol.SecretRef {
	var refs []protocol.SecretRef
	for i, e := range m.entries {
		if e.node == nil || e.node.Kind != yamlio.MappingNode {
			continue
		}
		_, extra, idx := yamlio.MapLookup(e.node, "extra")
		if idx < 0 || extra.Kind != yamlio.SequenceNode {
			continue
		}
		subject := fmt.Sprintf("profiles[%d]", i)
		if _, v, at := yamlio.MapLookup(e.node, "name"); at >= 0 {
			if s, ok := scalarOf(v); ok && s != "" {
				subject = s
			}
		}
		for _, it := range extra.Content {
			if text, ok := scalarOf(it); ok && secretLooking(text) {
				refs = append(refs, protocol.SecretRef{
					File: "rbt.yaml", Where: fmt.Sprintf("line %d", it.Line),
					Kind: "extra-option", Subject: subject,
				})
			}
		}
	}
	return refs
}

// exportView is the table the user sees before the bundle is written: one row per
// profile, link and review request. It carries no extra option, no token and no
// cookie: a profile with a token says only whether it travels (withTokens). A
// table past protocol.ViewMaxRows is cut and says so.
func exportView(file File, recs Records, withTokens bool, res *protocol.ExportResult) *protocol.View {
	v := &protocol.View{Header: []string{"kind", "name", "server", "detail"}}
	for _, p := range file.Profiles {
		var detail []string
		if p.Name == file.Default {
			detail = append(detail, "default")
		}
		if n := len(p.Extra); n > 0 {
			detail = append(detail, countOf(n, "extra option", "extra options"))
		}
		switch {
		case p.APIToken == "":
		case withTokens:
			detail = append(detail, "api token")
		default:
			detail = append(detail, "api token left out")
		}
		v.Rows = append(v.Rows, []string{"profile", p.Name, p.Server, strings.Join(detail, ", ")})
	}
	for _, l := range file.Links {
		v.Rows = append(v.Rows, []string{"link", l.Repo, "", "uses " + l.Profile})
	}
	for _, q := range recs.Requests {
		detail := fmt.Sprintf("#%d", q.ID)
		if len(q.Bugs) > 0 {
			detail += ", " + strings.Join(q.Bugs, ", ")
		}
		v.Rows = append(v.Rows, []string{"request", q.Alias, q.Server, detail})
	}
	if len(v.Rows) > protocol.ViewMaxRows {
		v.Rows = v.Rows[:protocol.ViewMaxRows]
		res.Warnings = append(res.Warnings, fmt.Sprintf("the list shows the first %d rows; the bundle holds all of them", protocol.ViewMaxRows))
	}
	return v
}

// modelOf parses rbt.yaml bytes into a model; nil bytes or a comment-only file is
// an empty model.
func modelOf(data []byte) (*model, error) {
	doc, _, err := parseDoc(data)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return &model{}, nil
	}
	return buildModel(doc.Content[0])
}

// tokenItems calls fn for each api_token of a profile entry in rbt.yaml whose
// value is not blank, entries Load would skip included (a token in an ignored
// entry is still in the file). name is the entry's name, or profiles[i] when it
// has none; v is the value node. A blank value is an empty or null scalar.
func tokenItems(root *yamlio.Node, fn func(name string, v *yamlio.Node)) {
	_, seq, idx := yamlio.MapLookup(root, "profiles")
	if idx < 0 || seq.Kind != yamlio.SequenceNode {
		return
	}
	for i, item := range seq.Content {
		if item.Kind != yamlio.MappingNode {
			continue
		}
		name := fmt.Sprintf("profiles[%d]", i)
		if _, v, at := yamlio.MapLookup(item, "name"); at >= 0 {
			if s, ok := scalarOf(v); ok && s != "" {
				name = matcher.Sanitize(s)
			}
		}
		for j := 0; j+1 < len(item.Content); j += 2 {
			k, v := item.Content[j], item.Content[j+1]
			if k.Value != "api_token" {
				continue
			}
			if s, ok := scalarOf(v); ok && s == "" {
				continue
			}
			fn(name, v)
		}
	}
}

// redactTokens blanks every non-blank api_token of a profile in rbt.yaml (D-28)
// and returns the bytes to send with the names of the profiles whose token was
// left out, in file order. A file with no such token comes back unchanged, byte
// for byte; otherwise the node tree is re-encoded, which keeps comments (also the
// one on the token line) but not blank lines. A file that does not parse is an
// error.
func redactTokens(data []byte) (out []byte, names []string, err error) {
	doc, _, err := parseDoc(data)
	if err != nil || doc == nil {
		return data, nil, err
	}
	tokenItems(doc.Content[0], func(name string, v *yamlio.Node) {
		v.Kind = yamlio.ScalarNode
		v.Tag = "!!str"
		v.Value = ""
		v.Style = 0
		v.Content = nil
		v.Alias = nil
		v.Anchor = ""
		names = append(names, name)
	})
	if len(names) == 0 {
		return data, nil, nil
	}
	out, err = yamlio.Encode(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("leave the api_token out of rbt.yaml: %w", err)
	}
	return out, names, nil
}

// tokenSecretRefs declares each non-blank api_token of a profile in data, the
// rbt.yaml bytes that are sent, as a secret at its line (T-04.4-31). A reference
// never holds the value. Bytes that do not parse declare nothing: Export has
// parsed them already.
func tokenSecretRefs(data []byte) []protocol.SecretRef {
	doc, _, err := parseDoc(data)
	if err != nil || doc == nil {
		return nil
	}
	var refs []protocol.SecretRef
	tokenItems(doc.Content[0], func(name string, v *yamlio.Node) {
		refs = append(refs, protocol.SecretRef{
			File: "rbt.yaml", Where: fmt.Sprintf("line %d", v.Line),
			Kind: "token", Subject: "rbt api_token (profile " + name + ")",
		})
	})
	return refs
}
