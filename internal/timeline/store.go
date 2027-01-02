package timeline

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/state"
	"golang.org/x/sys/unix"
)

const (
	DirName        = "timeline"
	database       = "events.db"
	journal        = database + "-journal"
	maxDB          = 8 << 20
	pageSize       = 4096
	maxPayload     = 3 << 20
	maxFrame       = 32 << 10
	directoryFlags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_DIRECTORY
)

var errStore = errors.New("timeline unavailable")

type Store struct {
	Dir          *state.Dir
	space        func(*os.File) bool
	rows         int
	beforeCommit func()
	syncFile     func(*os.File) error
}

func enoughSpace(fs unix.Statfs_t) bool {
	capacity, err := monitor.StatfsCapacity(fs)
	return err == nil && capacity.Avail >= 64<<20
}

func (s Store) hasSpace(f *os.File) bool {
	if s.space != nil {
		return s.space(f)
	}
	var fs unix.Statfs_t
	return unix.Fstatfs(int(f.Fd()), &fs) == nil && enoughSpace(fs)
}

func (s Store) safe() bool {
	if s.Dir == nil || state.CheckPrivateDirPath(s.Dir.Path) != nil {
		return false
	}
	p, err := filepath.EvalSymlinks(s.Dir.Path)
	return err == nil && p == s.Dir.Path
}

func openAt(dir *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, errStore
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), nil
}

func sameDir(dir *os.File) bool {
	info, err := dir.Stat()
	current, e := os.Lstat(dir.Name())
	return err == nil && e == nil && os.SameFile(info, current) && state.CheckPrivateOpenDir(dir) == nil
}

func entries(dir *os.File, want ...string) bool {
	d, err := openAt(dir, ".", directoryFlags)
	if err != nil {
		return false
	}
	defer d.Close()
	names, err := d.Readdirnames(len(want) + 1)
	slices.Sort(names)
	return (err == nil || err == io.EOF) && slices.Equal(names, want)
}

type custody struct {
	root, dir, db *os.File
	snapshot
}

func (h *custody) attachedDir() bool {
	return sameDir(h.root) && state.PrivateSubdirAttached(h.root, h.dir)
}

func inspect(root *os.File, write bool) (*custody, error) {
	dir, err := openAt(root, DirName, directoryFlags)
	if err != nil {
		return nil, errStore
	}
	h := &custody{root: root, dir: dir}
	ok := false
	defer func() {
		if !ok {
			h.close()
		}
	}()
	if !h.attachedDir() {
		return nil, errStore
	}
	if write && entries(dir) {
		ok = true
		return h, nil
	}
	if !entries(dir, database) {
		return nil, errStore
	}
	var prior unix.Stat_t
	if unix.Fstatat(int(dir.Fd()), database, &prior, unix.AT_SYMLINK_NOFOLLOW) != nil || prior.Mode&unix.S_IFMT != unix.S_IFREG || prior.Nlink != 1 {
		return nil, errStore
	}
	flags := unix.O_RDONLY
	if write {
		flags = unix.O_RDWR
	}
	h.db, err = openAt(dir, database, flags)
	if err != nil || !state.PrivateFileAttached(dir, h.db) {
		return nil, errStore
	}
	info, err := h.db.Stat()
	if err != nil || info.Size() < 2*pageSize || info.Size() > maxDB || info.Size()%pageSize != 0 {
		return nil, errStore
	}
	st := info.Sys().(*syscall.Stat_t)
	if st.Dev != prior.Dev || st.Ino != prior.Ino {
		return nil, errStore
	}
	h.info = info
	h.data = make([]byte, info.Size())
	if _, err = io.ReadFull(h.db, h.data); err != nil || string(h.data[:20]) != "SQLite format 3\x00\x10\x00\x01\x01" {
		return nil, errStore
	}
	// SQLite can ignore whole pages beyond the size in the file header.
	if int64(binary.BigEndian.Uint32(h.data[28:32]))*pageSize != info.Size() {
		return nil, errStore
	}
	ok = true
	return h, nil
}

func (h *custody) close() {
	if h.db != nil {
		h.db.Close()
	}
	h.dir.Close()
}

func (h *custody) unchanged(ctx context.Context) bool {
	if ctx.Err() != nil || !h.attachedDir() {
		return false
	}
	if h.db == nil {
		return entries(h.dir)
	}
	if !state.PrivateFileAttached(h.dir, h.db) {
		return false
	}
	return matchesImage(ctx, h.db, h.data, h.info) && h.attachedDir() && state.PrivateFileAttached(h.dir, h.db)
}

// Compare through the open descriptor. A matching inode and length
// alone cannot detect an in-place overwrite during sync.
func matchesImage(ctx context.Context, file *os.File, image []byte, prior os.FileInfo) bool {
	if ctx.Err() != nil {
		return false
	}
	info, err := file.Stat()
	if err != nil || info.Size() != int64(len(image)) || prior != nil && !info.ModTime().Equal(prior.ModTime()) {
		return false
	}
	var buf [32 << 10]byte
	for off := 0; off < len(image); off += len(buf) {
		if ctx.Err() != nil {
			return false
		}
		chunk := buf[:min(len(buf), len(image)-off)]
		if _, err := file.ReadAt(chunk, int64(off)); err != nil || !bytes.Equal(chunk, image[off:off+len(chunk)]) {
			return false
		}
	}
	end, err := file.Stat()
	return err == nil && end.Size() == info.Size() && end.ModTime().Equal(info.ModTime()) && ctx.Err() == nil
}

