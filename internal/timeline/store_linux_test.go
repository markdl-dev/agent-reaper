package timeline

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestTimelineFragmentSize(t *testing.T) {
	fs := unix.Statfs_t{Bsize: 4096, Frsize: 1024, Blocks: 100000, Bfree: 80000, Bavail: 65535}
	if enoughSpace(fs) {
		t.Fatal("less than 64 MiB")
	}
	fs.Bavail++
	if !enoughSpace(fs) {
		t.Fatal("64 MiB available")
	}
}
