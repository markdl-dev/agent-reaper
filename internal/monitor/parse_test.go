package monitor

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

const vmStat16k = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                    18436.
Pages active:                                 248855.
Pages inactive:                               245910.
Pages speculative:                              3328.
Pages throttled:                                   0.
Pages wired down:                             149756.
Pages purgeable:                                1549.
"Translation faults":                    12661261184.
Pages copy-on-write:                       321535783.
File-backed pages:                            167350.
Anonymous pages:                              330743.
Pages stored in compressor:                   976465.
Pages occupied by compressor:                 347642.
Decompressions:                           7381855884.
Pageins:                                   152084206.
Pageouts:                                    1044420.
Swapins:                                    19977040.
Swapouts:                                   20383776.
`

func TestParseVMStat(t *testing.T) {
	v, err := parseVMStat([]byte(vmStat16k))
	if err != nil {
		t.Fatal(err)
	}
	if v.PageSize != 16384 || v.Pages["free"] != 18436 || v.Pages["inactive"] != 245910 ||
		v.Pages["speculative"] != 3328 || v.Pages["wired down"] != 149756 ||
		v.Pages["occupied by compressor"] != 347642 || v.Swapouts != 20383776 {
		t.Fatalf("vm_stat = %+v", v)
	}
	small := strings.Replace(vmStat16k, "16384", "4096", 1)
	if v, err := parseVMStat([]byte(small)); err != nil || v.PageSize != 4096 {
		t.Fatalf("4k page header: %+v %v", v, err)
	}
	for name, in := range map[string]string{
		"empty":          "",
		"no header":      strings.SplitN(vmStat16k, "\n", 2)[1],
		"truncated":      vmStat16k[:120],
		"garbled number": strings.Replace(vmStat16k, "149756.", "14x756.", 1),
		"no swapouts":    strings.Replace(vmStat16k, "Swapouts:", "Swapoutz:", 1),
	} {
		if _, err := parseVMStat([]byte(in)); err == nil {
			t.Errorf("%s: parsed without error", name)
		}
	}
}

const iostatOut = `              cpu    load average
 us sy id   1m   5m   15m
  4  2 94  2.09 1.60 1.49
  7  3 90  2.09 1.60 1.49
