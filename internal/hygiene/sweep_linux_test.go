package hygiene

import (
	"math"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSweepFragmentSize(t *testing.T) {
	fs := unix.Statfs_t{Bsize: 4096, Frsize: 1024, Blocks: 100, Bfree: 25, Bavail: 20}
	var r Inventory
	if !r.setCapacity(fs) || !r.CapacityKnown || r.Total != 102400 || r.Used != 76800 || r.Available != 20480 {
		t.Fatalf("wrong capacity: %+v", r)
	}
	if !r.trigger(Limits{BelowBytes: 20481}) || r.trigger(Limits{BelowBytes: 20480}) {
		t.Fatal("byte threshold must use fragment size")
	}
	fs.Frsize = 0
	if new(Inventory).setCapacity(fs) {
		t.Fatal("accepted missing fragment size")
	}
	fs.Frsize = 8192
	fs.Blocks = math.MaxInt64/8192 + 1
	if new(Inventory).setCapacity(fs) {
		t.Fatal("accepted overflow at fragment size")
	}
}
