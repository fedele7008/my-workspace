//go:build linux

package portable

import "golang.org/x/sys/unix"

// freeBytesOf is the space a non-root user can still use on the file system that
// holds dir. Statfs is the only Linux-specific call of the export path; other
// platforms (host builds of a developer's macOS) get space_other.go.
func freeBytesOf(dir string) (uint64, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}