`

func TestParseIOStat(t *testing.T) {
	use, err := parseIOStat([]byte(iostatOut))
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(use-0.10) > 1e-9 { // second report: (7+3)/100
		t.Fatalf("cpu use = %v, want 0.10 from the last report", use)
	}
	for name, in := range map[string]string{
		"empty":       "",
		"header only": " us sy id   1m   5m   15m\n",
		"one report":  " us sy id   1m   5m   15m\n  4  2 94  2.09 1.60 1.49\n", // first report is since boot
		"garbled":     " us sy id\n 1 2 3\n x y z\n",
		"zero total":  " us sy id\n 1 1 98\n 0 0 0\n",
	} {
		if _, err := parseIOStat([]byte(in)); err == nil {
			t.Errorf("%s: parsed without error", name)
		}
	}
}

func TestParseLoadavgStruct(t *testing.T) {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint32(b[0:], 4117)  // 2.01 * 2048
	binary.LittleEndian.PutUint32(b[4:], 3215)  // ~1.57
	binary.LittleEndian.PutUint32(b[8:], 3031)  // ~1.48
	binary.LittleEndian.PutUint64(b[16:], 2048) // fscale
	l, err := parseLoadavgStruct(b)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(l[0]-2.0102) > 0.001 || math.Abs(l[2]-1.48) > 0.001 {
		t.Fatalf("loadavg = %v", l)
	}
	if _, err := parseLoadavgStruct(b[:10]); err == nil {
		t.Fatal("short loadavg accepted")
	}
	binary.LittleEndian.PutUint64(b[16:], 0)
	if _, err := parseLoadavgStruct(b); err == nil {
		t.Fatal("zero fscale accepted")
	}
}

func TestParseSwapUsageStruct(t *testing.T) {
	b := make([]byte, 32)
	binary.LittleEndian.PutUint64(b[0:], 4<<30)
	binary.LittleEndian.PutUint64(b[8:], 1<<30)
	binary.LittleEndian.PutUint64(b[16:], 3<<30)
	total, used, err := parseSwapUsageStruct(b)
	if err != nil || total != 4<<30 || used != 3<<30 {
		t.Fatalf("swap = %d %d %v", total, used, err)
	}
	if _, _, err := parseSwapUsageStruct(b[:16]); err == nil {
		t.Fatal("short xsw_usage accepted")
	}
	binary.LittleEndian.PutUint64(b[16:], 5<<30) // used > total
	if _, _, err := parseSwapUsageStruct(b); err == nil {
		t.Fatal("inconsistent xsw_usage accepted")
	}
}

func TestParseTimevalStruct(t *testing.T) {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint64(b[0:], 1794382510)
	binary.LittleEndian.PutUint32(b[8:], 38086)
	s, err := parseTimevalStruct(b)
	if err != nil || s != "1794382510.038086" {
		t.Fatalf("boot = %q %v", s, err)
	}
	if _, err := parseTimevalStruct(b[:8]); err == nil {
		t.Fatal("short timeval accepted")
	}
}

func TestParseLinuxProc(t *testing.T) {
	l, err := parseProcLoadavg([]byte("2.01 1.57 1.48 3/900 12345\n"))
	if err != nil || l != [3]float64{2.01, 1.57, 1.48} {
		t.Fatalf("loadavg = %v %v", l, err)
	}
	if _, err := parseProcLoadavg([]byte("2.01 x")); err == nil {
		t.Fatal("garbled loadavg accepted")
	}

	a, err := parseProcStatCPU([]byte("cpu  100 0 50 800 50 0 0 0 0 0\ncpu0 1 2 3 4\n"))
	if err != nil || a.idle != 850 || a.total != 1000 {
		t.Fatalf("stat = %+v %v", a, err)
	}
	b, _ := parseProcStatCPU([]byte("cpu  200 0 100 1600 100 0 0 0 0 0\n"))
	if use, err := cpuUseBetween(a, b); err != nil || math.Abs(use-0.15) > 1e-9 {
		t.Fatalf("cpu use = %v %v", use, err)
	}
	if _, err := cpuUseBetween(b, a); err == nil {
		t.Fatal("counter going backwards accepted")
	}
	if _, err := parseProcStatCPU([]byte("intr 1 2 3\n")); err == nil {
		t.Fatal("missing cpu line accepted")
	}

	m, err := parseMeminfo([]byte("MemTotal:       16000000 kB\nMemFree:  100 kB\nMemAvailable:    4000000 kB\nSwapTotal: 2000000 kB\nSwapFree: 500000 kB\n"))
	if err != nil || m["MemTotal"] != 16000000*1024 || m["MemAvailable"] != 4000000*1024 || m["SwapFree"] != 500000*1024 {
		t.Fatalf("meminfo = %v %v", m, err)
	}
	if _, err := parseMeminfo([]byte("MemTotal: abc kB\n")); err == nil {
		t.Fatal("garbled meminfo accepted")
	}

	if n, err := parseProcVMStat([]byte("pgpgin 1\npswpout 4242\npswpin 3\n"), "pswpout"); err != nil || n != 4242 {
		t.Fatalf("vmstat pswpout = %d %v", n, err)
	}
	if _, err := parseProcVMStat([]byte("pgpgin 1\n"), "pswpout"); err == nil {
		t.Fatal("missing pswpout accepted")
	}

	if used, limit, err := parseFileNr([]byte("11371\t0\t122880\n")); err != nil || used != 11371 || limit != 122880 {
		t.Fatalf("file-nr = %d %d %v", used, limit, err)
	}
	if _, _, err := parseFileNr([]byte("11371\n")); err == nil {
		t.Fatal("short file-nr accepted")
	}
}

// Review pass 2: guest and guest_nice are already in user and nice.
func TestProcStatExcludesGuest(t *testing.T) {
	a, err := parseProcStatCPU([]byte("cpu 100 0 0 900 0 0 0 0 500 500\n"))
	if err != nil || a.total != 1000 || a.idle != 900 {
		t.Fatalf("ticks = %+v %v", a, err)
	}
}

// Review pass 3: file-nr in-use = allocated - unused.
func TestFileNrSubtractsUnused(t *testing.T) {
	if used, limit, err := parseFileNr([]byte("1000\t200\t10000\n")); err != nil || used != 800 || limit != 10000 {
		t.Fatalf("file-nr = %d %d %v", used, limit, err)
	}
	if _, _, err := parseFileNr([]byte("100\t200\t10000\n")); err == nil {
		t.Fatal("unused > allocated accepted")
	}
}
