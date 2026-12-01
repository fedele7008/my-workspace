package kubeaddon

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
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

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Lifecycle = append(m.Lifecycle, protocol.LifecycleImport)
		h.Import = Import
	})
}

// kubeBundle is the kube part of a bundle, decoded and checked; nothing is
// written yet.
type kubeBundle struct {
	// found is set when the bundle has a kube.yaml.
	found bool
	// reg is the bundle's registry with every kubeconfig path placed on this
	// machine: a pointed path decoded (PortablePaths), a copied one set to
	// <config>/kube/<name>.yaml.
	reg Registry
	// nodes maps a cluster name to its entry node, paths placed, comments kept.
	nodes map[string]*yamlio.Node
	// copies maps a cluster name to the bytes of its copied kubeconfig.
	copies map[string][]byte
}

// Import is the add-on's `__import` handler (D-20). Everything is decoded and
// checked first; a payload path other than kube.yaml or kube/<name>.yaml with
// a valid cluster name, a copy no copied entry of the bundle's registry owns,
// a copy that is not a kubeconfig, or a registry that breaks a rule of
// kube.yaml fails the call before anything is written.
//
//   - A cluster whose name is new is added as exported: production flag (an
//     absent one stays absent, which is production), color, policy, context,
//     pinned, bar the rules below. A name this machine already has is kept and reported
//     `kept local entry`, naming the fields that differ. A new copied cluster
//     whose copy's name is taken by a different file is skipped with a
//     warning: an entry over it would label a file the bundle never saw.
//   - A global policy key this machine does not have is added; one it has is
//     kept. A key that would lower what the guard does here (the local global
//     map, then the built-in table) is skipped and reported, and so is such a
//     key in a new cluster's own policy (B-WR-02): an absent key is not
//     neutral, the built-in table applies.
//   - A new pointed entry at ~/.kube/config is skipped: kc --global replaces
//     that path (B-CR-01).
//   - A new pointed entry marked production: false keeps the mark only when
//     its file here selects the server the bundle recorded for its context;
//     otherwise it is imported as production, with the prod off hint
//     (B-WR-03).
//   - A copied kubeconfig is written under <config>/kube (0700) with mode 0600,
//     created with O_EXCL through os.Root: a file already there is never
//     overwritten (identical bytes are reported unchanged, others kept).
//   - A pointed path is kept as a path; one that does not exist here is
//     flagged with the `<kube> add NAME NEWPATH` fix.
//   - kube.yaml is changed through editRegistry, after a copy of it went into
//     req.BackupDir, and the prompt index is rewritten afterwards. A dry run
//     computes the same lines and writes nothing.
//
// A second import of the same bundle changes nothing.
func Import(ctx addonsdk.Context, req protocol.ImportRequest) (protocol.ImportResult, error) {
	res := protocol.ImportResult{Schema: 1, Changes: []protocol.Change{}}
	home := req.Target.Home
	if home == "" || !filepath.IsAbs(home) {
		return res, errors.New("import request carries no absolute target home directory")
	}
	if ctx.AddonConfig == "" {
		return res, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	if req.PayloadSchema > payloadSchema {
		return res, fmt.Errorf("the bundle's kube payload has schema %d; this add-on reads %d", req.PayloadSchema, payloadSchema)
	}
	a := &App{Ctx: ctx, Stdout: io.Discard, Stderr: io.Discard, Home: home, StateDir: ctx.StateDir, Getenv: os.Getenv}
	cfgDir := a.configDir()
	if !filepath.IsAbs(cfgDir) {
		return res, errors.New("the config dir is not an absolute path")
	}
	b, err := decodeBundle(req.Files, home, cfgDir)
	if err != nil {
		return res, err
	}
	if !b.found {
		return res, nil
	}
	if !req.DryRun && req.BackupDir == "" {
		return res, errors.New("no backup folder; refusing to change files")
	}

	if req.DryRun {
		return res, planImport(a, req, b, &res)
	}

	var m merge
	var created []string
	err = a.editRegistry(func(r *Registry, root *yamlio.Node) error {
		m = mergeInto(a, *r, root, b)
		for _, w := range m.writes {
			written, err := importCopyFn(cfgDir, w.name, b.copies[w.name])
			if err != nil {
				return fmt.Errorf("write the copy of %s: %w", w.name, err)
			}
			if !written {
				// Something took the name since the merge looked. The new
				// entry would label that file (B-IN-01): fail, and the
				// copies written so far are removed below.
				return fmt.Errorf("%s's copy appeared meanwhile; import again", w.name)
			}
			created = append(created, copyPath(cfgDir, w.name))
		}
		if !m.changed {
			return errUnchanged
		}
		return backUp(req, ctx.AddonConfig, registryPayload, &res)
	})
	if err != nil && !errors.Is(err, errUnchanged) {
		// kube.yaml kept its old state: the copies written for it belong to
		// nothing.
		for _, p := range created {
			_ = os.Remove(p)
		}
		return res, err
	}
	res.Changes = append(res.Changes, m.changes...)
	res.Warnings = append(res.Warnings, m.warnings...)
	if err := syncPromptIndex(a.StateDir, home, func() Registry {
		r, err := LoadRegistry(ctx.AddonConfig)
		if err != nil {
			return Registry{}
		}
		return r
	}); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("prompt index not updated; run '%s status' to retry", a.name("kube")))
	}
	return res, nil
}

