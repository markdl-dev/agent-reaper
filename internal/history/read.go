package history

import (
	"bytes"
	"io"
	"time"

	"golang.org/x/sys/unix"
)

// Lines is the result of reading history.
type Lines struct {
	Lines      [][]byte // complete lines, oldest first
	Damaged    int      // incomplete or over-long lines that are not the in-progress tail
	InProgress bool     // the newest segment ends with an incomplete line (a write in flight)
	// CrashTails counts older segments ending with an unterminated line: the
	// remnant of a crash that the append path rolled over (FR-024), not damage.
	CrashTails int
	Refused    []string // segments that failed their safety checks and were not read
}

// Read returns the complete lines of series from segments whose UTC day is
// on or after since's day. It takes no lock (status reads concurrently with
// watch): an incomplete final line of the newest segment is reported as in
// progress, any other incomplete line as damaged (FR-027). Segments failing
// their checks are listed in Refused and not read.
func (s *Store) Read(series byte, since time.Time) (Lines, error) {
	var out Lines
	segs, err := s.segments(series)
	if err != nil {
		return out, err
	}
	sinceDay := utcDay(since)
	for i, sg := range segs {
		if sg.day.Before(sinceDay) && i != len(segs)-1 {
			// Outside the read window: not read, but still safety-checked so a
			// failing segment is never hidden from status (FR-028).
			var st unix.Stat_t
			if err := unix.Fstatat(int(s.dir.Fd()), sg.name, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil && s.checkFile(&st, sg.name) != nil {
				out.Refused = append(out.Refused, sg.name)
			} else if err != nil && !isNotExist(err) {
				out.Refused = append(out.Refused, sg.name)
			}
			continue
		}
		f, st, err := s.openSegment(sg.name, unix.O_RDONLY)
		if err != nil {
			if isNotExist(err) {
				continue // pruned concurrently
			}
			out.Refused = append(out.Refused, sg.name)
			continue
		}
		if st.Size > maxSegment+MaxLine {
			// Segments roll over at maxSegment; a larger one is damaged and is
			// never read into memory by its on-disk length.
			f.Close()
			out.Damaged++
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, maxSegment+MaxLine))
		f.Close()
		if err != nil {
			out.Refused = append(out.Refused, sg.name)
			continue
		}
		newest := i == len(segs)-1
		for len(data) > 0 {
			j := bytes.IndexByte(data, '\n')
			if j < 0 {
				switch {
				case len(data) > MaxLine:
					out.Damaged++
				case newest:
					out.InProgress = true
				default:
					out.CrashTails++
				}
				break
			}
			ln := data[:j]
			data = data[j+1:]
			switch {
			case len(ln) == 0, len(ln)+1 > MaxLine:
				// The append path never writes a blank or over-long line.
				out.Damaged++
			default:
				out.Lines = append(out.Lines, ln)
			}
		}
	}
	return out, nil
}