// A synced copy of the previous image survives any interrupted overwrite.
// A leftover journal always stops both readers and writers for inspection.
func (h *custody) commit(ctx context.Context, image []byte, held func() bool, syncFile func(*os.File) error) bool {
	if syncFile == nil {
		syncFile = (*os.File).Sync
	}
	const create = unix.O_RDWR | unix.O_CREAT | unix.O_EXCL
	if !h.unchanged(ctx) {
		return false
	}
	// Check the lock last. Both the byte comparison and the syncs can
	// block long enough for another recorder to acquire a replacement.
	attached := func() bool {
		return h.attachedDir() && state.PrivateFileAttached(h.dir, h.db) && held()
	}
	if h.db == nil {
		if !held() {
			return false
		}
		db, err := openAt(h.dir, database, create)
		if err != nil {
			return false
		}
		h.db = db
		if !entries(h.dir, database) || !attached() {
			return false
		}
		_, err = db.Write(image)
		return err == nil && syncFile(db) == nil && h.dir.Sync() == nil &&
			matchesImage(ctx, db, image, nil) && entries(h.dir, database) && attached()
	}
	if !entries(h.dir, database) || !attached() {
		return false
	}
	backup, err := openAt(h.dir, journal, create)
	if err != nil {
		return false
	}
	defer backup.Close()
	intact := func() bool {
		return entries(h.dir, database, journal) && state.PrivateFileAttached(h.dir, backup) && attached()
	}
	if !intact() {
		return false
	}
	if _, err = backup.Write(h.data); err != nil || syncFile(backup) != nil || h.dir.Sync() != nil {
		return false
	}
	if !h.unchanged(ctx) || !matchesImage(ctx, backup, h.data, nil) || !intact() {
		return false
	}
	if _, err = h.db.WriteAt(image, 0); err != nil || !intact() {
		return false
	}
	if h.db.Truncate(int64(len(image))) != nil || syncFile(h.db) != nil {
		return false
	}
	if !matchesImage(ctx, backup, h.data, nil) || !matchesImage(ctx, h.db, image, nil) || !intact() {
		return false
	}
	return unix.Unlinkat(int(h.dir.Fd()), journal, 0) == nil && h.dir.Sync() == nil && attached()
}

func (s Store) Append(parent context.Context, frame Frame) string {
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	if ctx.Err() != nil {
		return "timeout"
	}
	if !s.safe() {
		return "unavailable"
	}
	if !frame.valid() {
		return "invalid"
	}
	data, err := json.Marshal(frame)
	if err != nil || len(data) > maxFrame {
		return "frame_limit"
	}
	if ctx.Err() != nil {
		return "timeout"
	}
	root, err := os.OpenFile(s.Dir.Path, directoryFlags, 0)
	if err != nil {
		return "unsafe_state"
	}
	defer root.Close()
	if !s.hasSpace(root) {
		return "low_disk"
	}
	// Lock can create the lock file. A slow capacity check must not
	// start a write after the append budget has expired.
	if ctx.Err() != nil {
		return "timeout"
	}
	if !sameDir(root) || !s.safe() {
		return "unsafe_state"
	}
	lock, err := state.LockAt(ctx, root)
	if err != nil && ctx.Err() != nil {
		return "timeout"
	}
	if errors.Is(err, state.ErrBusy) {
		return "busy"
	}
	if err != nil {
		return "unsafe_state"
	}
	defer lock.Release()
	if !sameDir(root) || !lock.AttachedTo(root) {
		return "unsafe_state"
	}
	if ctx.Err() != nil {
		return "timeout"
	}
	if err := unix.Mkdirat(int(root.Fd()), DirName, 0700); err != nil {
		if err != unix.EEXIST {
			return "unsafe_state"
		}
	} else if root.Sync() != nil {
		return "write_failed"
	}
	if ctx.Err() != nil {
		return "timeout"
	}
	h, err := inspect(root, true)
	if err != nil {
		return "unsafe_state"
	}
	defer h.close()
	if !s.hasSpace(h.dir) {
		return "low_disk"
	}
	if ctx.Err() != nil {
		return "timeout"
	}
	_, image, err := h.process(ctx, frame, data, s.rows)
	if err != nil {
		return "unavailable"
	}
	if s.beforeCommit != nil {
		s.beforeCommit()
	}
	if ctx.Err() != nil {
		return "timeout"
	}
	if !sameDir(root) {
		return "unsafe_state"
	}
	for _, dir := range []*os.File{root, h.dir} {
		if !s.hasSpace(dir) {
			return "low_disk"
		}
		if ctx.Err() != nil {
			return "timeout"
		}
	}
	if !sameDir(root) || !lock.AttachedTo(root) {
		return "unsafe_state"
	}
	held := func() bool {
		return ctx.Err() == nil && sameDir(root) && lock.AttachedTo(root) && ctx.Err() == nil
	}
	if !h.commit(ctx, image, held, s.syncFile) {
		return "write_failed"
	}
	return "recorded"
}

// Read uses the query's deadline. The CLI bounds the wait for filesystem
// calls that cannot be interrupted by context cancellation.
func (s Store) Read(parent context.Context) ([]Frame, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	if !s.safe() || ctx.Err() != nil {
		return nil, errStore
	}
	root, err := os.OpenFile(s.Dir.Path, directoryFlags, 0)
	if err != nil {
		return nil, errStore
	}
	defer root.Close()
	h, err := inspect(root, false)
	if err != nil {
		return nil, errStore
	}
	defer h.close()
	if ctx.Err() != nil {
		return nil, errStore
	}
	frames, _, err := h.process(ctx, Frame{}, nil, 0)
	if err != nil || !sameDir(root) || !h.unchanged(ctx) || !entries(h.dir, database) || ctx.Err() != nil {
		return nil, errStore
	}
	return frames, nil
}
