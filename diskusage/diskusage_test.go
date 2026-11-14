package diskusage

import (
	"context"
	"testing"
)

const (
	kib = 1024
	mib = 1024 * kib
	gib = 1024 * mib
	tib = 1024 * gib
)

// Reproduces the Docker Desktop case: counts in 4 KiB fragments, a 1 MiB
// preferred I/O size. gopsutil's blocks*bsize showed a 1860 GiB disk with
// 1648 GiB used as "465 TiB" / "412 TiB" (256x).
func TestFrsizeNotBsize(t *testing.T) {
	const frsize, bsize = 4 * kib, 1 * mib
	blocks := uint64(1860 * gib / frsize)
	bfree := uint64(212 * gib / frsize)
	bavail := bfree

	u := fromStatfs(blocks, bfree, bavail, blockUnit(frsize, bsize))
	if u.Total != 1860*gib {
		t.Fatalf("total = %d GiB, want 1860 GiB", u.Total/gib)
	}
	if u.Used != 1648*gib {
		t.Fatalf("used = %d GiB, want 1648 GiB", u.Used/gib)
	}

	// The buggy computation, for the record: off by bsize/frsize = 256.
	if wrong := blocks * bsize; wrong != 465*tib {
		t.Fatalf("expected the bsize computation to give 465 TiB, got %d", wrong/tib)
	}
	if wrongUsed := (blocks - bfree) * bsize; wrongUsed != 412*tib {
		t.Fatalf("expected the bsize computation to give 412 TiB used, got %d", wrongUsed/tib)
	}
}

func TestBlockUnitFallback(t *testing.T) {
	if blockUnit(0, 4096) != 4096 {
		t.Fatal("frsize 0 must fall back to bsize")
	}
	if blockUnit(4096, 1*mib) != 4096 {
		t.Fatal("frsize must win when set")
	}
	if (fromStatfs(10, 20, 0, 4096) != Usage{Total: 40960}) {
		t.Fatal("bfree > blocks must not underflow Used")
	}
	if (fromStatfs(10, 5, 5, 0) != Usage{}) {
		t.Fatal("zero unit must yield zero usage")
	}
}

func TestOfRealFilesystem(t *testing.T) {
	u, err := Of(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if u.Total == 0 || u.Used > u.Total || u.Free > u.Total {
		t.Fatalf("implausible usage: %+v", u)
	}
}
