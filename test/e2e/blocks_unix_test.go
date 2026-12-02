package e2e

import (
	"os"
	"syscall"
)

func blocksOf(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks)
	}
	return fi.Size() / 512
}
