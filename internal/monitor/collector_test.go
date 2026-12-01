package monitor

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func loadavgBytes() []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint32(b[0:], 2048)
	binary.LittleEndian.PutUint32(b[4:], 1024)
	binary.LittleEndian.PutUint32(b[8:], 512)
	binary.LittleEndian.PutUint64(b[16:], 2048)
	return b
}

func swapBytes(total, used uint64) []byte {
	b := make([]byte, 32)
	binary.LittleEndian.PutUint64(b[0:], total)
	binary.LittleEndian.PutUint64(b[8:], total-used)
	binary.LittleEndian.PutUint64(b[16:], used)
	return b
}

func bootBytes() []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint64(b[0:], 1794382510)
	binary.LittleEndian.PutUint32(b[8:], 38086)
	return b
}

// darwinFake returns working darwin sources; tests break individual ones.
func darwinFake() Sources {
	return Sources{
		GOOS: "darwin",
		SysctlRaw: func(n string) ([]byte, error) {
			switch n {
			case "vm.loadavg":
				return loadavgBytes(), nil
			case "vm.swapusage":
				return swapBytes(4<<30, 1<<30), nil
			case "kern.boottime":
				return bootBytes(), nil
			}
			return nil, fmt.Errorf("unknown sysctl %s", n)
		},
		SysctlUint64: func(n string) (uint64, error) {
			if n == "hw.memsize" {
				return 16 << 30, nil
			}
			return 0, fmt.Errorf("unknown sysctl %s", n)
		},
		SysctlUint32: func(n string) (uint32, error) {
			switch n {
			case "kern.memorystatus_vm_pressure_level":
				return 1, nil
			case "kern.num_files":
				return 1000, nil
			case "kern.maxfiles":
				return 10000, nil
			}
			return 0, fmt.Errorf("unknown sysctl %s", n)
		},
		Helper: func(_ context.Context, name string, _ time.Duration, _ int, _ ...string) ([]byte, error) {
			switch name {
			case "vm_stat":
				return []byte(vmStat16k), nil
			case "iostat":
				return []byte(iostatOut), nil
			}
			return nil, fmt.Errorf("helper %q is not allowlisted", name)
		},
		Statfs: func(path string) (FSInfo, error) {
			if path == "/missing" {
				return FSInfo{}, errors.New("no such file or directory")
			}
			return FSInfo{Total: 1000 << 30, Free: 300 << 30, Avail: 250 << 30}, nil
		},
		ReadFile: func(string) ([]byte, error) { return nil, errors.New("no such file or directory") },
		Sleep:    func(context.Context, time.Duration) error { return nil },
		Now:      func() time.Time { return fixedNow },
		CPUs:     func() int { return 10 },
	}
}

func collector(src Sources) *HostCollector {
	return &HostCollector{Src: src, Budget: 5 * time.Second, Filesystems: []FSTarget{{Key: "~", Path: "/home"}, {Key: "/missing", Path: "/missing"}}}
}

func TestCollectDarwinAllMetrics(t *testing.T) {
	s := collector(darwinFake()).Collect(context.Background())
	if s.Boot != "1794382510.038086" || s.CPUs != 10 || s.Overrun {
		t.Fatalf("sample header = %+v", s)
	}
	if !s.Load.M1.OK() || s.Load.M1.Num != 1.0 || s.CPUUse.Num < 0.099 || s.CPUUse.Num > 0.101 {
		t.Fatalf("load/cpu = %+v %+v", s.Load, s.CPUUse)
	}
	m := s.Memory
	wantAvail := float64((18436+245910+3328)*16384) / float64(16<<30)
	if m.Physical.Num != 16<<30 || m.Pressure.Text != "normal" || m.AvailableShare.Num != wantAvail ||
		m.Wired.Num != 149756*16384 || m.Compressed.Num != 347642*16384 {
		t.Fatalf("memory = %+v", m)
	}
	if s.Swap.Total.Num != 4<<30 || s.Swap.Used.Num != 1<<30 || s.Swap.Swapouts.Num != 20383776 {
		t.Fatalf("swap = %+v", s.Swap)
	}
	if s.OpenFiles.Share.Num != 0.1 {
		t.Fatalf("open files = %+v", s.OpenFiles)
	}
	if len(s.Filesystems) != 2 || s.Filesystems[0].FreeShare.Num != 0.25 || s.Filesystems[1].FreeShare.OK() ||
		!strings.Contains(s.Filesystems[1].FreeShare.Reason, "source missing") {
		t.Fatalf("filesystems = %+v", s.Filesystems)
	}
}

