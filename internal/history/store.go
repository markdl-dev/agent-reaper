package history

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// DirName is the monitoring-history directory inside the state directory
// (constitution v1.2.0 Principle I exception; spec FR-002).
const DirName = "samples"

// Series of segments: sample records and growth measurements (research R8).
const (
	SeriesSample = 's'
	SeriesGrowth = 'g'
)

// Bounds.
const (
	MaxLine       = 1 << 20 // a longer line is damaged (FR-024)
	maxSegment    = 4 << 20 // roll over past this size
	maxSeq        = 9999
	youngGuard    = 48 * time.Hour // FR-026: never prune a segment whose day ended < 48 h ago
	maxPruneCalls = 64             // unlinks per Prune call (research R9)
)

// segmentRe is the only name pattern history ever writes or deletes.
var segmentRe = regexp.MustCompile(`^([sg])-(\d{8})-(\d{4})\.jsonl$`)

// ErrAbsent reports that no history directory exists yet.
var ErrAbsent = errors.New("no monitoring history recorded yet")

// Error is a refused history operation (a failed safety check); nothing was
// written or deleted.
type Error struct{ Msg string }

func (e *Error) Error() string { return "history: " + e.Msg }

func errf(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }

// Store is an opened monitoring-history directory. All file operations are
// relative to its descriptor, so a later symlink swap of the path cannot
// redirect them.
type Store struct {
	dir  *os.File
	path string
	uid  int
}

// Close releases the directory descriptor.
func (s *Store) Close() error {
	if s == nil || s.dir == nil {
		return nil
	}
	return s.dir.Close()
}

// Path is the history directory path (for messages; never re-resolved).
func (s *Store) Path() string { return s.path }

// openStateDir opens the (already validated) state directory without
// following a symlink at its last component.
func openStateDir(stateDir string) (int, error) {
	fd, err := unix.Open(stateDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errf("cannot open state directory %s: %v", stateDir, err)
	}
	return fd, nil
}

// Open opens the history directory read-only. It never creates anything; a
// missing directory returns ErrAbsent.
func Open(stateDir string) (*Store, error) { return open(stateDir, false) }

// OpenForWrite opens the history directory, creating it (mode 0700) when
// absent. Only watch calls this (FR-002).
func OpenForWrite(stateDir string) (*Store, error) { return open(stateDir, true) }

func open(stateDir string, create bool) (*Store, error) {
	sfd, err := openStateDir(stateDir)
	if err != nil {
		return nil, err
	}
	defer unix.Close(sfd)
	path := filepath.Join(stateDir, DirName)
	fd, err := unix.Openat(sfd, DirName, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) && create {
		if err := unix.Mkdirat(sfd, DirName, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
			return nil, errf("cannot create %s: %v", path, err)
		}
		if err := unix.Fsync(sfd); err != nil {
			return nil, errf("cannot flush %s: %v", stateDir, err)
		}
		fd, err = unix.Openat(sfd, DirName, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	}
	switch {
	case errors.Is(err, unix.ENOENT):
		return nil, ErrAbsent
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
		return nil, errf("%s is not a directory (symbolic links are refused)", path)
	case err != nil:
		return nil, errf("cannot open %s: %v", path, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, errf("cannot inspect %s: %v", path, err)
	}
	uid := os.Geteuid()
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		unix.Close(fd)
		return nil, errf("%s is not a directory", path)
	case int(st.Uid) != uid:
		unix.Close(fd)
		return nil, errf("%s is owned by another user (uid %d)", path, st.Uid)
	case st.Mode&0o777 != 0o700:
		unix.Close(fd)
		return nil, errf("%s has mode %o; expected 700", path, st.Mode&0o777)
	}
	return &Store{dir: os.NewFile(uintptr(fd), path), path: path, uid: uid}, nil
}

// segment is a parsed segment file name.
type segment struct {
	name   string
	series byte
	day    time.Time // UTC midnight of the segment's day
	seq    int
}

func parseName(name string) (segment, bool) {
	m := segmentRe.FindStringSubmatch(name)
	if m == nil {
		return segment{}, false
	}
	day, err := time.ParseInLocation("20060102", m[2], time.UTC)
	if err != nil {
		return segment{}, false
	}
	seq, _ := strconv.Atoi(m[3])
	if seq < 1 {
		return segment{}, false
	}
	return segment{name: name, series: m[1][0], day: day, seq: seq}, true
}

// utcDay is t's UTC midnight. (Written without a Truncate call so that the
// static append-only guard stays strict.)
func utcDay(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func segName(series byte, day time.Time, seq int) string {
	return fmt.Sprintf("%c-%s-%04d.jsonl", series, day.UTC().Format("20060102"), seq)
}

// segments lists the segment names of one series (0 = all), oldest first.
// Other entries are ignored.
func (s *Store) segments(series byte) ([]segment, error) {
	if _, err := s.dir.Seek(0, 0); err != nil {
		return nil, errf("cannot rewind %s: %v", s.path, err)
	}
	names, err := s.dir.Readdirnames(-1)
	if err != nil {
		return nil, errf("cannot list %s: %v", s.path, err)
	}
	var out []segment
	for _, n := range names {
		sg, ok := parseName(n)
		if !ok || (series != 0 && sg.series != series) {
			continue
		}
		out = append(out, sg)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].series != out[j].series {
			return out[i].series < out[j].series
		}
		if !out[i].day.Equal(out[j].day) {
			return out[i].day.Before(out[j].day)
		}
		return out[i].seq < out[j].seq
	})
	return out, nil
}

