//go:build !linux

package diskusage

import (
	"context"

	"github.com/shirou/gopsutil/v4/disk"
)

// Of returns the usage of the filesystem containing path. Outside Linux,
// gopsutil is correct: on macOS/BSD f_bsize is the fundamental block size
// (there is no f_frsize), and Windows does not use statfs at all.
func Of(ctx context.Context, path string) (Usage, error) {
	u, err := disk.UsageWithContext(ctx, path)
	if err != nil {
		return Usage{}, err
	}
	return Usage{Total: u.Total, Used: u.Used, Free: u.Free}, nil
}