// SC-004: a missing, denied or garbled source makes only its own metrics
// unavailable with a reason; nothing becomes zero or ok.
func TestCollectFaultsAreUnavailableNeverZero(t *testing.T) {
	cases := []struct {
		name   string
		break_ func(*Sources)
		check  func(Sample) []Value
	}{
		{"vm_stat missing", func(s *Sources) {
			h := s.Helper
			s.Helper = func(ctx context.Context, n string, d time.Duration, m int, a ...string) ([]byte, error) {
				if n == "vm_stat" {
					return nil, errors.New("helper \"vm_stat\" is not allowlisted")
				}
				return h(ctx, n, d, m, a...)
			}
		}, func(s Sample) []Value {
			return []Value{s.Memory.Available, s.Memory.AvailableShare, s.Memory.Wired, s.Memory.Compressed, s.Swap.Swapouts}
		}},
		{"vm_stat garbled", func(s *Sources) {
			h := s.Helper
			s.Helper = func(ctx context.Context, n string, d time.Duration, m int, a ...string) ([]byte, error) {
				if n == "vm_stat" {
					return []byte("garbage\n"), nil
				}
				return h(ctx, n, d, m, a...)
			}
		}, func(s Sample) []Value { return []Value{s.Memory.Available, s.Memory.Wired} }},
		{"iostat denied", func(s *Sources) {
			h := s.Helper
			s.Helper = func(ctx context.Context, n string, d time.Duration, m int, a ...string) ([]byte, error) {
				if n == "iostat" {
					return nil, errors.New("iostat: permission denied")
				}
				return h(ctx, n, d, m, a...)
			}
		}, func(s Sample) []Value { return []Value{s.CPUUse} }},
		{"pressure sysctl fails", func(s *Sources) {
			u := s.SysctlUint32
			s.SysctlUint32 = func(n string) (uint32, error) {
				if n == "kern.memorystatus_vm_pressure_level" {
					return 0, errors.New("operation not permitted")
				}
				return u(n)
			}
		}, func(s Sample) []Value { return []Value{s.Memory.Pressure} }},
		{"pressure unknown level", func(s *Sources) {
			u := s.SysctlUint32
			s.SysctlUint32 = func(n string) (uint32, error) {
				if n == "kern.memorystatus_vm_pressure_level" {
					return 3, nil
				}
				return u(n)
			}
		}, func(s Sample) []Value { return []Value{s.Memory.Pressure} }},
		{"loadavg short", func(s *Sources) {
			r := s.SysctlRaw
			s.SysctlRaw = func(n string) ([]byte, error) {
				if n == "vm.loadavg" {
					return []byte{1, 2}, nil
				}
				return r(n)
			}
		}, func(s Sample) []Value { return []Value{s.Load.M1, s.Load.M5, s.Load.M15} }},
		{"maxfiles zero", func(s *Sources) {
			u := s.SysctlUint32
			s.SysctlUint32 = func(n string) (uint32, error) {
				if n == "kern.maxfiles" {
					return 0, nil
				}
				return u(n)
			}
		}, func(s Sample) []Value { return []Value{s.OpenFiles.Used, s.OpenFiles.Limit, s.OpenFiles.Share} }},
		{"memsize fails", func(s *Sources) {
			s.SysctlUint64 = func(string) (uint64, error) { return 0, errors.New("operation not permitted") }
		}, func(s Sample) []Value {
			return []Value{s.Memory.Physical, s.Memory.AvailableShare, s.Memory.WiredShare}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := darwinFake()
			tc.break_(&src)
			s := collector(src).Collect(context.Background())
			for i, v := range tc.check(s) {
				if v.OK() || v.Avail != Unavailable || v.Reason == "" || v.Num != 0 {
					t.Errorf("value %d = %+v, want unavailable with a reason", i, v)
				}
			}
			// Unrelated metrics stay available.
			if !s.Filesystems[0].FreeShare.OK() {
				t.Errorf("unrelated filesystem metric lost: %+v", s.Filesystems[0])
			}
		})
	}
}