// importCopyFn writes a copy for Import (importCopy); a test replaces it to
// stage a file that appears between the merge and the write.
var importCopyFn = importCopy

// noteDiffers is the report note of a copy that is kept because a file
// already stands at its name.
const noteDiffers = "your file differs; not overwritten"

// errUnchanged ends an editRegistry callback that changed nothing, so
// kube.yaml is not rewritten (re-encoding would drop blank lines).
var errUnchanged = errors.New("kube.yaml unchanged")

// planImport is the dry run: the merge against kube.yaml as it is now (or an
// empty one), checked the way a real run checks it, with nothing written.
func planImport(a *App, req protocol.ImportRequest, b kubeBundle, res *protocol.ImportResult) error {
	data, err := fsutil.ReadResolved(a.Ctx.AddonConfig, RegistryMax)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("kube.yaml: %w", err)
	}
	doc, fresh, err := registryDoc(data)
	if err != nil {
		return err
	}
	cur := Registry{Schema: registrySchema}
	if !fresh {
		if cur, err = parseRegistry(data); err != nil {
			return err
		}
	}
	m := mergeInto(a, cur, doc.Content[0], b)
	if m.changed {
		out, err := yamlio.Encode(doc)
		if err != nil {
			return err
		}
		if _, err := parseRegistry(out); err != nil {
			return err
		}
		if len(data) > 0 {
			res.BackedUp = append(res.BackedUp, registryPayload)
		}
	}
	res.Changes = append(res.Changes, m.changes...)
	res.Warnings = append(res.Warnings, m.warnings...)
	return nil
}

// decodeBundle reads the kube payload files. Only kube.yaml and
// kube/<name>.yaml with a valid cluster name are accepted; anything else
// refuses the whole import, since a bundle that names other paths was not
// written by this add-on.
func decodeBundle(files []protocol.PayloadFile, home, cfgDir string) (kubeBundle, error) {
	b := kubeBundle{nodes: map[string]*yamlio.Node{}, copies: map[string][]byte{}}
	var regData []byte
	for _, f := range files {
		shown := matcher.Sanitize(f.Path)
		if f.Path == registryPayload {
			if b.found {
				return b, errors.New("refusing the bundle: kube.yaml is in it twice")
			}
			b.found, regData = true, f.Data
			continue
		}
		name, ok := strings.CutPrefix(f.Path, copiesDirName+"/")
		if ok {
			name, ok = strings.CutSuffix(name, ".yaml")
		}
		if !ok || !clusterNamePattern.MatchString(name) {
			return b, fmt.Errorf("refusing the bundle: %q is not a kube file", shown)
		}
		if _, dup := b.copies[name]; dup {
			return b, fmt.Errorf("refusing the bundle: %q is in it twice", shown)
		}
		if len(f.Data) > protocol.ExportMaxFileBytes {
			return b, fmt.Errorf("refusing the bundle: %q is larger than %s", shown, mib(protocol.ExportMaxFileBytes))
		}
		if _, err := ParseKubeconfig(f.Data); err != nil {
			return b, fmt.Errorf("refusing the bundle: %q is not a kubeconfig", shown)
		}
		b.copies[name] = f.Data
		if b.copies[name] == nil {
			b.copies[name] = []byte{}
		}
	}
	if !b.found {
		if len(b.copies) > 0 {
			return b, errors.New("refusing the bundle: kubeconfig copies without kube.yaml")
		}
		return b, nil
	}
	reg, nodes, err := placeRegistry(regData, addonsdk.PortablePaths{Home: home}, cfgDir)
	if err != nil {
		return b, err
	}
	b.reg, b.nodes = reg, nodes
	for name := range b.copies {
		if c, ok := findCluster(reg, name); !ok || !c.Copied {
			return b, fmt.Errorf("refusing the bundle: kube/%s.yaml belongs to no copied cluster", name)
		}
	}
	return b, nil
}

