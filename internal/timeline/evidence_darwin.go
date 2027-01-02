package timeline

import (
	"context"
	"encoding/binary"
	"os"
	"syscall"
	"unsafe"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"golang.org/x/sys/unix"
)

// One targeted table entry. Never request arguments or the environment.
func identify(pid int) (Process, int, bool) {
	if pid <= 1 || pid == os.Getpid() {
		return Process{}, 0, false
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(k.Proc.P_pid) != pid || int(k.Eproc.Ucred.Uid) != os.Getuid() || k.Proc.P_stat == 5 {
		return Process{}, 0, false
	}
	start := k.Proc.P_starttime
	p := Process{pid, start.Sec*1e6 + int64(start.Usec)}
	return p, int(k.Eproc.Ppid), p.valid()
}

// Darwin sys/proc_info.h, PROC_INFO_CALL_PIDINFO / PIDFDINFO,
// PROC_PIDLISTFDS / PROC_PIDFDVNODEINFO. The fixed-width vnode_fdinfo
// contains proc_fileinfo (24 bytes) and vnode_info, without a path.
func procInfo(call, pid, fd int, b []byte) int {
	//lint:ignore SA1019 x/sys has no libproc wrapper. Require exact ABI lengths and fail closed on unsupported kernels.
	n, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, uintptr(call), uintptr(pid), 1, uintptr(fd), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	if errno != 0 || n > uintptr(len(b)) {
		return -1
	}
	return int(n)
}
func writable(ctx context.Context, pid int) ([]hygiene.FileID, bool) {
	var list [128 * 8]byte
	n := procInfo(2, pid, 0, list[:])
	if n < 0 || n%8 != 0 || n == len(list) {
		return nil, false
	}
	var out []hygiene.FileID
	order := binary.NativeEndian
	for i := 0; i < n; i += 8 {
		if ctx.Err() != nil {
			return nil, false
		}
		if order.Uint32(list[i+4:]) != 1 {
			continue
		} // PROX_FDTYPE_VNODE
		var b [176]byte
		if procInfo(3, pid, int(order.Uint32(list[i:])), b[:]) != len(b) {
			return nil, false
		}
		// fi_openflags uses FWRITE (2). The vnode must be a regular file.
		if order.Uint32(b[:])&2 == 0 || order.Uint16(b[28:])&unix.S_IFMT != unix.S_IFREG || order.Uint16(b[30:]) != 1 {
			continue
		}
		out = append(out, hygiene.FileID{Device: uint64(order.Uint32(b[24:])), Inode: order.Uint64(b[32:])})
	}
	return out, true
}