func TestCollectBudgetOverrun(t *testing.T) {
	src := darwinFake()
	h := src.Helper
	src.Helper = func(ctx context.Context, n string, d time.Duration, m int, a ...string) ([]byte, error) {
		if n == "iostat" {
			<-ctx.Done() // hangs until the budget cancels it
			return nil, ctx.Err()
		}
		return h(ctx, n, d, m, a...)
	}
	c := collector(src)
	c.Budget = 200 * time.Millisecond
	start := time.Now()
	s := c.Collect(context.Background())
	if time.Since(start) > 2*time.Second {
		t.Fatalf("budget not enforced: %s", time.Since(start))
	}
	if !s.Overrun || s.CPUUse.OK() || s.CPUUse.Reason != reasonBudget {
		t.Fatalf("overrun sample = overrun %v cpu %+v", s.Overrun, s.CPUUse)
	}
	if len(s.BudgetReasons) != 1 || s.BudgetReasons[0] != "cpu" {
		t.Fatalf("budget reasons = %v", s.BudgetReasons)
	}
	if !s.Load.M1.OK() {
		t.Fatal("finished groups lost on overrun")
	}
}

func linuxFake() Sources {
	files := map[string]string{
		"/proc/loadavg":                   "1.00 0.50 0.25 1/100 99\n",
		"/proc/meminfo":                   "MemTotal: 8000000 kB\nMemAvailable: 2000000 kB\nSwapTotal: 1000000 kB\nSwapFree: 250000 kB\n",
		"/proc/vmstat":                    "pswpout 77\n",
		"/proc/sys/fs/file-nr":            "500\t0\t10000\n",
		"/proc/sys/kernel/random/boot_id": "abc-123\n",
	}
	stat := 0
	src := darwinFake()
	src.GOOS = "linux"
	src.ReadFile = func(p string) ([]byte, error) {
		if p == "/proc/stat" {
			stat++
			if stat == 1 {
				return []byte("cpu 100 0 0 900 0 0 0 0\n"), nil
			}
			return []byte("cpu 200 0 0 1700 0 0 0 0\n"), nil
		}
		if v, ok := files[p]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("no such file or directory")
	}
	return src
}

func TestCollectLinux(t *testing.T) {
	s := collector(linuxFake()).Collect(context.Background())
	if s.Boot != "abc-123" || s.Load.M1.Num != 1.0 || s.CPUUse.Num < 0.11 || s.CPUUse.Num > 0.12 {
		t.Fatalf("linux sample = %+v cpu %+v", s, s.CPUUse)
	}
	if s.Memory.AvailableShare.Num != 0.25 || s.Swap.Used.Num != 750000*1024 || s.Swap.Swapouts.Num != 77 || s.OpenFiles.Share.Num != 0.05 {
		t.Fatalf("linux memory/swap/files = %+v %+v %+v", s.Memory, s.Swap, s.OpenFiles)
	}
	for _, v := range []Value{s.Memory.Pressure, s.Memory.Compressed, s.Memory.Wired, s.Memory.WiredShare} {
		if v.Avail != NotApplicable || !strings.Contains(v.Reason, "Linux") {
			t.Errorf("linux-only metric = %+v, want not_applicable", v)
		}
	}
}

// The real sources work on the build platform (read-only).
func TestCollectRealHostSmoke(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("unsupported platform")
	}
	c := &HostCollector{Src: DefaultSources(), Budget: 10 * time.Second, Filesystems: []FSTarget{{Key: "tmp", Path: t.TempDir()}}}
	s := c.Collect(context.Background())
	// Restricted hosts may deny some sources; those must be unavailable with
	// a reason (FR-011), never zero or silently missing.
	for _, m := range s.Metrics() {
		switch m.Value.Avail {
		case Avail:
		case Unavailable, NotApplicable:
			if m.Value.Reason == "" {
				t.Errorf("%s is %s without a reason", m.Name, m.Value.Avail)
			}
		default:
			t.Errorf("%s has availability %q", m.Name, m.Value.Avail)
		}
	}
	if !s.Filesystems[0].FreeShare.OK() {
		t.Errorf("a test-owned temporary directory must be measurable: %+v", s.Filesystems[0])
	}
}