// placeRegistry decodes the bundle's kube.yaml and puts every kubeconfig path
// on this machine: a copied entry's path becomes copyPath(cfgDir, name), a
// pointed one is decoded with pp. The result must pass every rule of
// kube.yaml (checkRegistry). An empty file is an empty registry.
func placeRegistry(data []byte, pp addonsdk.PortablePaths, cfgDir string) (Registry, map[string]*yamlio.Node, error) {
	nodes := map[string]*yamlio.Node{}
	doc, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return Registry{}, nil, fmt.Errorf("bundle kube.yaml: %w", err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return Registry{Schema: registrySchema}, nodes, nil
	}
	root := doc.Content[0]
	if root.Kind != yamlio.MappingNode {
		return Registry{}, nil, errors.New("bundle kube.yaml: the top level must be a mapping")
	}
	if _, seq, idx := yamlio.MapLookup(root, "clusters"); idx >= 0 && seq.Kind == yamlio.SequenceNode {
		for _, item := range seq.Content {
			_, n, i := yamlio.MapLookup(item, "name")
			if i < 0 || n.Kind != yamlio.ScalarNode || !clusterNamePattern.MatchString(n.Value) {
				continue // checkRegistry names it below
			}
			name := n.Value
			nodes[name] = item
			if _, cp, j := yamlio.MapLookup(item, "copied"); j >= 0 && cp.Kind == yamlio.ScalarNode && cp.Tag == "!!bool" && cp.Value == "true" {
				yamlio.MapSetScalar(item, "kubeconfig", copyPath(cfgDir, name))
				continue
			}
			_, kc, j := yamlio.MapLookup(item, "kubeconfig")
			if j < 0 || kc.Kind != yamlio.ScalarNode {
				continue
			}
			abs, ok := pp.Decode(kc.Value)
			if !ok {
				return Registry{}, nil, fmt.Errorf("bundle kube.yaml: the kubeconfig of %s cannot be placed here", name)
			}
			yamlio.MapSetScalar(item, "kubeconfig", abs)
		}
	}
	out, err := yamlio.Encode(doc)
	if err != nil {
		return Registry{}, nil, err
	}
	reg, ps := decodeRegistry(out)
	if len(ps) > 0 {
		return Registry{}, nil, fmt.Errorf("bundle %w", registryError(ps[0]))
	}
	return reg, nodes, nil
}

// merge is the outcome of merging a bundle into kube.yaml.
type merge struct {
	changes  []protocol.Change
	warnings []string
	// changed is set when the registry tree was changed.
	changed bool
	// writes are the copies to create; at is the index of their line in
	// changes.
	writes []copyWrite
}

type copyWrite struct {
	name string
	at   int
}

func (m *merge) add(action, kind, subject, note string) int {
	m.changes = append(m.changes, protocol.Change{Action: action, Kind: kind, Subject: subject, Note: note})
	return len(m.changes) - 1
}

