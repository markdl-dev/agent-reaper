package monitor

import (
	"math"
	"os"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"golang.org/x/sys/unix"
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

func TestLossCapacityTargets(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/file"
	if err := os.WriteFile(path, []byte("fixture"), 0000); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(dir+"/fifo", 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".", "file", "fifo", "missing"} {
		link := dir + "/link-" + name
		if err := os.Symlink(name, link); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{dir + "/" + name, link} {
			if name == "fifo" || name == "missing" {
				measure := func(int) (FSInfo, error) {
					t.Fatalf("measured %s", target)
					return FSInfo{}, nil
				}
				if _, err := readVolume(target, measure, unix.Fstat); err == nil {
					t.Errorf("accepted %s", target)
				}
				continue
			}
			var st unix.Stat_t
			if err := unix.Stat(target, &st); err != nil {
				t.Fatal(err)
			}
			got, err := statfs(target)
			if err != nil || got.Dev != uint64(st.Dev) || got.Total == 0 {
				t.Errorf("capacity for %s: %+v, %v", target, got, err)
			}
		}
	}
}

// Use directory inodes to stand in for two devices of equal capacity.
func TestLossCapacityReplacement(t *testing.T) {
	path := t.TempDir() + "/volume"
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	var first unix.Stat_t
	if err := unix.Stat(path, &first); err != nil {
		t.Fatal(err)
	}
	device := func(fd int, st *unix.Stat_t) error {
		if err := unix.Fstat(fd, st); err != nil {
			return err
		}
		st.Dev = 7
		if st.Ino != first.Ino {
			st.Dev = 8
		}
		return nil
	}
	capacity := func(fd int) (FSInfo, error) {
		var st unix.Stat_t
		if err := device(fd, &st); err != nil {
			return FSInfo{}, err
		}
		avail := uint64(397 << 30)
		if st.Dev == 7 {
			avail = 400 << 30
			if err := os.Rename(path, path+".old"); err != nil {
				return FSInfo{}, err
			}
			if err := os.Mkdir(path, 0700); err != nil {
				return FSInfo{}, err
			}
		}
		return FSInfo{Total: 500 << 30, Free: avail, Avail: avail}, nil
	}
	read := func(minute int) Sample {
		fi, err := readVolume(path, capacity, device)
		if err != nil {
			t.Fatal(err)
		}
		s := lossSample(minute, 0)
		f := &s.Filesystems[0]
		f.Device, f.Total, f.Available = fi.Dev, Num(float64(fi.Total)), Num(float64(fi.Avail))
		return s
	}
	a, b := read(0), read(1)
	alerts := rapidLoss(b, []Sample{a}, alert.Params{MaxGap: time.Minute})
	if a.Filesystems[0].Device != 7 || b.Filesystems[0].Device != 8 || len(alerts) != 0 ||
		availableBytes(a.Filesystems[0])-availableBytes(b.Filesystems[0]) != 3<<30 {
		t.Fatalf("mixed volume readings: %v %v", a.Filesystems, b.Filesystems)
	}
}

func TestLossCapacitySearchOnly(t *testing.T) {
	path := t.TempDir() + "/search"
	if err := os.Mkdir(path, 0100); err != nil {
		t.Fatal(err)
	}
	if _, err := statfs(path); err != nil {
		t.Fatal(err)
	}
}
