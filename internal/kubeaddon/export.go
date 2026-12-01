package kubeaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// payloadSchema is the version of the kube payload (the files Export sends
// and Import reads back): kube.yaml, with pointed kubeconfig paths in portable
// form, plus kube/<name>.yaml for each copy the add-on owns.
const payloadSchema = 1

// registryPayload is where kube.yaml travels in a bundle.
const registryPayload = "kube.yaml"

// copyPayload is where the copy of cluster name travels in a bundle.
func copyPayload(name string) string { return copiesDirName + "/" + name + ".yaml" }

// mib spells a byte limit in MiB for a message.
func mib(n int64) string { return fmt.Sprintf("%d MiB", n>>20) }

func init() {
	registerHook(func(m *protocol.Manifest, h *addonsdk.Handlers) {
		m.Lifecycle = append(m.Lifecycle, protocol.LifecycleExport)
		h.Export = Export
	})
}

// Export is the add-on's `__export` handler (D-20, ROADMAP SC5 as amended).
//
//   - The registry always travels: kube.yaml as the user has it (names,
//     production flags, colors, policy maps, contexts), with every kubeconfig
//     path in portable form (addonsdk.PortablePaths: under the home it becomes
//     ~/...). Copied entries keep `copied: true`; Import places them under its
//     own <config>/kube.
//   - The kubeconfigs the add-on owns (`--copy`, <config>/kube/<name>.yaml)
//     travel as kube/<name>.yaml, mode 0600, each declared as a secret of kind
//     kubeconfig: they hold credentials, and the bundle is always encrypted.
//   - A pointed-to kubeconfig is never opened or sent: it belongs to the user
//     (or another tool), and only its path travels.
//
// A kube.yaml that cannot be read or breaks a rule fails the export: a bundle
// without the user's clusters would look complete and not be. So does a copied
// entry whose file is not its copy under <config>/kube, a copy that is not a
// regular file of the user, and a set of copies over the protocol's limits
// (file count, size of one file, total size): nothing is ever cut short. A copy
// that is missing is a warning; its entry travels without it.
func Export(ctx addonsdk.Context, req protocol.ExportRequest) (protocol.ExportResult, error) {
	if req.Home == "" || !filepath.IsAbs(req.Home) {
		return protocol.ExportResult{}, errors.New("export request carries no absolute home directory")
	}
	if ctx.AddonConfig == "" {
		return protocol.ExportResult{}, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	res := protocol.ExportResult{Schema: 1, PayloadSchema: payloadSchema, Files: []protocol.PayloadFile{}}
	cfgDir := (&App{Ctx: ctx}).configDir()

	data, err := fsutil.ReadResolved(ctx.AddonConfig, RegistryMax)
	if errors.Is(err, os.ErrNotExist) {
		res.Summary = summary(0, 0)
		return res, nil
	}
	if err != nil {
		return protocol.ExportResult{}, fmt.Errorf("kube.yaml: %w", err)
	}
	reg, err := parseRegistry(data)
	if err != nil {
		return protocol.ExportResult{}, err
	}

	// Every limit is checked on what the files are before any copy is read.
	var copied []Cluster
	for _, c := range reg.Clusters {
		if !c.Copied {
			continue
		}
		if filepath.Clean(c.Kubeconfig) != copyPath(cfgDir, c.Name) {
			return protocol.ExportResult{}, fmt.Errorf("cluster %s is marked copied, but its kubeconfig is not %s",
				c.Name, collapseHome(copyPath(cfgDir, c.Name), req.Home))
		}
		copied = append(copied, c)
	}
	if max := protocol.ExportMaxFiles - 1; len(copied) > max {
		return protocol.ExportResult{}, fmt.Errorf("%d copied kubeconfigs exceed the bundle limit of %d", len(copied), max)
	}
	total := int64(len(data))
	var present []Cluster
	for _, c := range copied {
		fi, err := os.Lstat(c.Kubeconfig)
		switch {
		case errors.Is(err, os.ErrNotExist):
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: its copied kubeconfig is missing; the entry travels without it", c.Name))
			continue
		case err != nil:
			return protocol.ExportResult{}, fmt.Errorf("copy of %s: %w", c.Name, err)
		case !fi.Mode().IsRegular():
			return protocol.ExportResult{}, fmt.Errorf("copy of %s is not a regular file", c.Name)
		case fi.Size() > protocol.ExportMaxFileBytes:
			return protocol.ExportResult{}, fmt.Errorf("copy of %s exceeds the bundle limit of %s per file", c.Name, mib(protocol.ExportMaxFileBytes))
		}
		total += fi.Size()
		present = append(present, c)
	}
	if total > protocol.ExportMaxTotalBytes {
		return protocol.ExportResult{}, fmt.Errorf("the copied kubeconfigs exceed the bundle limit of %s in total", mib(protocol.ExportMaxTotalBytes))
	}

	payload, err := portableRegistry(data, addonsdk.PortablePaths{Home: req.Home})
	if err != nil {
		return protocol.ExportResult{}, err
	}
	res.Files = append(res.Files, protocol.PayloadFile{Path: registryPayload, Mode: 0o600, Data: payload})
	for _, c := range present {
		body, err := fsutil.ReadOwnedRegular(c.Kubeconfig, protocol.ExportMaxFileBytes)
		if err != nil {
			return protocol.ExportResult{}, fmt.Errorf("copy of %s: %w", c.Name, err)
		}
		res.Files = append(res.Files, protocol.PayloadFile{Path: copyPayload(c.Name), Mode: 0o600, Data: body})
		res.Secrets = append(res.Secrets, protocol.SecretRef{
			File: copyPayload(c.Name), Where: "file", Kind: "kubeconfig", Subject: c.Name + " kubeconfig",
		})
	}
	// The sizes were checked before the reads; a copy that grew in between, or
	// the re-encoded registry, must still not push the answer past the limit.
	if payloadBytes(res.Files) > protocol.ExportMaxTotalBytes {
		return protocol.ExportResult{}, fmt.Errorf("the copied kubeconfigs exceed the bundle limit of %s in total", mib(protocol.ExportMaxTotalBytes))
	}

	res.Summary = summary(len(reg.Clusters), len(present))
	res.View = exportView(reg, req.Home, &res)
	return res, nil
}

// summary is the one line the core shows for the kube part of a bundle.
func summary(clusters, copies int) string {
	return plural(clusters, "cluster", "clusters") + ", " +
		plural(copies, "copied kubeconfig", "copied kubeconfigs") + " (encrypted)"
}

// payloadBytes is the sum of the files' data, the figure the core checks
// against ExportMaxTotalBytes.
func payloadBytes(files []protocol.PayloadFile) int64 {
	var n int64
	for _, f := range files {
		n += int64(len(f.Data))
	}
	return n
}

// portableRegistry is kube.yaml as it travels: the same tree, comments kept,
// with every cluster's kubeconfig path in portable form (pp.Encode). A path
// outside the home stays absolute.
func portableRegistry(data []byte, pp addonsdk.PortablePaths) ([]byte, error) {
	doc, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return nil, fmt.Errorf("kube.yaml: %w", err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return data, nil
	}
	_, seq, idx := yamlio.MapLookup(doc.Content[0], "clusters")
	if idx < 0 || seq.Kind != yamlio.SequenceNode {
		return data, nil
	}
	for _, item := range seq.Content {
		_, v, i := yamlio.MapLookup(item, "kubeconfig")
		if i < 0 || v.Kind != yamlio.ScalarNode {
			continue
		}
		if enc, _ := pp.Encode(v.Value); enc != v.Value {
			yamlio.MapSetScalar(item, "kubeconfig", enc)
		}
	}
	return yamlio.Encode(doc)
}

// exportView is the table the user sees before the bundle is written: one row
// per cluster, saying whether it is production and what travels for it. It
// holds no credential.
func exportView(reg Registry, home string, res *protocol.ExportResult) *protocol.View {
	v := &protocol.View{Header: []string{"cluster", "production", "kubeconfig", "travels"}}
	pp := addonsdk.PortablePaths{Home: home}
	for _, c := range reg.Clusters {
		prod, travels := "yes", "path only"
		if !c.IsProduction() {
			prod = "no"
		}
		if c.Copied {
			travels = "copy (encrypted)"
		}
		path, _ := pp.Encode(c.Kubeconfig)
		v.Rows = append(v.Rows, []string{c.Name, prod, path, travels})
	}
	if len(v.Rows) > protocol.ViewMaxRows {
		v.Rows = v.Rows[:protocol.ViewMaxRows]
		res.Warnings = append(res.Warnings, fmt.Sprintf("the list shows the first %d rows; the bundle holds all of them", protocol.ViewMaxRows))
	}
	return v
}