// mergeInto merges the bundle into cur and its tree root, existing wins. It
// changes only root; it decides which copies to write but writes none.
func mergeInto(a *App, cur Registry, root *yamlio.Node, b kubeBundle) merge {
	var m merge
	kube := a.name("kube")
	cfgDir := a.configDir()

	// global is the global policy as the merge leaves it so far: each key is
	// judged against what the guard does with the keys already added.
	global := maps.Clone(cur.Policy)
	if global == nil {
		global = map[string]string{}
	}
	relaxed := false
	keys := slices.Sorted(maps.Keys(b.reg.Policy))
	for _, k := range keys {
		want := b.reg.Policy[k]
		have, ok := cur.Policy[k]
		switch {
		case !ok:
			if before, weaker := relaxes(global, nil, k, want); weaker {
				// B-WR-02: an absent key is not neutral, the built-in
				// table applies; a weaker bundle key would lower the guard
				// for every production cluster here.
				m.add("skip", "policy", "policy "+k, fmt.Sprintf(noteRelaxes, before))
				relaxed = true
				continue
			}
			addPolicy(root, k, want)
			global[k] = want
			m.changed = true
			m.add("add", "policy", "policy "+k, want)
		case have == want:
			m.add("same", "policy", "policy "+k, "")
		default:
			m.add("keep", "policy", "policy "+k, fmt.Sprintf("kept your %s; bundle had %s", have, want))
		}
	}

	for _, bc := range b.reg.Clusters {
		why := "" // set when a non-production entry is imported as production
		entry, local := findCluster(cur, bc.Name)
		if local {
			if diff := clusterDiff(entry, bc); len(diff) > 0 {
				m.add("keep", "cluster", bc.Name, "kept local entry; differs in "+strings.Join(diff, ", "))
			} else {
				m.add("same", "cluster", bc.Name, "")
				local = false // the entry is the bundle's: its file is checked below
			}
		} else {
			if !bc.Copied && leadsTo(bc.Kubeconfig, globalConfig(a.Home)) {
				// kc --global turns ~/.kube/config into a link to another
				// cluster's file: the entry would then name that file
				// (B-CR-01).
				m.add("skip", "cluster", bc.Name, fmt.Sprintf("it is ~/.kube/config, which %s --global replaces", a.name("switch")))
				m.warnings = append(m.warnings, fmt.Sprintf("%s: register a copy: %s add %s ~/.kube/config --copy", bc.Name, kube, bc.Name))
				continue
			}
			if bc.Copied && !copyFits(copyPath(cfgDir, bc.Name), b.copies[bc.Name]) {
				// A file of the user's own already has the copy's name: an
				// entry over it would label a file the bundle never saw.
				m.add("skip", "cluster", bc.Name, "a different file has its copy's name")
				m.warnings = append(m.warnings, fmt.Sprintf("%s: %s/%s.yaml is not its copy", bc.Name, copiesDirName, bc.Name),
					bc.Name+": move that file away and import again")
				continue
			}
			node := cleanNode(b.nodes[bc.Name])
			if dropRelaxing(&m, node, bc, global) {
				relaxed = true
			}
			note := ""
			if !bc.Copied && !bc.IsProduction() {
				if why = nonProdMismatch(bc); why != "" {
					// B-WR-03: the path may hold another cluster here;
					// absent is production.
					yamlio.MapDelete(node, "production")
					note = "imported as production"
				}
			}
			yamlio.SeqAppend(clusterSeq(root), node)
			m.changed = true
			m.add("add", "cluster", bc.Name, note)
			entry = bc
		}

		data, hasCopy := b.copies[bc.Name]
		fix := fmt.Sprintf("%s: fix with: %s add %s NEWPATH", bc.Name, kube, bc.Name)
		switch {
		case hasCopy && (!entry.Copied || filepath.Clean(entry.Kubeconfig) != copyPath(cfgDir, bc.Name)):
			m.add("keep", "kubeconfig", bc.Name+" kubeconfig", "your entry has its own file")
		case hasCopy:
			dst := copyPath(cfgDir, bc.Name)
			switch existing, err := os.Lstat(dst); {
			case errors.Is(err, fs.ErrNotExist):
				m.writes = append(m.writes, copyWrite{name: bc.Name, at: m.add("add", "kubeconfig", bc.Name+" kubeconfig", "")})
			case err == nil && existing.Mode().IsRegular() && sameBytes(dst, data):
				m.add("same", "kubeconfig", bc.Name+" kubeconfig", "")
			default:
				m.add("keep", "kubeconfig", bc.Name+" kubeconfig", noteDiffers)
			}
		case local:
		case bc.Copied:
			if _, err := os.Lstat(copyPath(cfgDir, bc.Name)); err != nil {
				m.warnings = append(m.warnings, bc.Name+": the bundle has no copy of its kubeconfig", fix)
			}
		default:
			if _, err := os.Stat(bc.Kubeconfig); err != nil {
				m.warnings = append(m.warnings, fmt.Sprintf("%s: %s is missing", bc.Name, matcher.Sanitize(collapseHome(bc.Kubeconfig, a.Home))), fix)
			}
		}
		if why != "" {
			m.warnings = append(m.warnings, bc.Name+": imported as production"+why,
				fmt.Sprintf("%s: once it is right: %s prod off %s", bc.Name, kube, bc.Name))
		}
	}
	if relaxed {
		m.warnings = append(m.warnings, "some policy keys were not imported: they relax the guard here",
			"add them by hand if you mean them: my-workspace config edit kube")
	}
	return m
}

