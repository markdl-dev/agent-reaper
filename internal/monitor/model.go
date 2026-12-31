package monitor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// Availability of a value (data-model.md Value.availability).
type Availability string

// Availabilities.
const (
	Avail          Availability = "ok"
	Unavailable    Availability = "unavailable"
	InsufficientHx Availability = "insufficient_history"
	NotApplicable  Availability = "not_applicable"
)

// Value is a metric reading: a number or a category, or a reason why there
// is none (data-model.md Value.value, Value.availability, Value.reason).
type Value struct {
	Num    float64
	Text   string // categorical values (e.g. pressure level)
	Avail  Availability
	Reason string
}

// Num returns an available numeric value.
func Num(v float64) Value { return Value{Num: v, Avail: Avail} }

// Cat returns an available categorical value.
func Cat(s string) Value { return Value{Text: s, Avail: Avail} }

// Missing returns a value that could not be obtained (FR-011).
func Missing(reason string) Value { return Value{Avail: Unavailable, Reason: reason} }

// NA returns a value that does not exist on this platform or is not
// configured.
func NA(reason string) Value { return Value{Avail: NotApplicable, Reason: reason} }

// NoHistory returns a derived value lacking history.
func NoHistory(reason string) Value { return Value{Avail: InsufficientHx, Reason: reason} }

// OK reports whether the value is available.
func (v Value) OK() bool { return v.Avail == Avail }

type valueJSON struct {
	Value  any          `json:"value,omitempty"`
	Avail  Availability `json:"availability"`
	Reason string       `json:"reason,omitempty"`
}

// MarshalJSON encodes {"value", "availability", "reason"}.
func (v Value) MarshalJSON() ([]byte, error) {
	if v.OK() && v.Text == "" && (math.IsNaN(v.Num) || math.IsInf(v.Num, 0)) {
		v = Missing("non-finite value") // never emit invalid JSON or a fake number
	}
	j := valueJSON{Avail: v.Avail, Reason: v.Reason}
	if j.Avail == "" {
		j.Avail = Unavailable
		j.Reason = "not collected"
	}
	if v.OK() {
		if v.Text != "" {
			j.Value = v.Text
		} else {
			j.Value = v.Num
		}
	}
	b, err := json.Marshal(j)
	if err == nil && v.OK() && v.Text == "" && v.Num == 0 {
		// omitempty drops a numeric zero; keep it explicit.
		b, err = json.Marshal(struct {
			Value  float64      `json:"value"`
			Avail  Availability `json:"availability"`
			Reason string       `json:"reason,omitempty"`
		}{0, v.Avail, v.Reason})
	}
	return b, err
}

// UnmarshalJSON decodes the MarshalJSON form.
func (v *Value) UnmarshalJSON(b []byte) error {
	var j struct {
		Value  json.RawMessage `json:"value"`
		Avail  Availability    `json:"availability"`
		Reason string          `json:"reason"`
	}
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*v = Value{Avail: j.Avail, Reason: j.Reason}
	if j.Avail != Avail {
		// data-model.md Value: a non-ok value has a reason and no value.
		if j.Reason == "" {
			return fmt.Errorf("value: availability %q without a reason", j.Avail)
		}
		if len(j.Value) != 0 && string(j.Value) != "null" {
			return fmt.Errorf("value: availability %q with a value", j.Avail)
		}
		return nil
	}
	if len(j.Value) == 0 || string(j.Value) == "null" {
		if j.Avail == Avail {
			return fmt.Errorf("value: availability ok without a value")
		}
		return nil
	}
	if j.Value[0] == '"' {
		if err := json.Unmarshal(j.Value, &v.Text); err != nil {
			return err
		}
		if v.Text == "" && j.Avail == Avail {
			return fmt.Errorf("value: availability ok with an empty value")
		}
		return nil
	}
	if err := json.Unmarshal(j.Value, &v.Num); err != nil {
		return fmt.Errorf("value: %w", err)
	}
	return nil
}

// Load is the load average (FR-005).
type Load struct {
	M1  Value `json:"m1"`
	M5  Value `json:"m5"`
	M15 Value `json:"m15"`
}

// Memory metrics (FR-006). Pressure is categorical: normal, warning,
// critical.
type Memory struct {
	Physical       Value `json:"physical"`
	Available      Value `json:"available"`
	AvailableShare Value `json:"available_share"`
	Pressure       Value `json:"pressure"`
	Compressed     Value `json:"compressed"`
	Wired          Value `json:"wired"`
	WiredShare     Value `json:"wired_share"`
}

// Swap metrics (FR-006). Swapouts is the cumulative count.
type Swap struct {
	Total    Value `json:"total"`
	Used     Value `json:"used"`
	Swapouts Value `json:"swapouts"`
}

