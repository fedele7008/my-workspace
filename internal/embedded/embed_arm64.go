//go:build embedaddons

package embedded

import (
	"embed"
	"io/fs"
)

// assets is the linux/arm64 payload that tools/release stage wrote. The file name
// suffix pins GOARCH, so each core embeds only its own architecture.
//
//go:embed assets/linux_arm64/index.json assets/linux_arm64/*.gz
var assets embed.FS

// fsys is the payload directory of a release build.
func fsys() (fs.FS, bool) {
	sub, err := fs.Sub(assets, "assets/linux_arm64")
	if err != nil {
		return nil, false
	}
	return sub, true
}
