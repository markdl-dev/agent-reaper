package monitor

import (
	"math"
	"testing"
)

func TestCapacityBytes(t *testing.T) {
	got, err := capacityBytes(100, 25, 20, 1024)
	if err != nil || got != (FSInfo{Total: 102400, Free: 25600, Avail: 20480}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, counts := range [][4]uint64{
		{100, 25, 20, 0}, {0, 0, 0, 1}, {100, 101, 20, 1},
		{100, 25, 26, 1}, {math.MaxUint64/1024 + 1, 25, 20, 1024},
	} {
		if _, err := capacityBytes(counts[0], counts[1], counts[2], counts[3]); err == nil {
			t.Errorf("accepted invalid capacity %v", counts)
		}
	}
}