// Filesystem is one monitored filesystem (FR-007). Key identifies it across
// samples; Path is redacted for display by the renderers.
type Filesystem struct {
	Key  string `json:"key"`
	Path string `json:"path"`
	// Device identifies the filesystem actually mounted at Path, so rates are
	// never computed across a different filesystem (for example after an
	// unmount leaves the bare mount-point directory).
	Device    uint64 `json:"device,omitempty"`
	Total     Value  `json:"total"`
	Free      Value  `json:"free"`
	Available Value  `json:"available"`
	FreeShare Value  `json:"free_share"`
	// At 2^53 and above, adjacent byte counts can round to the same Value.
	ExactTotal     exactBytes `json:"exact_total_bytes,omitempty"`
	ExactAvailable exactBytes `json:"exact_available_bytes,omitempty"`
	// Absolute thresholds configured for this filesystem (bytes, bytes/h).
	FreeBytesWarning  *int64 `json:"-"`
	FreeBytesCritical *int64 `json:"-"`
	FillRateWarning   *int64 `json:"-"`
}

// UnmarshalJSON starts each filesystem with empty counts, even when
// encoding/json reuses a slice element from the previous watch sample.
func (f *Filesystem) UnmarshalJSON(data []byte) error {
	type plain Filesystem
	var wire struct {
		plain
		Device lossField[uint64] `json:"device"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	*f = Filesystem(wire.plain)
	if wire.Device.value != nil {
		f.Device = *wire.Device.value
	}
	return nil
}

// Zero in memory means the field was absent. A supplied count must
// be an unsigned integer in the range where we store exact readings.
type exactBytes uint64

func (n *exactBytes) UnmarshalJSON(data []byte) error {
	var count uint64
	if err := json.Unmarshal(data, &count); err != nil {
		return err
	}
	if *n != 0 || count < 1<<53 {
		return fmt.Errorf("invalid or repeated exact byte count")
	}
	*n = exactBytes(count)
	return nil
}

// OpenFiles is host-wide open-file usage (FR-008).
type OpenFiles struct {
	Used  Value `json:"used"`
	Limit Value `json:"limit"`
	Share Value `json:"share"`
}

// KernelZoneLabel accompanies every kernel-zone output (spec FR-009, H26).
const KernelZoneLabel = "unverified upstream hypothesis — not a diagnosis"

// KernelZone is the in-use element count of the 1 KiB general-purpose kernel
// allocation zone (data-model.md Sample.kernel_zone).
type KernelZone struct {
	Count Value  `json:"count"`
	Label string `json:"label"`
}

// Sample is one observation (data-model.md Sample).
type Sample struct {
	// Private watch evidence is serialized only in the enclosing Record.
	LossScopes     []LossScope `json:"-"`
	recordInterval time.Duration
	recordMaxGap   time.Duration

	Time        time.Time    `json:"time"`
	Boot        string       `json:"boot"`
	Platform    string       `json:"platform"`
	CPUs        int          `json:"cpus"`
	Load        Load         `json:"load"`
	CPUUse      Value        `json:"cpu_use"`
	Memory      Memory       `json:"memory"`
	Swap        Swap         `json:"swap"`
	Filesystems []Filesystem `json:"filesystems"`
	OpenFiles   OpenFiles    `json:"open_files"`
	KernelZone  KernelZone   `json:"kernel_zone"`
	// Agents is the agent-process view (increment B); absent in records
	// written before it existed.
	Agents *AgentView `json:"agents,omitempty"`
	// Probe is the gateway-health result when a probe is configured
	// (increment C); recorded without its address (FR-036).
	Probe         *ProbeResult `json:"probe,omitempty"`
	Overrun       bool         `json:"overrun,omitempty"`
	BudgetReasons []string     `json:"budget_reasons,omitempty"`
}

// NamedValue is a metric value with its dotted name (as in the JSON).
type NamedValue struct {
	Name  string
	Value Value
}

// Metrics lists every host metric of the sample by name.
func (s Sample) Metrics() []NamedValue {
	out := []NamedValue{
		{"load.m1", s.Load.M1}, {"load.m5", s.Load.M5}, {"load.m15", s.Load.M15},
		{"cpu_use", s.CPUUse},
		{"memory.physical", s.Memory.Physical}, {"memory.available", s.Memory.Available},
		{"memory.available_share", s.Memory.AvailableShare}, {"memory.pressure", s.Memory.Pressure},
		{"memory.compressed", s.Memory.Compressed}, {"memory.wired", s.Memory.Wired}, {"memory.wired_share", s.Memory.WiredShare},
		{"swap.total", s.Swap.Total}, {"swap.used", s.Swap.Used}, {"swap.swapouts", s.Swap.Swapouts},
		{"open_files.used", s.OpenFiles.Used}, {"open_files.limit", s.OpenFiles.Limit}, {"open_files.share", s.OpenFiles.Share},
		{"kernel_zone.count", s.KernelZone.Count},
	}
	for _, f := range s.Filesystems {
		p := "filesystem:" + f.Key + "."
		out = append(out, NamedValue{p + "total", f.Total}, NamedValue{p + "free", f.Free},
			NamedValue{p + "available", f.Available}, NamedValue{p + "free_share", f.FreeShare})
	}
	return out
}