// nonProdMismatch is why the non-production mark of bc, a pointed entry of
// the bundle, cannot be kept on this machine, as the tail of "imported as
// production...", or "" when its file here selects the server the bundle
// recorded for its context (B-WR-03). The same path can hold another
// cluster's kubeconfig here, and the mark would then cover that cluster.
func nonProdMismatch(bc Cluster) string {
	data, err := readKubeconfig(bc.Kubeconfig)
	if err != nil {
		return " until its file is checked here"
	}
	if bc.Server == "" {
		return ": the bundle recorded no server"
	}
	k, err := ParseKubeconfig(data)
	if err != nil {
		return ": its file here is not a kubeconfig"
	}
	server, ok := k.ServerOf(bc.Context)
	switch {
	case !ok:
		return ": its file here lacks its context"
	case server != bc.Server:
		return ": its file here has another server"
	}
	return ""
}

// noteRelaxes is the report note of a bundle policy key that is not added
// because it is weaker than the action the guard uses here (B-WR-02).
const noteRelaxes = "weaker than %s here; add it by hand if meant"

// dropRelaxing removes from node, a new cluster's entry, every policy key of
// bc that relaxes the guard for it compared with the global policy global and
// the built-in table, and reports each as skipped. It reports whether it
// dropped any.
func dropRelaxing(m *merge, node *yamlio.Node, bc Cluster, global map[string]string) bool {
	_, pol, idx := yamlio.MapLookup(node, "policy")
	if idx < 0 || pol.Kind != yamlio.MappingNode || len(bc.Policy) == 0 {
		return false
	}
	own := map[string]string{}
	dropped := false
	for _, k := range slices.Sorted(maps.Keys(bc.Policy)) {
		if before, weaker := relaxes(global, own, k, bc.Policy[k]); weaker {
			yamlio.MapDelete(pol, k)
			m.add("skip", "policy", bc.Name+" policy "+k, fmt.Sprintf(noteRelaxes, before))
			dropped = true
			continue
		}
		own[k] = bc.Policy[k]
	}
	if len(pol.Content) == 0 {
		yamlio.MapDelete(node, "policy")
	}
	return dropped
}

// relaxes reports whether setting policy key to action lowers the action the
// guard takes for any call the key decides, and the action it lowers. The
// guard's lookup (effectiveAction) is run before and after the key is added,
// with the global map global and, for a cluster's own key, its map cluster
// (nil for a global key): for the key's verb path, for every sub-verb of a
// group word, and for a group call whose sub-verb the scan cannot tell
// (SubUnsure). A key that does not parse counts as lowering.
func relaxes(global, cluster map[string]string, key, action string) (Action, bool) {
	words := strings.Fields(key)
	if len(words) == 0 {
		return Confirm, true
	}
	if _, ok := parseAction(action); !ok {
		return Confirm, true
	}
	scans := []ScanResult{{Verb: words}}
	if subs, group := kubectlGroups[words[0]]; group {
		if len(words) == 1 {
			for _, sub := range subs {
				scans = append(scans, ScanResult{Verb: []string{words[0], sub}})
			}
		}
		scans = append(scans, ScanResult{Verb: words[:1], SubUnsure: true})
	}
	with := func(m map[string]string) map[string]string {
		out := maps.Clone(m)
		if out == nil {
			out = map[string]string{}
		}
		out[key] = action
		return out
	}
	lookup := func(g, c map[string]string, s ScanResult) Action {
		path, class := Classify(s)
		reg := Registry{Policy: g}
		if cluster == nil {
			return effectiveAction(reg, nil, path, class, s)
		}
		return effectiveAction(reg, &Cluster{Policy: c}, path, class, s)
	}
	for _, s := range scans {
		var before, after Action
		if cluster == nil {
			before, after = lookup(global, nil, s), lookup(with(global), nil, s)
		} else {
			before, after = lookup(global, cluster, s), lookup(global, with(cluster), s)
		}
		if after < before {
			return before, true
		}
	}
	return Confirm, false
}

