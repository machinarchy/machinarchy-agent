package capabilities

import (
	"bufio"
	"net"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

const (
	maxMountLength  = 255
	maxDeviceLength = 128
)

// diskFilesystems are local, disk-backed types. Network and FUSE filesystems
// are left out: statfs on an unreachable one can block.
var diskFilesystems = []string{
	"bcachefs", "btrfs", "exfat", "ext2", "ext3", "ext4", "f2fs", "jfs",
	"ntfs3", "reiserfs", "vfat", "xfs", "zfs",
}

// virtualInterfacePrefixes name container and bridge plumbing, which comes and
// goes with workloads.
var virtualInterfacePrefixes = []string{"br-", "cali", "cni", "docker", "flannel", "veth", "virbr"}

type mount struct{ device, path, filesystem string }

// parseMounts returns the disk-backed mounts of /proc/self/mounts, one per
// device (its shortest mount point), ordered by mount point.
func parseMounts(data []byte) []mount {
	// A later mount on the same point hides the earlier one.
	visible := map[string]mount{}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		path := unescapeMount(fields[1])
		visible[path] = mount{device: unescapeMount(fields[0]), path: path, filesystem: fields[2]}
	}
	byDevice := map[string]mount{}
	for _, m := range visible {
		if !slices.Contains(diskFilesystems, m.filesystem) || !reportable(m.path, maxMountLength) ||
			!reportable(m.device, maxDeviceLength) {
			continue
		}
		old, ok := byDevice[m.device]
		if !ok || len(m.path) < len(old.path) || (len(m.path) == len(old.path) && m.path < old.path) {
			byDevice[m.device] = m
		}
	}
	mounts := make([]mount, 0, len(byDevice))
	for _, m := range byDevice {
		mounts = append(mounts, m)
	}
	slices.SortFunc(mounts, func(a, b mount) int { return strings.Compare(a.path, b.path) })
	return mounts
}

// unescapeMount decodes the octal escapes (such as \040) of /proc mounts.
func unescapeMount(value string) string {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+3 < len(value) {
			if b, err := strconv.ParseUint(value[i+1:i+4], 8, 8); err == nil {
				out.WriteByte(byte(b))
				i += 3
				continue
			}
		}
		out.WriteByte(value[i])
	}
	return out.String()
}

// reportable accepts a value that needs no truncation or rewriting.
func reportable(value string, maxLength int) bool {
	return value != "" && len(value) <= maxLength && utf8.ValidString(value) && sanitize(value, maxLength) == value
}

func diskFacts(mounts []mount, capacity func(string) (agentv1.CapacityFacts, bool)) []agentv1.DiskFacts {
	var disks []agentv1.DiskFacts
	for _, m := range mounts {
		if len(disks) == agentv1.MaxFactDisks {
			break
		}
		c, ok := capacity(m.path)
		if !ok {
			continue
		}
		disks = append(disks, agentv1.DiskFacts{
			Mount: m.path, Device: m.device, Filesystem: m.filesystem,
			TotalBytes: c.TotalBytes, AvailableBytes: c.AvailableBytes,
		})
	}
	return disks
}

func interfaceFacts(interfaces []net.Interface, addresses func(net.Interface) ([]net.Addr, error)) []agentv1.InterfaceFacts {
	sorted := slices.Clone(interfaces)
	slices.SortFunc(sorted, func(a, b net.Interface) int { return strings.Compare(a.Name, b.Name) })
	var facts []agentv1.InterfaceFacts
	for _, i := range sorted {
		if len(facts) == agentv1.MaxFactInterfaces {
			break
		}
		if i.Flags&net.FlagLoopback != 0 || !reportable(i.Name, 64) ||
			slices.ContainsFunc(virtualInterfacePrefixes, func(p string) bool { return strings.HasPrefix(i.Name, p) }) {
			continue
		}
		// Idle kernel tunnel devices (tunl0, sit0, gre0, ...) have neither.
		if i.Flags&net.FlagUp == 0 && len(i.HardwareAddr) == 0 {
			continue
		}
		fact := agentv1.InterfaceFacts{Name: i.Name, MAC: sanitize(i.HardwareAddr.String(), 64), Up: i.Flags&net.FlagUp != 0}
		if found, err := addresses(i); err == nil {
			for _, a := range found {
				ipNet, ok := a.(*net.IPNet)
				if !ok || ipNet.IP.IsLinkLocalUnicast() || ipNet.IP.IsLoopback() {
					continue
				}
				fact.Addresses = append(fact.Addresses, ipNet.String())
			}
			slices.Sort(fact.Addresses)
			fact.Addresses = fact.Addresses[:min(len(fact.Addresses), agentv1.MaxFactAddresses)]
		}
		facts = append(facts, fact)
	}
	return facts
}
