//go:build !linux

package portable

// freeBytesOf cannot tell the free space on this platform, so the export makes no
// free-space check (the project targets Linux; this file only keeps host builds
// compiling).
func freeBytesOf(string) (uint64, bool) { return 0, false }
