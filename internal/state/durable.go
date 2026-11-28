package state

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// syncFile flushes a file to stable storage; replaceable in tests to inject
// flush failures.
var syncFile = FullSync

// WriteFileAtomic creates dir/name with mode 0600 and the given content,
// durably: write to a unique temporary file (O_EXCL|O_NOFOLLOW), flush it,
// rename it into place without replacing an existing file, then flush the
// directory. On any error nothing is published.
func WriteFileAtomic(dir, name string, data []byte) error {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return errf("invalid file name %q", name)
	}
	dst := filepath.Join(dir, name)
	if _, err := os.Lstat(dst); err == nil {
		return errf("%s already exists", dst)
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return errf("random: %v", err)
	}
	tmp := filepath.Join(dir, "."+name+"."+hex.EncodeToString(rnd[:])+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return errf("cannot create %s: %v", tmp, err)
	}
	fail := func(e error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return e
	}
	if _, err := f.Write(data); err != nil {
		return fail(errf("write %s: %v", tmp, err))
	}
	if err := syncFile(f); err != nil {
		return fail(errf("flush %s: %v", tmp, err))
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return errf("close %s: %v", tmp, err)
	}
	// Link + unlink refuses to replace an existing destination (rename would).
	if err := os.Link(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return errf("publish %s: %v", dst, err)
	}
	if err := os.Remove(tmp); err != nil {
		return errf("remove %s: %v", tmp, err)
	}
	if err := SyncDir(dir); err != nil {
		return errf("flush directory %s: %v", dir, err)
	}
	return nil
}

// SyncDir flushes a directory's entries to stable storage.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return syncDir(d)
}

// ReplaceFileAtomic durably replaces dir/name (mode 0600) with data: write a
// unique temporary file (O_EXCL|O_NOFOLLOW), flush it, rename it over the
// destination, then flush the directory. Used for small anchor files whose
// whole content changes; on error the previous file stays in place.
func ReplaceFileAtomic(dir, name string, data []byte) error {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return errf("invalid file name %q", name)
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return errf("random: %v", err)
	}
	tmp := filepath.Join(dir, "."+name+"."+hex.EncodeToString(rnd[:])+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return errf("cannot create %s: %v", tmp, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return errf("write %s: %v", tmp, err)
	}
	if err := syncFile(f); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return errf("flush %s: %v", tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return errf("close %s: %v", tmp, err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp)
		return errf("replace %s: %v", name, err)
	}
	if err := SyncDir(dir); err != nil {
		return errf("flush directory %s: %v", dir, err)
	}
	return nil
}
