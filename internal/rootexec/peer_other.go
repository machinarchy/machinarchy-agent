//go:build !linux

package rootexec

import "net"

// groupPeer refuses everyone: the service is for Linux only.
func groupPeer(*net.UnixConn) bool { return false }
