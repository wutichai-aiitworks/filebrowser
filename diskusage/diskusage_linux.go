//go:build linux

package diskusage

import (
	"context"

	"golang.org/x/sys/unix"
)

// Of returns the usage of the filesystem containing path.
func Of(_ context.Context, path string) (Usage, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Usage{}, err
	}
	unit := blockUnit(uint64(st.Frsize), uint64(st.Bsize)) //nolint:gosec // sizes are non-negative
	return fromStatfs(st.Blocks, st.Bfree, st.Bavail, unit), nil
}
