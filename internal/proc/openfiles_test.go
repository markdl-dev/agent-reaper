package proc

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestParseLsofF(t *testing.T) {
	out := "p100\nfcwd\nftxt\nf0\nf1\nf2\nf17\np200\nfcwd\nf3\np300\n"
	got := parseLsofF([]byte(out))
	if got[100] != 4 || got[200] != 1 || got[300] != 0 {
		t.Fatalf("counts = %v", got)
	}
	if _, ok := got[400]; ok {
		t.Fatal("absent pid must be unobservable (missing), not zero")
	}
	if g := parseLsofF([]byte("garbage\nf1\n")); len(g) != 0 {
		t.Fatalf("fd lines before any p line must be ignored: %v", g)
	}
	if g := parseLsofF([]byte("pnotanumber\nf1\n")); len(g) != 0 {
		t.Fatalf("malformed pid line must be ignored: %v", g)
	}
}

func TestLinuxOpenFilesFromProcRoot(t *testing.T) {
	root := t.TempDir()
	mk := func(pid, n int) {
		d := filepath.Join(root, strconv.Itoa(pid), "fd")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			if err := os.WriteFile(filepath.Join(d, strconv.Itoa(i)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk(10, 5)
	mk(11, 0)
	got := procOpenFiles(root, []int{10, 11, 12})
	if got[10] != 5 || got[11] != 0 {
		t.Fatalf("counts = %v", got)
	}
	if _, ok := got[12]; ok {
		t.Fatal("unreadable pid must be unobservable")
	}
}

// The live counter observes this test process itself.
func TestOpenFilesSelf(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := OpenFiles(t.Context(), []int{os.Getpid()})
	n, ok := got[os.Getpid()]
	if !ok {
		t.Skip("open-file count unobservable on this host (lsof unavailable)")
	}
	if n < 3 {
		t.Fatalf("own open files = %d, want >= 3", n)
	}
	if len(OpenFiles(t.Context(), nil)) != 0 {
		t.Fatal("no pids must yield no counts")
	}
}
