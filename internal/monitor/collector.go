package monitor

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// FSInfo is a filesystem's capacity from statfs.
type FSInfo struct{ Total, Free, Avail, Dev uint64 }

// Sources are the read-only host interfaces the collector uses. Tests inject
// fakes; DefaultSources returns the real ones for the platform.
type Sources struct {
	GOOS         string
	GOARCH       string
	SysctlRaw    func(name string) ([]byte, error)
	SysctlUint64 func(name string) (uint64, error)
	SysctlUint32 func(name string) (uint32, error)
	Helper       func(ctx context.Context, name string, timeout time.Duration, maxOut int, args ...string) ([]byte, error)
	Statfs       func(path string) (FSInfo, error)
	ReadFile     func(path string) ([]byte, error)
	Sleep        func(ctx context.Context, d time.Duration) error
	Now          func() time.Time
	CPUs         func() int
}

// FSTarget is a monitored filesystem: Key is its stable, redacted identity
// ("~" for the home filesystem).
type FSTarget struct {
	Key, Path                                            string
	FreeBytesWarning, FreeBytesCritical, FillRateWarning *int64
}

// HostCollector samples host metrics within a time budget (FR-005…FR-011,
// FR-039).
type HostCollector struct {
	Src         Sources
	Budget      time.Duration
	Filesystems []FSTarget
	// Agents collects the agent-process view; nil leaves Sample.Agents
	// absent.
	Agents *AgentCollector
	// Probe is the configured loopback health probe; nil means no network
	// access at all (FR-033). It runs beside the sample, outside its time
	// budget, within its own timeout.
	Probe *ProbeConfig

	previous map[int]reading
	mu       sync.Mutex
	inFlight map[string]bool // groups whose previous call has not returned yet
}

const (
	helperTimeout = 5 * time.Second
	helperMaxOut  = 256 << 10
	reasonBudget  = "time budget"
)

// ProbeConfig is a validated probe address and timeout. Do defaults to
// ProbeHealth (replaceable in tests).
type ProbeConfig struct {
	URL     string
	Timeout time.Duration
	Do      func(ctx context.Context, url string, timeout time.Duration) ProbeResult
}

// group is one independently collected part of a sample.
type group struct {
	name string
	run  func(ctx context.Context, s *Sample)
	miss func(s *Sample, reason string)
	fs   int // index into Filesystems for a per-filesystem group, else -1
}

// Collect takes one sample. Each metric group runs concurrently; groups not
// finished when the budget expires are marked unavailable ("time budget")
// and the overrun is reported (FR-039). A failing source makes only its own
// metrics unavailable (FR-011).
func (c *HostCollector) Collect(ctx context.Context) Sample {
	return c.CollectWithLoss(ctx, nil)
}

