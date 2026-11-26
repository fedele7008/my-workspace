// Command my-workspace-repo is the repo add-on: repository profiles and
// navigation. The logic lives in internal/repoaddon; this is the entrypoint.
package main

import (
	"os"

	"my-workspace/internal/repoaddon"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

var version = "0.1.0"

func main() {
	os.Exit(addonsdk.MainFull(protocol.Manifest{
		Protocol: protocol.Version,
		Name:     "repo",
		Version:  version,
		Summary:  "repo profiles and navigation",
		Commands: []protocol.Command{
			{ID: "repo", DefaultName: "repo", Summary: "manage repo profiles or jump to one"},
			{ID: "jump", DefaultName: "rj", Summary: "jump to a repo profile"},
		},
		// D-10: every sub-command and the jump command answer -h, --help and help.
		Features:  []string{protocol.FeatureHelp},
		Files:     repoaddon.ConfigFiles,
		Settings:  repoaddon.SettingKeys,
		Provides:  []string{protocol.CapRepoResolve, protocol.CapRepoList},
		Lifecycle: []string{protocol.LifecycleExport, protocol.LifecycleImport, protocol.LifecycleDoctor},
	}, addonsdk.Handlers{Run: repoaddon.Run, Query: repoaddon.Query, Export: repoaddon.Export, Import: repoaddon.Import, Doctor: repoaddon.Doctor, Complete: repoaddon.Complete, Validate: repoaddon.Validate, Fill: repoaddon.Fill}))
}
