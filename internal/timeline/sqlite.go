package timeline

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"sync"
	"time"

	"modernc.org/libc"
	_ "modernc.org/sqlite"
	lib "modernc.org/sqlite/lib"
	"modernc.org/sqlite/vfs"
)

const (
	schema    = "CREATE TABLE events(at INTEGER PRIMARY KEY,payload BLOB NOT NULL)"
	heapLimit = 32 << 20
	maxRows   = 4096
)

// The bundled engine defaults to memory accounting off. In that mode
// hard_heap_limit can report a limit without enforcing it. Configure the
// process-wide allocator before the first connection or VFS registration.
var configureSQLite = sync.OnceValue(func() bool {
	tls := libc.NewTLS()
	defer tls.Close()
	arg := tls.Alloc(8)
	defer tls.Free(8)
	if lib.Xsqlite3_config(tls, lib.SQLITE_CONFIG_MEMSTATUS, libc.VaList(arg, int32(1))) != lib.SQLITE_OK {
		return false
	}
	lib.Xsqlite3_hard_heap_limit64(tls, heapLimit)
	return lib.Xsqlite3_hard_heap_limit64(tls, -1) == heapLimit
})

func withSQLite(ctx context.Context, run func(*sql.Conn) error) error {
	if !configureSQLite() {
		return errStore
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return err
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	var limit int
	if c.QueryRowContext(ctx, "PRAGMA hard_heap_limit").Scan(&limit) != nil || limit != heapLimit {
		return errStore
	}
	if _, err := c.ExecContext(ctx, "PRAGMA trusted_schema=OFF; PRAGMA temp_store=MEMORY; PRAGMA page_size=4096; PRAGMA max_page_count=2048;"); err != nil {
		return err
	}
	return run(c)
}

// Give SQLite only the bytes read through the validated descriptor.
// No path in the state tree is ever passed to SQLite.
type snapshot struct {
	data []byte
	info fs.FileInfo
}

type snapshotFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f snapshotFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (snapshotFile) Close() error                 { return nil }
func (s snapshot) Open(name string) (fs.File, error) {
	if name != database {
		return nil, fs.ErrNotExist
	}
	return snapshotFile{bytes.NewReader(s.data), s.info}, nil
}

func readFrames(ctx context.Context, c *sql.Conn, name string, incoming []Crossing) ([]Frame, []int, error) {
	if _, err := c.ExecContext(ctx, "ATTACH ? AS prior", "file:events.db?immutable=1&mode=ro&vfs="+name); err != nil {
		return nil, nil, errStore
	}
	var app, version, count int
	var check, ddl string
	if c.QueryRowContext(ctx, "PRAGMA prior.application_id").Scan(&app) != nil || app != 1095914565 ||
		c.QueryRowContext(ctx, "PRAGMA prior.user_version").Scan(&version) != nil || version != 1 ||
		c.QueryRowContext(ctx, "SELECT count(*),sql FROM prior.sqlite_schema").Scan(&count, &ddl) != nil || count != 1 || ddl != schema ||
		c.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM prior.events LIMIT ?)", maxRows+1).Scan(&count) != nil || count < 1 || count > maxRows ||
		c.QueryRowContext(ctx, "PRAGMA prior.quick_check(1)").Scan(&check) != nil || check != "ok" {
		return nil, nil, errStore
	}
	rows, err := c.QueryContext(ctx, `SELECT at, CASE WHEN typeof(payload)='blob' AND length(payload)<=? THEN payload END
 FROM prior.events ORDER BY at LIMIT ?`, maxFrame, maxRows+1)
	if err != nil {
		return nil, nil, errStore
	}
	defer rows.Close()
	var frames []Frame
	var sizes []int
	ids := make(map[string]bool)
	for _, a := range incoming {
		ids[a.ID] = true
	}
	total := 0
	for rows.Next() {
		var at int64
		var raw []byte
		var f Frame
		if len(frames) >= maxRows || rows.Scan(&at, &raw) != nil || len(raw) > maxPayload-total || json.Unmarshal(raw, &f) != nil || !f.validWith(ids) || f.At.UnixMicro() != at {
			return nil, nil, errStore
		}
		canonical, err := json.Marshal(f)
		if err != nil || !bytes.Equal(canonical, raw) {
			return nil, nil, errStore
		}
		frames = append(frames, f)
		sizes = append(sizes, len(raw))
		total += len(raw)
	}
	if rows.Err() != nil || len(frames) != count || frames[len(frames)-1].At.Sub(frames[0].At) > 24*time.Hour {
		return nil, nil, errStore
	}
	return frames, sizes, nil
}

// Build a complete image only after every prior row passes validation,
// including rows that will expire. The attached snapshot cannot change.
func (s snapshot) process(ctx context.Context, next Frame, data []byte, limit int) ([]Frame, []byte, error) {
	if !configureSQLite() {
		return nil, nil, errStore
	}
	var name string
	if s.info != nil {
		n, store, err := vfs.New(s)
		if err != nil {
			return nil, nil, errStore
		}
		defer store.Close()
		name = n
	}
	var frames []Frame
	var image []byte
	err := withSQLite(ctx, func(c *sql.Conn) error {
		var sizes []int
		if name != "" {
			var err error
			frames, sizes, err = readFrames(ctx, c, name, next.Alerts)
			if err != nil {
				return err
			}
		}
		if data == nil {
			return nil
		}
		at := next.At
		if len(frames) > 0 && at.UnixMicro() <= frames[len(frames)-1].At.UnixMicro() {
			return errStore
		}
		if _, err := c.ExecContext(ctx, schema+"; PRAGMA user_version=1; PRAGMA application_id=1095914565;"); err != nil {
			return err
		}
		if limit <= 0 || limit > maxRows {
			limit = maxRows
		}
		first := len(frames)
		left := maxPayload - len(data)
		for first > 0 && len(frames)-first+1 < limit && sizes[first-1] <= left && at.Sub(frames[first-1].At) <= 24*time.Hour {
			first--
			left -= sizes[first]
		}
		if first < len(frames) {
			if _, err := c.ExecContext(ctx, "INSERT INTO main.events SELECT * FROM prior.events WHERE at>=?", frames[first].At.UnixMicro()); err != nil {
				return err
			}
		}
		if _, err := c.ExecContext(ctx, "INSERT INTO main.events VALUES(?,?)", at.UnixMicro(), data); err != nil {
			return err
		}
		return c.Raw(func(driver any) error {
			var err error
			image, err = driver.(interface{ Serialize() ([]byte, error) }).Serialize()
			if err != nil || len(image) < 2*pageSize || len(image) > maxDB {
				return errStore
			}
			return nil
		})
	})
	if err != nil || ctx.Err() != nil {
		return nil, nil, errStore
	}
	return frames, image, nil
}