// CollectWithLoss gives watch the remaining sample budget before waiting
// for the independently timed probe.
func (c *HostCollector) CollectWithLoss(ctx context.Context, collect func(time.Duration) []LossScope) Sample {
	began := time.Now()
	src := c.Src
	platform := src.GOOS
	if src.GOARCH != "" {
		platform += "/" + src.GOARCH
	}
	s := Sample{Time: src.Now().UTC(), Platform: platform, CPUs: src.CPUs()}
	var probed chan ProbeResult
	if pc := c.Probe; pc != nil {
		do := pc.Do
		if do == nil {
			do = ProbeHealth
		}
		probed = make(chan ProbeResult, 1)
		go func(ctx context.Context) { probed <- do(ctx, pc.URL, pc.Timeout) }(ctx)
	}
	s.Filesystems = make([]Filesystem, len(c.Filesystems))
	groups := c.groups(s.Filesystems)
	ctx, cancel := context.WithTimeout(ctx, c.Budget)
	defer cancel()
	type result struct {
		i   int
		s   Sample
		cut bool // the budget expired before the group returned
	}
	done := make(chan result, len(groups))
	started := 0
	stalled := make([]bool, len(groups))
	c.mu.Lock()
	if c.inFlight == nil {
		c.inFlight = map[string]bool{}
	}
	for i, g := range groups {
		if c.inFlight[g.name] {
			// The previous call of this group ignored cancellation and is still
			// blocked (for example statfs on a hung network mount); never start
			// another, so goroutines cannot accumulate across samples.
			stalled[i] = true
			continue
		}
		c.inFlight[g.name] = true
		started++
		go func(i int, g group) {
			var part Sample
			part.CPUs = s.CPUs
			g.run(ctx, &part)
			c.mu.Lock()
			delete(c.inFlight, g.name)
			c.mu.Unlock()
			done <- result{i, part, ctx.Err() != nil}
		}(i, g)
	}
	c.mu.Unlock()
	finished := make([]bool, len(groups))
	parts := make([]Sample, len(groups))
	accept := func(r result) {
		// A group that returned only because the budget expired is not
		// finished, whichever channel won the race (deterministic).
		finished[r.i] = !r.cut
		parts[r.i] = r.s
	}
	received := 0
wait:
	for received < started {
		select {
		case r := <-done:
			accept(r)
			received++
		case <-ctx.Done():
			break wait
		}
	}
	// Results that completed within the budget may already be buffered.
drain:
	for received < started {
		select {
		case r := <-done:
			accept(r)
			received++
		default:
			break drain
		}
	}
	for i, g := range groups {
		if finished[i] {
			merge(&s, parts[i], g)
			continue
		}
		if stalled[i] {
			s.Overrun = true
			s.BudgetReasons = append(s.BudgetReasons, g.name+" (previous collection still running)")
			g.miss(&s, "previous collection still running")
			continue
		}
		s.Overrun = true
		s.BudgetReasons = append(s.BudgetReasons, g.name)
		g.miss(&s, reasonBudget)
	}
	finishShares(&s)
	c.activity(&s)
	if collect != nil {
		s.LossScopes = collect(c.Budget - time.Since(began))
		// A walk can hit its own limit while the host still has time.
		if time.Since(began) >= c.Budget {
			for _, scope := range s.LossScopes {
				if scope.Gap != "disabled_after_timeout" {
					s.Overrun = true
					s.BudgetReasons = append(s.BudgetReasons, "loss directories")
					break
				}
			}
		}
	}
	if probed != nil {
		r := <-probed // bounded by the probe's own timeout
		s.Probe = &r
	}
	return s
}

// finishShares derives the darwin memory shares after the independently
// collected groups are merged.
func finishShares(s *Sample) {
	m := &s.Memory
	if m.AvailableShare.Avail != "" || m.Available.Avail == NotApplicable {
		return // Linux sets its shares in its own group
	}
	share := func(v Value) Value {
		switch {
		case !v.OK():
			return Missing(v.Reason)
		case !m.Physical.OK() || m.Physical.Num <= 0:
			return Missing("physical memory unavailable")
		}
		return Num(v.Num / m.Physical.Num)
	}
	m.AvailableShare, m.WiredShare = share(m.Available), share(m.Wired)
}

// merge copies the fields a group owns from its part into s.
func merge(s *Sample, p Sample, g group) {
	if g.fs >= 0 {
		if len(p.Filesystems) == 1 {
			s.Filesystems[g.fs] = p.Filesystems[0]
		}
		return
	}
	switch g.name {
	case "boot":
		s.Boot = p.Boot
	case "load":
		s.Load = p.Load
	case "cpu":
		s.CPUUse = p.CPUUse
	case "memory":
		if p.Memory.AvailableShare.Avail != "" { // Linux: the whole memory section
			s.Memory, s.Swap = p.Memory, p.Swap
			return
		}
		s.Memory.Physical, s.Memory.Pressure = p.Memory.Physical, p.Memory.Pressure
		s.Swap.Total, s.Swap.Used = p.Swap.Total, p.Swap.Used
	case "memory-vmstat":
		if p.Memory.Available.Avail == "" {
			return // nothing collected (Linux reads memory in the "memory" group)
		}
		s.Memory.Available, s.Memory.Compressed, s.Memory.Wired = p.Memory.Available, p.Memory.Compressed, p.Memory.Wired
		s.Swap.Swapouts = p.Swap.Swapouts
	case "open_files":
		s.OpenFiles = p.OpenFiles
	case "kernel_zone":
		s.KernelZone = p.KernelZone
	case "agents":
		s.Agents = p.Agents
	}
}

func missAll(vs ...*Value) func(string) {
	return func(reason string) {
		for _, v := range vs {
			*v = Missing(reason)
		}
	}
}

