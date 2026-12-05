package dashboard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/state"
)

// Lifetimes and bounds (research R3, R4, R5b, R7; data-model).
const (
	TokenTTL    = 10 * time.Minute
	nonceTTL    = 10 * time.Minute
	maxNonces   = 64
	sessionIdle = 30 * time.Minute
	sessionMax  = 12 * time.Hour
	maxSessions = 16
	failWindow  = time.Minute
	maxFailures = 5
	blockFor    = 60 * time.Second

	// LockRetry bounds how long start waits for the state lock (research R3).
	LockRetry = 2 * time.Second
	lockPoll  = 50 * time.Millisecond
)

// TokenFile is the token file's name in the state directory; tokenTemp is
// the one fixed temporary name the constitution's exception allows.
const (
	TokenFile = "dashboard-token"
	tokenTemp = "dashboard-token.tmp"
)

var (
	// currentUID and syncToken are seams for tests (foreign owner, flush
	// failure).
	currentUID = os.Getuid
	syncToken  = state.FullSync
	randRead   = rand.Read         // seam for random-source failures
	takeLock   = (*state.Dir).Lock // seam for cancellation during a lock attempt

	// ErrBadToken means the submitted token is wrong, used, expired or not
	// this server's own.
	ErrBadToken = errors.New("the login token is not valid")
	// ErrRateLimited means logins are blocked after repeated failures.
	ErrRateLimited = errors.New("too many failed logins; try again in a minute")
)

func random32() (string, error) {
	var b [32]byte
	if _, err := randRead(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// NewToken returns a new login token: 32 random bytes, base64url (FR-007).
func NewToken() (string, error) { return random32() }

// WriteTokenFile writes token to <state>/dashboard-token under constitution
// v1.4.0's dashboard-authentication exception (research R3):
//
//  1. the state directory must still pass the private-directory rules (a
//     symbolic link is refused);
//  2. the state lock is taken without waiting, retried for at most retry;
//     still busy → state.ErrBusy, nothing written;
//  3. dashboard-token and dashboard-token.tmp must each be absent or a
//     private, regular, owner-owned file with one hard link, else refused; a
//     valid leftover temporary is removed;
//  4. the temporary is created exclusively without following links (0600),
//     written, flushed, renamed over the token file, and the directory is
//     flushed; on any error the temporary is removed;
//  5. the lock is released.
//
// Nothing else is created, changed or removed. It returns the token path.
func WriteTokenFile(ctx context.Context, d *state.Dir, token string, retry time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := state.CheckPrivateDirPath(d.Path); err != nil {
		var se *state.Error
		if errors.As(err, &se) {
			return "", err
		}
		return "", &RefusedError{Msg: fmt.Sprintf("cannot use state directory %s: %v", d.Path, err)}
	}
	lock, err := lockWithRetry(ctx, d, retry)
	if err != nil {
		return "", err
	}
	defer lock.Release()
	if err := ctx.Err(); err != nil {
		return "", err
	}

	dst := filepath.Join(d.Path, TokenFile)
	tmp := filepath.Join(d.Path, tokenTemp)
	for _, p := range []string{dst, tmp} {
		if err := checkTokenEntry(p); err != nil {
			return "", err
		}
	}
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("remove leftover %s: %w", tmp, err)
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", fmt.Errorf("create %s: %w", tmp, err)
	}
	fail := func(e error) (string, error) {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", e
	}
	if err := f.Chmod(0o600); err != nil { // independent of the umask
		return fail(fmt.Errorf("chmod %s: %w", tmp, err))
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		return fail(fmt.Errorf("write %s: %w", tmp, err))
	}
	if err := syncToken(f); err != nil {
		return fail(fmt.Errorf("flush %s: %w", tmp, err))
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("replace %s: %w", dst, err)
	}
	if err := state.SyncDir(d.Path); err != nil {
		return "", fmt.Errorf("flush directory %s: %w", d.Path, err)
	}
	return dst, nil
}

// lockWithRetry takes the state lock without waiting, retrying for at most
// retry; an interrupt (ctx) ends the wait at once with nothing taken.
func lockWithRetry(ctx context.Context, d *state.Dir, retry time.Duration) (*state.Lock, error) {
	deadline := time.Now().Add(retry)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l, err := takeLock(d)
		if cerr := ctx.Err(); cerr != nil {
			// Interrupted during the attempt: give the lock back, write nothing.
			if l != nil {
				_ = l.Release()
			}
			return nil, cerr
		}
		if !errors.Is(err, state.ErrBusy) || !time.Now().Before(deadline) {
			return l, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

// checkTokenEntry refuses anything at p other than nothing or a private,
// regular, owner-owned file with exactly one hard link (FR-055). Nothing is
// repaired or widened.
func checkTokenEntry(p string) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &RefusedError{Msg: fmt.Sprintf("cannot inspect %s: %v", p, err)}
	}
	refuse := func(why string) error { return &RefusedError{Msg: fmt.Sprintf("refusing to replace %s: %s", p, why)} }
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return refuse("it is a symbolic link")
	case !fi.Mode().IsRegular():
		return refuse("it is not a regular file")
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return refuse("its owner cannot be read")
	}
	switch {
	case int(st.Uid) != currentUID():
		return refuse(fmt.Sprintf("it is owned by another user (uid %d)", st.Uid))
	case st.Nlink != 1:
		return refuse(fmt.Sprintf("it has %d hard links", st.Nlink))
	case fi.Mode().Perm() != 0o600:
		return refuse(fmt.Sprintf("it has mode %v; expected 0600", fi.Mode().Perm()))
	}
	return nil
}

