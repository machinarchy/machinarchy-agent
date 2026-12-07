package rootexec

import (
	"net"
	"os"
	"slices"
	"syscall"
	"testing"
)

func TestPeerCredentialsComeFromTheKernel(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fds[0]), "pair")
	defer file.Close()
	defer syscall.Close(fds[1])
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	who, err := peerOf(conn.(*net.UnixConn))
	if err != nil {
		t.Fatal(err)
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	if who.uid != uint32(os.Getuid()) || who.gid != uint32(os.Getgid()) || len(who.groups) != len(groups) {
		t.Fatalf("peer = %+v, groups = %v", who, groups)
	}
	for _, group := range groups {
		if !slices.Contains(who.groups, uint32(group)) {
			t.Fatalf("group %d missing from %v", group, who.groups)
		}
	}
}
