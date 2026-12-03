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
	_, err := s.AppendBatch(series, t, [][]byte{line})
	return err
}

// AppendBatch appends lines in order to the segment for t's UTC day, like
// Append, with one write and one flush per segment instead of one per line:
// a segment still under the size limit takes lines until it reaches it, then
// a new segment is started. Every line is validated before anything is
// written. It returns how many lines were durably written.
func (s *Store) AppendBatch(series byte, t time.Time, lines [][]byte) (int, error) {
	if series != SeriesSample && series != SeriesGrowth {
		return 0, errf("unknown series %q", series)
	}
	for _, line := range lines {
		if len(line) == 0 || bytes.IndexByte(line, '\n') >= 0 {
			return 0, errf("a record must be one non-empty line")
		}
		if len(line)+1 > MaxLine {
			return 0, errf("record of %d bytes exceeds the %d-byte limit", len(line), MaxLine)
		}
	}
	if len(lines) == 0 {
		return 0, nil
	}
	day := utcDay(t)
	segs, err := s.segments(series)
	if err != nil {
		return 0, err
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
	written := 0
	if seq > 0 {
		name := segName(series, day, seq)
		f, st, err := s.openSegment(name, unix.O_RDWR|unix.O_APPEND) // O_APPEND: writes only append; read for the tail check
		if err != nil {
			return 0, err // a failed check stops recording; nothing is written
		}
		usable := st.Size < maxSegment
		if usable && st.Size > 0 {
			var last [1]byte
			if _, err := unix.Pread(int(f.Fd()), last[:], st.Size-1); err != nil {
				f.Close()
				return 0, errf("cannot read the tail of %s: %v", name, err)
			}
			usable = last[0] == '\n'
		}
		if usable {
			n := fitSegment(st.Size, lines)
			err := writeLines(f.Fd(), lines[:n])
			f.Close()
			if err != nil {
				return 0, err
			}
			written = n
		} else {
			f.Close()
		}
	}
	for written < len(lines) {
		seq++
		if seq > maxSeq {
			return written, errf("too many segments for %s", day.Format("2006-01-02"))
		}
		n, err := s.newSegment(segName(series, day, seq), lines[written:])
		if err != nil {
			return written, err
		}
		written += n
	}
	return written, nil
}

// fitSegment is how many of lines a segment of size bytes takes: lines are
// added while it is under the size limit (so a usable or new segment takes at
// least one, as a single Append would).
func fitSegment(size int64, lines [][]byte) int {
	n := 0
	for n < len(lines) && size < maxSegment {
		size += int64(len(lines[n]) + 1)
		n++
	}
	return n
}

// newSegment creates the segment name and writes the lines that fit.
func (s *Store) newSegment(name string, lines [][]byte) (int, error) {
	fd, err := unix.Openat(int(s.dir.Fd()), name, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return 0, errf("cannot create %s/%s: %v", s.path, name, err)
	}
	defer unix.Close(fd)
	if err := unix.Fchmod(fd, 0o600); err != nil { // independent of umask
		return 0, errf("cannot set mode on %s: %v", name, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, errf("cannot inspect %s: %v", name, err)
	}
	if err := s.checkFile(&st, name); err != nil {
		return 0, err
	}
	n := fitSegment(0, lines)
	if err := writeLines(uintptr(fd), lines[:n]); err != nil {
		return 0, err
	}
	if err := fsyncFD(int(s.dir.Fd())); err != nil {
		return 0, err
	}
	return n, nil
}

// fsyncFD flushes a file or directory; a seam for tests.
var fsyncFD = unix.Fsync

// writeLines writes lines, each ending in a newline, with one write and one
// flush.
func writeLines(fd uintptr, lines [][]byte) error {
	size := 0
	for _, l := range lines {
		size += len(l) + 1
	}
	buf := make([]byte, 0, size)
	for _, l := range lines {
		buf = append(append(buf, l...), '\n')
	}
	n, err := unix.Write(int(fd), buf)
	if err != nil {
		return errf("write failed: %v", err)
	}
	if n != len(buf) {
		return errf("short write (%d of %d bytes)", n, len(buf))
	}
	if err := fsyncFD(int(fd)); err != nil {
		return errf("flush failed: %v", err)
	}
	return nil
}
