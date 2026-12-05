package dashboard

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/state"
)

// clock is an injectable time source for expiry tests.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newClock() *clock { return &clock{t: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)} }

func privateDir(t *testing.T) *state.Dir {
	t.Helper()
	d, err := state.Open(filepath.Join(t.TempDir(), "state"), true)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// listing returns "name mode" for every entry of dir, sorted.
func listing(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		fi, err := os.Lstat(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e.Name()+" "+fi.Mode().String())
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustToken(t *testing.T) string {
	t.Helper()
	tok, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func wantRefused(t *testing.T, err error, what string) {
	t.Helper()
	var re *RefusedError
	var se *state.Error
	if !errors.As(err, &re) && !errors.As(err, &se) {
		t.Fatalf("%s: want a refusal, got %v", what, err)
	}
}

// T006 — the token value (FR-007).
func TestNewToken(t *testing.T) {
	a, b := mustToken(t), mustToken(t)
	if a == b {
		t.Fatal("two tokens are equal")
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != 32 {
		t.Fatalf("token is not 32 base64url bytes: %d %v", len(raw), err)
	}
}

// T006 — the token file is written once, atomically, privately, under the
// state lock (FR-007, FR-055; research R3).
func TestWriteTokenFile(t *testing.T) {
	d := privateDir(t)
	if err := os.WriteFile(filepath.Join(d.Path, "neighbour"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	tok := mustToken(t)
	p, err := WriteTokenFile(context.Background(), d, tok, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(d.Path, TokenFile) {
		t.Fatalf("path %q", p)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode() != 0o600 {
		t.Fatalf("mode %v, want 0600 regular", fi.Mode())
	}
	if got := readFile(t, p); got != tok+"\n" {
		t.Fatalf("content %q", got)
	}
	if got := listing(t, d.Path); got != "dashboard-token -rw-------,lock -rw-------,neighbour -rw-------" {
		t.Fatalf("directory after write: %s", got)
	}
	if readFile(t, filepath.Join(d.Path, "neighbour")) != "keep" {
		t.Fatal("neighbouring file changed")
	}
	// A later start replaces the content; the old token is gone.
	tok2 := mustToken(t)
	if _, err := WriteTokenFile(context.Background(), d, tok2, 0); err != nil {
		t.Fatal(err)
	}
	if readFile(t, p) != tok2+"\n" {
		t.Fatal("token not replaced")
	}
	if _, err := os.Lstat(filepath.Join(d.Path, tokenTemp)); !os.IsNotExist(err) {
		t.Fatal("temporary left behind")
	}
}

func TestWriteTokenFileRefusesHostileEntries(t *testing.T) {
	for _, name := range []string{TokenFile, tokenTemp} {
		t.Run(name+"/symlink", func(t *testing.T) {
			d := privateDir(t)
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, []byte("victim"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(d.Path, name)); err != nil {
				t.Fatal(err)
			}
			_, err := WriteTokenFile(context.Background(), d, mustToken(t), 0)
			wantRefused(t, err, "symlink")
			if readFile(t, target) != "victim" {
				t.Fatal("symlink target changed")
			}
			if fi, err := os.Lstat(filepath.Join(d.Path, name)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatal("refused entry was repaired or removed")
			}
		})
		t.Run(name+"/hardlink", func(t *testing.T) {
			d := privateDir(t)
			other := filepath.Join(d.Path, "other")
			if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(other, filepath.Join(d.Path, name)); err != nil {
				t.Fatal(err)
			}
			_, err := WriteTokenFile(context.Background(), d, mustToken(t), 0)
			wantRefused(t, err, "hard link")
			if readFile(t, other) != "x" {
				t.Fatal("linked file changed")
			}
		})
		t.Run(name+"/directory", func(t *testing.T) {
			d := privateDir(t)
			if err := os.Mkdir(filepath.Join(d.Path, name), 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := WriteTokenFile(context.Background(), d, mustToken(t), 0)
			wantRefused(t, err, "directory")
		})
		t.Run(name+"/fifo", func(t *testing.T) {
			d := privateDir(t)
			if err := syscall.Mkfifo(filepath.Join(d.Path, name), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := WriteTokenFile(context.Background(), d, mustToken(t), 0)
			wantRefused(t, err, "fifo")
		})
		t.Run(name+"/not-private", func(t *testing.T) {
			d := privateDir(t)
			if err := os.WriteFile(filepath.Join(d.Path, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(d.Path, name), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := WriteTokenFile(context.Background(), d, mustToken(t), 0)
			wantRefused(t, err, "mode 0644")
		})
		t.Run(name+"/foreign-owner", func(t *testing.T) {
			d := privateDir(t)
			if err := os.WriteFile(filepath.Join(d.Path, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			old := currentUID
			currentUID = func() int { return os.Getuid() + 1 }
			defer func() { currentUID = old }()
			_, err := WriteTokenFile(context.Background(), d, mustToken(t), 0)
			wantRefused(t, err, "foreign owner")
			if readFile(t, filepath.Join(d.Path, name)) != "x" {
				t.Fatal("foreign file changed")
			}
		})
	}
}

func TestWriteTokenFileRefusesUnsafeStateDirectory(t *testing.T) {
	// Not private at write time.
	d := privateDir(t)
	if err := os.Chmod(d.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := WriteTokenFile(context.Background(), d, mustToken(t), 0)
	wantRefused(t, err, "mode 0755 state directory")
	if _, err := os.Lstat(filepath.Join(d.Path, TokenFile)); !os.IsNotExist(err) {
		t.Fatal("token written into a non-private directory")
	}

	// A state directory that is itself a symbolic link is refused before
	// anything is written; nothing appears at the link target. (Symbolic
	// links in parent directories, such as /var on macOS, are not refused by
	// the existing state-directory rules.)
	target := filepath.Join(t.TempDir(), "real")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "state")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := state.Open(link, true); err == nil {
		t.Fatal("state.Open accepted a symlinked state directory")
	}
	_, err = WriteTokenFile(context.Background(), &state.Dir{Path: link}, mustToken(t), 0)
	wantRefused(t, err, "symlinked state directory")
	if got := listing(t, target); got != "" {
		t.Fatalf("written at the link target: %s", got)
	}
}

func TestWriteTokenFileLeftoverTemporaryAndFailure(t *testing.T) {
	d := privateDir(t)
	// A valid leftover from an interrupted write is removed by the next write.
	if err := os.WriteFile(filepath.Join(d.Path, tokenTemp), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	tok := mustToken(t)
	if _, err := WriteTokenFile(context.Background(), d, tok, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(d.Path, tokenTemp)); !os.IsNotExist(err) {
		t.Fatal("leftover temporary not removed")
	}
	// A failure while writing leaves the previous token and no temporary.
	old := syncToken
	syncToken = func(*os.File) error { return errors.New("injected flush failure") }
	defer func() { syncToken = old }()
	if _, err := WriteTokenFile(context.Background(), d, mustToken(t), 0); err == nil {
		t.Fatal("write succeeded despite flush failure")
	}
	if readFile(t, filepath.Join(d.Path, TokenFile)) != tok+"\n" {
		t.Fatal("previous token damaged by a failed write")
	}
	if _, err := os.Lstat(filepath.Join(d.Path, tokenTemp)); !os.IsNotExist(err) {
		t.Fatal("temporary left after a failed write")
	}
}

// A held state lock makes the write fail with state.ErrBusy after the bounded
// retry, writing nothing; the holder's lock is untouched.
func TestWriteTokenFileBusyLock(t *testing.T) {
	d := privateDir(t)
	held, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	start := time.Now()
	_, err = WriteTokenFile(context.Background(), d, mustToken(t), 300*time.Millisecond)
	if !errors.Is(err, state.ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	if el := time.Since(start); el < 250*time.Millisecond || el > 3*time.Second {
		t.Fatalf("retry took %v", el)
	}
	if got := listing(t, d.Path); got != "lock -rw-------" {
		t.Fatalf("written while the lock was held: %s", got)
	}
	// After the holder releases, a write succeeds (the lock was not damaged).
	held.Release()
	if _, err := WriteTokenFile(context.Background(), d, mustToken(t), 0); err != nil {
		t.Fatal(err)
	}
}

// Review pass 7: an interrupt while waiting for a busy lock ends the wait at
// once, writing nothing.
func TestWriteTokenFileCancelledWhileWaiting(t *testing.T) {
	d := privateDir(t)
	held, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err = WriteTokenFile(ctx, d, mustToken(t), 5*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("cancellation took %v", el)
	}
	if got := listing(t, d.Path); got != "lock -rw-------" {
		t.Fatalf("written after cancellation: %s", got)
	}
}

// Review pass 8: an interrupt that arrives while a lock attempt is running
// (here: right as it succeeds) releases the lock and writes nothing.
func TestWriteTokenFileCancelledDuringLockAttempt(t *testing.T) {
	d := privateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	old := takeLock
	takeLock = func(d *state.Dir) (*state.Lock, error) { cancel(); return d.Lock() }
	defer func() { takeLock = old }()
	_, err := WriteTokenFile(ctx, d, mustToken(t), time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if got := listing(t, d.Path); got != "lock -rw-------" {
		t.Fatalf("written after cancellation: %s", got)
	}
	l, err := d.Lock()
	if err != nil {
		t.Fatalf("lock not released after cancellation: %v", err)
	}
	l.Release()
}

// Review pass 7: a failed session creation does not consume the token.
func TestLoginRandomFailureKeepsToken(t *testing.T) {
	tok := mustToken(t)
	a := NewAuth(tok, newClock().now)
	old := randRead
	randRead = func([]byte) (int, error) { return 0, errors.New("injected random failure") }
	if _, err := a.Login(tok); err == nil || errors.Is(err, ErrBadToken) {
		randRead = old
		t.Fatalf("want a random-source error, got %v", err)
	}
	randRead = old
	if id, err := a.Login(tok); err != nil || id == "" {
		t.Fatalf("token consumed by the failed attempt: %v", err)
	}
}

// T006 — token use: digest only in memory, own value only, single use,
// 10-minute expiry, failed attempts do not consume (FR-009).
func TestAuthToken(t *testing.T) {
	c := newClock()
	tok := mustToken(t)
	a := NewAuth(tok, c.now)
	if strings.Contains(fmt.Sprintf("%+v %#v", a, a), tok) {
		t.Fatal("the token is kept in memory in clear")
	}
	if !a.TokenExpiresAt().Equal(c.t.Add(10 * time.Minute)) {
		t.Fatalf("expiry %v", a.TokenExpiresAt())
	}
	// A value written by another server is never accepted. (Attempts are
	// 16 s apart so the login limiter, tested separately, stays out of the way.)
	if _, err := a.Login(mustToken(t)); !errors.Is(err, ErrBadToken) {
		t.Fatalf("foreign token: %v", err)
	}
	for _, bad := range []string{"", "x", tok[:len(tok)-1], tok + "x", strings.ToUpper(tok)} {
		c.advance(16 * time.Second)
		if _, err := a.Login(bad); !errors.Is(err, ErrBadToken) {
			t.Fatalf("bad token %q: %v", bad, err)
		}
	}
	c.advance(8 * time.Minute)           // 9 min 20 s after issue: still valid
	id, err := a.Login(" " + tok + "\n") // pasted with whitespace
	if err != nil || id == "" {
		t.Fatalf("valid token refused after failed attempts: %v", err)
	}
	if _, err := a.Login(tok); !errors.Is(err, ErrBadToken) {
		t.Fatalf("token reused: %v", err)
	}

	c2 := newClock()
	b := NewAuth(tok, c2.now)
	c2.advance(10*time.Minute + time.Second)
	if _, err := b.Login(tok); !errors.Is(err, ErrBadToken) {
		t.Fatalf("expired token: %v", err)
	}
}

// T007 — login nonces (data-model LoginNonce).
func TestLoginNonces(t *testing.T) {
	c := newClock()
	a := NewAuth(mustToken(t), c.now)
	n, err := a.NewLoginNonce()
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(n); err != nil || len(raw) != 32 {
		t.Fatalf("nonce is not 32 random bytes: %v", err)
	}
	if !a.ConsumeNonce(n) {
		t.Fatal("fresh nonce refused")
	}
	if a.ConsumeNonce(n) {
		t.Fatal("nonce accepted twice")
	}
	if a.ConsumeNonce("") || a.ConsumeNonce("forged") {
		t.Fatal("unknown nonce accepted")
	}
	n2, _ := a.NewLoginNonce()
	c.advance(10*time.Minute + time.Second)
	if a.ConsumeNonce(n2) {
		t.Fatal("expired nonce accepted")
	}
	first, _ := a.NewLoginNonce()
	var last string
	for i := 0; i < 64; i++ {
		last, _ = a.NewLoginNonce()
	}
	if a.ConsumeNonce(first) {
		t.Fatal("65th nonce did not drop the oldest")
	}
	if !a.ConsumeNonce(last) {
		t.Fatal("newest nonce dropped")
	}
}

// T007 — sessions (data-model Session; FR-010…FR-012).
func TestSessions(t *testing.T) {
	c := newClock()
	tok := mustToken(t)
	a := NewAuth(tok, c.now)
	id, err := a.Login(tok)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(id); err != nil || len(raw) != 32 {
		t.Fatalf("session id is not 32 random bytes: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", a, a), id) {
		t.Fatal("session id stored in clear")
	}
	s, ok := a.Session(id)
	if !ok || len(s.CSRF) < 43 {
		t.Fatalf("session lookup: %v %+v", ok, s)
	}
	other, _ := a.newSession()
	if so, _ := a.Session(other); so.CSRF == s.CSRF {
		t.Fatal("CSRF token shared between sessions")
	}
	if _, ok := a.Session("forged"); ok {
		t.Fatal("forged id accepted")
	}

	// Idle expiry: activity within 30 minutes keeps it; 30 idle minutes end it.
	c.advance(29 * time.Minute)
	if _, ok := a.Session(id); !ok {
		t.Fatal("active session expired")
	}
	c.advance(30*time.Minute + time.Second)
	if _, ok := a.Session(id); ok {
		t.Fatal("idle session survived")
	}

	// Total lifetime: 12 hours even when active.
	id2, _ := a.newSession()
	for i := 0; i < 12*3; i++ {
		c.advance(20 * time.Minute)
		if _, ok := a.Session(id2); !ok {
			t.Fatalf("session ended early at step %d", i)
		}
	}
	c.advance(time.Second)
	if _, ok := a.Session(id2); ok {
		t.Fatal("session outlived 12 hours")
	}

	// Logout ends it immediately.
	id3, _ := a.newSession()
	a.Logout(id3)
	if _, ok := a.Session(id3); ok {
		t.Fatal("session survived logout")
	}
	a.Logout("unknown") // harmless

	// At most 16 sessions; the oldest is ended first.
	b := NewAuth(mustToken(t), c.now)
	var ids []string
	for i := 0; i < 17; i++ {
		c.advance(time.Second)
		x, err := b.newSession()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x)
	}
	if _, ok := b.Session(ids[0]); ok {
		t.Fatal("17th session did not end the oldest")
	}
	for _, x := range ids[1:] {
		if _, ok := b.Session(x); !ok {
			t.Fatal("a newer session was ended")
		}
	}
}

func TestCSRFCheck(t *testing.T) {
	a := NewAuth(mustToken(t), newClock().now)
	id, _ := a.newSession()
	s, _ := a.Session(id)
	if !a.CheckCSRF(id, s.CSRF) {
		t.Fatal("valid CSRF refused")
	}
	for _, bad := range []string{"", "x", s.CSRF[:len(s.CSRF)-1], s.CSRF + "x"} {
		if a.CheckCSRF(id, bad) {
			t.Fatalf("CSRF %q accepted", bad)
		}
	}
	if a.CheckCSRF("forged", s.CSRF) {
		t.Fatal("CSRF accepted without a session")
	}
}

// T007 — FR-014: secrets are compared through equalSecret, which hashes both
// values and uses crypto/subtle; no secret is compared with ==.
func TestSecretComparisonsAreConstantTime(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "auth.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]map[string]bool{} // function → called selectors/idents
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		set := map[string]bool{}
		ast.Inspect(fn, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				switch x := c.Fun.(type) {
				case *ast.Ident:
					set[x.Name] = true
				case *ast.SelectorExpr:
					if id, ok := x.X.(*ast.Ident); ok {
						set[id.Name+"."+x.Sel.Name] = true
					}
				}
			}
			return true
		})
		calls[fn.Name.Name] = set
	}
	if !calls["equalSecret"]["subtle.ConstantTimeCompare"] {
		t.Error("equalSecret must use subtle.ConstantTimeCompare")
	}
	for _, fn := range []string{"Login", "CheckCSRF"} {
		if !calls[fn]["equalSecret"] {
			t.Errorf("%s must compare secrets with equalSecret", fn)
		}
	}
	if !equalSecret("abc", "abc") || equalSecret("abc", "abd") || equalSecret("", "a") {
		t.Error("equalSecret gives wrong answers")
	}
}

// T008 — login limiter (data-model LoginLimiter; FR-013).
func TestLoginLimiter(t *testing.T) {
	c := newClock()
	tok := mustToken(t)
	a := NewAuth(tok, c.now)
	for i := 0; i < 5; i++ {
		c.advance(5 * time.Second)
		if _, err := a.Login("wrong"); !errors.Is(err, ErrBadToken) {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	// Blocked: even the right token gets 429-equivalent and is not consumed.
	if _, err := a.Login(tok); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("not blocked after 5 failures: %v", err)
	}
	c.advance(59 * time.Second)
	if _, err := a.Login(tok); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("block ended early: %v", err)
	}
	c.advance(2 * time.Second)
	if _, err := a.Login(tok); err != nil {
		t.Fatalf("token refused after the block: %v", err)
	}

	// Failures spread over more than a minute do not block.
	b := NewAuth(tok, c.now)
	for i := 0; i < 8; i++ {
		c.advance(16 * time.Second)
		if _, err := b.Login("wrong"); !errors.Is(err, ErrBadToken) {
			t.Fatalf("spread failure %d: %v", i, err)
		}
	}
	if _, err := b.Login(tok); err != nil {
		t.Fatalf("blocked by spread-out failures: %v", err)
	}
}