// copyFits reports whether a new copied entry may take the name dst: nothing
// stands there yet, or a regular file with exactly the bundle's bytes (data;
// nil when the bundle has no copy, which only an empty name fits).
func copyFits(dst string, data []byte) bool {
	fi, err := os.Lstat(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err == nil && data != nil && fi.Mode().IsRegular() && sameBytes(dst, data)
}

// clusterDiff names the fields, by their kube.yaml keys, in which two entries
// of the same name differ. It never prints a value.
func clusterDiff(have, want Cluster) []string {
	var out []string
	if filepath.Clean(have.Kubeconfig) != filepath.Clean(want.Kubeconfig) {
		out = append(out, "kubeconfig")
	}
	if have.Context != want.Context {
		out = append(out, "context")
	}
	if have.Server != want.Server {
		out = append(out, "server")
	}
	if have.Pinned != want.Pinned {
		out = append(out, "pinned")
	}
	if have.Copied != want.Copied {
		out = append(out, "copied")
	}
	if have.IsProduction() != want.IsProduction() {
		out = append(out, "production")
	}
	if have.Color != want.Color {
		out = append(out, "color")
	}
	if !maps.Equal(have.Policy, want.Policy) {
		out = append(out, "policy")
	}
	return out
}

// addPolicy sets key to action in root's global policy map, creating the map
// when it is missing or null.
func addPolicy(root *yamlio.Node, key, action string) {
	_, v, idx := yamlio.MapLookup(root, "policy")
	if idx < 0 || v.Kind != yamlio.MappingNode {
		v = yamlio.NewMapping()
		if idx >= 0 {
			root.Content[idx+1] = v
		} else {
			root.Content = append(root.Content, yamlio.NewScalar("policy"), v)
		}
	}
	v.Style &^= yamlio.FlowStyle
	v.Content = append(v.Content, yamlio.NewScalar(key), yamlio.NewScalar(action))
}

// cleanNode is a deep copy of n without its positions, so it encodes as a
// node of the tree it joins.
func cleanNode(n *yamlio.Node) *yamlio.Node {
	if n == nil {
		return nil
	}
	c := *n
	c.Line, c.Column = 0, 0
	c.Content = make([]*yamlio.Node, len(n.Content))
	for i, k := range n.Content {
		c.Content[i] = cleanNode(k)
	}
	return &c
}

// sameBytes reports whether the regular file at path holds exactly data.
func sameBytes(path string, data []byte) bool {
	have, err := fsutil.ReadOwnedRegular(path, protocol.ExportMaxFileBytes)
	return err == nil && bytes.Equal(have, data)
}

// backUp copies the file about to change into the import's backup folder and
// notes it. A file that is not there yet needs no copy.
func backUp(req protocol.ImportRequest, path, rel string, res *protocol.ImportResult) error {
	resolved, err := fsutil.ResolveForWrite(path)
	if err != nil {
		return err
	}
	done, err := addonsdk.BackupFile(req.BackupDir, resolved, rel)
	if err != nil {
		return err
	}
	if done {
		res.BackedUp = append(res.BackedUp, rel)
	}
	return nil
}

// importCopy writes data as the copy of cluster name, <cfgDir>/kube/<name>.yaml,
// only when nothing stands at that name: not a file, not a directory, not a
// symlink, not even a dangling one. The folder is made 0700 (privateDir) and
// opened as an os.Root, so the name cannot reach outside it; the file is
// created with O_CREATE|O_EXCL, so a file or link that is there, or appears
// after the merge looked, is never followed, truncated or replaced. It gets
// mode 0600 before any byte is written. A half-written file this call created
// is removed again. written reports whether it created the file.
func importCopy(cfgDir, name string, data []byte) (written bool, err error) {
	if !clusterNamePattern.MatchString(name) {
		return false, fmt.Errorf("invalid cluster name %q", name)
	}
	dir := copiesDir(cfgDir)
	if err := privateDir(dir); err != nil {
		return false, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	file := name + ".yaml"
	f, err := root.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fail := func(err error) (bool, error) {
		_ = f.Close()
		_ = root.Remove(file)
		return false, err
	}
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(file)
		return false, err
	}
	syncDir(dir)
	return true, nil
}
