//go:build linux

package capabilities

import (
	"io"
	"net"
	"os"
	"strings"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func collectPlatformFacts(facts *agentv1.SystemFacts) {
	container := inContainer()
	osRelease := "/etc/os-release"
	if container {
		// The container's own os-release describes the image, not the host.
		osRelease = containerOSRelease
	}
	if data, ok := readSmallFile(osRelease); ok {
		facts.OS.Name, facts.OS.Version = parseOSRelease(data)
	}
	// /proc/sys/kernel/osrelease is the host kernel even inside containers and
	// avoids syscall.Utsname, whose fields are int8 on amd64/arm64 but uint8 on
	// linux/arm and ppc64le (the previous implementation did not compile there).
	if data, ok := readSmallFile("/proc/sys/kernel/osrelease"); ok {
		facts.OS.Kernel = sanitize(strings.TrimSpace(string(data)), 128)
	}
	if data, ok := readSmallFile("/proc/meminfo"); ok {
		facts.Memory = parseMeminfo(data)
	}
	if data, ok := readSmallFile("/proc/uptime"); ok {
		facts.UptimeSeconds = parseUptime(data)
	}
	// Inside a container, mounts and interfaces describe the container.
	if !container {
		facts.RootFS = rootFilesystem()
		if data, ok := readSmallFile("/proc/self/mounts"); ok {
			facts.Disks = diskFacts(parseMounts(data), statCapacity)
		}
		facts.Interfaces = networkInterfaces()
	}
}

func rootFilesystem() *agentv1.CapacityFacts {
	capacity, ok := statCapacity("/")
	if !ok {
		return nil
	}
	return &capacity
}

func statCapacity(path string) (agentv1.CapacityFacts, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil || stat.Bsize <= 0 {
		return agentv1.CapacityFacts{}, false
	}
	blockSize := uint64(stat.Bsize)
	if stat.Blocks == 0 || stat.Blocks > ^uint64(0)/blockSize || stat.Bavail > stat.Blocks {
		return agentv1.CapacityFacts{}, false
	}
	return agentv1.CapacityFacts{TotalBytes: stat.Blocks * blockSize, AvailableBytes: stat.Bavail * blockSize}, true
}

// networkInterfaces needs AF_NETLINK; without it the list is omitted.
func networkInterfaces() []agentv1.InterfaceFacts {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	return interfaceFacts(interfaces, func(i net.Interface) ([]net.Addr, error) { return i.Addrs() })
}

func readSmallFile(path string) ([]byte, bool) {
	file, err := os.Open(path) // #nosec G304 -- fixed, non-user-controlled paths.
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxProcFileBytes))
	return data, err == nil
}

func inContainer() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if info, err := os.Stat(marker); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}