// Session is a copy of a live session's public fields.
type Session struct {
	CSRF string
	// Prefix is the session's secret path prefix: its pages live under
	// /s/<Prefix>/ and its cookie is scoped to that path (DR-021).
	Prefix    string
	CreatedAt time.Time
	LastSeen  time.Time
}

type session struct {
	prefix    string
	csrf      string
	createdAt time.Time
	lastSeen  time.Time
}

// Auth holds the login token's digest, login nonces, sessions and the login
// limiter, all in memory (FR-011). Secrets are kept only as SHA-256 digests;
// the token value itself is never stored.
type Auth struct {
	mu  sync.Mutex
	now func() time.Time

	tokenDigest  [32]byte
	tokenExpires time.Time
	tokenUsed    bool

	nonces     map[[32]byte]time.Time
	nonceOrder [][32]byte

	sessions map[[32]byte]*session

	failures     []time.Time
	blockedUntil time.Time
}

// NewAuth keeps the digest of this server's own token; no other value is
// ever accepted (a token written later by another server fails closed).
func NewAuth(token string, now func() time.Time) *Auth {
	return &Auth{
		now:          now,
		tokenDigest:  sha256.Sum256([]byte(token)),
		tokenExpires: now().Add(TokenTTL),
		nonces:       map[[32]byte]time.Time{},
		sessions:     map[[32]byte]*session{},
	}
}

// TokenExpiresAt is when the unused token stops working.
func (a *Auth) TokenExpiresAt() time.Time { return a.tokenExpires }

// equalSecret compares two secrets in constant time (FR-014): both are hashed
// first, so neither length nor matching prefix shows in the timing.
func equalSecret(x, y string) bool {
	hx, hy := sha256.Sum256([]byte(x)), sha256.Sum256([]byte(y))
	return subtle.ConstantTimeCompare(hx[:], hy[:]) == 1
}

// NewLoginNonce issues a login-form CSRF nonce valid for 10 minutes; at most
// 64 are outstanding, the oldest dropped first.
func (a *Auth) NewLoginNonce() (string, error) {
	n, err := random32()
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	k := sha256.Sum256([]byte(n))
	a.nonces[k] = a.now().Add(nonceTTL)
	a.nonceOrder = append(a.nonceOrder, k)
	for len(a.nonces) > maxNonces && len(a.nonceOrder) > 0 {
		delete(a.nonces, a.nonceOrder[0])
		a.nonceOrder = a.nonceOrder[1:]
	}
	if len(a.nonceOrder) > 4*maxNonces { // drop keys already consumed
		live := a.nonceOrder[:0]
		for _, k := range a.nonceOrder {
			if _, ok := a.nonces[k]; ok {
				live = append(live, k)
			}
		}
		a.nonceOrder = live
	}
	return n, nil
}

// ConsumeNonce spends a nonce, valid or not, and reports whether it was a
// live one. Lookup is by digest, so timing reveals nothing about the value.
func (a *Auth) ConsumeNonce(v string) bool {
	if v == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	k := sha256.Sum256([]byte(v))
	exp, ok := a.nonces[k]
	delete(a.nonces, k)
	return ok && a.now().Before(exp)
}

