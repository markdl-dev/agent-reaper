package history

import (
	"bytes"
	"time"

	"golang.org/x/sys/unix"
)

// Append writes one complete record line to the newest segment of series
// for t's UTC day, rolling over to a new segment on a day change, past the
// size limit, or when the segment does not end with a complete line (crash
// guard, FR-024). The line is written with a single write(2) on an O_APPEND
// descriptor and flushed. Nothing is renamed, rewritten or truncated.
func (s *Store) Append(series byte, t time.Time, line []byte) error {
	if series != SeriesSample && series != SeriesGrowth {
		return errf("unknown series %q", series)
	}
	if len(line) == 0 || bytes.IndexByte(line, '\n') >= 0 {
		return errf("a record must be one non-empty line")
	}
	if len(line)+1 > MaxLine {
		return errf("record of %d bytes exceeds the %d-byte limit", len(line), MaxLine)
	}
	day := utcDay(t)
	segs, err := s.segments(series)
	if err != nil {
		return err
	}
	// If the clock moved back, keep appending to the latest day's segment:
	// records carry their own time, and a later-dated name only delays
	// retention, never shortens it.
	for _, sg := range segs {
		if sg.day.After(day) {
			day = sg.day
		}
	}
	seq := 0
	for _, sg := range segs {
		if sg.day.Equal(day) && sg.seq > seq {
			seq = sg.seq
		}
	}
	if seq > 0 {
		name := segName(series, day, seq)
		f, st, err := s.openSegment(name, unix.O_RDWR|unix.O_APPEND) // O_APPEND: writes only append; read for the tail check
		if err != nil {
			return err // a failed check stops recording; nothing is written
		}
		usable := st.Size < maxSegment
		if usable && st.Size > 0 {
			var last [1]byte
			if _, err := unix.Pread(int(f.Fd()), last[:], st.Size-1); err != nil {
				f.Close()
				return errf("cannot read the tail of %s: %v", name, err)
			}
			usable = last[0] == '\n'
		}
		if usable {
			defer f.Close()
			return writeLine(f.Fd(), line)
		}
		f.Close()
	}
	seq++
	if seq > maxSeq {
		return errf("too many segments for %s", day.Format("2006-01-02"))
	}
	name := segName(series, day, seq)
	fd, err := unix.Openat(int(s.dir.Fd()), name, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return errf("cannot create %s/%s: %v", s.path, name, err)
	}
	defer unix.Close(fd)
	if err := unix.Fchmod(fd, 0o600); err != nil { // independent of umask
		return errf("cannot set mode on %s: %v", name, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return errf("cannot inspect %s: %v", name, err)
	}
	if err := s.checkFile(&st, name); err != nil {
		return err
	}
	if err := writeLine(uintptr(fd), line); err != nil {
		return err
	}
	return unix.Fsync(int(s.dir.Fd()))
}

func writeLine(fd uintptr, line []byte) error {
	buf := make([]byte, 0, len(line)+1)
	buf = append(append(buf, line...), '\n')
	n, err := unix.Write(int(fd), buf)
	if err != nil {
		return errf("write failed: %v", err)
	}
	if n != len(buf) {
		return errf("short write (%d of %d bytes)", n, len(buf))
	}
	if err := unix.Fsync(int(fd)); err != nil {
		return errf("flush failed: %v", err)
	}
	return nil
}
