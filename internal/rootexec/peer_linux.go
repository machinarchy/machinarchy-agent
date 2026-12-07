package rootexec

import (
	"errors"
	"net"
	"os/user"
	"strconv"
	"syscall"
	"unsafe"
)

const (
	// soPeerGroups (Linux 4.13) is not in package syscall. Its value is the
	// same on amd64 and arm64.
	soPeerGroups = 59
	maxGroups    = 65536
)

// groupPeer reports whether the process at the other end of conn may use the
// service, from the kernel's record of it at connect time.
func groupPeer(conn *net.UnixConn) bool {
	group, err := user.LookupGroup(Group)
	if err != nil {
		return false
	}
	gid, err := strconv.ParseUint(group.Gid, 10, 32)
	if err != nil {
		return false
	}
	who, err := peerOf(conn)
	return err == nil && who.allowed(uint32(gid))
}

func peerOf(conn *net.UnixConn) (peer, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return peer{}, err
	}
	var who peer
	var failure error
	err = raw.Control(func(fd uintptr) {
		credentials, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) //nolint:gosec // G115: a file descriptor fits an int
		if err != nil {
			failure = err
			return
		}
		groups := make([]uint32, maxGroups)
		size := uint32(maxGroups * 4)
		_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.SOL_SOCKET, soPeerGroups,
			uintptr(unsafe.Pointer(&groups[0])), uintptr(unsafe.Pointer(&size)), 0) //nolint:gosec // G103: getsockopt needs pointers
		if errno != 0 {
			failure = errno
			return
		}
		who = peer{uid: credentials.Uid, gid: credentials.Gid, groups: groups[:size/4]}
	})
	return who, errors.Join(err, failure)
}
