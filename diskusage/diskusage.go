// Package diskusage reports the size and usage of the filesystem holding a
// path, as `df` would.
//
// It exists because gopsutil multiplies statfs block counts by f_bsize. POSIX
// defines the counts in units of f_frsize (the fragment size); f_bsize is only
// the preferred I/O size. The two are equal on most local filesystems, but on
// network/FUSE filesystems f_bsize is often far larger, which inflates every
// figure by bsize/frsize. Docker Desktop's bind mounts are one such case:
// a 1.81 TiB Mac disk was reported as 465 TiB (256x).
package diskusage

// Usage is the filesystem capacity and consumption, in bytes.
type Usage struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
	Free  uint64 `json:"free"` // available to unprivileged users
}

// fromStatfs converts raw statfs counters. unit is the size in bytes of one
// counted block: f_frsize when the platform reports it, else f_bsize.
func fromStatfs(blocks, bfree, bavail, unit uint64) Usage {
	if unit == 0 {
		return Usage{}
	}
	u := Usage{
		Total: blocks * unit,
		Free:  bavail * unit,
	}
	if blocks >= bfree {
		u.Used = (blocks - bfree) * unit
	}
	return u
}

// blockUnit picks f_frsize, falling back to f_bsize when frsize is unset.
func blockUnit(frsize, bsize uint64) uint64 {
	if frsize > 0 {
		return frsize
	}
	return bsize
}