func (c *HostCollector) groups(filesystems []Filesystem) []group {
	src := c.Src
	linux := src.GOOS == "linux"
	gs := []group{
		{"boot", func(ctx context.Context, s *Sample) { s.Boot = c.Src.BootID() },
			func(s *Sample, _ string) { s.Boot = "" }, -1},
		{"load", func(ctx context.Context, s *Sample) { s.Load = c.load() },
			func(s *Sample, r string) { missAll(&s.Load.M1, &s.Load.M5, &s.Load.M15)(r) }, -1},
		{"cpu", func(ctx context.Context, s *Sample) { s.CPUUse = c.cpu(ctx) },
			func(s *Sample, r string) { s.CPUUse = Missing(r) }, -1},
		{"memory", func(ctx context.Context, s *Sample) {
			if linux {
				s.Memory, s.Swap = c.memoryLinux()
			} else {
				s.Memory, s.Swap = c.memorySysctl()
			}
		}, func(s *Sample, r string) {
			m := &s.Memory
			if linux {
				missAll(&m.Physical, &m.Available, &m.AvailableShare, &s.Swap.Total, &s.Swap.Used, &s.Swap.Swapouts)(r)
				notApplicableLinux(m)
				return
			}
			missAll(&m.Physical, &m.Pressure, &s.Swap.Total, &s.Swap.Used)(r)
		}, -1},
		{"memory-vmstat", func(ctx context.Context, s *Sample) {
			if !linux {
				s.Memory, s.Swap = c.memoryVMStat(ctx)
			}
		}, func(s *Sample, r string) {
			if !linux {
				missAll(&s.Memory.Available, &s.Memory.Compressed, &s.Memory.Wired, &s.Swap.Swapouts)(r)
			}
		}, -1},
		{"open_files", func(ctx context.Context, s *Sample) { s.OpenFiles = c.openFiles() },
			func(s *Sample, r string) { missAll(&s.OpenFiles.Used, &s.OpenFiles.Limit, &s.OpenFiles.Share)(r) }, -1},
		{"kernel_zone", func(ctx context.Context, s *Sample) { s.KernelZone = c.kernelZone(ctx) },
			func(s *Sample, r string) { s.KernelZone = KernelZone{Count: Missing(r), Label: KernelZoneLabel} }, -1},
	}
	if c.Agents != nil {
		gs = append(gs, group{"agents", func(ctx context.Context, s *Sample) {
			v := c.Agents.Collect(ctx)
			s.Agents = &v
		}, func(s *Sample, r string) { s.Agents = &AgentView{Avail: Unavailable, Reason: r} }, -1})
	}
	// One budget group per filesystem: a hung mount (statfs that ignores
	// cancellation) never costs the other filesystems their readings.
	// Repeated keys would share an in-flight slot and make the first
	// probe win by order. Leave every conflicting reading unavailable.
	counts := make(map[string]int, len(c.Filesystems))
	for _, t := range c.Filesystems {
		counts[t.Key]++
	}
	for i, t := range c.Filesystems {
		if counts[t.Key] > 1 {
			filesystems[i] = fsMissing(t, "duplicate filesystem key")
			continue
		}
		i, t := i, t
		gs = append(gs, group{"filesystem:" + t.Key,
			func(ctx context.Context, s *Sample) { s.Filesystems = []Filesystem{c.filesystem(t)} },
			func(s *Sample, r string) { s.Filesystems[i] = fsMissing(t, r) }, i})
	}
	return gs
}

func notApplicableLinux(m *Memory) {
	const r = "not available on Linux"
	m.Pressure, m.Compressed, m.Wired, m.WiredShare = NA(r), NA(r), NA(r), NA(r)
}

