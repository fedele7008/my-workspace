//go:build !embedaddons

package embedded

import "io/fs"

// fsys is nil in a dev build: no add-ons are embedded.
func fsys() (fs.FS, bool) { return nil, false }
