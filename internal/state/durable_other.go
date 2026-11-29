//go:build !darwin

package state

import "os"

// FullSync flushes a file's data to stable storage with fsync.
func FullSync(f *os.File) error { return f.Sync() }

func syncDir(d *os.File) error { return d.Sync() }

// DurableMethod names the flush mechanism for doctor.
func DurableMethod() string { return "fsync" }