// BootID reads the current boot identity. An empty string means unavailable.
func (src Sources) BootID() string {
	if src.GOOS == "linux" {
		b, err := src.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	b, err := src.SysctlRaw("kern.boottime")
	if err != nil {
		return ""
	}
	id, err := parseTimevalStruct(b)
	if err != nil {
		return ""
	}
	return id
}

func (c *HostCollector) load() Load {
	src := c.Src
	var l [3]float64
	var err error
	if src.GOOS == "linux" {
		var b []byte
		if b, err = src.ReadFile("/proc/loadavg"); err == nil {
			l, err = parseProcLoadavg(b)
		}
	} else {
		var b []byte
		if b, err = src.SysctlRaw("vm.loadavg"); err == nil {
			l, err = parseLoadavgStruct(b)
		}
	}
	if err != nil {
		r := reason(err)
		return Load{Missing(r), Missing(r), Missing(r)}
	}
	return Load{Num(l[0]), Num(l[1]), Num(l[2])}
}

func (c *HostCollector) cpu(ctx context.Context) Value {
	src := c.Src
	if src.GOOS == "linux" {
		a, err := c.procStat()
		if err != nil {
			return Missing(reason(err))
		}
		if err := src.Sleep(ctx, time.Second); err != nil {
			return Missing(reasonBudget)
		}
		b, err := c.procStat()
		if err != nil {
			return Missing(reason(err))
		}
		use, err := cpuUseBetween(a, b)
		if err != nil {
			return Missing(reason(err))
		}
		return Num(use)
	}
	out, err := src.Helper(ctx, "iostat", helperTimeout, helperMaxOut, "-n", "0", "-c", "2", "-w", "1")
	if err != nil {
		return Missing(reason(err))
	}
	use, err := parseIOStat(out)
	if err != nil {
		return Missing(reason(err))
	}
	return Num(use)
}

func (c *HostCollector) procStat() (cpuTicks, error) {
	b, err := c.Src.ReadFile("/proc/stat")
	if err != nil {
		return cpuTicks{}, err
	}
	return parseProcStatCPU(b)
}

// memorySysctl reads the darwin memory values that come from sysctl.
func (c *HostCollector) memorySysctl() (Memory, Swap) {
	src := c.Src
	var m Memory
	var sw Swap
	phys, err := src.SysctlUint64("hw.memsize")
	if err != nil || phys == 0 {
		m.Physical = Missing(reasonOr(err, "hw.memsize is zero"))
	} else {
		m.Physical = Num(float64(phys))
	}
	if lvl, err := src.SysctlUint32("kern.memorystatus_vm_pressure_level"); err != nil {
		m.Pressure = Missing(reason(err))
	} else {
		switch lvl {
		case 1:
			m.Pressure = Cat("normal")
		case 2:
			m.Pressure = Cat("warning")
		case 4:
			m.Pressure = Cat("critical")
		default:
			m.Pressure = Missing(fmt.Sprintf("unknown pressure level %d", lvl))
		}
	}
	b, err := src.SysctlRaw("vm.swapusage")
	var total, used int64
	if err == nil {
		total, used, err = parseSwapUsageStruct(b)
	}
	if err != nil {
		sw.Total, sw.Used = Missing(reason(err)), Missing(reason(err))
	} else {
		sw.Total, sw.Used = Num(float64(total)), Num(float64(used))
	}
	return m, sw
}

// memoryVMStat reads the darwin page counts from the trusted vm_stat helper.
// It is a separate budget group so a hung helper never discards the sysctl
// values (FR-011).
func (c *HostCollector) memoryVMStat(ctx context.Context) (Memory, Swap) {
	var m Memory
	var sw Swap
	out, err := c.Src.Helper(ctx, "vm_stat", helperTimeout, helperMaxOut)
	var vm vmStat
	if err == nil {
		vm, err = parseVMStat(out)
	}
	if err != nil {
		r := reason(err)
		m.Available, m.Compressed, m.Wired, sw.Swapouts = Missing(r), Missing(r), Missing(r), Missing(r)
		return m, sw
	}
	ps := float64(vm.PageSize)
	m.Available = Num(float64(vm.Pages["free"]+vm.Pages["inactive"]+vm.Pages["speculative"]) * ps)
	m.Compressed = Num(float64(vm.Pages["occupied by compressor"]) * ps)
	m.Wired = Num(float64(vm.Pages["wired down"]) * ps)
	sw.Swapouts = Num(float64(vm.Swapouts))
	return m, sw
}

func (c *HostCollector) memoryLinux() (Memory, Swap) {
	src := c.Src
	var m Memory
	var sw Swap
	notApplicableLinux(&m)
	b, err := src.ReadFile("/proc/meminfo")
	var mi map[string]int64
	if err == nil {
		mi, err = parseMeminfo(b)
	}
	get := func(k string) Value {
		if err != nil {
			return Missing(reason(err))
		}
		v, ok := mi[k]
		if !ok {
			return Missing("/proc/meminfo lacks " + k)
		}
		return Num(float64(v))
	}
	m.Physical, m.Available = get("MemTotal"), get("MemAvailable")
	if m.Physical.OK() && m.Available.OK() && m.Physical.Num > 0 {
		m.AvailableShare = Num(m.Available.Num / m.Physical.Num)
	} else {
		m.AvailableShare = Missing("memory totals unavailable")
	}
	sw.Total = get("SwapTotal")
	if free := get("SwapFree"); sw.Total.OK() && free.OK() {
		sw.Used = Num(sw.Total.Num - free.Num)
	} else {
		sw.Used = Missing("swap totals unavailable")
	}
	vb, verr := src.ReadFile("/proc/vmstat")
	var n int64
	if verr == nil {
		n, verr = parseProcVMStat(vb, "pswpout")
	}
	if verr != nil {
		sw.Swapouts = Missing(reason(verr))
	} else {
		sw.Swapouts = Num(float64(n))
	}
	return m, sw
}

func fsMissing(t FSTarget, r string) Filesystem {
	return Filesystem{Key: t.Key, Path: t.Key, Total: Missing(r), Free: Missing(r), Available: Missing(r), FreeShare: Missing(r),
		FreeBytesWarning: t.FreeBytesWarning, FreeBytesCritical: t.FreeBytesCritical, FillRateWarning: t.FillRateWarning}
}

func (c *HostCollector) filesystem(t FSTarget) Filesystem {
	fi, err := c.Src.Statfs(t.Path)
	if err != nil || fi.Total == 0 {
		return fsMissing(t, reasonOr(err, "filesystem reports zero size"))
	}
	// Check before converting to float64, which can hide a one-byte
	// discrepancy in Free on large volumes.
	if fi.Avail > fi.Free || fi.Free > fi.Total {
		return fsMissing(t, "invalid filesystem capacity")
	}
	f := fsMissing(t, "")
	f.Device = fi.Dev
	if fi.Total >= 1<<53 {
		f.ExactTotal = exactBytes(fi.Total)
	}
	if fi.Avail >= 1<<53 {
		f.ExactAvailable = exactBytes(fi.Avail)
	}
	f.Total, f.Free, f.Available = Num(float64(fi.Total)), Num(float64(fi.Free)), Num(float64(fi.Avail))
	f.FreeShare = Num(float64(fi.Avail) / float64(fi.Total))
	return f
}

func (c *HostCollector) openFiles() OpenFiles {
	src := c.Src
	var used, limit int64
	var err error
	if src.GOOS == "linux" {
		var b []byte
		if b, err = src.ReadFile("/proc/sys/fs/file-nr"); err == nil {
			used, limit, err = parseFileNr(b)
		}
	} else {
		var u, l uint32
		if u, err = src.SysctlUint32("kern.num_files"); err == nil {
			l, err = src.SysctlUint32("kern.maxfiles")
		}
		used, limit = int64(u), int64(l)
		if err == nil && limit == 0 {
			err = fmt.Errorf("kern.maxfiles is zero")
		}
	}
	if err != nil {
		r := reason(err)
		return OpenFiles{Missing(r), Missing(r), Missing(r)}
	}
	return OpenFiles{Num(float64(used)), Num(float64(limit)), Num(float64(used) / float64(limit))}
}

// reason turns an error into a short, specific unavailability reason.
func reason(err error) string {
	if err == nil {
		return "unknown error"
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "permission denied"), strings.Contains(s, "operation not permitted"):
		return "permission denied: " + firstLine(s)
	case strings.Contains(s, "no such file"), strings.Contains(s, "not available"), strings.Contains(s, "not allowlisted"):
		return "source missing: " + firstLine(s)
	case strings.Contains(s, "time limit"), strings.Contains(s, "deadline"):
		return reasonBudget
	}
	return firstLine(s)
}

func reasonOr(err error, fallback string) string {
	if err != nil {
		return reason(err)
	}
	return fallback
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

// kernelZone reads the kernel-zone counter on darwin via the trusted zprint
// helper (FR-009); it does not exist on Linux.
func (c *HostCollector) kernelZone(ctx context.Context) KernelZone {
	kz := KernelZone{Label: KernelZoneLabel}
	if c.Src.GOOS == "linux" {
		kz.Count = NA("not available on Linux")
		return kz
	}
	out, err := c.Src.Helper(ctx, "zprint", helperTimeout, helperMaxOut, "kalloc.1024")
	var n int64
	if err == nil {
		n, err = parseZprint(out)
	}
	if err != nil {
		r := reason(err)
		if strings.Contains(err.Error(), "zone not present") {
			r = "zone not present"
		}
		kz.Count = Missing(r)
		return kz
	}
	kz.Count = Num(float64(n))
	return kz
}