// checkFile validates an open or lstat'ed segment: a regular file owned by
// the user, mode 0600, exactly one link (constitution v1.2.0: hard-linked
// segments are refused so no outside file can be reached).
func (s *Store) checkFile(st *unix.Stat_t, name string) error {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return errf("%s/%s is not a regular file", s.path, name)
	case int(st.Uid) != s.uid:
		return errf("%s/%s is owned by another user (uid %d)", s.path, name, st.Uid)
	case st.Mode&0o777 != 0o600:
		return errf("%s/%s has mode %o; expected 600", s.path, name, st.Mode&0o777)
	case st.Nlink != 1:
		return errf("%s/%s has %d hard links; refused", s.path, name, st.Nlink)
	}
	return nil
}

// openSegment opens an existing segment without following links and checks
// it through the descriptor.
func (s *Store) openSegment(name string, flags int) (*os.File, *unix.Stat_t, error) {
	fd, err := unix.Openat(int(s.dir.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		switch {
		case errors.Is(err, unix.ELOOP):
			return nil, nil, errf("%s/%s is a symbolic link; refused", s.path, name)
		case errors.Is(err, unix.EISDIR):
			return nil, nil, errf("%s/%s is not a regular file", s.path, name)
		case isNotExist(err):
			return nil, nil, err
		}
		return nil, nil, errf("cannot open %s/%s: %v", s.path, name, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, nil, errf("cannot inspect %s/%s: %v", s.path, name, err)
	}
	if err := s.checkFile(&st, name); err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(s.path, name)), &st, nil
}

// isNotExist reports a missing entry.
func isNotExist(err error) bool { return errors.Is(err, unix.ENOENT) || errors.Is(err, fs.ErrNotExist) }

// Verify checks every segment of every series (fstatat, no-follow) and
// returns the names that fail the safety checks. The recorder refuses to
// write while any segment fails (constitution v1.2.0 Principle I: damaged
// state stops recording).
func (s *Store) Verify() ([]string, error) {
	segs, err := s.segments(0)
	if err != nil {
		return nil, err
	}
	var bad []string
	for _, sg := range segs {
		var st unix.Stat_t
		if err := unix.Fstatat(int(s.dir.Fd()), sg.name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if isNotExist(err) {
				continue
			}
			bad = append(bad, sg.name)
			continue
		}
		if s.checkFile(&st, sg.name) != nil {
			bad = append(bad, sg.name)
		}
	}
	return bad, nil
}