// Login exchanges the token for a session (FR-009, FR-013). While blocked,
// every attempt is refused without checking the token. A wrong, used,
// expired or foreign token counts as a failure and never consumes the token.
func (a *Auth) Login(token string) (string, error) {
	submitted := strings.TrimSpace(token)
	// Create the session's secrets first: a random-source failure must not
	// consume the one-time token (the token check and the session insert
	// then happen together under the lock).
	ns, err := newSessionSecrets()
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	now := a.now()
	if now.Before(a.blockedUntil) {
		a.mu.Unlock()
		return "", ErrRateLimited
	}
	digest := sha256.Sum256([]byte(submitted))
	valid := equalSecret(string(digest[:]), string(a.tokenDigest[:])) && !a.tokenUsed && now.Before(a.tokenExpires)
	if !valid {
		recent := a.failures[:0]
		for _, f := range a.failures {
			if now.Sub(f) < failWindow {
				recent = append(recent, f)
			}
		}
		a.failures = append(recent, now)
		if len(a.failures) >= maxFailures {
			a.blockedUntil = now.Add(blockFor)
			a.failures = nil
		}
		a.mu.Unlock()
		return "", ErrBadToken
	}
	a.tokenUsed = true
	a.insertLocked(ns)
	a.mu.Unlock()
	return ns.id, nil
}

type sessionSecrets struct{ id, csrf, prefix string }

func newSessionSecrets() (sessionSecrets, error) {
	var ns sessionSecrets
	var err error
	if ns.id, err = random32(); err != nil {
		return ns, err
	}
	if ns.csrf, err = random32(); err != nil {
		return ns, err
	}
	ns.prefix, err = random32()
	return ns, err
}

// newSession creates a session (used by Login and tests).
func (a *Auth) newSession() (string, error) {
	ns, err := newSessionSecrets()
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.insertLocked(ns)
	return ns.id, nil
}

// insertLocked stores a session; at most 16 exist, the oldest ended first.
// Caller holds a.mu.
func (a *Auth) insertLocked(ns sessionSecrets) {
	now := a.now()
	for len(a.sessions) >= maxSessions {
		var oldest [32]byte
		first := true
		for k, s := range a.sessions {
			if first || s.createdAt.Before(a.sessions[oldest].createdAt) {
				oldest, first = k, false
			}
		}
		delete(a.sessions, oldest)
	}
	a.sessions[sha256.Sum256([]byte(ns.id))] = &session{prefix: ns.prefix, csrf: ns.csrf, createdAt: now, lastSeen: now}
}

// lookup returns the live session for id and refreshes its idle timer;
// expired sessions are ended. Caller holds a.mu.
func (a *Auth) lookup(id string) (*session, bool) {
	if id == "" {
		return nil, false
	}
	k := sha256.Sum256([]byte(id))
	s, ok := a.sessions[k]
	if !ok {
		return nil, false
	}
	now := a.now()
	if now.Sub(s.lastSeen) > sessionIdle || now.Sub(s.createdAt) > sessionMax {
		delete(a.sessions, k)
		return nil, false
	}
	s.lastSeen = now
	return s, true
}

// Session returns the live session for a cookie value.
func (a *Auth) Session(id string) (Session, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.lookup(id)
	if !ok {
		return Session{}, false
	}
	return Session{CSRF: s.csrf, Prefix: s.prefix, CreatedAt: s.createdAt, LastSeen: s.lastSeen}, true
}

// CheckCSRF reports whether v is the CSRF token of the live session id.
func (a *Auth) CheckCSRF(id, v string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.lookup(id)
	return ok && v != "" && equalSecret(v, s.csrf)
}

// Logout ends a session immediately (FR-012).
func (a *Auth) Logout(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, sha256.Sum256([]byte(id)))
}

// CheckTokenEntries reports, without writing anything, whether serve could
// write its token file in dir: dashboard-token and dashboard-token.tmp must
// each be absent or a private, regular, owner-owned file with one hard link
// (the same checks the start-up write applies; doctor uses it, FR-061).
func CheckTokenEntries(dir string) error {
	for _, name := range []string{TokenFile, tokenTemp} {
		if err := checkTokenEntry(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