// Review pass 4: a hung vm_stat never discards the sysctl memory values, and
// a group cut by the budget is always reported as an overrun.
func TestCollectVMStatHangKeepsSysctlValues(t *testing.T) {
	src := darwinFake()
	h := src.Helper
	src.Helper = func(ctx context.Context, n string, d time.Duration, m int, a ...string) ([]byte, error) {
		if n == "vm_stat" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return h(ctx, n, d, m, a...)
	}
	c := collector(src)
	c.Budget = 300 * time.Millisecond
	for i := 0; i < 20; i++ { // the result/deadline race must never hide the overrun
		s := c.Collect(context.Background())
		if !s.Memory.Physical.OK() || s.Memory.Pressure.Text != "normal" || !s.Swap.Total.OK() || !s.Swap.Used.OK() {
			t.Fatalf("sysctl values lost: %+v %+v", s.Memory, s.Swap)
		}
		// Either the budget cut it, or (when the previous cancelled call has not
		// returned yet) it was not restarted; both are honest and unavailable.
		r := s.Memory.Available.Reason
		if s.Memory.Available.OK() || (r != reasonBudget && r != "previous collection still running") || s.Memory.AvailableShare.OK() || s.Swap.Swapouts.OK() {
			t.Fatalf("vm_stat values = %+v", s.Memory)
		}
		if !s.Overrun || len(s.BudgetReasons) != 1 || !strings.HasPrefix(s.BudgetReasons[0], "memory-vmstat") {
			t.Fatalf("overrun %v reasons %v", s.Overrun, s.BudgetReasons)
		}
	}
}

func TestParseNonFiniteRejected(t *testing.T) {
	if _, err := parseIOStat([]byte(" us sy id\n 1 1 98\n NaN 1 98\n")); err == nil {
		t.Fatal("NaN accepted from iostat")
	}
	if _, err := parseProcLoadavg([]byte("Inf 1 1 1/1 1\n")); err == nil {
		t.Fatal("Inf accepted from /proc/loadavg")
	}
	b, err := Num(math.Inf(1)).MarshalJSON()
	if err != nil || !strings.Contains(string(b), "unavailable") {
		t.Fatalf("non-finite value JSON = %s %v", b, err)
	}
}

// Review pass 7: a group stuck in an uncancellable call is not started again
// while the previous call is still running (no goroutine accumulation).
func TestCollectStalledGroupNotRestarted(t *testing.T) {
	src := darwinFake()
	release := make(chan struct{})
	var calls int32
	src.Statfs = func(string) (FSInfo, error) {
		atomic.AddInt32(&calls, 1)
		<-release // ignores cancellation, like statfs on a hung mount
		return FSInfo{Total: 1, Free: 1, Avail: 1}, nil
	}
	c := collector(src)
	c.Budget = 100 * time.Millisecond
	for i := 0; i < 5; i++ {
		s := c.Collect(context.Background())
		if s.Filesystems[0].FreeShare.OK() {
			t.Fatal("stalled filesystem reported available")
		}
		if i > 0 && !strings.Contains(s.Filesystems[0].FreeShare.Reason, "still running") {
			t.Fatalf("sample %d reason = %q", i, s.Filesystems[0].FreeShare.Reason)
		}
	}
	if n := atomic.LoadInt32(&calls); n != 2 { // one per filesystem target, never restarted
		t.Fatalf("statfs started %d times, want 2", n)
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
	if s := c.Collect(context.Background()); !s.Filesystems[0].FreeShare.OK() {
		t.Fatalf("after the stall cleared: %+v", s.Filesystems[0])
	}
}

// Review pass 16: one hung filesystem never costs the others their readings.
func TestCollectOneHungFilesystem(t *testing.T) {
	src := darwinFake()
	release := make(chan struct{})
	defer close(release)
	src.Statfs = func(p string) (FSInfo, error) {
		if p == "/missing" {
			<-release
		}
		return FSInfo{Total: 100, Free: 50, Avail: 40, Dev: 1}, nil
	}
	c := collector(src)
	c.Budget = 200 * time.Millisecond
	s := c.Collect(context.Background())
	if !s.Filesystems[0].FreeShare.OK() || s.Filesystems[1].FreeShare.OK() {
		t.Fatalf("filesystems = %+v", s.Filesystems)
	}
	if len(s.BudgetReasons) != 1 || s.BudgetReasons[0] != "filesystem:/missing" {
		t.Fatalf("budget reasons = %v", s.BudgetReasons)
	}
}
